package mail

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message"
	messageMail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"golang.org/x/net/html"
)

const (
	maxParts          = 100
	maxMIMEDepth      = 16
	maxAttachmentList = 25
)

func (s Service) fetchRaw(ctx context.Context, account Account, id string) (messageKey, *imapclient.FetchMessageBuffer, []byte, bool, error) {
	key, err := decodeKey(id, account)
	if err != nil {
		return key, nil, nil, false, err
	}
	client, closeClient, err := s.selectKey(ctx, account, key, true)
	if err != nil {
		return key, nil, nil, false, err
	}
	defer closeClient()
	section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Size: int64(s.messageLimit()) + 1}}
	row, err := fetchOne(ctx, client, key.UID, section)
	if err != nil {
		return key, nil, nil, false, err
	}
	raw := row.FindBodySection(section)
	if raw == nil {
		return key, row, nil, true, nil
	}
	truncated := len(raw) > s.messageLimit() || int64(len(raw)) < row.RFC822Size
	return key, row, raw[:min(len(raw), s.messageLimit())], truncated, nil
}

func (s Service) Read(ctx context.Context, account Account, request ReadRequest) (Message, error) {
	if request.Format != "" && request.Format != "text" && request.Format != "html" {
		return Message{}, safe("format must be text or html")
	}
	key, row, raw, clipped, err := s.fetchRaw(ctx, account, request.ID)
	if err != nil {
		return Message{}, err
	}
	out := Message{Summary: summarize(key, row)}
	out.Truncated = out.Truncated || clipped
	if row.Envelope != nil {
		var toClipped, ccClipped, idClipped, replyClipped bool
		out.ReplyTo, replyClipped = displayAddresses(row.Envelope.ReplyTo, 10)
		if slices.Equal(out.ReplyTo, out.From) {
			out.ReplyTo = nil
		}
		out.To, toClipped = displayAddresses(row.Envelope.To, 10)
		out.CC, ccClipped = displayAddresses(row.Envelope.Cc, 10)
		out.MessageID, idClipped = clip(row.Envelope.MessageID, 300)
		out.Truncated = out.Truncated || toClipped || ccClipped || idClipped || replyClipped
	}
	mime := mimeContents{bodyLimit: s.bodyLimit()}
	mime.parse(raw)
	out.Attachments = mime.attachments
	out.Format = "text"
	body := mime.plain
	if request.Format == "html" && mime.html != "" {
		body, out.Format = mime.html, "html"
	} else if body == "" {
		body = htmlText(mime.html)
	}
	var bodyClipped bool
	out.Body, bodyClipped = clip(strings.TrimSpace(body), s.bodyLimit())
	out.Truncated = out.Truncated || mime.truncated || bodyClipped
	return out, nil
}

func (s Service) Attachment(ctx context.Context, account Account, request AttachmentRequest) (AttachmentResult, error) {
	if request.Part <= 0 || request.Part > maxParts {
		return AttachmentResult{}, safe("invalid attachment part number")
	}
	_, _, raw, clipped, err := s.fetchRaw(ctx, account, request.ID)
	if err != nil {
		return AttachmentResult{}, err
	}
	if clipped {
		return AttachmentResult{}, safe("message exceeds the fetch limit or is incomplete")
	}
	mime := mimeContents{wantPart: request.Part, attachmentLimit: s.attachmentLimit()}
	mime.parse(raw)
	if mime.attachmentError != nil {
		return AttachmentResult{}, mime.attachmentError
	}
	if mime.attachment == nil {
		return AttachmentResult{}, safe("attachment part was not found or could not be decoded")
	}
	return *mime.attachment, nil
}

type mimeContents struct {
	plain, html     string
	attachments     []AttachmentInfo
	attachment      *AttachmentResult
	attachmentError error
	wantPart        int
	bodyLimit       int
	attachmentLimit int
	parts           int
	visited         int
	truncated       bool
}

func (m *mimeContents) parse(raw []byte) {
	source := &io.LimitedReader{R: bytes.NewReader(raw), N: maxHeaderBytes}
	reader := bufio.NewReader(source)
	header, err := textproto.ReadHeader(reader)
	if err != nil {
		m.truncated = true
		return
	}
	source.N = int64(len(raw))
	m.walk(message.Header{Header: header}, reader, 0)
}

