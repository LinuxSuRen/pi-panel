// Package xiaomi implements the Mi Home cloud QR-code login flow and extracts
// Bluetooth Mesh network keys from a Xiaomi account.
//
// The flow has four stages:
//
//  1. create a QR login session on account.xiaomi.com,
//  2. poll the long-polling URL until the phone confirms the scan,
//  3. exchange the returned location for a serviceToken through the STS
//     redirect chain,
//  4. call the signed and RC4-encrypted Mi Cloud API to read the Mesh
//     NetKey/AppKey and the paired device list.
//
// Secrets (ssecurity, serviceToken and the extracted keys) are kept in memory
// only. This package never logs or persists them.
package xiaomi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAccountBase = "https://account.xiaomi.com"
	defaultAPIBase     = "https://api.io.mi.com/app"
	defaultUserAgent   = "pi-panel/1.0"

	stsCallback = "https://sts.api.io.mi.com/sts"
	mihomeSID   = "xiaomiio"

	maxJSONBody = 2 << 20
	maxQRBody   = 256 << 10
	maxSTSBody  = 1 << 20
	// maxSTSHops is the number of redirects followed after the initial STS
	// request, matching the four-hop chain used by the account service.
	maxSTSHops = 4
)

// PollState is the state of one QR login poll.
type PollState string

const (
	// PollWaiting means the QR code has not been scanned yet.
	PollWaiting PollState = "waiting"
	// PollConfirmed means the scan was confirmed and MeshKeys was populated.
	PollConfirmed PollState = "confirmed"
	// PollExpired means the QR code expired or was cancelled.
	PollExpired PollState = "expired"
	// PollError means login or key extraction failed.
	PollError PollState = "error"
)

// PollResult is the outcome of a single QRSession.Poll call.
type PollResult struct {
	State PollState
	Keys  *MeshKeys
	Err   error
}

// CloudClient talks to the Xiaomi account and Mi Cloud API endpoints.
// A client is safe for concurrent use once created.
type CloudClient struct {
	accountBase string
	apiBase     string
	userAgent   string
	httpClient  *http.Client
	now         func() time.Time
}

// Option customises a CloudClient.
type Option func(*CloudClient)

// WithAccountBase overrides the account service base URL. It is mainly useful
// for tests against a local server; the default is https://account.xiaomi.com.
func WithAccountBase(base string) Option {
	return func(c *CloudClient) { c.accountBase = base }
}

// WithAPIBase overrides the Mi Cloud API base URL. It is mainly useful for
// tests; the China-region default is https://api.io.mi.com/app.
func WithAPIBase(base string) Option {
	return func(c *CloudClient) { c.apiBase = base }
}

// WithHTTPClient supplies the transport, timeout and redirect policy used for
// cloud requests. The client's cookie jar is ignored: every QR session gets a
// private jar.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *CloudClient) { c.httpClient = hc }
}

// WithUserAgent overrides the User-Agent sent to Xiaomi endpoints.
func WithUserAgent(ua string) Option {
	return func(c *CloudClient) { c.userAgent = ua }
}

