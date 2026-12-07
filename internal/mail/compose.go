package mail

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	messageMail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-smtp"
)

type preparedMessage struct {
	from       string
	recipients []string
	id         string
	raw        []byte
}

type replyHeaders struct {
	parent     string
	references []string
}

func (s Service) prepare(account Account, compose Compose, threading replyHeaders, draft bool) (preparedMessage, error) {
	if len(compose.Subject) > 500 || !utf8.ValidString(compose.Subject) || strings.ContainsFunc(compose.Subject, unicode.IsControl) {
		return preparedMessage{}, safe("invalid message subject")
	}
	if len(compose.Text)+len(compose.HTML) > s.messageLimit() || !utf8.ValidString(compose.Text) || !utf8.ValidString(compose.HTML) {
		return preparedMessage{}, safe("message body is invalid or too large")
	}
	if !draft && compose.Text == "" && compose.HTML == "" {
		return preparedMessage{}, safe("supply a text or HTML message body")
	}
	from, err := parseAddress(account.Address)
	if err != nil {
		return preparedMessage{}, safe("the account has an invalid sender address")
	}
	count := len(compose.To) + len(compose.CC) + len(compose.BCC)
	if count > s.recipientLimit() || (count == 0 && !draft) {
		return preparedMessage{}, safe("recipient count is outside the configured limit")
	}
	var header messageMail.Header
	header.SetAddressList("From", []*mail.Address{from})
	header.SetDate(time.Now())
	header.SetSubject(compose.Subject)
	_, domain, _ := strings.Cut(from.Address, "@")
	if err := header.GenerateMessageIDWithHostname(domain); err != nil {
		return preparedMessage{}, safe("could not generate a message ID")
	}
	id, _ := header.MessageID()
	if threading.parent != "" {
		header.SetMsgIDList("In-Reply-To", []string{threading.parent})
	}
	header.SetMsgIDList("References", threading.references)
	seen := make(map[string]bool)
	recipients := make([]string, 0, count)
	for _, group := range []struct {
		field string
		list  []string
	}{{"To", compose.To}, {"Cc", compose.CC}, {"Bcc", compose.BCC}} {
		var addresses []*mail.Address
		for _, address := range group.list {
			parsed, err := parseAddress(address)
			if err != nil {
				return preparedMessage{}, err
			}
			key := recipientKey(parsed.Address)
			if !seen[key] {
				seen[key] = true
				recipients = append(recipients, parsed.Address)
				addresses = append(addresses, parsed)
			}
		}
		if len(addresses) > 0 && (group.field != "Bcc" || draft) {
			header.SetAddressList(group.field, addresses)
		}
	}
	if !draft && header.Get("To") == "" && header.Get("Cc") == "" {
		header.Set("To", "undisclosed-recipients:;")
	}
	raw, err := writeMIME(header, compose.Text, compose.HTML)
	if err != nil {
		return preparedMessage{}, safe("MIME message encoding failed")
	}
	if len(raw) > s.messageLimit() {
		return preparedMessage{}, safe("encoded message exceeds the configured message size limit")
	}
	return preparedMessage{from: from.Address, recipients: recipients, id: id, raw: raw}, nil
}

// ValidateSender checks that a configured sender can be used as an SMTP envelope address.
func ValidateSender(value string) error {
	_, err := parseAddress(value)
	return err
}

func parseAddress(value string) (*mail.Address, error) {
	bad := func() (*mail.Address, error) { return nil, safe("invalid email address or display name") }
	if len(value) > 512 || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
		return bad()
	}
	address, err := mail.ParseAddress(value)
	if err != nil || strings.ContainsFunc(address.Name, unicode.IsControl) {
		return bad()
	}
	// Use ASCII envelope addresses. UTF-8 display names are MIME encoded.
	local, domain, ok := strings.Cut(address.Address, "@")
	if !ok || !validLocalPart(local) || !validMessageID("x@"+domain) || len(address.Address) > 254 || strings.ContainsFunc(address.Address, func(r rune) bool {
		return r <= 32 || r >= 127
	}) {
		return bad()
	}
	return address, nil
}

func validLocalPart(local string) bool {
	const allowed = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!#$%&'*+-/=?^_`{|}~."
	return len(local) > 0 && len(local) <= 64 && local[0] != '.' && local[len(local)-1] != '.' && !strings.Contains(local, "..") && !strings.ContainsFunc(local, func(r rune) bool {
		return !strings.ContainsRune(allowed, r)
	})
}

func recipientKey(address string) string {
	local, domain, _ := strings.Cut(address, "@")
	return local + "@" + strings.ToLower(domain)
}

