package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/xiaomi"
)

const (
	testXiaomiNetKey = "00112233445566778899aabbccddeeff"
	testXiaomiAppKey = "ffeeddccbbaa99887766554433221100"
	testXiaomiDevice = "xiaomi-did-1"
)

// fakeXiaomiLogin replays a scripted sequence of QR polls.
type fakeXiaomiLogin struct {
	mu      sync.Mutex
	image   []byte
	expires time.Time
	results []xiaomi.PollResult
	index   int
}

func (l *fakeXiaomiLogin) Image() []byte { return l.image }

func (l *fakeXiaomiLogin) ExpiresAt() time.Time { return l.expires }

func (l *fakeXiaomiLogin) Poll(context.Context) (xiaomi.PollResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.results) == 0 {
		return xiaomi.PollResult{State: xiaomi.PollWaiting}, nil
	}
	index := l.index
	if index >= len(l.results) {
		index = len(l.results) - 1
	} else {
		l.index++
	}
	result := l.results[index]
	return result, result.Err
}

// fakeXiaomiAuth returns one scripted login or a start error.
type fakeXiaomiAuth struct {
	login *fakeXiaomiLogin
	err   error
}

func (a fakeXiaomiAuth) Start(context.Context) (XiaomiLogin, error) {
	if a.err != nil {
		return nil, a.err
	}
	return a.login, nil
}

// fakeMesh records what the handler asked the BlueZ client to do.
type fakeMesh struct {
	mu        sync.Mutex
	netKey    string
	appKey    string
	ivIndex   uint32
	unicast   uint16
	imported  bool
	commands  []fakeMeshCommand
	closed    bool
	status    func(unicast uint16, on bool)
	deliver   bool
	reportOn  *bool
	reportFor map[uint16]bool
	requested []uint16
}

type fakeMeshCommand struct {
	dst uint16
	on  bool
}

func (m *fakeMesh) ImportNetwork(netKey, appKey []byte, ivIndex uint32, unicast uint16) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.netKey = hex.EncodeToString(netKey)
	m.appKey = hex.EncodeToString(appKey)
	m.ivIndex = ivIndex
	m.unicast = unicast
	m.imported = true
	return nil
}

func (m *fakeMesh) SetOnOff(dst uint16, on bool) error {
	m.mu.Lock()
	m.commands = append(m.commands, fakeMeshCommand{dst: dst, on: on})
	handler, deliver, reported := m.status, m.deliver, on
	if m.reportOn != nil {
		reported = *m.reportOn
	}
	m.mu.Unlock()
	if deliver && handler != nil {
		handler(dst, reported)
	}
	return nil
}

func (m *fakeMesh) RequestStatus(dst uint16) error {
	m.mu.Lock()
	m.requested = append(m.requested, dst)
	handler, deliver := m.status, m.deliver
	reported, ok := m.reportFor[dst]
	m.mu.Unlock()
	if deliver && handler != nil && ok {
		handler(dst, reported)
	}
	return nil
}

func (m *fakeMesh) OnStatus(handler func(unicast uint16, on bool)) {
	m.mu.Lock()
	m.status = handler
	m.mu.Unlock()
}

func (m *fakeMesh) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

// newXiaomiEnv returns an authenticated environment past the forced password
// change, with a clean Mesh unicast environment.
func newXiaomiEnv(t *testing.T) *testEnv {
	return newXiaomiEnvWithConfig(t, nil)
}

// newXiaomiEnvWithConfig 默认把 Mesh 后端设为 mock：单元测试不允许访问系统
// D-Bus，需要真实路径的用例自己注入 XiaomiMesh 或改这个开关。
func newXiaomiEnvWithConfig(t *testing.T, mutate func(*Config)) *testEnv {
	t.Helper()
	// 单测不需要真等 3 秒的设备回报窗口。
	previous := xiaomiMeshConfirmTimeout
	xiaomiMeshConfirmTimeout = 150 * time.Millisecond
	t.Cleanup(func() { xiaomiMeshConfirmTimeout = previous })
	t.Setenv(meshUnicastEnv, "")
	env := newTestEnvWithConfig(t, noopOneWire{}, nil, func(cfg *Config) {
		cfg.MeshBackend = "mock"
		if mutate != nil {
			mutate(cfg)
		}
	})
	if status := env.login(t, initialPassword); status != http.StatusOK {
		t.Fatalf("login = %d", status)
	}
	if status, body := env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	}); status != http.StatusOK {
		t.Fatalf("change password = %d %s", status, body)
	}
	return env
}

