package mail

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
)

const (
	fixtureUser = "operator@example.test"
	fixturePass = "test-harness-credential"
	plainMail   = "From: Dora <dora@example.test>\r\nTo: operator@example.test\r\nCc: friend@example.test\r\n" +
		"Date: Sun, 6 Dec 2026 10:00:00 +0000\r\nSubject: First synthetic message\r\nMessage-ID: <root@example.test>\r\n\r\nHello.\r\n"
	multipartMail = "From: =?UTF-8?Q?Jos=C3=A9?= <jose@example.test>\r\nTo: operator@example.test\r\nCc: friend@example.test\r\n" +
		"Date: Sun, 6 Dec 2026 11:00:00 +0000\r\nSubject: =?UTF-8?Q?Caf=C3=A9?=\r\nMessage-ID: <child@example.test>\r\n" +
		"In-Reply-To: <root@example.test>\r\nReferences: <root@example.test>\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=fixture\r\n\r\n" +
		"--fixture\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nCaf=E9.\r\n" +
		"--fixture\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"../../notes.bin\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\nAAEC/w==\r\n--fixture--\r\n"
)

type literal struct{ *bytes.Reader }

func (l *literal) Size() int64 { return int64(l.Len()) }

func testTLS(t testing.TB) (*tls.Config, *x509.CertPool) {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "local mail fixture"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, privateKey.Public(), privateKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: privateKey}}}, roots
}

func listen(t testing.TB) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func endpoint(listener net.Listener, mode string) Endpoint {
	return Endpoint{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, TLS: mode, Username: fixtureUser, Password: fixturePass}
}

