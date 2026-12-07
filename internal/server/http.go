package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alexferrari88/email-mcp-core/internal/config"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// NewHTTP serves a single trusted operator, authenticating each MCP request.
func NewHTTP(ctx context.Context, cfg config.Config, server *mcp.Server) (http.Handler, error) {
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless: true, JSONResponse: true, MaxRequestBodyBytes: config.MaxRequestBytes,
			PropagateRequestCancellation: true,
			// The outer handler checks Host against the operator's allowlist and
			// also handles the loopback reverse-proxy case.
			DisableLocalhostProtection: true,
		})
	mux := http.NewServeMux()

	if cfg.HTTP.OAuth != nil {
		verifier, err := discoverVerifier(ctx, *cfg.HTTP.OAuth, providerClient())
		if err != nil {
			return nil, err
		}
		registerOAuth(mux, *cfg.HTTP.OAuth, verifier, transport)
	} else {
		mux.Handle(config.MCPPath, auth.RequireBearerToken(staticVerifier(cfg.BearerToken),
			&auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(transport))
	}
	slots := make(chan struct{}, cfg.Limits.MaxConcurrent*2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		host := r.Host
		if splitHost, _, err := net.SplitHostPort(host); err == nil {
			host = splitHost
		}
		if !cfg.HTTP.AllowsHost(host) || len(r.Header.Values("Origin")) != 0 {
			http.Error(w, "untrusted Host or Origin", http.StatusForbidden)
			return
		}
		if len(r.Header.Values("Authorization")) > 1 {
			http.Error(w, "invalid authorization header", http.StatusBadRequest)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "request capacity reached", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func staticVerifier(token string) auth.TokenVerifier {
	expected := sha256.Sum256([]byte(token))
	return func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		supplied := sha256.Sum256([]byte(token))
		if token == "" || subtle.ConstantTimeCompare(supplied[:], expected[:]) != 1 {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: "operator"}, nil
	}
}

func registerOAuth(mux *http.ServeMux, o config.OAuth, verifier auth.TokenVerifier, transport http.Handler) {
	u, _ := url.Parse(o.Resource) // validated during configuration loading
	u.Path = config.ResourcePath
	opts := &auth.RequireBearerTokenOptions{ResourceMetadataURL: u.String(), Scopes: []string{o.Scope}}
	mux.Handle(config.MCPPath, auth.RequireBearerToken(verifier, opts)(transport))
	metadata := oauthex.ProtectedResourceMetadata{
		Resource: o.Resource, AuthorizationServers: []string{o.Issuer},
		ScopesSupported: []string{o.Scope}, BearerMethodsSupported: []string{"header"},
	}
	mux.HandleFunc("GET "+config.ResourcePath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(metadata)
	})
}

var accessSigningAlgs = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512,
	jose.ES256, jose.ES384, jose.ES512, jose.EdDSA,
}

func discoverVerifier(ctx context.Context, o config.OAuth, client *http.Client) (auth.TokenVerifier, error) {
	discoveryCtx, cancel := context.WithTimeout(oidc.ClientContext(ctx, client), 8*time.Second)
	defer cancel()
	provider, err := oidc.NewProvider(discoveryCtx, o.Issuer)
	if err != nil {
		return nil, errors.New("cannot discover configured OAuth issuer over HTTPS")
	}
	algs := make([]string, 0, len(accessSigningAlgs))
	for _, alg := range accessSigningAlgs {
		algs = append(algs, string(alg))
	}
	verifier := provider.VerifierContext(oidc.ClientContext(ctx, client), &oidc.Config{
		ClientID: o.Resource, SupportedSigningAlgs: algs,
	})
	return func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		parsed, err := jose.ParseSignedCompact(token, accessSigningAlgs)
		if err != nil || len(parsed.Signatures) != 1 {
			return nil, auth.ErrInvalidToken
		}
		typ := parsed.Signatures[0].Protected.ExtraHeaders[jose.HeaderType]
		if typ != "at+jwt" && typ != "application/at+jwt" {
			return nil, auth.ErrInvalidToken
		}
		verified, err := verifier.Verify(ctx, token)
		if err != nil || verified.Issuer != o.Issuer || verified.Subject != o.Subject {
			return nil, auth.ErrInvalidToken
		}
		var claims struct {
			Scope     string `json:"scope"`
			ClientID  string `json:"client_id"`
			JTI       string `json:"jti"`
			IssuedAt  int64  `json:"iat"`
			NotBefore int64  `json:"nbf"`
		}
		if err := verified.Claims(&claims); err != nil || claims.ClientID == "" || claims.JTI == "" ||
			claims.IssuedAt <= 0 || claims.IssuedAt > time.Now().Add(time.Minute).Unix() ||
			claims.NotBefore > time.Now().Unix() {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{
			UserID: verified.Subject, Expiration: verified.Expiry, Scopes: strings.Fields(claims.Scope),
		}, nil
	}, nil
}

func providerClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: httpsTransport{http.DefaultTransport},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

type httpsTransport struct{ transport http.RoundTripper }

func (t httpsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.User != nil {
		return nil, errors.New("OAuth discovery and JWKS require HTTPS")
	}
	return t.transport.RoundTrip(req)
}
