package xiaomi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testSSecurity = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	testUserID    = "123456"
	testToken     = "service-token-from-sts"
	testNetKey    = "00112233445566778899aabbccddeeff"
	testAppKey    = "ffeeddccbbaa99887766554433221100"
)

func newTestCloud(t *testing.T, srv *httptest.Server) *CloudClient {
	t.Helper()
	return NewCloudClient(
		WithAccountBase(srv.URL),
		WithAPIBase(srv.URL+"/app"),
		WithHTTPClient(&http.Client{Timeout: 5 * time.Second}),
	)
}

func writeLoginResponse(t *testing.T, w http.ResponseWriter, srv *httptest.Server) {
	t.Helper()
	body := fmt.Sprintf(`{"code":0,"lp":%q,"loginUrl":%q,"qr":"","timeout":300}`,
		srv.URL+"/lp", srv.URL+"/login")
	fmt.Fprint(w, "&&&START&&&"+body)
}

func startTestSession(t *testing.T, srv *httptest.Server) (*CloudClient, *QRSession) {
	t.Helper()
	client := newTestCloud(t, srv)
	session, err := client.StartQR(context.Background())
	if err != nil {
		t.Fatalf("StartQR: %v", err)
	}
	return client, session
}

func TestStartQR(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	var mu sync.Mutex
	var rawQuery string
	qrSawCookie := false

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/longPolling/loginUrl":
			mu.Lock()
			rawQuery = r.URL.RawQuery
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "login_sid", Value: "abc", Path: "/"})
			body := fmt.Sprintf(`{"code":0,"lp":%q,"loginUrl":%q,"qr":%q,"timeout":300}`,
				srv.URL+"/lp", srv.URL+"/login", srv.URL+"/qr")
			fmt.Fprint(w, "&&&START&&&"+body)
		case "/qr":
			if cookie, err := r.Cookie("login_sid"); err == nil && cookie.Value == "abc" {
				mu.Lock()
				qrSawCookie = true
				mu.Unlock()
			}
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newTestCloud(t, srv)
	session, err := client.StartQR(context.Background())
	if err != nil {
		t.Fatalf("StartQR: %v", err)
	}
	if session.LoginURL != srv.URL+"/login" || session.LP != srv.URL+"/lp" {
		t.Fatalf("session URLs = %q / %q", session.LoginURL, session.LP)
	}
	if session.QRImageURL != srv.URL+"/qr" {
		t.Fatalf("QRImageURL = %q", session.QRImageURL)
	}
	if string(session.QRImage) != string(png) {
		t.Fatalf("QRImage = %x, want %x", session.QRImage, png)
	}
	if session.ExpiresAt.IsZero() || time.Until(session.ExpiresAt) < 4*time.Minute {
		t.Fatalf("ExpiresAt = %v, want about 300s ahead", session.ExpiresAt)
	}

	mu.Lock()
	gotQuery := rawQuery
	sawCookie := qrSawCookie
	mu.Unlock()
	if !sawCookie {
		t.Error("QR image request did not reuse the login cookie jar")
	}
	values, err := url.ParseQuery(gotQuery)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"_qrsize":      "240",
		"qs":           "?sid=xiaomiio&_json=true",
		"callback":     stsCallback,
		"_hasLogo":     "false",
		"sid":          "xiaomiio",
		"serviceParam": "",
		"_locale":      "zh_CN",
	} {
		if got := values.Get(key); got != want {
			t.Errorf("query %s = %q, want %q", key, got, want)
		}
	}
	if len(values.Get("_dc")) < 13 {
		t.Errorf("_dc = %q, want millisecond timestamp", values.Get("_dc"))
	}
	if !strings.Contains(gotQuery, "qs=%3Fsid%3Dxiaomiio%26_json%3Dtrue") {
		t.Errorf("qs must be encoded exactly once, got %q", gotQuery)
	}
}

func TestStartQRRejectsErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `&&&START&&&{"code":70016,"desc":"expired"}`)
	}))
	defer srv.Close()

	client := newTestCloud(t, srv)
	if _, err := client.StartQR(context.Background()); err == nil {
		t.Fatal("StartQR accepted an expired QR response")
	}
}

func TestStartQRRejectsBadPollURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `&&&START&&&{"code":0,"lp":"ftp://example.com/lp","loginUrl":"https://example.com/login"}`)
	}))
	defer srv.Close()

	client := newTestCloud(t, srv)
	if _, err := client.StartQR(context.Background()); err == nil {
		t.Fatal("StartQR accepted a non-HTTP polling URL")
	}
}