func fixtureIMAP(t testing.TB, mode string, caps imap.CapSet, config *tls.Config) (Account, *imapmemserver.User) {
	t.Helper()
	memory := imapmemserver.New()
	user := imapmemserver.NewUser(fixtureUser, fixturePass)
	memory.AddUser(user)
	for _, folder := range []struct {
		name string
		role imap.MailboxAttr
	}{{"INBOX", ""}, {"Ébauches", imap.MailboxAttrDrafts}, {"Envoyés", imap.MailboxAttrSent}, {"Archive", ""}} {
		if err := user.Create(folder.name, &imap.CreateOptions{SpecialUse: []imap.MailboxAttr{folder.role}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{plainMail, multipartMail} {
		if _, err := user.Append("INBOX", &literal{bytes.NewReader([]byte(source))}, &imap.AppendOptions{Time: time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memory.NewSession(), nil, nil
		},
		TLSConfig: config, Caps: caps, Logger: log.New(io.Discard, "", 0),
	})
	listener := listen(t)
	if mode == "tls" {
		listener = tls.NewListener(listener, config)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Serve(listener)
	}()
	t.Cleanup(func() { server.Close(); <-done })
	return Account{ID: "fixture", Address: "Opérateur <" + fixtureUser + ">", IMAP: endpoint(listener, mode), DraftsFolder: "Ébauches", SentFolder: "Envoyés"}, user
}

func TestIMAPIntegration(t *testing.T) {
	for _, mode := range []string{"tls", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			config, roots := testTLS(t)
			account, user := fixtureIMAP(t, mode, imap.CapSet{imap.CapIMAP4rev2: {}, imap.CapSpecialUse: {}}, config)
			service := Service{tlsRoots: roots}
			ctx := t.Context()
			folders, err := service.Folders(ctx, account)
			if err != nil || !slices.Contains(folders.Folders, Folder{Name: "Ébauches", Role: "drafts"}) {
				t.Fatalf("folder discovery: %+v %v", folders, err)
			}
			page, err := service.Search(ctx, account, SearchRequest{Limit: 1})
			if err != nil || page.NextCursor == "" || len(page.Messages) != 1 || page.Messages[0].Subject != "Café" {
				t.Fatalf("first page: %+v %v", page, err)
			}
			next, err := service.Search(ctx, account, SearchRequest{Cursor: page.NextCursor})
			if err != nil || next.NextCursor != "" || len(next.Messages) != 1 || next.Messages[0].Subject != "First synthetic message" {
				t.Fatalf("second page: %+v %v", next, err)
			}
			id := page.Messages[0].ID
			read, err := service.Read(ctx, account, ReadRequest{ID: id})
			if err != nil || read.Body != "Café." || !read.Unread || len(read.From) != 1 || !strings.Contains(read.From[0], "José") {
				t.Fatalf("message read: %+v %v", read, err)
			}
			if len(read.Attachments) != 1 || read.Attachments[0].Filename != "notes.bin" {
				t.Fatalf("attachment metadata: %+v", read.Attachments)
			}
			attachment, err := service.Attachment(ctx, account, AttachmentRequest{ID: id, Part: read.Attachments[0].Part})
			if err != nil || attachment.Base64 != "AAEC/w==" {
				t.Fatalf("attachment read: %+v %v", attachment, err)
			}
			bounded := Service{tlsRoots: roots, MaxAttachmentBytes: 2, MaxMessageBytes: 600, MaxBodyBytes: 2}
			limitedRead, err := bounded.Read(ctx, account, ReadRequest{ID: id})
			if err != nil || !limitedRead.Truncated || len(limitedRead.Body) > 2 {
				t.Fatalf("bounded read: %+v %v", limitedRead, err)
			}
			bounded.MaxMessageBytes = 0
			if _, err := bounded.Attachment(ctx, account, AttachmentRequest{ID: id, Part: read.Attachments[0].Part}); err == nil || !strings.Contains(PublicError(err), "size limit") {
				t.Fatalf("oversized attachment: %v", err)
			}
			thread, err := service.Thread(ctx, account, ThreadRequest{ID: id})
			if err != nil || len(thread.Messages) != 2 || !thread.Messages[0].Unread {
				t.Fatalf("thread or BODY.PEEK: %+v %v", thread, err)
			}
			other := account
			other.ID = "other"
			if _, err := service.Read(ctx, other, ReadRequest{ID: id}); err == nil || !strings.Contains(PublicError(err), "different account") {
				t.Fatalf("cross-account ID: %v", err)
			}
			draft, err := service.Draft(ctx, account, Compose{Subject: "Réunion", Text: "Draft body"})
			if err != nil || draft.ID == "" || draft.Folder != "Ébauches" {
				t.Fatalf("draft stored: %+v %v", draft, err)
			}
			readDraft, err := service.Read(ctx, account, ReadRequest{ID: draft.ID})
			if err != nil || readDraft.Subject != "Réunion" || readDraft.Body != "Draft body" {
				t.Fatalf("draft read: %+v %v", readDraft, err)
			}
			readFlag := true
			updated, err := service.Update(ctx, account, UpdateRequest{ID: id, Read: &readFlag, MoveTo: "Archive"})
			if err != nil || updated.Status != "moved" {
				t.Fatalf("update: %+v %v", updated, err)
			}
			if _, err := service.Read(ctx, account, ReadRequest{ID: id}); err == nil {
				t.Fatal("moved ID still exists in original mailbox")
			}
			archived, err := service.Search(ctx, account, SearchRequest{Folder: "Archive"})
			if err != nil || len(archived.Messages) != 1 || archived.Messages[0].Unread {
				t.Fatalf("move state: %+v %v", archived, err)
			}
			if err := user.Delete("INBOX"); err != nil {
				t.Fatal(err)
			}
			if err := user.Create("INBOX", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := service.Read(ctx, account, ReadRequest{ID: next.Messages[0].ID}); err == nil || !strings.Contains(PublicError(err), "stale") {
				t.Fatalf("stale UIDVALIDITY: %v", err)
			}
		})
	}
}

func TestIMAPRejectsUnsafeMoveFallback(t *testing.T) {
	config, roots := testTLS(t)
	account, _ := fixtureIMAP(t, "tls", imap.CapSet{imap.CapIMAP4rev1: {}}, config)
	service := Service{tlsRoots: roots}
	ctx := t.Context()
	page, err := service.Search(ctx, account, SearchRequest{})
	if err != nil || len(page.Messages) != 2 {
		t.Fatalf("legacy search: %+v %v", page, err)
	}
	read := true
	if _, err := service.Update(ctx, account, UpdateRequest{ID: page.Messages[0].ID, Read: &read, MoveTo: "Archive"}); err == nil || !strings.Contains(PublicError(err), "native MOVE") {
		t.Fatalf("legacy move: %v", err)
	}
	unchanged, err := service.Read(ctx, account, ReadRequest{ID: page.Messages[0].ID})
	if err != nil || !unchanged.Unread {
		t.Fatalf("legacy flag state: %+v %v", unchanged, err)
	}
}

type delivered struct {
	from, data string
	to         []string
}

type smtpFixture struct {
	conn       *smtp.Conn
	capture    chan<- delivered
	mode       string
	authorized bool
	message    delivered
}

func (x *smtpFixture) Reset()                   { x.message = delivered{} }
func (x *smtpFixture) Logout() error            { return nil }
func (x *smtpFixture) AuthMechanisms() []string { return []string{sasl.Plain} }
func (x *smtpFixture) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, username, password string) error {
		if _, secure := x.conn.TLSConnectionState(); !secure || username != fixtureUser || password != fixturePass {
			return smtp.ErrAuthFailed
		}
		x.authorized = true
		return nil
	}), nil
}
func (x *smtpFixture) Mail(from string, _ *smtp.MailOptions) error {
	if !x.authorized {
		return smtp.ErrAuthRequired
	}
	x.message.from = from
	return nil
}
func (x *smtpFixture) Rcpt(to string, _ *smtp.RcptOptions) error {
	if x.mode == "rcpt_reject" && strings.HasPrefix(to, "reject@") {
		return &smtp.SMTPError{Code: 550, Message: "sensitive recipient details"}
	}
	x.message.to = append(x.message.to, to)
	return nil
}
func (x *smtpFixture) Data(reader io.Reader) error {
	data, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	x.message.data = string(data)
	x.capture <- x.message
	switch x.mode {
	case "disconnect":
		x.conn.Conn().Close()
	case "data_reject":
		return &smtp.SMTPError{Code: 554, Message: "sensitive message details"}
	}
	return nil
}