func startXiaomiLogin(t *testing.T, env *testEnv) (string, string) {
	t.Helper()
	status, body := env.do(t, http.MethodPost, "/api/xiaomi/login", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("start login = %d %s", status, body)
	}
	var payload struct {
		Data struct {
			SessionID string `json:"session_id"`
			QRDataURI string `json:"qr_data_uri"`
			ExpiresAt string `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode start login: %v (%s)", err, body)
	}
	if payload.Data.SessionID == "" {
		t.Fatalf("session_id is empty: %s", body)
	}
	if payload.Data.ExpiresAt == "" {
		t.Fatalf("expires_at is empty: %s", body)
	}
	if _, err := time.Parse(time.RFC3339, payload.Data.ExpiresAt); err != nil {
		t.Fatalf("expires_at %q is not RFC3339: %v", payload.Data.ExpiresAt, err)
	}
	return payload.Data.SessionID, payload.Data.QRDataURI
}

func pollXiaomiLogin(t *testing.T, env *testEnv, id string) (int, map[string]any, []byte) {
	t.Helper()
	status, body := env.do(t, http.MethodGet, "/api/xiaomi/login/"+id, nil)
	var payload struct {
		Data map[string]any `json:"data"`
	}
	if status == http.StatusOK {
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode poll: %v (%s)", err, body)
		}
	}
	return status, payload.Data, body
}

func TestXiaomiRoutesRequireAuth(t *testing.T) {
	env := newTestEnv(t)
	cases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/xiaomi/login", map[string]any{}},
		{http.MethodGet, "/api/xiaomi/login/abc", nil},
		{http.MethodGet, "/api/xiaomi/devices", nil},
		{http.MethodGet, "/api/xiaomi/status", nil},
		{http.MethodPut, "/api/xiaomi/devices/" + testXiaomiDevice + "/power", map[string]any{"power": true}},
	}
	for _, tc := range cases {
		status, body := env.do(t, tc.method, tc.path, tc.body)
		if status != http.StatusUnauthorized {
			t.Errorf("%s %s = %d %s, want 401", tc.method, tc.path, status, body)
		}
		if bytes.Contains(body, []byte(`"devices"`)) || bytes.Contains(body, []byte("data")) {
			t.Errorf("%s %s leaked data: %s", tc.method, tc.path, body)
		}
	}
}

func TestXiaomiLoginStartCloudErrorIsSanitized(t *testing.T) {
	env := newXiaomiEnv(t)
	env.srv.cfg.XiaomiAuth = fakeXiaomiAuth{
		err: errors.New("request https://account.xiaomi.com/lp?token=topsecret failed"),
	}
	status, body := env.do(t, http.MethodPost, "/api/xiaomi/login", map[string]any{})
	if status != http.StatusBadGateway {
		t.Fatalf("start login = %d %s, want 502", status, body)
	}
	if !bytes.Contains(body, []byte("xiaomi_cloud_error")) {
		t.Fatalf("missing stable code: %s", body)
	}
	for _, secret := range []string{"topsecret", "account.xiaomi.com", "https://"} {
		if bytes.Contains(body, []byte(secret)) {
			t.Errorf("response leaked %q: %s", secret, body)
		}
	}
}

func TestXiaomiLoginPollStateMachine(t *testing.T) {
	env := newXiaomiEnv(t)
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	login := &fakeXiaomiLogin{
		image:   png,
		expires: time.Now().Add(5 * time.Minute),
		results: []xiaomi.PollResult{
			{State: xiaomi.PollWaiting},
			{State: xiaomi.PollConfirmed, Keys: &xiaomi.MeshKeys{
				NetKey:  strings.ToUpper(testXiaomiNetKey),
				AppKey:  testXiaomiAppKey,
				IVIndex: 2,
				Devices: []xiaomi.MeshDevice{
					{
						DID: testXiaomiDevice, Name: "客厅灯", Model: "yeelink.light.bslamp2",
						MAC: "AA:BB:CC:DD:EE:FF", Room: "客厅", Unicast: 0x0104, HasUnicast: true,
					},
					{
						DID: "xiaomi-did-2", Name: "台灯", Model: "yeelink.light.lamp1",
						Unicast: 0, HasUnicast: false,
					},
				},
			}},
		},
	}
	env.srv.cfg.XiaomiAuth = fakeXiaomiAuth{login: login}

	sessionID, qrDataURI := startXiaomiLogin(t, env)
	if !strings.HasPrefix(qrDataURI, xiaomiQRDataPrefix) {
		t.Fatalf("qr_data_uri = %q", qrDataURI)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(qrDataURI, xiaomiQRDataPrefix))
	if err != nil || !bytes.Equal(decoded, png) {
		t.Fatalf("qr image = %x, err=%v, want %x", decoded, err, png)
	}

	status, data, body := pollXiaomiLogin(t, env, sessionID)
	if status != http.StatusOK || data["state"] != "waiting" {
		t.Fatalf("first poll = %d %s", status, body)
	}

	status, data, body = pollXiaomiLogin(t, env, sessionID)
	if status != http.StatusOK || data["state"] != "done" {
		t.Fatalf("second poll = %d %s", status, body)
	}
	devices, ok := data["devices"].([]any)
	if !ok || len(devices) != 2 {
		t.Fatalf("done devices = %#v", data["devices"])
	}

	if status, _, body = pollXiaomiLogin(t, env, sessionID); status != http.StatusNotFound || !bytes.Contains(body, []byte("xiaomi_login_not_found")) {
		t.Fatalf("poll after done = %d %s", status, body)
	}

	state := env.store.Xiaomi()
	if state.Keys == nil {
		t.Fatal("keys were not persisted")
	}
	if state.Keys.NetKey != testXiaomiNetKey || state.Keys.AppKey != testXiaomiAppKey {
		t.Fatalf("stored keys = %+v", *state.Keys)
	}
	if state.Keys.IVIndex != 2 || state.Keys.Imported {
		t.Fatalf("stored key flags = %+v", *state.Keys)
	}
	if len(state.Devices) != 2 || state.Devices[0].On != nil {
		t.Fatalf("stored devices = %+v", state.Devices)
	}

	// Device list endpoint mirrors the persisted list.
	status, body = env.do(t, http.MethodGet, "/api/xiaomi/devices", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte("客厅灯")) || !bytes.Contains(body, []byte(`"unicast":260`)) {
		t.Fatalf("devices = %d %s", status, body)
	}

	// Status reports the cloud keys as not yet imported.
	status, body = env.do(t, http.MethodGet, "/api/xiaomi/status", nil)
	if status != http.StatusOK ||
		!bytes.Contains(body, []byte(`"keys_imported":false`)) ||
		!bytes.Contains(body, []byte(`"mesh_ready":false`)) ||
		!bytes.Contains(body, []byte(`"devices_count":2`)) {
		t.Fatalf("status = %d %s", status, body)
	}
}

func TestXiaomiLoginPollErrorAndExpired(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G'}

	t.Run("error is sanitized", func(t *testing.T) {
		env := newXiaomiEnv(t)
		env.srv.cfg.XiaomiAuth = fakeXiaomiAuth{login: &fakeXiaomiLogin{
			image: png,
			results: []xiaomi.PollResult{{
				State: xiaomi.PollError,
				Err:   errors.New("risk control at https://account.xiaomi.com/verify?token=topsecret"),
			}},
		}}
		sessionID, _ := startXiaomiLogin(t, env)
		status, data, body := pollXiaomiLogin(t, env, sessionID)
		if status != http.StatusOK || data["state"] != "error" {
			t.Fatalf("poll = %d %s", status, body)
		}
		if message, _ := data["error"].(string); !strings.Contains(message, "登录失败") {
			t.Fatalf("error message = %q", message)
		}
		for _, secret := range []string{"topsecret", "account.xiaomi.com", "https://"} {
			if bytes.Contains(body, []byte(secret)) {
				t.Errorf("response leaked %q: %s", secret, body)
			}
		}
	})

	t.Run("expired", func(t *testing.T) {
		env := newXiaomiEnv(t)
		env.srv.cfg.XiaomiAuth = fakeXiaomiAuth{login: &fakeXiaomiLogin{
			image: png,
			results: []xiaomi.PollResult{{
				State: xiaomi.PollExpired,
				Err:   errors.New("二维码已过期"),
			}},
		}}
		sessionID, _ := startXiaomiLogin(t, env)
		status, data, body := pollXiaomiLogin(t, env, sessionID)
		if status != http.StatusOK || data["state"] != "expired" {
			t.Fatalf("poll = %d %s", status, body)
		}
		if status, _, body = pollXiaomiLogin(t, env, sessionID); status != http.StatusNotFound {
			t.Fatalf("poll after expiry = %d %s", status, body)
		}
	})
}

func TestXiaomiPowerValidationAndMockBackend(t *testing.T) {
	env := newXiaomiEnv(t)

	// Without keys the endpoint must report a stable login error.
	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": true})
	if status != http.StatusConflict || !bytes.Contains(body, []byte("xiaomi_not_logged_in")) {
		t.Fatalf("power without login = %d %s", status, body)
	}

	seedXiaomiLogin(t, env)

	// Missing power and unknown device are rejected before any mesh traffic.
	status, body = env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("invalid_request")) {
		t.Fatalf("missing power = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPut, "/api/xiaomi/devices/missing/power", map[string]any{"power": true})
	if status != http.StatusNotFound || !bytes.Contains(body, []byte("xiaomi_not_found")) {
		t.Fatalf("unknown device = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPut, "/api/xiaomi/devices/xiaomi-did-2/power", map[string]any{"power": true})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("xiaomi_unicast_missing")) {
		t.Fatalf("device without unicast = %d %s", status, body)
	}

	// --mesh-backend mock 拒绝 Mesh 控制，避免单测触碰系统 D-Bus。
	status, body = env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": true})
	if status != http.StatusServiceUnavailable || !bytes.Contains(body, []byte("mesh_unavailable")) {
		t.Fatalf("mock backend power = %d %s", status, body)
	}
	if state := env.store.Xiaomi(); len(state.Devices) == 0 || state.Devices[0].On != nil {
		t.Fatalf("failed control must not record power: %+v", state.Devices)
	}
}

func TestXiaomiPowerUpdatesDeviceState(t *testing.T) {
	env := newXiaomiEnv(t)
	seedXiaomiLogin(t, env)
	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": true})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"power":true`)) {
		t.Fatalf("power on = %d %s", status, body)
	}
	if !mesh.imported {
		t.Fatal("mesh network was not imported")
	}
	if mesh.netKey != testXiaomiNetKey || mesh.appKey != testXiaomiAppKey || mesh.ivIndex != 7 {
		t.Fatalf("imported keys = %s/%s iv=%d", mesh.netKey, mesh.appKey, mesh.ivIndex)
	}
	if mesh.unicast == 0 || mesh.unicast > 0x7fff {
		t.Fatalf("panel unicast = 0x%04X", mesh.unicast)
	}
	if len(mesh.commands) != 1 || mesh.commands[0].dst != 0x0104 || !mesh.commands[0].on {
		t.Fatalf("mesh commands = %+v", mesh.commands)
	}

	state := env.store.Xiaomi()
	if len(state.Devices) == 0 || state.Devices[0].On == nil || !*state.Devices[0].On {
		t.Fatalf("stored device = %+v", state.Devices)
	}
	if state.Keys == nil || !state.Keys.Imported {
		t.Fatalf("keys import flag = %+v", state.Keys)
	}

	status, body = env.do(t, http.MethodGet, "/api/xiaomi/status", nil)
	if status != http.StatusOK ||
		!bytes.Contains(body, []byte(`"keys_imported":true`)) ||
		!bytes.Contains(body, []byte(`"mesh_ready":true`)) {
		t.Fatalf("status after control = %d %s", status, body)
	}

	status, body = env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": false})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"power":false`)) {
		t.Fatalf("power off = %d %s", status, body)
	}
	if len(mesh.commands) != 2 || mesh.commands[1].on {
		t.Fatalf("mesh commands = %+v", mesh.commands)
	}
	if state = env.store.Xiaomi(); state.Devices[0].On == nil || *state.Devices[0].On {
		t.Fatalf("stored device after off = %+v", state.Devices)
	}
}

