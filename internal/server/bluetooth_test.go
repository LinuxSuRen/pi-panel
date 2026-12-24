package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/store"
)

type startupBluetooth struct {
	mu      sync.Mutex
	calls   []string
	blocked chan struct{}
	release chan struct{}
}

type bluetoothVersionProvider struct {
	bluetooth.Controller
	version string
	err     error
}

func (p bluetoothVersionProvider) BluetoothVersion(context.Context) (string, error) {
	return p.version, p.err
}

func (f *startupBluetooth) Scan(context.Context) ([]bluetooth.Candidate, error) {
	return nil, nil
}

func (f *startupBluetooth) Status(ctx context.Context, d bluetooth.Device) (bool, error) {
	f.mu.Lock()
	f.calls = append(f.calls, d.ID)
	call := len(f.calls)
	f.mu.Unlock()
	if f.blocked != nil && call == 1 {
		close(f.blocked)
		select {
		case <-f.release:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if d.Name == "offline" {
		return false, bluetooth.ErrUnavailable
	}
	return true, nil
}

func (f *startupBluetooth) AirConditionerStatus(ctx context.Context, d bluetooth.Device) (bool, error) {
	return f.Status(ctx, d)
}

func (f *startupBluetooth) SetAirConditionerPower(context.Context, bluetooth.Device, bool) (bool, error) {
	return false, nil
}

func (f *startupBluetooth) SetPower(context.Context, bluetooth.Device, bool) (bool, error) {
	return false, nil
}

func (f *startupBluetooth) ClassicStatus(_ context.Context, d bluetooth.Device) (bluetooth.ClassicStatus, error) {
	f.mu.Lock()
	f.calls = append(f.calls, d.ID)
	f.mu.Unlock()
	battery := 42
	return bluetooth.ClassicStatus{Name: d.Name, Connected: true, Battery: &battery}, nil
}

func TestBluetoothVersionEndpoint(t *testing.T) {
	s := &Server{cfg: Config{Bluetooth: bluetoothVersionProvider{version: "5.3"}}}
	recorder := httptest.NewRecorder()
	s.handleBluetoothVersion(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusOK || !bytes.Contains(recorder.Body.Bytes(), []byte(`"version":"5.3"`)) {
		t.Fatalf("version response = %d %s", recorder.Code, recorder.Body)
	}

	s.cfg.Bluetooth = bluetoothVersionProvider{err: bluetooth.ErrUnavailable}
	recorder = httptest.NewRecorder()
	s.handleBluetoothVersion(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable version status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
}

func TestStartupBluetoothStatusRefresh(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	devices := []bluetooth.Device{
		{ID: "112233445566", Name: "fan", Address: "fan", Serial: "12345678FA0001", MAC: "112233445566"},
		{ID: "112233445577", Name: "offline", Address: "ac", Serial: "12345678AC0001", MAC: "112233445577", Type: "midea_ac"},
		{ID: "classic-010203040506", Name: "headphones", Address: "010203040506", MAC: "010203040506", Type: "headphones"},
	}
	for _, device := range devices {
		if err := st.AddBluetoothDevice(device); err != nil {
			t.Fatal(err)
		}
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fake := &startupBluetooth{}
	s, err := New(Config{Store: st, GPIO: gpio.NewMock(), Sessions: auth.NewSessions(time.Hour), Bluetooth: fake})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := s.StartBluetoothStatusRefresh(ctx)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("startup refresh did not finish")
	}
	fake.mu.Lock()
	calls := append([]string(nil), fake.calls...)
	fake.mu.Unlock()
	if len(calls) != len(devices) {
		t.Fatalf("status calls = %v", calls)
	}
	for _, device := range devices {
		count := 0
		for _, id := range calls {
			if id == device.ID {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("device %s was read %d times", device.ID, count)
		}
	}
	recorder := httptest.NewRecorder()
	s.handleBluetoothDevices(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.Bytes()
	for _, expected := range []string{`"power":true`, `"status_error":"读取或控制失败"`, `"connected":true`, `"battery":42`} {
		if !bytes.Contains(body, []byte(expected)) {
			t.Fatalf("missing %s in %s", expected, body)
		}
	}
	switches := s.bluetoothSwitches()
	if len(switches) != 2 || switches[0].On == nil || !*switches[0].On || switches[0].ObservedAt == nil || switches[1].On != nil || switches[1].Error == "" {
		t.Fatalf("switch states = %+v", switches)
	}
}

func TestStartupBluetoothRefreshStopsOnCancellation(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range []bluetooth.Device{
		{ID: "112233445566", Name: "fan", Address: "fan", Serial: "12345678FA0001", MAC: "112233445566"},
		{ID: "112233445577", Name: "fan 2", Address: "fan2", Serial: "12345678FA0002", MAC: "112233445577"},
	} {
		if err := st.AddBluetoothDevice(device); err != nil {
			t.Fatal(err)
		}
	}
	fake := &startupBluetooth{blocked: make(chan struct{}), release: make(chan struct{})}
	s, err := New(Config{Store: st, GPIO: gpio.NewMock(), Sessions: auth.NewSessions(time.Hour), Bluetooth: fake})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := s.StartBluetoothStatusRefresh(ctx)
	select {
	case <-fake.blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("startup read did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("startup refresh did not stop")
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.calls) != 1 {
		t.Fatalf("status calls after cancellation = %v", fake.calls)
	}
}

func TestStartupBluetoothRefreshDoesNotOverwriteManualControl(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	device := bluetooth.Device{ID: "112233445566", Name: "fan", Address: "fan", Serial: "12345678FA0001", MAC: "112233445566"}
	if err := st.AddBluetoothDevice(device); err != nil {
		t.Fatal(err)
	}
	fake := &startupBluetooth{blocked: make(chan struct{}), release: make(chan struct{})}
	s, err := New(Config{Store: st, GPIO: gpio.NewMock(), Sessions: auth.NewSessions(time.Hour), Bluetooth: fake})
	if err != nil {
		t.Fatal(err)
	}
	done := s.StartBluetoothStatusRefresh(context.Background())
	select {
	case <-fake.blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("startup read did not start")
	}
	if _, err := s.setBluetoothSwitch(context.Background(), device.ID, false); err != nil {
		t.Fatal(err)
	}
	close(fake.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("startup refresh did not finish")
	}
	switches := s.bluetoothSwitches()
	if len(switches) != 1 || switches[0].On == nil || *switches[0].On {
		t.Fatalf("manual state overwritten: %+v", switches)
	}
}

type fakeBluetooth struct {
	candidates []bluetooth.Candidate
	paired     []bluetooth.Candidate
	classic    bluetooth.ClassicStatus
	prompt     *bluetooth.PairingPrompt
	err        error
	on         bool
	present    bool

	scanMu  sync.Mutex
	scanErr error
}

func (f *fakeBluetooth) ReadBeaconPresence(_ context.Context, d bluetooth.Device) (bool, error) {
	if d.Type != "xiaomi_battery" {
		return false, bluetooth.ErrUnsupported
	}
	return f.present, f.err
}

func (f *fakeBluetooth) DiscoverClassic(context.Context) ([]bluetooth.Candidate, error) {
	return f.paired, f.err
}

func (f *fakeBluetooth) PairClassic(ctx context.Context, _ bluetooth.Device, request func(bluetooth.PairingPrompt) (string, error)) error {
	if f.prompt != nil {
		_, err := request(*f.prompt)
		return err
	}
	return f.err
}

func (f *fakeBluetooth) VerifyMidea(context.Context, bluetooth.Device) error {
	return f.err
}

func (f *fakeBluetooth) AirConditionerStatus(context.Context, bluetooth.Device) (bool, error) {
	return f.on, f.err
}

func (f *fakeBluetooth) SetAirConditionerPower(_ context.Context, _ bluetooth.Device, on bool) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.on = on
	return on, nil
}

func (f *fakeBluetooth) ClassicStatus(context.Context, bluetooth.Device) (bluetooth.ClassicStatus, error) {
	return f.classic, f.err
}

func (f *fakeBluetooth) ConnectClassic(context.Context, bluetooth.Device) error {
	if f.err != nil {
		return f.err
	}
	f.classic.Connected = true
	return nil
}

func (f *fakeBluetooth) DisconnectClassic(context.Context, bluetooth.Device) error {
	if f.err != nil {
		return f.err
	}
	f.classic.Connected = false
	return nil
}

func (f *fakeBluetooth) Scan(context.Context) ([]bluetooth.Candidate, error) {
	return f.candidates, f.err
}

func TestBluetoothClassicDeviceAPI(t *testing.T) {
	device := bluetooth.Device{ID: "classic-010203040506", Name: "耳机", Address: "010203040506", MAC: "010203040506", Type: "headphones"}
	battery := 42
	fake := &fakeBluetooth{paired: []bluetooth.Candidate{{Device: device, Paired: true}}, classic: bluetooth.ClassicStatus{Name: "真实设备名", Connected: true, Battery: &battery}}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/discover", nil); status != http.StatusOK || !bytes.Contains(body, []byte(device.ID)) {
		t.Fatalf("paired list = %d %s", status, body)
	}

	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusOK || !bytes.Contains(body, []byte(`"battery":42`)) {
		t.Fatalf("add = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/discover", nil); status != http.StatusOK || bytes.Contains(body, []byte(device.ID)) {
		t.Fatalf("paired list after add = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/discover?include_added=true", nil); status != http.StatusOK || !bytes.Contains(body, []byte(device.ID)) {
		t.Fatalf("topology scan should include paired devices = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusNotFound {
		t.Fatalf("topology scan must not make paired device addable = %d %s", status, body)
	}
	path := "/api/bluetooth/devices/" + device.ID
	if status, body := env.do(t, http.MethodGet, path+"/status", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"battery":42`)) || !bytes.Contains(body, []byte("真实设备名")) {
		t.Fatalf("status = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodPut, path+"/power", map[string]bool{"power": true}); status != http.StatusBadRequest {
		t.Fatalf("classic power = %d", status)
	}
	if status, body := env.do(t, http.MethodPut, path+"/connection", map[string]bool{"connected": true}); status != http.StatusOK || !bytes.Contains(body, []byte(`"connected":true`)) {
		t.Fatalf("connect = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPut, path+"/connection", map[string]bool{"connected": false}); status != http.StatusOK || !bytes.Contains(body, []byte(`"connected":false`)) {
		t.Fatalf("disconnect = %d %s", status, body)
	}
}

func TestBluetoothDiscoverIncludesMatchedDeviceProfile(t *testing.T) {
	device := bluetooth.Device{
		ID: "beacon-id", Name: "EWD104-BT58", Address: "010203040506", MAC: "010203040506",
	}
	fake := &fakeBluetooth{candidates: []bluetooth.Candidate{{Device: device, RSSI: -58}}}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})

	status, body := env.do(t, http.MethodPost, "/api/bluetooth/discover", nil)
	if status != http.StatusOK ||
		!bytes.Contains(body, []byte(`"device_profile"`)) ||
		!bytes.Contains(body, []byte(`"product":"EWD104-BT58 系列低功耗 iBeacon 蓝牙信标"`)) {
		t.Fatalf("discover profile = %d %s", status, body)
	}
}

func TestBluetoothMideaAirConditioner(t *testing.T) {
	device := bluetooth.Device{ID: "112233445566", Name: "空调", Address: "sample-address", Serial: "12345678AC0001", MAC: "112233445566", Type: "midea_ac"}
	fake := &fakeBluetooth{candidates: []bluetooth.Candidate{{Device: device}}}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})
	env.do(t, http.MethodPost, "/api/bluetooth/discover", nil)
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusOK || !bytes.Contains(body, []byte(`"verified":true`)) {
		t.Fatalf("add air conditioner = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, "/api/bluetooth/devices/"+device.ID+"/status", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"power":false`)) {
		t.Fatalf("air conditioner status = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPut, "/api/bluetooth/devices/"+device.ID+"/power", map[string]bool{"power": true}); status != http.StatusOK || !bytes.Contains(body, []byte(`"power":true`)) {
		t.Fatalf("air conditioner power = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, "/api/dashboard", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"type":"midea_ac","on":true`)) {
		t.Fatalf("dashboard AC switch = %d %s", status, body)
	}
	fake.err = bluetooth.ErrUnavailable
	env.do(t, http.MethodGet, "/api/bluetooth/devices/"+device.ID+"/status", nil)
	if status, body := env.do(t, http.MethodGet, "/api/dashboard", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"on":null`)) || !bytes.Contains(body, []byte("读取或控制失败")) {
		t.Fatalf("failed status must be unknown = %d %s", status, body)
	}
}

func TestBluetoothPairingConfirmation(t *testing.T) {
	device := bluetooth.Device{ID: "classic-010203040506", Name: "电话", Address: "010203040506", MAC: "010203040506", Type: "phone"}
	prompt := bluetooth.PairingPrompt{Kind: "confirm", Passkey: "012345"}
	fake := &fakeBluetooth{paired: []bluetooth.Candidate{{Device: device}}, prompt: &prompt}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})
	env.do(t, http.MethodPost, "/api/bluetooth/discover", nil)
	if status, _ := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusBadRequest {
		t.Fatalf("unpaired direct add = %d", status)
	}
	status, body := env.do(t, http.MethodPost, "/api/bluetooth/pairings", map[string]string{"id": device.ID, "name": device.Name})
	if status != http.StatusAccepted {
		t.Fatalf("start = %d %s", status, body)
	}
	var response struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	path := "/api/bluetooth/pairings/" + response.Data.ID
	var pending struct {
		Data struct {
			State    string                   `json:"state"`
			Prompt   *bluetooth.PairingPrompt `json:"prompt"`
			PromptID uint64                   `json:"prompt_id"`
		} `json:"data"`
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, body = env.do(t, http.MethodGet, path, nil)
		if err := json.Unmarshal(body, &pending); err != nil {
			t.Fatal(err)
		}
		if pending.Data.Prompt != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending.Data.Prompt == nil || pending.Data.Prompt.Passkey != "012345" {
		t.Fatalf("missing confirmation: %s", body)
	}
	if len(env.store.BluetoothDevices()) != 0 {
		t.Fatal("device added before confirmation")
	}
	if status, _ := env.do(t, http.MethodPost, path+"/reply", map[string]any{"prompt_id": pending.Data.PromptID + 1, "value": "accept"}); status != http.StatusBadRequest {
		t.Fatalf("stale prompt = %d", status)
	}
	if status, body := env.do(t, http.MethodPost, path+"/reply", map[string]any{"prompt_id": pending.Data.PromptID, "value": "accept"}); status != http.StatusNoContent {
		t.Fatalf("confirm = %d %s", status, body)
	}
	for time.Now().Before(deadline) {
		_, body = env.do(t, http.MethodGet, path, nil)
		if bytes.Contains(body, []byte(`"state":"complete"`)) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Contains(body, []byte(`"state":"complete"`)) || len(env.store.BluetoothDevices()) != 1 {
		t.Fatalf("pairing did not persist: %s", body)
	}
}
func (f *fakeBluetooth) Status(context.Context, bluetooth.Device) (bool, error) {
	return f.on, f.err
}
func (f *fakeBluetooth) SetPower(_ context.Context, _ bluetooth.Device, on bool) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.on = on
	return f.on, nil
}

func TestBluetoothDeviceAPI(t *testing.T) {
	device := bluetooth.Device{ID: "112233445566", Name: "风扇", Address: "sample-address", Serial: "12345678FA0001", MAC: "112233445566"}
	fake := &fakeBluetooth{candidates: []bluetooth.Candidate{{Device: device, RSSI: -60}}}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	if status, _ := env.do(t, http.MethodPost, "/api/bluetooth/scan", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated scan = %d", status)
	}
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword, "new_password": changedPassword,
	})
	if status, _ := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusNotFound {
		t.Fatalf("adding without scan = %d", status)
	}
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/scan", nil); status != http.StatusOK || !bytes.Contains(body, []byte(device.Serial)) {
		t.Fatalf("scan = %d %s", status, body)
	}
	fake.err = bluetooth.ErrUnsupported
	if status, _ := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusBadRequest {
		t.Fatalf("unsupported fan = %d", status)
	}
	if len(env.store.BluetoothDevices()) != 0 {
		t.Fatal("unsupported fan was persisted")
	}
	fake.err = nil
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusOK || !bytes.Contains(body, []byte(`"power":false`)) {
		t.Fatalf("add = %d %s", status, body)
	}
	reopened, err := store.Open(filepath.Dir(env.store.Path()))
	if err != nil || len(reopened.BluetoothDevices()) != 1 {
		t.Fatalf("persisted devices: %v, %v", reopened, err)
	}
	other := bluetooth.Device{ID: "112233445577", Name: "风扇 2", Address: "another-address", Serial: "12345678FA0002", MAC: "112233445577"}
	fake.candidates = append(fake.candidates, bluetooth.Candidate{Device: other, RSSI: -70})
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/scan", nil); status != http.StatusOK || bytes.Contains(body, []byte(device.Serial)) || !bytes.Contains(body, []byte(other.Serial)) {
		t.Fatalf("scan after add = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusNotFound {
		t.Fatalf("adding filtered device = %d", status)
	}
	path := "/api/bluetooth/devices/" + device.ID
	if status, body := env.do(t, http.MethodPut, path+"/power", map[string]bool{"power": true}); status != http.StatusOK || !bytes.Contains(body, []byte(`"power":true`)) {
		t.Fatalf("power on = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodPut, path+"/power", map[string]any{}); status != http.StatusBadRequest {
		t.Fatalf("missing power = %d", status)
	}
	fake.err = bluetooth.ErrUnavailable
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/scan", nil); status != http.StatusServiceUnavailable || !bytes.Contains(body, []byte("bluetooth_unavailable")) {
		t.Fatalf("unavailable = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodDelete, path, nil); status != http.StatusNoContent {
		t.Fatalf("delete = %d", status)
	}
	if status, _ := env.do(t, http.MethodGet, path+"/status", nil); status != http.StatusNotFound {
		t.Fatalf("deleted device = %d", status)
	}
}

func TestBluetoothXiaomiBatteryAPI(t *testing.T) {
	device := bluetooth.Device{
		ID: "xiaomi-C43A351CA2FC", Name: "小米电池", Address: "test-address",
		Serial: "001C", MAC: "C43A351CA2FC", Type: "xiaomi_battery",
	}
	fake := &fakeBluetooth{candidates: []bluetooth.Candidate{{Device: device, RSSI: -65}}, present: true}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})

	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/discover", nil); status != http.StatusOK ||
		!bytes.Contains(body, []byte(`"type":"xiaomi_battery"`)) ||
		!bytes.Contains(body, []byte(`"product":"小米电池（电池供电信标）"`)) {
		t.Fatalf("discover = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusOK ||
		!bytes.Contains(body, []byte(`"present":true`)) {
		t.Fatalf("add xiaomi battery = %d %s", status, body)
	}
	path := "/api/bluetooth/devices/" + device.ID
	if status, body := env.do(t, http.MethodGet, path+"/status", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"present":true`)) {
		t.Fatalf("status = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, "/api/bluetooth/devices", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"present":true`)) {
		t.Fatalf("device list = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodPut, path+"/power", map[string]bool{"power": true}); status != http.StatusBadRequest {
		t.Fatalf("xiaomi battery power = %d, want %d", status, http.StatusBadRequest)
	}
	if status, body := env.do(t, http.MethodGet, "/api/dashboard", nil); status != http.StatusOK || bytes.Contains(body, []byte(device.ID)) {
		t.Fatalf("dashboard must not treat the battery as a switch = %d %s", status, body)
	}
	fake.present = false
	if status, body := env.do(t, http.MethodGet, path+"/status", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"present":false`)) {
		t.Fatalf("status after leaving = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodDelete, path, nil); status != http.StatusNoContent {
		t.Fatalf("delete = %d", status)
	}
}