func TestPollConfirmedFullFlow(t *testing.T) {
	var mu sync.Mutex
	pollCount := 0
	apiCalls := map[string]int{}
	var srv *httptest.Server

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/longPolling/loginUrl":
			writeLoginResponse(t, w, srv)
		case r.URL.Path == "/lp":
			mu.Lock()
			pollCount++
			count := pollCount
			mu.Unlock()
			if count == 1 {
				fmt.Fprint(w, `&&&START&&&{"code":0}`)
				return
			}
			fmt.Fprintf(w, "&&&START&&&{\"code\":0,\"location\":%q,\"ssecurity\":%q,\"userId\":%q}",
				srv.URL+"/sts", testSSecurity, testUserID)
		case r.URL.Path == "/sts":
			http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: testToken, Path: "/"})
			http.Redirect(w, r, srv.URL+"/sts/final", http.StatusFound)
		case r.URL.Path == "/sts/final":
			http.SetCookie(w, &http.Cookie{Name: "yetAnotherServiceToken", Value: "other-token", Path: "/"})
			fmt.Fprint(w, `{"userId":"123456"}`)
		case strings.HasPrefix(r.URL.Path, "/app/"):
			apiPath := strings.TrimPrefix(r.URL.Path, "/app")
			data, signedNonce := verifyAPICall(t, r, apiPath, testSSecurity, testToken, testUserID)
			mu.Lock()
			apiCalls[apiPath]++
			mu.Unlock()
			switch apiPath {
			case "/v2/blemesh/ctl_info":
				fmt.Fprintf(w, "&&&START&&&{\"code\":0,\"result\":{\"primary_netkey\":{\"key\":%q,\"id\":\"1\"},\"ctl_appkey\":{\"key\":%q,\"id\":\"2\"},\"iv_index\":\"0x0000001a\"}}",
					testNetKey, testAppKey)
			case "/home/device_list":
				var payload map[string]any
				if err := json.Unmarshal([]byte(data), &payload); err != nil {
					t.Errorf("device_list payload: %v", err)
				}
				if payload["getVirtualModel"] != true {
					t.Errorf("device_list payload = %v", payload)
				}
				if gets, _ := payload["getHuamiDevices"].(float64); gets != 1 {
					t.Errorf("getHuamiDevices = %v, want 1", payload["getHuamiDevices"])
				}
				resp := fmt.Sprintf(`{"code":0,"result":{"list":[
					{"did":"mesh-1","name":"Switch","model":"linp.switch.wq3","mac":"aa:bb:cc:dd:ee:ff","room_name":"Kitchen","urn":"urn:miot-spec-v2:device:switch:0000A00D:linp-switch:0000C812:1"},
					{"did":"camera-1","name":"Camera","model":"xiaomi.camera.x","mac":"11:22:33:44:55:66"}
				]}}`)
				w.Write(encryptTestResponse(t, signedNonce, []byte(resp)))
			case "/v2/blemesh/query_dev":
				var payload map[string]string
				if err := json.Unmarshal([]byte(data), &payload); err != nil {
					t.Errorf("query_dev payload: %v", err)
				}
				if payload["did"] != "mesh-1" {
					t.Errorf("query_dev did = %q, want mesh-1", payload["did"])
				}
				fmt.Fprint(w, `&&&START&&&{"code":0,"result":{"pri_address":"0x0012","mac":"aa:bb:cc:dd:ee:ff"}}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, session := startTestSession(t, srv)

	first, err := session.Poll(context.Background())
	if err != nil {
		t.Fatalf("first Poll: %v", err)
	}
	if first.State != PollWaiting {
		t.Fatalf("first state = %q, want waiting", first.State)
	}

	second, err := session.Poll(context.Background())
	if err != nil {
		t.Fatalf("second Poll: %v", err)
	}
	if second.State != PollConfirmed {
		t.Fatalf("second state = %q (%v), want confirmed", second.State, second.Err)
	}
	keys := second.Keys
	if keys == nil {
		t.Fatal("confirmed result has no keys")
	}
	if keys.NetKey != testNetKey || keys.AppKey != testAppKey {
		t.Fatalf("keys = %+v", keys)
	}
	if keys.IVIndex != 26 {
		t.Fatalf("IVIndex = %d, want 26", keys.IVIndex)
	}
	if len(keys.Devices) != 1 {
		t.Fatalf("devices = %+v, want only the Mesh device", keys.Devices)
	}
	device := keys.Devices[0]
	if device.DID != "mesh-1" || device.Name != "Switch" || device.Room != "Kitchen" {
		t.Fatalf("device = %+v", device)
	}
	if device.MAC != "AABBCCDDEEFF" {
		t.Fatalf("MAC = %q", device.MAC)
	}
	if !device.HasUnicast || device.Unicast != 0x12 {
		t.Fatalf("unicast = %d/%v, want 0x12/true", device.Unicast, device.HasUnicast)
	}

	mu.Lock()
	gotCalls := map[string]int{}
	for path, count := range apiCalls {
		gotCalls[path] = count
	}
	mu.Unlock()
	if gotCalls["/v2/blemesh/ctl_info"] != 1 || gotCalls["/home/device_list"] != 1 || gotCalls["/v2/blemesh/query_dev"] != 1 {
		t.Fatalf("API calls = %v", gotCalls)
	}

	// The cookie jar must be dropped once extraction ends.
	if cookies := session.client.Jar.Cookies(mustParseURL(t, srv.URL)); len(cookies) != 0 {
		t.Fatalf("cookie jar not cleared: %v", cookies)
	}

	// Terminal results are cached; no additional network traffic.
	third, err := session.Poll(context.Background())
	if err != nil || third.State != PollConfirmed {
		t.Fatalf("cached Poll = %+v, %v", third, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if apiCalls["/v2/blemesh/ctl_info"] != 1 {
		t.Fatalf("cached poll repeated API calls: %v", apiCalls)
	}
}

func TestPollExpiredCodes(t *testing.T) {
	for _, code := range []int{70016, 87001, 10002} {
		t.Run(fmt.Sprintf("code_%d", code), func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/longPolling/loginUrl" {
					writeLoginResponse(t, w, srv)
					return
				}
				fmt.Fprintf(w, `&&&START&&&{"code":%d,"desc":"expired"}`, code)
			}))
			defer srv.Close()

			_, session := startTestSession(t, srv)
			result, err := session.Poll(context.Background())
			if err != nil {
				t.Fatalf("Poll: %v", err)
			}
			if result.State != PollExpired {
				t.Fatalf("state = %q, want expired", result.State)
			}
			if result.Err == nil || !strings.Contains(result.Err.Error(), "过期") {
				t.Fatalf("Err = %v", result.Err)
			}
		})
	}
}

func TestPollRiskControl(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/longPolling/loginUrl" {
			writeLoginResponse(t, w, srv)
			return
		}
		fmt.Fprint(w, `&&&START&&&{"code":0,"notificationUrl":"https://account.xiaomi.com/risk/verify?token=1"}`)
	}))
	defer srv.Close()

	_, session := startTestSession(t, srv)
	result, err := session.Poll(context.Background())
	if err == nil {
		t.Fatal("risk control must return an error")
	}
	if result.State != PollError {
		t.Fatalf("state = %q, want error", result.State)
	}
	if !strings.Contains(err.Error(), "安全验证") || !strings.Contains(err.Error(), "risk/verify") {
		t.Fatalf("error = %v", err)
	}
}

func TestPollAPICodeError(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/longPolling/loginUrl":
			writeLoginResponse(t, w, srv)
		case "/lp":
			fmt.Fprintf(w, "&&&START&&&{\"code\":0,\"location\":%q,\"ssecurity\":%q,\"userId\":%q}",
				srv.URL+"/sts", testSSecurity, testUserID)
		case "/sts":
			http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: testToken, Path: "/"})
			fmt.Fprint(w, `{}`)
		case "/app/v2/blemesh/ctl_info":
			verifyAPICall(t, r, "/v2/blemesh/ctl_info", testSSecurity, testToken, testUserID)
			fmt.Fprint(w, `{"code":-1,"message":"boom"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, session := startTestSession(t, srv)
	result, err := session.Poll(context.Background())
	if err == nil {
		t.Fatal("API error must be reported")
	}
	if result.State != PollError {
		t.Fatalf("state = %q, want error", result.State)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want *APIError", err, err)
	}
	if apiErr.Code != -1 || apiErr.Path != "/v2/blemesh/ctl_info" {
		t.Fatalf("APIError = %+v", apiErr)
	}
}

func TestSTSRedirectLimit(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		count := requests
		mu.Unlock()
		if count <= maxSTSHops+1 {
			http.Redirect(w, r, fmt.Sprintf("/hop/%d", count+1), http.StatusFound)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: testToken, Path: "/"})
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()

	client := newTestCloud(t, srv)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := client.sessionClient(jar)
	if _, _, err := client.exchangeServiceToken(context.Background(), httpClient, srv.URL+"/hop/1"); err == nil {
		t.Fatal("redirect chain longer than the hop limit must fail")
	}
	mu.Lock()
	got := requests
	mu.Unlock()
	if got != maxSTSHops+1 {
		t.Fatalf("requests = %d, want %d", got, maxSTSHops+1)
	}
}

func TestPollCancelledContext(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/longPolling/loginUrl" {
			writeLoginResponse(t, w, srv)
			return
		}
		http.Error(w, "slow", http.StatusGatewayTimeout)
	}))
	defer srv.Close()

	_, session := startTestSession(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := session.Poll(ctx)
	if err == nil || result.State != PollError {
		t.Fatalf("Poll = %+v, %v; want error state", result, err)
	}
}

