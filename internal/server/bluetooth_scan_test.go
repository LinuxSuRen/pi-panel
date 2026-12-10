package server

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
)

// setScanError changes the error of the background scan; it is guarded by a
// mutex because the scan session runs while the test mutates it.
func (f *fakeBluetooth) setScanError(err error) {
	f.scanMu.Lock()
	f.scanErr = err
	f.scanMu.Unlock()
}

func (f *fakeBluetooth) DiscoverBLEStream(_ context.Context, observer func(bluetooth.Candidate)) ([]bluetooth.Candidate, error) {
	f.scanMu.Lock()
	err := f.scanErr
	f.scanMu.Unlock()
	if err != nil {
		return nil, err
	}
	for _, candidate := range f.candidates {
		if observer != nil {
			observer(candidate)
		}
	}
	return f.candidates, nil
}

// readScanEvent blocks until one complete SSE event arrives.
func readScanEvent(t *testing.T, reader *bufio.Reader) (string, string) {
	t.Helper()
	name := ""
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read scan stream: %v", err)
		}
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			return name, strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
}

// waitForScanEvent skips unrelated events (e.g. phase changes) until the
// wanted one shows up. An unexpected stop fails the test.
func waitForScanEvent(t *testing.T, reader *bufio.Reader, want, substring string) string {
	t.Helper()
	for {
		name, data := readScanEvent(t, reader)
		if name == want {
			if substring == "" || strings.Contains(data, substring) {
				return data
			}
		}
		if name == "stopped" && want != "stopped" {
			t.Fatalf("session stopped while waiting for %s: %s", want, data)
		}
	}
}

// expectScanDevice waits until the device shows up, either through the
// snapshot (the first cycle may finish before the stream is opened) or
// through a live device event.
func expectScanDevice(t *testing.T, reader *bufio.Reader, id string) {
	t.Helper()
	for {
		name, data := readScanEvent(t, reader)
		switch name {
		case "snapshot", "device":
			if strings.Contains(data, id) {
				return
			}
		case "stopped":
			t.Fatalf("session stopped before %s appeared: %s", id, data)
		}
	}
}

func openScanStream(t *testing.T, env *testEnv, timeout time.Duration) *bufio.Reader {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, env.server.URL+"/api/bluetooth/scan/stream", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	resp, err := env.client.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan stream status = %d", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		t.Fatalf("scan stream content type = %q", contentType)
	}
	return bufio.NewReader(resp.Body)
}

func TestBluetoothScanSessionLifecycle(t *testing.T) {
	device := bluetooth.Device{ID: "112233445566", Name: "风扇", Address: "sample-address", Serial: "12345678FA0001", MAC: "112233445566"}
	fake := &fakeBluetooth{candidates: []bluetooth.Candidate{{Device: device, RSSI: -60}}}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	if status, _ := env.do(t, http.MethodGet, "/api/bluetooth/scan/stream", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated scan stream = %d", status)
	}
	if status, _ := env.do(t, http.MethodPost, "/api/bluetooth/scan/start", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated scan start = %d", status)
	}
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})

	// A session without heartbeats must stop on its own; a short grace keeps
	// the test fast. The value is read when the session starts, so no other
	// goroutine observes the test's modification.
	originalGrace := bluetoothScanHeartbeatGrace
	bluetoothScanHeartbeatGrace = 3 * time.Second
	t.Cleanup(func() { bluetoothScanHeartbeatGrace = originalGrace })
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/scan/start", nil); status != http.StatusOK || !bytes.Contains(body, []byte(`"active":true`)) {
		t.Fatalf("scan start = %d %s", status, body)
	}

	reader := openScanStream(t, env, 15*time.Second)
	snapshot := waitForScanEvent(t, reader, "snapshot", `"active":true`)
	if !strings.Contains(snapshot, device.ID) {
		expectScanDevice(t, reader, device.ID)
	}
	if status, _ := env.do(t, http.MethodPost, "/api/bluetooth/scan/heartbeat", nil); status != http.StatusNoContent {
		t.Fatalf("heartbeat = %d", status)
	}
	waitForScanEvent(t, reader, "stopped", "heartbeat_timeout")

	// The cached result stays readable after the session stopped.
	if status, body := env.do(t, http.MethodGet, "/api/bluetooth/scan/stream", nil); status != http.StatusOK ||
		!bytes.Contains(body, []byte(device.ID)) || !bytes.Contains(body, []byte(`"active":false`)) {
		t.Fatalf("cached scan snapshot = %d %s", status, body)
	}
}

func TestBluetoothScanAddDuringSession(t *testing.T) {
	device := bluetooth.Device{ID: "112233445566", Name: "风扇", Address: "sample-address", Serial: "12345678FA0001", MAC: "112233445566"}
	fake := &fakeBluetooth{candidates: []bluetooth.Candidate{{Device: device, RSSI: -60}}}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})
	env.do(t, http.MethodPost, "/api/bluetooth/scan/start", nil)

	reader := openScanStream(t, env, 15*time.Second)
	if snapshot := waitForScanEvent(t, reader, "snapshot", ""); !strings.Contains(snapshot, device.ID) {
		expectScanDevice(t, reader, device.ID)
	}
	// The streamed candidate must be addable immediately.
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/devices", map[string]string{"id": device.ID, "name": device.Name}); status != http.StatusOK || !bytes.Contains(body, []byte(`"power":false`)) {
		t.Fatalf("add during scan = %d %s", status, body)
	}
	// Once added, the next cycle removes it from the scan results.
	waitForScanEvent(t, reader, "removed", device.ID)
}

func TestBluetoothScanReportsFailuresAndRetries(t *testing.T) {
	device := bluetooth.Device{ID: "112233445566", Name: "风扇", Address: "sample-address", Serial: "12345678FA0001", MAC: "112233445566"}
	fake := &fakeBluetooth{candidates: []bluetooth.Candidate{{Device: device, RSSI: -60}}}
	env := newTestEnvWithHardware(t, noopOneWire{}, fake)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{"current_password": initialPassword, "new_password": changedPassword})
	env.do(t, http.MethodPost, "/api/bluetooth/scan/start", nil)

	reader := openScanStream(t, env, 20*time.Second)
	if snapshot := waitForScanEvent(t, reader, "snapshot", ""); !strings.Contains(snapshot, device.ID) {
		expectScanDevice(t, reader, device.ID)
	}
	// A failing cycle reports the error without stopping the session; the
	// retry after the backoff must not report the error again and the session
	// must end through the heartbeat timeout with the cache intact.
	fake.setScanError(bluetooth.ErrUnavailable)
	waitForScanEvent(t, reader, "failure", "bluetooth_unavailable")
	env.do(t, http.MethodPost, "/api/bluetooth/scan/heartbeat", nil)
	fake.setScanError(nil)
	for {
		name, data := readScanEvent(t, reader)
		if name == "failure" {
			t.Fatalf("scan failed again after recovery: %s", data)
		}
		if name == "stopped" {
			if !strings.Contains(data, "heartbeat_timeout") {
				t.Fatalf("stopped reason = %s", data)
			}
			break
		}
	}
	if status, body := env.do(t, http.MethodGet, "/api/bluetooth/scan/stream", nil); status != http.StatusOK || !bytes.Contains(body, []byte(device.ID)) {
		t.Fatalf("scan snapshot after recovery = %d %s", status, body)
	}
}