func (m *mimeContents) walk(header message.Header, body io.Reader, depth int) {
	m.visited++
	if depth >= maxMIMEDepth || m.visited > 2*maxParts || m.parts >= maxParts {
		m.truncated = true
		return
	}
	contentType, typeParams, typeErr := header.ContentType()
	if typeErr != nil {
		contentType = "application/octet-stream"
		m.truncated = true
	}
	if strings.HasPrefix(contentType, "multipart/") {
		reader := textproto.NewMultipartReader(body, typeParams["boundary"])
		for m.visited < 2*maxParts && m.parts < maxParts {
			child, err := reader.NextPart()
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				m.truncated = true
				return
			}
			m.walk(message.Header{Header: child.Header}, child, depth+1)
			if m.attachment != nil || m.attachmentError != nil {
				return
			}
		}
		m.truncated = true
		return
	}
	m.parts++
	disposition, params, _ := header.ContentDisposition()
	filename := params["filename"]
	if filename == "" {
		filename = typeParams["name"]
	}
	isBody := disposition != "attachment" && filename == "" && (contentType == "text/plain" || contentType == "text/html")
	if isBody {
		if m.wantPart == 0 {
			m.readBody(header, body, contentType)
		}
		return
	}
	if len(contentType) > 120 || strings.ContainsFunc(contentType, unicode.IsControl) {
		contentType = "application/octet-stream"
	}
	info := AttachmentInfo{Part: m.parts, Filename: safeFilename(filename), Type: contentType}
	if m.wantPart != 0 {
		if m.wantPart == m.parts {
			m.readAttachment(header, body, info)
		}
		return
	}
	if len(m.attachments) < maxAttachmentList {
		m.attachments = append(m.attachments, info)
	} else {
		m.truncated = true
	}
}

func (m *mimeContents) readBody(header message.Header, body io.Reader, contentType string) {
	out := &m.plain
	limit := m.bodyLimit
	if contentType == "text/html" {
		out = &m.html
		// Allow modest markup overhead when extracting visible text.
		limit *= 4
	}
	if *out != "" {
		return
	}
	entity, entityErr := message.New(header, body)
	data, err := io.ReadAll(io.LimitReader(entity.Body, int64(limit)+1))
	var clipped bool
	*out, clipped = clip(string(data), limit)
	m.truncated = m.truncated || clipped || err != nil || entityErr != nil
}

func (m *mimeContents) readAttachment(header message.Header, body io.Reader, info AttachmentInfo) {
	// Use the original metadata for display. Disabling charset conversion here
	// preserves the actual attachment bytes while the library decodes transfer encoding.
	header.SetContentType("application/octet-stream", nil)
	entity, entityErr := message.New(header, body)
	if entityErr != nil {
		m.attachmentError = safe("attachment transfer encoding is unsupported")
		return
	}
	data, err := io.ReadAll(io.LimitReader(entity.Body, int64(m.attachmentLimit)+1))
	if err != nil {
		m.attachmentError = safe("attachment is malformed or incomplete")
		return
	}
	if len(data) > m.attachmentLimit {
		m.attachmentError = safe("attachment exceeds the configured decoded size limit")
		return
	}
	m.attachment = &AttachmentResult{AttachmentInfo: info, Size: len(data), Base64: base64.StdEncoding.EncodeToString(data)}
}

