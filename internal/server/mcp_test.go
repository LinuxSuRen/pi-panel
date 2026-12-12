package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerTransport struct {
	token string
	base  http.RoundTripper
}

type testSkillsListParams struct {
	mcp.ParamsBase
}

type testSkillsListResult struct {
	mcp.ResultBase
	Skills []struct {
		URI string `json:"uri"`
	} `json:"skills"`
}

func TestMCPSkillsHTTPAuthentication(t *testing.T) {
	env := newTestEnv(t)
	status, _ := env.do(t, http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "skills/list",
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated skills/list = %d", status)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "skills-test", Version: "1"}, nil)
	if err := mcp.AddSendingCustomMethod[*testSkillsListParams, *testSkillsListResult](client, "skills/list"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: env.server.URL + "/mcp", HTTPClient: &http.Client{Transport: &bearerTransport{token: testMCPToken}},
		MaxRetries: -1, DisableStandaloneSSE: true,
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := mcp.CallCustomMethod[*testSkillsListParams, *testSkillsListResult](ctx, session, "skills/list", &testSkillsListParams{})
	if err != nil || len(result.Skills) != 1 || result.Skills[0].URI != "skill://pi-panel/SKILL.md" {
		t.Fatalf("authenticated skills/list = %+v, %v", result, err)
	}
	content, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: result.Skills[0].URI})
	if err != nil || len(content.Contents) != 1 || !strings.Contains(content.Contents[0].Text, "set_switch_temporary") {
		t.Fatalf("authenticated resources/read = %+v, %v", content, err)
	}
}

func TestMCPBluetoothSwitchSharesDashboardState(t *testing.T) {
	device := bluetooth.Device{ID: "112233445566", Name: "Fan", Address: "sample-address", Serial: "12345678FA0001", MAC: "112233445566"}
	fake := &fakeBluetooth{}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	if err := env.store.AddBluetoothDevice(device); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             env.server.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: &bearerTransport{token: testMCPToken}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "set_bluetooth_switch", Arguments: map[string]any{"id": device.ID, "on": true},
	})
	if err != nil || result.IsError || !fake.on {
		t.Fatalf("Bluetooth MCP set: result=%+v err=%v", result, err)
	}
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})
	if status, body := env.do(t, http.MethodGet, "/api/dashboard", nil); status != http.StatusOK || !strings.Contains(string(body), `"type":"midea_fan","on":true`) {
		t.Fatalf("dashboard did not reflect MCP control: %d %s", status, body)
	}
}

func TestMCPSettingsToggle(t *testing.T) {
	env := newTestEnv(t)
	if status, _ := env.do(t, http.MethodPut, "/api/settings/mcp", map[string]bool{"enabled": false}); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated update = %d", status)
	}
	env.login(t, initialPassword)
	if status, body := env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword, "new_password": changedPassword,
	}); status != http.StatusOK {
		t.Fatalf("change password = %d %s", status, body)
	}
	for _, invalid := range []any{map[string]any{}, map[string]any{"enabled": nil}, map[string]any{"enabled": "false"}, map[string]any{"enabled": false, "extra": true}} {
		if status, body := env.do(t, http.MethodPut, "/api/settings/mcp", invalid); status != http.StatusBadRequest {
			t.Fatalf("invalid update = %d %s", status, body)
		}
	}
	for _, enabled := range []bool{false, true} {
		status, body := env.do(t, http.MethodPut, "/api/settings/mcp", map[string]bool{"enabled": enabled})
		if status != http.StatusOK {
			t.Fatalf("update MCP = %d %s", status, body)
		}
		var data struct {
			MCP struct {
				Enabled   bool `json:"enabled"`
				Available bool `json:"available"`
			} `json:"mcp"`
		}
		if err := decodeData(body, &data); err != nil {
			t.Fatal(err)
		}
		if data.MCP.Enabled != enabled || !data.MCP.Available {
			t.Fatalf("MCP settings = %+v", data.MCP)
		}
		reloaded, err := store.Open(filepath.Dir(env.store.Path()))
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.Settings().MCP.Enabled != enabled {
			t.Fatalf("persisted enabled = %v, want %v", reloaded.Settings().MCP.Enabled, enabled)
		}
		restarted, err := New(Config{Store: reloaded, GPIO: env.mock, Sessions: auth.NewSessions(time.Hour), MCPToken: testMCPToken})
		if err != nil {
			t.Fatal(err)
		}
		recorder := httptest.NewRecorder()
		restarted.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/mcp", nil))
		want := http.StatusNotFound
		if enabled {
			want = http.StatusUnauthorized
		}
		if recorder.Code != want {
			t.Fatalf("MCP after restart with enabled=%v = %d", enabled, recorder.Code)
		}
		status, body = env.do(t, http.MethodPost, "/mcp", map[string]any{})
		if status != want {
			t.Fatalf("MCP request with enabled=%v = %d %s", enabled, status, body)
		}
		req, err := http.NewRequest(http.MethodPost, env.server.URL+"/mcp", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+testMCPToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if (!enabled && resp.StatusCode != http.StatusNotFound) || (enabled && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized)) {
			t.Fatalf("authenticated MCP request with enabled=%v = %d", enabled, resp.StatusCode)
		}
	}
}

