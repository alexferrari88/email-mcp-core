package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const sample = `{"accounts":[{"id":"personal","address":"Me <me@example.net>","imap":{"host":"mail.example.net","username":"me@example.net","password_env":"TEST_MAIL_PASSWORD"}}]}`

func loadText(t *testing.T, data string, serving bool) (Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	mode := Stdio
	if serving {
		mode = Serve
	}
	return Load(p, mode)
}

func TestReadOnlyDefaults(t *testing.T) {
	t.Setenv("TEST_MAIL_PASSWORD", "test fixture")
	got, err := loadText(t, sample, false)
	if err != nil {
		t.Fatal(err)
	}
	box := got.Mailboxes[0]
	if box.Permissions != (Permissions{}) || box.HasSMTP || box.Account.IMAP.Port != 993 || box.Account.IMAP.TLS != "tls" {
		t.Fatalf("unexpected defaults for read-only mode")
	}
}

func TestRejectInvalidSettings(t *testing.T) {
	t.Setenv("TEST_MAIL_PASSWORD", "test fixture")
	t.Setenv("TEST_MCP_BEARER", strings.Repeat("x", 43))
	httpConfig := func(http string) string { return strings.TrimSuffix(sample, "}") + `,"http":` + http + "}" }
	for _, tc := range []struct {
		name, data, want string
		serving          bool
	}{
		{"unknown key", strings.Replace(sample, "password_env", "password", 1), "documented fields", false},
		{"trailing data", sample + "{}", "exactly one", false},
		{"no auth", sample, "exactly one", true},
		{"wrong auth combinations", httpConfig(`{"bearer_token_env":"TEST_MCP_BEARER","bearer_token_file":"abc"}`), "exactly one", true},
		{"remote plaintext", httpConfig(`{"listen":"0.0.0.0:8080","allowed_hosts":["mail.example.net"],"bearer_token_env":"TEST_MCP_BEARER"}`), "non-loopback", true},
		{"remote missing host", httpConfig(`{"listen":"0.0.0.0:8080","behind_proxy":true,"bearer_token_env":"TEST_MCP_BEARER"}`), "non-loopback", true},
		{"OAuth missing subject", httpConfig(`{"allowed_hosts":["mail.example.net"],"oauth":{"issuer":"https://auth.example.net","resource":"https://mail.example.net/mcp"}}`), "subject", true},
		{"OAuth resource mismatch", httpConfig(`{"oauth":{"issuer":"https://auth.example.net","resource":"https://mail.example.net/mcp","subject":"id"}}`), "hostname", true},
		{"plaintext IMAP", strings.Replace(sample, `"host":`, `"tls":"none","host":`, 1), "tls must be", false},
		{"send without SMTP", strings.Replace(sample, `"imap":`, `"permissions":{"send":true},"imap":`, 1), "SMTP", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadText(t, tc.data, tc.serving)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted error containing %q, got %v", tc.want, err)
			}
		})
	}
	got, err := loadText(t, httpConfig(`{"bearer_token_env":"TEST_MCP_BEARER"}`), true)
	if err != nil || got.HTTP.Listen != "127.0.0.1:8080" || len(got.BearerToken) != 43 {
		t.Fatalf("static HTTP config failed: %v", err)
	}
}

func TestProtectedSecretFiles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte("my test password\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := secret("", p); err != nil || got != "my test password" {
		t.Fatalf("failed to read the test secret: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := secret("", p); err == nil {
			t.Fatal("accepted file with group or other access")
		}
	}
}

func TestDoctorValidatesConfiguredHTTPSecret(t *testing.T) {
	t.Setenv("TEST_MAIL_PASSWORD", "test fixture")
	t.Setenv("TEST_MCP_BEARER", "")
	data := strings.TrimSuffix(sample, "}") + `,"http":{"bearer_token_env":"TEST_MCP_BEARER"}}`
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p, Stdio); err != nil {
		t.Fatalf("stdio needed unrelated HTTP credentials: %v", err)
	}
	if _, err := Load(p, Doctor); err == nil || !strings.Contains(err.Error(), "bearer token") {
		t.Fatalf("doctor reported OK with a missing HTTP bearer token: %v", err)
	}
}
