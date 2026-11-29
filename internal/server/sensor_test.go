package server

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/LinuxSuRen/pi-panel/internal/sensor"
)

type fakeSensorReader struct {
	devices []sensor.Device
	err     error
}

func (f *fakeSensorReader) Read(cfg sensor.Config) (*sensor.Reading, error) {
	if f.err != nil {
		return nil, f.err
	}
	address := cfg.Address
	if address == "" && len(f.devices) > 0 {
		address = f.devices[0].Address
	}
	for _, device := range f.devices {
		if device.Address == address {
			return &sensor.Reading{Celsius: device.Celsius, Address: device.Address, Source: "1-wire"}, nil
		}
	}
	return nil, sensor.ErrNotFound
}

func (f *fakeSensorReader) Discover() []sensor.Device { return f.devices }

func TestMetricsAPI(t *testing.T) {
	env := newTestEnv(t)
	if status, _ := env.do(t, http.MethodGet, "/api/metrics", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated metrics = %d", status)
	}
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})
	status, body := env.do(t, http.MethodGet, "/api/metrics", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"cpu_percent":12.5`)) {
		t.Fatalf("metrics = %d %s", status, body)
	}
	if !bytes.Contains(body, []byte(`"total_bytes":1024`)) || !bytes.Contains(body, []byte(`"total_bytes":2048`)) {
		t.Fatalf("memory or disk metrics missing: %s", body)
	}
}

func TestSensorAPI(t *testing.T) {
	env := newTestEnv(t)
	if status, _ := env.do(t, http.MethodGet, "/api/sensors", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated sensors = %d", status)
	}
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})

	status, body := env.do(t, http.MethodGet, "/api/sensors", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"type":"ds18b20"`)) ||
		!bytes.Contains(body, []byte(`28-0316a4b1c2d3`)) {
		t.Fatalf("initial sensors = %d %s", status, body)
	}

	status, body = env.do(t, http.MethodPost, "/api/sensors", map[string]any{
		"name": "环境温度", "type": "ds18b20", "pin": 4,
		"address": "28-0316a4b1c2d3", "enabled": true,
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"celsius":23.5`)) {
		t.Fatalf("create sensor = %d %s", status, body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := decodeData(body, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" {
		t.Fatal("created sensor has no ID")
	}

	status, body = env.do(t, http.MethodPost, "/api/sensors", map[string]any{
		"name": "无效引脚", "type": "ds18b20", "pin": 0, "enabled": true,
	})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("sensor_invalid")) {
		t.Fatalf("invalid sensor = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPost, "/api/sensors", map[string]any{
		"name": "环境温度", "type": "ds18b20", "pin": 17, "enabled": true,
	})
	if status != http.StatusConflict || !bytes.Contains(body, []byte("sensor_conflict")) {
		t.Fatalf("duplicate sensor = %d %s", status, body)
	}

	status, body = env.do(t, http.MethodPut, "/api/sensors/"+created.ID, map[string]any{
		"name": "机箱温度", "pin": 27,
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte("机箱温度")) {
		t.Fatalf("update sensor = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPut, "/api/sensors/missing", map[string]any{
		"name": "无",
	})
	if status != http.StatusNotFound || !bytes.Contains(body, []byte("sensor_missing")) {
		t.Fatalf("missing sensor = %d %s", status, body)
	}

	status, body = env.do(t, http.MethodGet, "/api/sensors", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte("机箱温度")) {
		t.Fatalf("reload sensors = %d %s", status, body)
	}
	if status, _ := env.do(t, http.MethodDelete, "/api/sensors/"+created.ID, nil); status != http.StatusNoContent {
		t.Fatalf("delete sensor = %d", status)
	}
	status, body = env.do(t, http.MethodGet, "/api/sensors", nil)
	if !bytes.Contains(body, []byte(`"sensors":[]`)) {
		t.Fatalf("sensor was not deleted: %s", body)
	}
}
