package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
	"github.com/LinuxSuRen/pi-panel/internal/board"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/sensor"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/system"
)

const (
	initialPassword = "initial-password-123"
	changedPassword = "changed-password-456"
	testMCPToken    = "test-mcp-token-0123456789abcdef"
)

type testEnv struct {
	store  *store.Store
	mock   *gpio.Mock
	srv    *Server
	server *httptest.Server
	client *http.Client
	pwFile string
}

func newTestEnv(t *testing.T) *testEnv {
	return newTestEnvWithOneWire(t, noopOneWire{})
}

func newTestEnvWithOneWire(t *testing.T, oneWire OneWireManager) *testEnv {
	return newTestEnvWithHardware(t, oneWire, nil)
}

func newTestEnvWithHardware(t *testing.T, oneWire OneWireManager, controller bluetooth.Controller) *testEnv {
	return newTestEnvWithConfig(t, oneWire, controller, nil)
}

// newTestEnvWithConfig builds the panel test server and lets one test adjust
// the config before the server is created.
func newTestEnvWithConfig(t *testing.T, oneWire OneWireManager, controller bluetooth.Controller, mutate func(*Config)) *testEnv {
	t.Helper()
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
	pwFile, err := auth.WriteInitialPasswordFile(dir, initialPassword)
	if err != nil {
		t.Fatal(err)
	}
	mock := gpio.NewMock()
	boardInfo, ok := board.ParseRevision("a02082")
	if !ok {
		t.Fatal("test board revision should be recognized")
	}
	cfg := Config{
		Store:        st,
		GPIO:         mock,
		Sessions:     auth.NewSessions(time.Hour),
		PasswordFile: pwFile,
		Version:      "v0.0.0-test",
		Hostname:     "pi-test",
		Model:        "Raspberry Pi 2 Model B",
		Board:        boardInfo,
		Temperature: func() *system.Temperature {
			return &system.Temperature{Celsius: 42.8, Source: "thermal_zone0"}
		},
		Buses: func() system.Buses {
			return system.Buses{
				I2C:  system.BusStatus{Enabled: true, Devices: []string{"i2c-1"}},
				SPI:  system.BusStatus{Devices: []string{}, Config: []string{"dtparam=spi=on"}},
				UART: system.BusStatus{Enabled: true, Devices: []string{"serial0 → ttyAMA0"}},
			}
		},
		Audio: func() system.Audio {
			return system.Audio{
				Output: system.BusStatus{Enabled: true, Devices: []string{"00-00 Headphones pcm"}},
				Input:  system.BusStatus{Note: "树莓派没有内置麦克风"},
				Cards:  []string{"card 0 [Headphones] bcm2835_headpho - bcm2835 Headphones"},
			}
		},
		Metrics: func() system.Metrics {
			return system.Metrics{
				CPUPercent: 12.5,
				Memory:     system.Usage{TotalBytes: 1024, UsedBytes: 512, Percent: 50},
				Disk:       system.Usage{TotalBytes: 2048, UsedBytes: 1024, Percent: 50},
			}
		},
		Sensors:   &fakeSensorReader{devices: []sensor.Device{{Address: "28-0316a4b1c2d3", Celsius: 23.5}}},
		OneWire:   oneWire,
		Bluetooth: controller,
		MCPToken:  testMCPToken,
		StartedAt: time.Now(),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{
		store:  st,
		mock:   mock,
		srv:    srv,
		server: ts,
		client: &http.Client{Jar: jar},
		pwFile: pwFile,
	}
}

func (e *testEnv) do(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.server.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func (e *testEnv) login(t *testing.T, password string) int {
	t.Helper()
	status, _ := e.do(t, http.MethodPost, "/api/login", map[string]string{
		"username": "admin",
		"password": password,
	})
	return status
}

func TestHealthIsPublic(t *testing.T) {
	env := newTestEnv(t)
	status, body := env.do(t, http.MethodGet, "/api/health", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"ok"`)) {
		t.Fatalf("health = %d %s", status, body)
	}
}

func TestAuthenticationFlow(t *testing.T) {
	env := newTestEnv(t)
	if status, body := env.do(t, http.MethodGet, "/api/gpios", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated gpios = %d %s", status, body)
	}
	if status := env.login(t, "wrong-password"); status != http.StatusUnauthorized {
		t.Fatalf("wrong login = %d", status)
	}
	if status := env.login(t, initialPassword); status != http.StatusOK {
		t.Fatalf("login = %d", status)
	}
	status, body := env.do(t, http.MethodGet, "/api/me", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"must_change_password":true`)) {
		t.Fatalf("me = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, "/api/gpios", nil); status != http.StatusForbidden || !bytes.Contains(body, []byte("password_change_required")) {
		t.Fatalf("gpios before password change = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": "wrong",
		"new_password":     changedPassword,
	}); status != http.StatusBadRequest || !bytes.Contains(body, []byte("invalid_credentials")) {
		t.Fatalf("change with wrong current = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	}); status != http.StatusOK {
		t.Fatalf("change password = %d %s", status, body)
	}
	if _, err := os.Stat(env.pwFile); !os.IsNotExist(err) {
		t.Fatalf("initial password file still exists: %v", err)
	}
	if status, body := env.do(t, http.MethodGet, "/api/gpios", nil); status != http.StatusOK {
		t.Fatalf("gpios after password change = %d %s", status, body)
	}
	if status := env.login(t, initialPassword); status != http.StatusUnauthorized {
		t.Fatalf("old password still works: %d", status)
	}
	if status := env.login(t, changedPassword); status != http.StatusOK {
		t.Fatalf("new password login = %d", status)
	}
}

func TestGPIOAliasAndLevel(t *testing.T) {
	env := newTestEnv(t)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})

	status, body := env.do(t, http.MethodGet, "/api/gpios", nil)
	if status != http.StatusOK {
		t.Fatalf("list gpios = %d %s", status, body)
	}
	var listed struct {
		Data []gpioView `json:"data"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data) != 26 {
		t.Fatalf("got %d pins, want 26", len(listed.Data))
	}

	status, body = env.do(t, http.MethodPut, "/api/gpios/17", map[string]string{"alias": "摄像头开关"})
	if status != http.StatusOK || !bytes.Contains(body, []byte("摄像头开关")) {
		t.Fatalf("set alias = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/18", map[string]string{"alias": "摄像头开关"}); status != http.StatusConflict || !bytes.Contains(body, []byte("alias_conflict")) {
		t.Fatalf("duplicate alias = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/17/level", map[string]int{"level": 1}); status != http.StatusOK || !bytes.Contains(body, []byte(`"level":1`)) {
		t.Fatalf("set level = %d %s", status, body)
	}
	if level, managed, _ := env.mock.Get(17); level != gpio.High || !managed {
		t.Fatalf("mock level = %d managed=%v", level, managed)
	}
	state, ok := env.store.Pin(17)
	if !ok || !state.Managed || state.Level != 1 || state.Alias != "摄像头开关" {
		t.Fatalf("stored state = %+v", state)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/17/level", map[string]int{"level": 2}); status != http.StatusBadRequest {
		t.Fatalf("invalid level = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/99/level", map[string]int{"level": 1}); status != http.StatusBadRequest || !bytes.Contains(body, []byte("pin_invalid")) {
		t.Fatalf("invalid pin = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/17", map[string]string{"alias": ""}); status != http.StatusOK {
		t.Fatalf("clear alias = %d %s", status, body)
	}
	if _, ok := env.store.Pin(17); !ok {
		t.Fatal("managed pin disappeared after clearing alias")
	}
}

func TestGPIOInvertedConfig(t *testing.T) {
	env := newTestEnv(t)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})

	status, body := env.do(t, http.MethodPut, "/api/gpios/17", map[string]any{
		"alias":    "低电平继电器",
		"inverted": true,
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"inverted":true`)) {
		t.Fatalf("set inverted config = %d %s", status, body)
	}
	state, ok := env.store.Pin(17)
	if !ok || !state.Inverted || state.Alias != "低电平继电器" {
		t.Fatalf("stored state = %+v", state)
	}
	if level, managed, _ := env.mock.Get(17); level != gpio.Low || managed {
		t.Fatalf("config change must not drive the pin: level=%d managed=%v", level, managed)
	}

	// 物理低电平表示设备开启，API 仍然写入电平本身。
	if status, body = env.do(t, http.MethodPut, "/api/gpios/17/level", map[string]int{"level": 0}); status != http.StatusOK || !bytes.Contains(body, []byte(`"level":0`)) {
		t.Fatalf("set low level = %d %s", status, body)
	}
	if level, managed, _ := env.mock.Get(17); level != gpio.Low || !managed {
		t.Fatalf("mock level = %d managed=%v", level, managed)
	}

	status, body = env.do(t, http.MethodGet, "/api/gpios", nil)
	if status != http.StatusOK {
		t.Fatalf("list gpios = %d %s", status, body)
	}
	var listed struct {
		Data []gpioView `json:"data"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, view := range listed.Data {
		if view.Pin == 17 {
			found = true
			if !view.Inverted || view.Level != 0 || view.Alias != "低电平继电器" {
				t.Fatalf("gpio view = %+v", view)
			}
		}
	}
	if !found {
		t.Fatal("pin 17 missing from the gpio list")
	}

	if status, body = env.do(t, http.MethodPut, "/api/gpios/17", map[string]any{}); status != http.StatusBadRequest {
		t.Fatalf("empty config = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/17", map[string]any{"inverted": false, "unknown": true}); status != http.StatusBadRequest {
		t.Fatalf("unknown field = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/99", map[string]any{"inverted": true}); status != http.StatusBadRequest || !bytes.Contains(body, []byte("pin_invalid")) {
		t.Fatalf("invalid pin = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPut, "/api/gpios/17", map[string]any{"inverted": false}); status != http.StatusOK || !bytes.Contains(body, []byte(`"inverted":false`)) {
		t.Fatalf("clear inversion = %d %s", status, body)
	}
}

func TestCrossOriginWriteRejected(t *testing.T) {
	env := newTestEnv(t)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})
	raw, _ := json.Marshal(map[string]int{"level": 1})
	req, err := http.NewRequest(http.MethodPut, env.server.URL+"/api/gpios/17/level", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin write = %d", resp.StatusCode)
	}
	if _, managed, _ := env.mock.Get(17); managed {
		t.Fatal("cross-origin write reached the GPIO controller")
	}
}

func TestSystemEndpoint(t *testing.T) {
	env := newTestEnv(t)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})
	status, body := env.do(t, http.MethodGet, "/api/system", nil)
	if status != http.StatusOK {
		t.Fatalf("system = %d %s", status, body)
	}
	for _, want := range []string{"pi-test", "Raspberry Pi 3 Model B Rev 1.2", "mock", "v0.0.0-test"} {
		if !bytes.Contains(body, []byte(want)) {
			t.Errorf("system response missing %q: %s", want, body)
		}
	}
}
