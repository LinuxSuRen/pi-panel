package server

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/LinuxSuRen/pi-panel/internal/w1"
)

type fakeOneWire struct {
	status w1.Info
	pins   []int
}

func (f *fakeOneWire) Enable(pin int) w1.Info {
	f.pins = append(f.pins, pin)
	info := f.status
	info.Configured = true
	info.Pin = pin
	info.RebootRequired = true
	return info
}

func (f *fakeOneWire) Status() w1.Info { return f.status }

func TestSensorAPIConfiguresOneWire(t *testing.T) {
	manager := &fakeOneWire{status: w1.Info{ConfigPath: "/boot/firmware/config.txt"}}
	env := newTestEnvWithOneWire(t, manager)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})

	status, body := env.do(t, http.MethodGet, "/api/sensors", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"one_wire"`)) {
		t.Fatalf("sensors status = %d %s", status, body)
	}

	status, body = env.do(t, http.MethodPost, "/api/sensors", map[string]any{
		"name": "环境温度", "type": "ds18b20", "pin": 18, "enabled": true,
	})
	if status != http.StatusOK {
		t.Fatalf("create sensor = %d %s", status, body)
	}
	for _, fragment := range []string{`"one_wire"`, `"configured":true`, `"pin":18`, `"reboot_required":true`} {
		if !bytes.Contains(body, []byte(fragment)) {
			t.Fatalf("create response missing %s: %s", fragment, body)
		}
	}
	if len(manager.pins) != 1 || manager.pins[0] != 18 {
		t.Fatalf("one-wire pins = %v", manager.pins)
	}

	var created struct {
		ID string `json:"id"`
	}
	if err := decodeData(body, &created); err != nil {
		t.Fatal(err)
	}
	status, body = env.do(t, http.MethodPut, "/api/sensors/"+created.ID, map[string]any{"pin": 17})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"pin":17`)) {
		t.Fatalf("update sensor = %d %s", status, body)
	}
	if len(manager.pins) != 2 || manager.pins[1] != 17 {
		t.Fatalf("one-wire pins after edit = %v", manager.pins)
	}

	// Disabling a sensor must not restore or remove the boot overlay.
	status, body = env.do(t, http.MethodPut, "/api/sensors/"+created.ID, map[string]any{"enabled": false})
	if status != http.StatusOK || bytes.Contains(body, []byte(`"one_wire"`)) {
		t.Fatalf("disabled sensor response = %d %s", status, body)
	}
	if len(manager.pins) != 2 {
		t.Fatalf("disabled sensor changed overlay: %v", manager.pins)
	}
}

func TestSensorAPIReportsOneWireFailure(t *testing.T) {
	manager := &fakeOneWire{status: w1.Info{Error: "permission denied"}}
	env := newTestEnvWithOneWire(t, manager)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})

	status, body := env.do(t, http.MethodPost, "/api/sensors", map[string]any{
		"name": "环境温度", "type": "ds18b20", "pin": 18, "enabled": true,
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte("permission denied")) {
		t.Fatalf("sensor should still be saved on overlay failure: %d %s", status, body)
	}
}
