package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/settings"
	"github.com/LinuxSuRen/pi-panel/internal/store"
)

func TestSSOEndpointsDisabledByDefault(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.do(t, http.MethodGet, "/api/sso", nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"enabled":false`) {
		t.Fatalf("unexpected /api/sso: %d %s", status, body)
	}
	status, _ = env.do(t, http.MethodGet, "/oauth/login", nil)
	if status != http.StatusNotFound {
		t.Fatalf("expected disabled SSO login to be hidden, got %d", status)
	}
}

func TestSSOEndpointsWhenConfigured(t *testing.T) {
	var gate *httptest.Server
	gate = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		base := "http://" + r.Host
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 base,
			"authorization_endpoint": base + "/oauth2/authorize",
			"token_endpoint":         base + "/oauth2/token",
			"userinfo_endpoint":      base + "/oauth2/userinfo",
			"jwks_uri":               base + "/.well-known/jwks.json",
			"end_session_endpoint":   base + "/oauth2/logout",
		})
	}))
	defer gate.Close()

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword(initialPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BootstrapAdmin("admin", hash); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateSSO(settings.SSOUpdate{
		Enabled:      true,
		Issuer:       gate.URL,
		ClientID:     "pi-panel",
		ClientSecret: "secret",
		RedirectURL:  "http://panel.test/oauth/callback",
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{
		Store: st, GPIO: gpio.NewMock(), Sessions: auth.NewSessions(time.Hour),
		Version: "test", StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/sso")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var payload struct {
		Data struct {
			Enabled   bool `json:"enabled"`
			AutoLogin bool `json:"auto_login"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Data.Enabled || !payload.Data.AutoLogin {
		t.Fatalf("expected SSO auto-login to be advertised: %+v", payload.Data)
	}

	clientNoRedirect := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	login, err := clientNoRedirect.Get(ts.URL + "/oauth/login")
	if err != nil {
		t.Fatal(err)
	}
	defer login.Body.Close()
	if login.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect to gate, got %d", login.StatusCode)
	}
	target, err := url.Parse(login.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if target.Host != strings.TrimPrefix(gate.URL, "http://") || target.Path != "/oauth2/authorize" {
		t.Fatalf("unexpected SSO redirect: %s", target)
	}
	if target.Query().Get("client_id") != "pi-panel" || target.Query().Get("state") == "" {
		t.Fatalf("unexpected authorize query: %s", target.RawQuery)
	}
	if target.Query().Get("prompt") != "" {
		t.Fatalf("manual login should not force a prompt: %s", target.RawQuery)
	}

	silent, err := clientNoRedirect.Get(ts.URL + "/oauth/login?prompt=none")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Body.Close()
	silentURL, err := url.Parse(silent.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if silentURL.Query().Get("prompt") != "none" {
		t.Fatalf("expected silent prompt, got: %s", silentURL.RawQuery)
	}

	callback, err := clientNoRedirect.Get(ts.URL + "/oauth/callback?error=login_required")
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Body.Close()
	if callback.StatusCode != http.StatusFound || callback.Header.Get("Location") != "/?sso=skip" {
		t.Fatalf("unexpected silent-login callback: %d %s", callback.StatusCode, callback.Header.Get("Location"))
	}
	var skipCookie *http.Cookie
	for _, cookie := range callback.Cookies() {
		if cookie.Name == ssoSkipCookie {
			skipCookie = cookie
		}
	}
	if skipCookie == nil || skipCookie.MaxAge != ssoSkipMaxAge {
		t.Fatalf("expected skip cookie, got: %+v", skipCookie)
	}

	infoReq, err := http.NewRequest(http.MethodGet, ts.URL+"/api/sso", nil)
	if err != nil {
		t.Fatal(err)
	}
	infoReq.AddCookie(skipCookie)
	info, err := http.DefaultClient.Do(infoReq)
	if err != nil {
		t.Fatal(err)
	}
	defer info.Body.Close()
	var skipped struct {
		Data struct {
			AutoLogin bool `json:"auto_login"`
		} `json:"data"`
	}
	if err := json.NewDecoder(info.Body).Decode(&skipped); err != nil {
		t.Fatal(err)
	}
	if skipped.Data.AutoLogin {
		t.Fatal("expected auto-login to be suppressed after a failed probe")
	}

	badCallback, err := clientNoRedirect.Get(ts.URL + "/oauth/callback?state=bogus&code=bogus")
	if err != nil {
		t.Fatal(err)
	}
	defer badCallback.Body.Close()
	if badCallback.StatusCode != http.StatusFound || badCallback.Header.Get("Location") != "/?sso=error" {
		t.Fatalf("unexpected failed callback: %d %s", badCallback.StatusCode, badCallback.Header.Get("Location"))
	}
}