func fixtureSMTP(t testing.TB, mode, outcome string, config *tls.Config) (Endpoint, <-chan delivered) {
	t.Helper()
	capture := make(chan delivered, 8)
	server := smtp.NewServer(smtp.BackendFunc(func(conn *smtp.Conn) (smtp.Session, error) {
		return &smtpFixture{conn: conn, capture: capture, mode: outcome}, nil
	}))
	server.TLSConfig = config
	server.Domain = "mail.example.test"
	server.ErrorLog = log.New(io.Discard, "", 0)
	listener := listen(t)
	if mode == "tls" {
		listener = tls.NewListener(listener, config)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Serve(listener)
	}()
	t.Cleanup(func() { server.Close(); <-done })
	return endpoint(listener, mode), capture
}

func captureMessage(t *testing.T, capture <-chan delivered) delivered {
	t.Helper()
	select {
	case msg := <-capture:
		return msg
	case <-time.After(time.Second):
		t.Fatal("test SMTP did not receive mail")
		return delivered{}
	}
}

func TestSMTPSubmissionAndSentCopy(t *testing.T) {
	for _, mode := range []string{"tls", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			config, roots := testTLS(t)
			account, _ := fixtureIMAP(t, "tls", imap.CapSet{imap.CapIMAP4rev2: {}, imap.CapSpecialUse: {}}, config)
			submission, capture := fixtureSMTP(t, mode, "accept", config)
			account.SMTP, account.SaveSent = submission, true
			service := Service{tlsRoots: roots}
			ctx := t.Context()
			if err := service.Doctor(ctx, account, true); err != nil {
				t.Fatalf("doctor: %v", err)
			}
			compose := Compose{To: []string{"Récipient <to@example.test>"}, CC: []string{"cc@example.test"}, BCC: []string{"bcc@example.test"}, Subject: "Café", Text: "Text version", HTML: "<p>HTML version</p>"}
			result, err := service.Send(ctx, account, compose)
			if err != nil || result.Status != "accepted" || result.Sent != "saved" || result.MessageID == "" {
				t.Fatalf("send: %+v %v", result, err)
			}
			msg := captureMessage(t, capture)
			if msg.from != fixtureUser || !slices.Equal(msg.to, []string{"to@example.test", "cc@example.test", "bcc@example.test"}) || strings.Contains(msg.data, "bcc@example.test") || !strings.Contains(msg.data, "multipart/alternative") || !strings.Contains(msg.data, result.MessageID) {
				t.Fatalf("SMTP wire: %+v", msg)
			}
			sent, err := service.Search(ctx, account, SearchRequest{Folder: "Envoyés"})
			if err != nil || len(sent.Messages) != 1 {
				t.Fatalf("sent copy: %+v %v", sent, err)
			}
			rich, err := service.Read(ctx, account, ReadRequest{ID: sent.Messages[0].ID, Format: "html"})
			if err != nil || rich.Body != "<p>HTML version</p>" || rich.Format != "html" || rich.MessageID != result.MessageID {
				t.Fatalf("sent copy MIME: %+v %v", rich, err)
			}
			account.SentFolder = "missing"
			result, err = service.Send(ctx, account, compose)
			if err != nil || result.Status != "accepted" || result.Sent == "saved" {
				t.Fatalf("known success with Sent append failure: %+v %v", result, err)
			}
			captureMessage(t, capture)
			select {
			case duplicate := <-capture:
				t.Fatalf("duplicate SMTP submission: %+v", duplicate)
			default:
			}
		})
	}
}

