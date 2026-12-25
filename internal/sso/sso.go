// Package sso implements a small OIDC relying party for home-gate.
// It only needs the standard library: home-gate signs tokens with Ed25519
// (JWT alg EdDSA) and publishes the public key through JWKS.
package sso

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	discoveryPath = "/.well-known/openid-configuration"
	defaultScope  = "openid profile email"
	stateTTL      = 5 * time.Minute
	discoveryTTL  = 10 * time.Minute
	maxPending    = 256
	httpTimeout   = 10 * time.Second
)

var (
	// ErrInvalidState means the callback did not match a locally started login.
	ErrInvalidState = errors.New("SSO 状态校验失败，请重新登录")
	// ErrForbiddenGroup means the portal user has none of the allowed groups.
	ErrForbiddenGroup = errors.New("门户账号无权访问此面板")
)

// Config describes the registered OIDC client.
type Config struct {
	Issuer        string
	ClientID      string
	ClientSecret  string
	RedirectURL   string
	Scope         string
	AllowedGroups []string
	// DialAddress overrides the network address used for IdP requests while
	// keeping Issuer (and therefore the browser-visible URL) unchanged.
	// Useful when mDNS resolves on browsers but not on the server itself.
	DialAddress string
	HTTPClient  *http.Client
}

// Identity is the authenticated portal user.
type Identity struct {
	Username string
	Name     string
	Email    string
	Groups   []string
}