func TestMCPTokenRequiresAuthenticatedAdmin(t *testing.T) {
	env := newTestEnv(t)
	if status, _ := env.do(t, http.MethodGet, "/api/settings/mcp/token", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated token request = %d", status)
	}
	env.login(t, initialPassword)
	if status, _ := env.do(t, http.MethodGet, "/api/settings/mcp/token", nil); status != http.StatusForbidden {
		t.Fatalf("token before password change = %d", status)
	}
	if status, body := env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword, "new_password": changedPassword,
	}); status != http.StatusOK {
		t.Fatalf("change password = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPut, "/api/settings/mcp", map[string]bool{"enabled": false}); status != http.StatusOK {
		t.Fatalf("disable MCP = %d %s", status, body)
	}
	resp, err := env.client.Get(env.server.URL + "/api/settings/mcp/token")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("token response = %d cache=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	var response struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Data.Token != testMCPToken {
		t.Fatal("returned token does not match configured token")
	}
	status, body := env.do(t, http.MethodGet, "/api/settings", nil)
	if status != http.StatusOK || strings.Contains(string(body), testMCPToken) {
		t.Fatalf("settings leaked token or failed: status %d", status)
	}
}

func TestMCPUnavailableWithStartupDisable(t *testing.T) {
	env := newTestEnv(t)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword, "new_password": changedPassword,
	})
	srv, err := New(Config{Store: env.store, GPIO: env.mock, Sessions: auth.NewSessions(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	env.server = ts
	if status := env.login(t, changedPassword); status != http.StatusOK {
		t.Fatalf("login = %d", status)
	}
	status, body := env.do(t, http.MethodGet, "/api/settings", nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"mcp":{"available":false,"enabled":false}`) {
		t.Fatalf("settings = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPut, "/api/settings/mcp", map[string]bool{"enabled": true})
	if status != http.StatusConflict || !strings.Contains(string(body), "mcp_unavailable") {
		t.Fatalf("enable MCP = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPost, "/mcp", map[string]any{}); status != http.StatusNotFound {
		t.Fatalf("MCP request = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, "/api/settings/mcp/token", nil); status != http.StatusConflict || !strings.Contains(string(body), "mcp_unavailable") {
		t.Fatalf("token when MCP unavailable = %d %s", status, body)
	}
}

func (t *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func TestMCPRequiresBearerToken(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.do(t, http.MethodPost, "/mcp", map[string]any{})
	if status != http.StatusUnauthorized || !strings.Contains(string(body), "unauthorized") {
		t.Fatalf("unauthenticated mcp = %d %s", status, body)
	}

	req, err := http.NewRequest(http.MethodPost, env.server.URL+"/mcp", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer wrong-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", resp.StatusCode)
	}
}

func TestMCPEndpointControlsSwitch(t *testing.T) {
	env := newTestEnv(t)
	if err := env.store.SetAlias(17, "摄像头开关"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "pi-panel-test", Version: "v0.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             env.server.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: &bearerTransport{token: testMCPToken}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "set_switch",
		Arguments: map[string]any{"name": "摄像头开关", "on": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("set_switch returned error: %+v", result.Content)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Pin int  `json:"pin"`
		On  bool `json:"on"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatal(err)
	}
	if info.Pin != 17 || !info.On {
		t.Fatalf("switch result = %+v", info)
	}
	if level, owned, _ := env.mock.Get(17); !owned || level != 1 {
		t.Fatalf("mock pin 17 = %v owned=%v, want high", level, owned)
	}
}
