package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexferrari88/email-mcp-core/internal/config"
	"github.com/alexferrari88/email-mcp-core/internal/mail"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func testSettings() config.Config {
	return config.Config{
		Mailboxes: []config.Mailbox{{Account: mail.Account{ID: "read-only"}}},
		Limits: config.Limits{
			OperationSeconds: 2, MaxConcurrent: 2, MaxMessageBytes: 2 << 20,
			MaxBodyBytes: 12 << 10, MaxAttachmentBytes: 64 << 10, MaxRecipients: 10, SendInterval: 15,
		},
		BearerToken: "fixture-0000-fixture-0000-fixture-0000",
	}
}

func testClient() *mcp.Client {
	return mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
}

func TestCatalogAndPermissions(t *testing.T) {
	cfg := testSettings()
	cfg.Mailboxes = append(cfg.Mailboxes, config.Mailbox{
		Account: mail.Account{ID: "editor"}, Permissions: config.Permissions{Draft: true, Send: true, Update: true},
	})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ss, err := NewTools(cfg, "test").Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	session, err := testClient().Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	got, err := session.ListTools(ctx, nil)
	if err != nil || len(got.Tools) != 11 {
		t.Fatalf("expected 11 tools: %v, %v", got, err)
	}
	for _, tool := range got.Tools {
		switch tool.Name {
		case "send_email", "create_draft", "reply_email", "forward_email", "update_email":
			if tool.Annotations.ReadOnlyHint ||
				*tool.Annotations.DestructiveHint != (tool.Name == "update_email") {
				t.Fatalf("incorrect write annotations for %s", tool.Name)
			}
		default:
			if !tool.Annotations.ReadOnlyHint {
				t.Fatalf("incorrect read annotations for %s", tool.Name)
			}
		}
	}
	list, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_accounts"})
	if err != nil || list.IsError || list.StructuredContent != nil || len(list.Content) != 1 {
		t.Fatalf("expected a single nonduplicated result: %v, %v", list, err)
	}
	var info accountList
	if err := json.Unmarshal([]byte(list.Content[0].(*mcp.TextContent).Text), &info); err != nil || len(info.Accounts) != 2 {
		t.Fatalf("invalid account result: %v", err)
	}
	for _, tc := range []struct {
		name      string
		arguments map[string]any
	}{
		{"send_email", map[string]any{"account": "read-only", "to": []string{"me@example.net"}, "subject": "hi", "text": "test"}},
		{"create_draft", map[string]any{"account": "read-only", "to": []string{"me@example.net"}, "subject": "hi"}},
		{"update_email", map[string]any{"account": "read-only", "id": "test", "read": true}},
		{"reply_email", map[string]any{"account": "read-only", "id": "test", "text": "test"}},
		{"forward_email", map[string]any{"account": "read-only", "id": "test", "to": []string{"me@example.net"}}},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.arguments})
		if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "disabled") {
			t.Fatalf("expected permission denial for %s: %v %v", tc.name, result, err)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_folders"})
	if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "select a configured account") {
		t.Fatalf("expected explicit account selection: %v %v", result, err)
	}
}

type authorizedTransport struct {
	base  http.RoundTripper
	token string
}

func (a authorizedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header.Set("Authorization", "Bearer "+a.token)
	return a.base.RoundTrip(out)
}

func TestHTTPProtocolAndBoundary(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg := testSettings()
	handler, err := NewHTTP(ctx, cfg, NewTools(cfg, "test"))
	if err != nil {
		t.Fatal(err)
	}
	testServer := httptest.NewServer(handler)
	defer testServer.Close()
	client := &http.Client{Transport: authorizedTransport{http.DefaultTransport, cfg.BearerToken}}
	session, err := testClient().Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: testServer.URL + config.MCPPath, HTTPClient: client, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	catalog, err := session.ListTools(ctx, nil)
	if err != nil || len(catalog.Tools) != 6 {
		t.Fatalf("expected six default tools: %v %v", catalog, err)
	}
	got, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_accounts"})
	if err != nil || got.IsError || !strings.Contains(got.Content[0].(*mcp.TextContent).Text, "read-only") {
		t.Fatalf("expected list_accounts result: %v %v", got, err)
	}

	for _, tc := range []struct {
		name, host, origin, bearer, path string
		want                             int
	}{
		{"missing token", "localhost:8080", "", "", config.MCPPath, 401},
		{"wrong token", "localhost:8080", "", "invalid", config.MCPPath, 401},
		{"untrusted Host", "evil.example.net", "", cfg.BearerToken, config.MCPPath, 403},
		{"untrusted Origin", "localhost:8080", "https://evil.example.net", cfg.BearerToken, config.MCPPath, 403},
		{"no static metadata", "localhost:8080", "", "", config.ResourcePath, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Host = tc.host
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("wanted %d, got %d", tc.want, w.Code)
			}
		})
	}
}

func TestSendReservation(t *testing.T) {
	ts := toolset{interval: time.Hour, sends: make(map[string]sendWindow)}
	if !ts.reserveSend("first") || ts.reserveSend("first") || !ts.reserveSend("second") {
		t.Fatal("send reservation failed")
	}
	ts.releaseSend("first")
	if ts.reserveSend("first") {
		t.Fatal("release cleared the send interval")
	}
	ws := ts.sends["first"]
	ws.next = time.Now().Add(-time.Hour)
	ts.sends["first"] = ws
	if !ts.reserveSend("first") {
		t.Fatal("expired interval still blocked sending")
	}
}
