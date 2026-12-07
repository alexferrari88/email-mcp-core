package config

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	mailcore "github.com/alexferrari88/email-mcp-core/internal/mail"
)

const (
	MCPPath           = "/mcp"
	ResourcePath      = "/.well-known/oauth-protected-resource" + MCPPath
	MaxRequestBytes   = 8 << 20
	maxConfigBytes    = 64 << 10
	maxCredentialSize = 4096
)

type Settings struct {
	Accounts []Account `json:"accounts"`
	HTTP     *HTTP     `json:"http"`
	Limits   Limits    `json:"limits"`
}

type Account struct {
	ID           string      `json:"id"`
	Address      string      `json:"address"`
	IMAP         Endpoint    `json:"imap"`
	SMTP         *Endpoint   `json:"smtp"`
	Permissions  Permissions `json:"permissions"`
	DraftsFolder string      `json:"drafts_folder"`
	SentFolder   string      `json:"sent_folder"`
	SaveSent     bool        `json:"save_sent"`
}

type Endpoint struct {
	Host         string `json:"host"`
	Port         int    `json:"port"`
	TLS          string `json:"tls"`
	Username     string `json:"username"`
	PasswordEnv  string `json:"password_env"`
	PasswordFile string `json:"password_file"`
}

type Permissions struct {
	Draft  bool `json:"draft,omitempty"`
	Send   bool `json:"send,omitempty"`
	Update bool `json:"update,omitempty"`
}

type HTTP struct {
	Listen          string   `json:"listen"`
	AllowedHosts    []string `json:"allowed_hosts"`
	BehindProxy     bool     `json:"behind_proxy"`
	TLSCertFile     string   `json:"tls_cert_file"`
	TLSKeyFile      string   `json:"tls_key_file"`
	BearerTokenEnv  string   `json:"bearer_token_env"`
	BearerTokenFile string   `json:"bearer_token_file"`
	OAuth           *OAuth   `json:"oauth"`
}

type OAuth struct {
	Issuer   string `json:"issuer"`
	Resource string `json:"resource"`
	Subject  string `json:"subject"`
	Scope    string `json:"scope"`
}

type Limits struct {
	OperationSeconds   int `json:"operation_seconds"`
	MaxConcurrent      int `json:"max_concurrent"`
	MaxMessageBytes    int `json:"max_message_bytes"`
	MaxBodyBytes       int `json:"max_body_bytes"`
	MaxAttachmentBytes int `json:"max_attachment_bytes"`
	MaxRecipients      int `json:"max_recipients"`
	SendInterval       int `json:"send_interval_seconds"`
}

type Mailbox struct {
	Account     mailcore.Account
	Permissions Permissions
	HasSMTP     bool
}

type Config struct {
	Mailboxes   []Mailbox
	HTTP        HTTP
	Limits      Limits
	BearerToken string
}

type Mode uint8

const (
	Stdio Mode = iota
	Serve
	Doctor
)

func Load(path string, mode Mode) (Config, error) {
	file, err := protectedFile(path, maxConfigBytes)
	if err != nil {
		return Config{}, fmt.Errorf("config file: %w", err)
	}
	out := Settings{}
	dec := json.NewDecoder(strings.NewReader(file))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		// JSON diagnostics can contain attacker-controlled keys or string values.
		return Config{}, errors.New("config must be valid JSON with documented fields and value types")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return Config{}, errors.New("config must contain exactly one JSON document")
	}
	return out.resolve(mode)
}