func TestSMTPFailurePhases(t *testing.T) {
	for _, scenario := range []struct{ mode, status, errorText string }{
		{"disconnect", "unknown_do_not_retry", ""},
		{"data_reject", "", "rejected the message after transfer"},
		{"rcpt_reject", "", "rejected a recipient"},
	} {
		t.Run(scenario.mode, func(t *testing.T) {
			config, roots := testTLS(t)
			submission, capture := fixtureSMTP(t, "tls", scenario.mode, config)
			service := Service{tlsRoots: roots}
			account := Account{Address: fixtureUser, SMTP: submission, SaveSent: true}
			result, err := service.Send(t.Context(), account, Compose{To: []string{"ok@example.test", "reject@example.test"}, Text: "Body"})
			if result.Status != scenario.status || result.Sent != "" || (scenario.errorText == "") != (err == nil) || err != nil && (!strings.Contains(PublicError(err), scenario.errorText) || strings.Contains(PublicError(err), "sensitive")) {
				t.Fatalf("submission phase result: %+v %v", result, err)
			}
			if scenario.mode != "rcpt_reject" {
				captureMessage(t, capture)
			}
			select {
			case duplicate := <-capture:
				t.Fatalf("unexpected SMTP submission: %+v", duplicate)
			default:
			}
		})
	}
}

func TestTLSFailureAndCancellation(t *testing.T) {
	config, _ := testTLS(t)
	account, _ := fixtureIMAP(t, "tls", nil, config)
	if err := (Service{}).Doctor(t.Context(), account, false); err == nil || !strings.Contains(PublicError(err), "TLS negotiation") {
		t.Fatalf("expected certificate rejection: %v", err)
	}
	listener := listen(t)
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, _ := listener.Accept()
		accepted <- conn
	}()
	account.IMAP = endpoint(listener, "tls")
	for _, mode := range []string{"cancel", "deadline"} {
		if mode == "deadline" {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
			err := (Service{}).Doctor(ctx, account, false)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline: %v", err)
			}
			continue
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- (Service{}).Doctor(ctx, account, false) }()
		select {
		case conn := <-accepted:
			defer conn.Close()
		case <-time.After(time.Second):
			t.Fatal("fixture did not accept the connection")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("cancellation did not interrupt TLS handshake")
		}
	}
}

func TestConcurrentReadOperations(t *testing.T) {
	config, roots := testTLS(t)
	account, _ := fixtureIMAP(t, "tls", nil, config)
	service := Service{tlsRoots: roots}
	var work sync.WaitGroup
	for range 8 {
		work.Go(func() {
			page, err := service.Search(t.Context(), account, SearchRequest{Subject: "synthetic", Limit: 1})
			if err != nil || len(page.Messages) != 1 {
				t.Errorf("concurrent search: %+v %v", page, err)
				return
			}
			if msg, err := service.Read(t.Context(), account, ReadRequest{ID: page.Messages[0].ID}); err != nil || msg.Body != "Hello." {
				t.Errorf("concurrent read: %+v %v", msg, err)
			}
		})
	}
	work.Wait()
}

