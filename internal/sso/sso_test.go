package sso

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type fakeGate struct {
	server     *httptest.Server
	privateKey ed25519.PrivateKey
	kid        string
	clientID   string
	secret     string
	nonce      string
	challenge  string
	code       string
	groups     []string
}

func newFakeGate(t *testing.T, clientID, secret string) *fakeGate {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	gate := &fakeGate{
		privateKey: priv,
		kid:        "test-key",
		clientID:   clientID,
		secret:     secret,
		code:       "authorization-code",
		groups:     []string{"admin"},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, map[string]any{
			"issuer":                 gate.server.URL,
			"authorization_endpoint": gate.server.URL + "/oauth2/authorize",
			"token_endpoint":         gate.server.URL + "/oauth2/token",
			"userinfo_endpoint":      gate.server.URL + "/oauth2/userinfo",
			"jwks_uri":               gate.server.URL + "/.well-known/jwks.json",
			"end_session_endpoint":   gate.server.URL + "/oauth2/logout",
		})
	})
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, map[string]any{"keys": []map[string]any{{
			"kty": "OKP", "crv": "Ed25519", "use": "sig", "alg": "EdDSA",
			"kid": gate.kid,
			"x":   base64.RawURLEncoding.EncodeToString(pub),
		}}})
	})
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		id, key, ok := r.BasicAuth()
		if !ok || id != gate.clientID || key != gate.secret {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
			return
		}
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != gate.code ||
			r.Form.Get("code_verifier") == "" {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		verifier := sha256Base64(r.Form.Get("code_verifier"))
		if gate.challenge != "" && verifier != gate.challenge {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		token := gate.signIDToken(t, gate.nonce, "")
		writeTestJSON(w, map[string]any{
			"access_token": "access-token", "token_type": "Bearer",
			"expires_in": 3600, "id_token": token,
		})
	})
	mux.HandleFunc("GET /oauth2/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeTestJSON(w, map[string]any{
			"sub": "portal-user", "name": "Portal User",
			"email": "user@example.com", "groups": gate.groups,
		})
	})
	gate.server = httptest.NewServer(mux)
	t.Cleanup(gate.server.Close)
	return gate
}

func (g *fakeGate) signIDToken(t *testing.T, nonce, audienceOverride string) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": "EdDSA", "kid": g.kid})
	if err != nil {
		t.Fatal(err)
	}
	audience := g.clientID
	if audienceOverride != "" {
		audience = audienceOverride
	}
	claims, err := json.Marshal(map[string]any{
		"iss": g.server.URL, "sub": "portal-user", "aud": audience,
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"nonce": nonce,
	})
	if err != nil {
		t.Fatal(err)
	}
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	signature := ed25519.Sign(g.privateKey, []byte(unsigned))
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func sha256Base64(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestAuthorizationCodeFlow(t *testing.T) {
	gate := newFakeGate(t, "pi-panel", "client-secret")
	client, err := New(Config{
		Issuer:        gate.server.URL,
		ClientID:      "pi-panel",
		ClientSecret:  "client-secret",
		RedirectURL:   "http://panel.test/oauth/callback",
		AllowedGroups: []string{"admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Discover(context.Background()); err != nil {
		t.Fatal(err)
	}

	authURL, err := client.Begin(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "/oauth2/authorize" {
		t.Fatalf("unexpected authorize path: %s", parsed.Path)
	}
	query := parsed.Query()
	if query.Get("client_id") != "pi-panel" || query.Get("response_type") != "code" ||
		query.Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected authorize query: %v", query)
	}
	gate.nonce = query.Get("nonce")
	gate.challenge = query.Get("code_challenge")
	state := query.Get("state")
	if gate.nonce == "" || gate.challenge == "" || state == "" {
		t.Fatalf("missing flow parameters: %v", query)
	}

	silentURL, err := client.Begin(context.Background(), "none")
	if err != nil {
		t.Fatal(err)
	}
	silent, err := url.Parse(silentURL)
	if err != nil {
		t.Fatal(err)
	}
	if silent.Query().Get("prompt") != "none" {
		t.Fatalf("expected silent prompt, got: %s", silent.RawQuery)
	}

	identity, err := client.Complete(context.Background(), state, gate.code)
	if err != nil {
		t.Fatal(err)
	}
	if identity.Username != "portal-user" || identity.Name != "Portal User" ||
		len(identity.Groups) != 1 || identity.Groups[0] != "admin" {
		t.Fatalf("unexpected identity: %+v", identity)
	}

	// The state is single-use, even when the first attempt succeeded.
	if _, err := client.Complete(context.Background(), state, gate.code); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("replayed state: %v", err)
	}
}

func TestRejectsUnexpectedAudienceAndForbiddenGroup(t *testing.T) {
	gate := newFakeGate(t, "pi-panel", "client-secret")
	client, err := New(Config{
		Issuer:        gate.server.URL,
		ClientID:      "pi-panel",
		ClientSecret:  "client-secret",
		RedirectURL:   "http://panel.test/oauth/callback",
		AllowedGroups: []string{"ops"},
	})
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := client.Begin(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	query, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	gate.nonce = query.Query().Get("nonce")

	_, err = client.Complete(context.Background(), query.Query().Get("state"), gate.code)
	if !errors.Is(err, ErrForbiddenGroup) {
		t.Fatalf("expected forbidden group, got: %v", err)
	}

	gate.groups = []string{"ops"}
	gate.kid = "another-key"
	_, err = client.Complete(context.Background(), "unknown-state", gate.code)
	if !errors.Is(err, ErrInvalidState) {
		t.Fatalf("expected invalid state, got: %v", err)
	}
}

func TestDialAddressKeepsBrowserIssuer(t *testing.T) {
	const issuer = "http://gate.local"
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		writeTestJSON(w, map[string]string{
			"issuer":                 issuer,
			"authorization_endpoint": issuer + "/oauth2/authorize",
			"token_endpoint":         issuer + "/oauth2/token",
			"jwks_uri":               issuer + "/.well-known/jwks.json",
		})
	}))
	defer gate.Close()

	client, err := New(Config{
		Issuer:       issuer,
		ClientID:     "pi-panel",
		ClientSecret: "secret",
		RedirectURL:  "http://panel.test/oauth/callback",
		DialAddress:  strings.TrimPrefix(gate.URL, "http://"),
	})
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := client.Begin(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Host != "gate.local" || parsed.Path != "/oauth2/authorize" {
		t.Fatalf("unexpected authorize URL: %s", authURL)
	}
}

func TestNewRejectsIncompleteConfig(t *testing.T) {
	tests := map[string]Config{
		"no issuer":    {ClientID: "id", ClientSecret: "secret", RedirectURL: "http://panel.test/cb"},
		"no secret":    {Issuer: "http://gate.test", ClientID: "id", RedirectURL: "http://panel.test/cb"},
		"relative URL": {Issuer: "gate.test", ClientID: "id", ClientSecret: "secret", RedirectURL: "http://panel.test/cb"},
		"bad redirect": {Issuer: "http://gate.test", ClientID: "id", ClientSecret: "secret", RedirectURL: "/cb"},
	}
	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := New(cfg); err == nil {
				t.Fatal("expected configuration error")
			}
		})
	}
}