var (
	accountIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$`)
	hostPattern      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)
	tokenPattern     = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+={0,2}$`)
	scopePattern     = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,80}$`)
)

func (s Settings) resolve(mode Mode) (Config, error) {
	if len(s.Accounts) < 1 || len(s.Accounts) > 32 {
		return Config{}, errors.New("configure between 1 and 32 accounts")
	}
	if err := s.Limits.defaults(); err != nil {
		return Config{}, err
	}
	cfg := Config{Limits: s.Limits}
	if s.HTTP != nil {
		cfg.HTTP = *s.HTTP
	}
	seen := make(map[string]bool)
	for i, account := range s.Accounts {
		if !accountIDPattern.MatchString(account.ID) || seen[account.ID] {
			return Config{}, fmt.Errorf("accounts[%d].id must be unique and use up to 32 ASCII letters, digits, hyphens or underscores", i)
		}
		seen[account.ID] = true
		resolved, err := account.resolve()
		if err != nil {
			return Config{}, fmt.Errorf("accounts[%d]: %w", i, err)
		}
		cfg.Mailboxes = append(cfg.Mailboxes, resolved)
	}
	if mode == Serve || s.HTTP != nil {
		// HTTP is validated separately from resolving its secrets for stdio.
		if err := cfg.HTTP.validate(); err != nil {
			return Config{}, err
		}
	}
	if (mode == Serve || mode == Doctor && s.HTTP != nil) && cfg.HTTP.OAuth == nil {
		var err error
		cfg.BearerToken, err = secret(cfg.HTTP.BearerTokenEnv, cfg.HTTP.BearerTokenFile)
		if err != nil {
			return Config{}, fmt.Errorf("http bearer token: %w", err)
		}
		if len(cfg.BearerToken) < 32 || !tokenPattern.MatchString(cfg.BearerToken) {
			return Config{}, errors.New("http bearer token must contain 32–4096 valid bearer-token characters")
		}
	}
	if mode == Doctor && cfg.HTTP.TLSCertFile != "" {
		if _, err := tls.LoadX509KeyPair(cfg.HTTP.TLSCertFile, cfg.HTTP.TLSKeyFile); err != nil {
			return Config{}, errors.New("cannot load configured HTTP certificate and key")
		}
	}
	return cfg, nil
}

func (a Account) resolve() (Mailbox, error) {
	if err := mailcore.ValidateSender(a.Address); err != nil {
		return Mailbox{}, errors.New("address must be one valid email address with an ASCII envelope")
	}
	if len(a.DraftsFolder) > 512 || len(a.SentFolder) > 512 ||
		strings.ContainsFunc(a.DraftsFolder+a.SentFolder, unicode.IsControl) {
		return Mailbox{}, errors.New("invalid mailbox folder override")
	}
	imap, err := a.IMAP.resolve(false)
	if err != nil {
		return Mailbox{}, fmt.Errorf("imap: %w", err)
	}
	smtp := mailcore.Endpoint{}
	if a.SMTP != nil {
		smtp, err = a.SMTP.resolve(true)
		if err != nil {
			return Mailbox{}, fmt.Errorf("smtp: %w", err)
		}
	} else if a.Permissions.Send {
		return Mailbox{}, errors.New("send permission requires an SMTP endpoint")
	}
	if a.SaveSent && !a.Permissions.Send {
		return Mailbox{}, errors.New("save_sent requires send permission")
	}

	return Mailbox{
		Account: mailcore.Account{ID: a.ID, Address: a.Address, IMAP: imap, SMTP: smtp,
			DraftsFolder: a.DraftsFolder, SentFolder: a.SentFolder, SaveSent: a.SaveSent},
		Permissions: a.Permissions,
		HasSMTP:     a.SMTP != nil,
	}, nil
}

func (e Endpoint) resolve(smtp bool) (mailcore.Endpoint, error) {
	if e.TLS == "" {
		e.TLS = "tls"
	}
	if e.TLS != "tls" && e.TLS != "starttls" {
		return mailcore.Endpoint{}, errors.New("tls must be tls or starttls")
	}
	if e.Port == 0 {
		switch {
		case smtp && e.TLS == "tls":
			e.Port = 465
		case smtp:
			e.Port = 587
		case e.TLS == "tls":
			e.Port = 993
		default:
			e.Port = 143
		}
	}
	if !validHost(e.Host) || e.Port < 1 || e.Port > 65535 {
		return mailcore.Endpoint{}, errors.New("invalid host or port")
	}
	if e.Username == "" || len(e.Username) > 512 || strings.ContainsAny(e.Username, "\r\n\x00") {
		return mailcore.Endpoint{}, errors.New("invalid username")
	}
	password, err := secret(e.PasswordEnv, e.PasswordFile)
	if err != nil {
		return mailcore.Endpoint{}, fmt.Errorf("password: %w", err)
	}
	return mailcore.Endpoint{Host: e.Host, Port: e.Port, TLS: e.TLS, Username: e.Username, Password: password}, nil
}

func (h *HTTP) validate() error {
	if h.Listen == "" {
		h.Listen = "127.0.0.1:8080"
	}
	listenHost, listenPort, err := net.SplitHostPort(h.Listen)
	port, invalidPort := strconv.Atoi(listenPort)
	if err != nil || invalidPort != nil || port < 1 || port > 65535 ||
		(!strings.EqualFold(listenHost, "localhost") && net.ParseIP(listenHost) == nil) {
		return errors.New("http.listen must be an IP address (or localhost) with a port")
	}
	tls := h.TLSCertFile != "" && h.TLSKeyFile != ""
	if (h.TLSCertFile == "") != (h.TLSKeyFile == "") {
		return errors.New("http TLS needs both tls_cert_file and tls_key_file")
	}
	if !Loopback(listenHost) && ((!tls && !h.BehindProxy) || len(h.AllowedHosts) == 0) {
		return errors.New("a non-loopback HTTP listener requires TLS or behind_proxy and explicit allowed_hosts")
	}
	if len(h.AllowedHosts) > 32 {
		return errors.New("http.allowed_hosts accepts up to 32 hosts")
	}
	for i, host := range h.AllowedHosts {
		if !validHost(host) {
			return errors.New("http.allowed_hosts must contain hostnames or IPs without ports")
		}
		h.AllowedHosts[i] = strings.ToLower(host)
	}
	bearer := h.BearerTokenEnv != "" || h.BearerTokenFile != ""
	if bearer == (h.OAuth != nil) || h.BearerTokenEnv != "" && h.BearerTokenFile != "" {
		return errors.New("http requires exactly one bearer_token_env, bearer_token_file or oauth configuration")
	}
	if h.OAuth != nil {
		o := h.OAuth
		_, issuerOK := httpsURL(o.Issuer)
		resource, resourceOK := httpsURL(o.Resource)
		if !issuerOK || !resourceOK || resource.Path != MCPPath || resource.EscapedPath() != MCPPath {
			return errors.New("http.oauth needs an HTTPS issuer and an HTTPS resource URL ending in /mcp")
		}
		if !h.AllowsHost(resource.Hostname()) {
			return errors.New("http.oauth resource hostname must appear in http.allowed_hosts")
		}
		if strings.TrimSpace(o.Subject) != o.Subject || o.Subject == "" || len(o.Subject) > 255 {
			return errors.New("http.oauth.subject must identify the trusted operator")
		}
		if o.Scope == "" {
			o.Scope = "email.mcp"
		}
		if !scopePattern.MatchString(o.Scope) {
			return errors.New("http.oauth.scope must contain one scope name")
		}
	}
	return nil
}

func httpsURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	return u, err == nil && u.Scheme == "https" && validHost(u.Hostname()) &&
		u.User == nil && u.RawQuery == "" && !u.ForceQuery && !strings.Contains(raw, "#")
}

func validHost(host string) bool {
	return hostPattern.MatchString(host) || net.ParseIP(host) != nil
}

func Loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func (h HTTP) AllowsHost(host string) bool {
	if Loopback(host) {
		return true
	}
	for _, allowed := range h.AllowedHosts {
		if strings.EqualFold(host, allowed) {
			return true
		}
	}
	return false
}

func (l *Limits) defaults() error {
	fields := []struct {
		name     string
		value    *int
		fallback int
		ceiling  int
	}{
		{"operation_seconds", &l.OperationSeconds, 20, 120},
		{"max_concurrent", &l.MaxConcurrent, 4, 16},
		{"max_message_bytes", &l.MaxMessageBytes, 2 << 20, 8 << 20},
		{"max_body_bytes", &l.MaxBodyBytes, 12 << 10, 128 << 10},
		{"max_attachment_bytes", &l.MaxAttachmentBytes, 64 << 10, 512 << 10},
		{"max_recipients", &l.MaxRecipients, 10, 50},
		{"send_interval_seconds", &l.SendInterval, 15, 3600},
	}
	for _, field := range fields {
		if *field.value == 0 {
			*field.value = field.fallback
		}
		if *field.value < 1 || *field.value > field.ceiling {
			return fmt.Errorf("limits.%s must be between 1 and %d", field.name, field.ceiling)
		}
	}
	if l.MaxBodyBytes > l.MaxMessageBytes || l.MaxAttachmentBytes > l.MaxMessageBytes {
		return errors.New("body and attachment byte limits must fit within max_message_bytes")
	}
	return nil
}

func secret(env, path string) (string, error) {
	if (env == "") == (path == "") {
		return "", errors.New("select exactly one environment variable or secret file")
	}
	var value string
	if path != "" {
		contents, err := protectedFile(path, maxCredentialSize)
		if err != nil {
			return "", err
		}
		value = strings.TrimSuffix(contents, "\n")
		if value != contents {
			value = strings.TrimSuffix(value, "\r")
		}
	} else {
		value = os.Getenv(env)
	}
	if value == "" || len(value) > maxCredentialSize || strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("missing or invalid secret")
	}
	return value, nil
}

func protectedFile(path string, maxBytes int) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("cannot open a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("cannot open file")
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(maxBytes) {
		return "", errors.New("invalid file type or size")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("remove group and other access (chmod 600 or 400)")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || len(data) > maxBytes {
		return "", errors.New("cannot read file within size limit")
	}
	return string(data), nil
}