func BenchmarkIMAPSearch(b *testing.B) {
	config, roots := testTLS(b)
	account, _ := fixtureIMAP(b, "tls", nil, config)
	service := Service{tlsRoots: roots}
	request := SearchRequest{Subject: "synthetic", Limit: 1}
	b.Run("OnDemand", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if result, err := service.Search(b.Context(), account, request); err != nil || len(result.Messages) != 1 {
				b.Fatalf("search: %+v %v", result, err)
			}
		}
	})
	b.Run("Reuse32", func(b *testing.B) {
		b.ReportAllocs()
		var closeClient func()
		var client *imapclient.Client
		defer func() {
			if closeClient != nil {
				closeClient()
			}
		}()
		ctx := b.Context()
		criteria, err := searchCriteria(request)
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for b.Loop() {
			if count%32 == 0 {
				if closeClient != nil {
					closeClient()
				}
				client, closeClient, err = service.imapConnect(ctx, account.IMAP)
				if err != nil {
					b.Fatal(err)
				}
			}
			count++
			box, err := selectFolder(ctx, client, "INBOX", true)
			if err != nil {
				b.Fatal(err)
			}
			uids, err := searchUIDs(ctx, client, criteria, 2)
			if err != nil {
				b.Fatal(err)
			}
			key := messageKey{Scope: accountScope(account), Folder: "INBOX", Validity: box.UIDValidity}
			if messages, err := fetchSummaries(ctx, client, key, uids); err != nil || len(messages) != 1 {
				b.Fatalf("search: %+v %v", messages, err)
			}
		}
	})
}

func BenchmarkIMAPRead(b *testing.B) {
	config, roots := testTLS(b)
	account, _ := fixtureIMAP(b, "tls", nil, config)
	service := Service{tlsRoots: roots}
	page, err := service.Search(b.Context(), account, SearchRequest{Limit: 1})
	if err != nil || len(page.Messages) != 1 {
		b.Fatalf("seed lookup: %+v %v", page, err)
	}
	request := ReadRequest{ID: page.Messages[0].ID}
	b.ReportAllocs()
	for b.Loop() {
		if message, err := service.Read(b.Context(), account, request); err != nil || message.Body != "Café." {
			b.Fatalf("read: %+v %v", message, err)
		}
	}
}

func TestReplyAndForward(t *testing.T) {
	config, roots := testTLS(t)
	account, user := fixtureIMAP(t, "tls", nil, config)
	raw := strings.Replace(multipartMail, "To: operator@example.test\r\n", "Reply-To: team@example.test\r\nTo: operator@example.test\r\n", 1)
	if _, err := user.Append("INBOX", &literal{bytes.NewReader([]byte(raw))}, &imap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	submission, capture := fixtureSMTP(t, "tls", "accept", config)
	account.SMTP = submission
	service := Service{tlsRoots: roots}
	ctx := t.Context()
	page, err := service.Search(ctx, account, SearchRequest{Limit: 1})
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("reply source: %+v %v", page, err)
	}
	id := page.Messages[0].ID
	original, err := service.Read(ctx, account, ReadRequest{ID: id})
	if err != nil || !slices.Equal(original.ReplyTo, []string{"team@example.test"}) {
		t.Fatalf("reply destination: %+v %v", original, err)
	}
	result, err := service.Reply(ctx, account, ReplyRequest{ID: id, Text: "Thanks for the note.", ReplyAll: true})
	if err != nil || result.Status != "accepted" {
		t.Fatalf("reply submission: %+v %v", result, err)
	}
	reply := captureMessage(t, capture)
	if !slices.Equal(reply.to, []string{"team@example.test", "friend@example.test"}) ||
		!strings.Contains(reply.data, "In-Reply-To: <child@example.test>") ||
		!strings.Contains(reply.data, "References: <root@example.test> <child@example.test>") {
		t.Fatalf("reply recipients or threading headers: %+v", reply)
	}
	result, err = service.Forward(ctx, account, ForwardRequest{ID: id, To: []string{"another@example.test"}, Text: "For reference."})
	if err != nil || result.Status != "accepted" {
		t.Fatalf("forward submission: %+v %v", result, err)
	}
	forwarded := captureMessage(t, capture)
	if !slices.Equal(forwarded.to, []string{"another@example.test"}) ||
		!strings.Contains(forwarded.data, "Forwarded message") || strings.Contains(forwarded.data, "AAEC/w==") {
		t.Fatalf("forward address or body: %+v", forwarded)
	}
}