// seedXiaomiLogin stores a small device list without exercising the cloud flow.
func seedXiaomiLogin(t *testing.T, env *testEnv) {
	t.Helper()
	if _, err := env.store.SaveXiaomiLogin(
		store.XiaomiKeys{NetKey: testXiaomiNetKey, AppKey: testXiaomiAppKey, IVIndex: 7},
		[]store.XiaomiDevice{
			{DID: testXiaomiDevice, Name: "客厅灯", Model: "yeelink.light.bslamp2", Unicast: 0x0104, HasUnicast: true},
			{DID: "xiaomi-did-2", Name: "台灯", Model: "yeelink.light.lamp1"},
		},
	); err != nil {
		t.Fatalf("seed xiaomi login: %v", err)
	}
}

func TestXiaomiNewAccountResetsMesh(t *testing.T) {
	env := newXiaomiEnv(t)
	seedXiaomiLogin(t, env)
	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": true})
	if status != http.StatusOK {
		t.Fatalf("power on = %d %s", status, body)
	}

	// Logging into an account with different Mesh keys must drop the node
	// imported for the previous network.
	if _, err := env.srv.saveXiaomiLogin(xiaomi.MeshKeys{
		NetKey:  "11111111111111111111111111111111",
		AppKey:  "22222222222222222222222222222222",
		IVIndex: 1,
	}); err != nil {
		t.Fatalf("save new account: %v", err)
	}
	mesh.mu.Lock()
	closed := mesh.closed
	mesh.mu.Unlock()
	if !closed {
		t.Fatal("previous mesh node was not closed after switching accounts")
	}
	status, body = env.do(t, http.MethodGet, "/api/xiaomi/status", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"mesh_ready":false`)) {
		t.Fatalf("status after account switch = %d %s", status, body)
	}
	if state := env.store.Xiaomi(); state.Keys == nil || state.Keys.Imported {
		t.Fatalf("new keys must start unimported: %+v", state.Keys)
	}
}

// TestXiaomiPowerWaitsForDeviceReport 校验控制结果以设备回报为准。
func TestXiaomiPowerWaitsForDeviceReport(t *testing.T) {
	env := newXiaomiEnv(t)
	seedXiaomiLogin(t, env)
	mesh := &fakeMesh{deliver: true}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": true})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"confirmed":true`)) {
		t.Fatalf("power = %d %s", status, body)
	}
	state := env.store.Xiaomi()
	if state.Devices[0].On == nil || !*state.Devices[0].On {
		t.Fatalf("device state = %+v, want confirmed on", state.Devices[0])
	}
}

