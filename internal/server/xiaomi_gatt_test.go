package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/store"
)

const testGATTLTMK = "a0a1a2a3a4a5a6a7a8a9aaabacadaeafb0b1b2b3b4b5b6b7b8b9babbbcbdbebf"

// hardwareGPIO 让测试环境看起来像真实 GPIO 后端，从而启用 GATT 直连分支。
type hardwareGPIO struct{ gpio.Controller }

func (hardwareGPIO) Name() string { return "gpiochip0" }

type gattCall struct {
	mac  string
	ltmk []byte
	siid int
	piid int
	on   bool
}

type fakeGATT struct {
	mu    sync.Mutex
	err   error
	calls []gattCall
}

func (g *fakeGATT) SetPower(_ context.Context, mac string, ltmk []byte, siid, piid int, on bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, gattCall{
		mac: mac, ltmk: append([]byte(nil), ltmk...), siid: siid, piid: piid, on: on,
	})
	return g.err
}

func (g *fakeGATT) snapshot() []gattCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]gattCall, len(g.calls))
	copy(out, g.calls)
	return out
}

func useFakeGATT(t *testing.T, fake *fakeGATT) {
	t.Helper()
	previous := openXiaomiGATT
	openXiaomiGATT = func() (XiaomiGATT, error) { return fake, nil }
	t.Cleanup(func() { openXiaomiGATT = previous })
}

func seedXiaomiDevices(t *testing.T, env *testEnv, devices ...store.XiaomiDevice) {
	t.Helper()
	if _, err := env.store.SaveXiaomiLogin(
		store.XiaomiKeys{NetKey: testXiaomiNetKey, AppKey: testXiaomiAppKey, IVIndex: 7},
		devices,
	); err != nil {
		t.Fatalf("seed xiaomi devices: %v", err)
	}
}

func plugDevice() store.XiaomiDevice {
	return store.XiaomiDevice{
		DID:        "plug-1",
		Name:       "禹泰插座",
		Model:      "yutai.plug.fsov7m",
		MAC:        "98:17:1A:5C:88:9E",
		Unicast:    0x0104,
		HasUnicast: true,
		GattLTMK:   testGATTLTMK,
	}
}

// 插座类设备有 gatt_ltmk 时必须优先走 GATT 直连，且成功后不再导入/使用 Mesh。
func TestXiaomiPowerUsesGATTForPlug(t *testing.T) {
	env := newXiaomiEnv(t)
	env.srv.cfg.GPIO = hardwareGPIO{Controller: gpio.NewMock()}
	seedXiaomiDevices(t, env, plugDevice())

	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }
	fake := &fakeGATT{}
	useFakeGATT(t, fake)

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/plug-1/power", map[string]any{"power": true})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"power":true`)) {
		t.Fatalf("power on = %d %s", status, body)
	}
	calls := fake.snapshot()
	if len(calls) != 1 {
		t.Fatalf("gatt calls = %+v", calls)
	}
	call := calls[0]
	if call.mac != "98:17:1A:5C:88:9E" || call.siid != 2 || call.piid != 1 || !call.on {
		t.Fatalf("gatt call = %+v", call)
	}
	if got, want := hex.EncodeToString(call.ltmk), testGATTLTMK; got != want {
		t.Fatalf("ltmk = %s, want %s", got, want)
	}
	mesh.mu.Lock()
	imported, commands := mesh.imported, len(mesh.commands)
	mesh.mu.Unlock()
	if imported || commands != 0 {
		t.Fatalf("mesh used after GATT success: imported=%v commands=%d", imported, commands)
	}
	if state := env.store.Xiaomi(); len(state.Devices) == 0 || state.Devices[0].On == nil || !*state.Devices[0].On {
		t.Fatalf("stored device = %+v", state.Devices)
	}
	if bytes.Contains(body, []byte(testGATTLTMK)) {
		t.Fatalf("response leaked gatt_ltmk: %s", body)
	}
}

// GATT 直连不需要 Mesh unicast：没有 unicast 的插座也能控制。
func TestXiaomiPowerGATTWithoutUnicast(t *testing.T) {
	env := newXiaomiEnv(t)
	env.srv.cfg.GPIO = hardwareGPIO{Controller: gpio.NewMock()}
	device := plugDevice()
	device.Unicast = 0
	device.HasUnicast = false
	seedXiaomiDevices(t, env, device)

	fake := &fakeGATT{}
	useFakeGATT(t, fake)
	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/plug-1/power", map[string]any{"power": false})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"power":false`)) {
		t.Fatalf("power off = %d %s", status, body)
	}
	if len(fake.snapshot()) != 1 {
		t.Fatalf("gatt calls = %+v", fake.snapshot())
	}
	mesh.mu.Lock()
	defer mesh.mu.Unlock()
	if mesh.imported {
		t.Fatal("mesh network must not be imported when GATT succeeds")
	}
}

// GATT 失败后必须回退 BlueZ Mesh，并保持既有成功语义。
func TestXiaomiPowerFallsBackToMeshWhenGATTFails(t *testing.T) {
	env := newXiaomiEnv(t)
	env.srv.cfg.GPIO = hardwareGPIO{Controller: gpio.NewMock()}
	seedXiaomiDevices(t, env, plugDevice())

	fake := &fakeGATT{err: errors.New("gatt boom")}
	useFakeGATT(t, fake)
	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/plug-1/power", map[string]any{"power": true})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"power":true`)) {
		t.Fatalf("power on = %d %s", status, body)
	}
	if len(fake.snapshot()) != 1 {
		t.Fatalf("gatt calls = %+v", fake.snapshot())
	}
	mesh.mu.Lock()
	defer mesh.mu.Unlock()
	if !mesh.imported || len(mesh.commands) != 1 || mesh.commands[0].dst != 0x0104 || !mesh.commands[0].on {
		t.Fatalf("mesh fallback = imported:%v commands:%+v", mesh.imported, mesh.commands)
	}
}