// NewCloudClient returns a client configured for the Mi Home China region.
func NewCloudClient(opts ...Option) *CloudClient {
	c := &CloudClient{
		accountBase: defaultAccountBase,
		apiBase:     defaultAPIBase,
		userAgent:   defaultUserAgent,
		now:         time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	c.accountBase = strings.TrimRight(c.accountBase, "/")
	c.apiBase = strings.TrimRight(c.apiBase, "/")
	if c.userAgent == "" {
		c.userAgent = defaultUserAgent
	}
	if c.httpClient == nil {
		c.httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return c
}

// QRSession is one in-flight QR login. It owns the cookie jar shared by the
// login, QR image, long-polling and STS requests.
type QRSession struct {
	// LoginURL is the URL encoded in the QR code; the phone opens it.
	LoginURL string
	// LP is the long-polling URL polled by Poll.
	LP string
	// QRImageURL points at the PNG QR image.
	QRImageURL string
	// QRImage is the downloaded PNG, or empty when the image could not be
	// fetched. Callers can still display QRImageURL.
	QRImage []byte
	// ExpiresAt is computed from the timeout advertised by the account
	// service. The zero value means the server did not advertise one.
	ExpiresAt time.Time

	api      *CloudClient
	client   *http.Client
	terminal *PollResult
}

// StartQR requests a fresh QR login session and downloads the QR image.
// It only performs unauthenticated account-service requests.
func (c *CloudClient) StartQR(ctx context.Context) (*QRSession, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("创建 Cookie jar 失败: %w", err)
	}
	client := c.sessionClient(jar)

	now := c.now()
	loginURL := c.accountBase + "/longPolling/loginUrl?" + loginQuery(now)
	body, err := c.httpGet(ctx, client, loginURL, maxJSONBody)
	if err != nil {
		return nil, fmt.Errorf("获取米家登录二维码失败: %w", err)
	}
	env, err := parseLoginBody(body)
	if err != nil {
		return nil, err
	}
	if !isHTTPURL(env.LP) {
		return nil, errors.New("小米账号服务返回的轮询地址协议无效")
	}
	if !isHTTPURL(env.LoginURL) {
		return nil, errors.New("小米账号服务返回的登录地址协议无效")
	}

	session := &QRSession{
		LoginURL:   env.LoginURL,
		LP:         env.LP,
		QRImageURL: env.QR,
		api:        c,
		client:     client,
	}
	if env.Timeout > 0 {
		session.ExpiresAt = now.Add(time.Duration(env.Timeout) * time.Second)
	}
	if isHTTPURL(env.QR) {
		// The login flow is still usable without the image; the caller can
		// fetch QRImageURL itself. Do not fail the session on image errors.
		if img, imgErr := c.httpGet(ctx, client, env.QR, maxQRBody); imgErr == nil {
			session.QRImage = img
		}
	}
	return session, nil
}

// Poll advances the QR login. It returns PollWaiting until the phone confirms
// the scan, then exchanges the confirmation for a serviceToken and extracts
// the Mesh keys. Confirmed and expired outcomes are cached and returned again
// without network traffic; PollError results are not cached, so a transient
// failure can be retried with another Poll call.
//
// A non-nil error is returned together with PollError; expired codes are
// reported through State and Err with a nil error return. Poll is not safe for
// concurrent use; call it from one goroutine at a time.
func (s *QRSession) Poll(ctx context.Context) (PollResult, error) {
	if s == nil {
		err := errors.New("QR 会话为空")
		return PollResult{State: PollError, Err: err}, err
	}
	if s.terminal != nil {
		return *s.terminal, nil
	}
	if !s.ExpiresAt.IsZero() && s.api.now().After(s.ExpiresAt) {
		res := PollResult{State: PollExpired, Err: errors.New("二维码已过期，请重新生成")}
		return s.remember(res)
	}

	body, err := s.api.httpGet(ctx, s.client, s.LP, maxJSONBody)
	if err != nil {
		var status *httpStatusError
		if errors.As(err, &status) {
			switch status.Code {
			case http.StatusNotFound, http.StatusGone:
				res := PollResult{
					State: PollExpired,
					Err:   fmt.Errorf("登录二维码票据已失效 (HTTP %d)，请重新生成", status.Code),
				}
				return s.remember(res)
			case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
				return s.fail(fmt.Errorf("小米扫码轮询被拒绝 (HTTP %d)", status.Code))
			}
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return PollResult{State: PollError, Err: ctxErr}, ctxErr
		}
		return s.fail(fmt.Errorf("轮询登录状态失败: %w", err))
	}

	var payload map[string]any
	if err := json.Unmarshal(stripJSONPrefix(body), &payload); err != nil {
		return s.fail(fmt.Errorf("解析轮询响应失败: %w", err))
	}

	if notification := mapString(payload, "notificationUrl", "notification_url"); notification != "" {
		return s.fail(fmt.Errorf(
			"小米账号触发安全验证，请先在浏览器打开链接完成验证后重试: %s", notification))
	}

	if code := mapInt(payload, "code"); code != 0 {
		desc := mapString(payload, "desc", "description", "message")
		detail := ""
		if desc != "" {
			detail = ": " + desc
		}
		switch code {
		case 70016, 87001, 10002:
			res := PollResult{
				State: PollExpired,
				Err:   fmt.Errorf("二维码已过期或被取消 (code=%d%s)", code, detail),
			}
			return s.remember(res)
		default:
			return s.fail(fmt.Errorf("小米账号扫码登录失败 (code=%d%s)", code, detail))
		}
	}

	location := mapString(payload, "location")
	ssecurity := mapString(payload, "ssecurity")
	userID := mapString(payload, "userId", "cUserId", "user_id")
	if location == "" {
		return PollResult{State: PollWaiting}, nil
	}
	if ssecurity == "" {
		return s.fail(errors.New("登录确认响应缺少 ssecurity"))
	}
	if !isHTTPURL(location) {
		return s.fail(errors.New("登录确认响应中的 STS 地址无效"))
	}
	return s.complete(ctx, location, ssecurity, userID)
}

func (s *QRSession) complete(ctx context.Context, location, ssecurity, userID string) (PollResult, error) {
	token, stsUserID, err := s.api.exchangeServiceToken(ctx, s.client, location)
	if err != nil {
		return s.fail(err)
	}
	if userID == "" {
		userID = stsUserID
	}
	keys, err := s.api.extractMeshKeys(ctx, s.client, credentials{
		userID:       userID,
		ssecurity:    ssecurity,
		serviceToken: token,
	})
	if err != nil {
		return s.fail(err)
	}
	res := PollResult{State: PollConfirmed, Keys: keys}
	s.discardCookies()
	s.terminal = &res
	return res, nil
}

func (s *QRSession) remember(res PollResult) (PollResult, error) {
	s.discardCookies()
	s.terminal = &res
	return res, nil
}

func (s *QRSession) fail(err error) (PollResult, error) {
	return PollResult{State: PollError, Err: err}, err
}

// discardCookies drops the session cookie jar once the flow is over so the
// login and service tokens are not kept alive by the client.
func (s *QRSession) discardCookies() {
	if jar, err := cookiejar.New(nil); err == nil && s.client != nil {
		s.client.Jar = jar
	}
}

// exchangeServiceToken follows the STS redirect chain using the session
// cookie jar and returns the first serviceToken, or yetAnotherServiceToken if
// that is all the chain sets.
func (c *CloudClient) exchangeServiceToken(ctx context.Context, base *http.Client, location string) (string, string, error) {
	if base == nil {
		return "", "", errors.New("HTTP 客户端为空")
	}
	if !isHTTPURL(location) {
		return "", "", errors.New("STS 地址无效")
	}
	// Redirects are followed manually so every hop can be inspected for
	// Set-Cookie tokens and the chain length can be capped.
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	var serviceToken, yetToken, userID, skipURL string
	visited := make(map[string]bool)
	var seen []string
	current := location

	for hop := 0; hop <= maxSTSHops; hop++ {
		if !isHTTPURL(current) || visited[current] {
			break
		}
		visited[current] = true
		seen = append(seen, current)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if err != nil {
			return "", userID, fmt.Errorf("构造 STS 请求失败: %w", err)
		}
		req.Header.Set("User-Agent", c.userAgent)
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := client.Do(req)
		if err != nil {
			if serviceToken != "" {
				return serviceToken, userID, nil
			}
			return "", userID, fmt.Errorf("获取 serviceToken 失败: %w", redactRequestError(err))
		}
		svc, yet := tokensFromCookies(resp.Cookies())
		if svc != "" {
			serviceToken = svc
		}
		if yet != "" {
			yetToken = yet
		}
		body, readErr := readLimited(resp.Body, maxSTSBody)
		resp.Body.Close()

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			next := resp.Header.Get("Location")
			if next == "" {
				break
			}
			ref, parseErr := req.URL.Parse(next)
			if parseErr != nil || !isHTTPURL(ref.String()) {
				break
			}
			current = ref.String()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			if serviceToken != "" {
				return serviceToken, userID, nil
			}
			return "", userID, fmt.Errorf("STS 登录回调返回 HTTP %d", resp.StatusCode)
		}
		if readErr == nil && len(body) > 0 {
			var payload map[string]any
			if json.Unmarshal(stripJSONPrefix(body), &payload) == nil {
				if userID == "" {
					userID = mapString(payload, "userId", "cUserId", "user_id")
				}
				if serviceToken == "" {
					serviceToken = mapString(payload, "serviceToken", "service_token")
				}
				if yetToken == "" {
					yetToken = mapString(payload, "yetAnotherServiceToken", "yet_another_service_token")
				}
				skipURL = mapString(payload, "skipUrl", "skip_url")
			}
		}
		if serviceToken != "" {
			break
		}
		if skipURL == "" {
			break
		}
		ref, parseErr := req.URL.Parse(skipURL)
		if parseErr != nil || !isHTTPURL(ref.String()) {
			break
		}
		skipURL = ""
		current = ref.String()
	}

	if serviceToken == "" {
		for _, candidate := range seen {
			svc, yet := jarTokens(base.Jar, candidate)
			if svc != "" {
				serviceToken = svc
				break
			}
			if yet != "" && yetToken == "" {
				yetToken = yet
			}
		}
	}
	if serviceToken == "" && yetToken != "" {
		serviceToken = yetToken
	}
	if serviceToken == "" {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", userID, ctxErr
		}
		return "", userID, errors.New("STS 登录回调未返回 serviceToken，请重新扫码确认")
	}
	return serviceToken, userID, nil
}

