package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPPowerConfirmation(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BootstrapAdmin("admin", "unused"); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessions(time.Hour)
	token, err := sessions.CreateSSO("admin")
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	srv, err := New(Config{
		Store: st, GPIO: gpio.NewMock(), Sessions: sessions, MCPToken: testMCPToken,
		PowerAction: func(_ context.Context, action, password string) error {
			if password != "correct" {
				return errors.New("验证失败")
			}
			actions = append(actions, action)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: &bearerTransport{token: testMCPToken}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	request := func(tool string) string {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]any{}})
		if err != nil || result.IsError {
			t.Fatalf("call %s: result=%+v err=%v", tool, result, err)
		}
		content, ok := result.StructuredContent.(map[string]any)
		if !ok {
			t.Fatalf("unexpected result: %#v", result.StructuredContent)
		}
		path, ok := content["confirmation_path"].(string)
		if !ok || !strings.HasPrefix(path, "/power/") {
			t.Fatalf("invalid path: %#v", content)
		}
		return path
	}
	browser := func(method, path, origin string, form url.Values, authenticated bool) int {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		if authenticated {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	path := request("reboot_system")
	if len(actions) != 0 {
		t.Fatal("request executed before confirmation")
	}
	if got := browser("GET", path, "", nil, false); got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated page = %d", got)
	}
	if got := browser("GET", path, "", nil, true); got != http.StatusOK {
		t.Fatalf("confirmation page = %d", got)
	}
	form := url.Values{"confirm": {"yes"}, "password": {"correct"}}
	if got := browser("POST", path, "http://other.example", form, true); got != http.StatusForbidden {
		t.Fatalf("cross-origin submission = %d", got)
	}
	if got := browser("POST", path, ts.URL, url.Values{"password": {"correct"}}, true); got != http.StatusBadRequest {
		t.Fatalf("missing confirmation = %d", got)
	}
	if got := browser("POST", path, ts.URL, url.Values{"confirm": {"yes"}, "password": {"wrong"}}, true); got != http.StatusForbidden {
		t.Fatalf("wrong password = %d", got)
	}
	if got := browser("POST", path, ts.URL, form, true); got != http.StatusNotFound {
		t.Fatalf("replayed request = %d", got)
	}
	for _, tc := range []struct{ tool, action string }{{"reboot_system", "reboot"}, {"shutdown_system", "shutdown"}} {
		path := request(tc.tool)
		if got := browser("POST", path, ts.URL, form, true); got != http.StatusOK {
			t.Fatalf("%s confirmation = %d", tc.tool, got)
		}
		if actions[len(actions)-1] != tc.action {
			t.Fatalf("actions = %v", actions)
		}
	}
}

func TestPowerRequestsExpireAndUnavailable(t *testing.T) {
	p := newPowerRequests(nil)
	if _, err := p.create("reboot"); err == nil {
		t.Fatal("unavailable power action accepted")
	}
	p = newPowerRequests(func(context.Context, string, string) error { return nil })
	p.pending["expired"] = powerRequest{action: "shutdown", expires: time.Now().Add(-time.Second)}
	if _, ok := p.find("expired", false); ok {
		t.Fatal("expired request accepted")
	}
}