// TestXiaomiPowerReportsDeviceState 校验设备回报与请求不一致时以回报为准。
func TestXiaomiPowerReportsDeviceState(t *testing.T) {
	env := newXiaomiEnv(t)
	seedXiaomiLogin(t, env)
	reported := false
	mesh := &fakeMesh{deliver: true, reportOn: &reported}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": true})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"power":false`)) {
		t.Fatalf("power = %d %s, want the device reported state", status, body)
	}
	state := env.store.Xiaomi()
	if state.Devices[0].On == nil || *state.Devices[0].On {
		t.Fatalf("device state = %+v, want reported off", state.Devices[0])
	}
}

// TestXiaomiPowerUnconfirmedFallsBack 校验设备不回报时仍保持可用，但标记未确认。
func TestXiaomiPowerUnconfirmedFallsBack(t *testing.T) {
	env := newXiaomiEnv(t)
	seedXiaomiLogin(t, env)
	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/"+testXiaomiDevice+"/power", map[string]any{"power": true})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"confirmed":false`)) {
		t.Fatalf("unconfirmed power = %d %s", status, body)
	}
	state := env.store.Xiaomi()
	if state.Devices[0].On == nil || !*state.Devices[0].On {
		t.Fatalf("device state = %+v, want the requested fallback state", state.Devices[0])
	}
}

// TestXiaomiRefreshReadsReportedStates 校验手工刷新会把设备回报写回存储。
func TestXiaomiRefreshReadsReportedStates(t *testing.T) {
	env := newXiaomiEnv(t)
	seedXiaomiLogin(t, env)
	mesh := &fakeMesh{deliver: true, reportFor: map[uint16]bool{0x0104: true}}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPost, "/api/xiaomi/devices/refresh", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("refresh = %d %s", status, body)
	}
	if !bytes.Contains(body, []byte(`"unanswered":[]`)) {
		t.Fatalf("refresh body = %s, want no unanswered devices", body)
	}
	state := env.store.Xiaomi()
	if state.Devices[0].On == nil || !*state.Devices[0].On {
		t.Fatalf("device state = %+v, want reported on", state.Devices[0])
	}
	if len(mesh.requested) == 0 || mesh.requested[0] != 0x0104 {
		t.Fatalf("requested unicasts = %v", mesh.requested)
	}
}
