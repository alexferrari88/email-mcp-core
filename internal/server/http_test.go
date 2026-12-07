package server

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexferrari88/email-mcp-core/internal/config"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestOAuthResourceServer(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := jose.JSONWebKey{Key: &key.PublicKey, KeyID: "test-key", Algorithm: "RS256", Use: "sig"}
	issuerMux := http.NewServeMux()
	issuer := httptest.NewTLSServer(issuerMux)
	defer issuer.Close()
	issuerMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer.URL, "jwks_uri": issuer.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	issuerMux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{publicKey}})
	})
	o := config.OAuth{Issuer: issuer.URL, Resource: "https://mail.example.net/mcp", Subject: "operator-id", Scope: "email.mcp"}
	verifier, err := discoverVerifier(t.Context(), o, issuer.Client())
	if err != nil {
		t.Fatal(err)
	}
	resource := http.NewServeMux()
	registerOAuth(resource, o, verifier, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	w := httptest.NewRecorder()
	resource.ServeHTTP(w, httptest.NewRequest(http.MethodGet, config.ResourcePath, nil))
	var metadata struct {
		Resource string   `json:"resource"`
		Issuers  []string `json:"authorization_servers"`
		Scopes   []string `json:"scopes_supported"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &metadata) != nil ||
		metadata.Resource != o.Resource || len(metadata.Issuers) != 1 || metadata.Issuers[0] != o.Issuer ||
		len(metadata.Scopes) != 1 || metadata.Scopes[0] != o.Scope {
		t.Fatalf("unexpected OAuth discovery document: %d %s", w.Code, w.Body)
	}

	now := time.Now()
	for _, tc := range []struct {
		name, typ, iss, aud, sub, scope string
		expires, notBefore              time.Time
		want                            int
	}{
		{"valid", "at+jwt", o.Issuer, o.Resource, o.Subject, o.Scope, now.Add(time.Hour), now, 204},
		{"missing token", "", "", "", "", "", now, now, 401},
		{"ID token", "JWT", o.Issuer, o.Resource, o.Subject, o.Scope, now.Add(time.Hour), now, 401},
		{"wrong issuer", "at+jwt", "https://other.example.net", o.Resource, o.Subject, o.Scope, now.Add(time.Hour), now, 401},
		{"wrong audience", "at+jwt", o.Issuer, "https://other.example.net/mcp", o.Subject, o.Scope, now.Add(time.Hour), now, 401},
		{"wrong owner", "at+jwt", o.Issuer, o.Resource, "another-id", o.Scope, now.Add(time.Hour), now, 401},
		{"missing scope", "at+jwt", o.Issuer, o.Resource, o.Subject, "other.scope", now.Add(time.Hour), now, 403},
		{"expired", "at+jwt", o.Issuer, o.Resource, o.Subject, o.Scope, now.Add(-time.Hour), now, 401},
		{"premature", "at+jwt", o.Issuer, o.Resource, o.Subject, o.Scope, now.Add(time.Hour), now.Add(time.Second * 30), 401},
		{"wrong signature", "at+jwt", o.Issuer, o.Resource, o.Subject, o.Scope, now.Add(time.Hour), now, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, config.MCPPath, nil)
			if tc.typ != "" {
				signingKey := key
				if tc.name == "wrong signature" {
					signingKey, err = rsa.GenerateKey(rand.Reader, 2048)
					if err != nil {
						t.Fatal(err)
					}
				}
				signer, err := jose.NewSigner(
					jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: signingKey, KeyID: publicKey.KeyID}},
					(&jose.SignerOptions{}).WithType(jose.ContentType(tc.typ)),
				)
				if err != nil {
					t.Fatal(err)
				}
				token, err := jwt.Signed(signer).Claims(map[string]any{
					"iss": tc.iss, "aud": tc.aud, "sub": tc.sub, "scope": tc.scope, "exp": tc.expires.Unix(),
					"iat": now.Unix(), "nbf": tc.notBefore.Unix(), "jti": "fixture-jti", "client_id": "fixture-client",
				}).Serialize()
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			resource.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("wanted %d, got %d: %s", tc.want, w.Code, w.Body)
			}
			if tc.want == 401 && !strings.Contains(w.Header().Get("WWW-Authenticate"),
				`resource_metadata="https://mail.example.net`+config.ResourcePath+`"`) {
				t.Fatalf("missing protected resource discovery challenge")
			}
		})
	}
}