// GATT 与 Mesh 都失败时，错误码保持 mesh_control_failed。
func TestXiaomiPowerGATTAndMeshFailureKeepsErrorCode(t *testing.T) {
	env := newXiaomiEnv(t)
	env.srv.cfg.GPIO = hardwareGPIO{Controller: gpio.NewMock()}
	seedXiaomiDevices(t, env, plugDevice())

	useFakeGATT(t, &fakeGATT{err: errors.New("gatt boom")})
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return nil, errors.New("mesh boom") }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/plug-1/power", map[string]any{"power": true})
	if status != http.StatusServiceUnavailable || !bytes.Contains(body, []byte("mesh_unavailable")) {
		t.Fatalf("both failed = %d %s", status, body)
	}
	if bytes.Contains(body, []byte("boom")) || bytes.Contains(body, []byte(testGATTLTMK)) {
		t.Fatalf("response leaked internals: %s", body)
	}
	if state := env.store.Xiaomi(); len(state.Devices) == 0 || state.Devices[0].On != nil {
		t.Fatalf("failed control must not record power: %+v", state.Devices)
	}
}

// 非插座设备即使带了 gatt_ltmk 也继续走 Mesh，避免误用协议不兼容的型号。
func TestXiaomiPowerNonPlugSkipsGATT(t *testing.T) {
	env := newXiaomiEnv(t)
	env.srv.cfg.GPIO = hardwareGPIO{Controller: gpio.NewMock()}
	device := plugDevice()
	device.Model = "yeelink.light.bslamp2"
	seedXiaomiDevices(t, env, device)

	fake := &fakeGATT{}
	useFakeGATT(t, fake)
	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/plug-1/power", map[string]any{"power": true})
	if status != http.StatusOK {
		t.Fatalf("power on = %d %s", status, body)
	}
	if calls := fake.snapshot(); len(calls) != 0 {
		t.Fatalf("gatt must not be used for non-plug: %+v", calls)
	}
	mesh.mu.Lock()
	defer mesh.mu.Unlock()
	if len(mesh.commands) != 1 {
		t.Fatalf("mesh commands = %+v", mesh.commands)
	}
}

// 非法 gatt_ltmk 不能阻塞 Mesh 回退。
func TestXiaomiPowerInvalidLTMKFallsBackToMesh(t *testing.T) {
	env := newXiaomiEnv(t)
	env.srv.cfg.GPIO = hardwareGPIO{Controller: gpio.NewMock()}
	device := plugDevice()
	device.GattLTMK = "not-a-key"
	seedXiaomiDevices(t, env, device)

	fake := &fakeGATT{}
	useFakeGATT(t, fake)
	mesh := &fakeMesh{}
	env.srv.cfg.XiaomiMesh = func() (MeshController, error) { return mesh, nil }

	status, body := env.do(t, http.MethodPut, "/api/xiaomi/devices/plug-1/power", map[string]any{"power": true})
	if status != http.StatusOK {
		t.Fatalf("power on = %d %s", status, body)
	}
	if calls := fake.snapshot(); len(calls) != 0 {
		t.Fatalf("gatt must not be called with invalid key: %+v", calls)
	}
	mesh.mu.Lock()
	defer mesh.mu.Unlock()
	if len(mesh.commands) != 1 {
		t.Fatalf("mesh commands = %+v", mesh.commands)
	}
}

func TestDecodeGATTLTMK(t *testing.T) {
	if got, err := decodeGATTLTMK(testGATTLTMK); err != nil || len(got) != 32 {
		t.Fatalf("hex ltmk = %x, %v", got, err)
	}
	if _, err := decodeGATTLTMK(""); err == nil {
		t.Fatal("empty ltmk accepted")
	}
	if _, err := decodeGATTLTMK(strings.Repeat("zz", 32)); err == nil {
		t.Fatal("invalid ltmk accepted")
	}
	if _, err := decodeGATTLTMK(strings.Repeat("ab", 16)); err == nil {
		t.Fatal("short ltmk accepted")
	}
}

// 列表接口同样不能下发直连密钥。
func TestXiaomiDevicesHidesDirectControlSecrets(t *testing.T) {
	env := newXiaomiEnv(t)
	device := plugDevice()
	device.DeviceKey = "00112233445566778899aabbccddeeff"
	seedXiaomiDevices(t, env, device)

	status, body := env.do(t, http.MethodGet, "/api/xiaomi/devices", nil)
	if status != http.StatusOK {
		t.Fatalf("devices = %d %s", status, body)
	}
	for _, secret := range []string{testGATTLTMK, device.DeviceKey, "gatt_ltmk", "device_key"} {
		if bytes.Contains(body, []byte(secret)) {
			t.Fatalf("devices response leaked %q: %s", secret, body)
		}
	}
	if !bytes.Contains(body, []byte(`"model":"yutai.plug.fsov7m"`)) {
		t.Fatalf("devices response lost model: %s", body)
	}
}