// verifyAPICall checks request signing, encryption and headers, then returns
// the decrypted data payload and the request's signed nonce.
func verifyAPICall(t *testing.T, r *http.Request, apiPath, ssecurity, token, userID string) (string, string) {
	t.Helper()
	if r.Method != http.MethodPost {
		t.Errorf("%s method = %s", apiPath, r.Method)
	}
	if got := r.Header.Get("MIOT-ENCRYPT-ALGORITHM"); got != "ENCRYPT-RC4" {
		t.Errorf("%s encryption header = %q", apiPath, got)
	}
	cookie := r.Header.Get("Cookie")
	for _, want := range []string{
		"serviceToken=" + token,
		"yetAnotherServiceToken=" + token,
		"userId=" + userID,
		"locale=zh_CN",
		"channel=MI_APP_STORE",
	} {
		if !strings.Contains(cookie, want) {
			t.Errorf("%s cookie %q does not contain %q", apiPath, cookie, want)
		}
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("%s read body: %v", apiPath, err)
		return "", ""
	}
	params := parseOrderedForm(t, string(raw))
	if len(params) < 4 {
		t.Errorf("%s params = %v", apiPath, params)
		return "", ""
	}
	tail := params[len(params)-3:]
	if tail[0].Key != "signature" || tail[1].Key != "ssecurity" || tail[2].Key != "_nonce" {
		t.Errorf("%s trailing params = %v", apiPath, tail)
		return "", ""
	}
	if tail[1].Value != ssecurity {
		t.Errorf("%s ssecurity mismatch", apiPath)
	}
	signedNonce, err := signNonce(tail[1].Value, tail[2].Value)
	if err != nil {
		t.Errorf("%s signNonce: %v", apiPath, err)
		return "", ""
	}
	encrypted := params[:len(params)-3]
	if want := computeSignature(http.MethodPost, apiPath, signedNonce, encrypted); tail[0].Value != want {
		t.Errorf("%s signature = %q, want %q", apiPath, tail[0].Value, want)
	}

	decrypted := make(map[string]string, len(encrypted))
	for _, param := range encrypted {
		decrypted[param.Key] = decryptParam(t, signedNonce, param.Value)
	}
	data, ok := decrypted["data"]
	if !ok {
		t.Errorf("%s has no data parameter: %v", apiPath, params)
		return "", signedNonce
	}
	if want := computeSignature(http.MethodPost, apiPath, signedNonce, []Param{{Key: "data", Value: data}}); decrypted["rc4_hash__"] != want {
		t.Errorf("%s rc4_hash__ = %q, want %q", apiPath, decrypted["rc4_hash__"], want)
	}
	return data, signedNonce
}

