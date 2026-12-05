package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
	"github.com/LinuxSuRen/pi-panel/internal/store"
)

type fakeBluetooth struct {
	candidates []bluetooth.Candidate
	paired     []bluetooth.Candidate
	classic    bluetooth.ClassicStatus
	prompt     *bluetooth.PairingPrompt
	err        error
	on         bool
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
	path := "/api/bluetooth/devices/" + device.ID
	if status, body := env.do(t, http.MethodGet, path+"/status", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"battery":42`)) || !bytes.Contains(body, []byte("真实设备名")) {
		t.Fatalf("status = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodPut, path+"/power", map[string]bool{"power": true}); status != http.StatusBadRequest {
		t.Fatalf("classic power = %d", status)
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