func writeMIME(header messageMail.Header, plain, rich string) ([]byte, error) {
	var raw bytes.Buffer
	if plain == "" || rich == "" {
		body, mediaType := plain, "text/plain"
		if rich != "" {
			body, mediaType = rich, "text/html"
		}
		header.SetContentType(mediaType, map[string]string{"charset": "utf-8"})
		writer, err := messageMail.CreateSingleInlineWriter(&raw, header)
		if err != nil {
			return nil, err
		}
		_, err = io.WriteString(writer, body)
		closeErr := writer.Close()
		return raw.Bytes(), errors.Join(err, closeErr)
	}
	writer, err := messageMail.CreateInlineWriter(&raw, header)
	if err != nil {
		return nil, err
	}
	for _, part := range []struct{ mediaType, body string }{{"text/plain", plain}, {"text/html", rich}} {
		var partHeader messageMail.InlineHeader
		partHeader.SetContentType(part.mediaType, map[string]string{"charset": "utf-8"})
		partWriter, err := writer.CreatePart(partHeader)
		if err != nil {
			return nil, err
		}
		_, err = io.WriteString(partWriter, part.body)
		if err := errors.Join(err, partWriter.Close()); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return raw.Bytes(), nil
}

func (s Service) Draft(ctx context.Context, account Account, compose Compose) (DraftResult, error) {
	prepared, err := s.prepare(account, compose, replyHeaders{}, true)
	if err != nil {
		return DraftResult{}, err
	}
	client, closeClient, err := s.imapConnect(ctx, account.IMAP)
	if err != nil {
		return DraftResult{}, err
	}
	defer closeClient()
	folder, err := chooseFolder(ctx, client, account, "drafts", account.DraftsFolder)
	if err != nil {
		return DraftResult{}, err
	}
	data, err := appendMessage(client, folder, prepared.raw, imap.FlagDraft)
	if err != nil {
		return DraftResult{}, stage(ctx, "IMAP draft append unconfirmed; inspect Drafts before retrying", err)
	}
	result := DraftResult{Folder: folder, MessageID: prepared.id}
	if data.UID != 0 && data.UIDValidity != 0 {
		result.ID = (messageKey{Scope: accountScope(account), Folder: canonicalFolder(folder), Validity: data.UIDValidity, UID: data.UID}).encode()
	}
	return result, nil
}

func chooseFolder(ctx context.Context, client *imapclient.Client, account Account, role, override string) (string, error) {
	if override != "" {
		if !validFolder(override) {
			return "", safe("configured mailbox name is invalid")
		}
		return override, nil
	}
	list, err := listFolders(ctx, client, account)
	if err != nil {
		return "", err
	}
	var marked, fallback []string
	for _, folder := range list.Folders {
		if folder.Role == role {
			marked = append(marked, folder.Name)
		}
		if strings.EqualFold(folder.Name, role) && (folder.Role == "" || folder.Role == role) {
			fallback = append(fallback, folder.Name)
		}
	}
	if len(marked) == 1 && !list.Truncated {
		return marked[0], nil
	}
	if len(marked) == 0 && len(fallback) == 1 && !list.Truncated {
		return fallback[0], nil
	}
	return "", safe("a unique special-use mailbox was not found; configure a folder override")
}

func appendMessage(client *imapclient.Client, folder string, raw []byte, flag imap.Flag) (*imap.AppendData, error) {
	cmd := client.Append(folder, int64(len(raw)), &imap.AppendOptions{Flags: []imap.Flag{flag}})
	if _, err := cmd.Write(raw); err != nil {
		return nil, err
	}
	if err := cmd.Close(); err != nil {
		return nil, err
	}
	return cmd.Wait()
}

func (s Service) Send(ctx context.Context, account Account, compose Compose) (SendResult, error) {
	return s.submit(ctx, account, compose, replyHeaders{})
}

func (s Service) submit(ctx context.Context, account Account, compose Compose, threading replyHeaders) (SendResult, error) {
	prepared, err := s.prepare(account, compose, threading, false)
	if err != nil {
		return SendResult{}, err
	}
	client, closeClient, err := s.smtpConnect(ctx, account.SMTP)
	if err != nil {
		return SendResult{}, err
	}
	defer closeClient()
	if err := client.Mail(prepared.from, &smtp.MailOptions{Size: int64(len(prepared.raw))}); err != nil {
		return SendResult{}, stage(ctx, "SMTP rejected the message envelope", err)
	}
	for _, recipient := range prepared.recipients {
		if err := client.Rcpt(recipient, nil); err != nil {
			return SendResult{}, stage(ctx, "SMTP rejected a recipient; the message was not submitted", err)
		}
	}
	data, err := client.Data()
	if err != nil {
		return SendResult{}, stage(ctx, "SMTP did not accept message data", err)
	}
	if _, err := data.Write(prepared.raw); err != nil {
		// Close would transmit the SMTP end-of-data marker. Abort the connection.
		return SendResult{}, stage(ctx, "SMTP message transfer interrupted before submission", err)
	}
	if _, err := data.CloseWithResponse(); err != nil {
		var smtpError *smtp.SMTPError
		if errors.As(err, &smtpError) && smtpError.Code >= 400 && smtpError.Code < 600 {
			return SendResult{}, stage(ctx, "SMTP rejected the message after transfer", err)
		}
		return SendResult{Status: "unknown_do_not_retry", MessageID: prepared.id}, nil
	}
	closeClient()
	result := SendResult{Status: "accepted", MessageID: prepared.id}
	if account.SaveSent {
		result.Sent = s.saveSent(ctx, account, prepared.raw)
	}
	return result, nil
}

func (s Service) saveSent(ctx context.Context, account Account, raw []byte) string {
	client, closeClient, err := s.imapConnect(ctx, account.IMAP)
	if err != nil {
		return "failed"
	}
	defer closeClient()
	folder, err := chooseFolder(ctx, client, account, "sent", account.SentFolder)
	if err != nil {
		return "failed"
	}
	if _, err := appendMessage(client, folder, raw, imap.FlagSeen); err != nil {
		return "unconfirmed"
	}
	return "saved"
}

func (s Service) Reply(ctx context.Context, account Account, request ReplyRequest) (SendResult, error) {
	key, err := decodeKey(request.ID, account)
	if err != nil {
		return SendResult{}, err
	}
	client, closeClient, err := s.selectKey(ctx, account, key, true)
	if err != nil {
		return SendResult{}, err
	}
	row, references, err := threadingHeader(ctx, client, key.UID)
	closeClient()
	if err != nil {
		return SendResult{}, err
	}
	if row.Envelope == nil {
		return SendResult{}, safe("message has no reply envelope")
	}
	envelope := row.Envelope
	from := envelope.ReplyTo
	if len(from) == 0 {
		from = envelope.From
	}
	self, err := parseAddress(account.Address)
	if err != nil {
		return SendResult{}, safe("the account has an invalid sender address")
	}
	to := replyAddresses(from, recipientKey(self.Address))
	var cc []string
	if request.ReplyAll {
		cc = append(replyAddresses(envelope.To, recipientKey(self.Address)), replyAddresses(envelope.Cc, recipientKey(self.Address))...)
	}
	if len(to) == 0 && len(cc) == 0 {
		return SendResult{}, safe("message has no eligible reply recipients")
	}
	compose := Compose{To: to, CC: cc, Subject: prefixedSubject(envelope.Subject, "Re:"), Text: request.Text}
	return s.submit(ctx, account, compose, buildReplyHeaders(envelope.MessageID, envelope.InReplyTo, references))
}

func buildReplyHeaders(parent string, inReplyTo, references []string) replyHeaders {
	if !validMessageID(parent) {
		return replyHeaders{}
	}
	if len(references) == 0 && len(inReplyTo) == 1 {
		references = inReplyTo
	}
	ref := make([]string, 0, min(len(references)+1, 8))
	for _, id := range references {
		if validMessageID(id) && id != parent {
			ref = append(ref, id)
		}
	}
	if len(ref) > 7 {
		ref = append(ref[:1], ref[len(ref)-6:]...)
	}
	return replyHeaders{parent: parent, references: append(ref, parent)}
}

func replyAddresses(items []imap.Address, self string) []string {
	var result []string
	for _, item := range items {
		address := item.Addr()
		if address == "" || recipientKey(address) == self {
			continue
		}
		result = append(result, (&mail.Address{Name: item.Name, Address: address}).String())
	}
	return result
}

func prefixedSubject(subject, prefix string) string {
	subject = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, subject))
	if !strings.HasPrefix(strings.ToLower(subject), strings.ToLower(prefix)) {
		subject = prefix + " " + subject
	}
	subject, _ = clip(subject, 500)
	return subject
}

func (s Service) Forward(ctx context.Context, account Account, request ForwardRequest) (SendResult, error) {
	original, err := s.Read(ctx, account, ReadRequest{ID: request.ID})
	if err != nil {
		return SendResult{}, err
	}
	quote := "> " + strings.ReplaceAll(original.Body, "\n", "\n> ")
	if original.Truncated {
		quote += "\n[Original content truncated]"
	}
	body := strings.TrimSpace(request.Text + "\n\n--- Forwarded message ---\nFrom: " + strings.Join(original.From, ", ") + "\nSubject: " + original.Subject + "\n\n" + quote)
	return s.Send(ctx, account, Compose{To: request.To, Subject: prefixedSubject(original.Subject, "Fwd:"), Text: body})
}