type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	IDToken     string `json:"id_token"`
	TokenType   string `json:"token_type"`
	Error       string `json:"error"`
	ErrorDesc   string `json:"error_description"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type tokenClaims struct {
	Iss    string          `json:"iss"`
	Sub    string          `json:"sub"`
	Aud    json.RawMessage `json:"aud"`
	Exp    int64           `json:"exp"`
	Nonce  string          `json:"nonce"`
	Name   string          `json:"name"`
	Email  string          `json:"email"`
	Groups []string        `json:"groups"`
}

func (c *tokenClaims) audienceOK(clientID string) bool {
	var single string
	if err := json.Unmarshal(c.Aud, &single); err == nil {
		return single == clientID
	}
	var many []string
	if err := json.Unmarshal(c.Aud, &many); err == nil {
		for _, aud := range many {
			if aud == clientID {
				return true
			}
		}
	}
	return false
}

type userInfo struct {
	Sub      string   `json:"sub"`
	Name     string   `json:"name"`
	Email    string   `json:"email"`
	Groups   []string `json:"groups"`
	Username string   `json:"preferred_username"`
}

type pendingLogin struct {
	Nonce    string
	Verifier string
	Expires  time.Time
}

// Client performs the authorization-code flow and validates home-gate tokens.
type Client struct {
	cfg    Config
	client *http.Client

	mu       sync.Mutex
	doc      *discovery
	docUntil time.Time
	keys     map[string]ed25519.PublicKey
	pending  map[string]pendingLogin
	now      func() time.Time
}

// New validates cfg and prepares an SSO client. It does not contact the IdP.
func New(cfg Config) (*Client, error) {
	cfg.Issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.RedirectURL = strings.TrimSpace(cfg.RedirectURL)
	cfg.Scope = strings.TrimSpace(cfg.Scope)
	for i, group := range cfg.AllowedGroups {
		cfg.AllowedGroups[i] = strings.TrimSpace(group)
	}
	if cfg.Scope == "" {
		cfg.Scope = defaultScope
	}
	if err := absoluteURL(cfg.Issuer); err != nil {
		return nil, fmt.Errorf("SSO issuer 无效: %w", err)
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("SSO client id 和 client secret 不能为空")
	}
	if err := absoluteURL(cfg.RedirectURL); err != nil {
		return nil, fmt.Errorf("SSO 回调地址无效: %w", err)
	}
	if cfg.HTTPClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if cfg.DialAddress != "" {
			dialer := &net.Dialer{Timeout: httpTimeout, KeepAlive: 30 * time.Second}
			transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, cfg.DialAddress)
			}
			if issuerURL, err := url.Parse(cfg.Issuer); err == nil && issuerURL.Scheme == "https" {
				transport.TLSClientConfig = &tls.Config{ServerName: issuerURL.Hostname(), MinVersion: tls.VersionTLS12}
			}
		}
		cfg.HTTPClient = &http.Client{Timeout: httpTimeout, Transport: transport}
	}
	return &Client{
		cfg:     cfg,
		client:  cfg.HTTPClient,
		keys:    map[string]ed25519.PublicKey{},
		pending: map[string]pendingLogin{},
		now:     time.Now,
	}, nil
}

// Discover fetches and caches the provider metadata. Call it at startup to
// fail fast when the IdP is unreachable or misconfigured.
func (c *Client) Discover(ctx context.Context) error {
	_, err := c.discover(ctx)
	return err
}

// Begin starts a login and returns the authorization URL. prompt may be
// "none" to check an existing portal session without showing a login page.
func (c *Client) Begin(ctx context.Context, prompt string) (string, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	state, err := randomToken()
	if err != nil {
		return "", err
	}
	nonce, err := randomToken()
	if err != nil {
		return "", err
	}
	verifier, err := randomToken()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(verifier))

	c.mu.Lock()
	c.prunePending()
	if len(c.pending) >= maxPending {
		c.mu.Unlock()
		return "", errors.New("等待中的 SSO 登录过多，请稍后重试")
	}
	c.pending[state] = pendingLogin{
		Nonce:    nonce,
		Verifier: verifier,
		Expires:  c.now().Add(stateTTL),
	}
	c.mu.Unlock()

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.cfg.ClientID},
		"redirect_uri":          {c.cfg.RedirectURL},
		"scope":                 {c.cfg.Scope},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	if prompt == "none" || prompt == "login" {
		q.Set("prompt", prompt)
	}
	return doc.AuthorizationEndpoint + "?" + q.Encode(), nil
}

// Complete validates the callback, exchanges the code, and verifies the ID
// token. The pending state is consumed even when a later step fails.
func (c *Client) Complete(ctx context.Context, state, code string) (*Identity, error) {
	if state == "" || code == "" {
		return nil, errors.New("SSO 回调参数不完整")
	}
	c.mu.Lock()
	pending, ok := c.pending[state]
	delete(c.pending, state)
	c.mu.Unlock()
	if !ok || !c.now().Before(pending.Expires) {
		return nil, ErrInvalidState
	}

	doc, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.cfg.RedirectURL},
		"code_verifier": {pending.Verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.cfg.ClientID, c.cfg.ClientSecret)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求令牌失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var tokens tokenResponse
	if err := json.Unmarshal(raw, &tokens); err != nil {
		return nil, fmt.Errorf("解析令牌响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK || tokens.Error != "" {
		detail := tokens.ErrorDesc
		if detail == "" {
			detail = tokens.Error
		}
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("门户换取令牌失败: %s", detail)
	}
	if tokens.IDToken == "" {
		return nil, errors.New("门户未返回 ID token")
	}

	claims, err := c.verifyIDToken(ctx, tokens.IDToken, pending.Nonce)
	if err != nil {
		return nil, err
	}
	identity := &Identity{
		Username: claims.Sub,
		Name:     claims.Name,
		Email:    claims.Email,
		Groups:   claims.Groups,
	}
	if len(identity.Groups) == 0 && doc.UserinfoEndpoint != "" {
		info, err := c.fetchUserinfo(ctx, doc, tokens.AccessToken)
		if err != nil {
			return nil, err
		}
		if info.Sub != "" && info.Sub != identity.Username {
			return nil, errors.New("门户用户信息与令牌用户不一致")
		}
		identity.Groups = info.Groups
		if identity.Name == "" {
			identity.Name = info.Name
		}
		if identity.Email == "" {
			identity.Email = info.Email
		}
	}
	if len(c.cfg.AllowedGroups) > 0 {
		allowed := false
		for _, group := range c.cfg.AllowedGroups {
			if group != "" && hasGroup(identity.Groups, group) {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, ErrForbiddenGroup
		}
	}
	return identity, nil
}

// LogoutURL builds the RP-initiated logout URL, or "" when the provider does
// not advertise an end-session endpoint.
func (c *Client) LogoutURL(ctx context.Context) (string, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	if doc.EndSessionEndpoint == "" {
		return "", nil
	}
	redirect, err := url.Parse(c.cfg.RedirectURL)
	if err != nil {
		return "", err
	}
	post := &url.URL{Scheme: redirect.Scheme, Host: redirect.Host, Path: "/"}
	q := url.Values{"post_logout_redirect_uri": {post.String()}}
	return doc.EndSessionEndpoint + "?" + q.Encode(), nil
}

func (c *Client) discover(ctx context.Context) (*discovery, error) {
	c.mu.Lock()
	if c.doc != nil && c.now().Before(c.docUntil) {
		doc := c.doc
		c.mu.Unlock()
		return doc, nil
	}
	c.mu.Unlock()

	endpoint := strings.TrimRight(c.cfg.Issuer, "/") + discoveryPath
	doc := &discovery{}
	if err := c.fetchJSON(ctx, endpoint, doc); err != nil {
		return nil, fmt.Errorf("读取 SSO 发现文档失败: %w", err)
	}
	doc.Issuer = strings.TrimRight(doc.Issuer, "/")
	if doc.Issuer != c.cfg.Issuer {
		return nil, fmt.Errorf("SSO issuer 不匹配: 期望 %q，实际 %q", c.cfg.Issuer, doc.Issuer)
	}
	for name, endpoint := range map[string]string{
		"authorization_endpoint": doc.AuthorizationEndpoint,
		"token_endpoint":         doc.TokenEndpoint,
		"jwks_uri":               doc.JWKSURI,
	} {
		if err := sameOrigin(c.cfg.Issuer, endpoint); err != nil {
			return nil, fmt.Errorf("SSO %s 不安全: %w", name, err)
		}
	}
	if doc.EndSessionEndpoint != "" {
		if err := sameOrigin(c.cfg.Issuer, doc.EndSessionEndpoint); err != nil {
			return nil, fmt.Errorf("SSO end_session_endpoint 不安全: %w", err)
		}
	}
	if doc.UserinfoEndpoint != "" {
		if err := sameOrigin(c.cfg.Issuer, doc.UserinfoEndpoint); err != nil {
			return nil, fmt.Errorf("SSO userinfo_endpoint 不安全: %w", err)
		}
	}
	c.mu.Lock()
	c.doc = doc
	c.docUntil = c.now().Add(discoveryTTL)
	c.mu.Unlock()
	return doc, nil
}

func (c *Client) verifyIDToken(ctx context.Context, raw string, nonce string) (*tokenClaims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errors.New("SSO ID token 格式不正确")
	}
	var header jwtHeader
	decoded, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(decoded, &header) != nil {
		return nil, errors.New("SSO ID token 头格式不正确")
	}
	if header.Alg != "EdDSA" || header.Kid == "" {
		return nil, errors.New("SSO ID token 签名算法不受支持")
	}
	pub, err := c.publicKey(ctx, header.Kid)
	if err != nil {
		return nil, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("SSO ID token 签名格式不正确")
	}
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), signature) {
		return nil, errors.New("SSO ID token 签名无效")
	}
	decoded, err = base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("SSO ID token 内容格式不正确")
	}
	var claims tokenClaims
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return nil, fmt.Errorf("解析 SSO ID token 失败: %w", err)
	}
	if claims.Iss != c.cfg.Issuer || !claims.audienceOK(c.cfg.ClientID) {
		return nil, errors.New("SSO ID token 的发行者或受众不匹配")
	}
	if claims.Exp <= c.now().Unix() {
		return nil, errors.New("SSO ID token 已过期")
	}
	if claims.Nonce != nonce {
		return nil, errors.New("SSO ID token 的 nonce 不匹配")
	}
	if claims.Sub == "" {
		return nil, errors.New("SSO ID token 缺少用户标识")
	}
	return &claims, nil
}

func (c *Client) publicKey(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	c.mu.Lock()
	key, ok := c.keys[kid]
	c.mu.Unlock()
	if ok {
		return key, nil
	}

	doc, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	var jwks struct {
		Keys []struct {
			Kty string `json:"kty"`
			Crv string `json:"crv"`
			Kid string `json:"kid"`
			X   string `json:"x"`
		} `json:"keys"`
	}
	if err := c.fetchJSON(ctx, doc.JWKSURI, &jwks); err != nil {
		return nil, fmt.Errorf("读取 SSO JWKS 失败: %w", err)
	}
	c.mu.Lock()
	for _, entry := range jwks.Keys {
		if entry.Kty != "OKP" || entry.Crv != "Ed25519" || entry.X == "" {
			continue
		}
		raw, err := base64.RawURLEncoding.DecodeString(entry.X)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			continue
		}
		kidValue := entry.Kid
		if kidValue == "" {
			kidValue = keyID(raw)
		}
		c.keys[kidValue] = ed25519.PublicKey(raw)
	}
	key = c.keys[kid]
	c.mu.Unlock()
	if key == nil {
		return nil, fmt.Errorf("SSO JWKS 中没有 kid=%q 的公钥", kid)
	}
	return key, nil
}

func (c *Client) fetchUserinfo(ctx context.Context, doc *discovery, accessToken string) (*userInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.UserinfoEndpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取门户用户信息失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("读取门户用户信息失败: HTTP %d", resp.StatusCode)
	}
	var info userInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return nil, fmt.Errorf("解析门户用户信息失败: %w", err)
	}
	return &info, nil
}

func (c *Client) fetchJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func (c *Client) prunePending() {
	now := c.now()
	for state, pending := range c.pending {
		if !now.Before(pending.Expires) {
			delete(c.pending, state)
		}
	}
}

func randomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return fmt.Sprintf("%x", sum[:6])
}

func hasGroup(groups []string, want string) bool {
	for _, group := range groups {
		if group == want {
			return true
		}
	}
	return false
}

func absoluteURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%q 不是合法的 http(s) 地址", raw)
	}
	return nil
}

func sameOrigin(issuer, endpoint string) error {
	if err := absoluteURL(endpoint); err != nil {
		return err
	}
	base, err := url.Parse(issuer)
	if err != nil {
		return err
	}
	target, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	if base.Scheme != target.Scheme || base.Host != target.Host {
		return fmt.Errorf("与 issuer %s 不同源", issuer)
	}
	return nil
}

// Manager owns a mutable SSO client so that runtime settings changes can
// enable, disable, or reconfigure single sign-on without a process restart.
type Manager struct {
	mu sync.RWMutex
	c  *Client
}

// NewManager returns a manager with SSO disabled until Reload is called.
func NewManager() *Manager { return &Manager{} }

// Client returns the active client, or nil when SSO is disabled.
func (m *Manager) Client() *Client {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.c
}

// Enabled reports whether a client is currently configured.
func (m *Manager) Enabled() bool { return m.Client() != nil }

// Reload rebuilds the client from cfg without contacting the IdP. An empty
// config (no issuer, client ID, or secret) disables SSO.
func (m *Manager) Reload(cfg Config) error {
	if cfg.Issuer == "" && cfg.ClientID == "" && cfg.ClientSecret == "" {
		m.set(nil)
		return nil
	}
	client, err := New(cfg)
	if err != nil {
		return err
	}
	m.set(client)
	return nil
}

// Verify runs a live provider discovery against the active client. It is used
// at startup to log misconfiguration without failing, since the client also
// discovers lazily on first use.
func (m *Manager) Verify(ctx context.Context) error {
	client := m.Client()
	if client == nil {
		return nil
	}
	return client.Discover(ctx)
}

func (m *Manager) set(client *Client) {
	m.mu.Lock()
	m.c = client
	m.mu.Unlock()
}