func parseOrderedForm(t *testing.T, body string) []Param {
	t.Helper()
	parts := strings.Split(body, "&")
	params := make([]Param, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		key, value, found := strings.Cut(part, "=")
		if !found {
			t.Errorf("malformed form part %q", part)
			continue
		}
		decodedKey, err := url.QueryUnescape(key)
		if err != nil {
			t.Errorf("form key %q: %v", key, err)
			continue
		}
		decodedValue, err := url.QueryUnescape(value)
		if err != nil {
			t.Errorf("form value %q: %v", value, err)
			continue
		}
		params = append(params, Param{Key: decodedKey, Value: decodedValue})
	}
	return params
}

func decryptParam(t *testing.T, signedNonce, encoded string) string {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(signedNonce)
	if err != nil {
		t.Errorf("decode signed nonce: %v", err)
		return ""
	}
	stream, err := newRC4Stream(key)
	if err != nil {
		t.Errorf("new RC4 stream: %v", err)
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Errorf("decode param: %v", err)
		return ""
	}
	return string(stream.xor(raw))
}

func encryptTestResponse(t *testing.T, signedNonce string, plain []byte) []byte {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(signedNonce)
	if err != nil {
		t.Errorf("decode signed nonce: %v", err)
		return nil
	}
	stream, err := newRC4Stream(key)
	if err != nil {
		t.Errorf("new RC4 stream: %v", err)
		return nil
	}
	return []byte(base64.StdEncoding.EncodeToString(stream.xor(plain)))
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestPollHTTPStatus(t *testing.T) {
	tests := []struct {
		status int
		state  PollState
	}{
		{http.StatusNotFound, PollExpired},
		{http.StatusGone, PollExpired},
		{http.StatusUnauthorized, PollError},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("status_%d", tt.status), func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/longPolling/loginUrl" {
					writeLoginResponse(t, w, srv)
					return
				}
				http.Error(w, "poll rejected", tt.status)
			}))
			defer srv.Close()

			_, session := startTestSession(t, srv)
			result, err := session.Poll(context.Background())
			if result.State != tt.state {
				t.Fatalf("state = %q, want %q", result.State, tt.state)
			}
			if tt.state == PollError && err == nil {
				t.Fatal("expected an error result")
			}
			if tt.state == PollExpired && err != nil {
				t.Fatalf("expired result returned error: %v", err)
			}
		})
	}
}

