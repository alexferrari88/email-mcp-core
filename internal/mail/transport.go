package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"mime"
	"net"
	"strconv"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/charset"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
)

const networkTimeout = 30 * time.Second

// boundConn constrains library deadlines and the total server response even when
// a peer supplies unexpectedly large headers, literal sizes, or search results.
type boundConn struct {
	net.Conn
	deadline  time.Time
	remaining int
}

func (c *boundConn) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		return 0, safe("mail response exceeded its wire limit")
	}
	n, err := c.Conn.Read(p[:min(len(p), c.remaining)])
	c.remaining -= n
	return n, err
}

func (c *boundConn) clamp(deadline time.Time) time.Time {
	if deadline.IsZero() || deadline.After(c.deadline) {
		return c.deadline
	}
	return deadline
}

func (c *boundConn) SetDeadline(t time.Time) error { return c.Conn.SetDeadline(c.clamp(t)) }
func (c *boundConn) SetReadDeadline(t time.Time) error {
	return c.Conn.SetReadDeadline(c.clamp(t))
}
func (c *boundConn) SetWriteDeadline(t time.Time) error {
	return c.Conn.SetWriteDeadline(c.clamp(t))
}

func dial(ctx context.Context, endpoint Endpoint, limit int) (net.Conn, func(), error) {
	deadline := time.Now().Add(networkTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(endpoint.Host, strconv.Itoa(endpoint.Port)))
	if err != nil {
		return nil, nil, err
	}
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	return &boundConn{Conn: conn, deadline: deadline, remaining: limit}, func() {
		stop()
		conn.Close()
	}, nil
}

func (s Service) tlsConfig(endpoint Endpoint) *tls.Config {
	return &tls.Config{ServerName: endpoint.Host, MinVersion: tls.VersionTLS12, RootCAs: s.tlsRoots}
}

func (s Service) imapConnect(ctx context.Context, endpoint Endpoint) (*imapclient.Client, func(), error) {
	if endpoint.TLS != "tls" && endpoint.TLS != "starttls" {
		return nil, nil, safe("IMAP requires TLS or STARTTLS")
	}
	conn, release, err := dial(ctx, endpoint, s.messageLimit()+(2<<20))
	if err != nil {
		return nil, nil, stage(ctx, "IMAP connection failed", err)
	}
	cfg := s.tlsConfig(endpoint)
	opts := &imapclient.Options{TLSConfig: cfg, WordDecoder: &mime.WordDecoder{CharsetReader: charset.Reader}}
	var client *imapclient.Client
	if endpoint.TLS == "starttls" {
		client, err = imapclient.NewStartTLS(conn, opts)
	} else {
		secure := tls.Client(conn, cfg)
		if err = secure.HandshakeContext(ctx); err == nil {
			client = imapclient.New(secure, opts)
		}
	}
	if err != nil {
		release()
		return nil, nil, stage(ctx, "IMAP TLS negotiation failed", err)
	}
	closeClient := func() {
		release()
		client.Close()
	}
	if client.Caps().Has(imap.AuthCap(sasl.Plain)) {
		err = client.Authenticate(sasl.NewPlainClient("", endpoint.Username, endpoint.Password))
	} else {
		err = client.Login(endpoint.Username, endpoint.Password).Wait()
	}
	if err != nil {
		closeClient()
		return nil, nil, stage(ctx, "IMAP authentication failed", err)
	}
	return client, closeClient, nil
}

func (s Service) smtpConnect(ctx context.Context, endpoint Endpoint) (*smtp.Client, func(), error) {
	if endpoint.TLS != "tls" && endpoint.TLS != "starttls" {
		return nil, nil, safe("SMTP requires TLS or STARTTLS")
	}
	conn, release, err := dial(ctx, endpoint, 1<<20)
	if err != nil {
		return nil, nil, stage(ctx, "SMTP connection failed", err)
	}
	cfg := s.tlsConfig(endpoint)
	var client *smtp.Client
	if endpoint.TLS == "starttls" {
		client, err = smtp.NewClientStartTLS(conn, cfg)
	} else {
		secure := tls.Client(conn, cfg)
		if err = secure.HandshakeContext(ctx); err == nil {
			client = smtp.NewClient(secure)
		}
	}
	if err != nil {
		release()
		return nil, nil, stage(ctx, "SMTP TLS negotiation failed", err)
	}
	if err := client.Hello("localhost"); err != nil {
		release()
		return nil, nil, stage(ctx, "SMTP greeting over TLS failed", err)
	}
	var auth sasl.Client
	switch {
	case client.SupportsAuth(sasl.Plain):
		auth = sasl.NewPlainClient("", endpoint.Username, endpoint.Password)
	case client.SupportsAuth(sasl.Login):
		auth = sasl.NewLoginClient(endpoint.Username, endpoint.Password)
	default:
		release()
		return nil, nil, stage(ctx, "SMTP did not offer password authentication over TLS", nil)
	}
	if err := client.Auth(auth); err != nil {
		release()
		return nil, nil, stage(ctx, "SMTP authentication failed", err)
	}
	return client, release, nil
}

// stage retains context cancellation while suppressing peer-supplied error text.
func stage(ctx context.Context, label string, err error) error {
	if ctx.Err() != nil {
		return publicError{label, ctx.Err()}
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return publicError{label, context.DeadlineExceeded}
	}
	return safe(label)
}

func (s Service) messageLimit() int {
	if s.MaxMessageBytes <= 0 {
		return 2 << 20
	}
	return s.MaxMessageBytes
}

func (s Service) bodyLimit() int {
	if s.MaxBodyBytes <= 0 {
		return 12000
	}
	return s.MaxBodyBytes
}

func (s Service) attachmentLimit() int {
	if s.MaxAttachmentBytes <= 0 {
		return 64 << 10
	}
	return s.MaxAttachmentBytes
}

func (s Service) recipientLimit() int {
	if s.MaxRecipients <= 0 {
		return 10
	}
	return s.MaxRecipients
}

func (s Service) Doctor(ctx context.Context, account Account, checkSMTP bool) error {
	_, closeIMAP, err := s.imapConnect(ctx, account.IMAP)
	if err != nil {
		return err
	}
	closeIMAP()
	if !checkSMTP {
		return nil
	}
	_, closeSMTP, err := s.smtpConnect(ctx, account.SMTP)
	if err == nil {
		closeSMTP()
	}
	return err
}