func tokensFromCookies(cookies []*http.Cookie) (serviceToken, yetToken string) {
	for _, cookie := range cookies {
		if cookie == nil || cookie.Value == "" {
			continue
		}
		switch cookie.Name {
		case "serviceToken":
			if serviceToken == "" {
				serviceToken = cookie.Value
			}
		case "yetAnotherServiceToken":
			if yetToken == "" {
				yetToken = cookie.Value
			}
		}
	}
	return serviceToken, yetToken
}

func jarTokens(jar http.CookieJar, rawURL string) (string, string) {
	if jar == nil {
		return "", ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", ""
	}
	return tokensFromCookies(jar.Cookies(u))
}

// credentials bundles the per-session secrets used to sign Cloud API calls.
type credentials struct {
	userID       string
	ssecurity    string
	serviceToken string
}

// apiPost signs and encrypts payload, posts it to path and decrypts the
// response. The result field of the envelope is returned.
func (c *CloudClient) apiPost(ctx context.Context, client *http.Client, creds credentials, path string, payload any) (json.RawMessage, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("编码 %s 请求失败: %w", path, err)
	}
	nonce, err := makeNonce(c.now())
	if err != nil {
		return nil, err
	}
	wire, signedNonce, err := encryptParams(http.MethodPost, path, creds.ssecurity, nonce, []Param{
		{Key: "data", Value: string(data)},
	})
	if err != nil {
		return nil, fmt.Errorf("签名 %s 请求失败: %w", path, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+path, strings.NewReader(encodeParams(wire)))
	if err != nil {
		return nil, fmt.Errorf("构造 %s 请求失败: %w", path, err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("MIOT-ENCRYPT-ALGORITHM", "ENCRYPT-RC4")
	req.Header.Set("x-xiaomi-protocal-flag-cli", "PROTOCAL-HTTP2")
	req.Header.Set("Cookie", apiCookieHeader(creds))

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", path, redactRequestError(err))
	}
	defer resp.Body.Close()
	body, readErr := readLimited(resp.Body, maxJSONBody)
	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{Path: path, Status: resp.StatusCode}
	}
	if readErr != nil {
		return nil, readErr
	}
	plain, err := decryptResponse(signedNonce, body)
	if err != nil {
		return nil, fmt.Errorf("解密 %s 响应失败: %w", path, err)
	}
	var envelope struct {
		Code    any             `json:"code"`
		Message string          `json:"message"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(plain, &envelope); err != nil {
		return nil, fmt.Errorf("解析 %s 响应失败: %w", path, err)
	}
	if code := anyInt(envelope.Code); code != 0 {
		return nil, &APIError{Path: path, Code: code, Message: envelope.Message}
	}
	return envelope.Result, nil
}

func apiCookieHeader(creds credentials) string {
	return strings.Join([]string{
		"userId=" + creds.userID,
		"serviceToken=" + creds.serviceToken,
		"yetAnotherServiceToken=" + creds.serviceToken,
		"locale=zh_CN",
		"timezone=GMT+08:00",
		"is_daylight=0",
		"dst_offset=0",
		"channel=MI_APP_STORE",
	}, "; ")
}

// APIError is a non-zero Mi Cloud API code or an unexpected HTTP status.
type APIError struct {
	Path    string
	Code    int
	Status  int
	Message string
}

func (e *APIError) Error() string {
	var b strings.Builder
	b.WriteString("小米云 API ")
	b.WriteString(e.Path)
	if e.Status != 0 {
		fmt.Fprintf(&b, " 返回 HTTP %d", e.Status)
	}
	if e.Code != 0 {
		fmt.Fprintf(&b, "，错误码 %d", e.Code)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	return b.String()
}

// httpStatusError carries a non-200 status from a plain GET helper.
type httpStatusError struct {
	Code int
}

func (e *httpStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }

// sessionClient clones the configured HTTP client and attaches a private
// cookie jar, which is required for the login -> scan -> STS handshake.
func (c *CloudClient) sessionClient(jar http.CookieJar) *http.Client {
	client := &http.Client{Timeout: 30 * time.Second}
	if c.httpClient != nil {
		client.Transport = c.httpClient.Transport
		client.Timeout = c.httpClient.Timeout
		client.CheckRedirect = c.httpClient.CheckRedirect
	}
	if client.Timeout == 0 {
		client.Timeout = 30 * time.Second
	}
	client.Jar = jar
	return client
}

func (c *CloudClient) httpGet(ctx context.Context, client *http.Client, target string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return nil, redactRequestError(err)
	}
	defer resp.Body.Close()
	body, readErr := readLimited(resp.Body, limit)
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{Code: resp.StatusCode}
	}
	if readErr != nil {
		return nil, readErr
	}
	return body, nil
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("响应体积超过 %d 字节上限", limit)
	}
	return body, nil
}

func loginQuery(now time.Time) string {
	return strings.Join([]string{
		"_qrsize=240",
		"qs=%3Fsid%3Dxiaomiio%26_json%3Dtrue",
		"callback=" + url.QueryEscape(stsCallback),
		"_hasLogo=false",
		"sid=" + mihomeSID,
		"serviceParam=",
		"_locale=zh_CN",
		"_dc=" + strconv.FormatInt(now.UnixMilli(), 10),
	}, "&")
}

type loginEnvelope struct {
	LP       string
	LoginURL string
	QR       string
	Timeout  int
}

func parseLoginBody(body []byte) (loginEnvelope, error) {
	var payload map[string]any
	if err := json.Unmarshal(stripJSONPrefix(body), &payload); err != nil {
		return loginEnvelope{}, fmt.Errorf("解析登录二维码响应失败: %w", err)
	}
	if code := mapInt(payload, "code"); code != 0 {
		desc := mapString(payload, "desc", "description", "message")
		if desc != "" {
			return loginEnvelope{}, fmt.Errorf("小米账号服务拒绝生成二维码 (code=%d): %s", code, desc)
		}
		return loginEnvelope{}, fmt.Errorf("小米账号服务拒绝生成二维码 (code=%d)", code)
	}
	env := loginEnvelope{
		LP:       mapString(payload, "lp"),
		LoginURL: mapString(payload, "loginUrl", "login_url"),
		QR:       mapString(payload, "qr"),
		Timeout:  mapInt(payload, "timeout"),
	}
	if env.LP == "" || env.LoginURL == "" {
		return loginEnvelope{}, errors.New("小米账号服务未返回有效的登录二维码")
	}
	return env, nil
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// redactRequestError strips the *url.Error wrapper so ticket-bearing query
// strings are not echoed in errors.
func redactRequestError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}