func safeFilename(filename string) string {
	if filename == "" {
		return ""
	}
	filename = path.Base(strings.ReplaceAll(filename, `\`, "/"))
	filename = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == ':' {
			return '_'
		}
		return r
	}, filename)
	if filename == "." || filename == ".." || filename == "/" {
		return ""
	}
	filename, _ = clip(filename, 180)
	return filename
}

// Only tokenize markup. This function never interprets URLs or loads resources.
func htmlText(markup string) string {
	z := html.NewTokenizer(strings.NewReader(markup))
	var out strings.Builder
	hidden := ""
	for {
		kind := z.Next()
		switch kind {
		case html.ErrorToken:
			return out.String()
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			end := kind == html.EndTagToken
			tagBytes, _ := z.TagName()
			tag := string(tagBytes)
			if hidden != "" {
				if end && tag == hidden {
					hidden = ""
				}
				continue
			}
			switch tag {
			case "script", "style", "title", "head", "template":
				if kind == html.StartTagToken {
					hidden = tag
				}
			case "br", "li", "p", "div", "tr", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6":
				if out.Len() != 0 {
					last := out.String()[out.Len()-1]
					if last != '\n' {
						out.WriteByte('\n')
					}
				}
			case "td", "th":
				if end {
					out.WriteByte(' ')
				}
			}
		case html.TextToken:
			if hidden == "" {
				piece := string(z.Text())
				words := strings.Fields(piece)
				if len(words) == 0 {
					if piece != "" && out.Len() > 0 {
						out.WriteByte(' ')
					}
					continue
				}
				if out.Len() > 0 && strings.HasPrefix(piece, " ") {
					out.WriteByte(' ')
				}
				out.WriteString(strings.Join(words, " "))
				if strings.HasSuffix(piece, " ") {
					out.WriteByte(' ')
				}
			}
		}
	}
}

func threadingHeader(ctx context.Context, client *imapclient.Client, uid imap.UID) (*imapclient.FetchMessageBuffer, []string, error) {
	section := &imap.FetchItemBodySection{
		Peek:         true,
		Specifier:    imap.PartSpecifierHeader,
		HeaderFields: []string{"References"},
		Partial:      &imap.SectionPartial{Size: maxHeaderBytes},
	}
	row, err := fetchOne(ctx, client, uid, section)
	if err != nil {
		return nil, nil, err
	}
	reader, _ := messageMail.CreateReader(bytes.NewReader(row.FindBodySection(section)))
	if reader == nil {
		return row, nil, nil
	}
	defer reader.Close()
	refs, _ := reader.Header.MsgIDList("References")
	return row, refs, nil
}

func validMessageID(id string) bool {
	return len(id) <= 250 && strings.Contains(id, "@") && !strings.ContainsAny(id, "<>\"\\") && !strings.ContainsFunc(id, func(r rune) bool {
		return r < 33 || r > 126
	})
}

func (s Service) Thread(ctx context.Context, account Account, request ThreadRequest) (ThreadResult, error) {
	limit, err := pageSize(request.Limit, 5, 10)
	if err != nil {
		return ThreadResult{}, err
	}
	key, err := decodeKey(request.ID, account)
	if err != nil {
		return ThreadResult{}, err
	}
	client, closeClient, err := s.selectKey(ctx, account, key, true)
	if err != nil {
		return ThreadResult{}, err
	}
	defer closeClient()
	row, refs, err := threadingHeader(ctx, client, key.UID)
	if err != nil {
		return ThreadResult{}, err
	}
	if row.Envelope != nil {
		refs = append(refs, row.Envelope.InReplyTo...)
		refs = append(refs, row.Envelope.MessageID)
	}
	anchor := ""
	for _, id := range refs {
		if validMessageID(id) {
			anchor = "<" + id + ">"
			break
		}
	}
	if anchor == "" {
		return ThreadResult{Messages: []Summary{summarize(key, row)}}, nil
	}
	header := func(field string) imap.SearchCriteria {
		return imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: field, Value: anchor}}}
	}
	criteria := &imap.SearchCriteria{Or: [][2]imap.SearchCriteria{{
		header("Message-ID"),
		{Or: [][2]imap.SearchCriteria{{header("In-Reply-To"), header("References")}}},
	}}}
	uids, err := searchUIDs(ctx, client, criteria, limit+1)
	if err != nil {
		return ThreadResult{}, err
	}
	if !slices.Contains(uids, key.UID) {
		uids = append(uids, key.UID)
	}
	truncated := len(uids) > limit
	if truncated {
		uids = uids[:limit]
		if !slices.Contains(uids, key.UID) {
			uids[limit-1] = key.UID
		}
	}
	messages, err := fetchSummaries(ctx, client, key, uids)
	return ThreadResult{Messages: messages, Truncated: truncated}, err
}