func TestStartQRToleratesQRImageFailure(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/longPolling/loginUrl":
			body := fmt.Sprintf(`{"code":0,"lp":%q,"loginUrl":%q,"qr":%q}`,
				srv.URL+"/lp", srv.URL+"/login", srv.URL+"/qr")
			fmt.Fprint(w, "&&&START&&&"+body)
		case "/qr":
			http.Error(w, "image unavailable", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newTestCloud(t, srv)
	session, err := client.StartQR(context.Background())
	if err != nil {
		t.Fatalf("StartQR: %v", err)
	}
	if len(session.QRImage) != 0 {
		t.Fatalf("QRImage = %x, want empty", session.QRImage)
	}
	if session.QRImageURL != srv.URL+"/qr" {
		t.Fatalf("QRImageURL = %q", session.QRImageURL)
	}
}

func TestSTSYetaTokenFallback(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "yetAnotherServiceToken", Value: "yet-token", Path: "/"})
		fmt.Fprint(w, `{"userId":"u-42"}`)
	}))
	defer srv.Close()

	client := newTestCloud(t, srv)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	token, userID, err := client.exchangeServiceToken(context.Background(), client.sessionClient(jar), srv.URL+"/sts")
	if err != nil {
		t.Fatalf("exchangeServiceToken: %v", err)
	}
	if token != "yet-token" {
		t.Fatalf("token = %q, want yet-token", token)
	}
	if userID != "u-42" {
		t.Fatalf("userID = %q, want u-42", userID)
	}
}

func TestPollToleratesMissingOptionalFields(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/longPolling/loginUrl":
			writeLoginResponse(t, w, srv)
		case "/lp":
			fmt.Fprintf(w, "&&&START&&&{\"code\":0,\"location\":%q,\"ssecurity\":%q,\"userId\":%q}",
				srv.URL+"/sts", testSSecurity, testUserID)
		case "/sts":
			http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: testToken, Path: "/"})
			fmt.Fprint(w, `{}`)
		case "/app/v2/blemesh/ctl_info":
			fmt.Fprintf(w, `{"code":0,"result":{"net_key":%q}}`, testNetKey)
		case "/app/home/device_list":
			fmt.Fprint(w, `{"code":0,"result":{"list":[{"did":"dev-9","model":"linp.switch.wq3"}]}}`)
		case "/app/v2/blemesh/query_dev":
			fmt.Fprint(w, `{"code":0,"result":{"dev_key":"00112233445566778899aabbccddeeff"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, session := startTestSession(t, srv)
	result, err := session.Poll(context.Background())
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if result.State != PollConfirmed {
		t.Fatalf("state = %q", result.State)
	}
	if result.Keys.NetKey != testNetKey || result.Keys.AppKey != "" {
		t.Fatalf("keys = %+v", result.Keys)
	}
	if len(result.Keys.Devices) != 1 {
		t.Fatalf("devices = %+v", result.Keys.Devices)
	}
	device := result.Keys.Devices[0]
	if device.DID != "dev-9" || device.Name != "dev-9" || device.MAC != "" || device.HasUnicast {
		t.Fatalf("device = %+v", device)
	}
}
