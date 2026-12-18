package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/meshsetup"
)

// fakeMeshSetup simulates the host probe: tests control the report and what
// Setup does, without installing anything.
type fakeMeshSetup struct {
	mu     sync.Mutex
	status meshsetup.Status
	err    error
	delay  time.Duration
	calls  int
}

func (f *fakeMeshSetup) Status(context.Context) meshsetup.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeMeshSetup) Setup(ctx context.Context) (meshsetup.Status, error) {
	f.mu.Lock()
	f.calls++
	err, delay := f.err, f.delay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return f.Status(ctx), ctx.Err()
		}
	}
	if err != nil {
		return f.Status(context.Background()), err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status.Available = true
	f.status.Reason = meshsetup.ReasonOK
	f.status.Detail = "蓝牙 Mesh 服务可用。"
	return f.status, nil
}

func (f *fakeMeshSetup) setupCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newMeshTestEnv(t *testing.T, probe *fakeMeshSetup) *testEnv {
	t.Helper()
	return newTestEnvWithConfig(t, noopOneWire{}, nil, func(cfg *Config) {
		cfg.MeshSetup = probe
	})
}

func decodeMeshStatus(t *testing.T, body []byte) meshStatusResponse {
	t.Helper()
	var payload struct {
		Data meshStatusResponse `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode mesh status: %v (%s)", err, body)
	}
	return payload.Data
}

func missingMeshStatus() meshsetup.Status {
	adapters := []meshsetup.Adapter{{Name: "hci0"}}
	return meshsetup.Status{
		Platform:         "linux",
		Supported:        true,
		Reason:           meshsetup.ReasonMeshdMissing,
		Detail:           "系统缺少 BlueZ Mesh 守护进程 bluetooth-meshd。",
		Adapters:         adapters,
		PackageManager:   "apt-get",
		PackageName:      "bluez-meshd",
		InstallSupported: true,
		Commands:         []string{"sudo apt-get install -y bluez-meshd", "sudo systemctl enable --now bluetooth-mesh"},
	}
}

func TestMeshStatusRequiresAuth(t *testing.T) {
	env := newMeshTestEnv(t, &fakeMeshSetup{status: missingMeshStatus()})
	if status, body := env.do(t, http.MethodGet, "/api/bluetooth/mesh/status", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated mesh status = %d %s", status, body)
	}
	if status, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{"confirm": true}); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated mesh setup = %d %s", status, body)
	}
}

func TestMeshStatusReportsHostCapability(t *testing.T) {
	env := newMeshTestEnv(t, &fakeMeshSetup{status: missingMeshStatus()})
	loginAndChangePassword(t, env)

	status, body := env.do(t, http.MethodGet, "/api/bluetooth/mesh/status", nil)
	if status != http.StatusOK {
		t.Fatalf("mesh status = %d %s", status, body)
	}
	got := decodeMeshStatus(t, body)
	if !got.Supported || got.Available || got.Reason != meshsetup.ReasonMeshdMissing {
		t.Fatalf("status = %+v", got)
	}
	if len(got.Adapters) != 1 || got.Adapters[0].Name != "hci0" {
		t.Fatalf("adapters = %+v", got.Adapters)
	}
	if len(got.Commands) != 2 || got.Setup.State != "idle" {
		t.Fatalf("commands=%v setup=%+v", got.Commands, got.Setup)
	}
}

func TestMeshSetupRequiresConfirmation(t *testing.T) {
	probe := &fakeMeshSetup{status: missingMeshStatus()}
	env := newMeshTestEnv(t, probe)
	loginAndChangePassword(t, env)

	status, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("invalid_request")) {
		t.Fatalf("setup without confirmation = %d %s", status, body)
	}
	if probe.setupCalls() != 0 {
		t.Fatal("setup ran without confirmation")
	}
}

func TestMeshSetupRejectsNonRoot(t *testing.T) {
	probe := &fakeMeshSetup{status: missingMeshStatus()}
	env := newMeshTestEnv(t, probe)
	loginAndChangePassword(t, env)

	status, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{"confirm": true})
	if status != http.StatusConflict || !bytes.Contains(body, []byte("mesh_setup_requires_root")) {
		t.Fatalf("non-root setup = %d %s", status, body)
	}
	if probe.setupCalls() != 0 {
		t.Fatal("setup ran without root")
	}
}

func TestMeshSetupRejectsUnknownDistro(t *testing.T) {
	status := missingMeshStatus()
	status.Privileged = true
	status.PackageManager = "dnf"
	status.PackageName = ""
	status.InstallSupported = false
	probe := &fakeMeshSetup{status: status}
	env := newMeshTestEnv(t, probe)
	loginAndChangePassword(t, env)

	code, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{"confirm": true})
	if code != http.StatusConflict || !bytes.Contains(body, []byte("mesh_setup_unsupported")) {
		t.Fatalf("unsupported setup = %d %s", code, body)
	}
	if probe.setupCalls() != 0 {
		t.Fatal("setup ran on an unsupported distribution")
	}
}

func TestMeshSetupRejectsBlockedCrypto(t *testing.T) {
	status := missingMeshStatus()
	status.Privileged = true
	status.MeshdInstalled = true
	status.ServiceUnitInstalled = true
	status.CryptoBlockedFiles = []string{"/etc/modprobe.d/disable-algif_aead.conf"}
	probe := &fakeMeshSetup{status: status}
	env := newMeshTestEnv(t, probe)
	loginAndChangePassword(t, env)

	code, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{"confirm": true})
	if code != http.StatusConflict || !bytes.Contains(body, []byte("mesh_setup_crypto_blocked")) {
		t.Fatalf("blocked crypto setup = %d %s", code, body)
	}
	if probe.setupCalls() != 0 {
		t.Fatal("setup ran while algif_aead is blocked")
	}
}

func TestMeshSetupRunsInBackground(t *testing.T) {
	status := missingMeshStatus()
	status.Privileged = true
	probe := &fakeMeshSetup{status: status, delay: 50 * time.Millisecond}
	env := newMeshTestEnv(t, probe)
	loginAndChangePassword(t, env)

	code, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{"confirm": true})
	if code != http.StatusAccepted {
		t.Fatalf("setup = %d %s", code, body)
	}
	if got := decodeMeshStatus(t, body); got.Setup.State != "running" {
		t.Fatalf("setup state = %q, want running", got.Setup.State)
	}
	// 同一时刻只允许一个安装任务。
	if code, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{"confirm": true}); code != http.StatusConflict || !bytes.Contains(body, []byte("mesh_setup_busy")) {
		t.Fatalf("second setup = %d %s", code, body)
	}

	final := waitMeshSetup(t, env, "succeeded")
	if !final.Available || final.Setup.FinishedAt == nil {
		t.Fatalf("final status = %+v", final)
	}
	if probe.setupCalls() != 1 {
		t.Fatalf("setup calls = %d, want 1", probe.setupCalls())
	}
}

func TestMeshSetupFailureKeepsDetailsInLog(t *testing.T) {
	status := missingMeshStatus()
	status.Privileged = true
	probe := &fakeMeshSetup{status: status, err: errors.New("apt-get install: E: Unable to locate package bluez-meshd")}
	env := newMeshTestEnv(t, probe)
	loginAndChangePassword(t, env)

	if code, body := env.do(t, http.MethodPost, "/api/bluetooth/mesh/setup", map[string]bool{"confirm": true}); code != http.StatusAccepted {
		t.Fatalf("setup = %d %s", code, body)
	}
	final := waitMeshSetup(t, env, "failed")
	if bytes.Contains([]byte(final.Setup.Message), []byte("apt-get")) || bytes.Contains([]byte(final.Setup.Message), []byte("E:")) {
		t.Fatalf("setup message leaks command output: %q", final.Setup.Message)
	}
	if final.Setup.Message == "" {
		t.Fatal("setup message is empty")
	}
}

func waitMeshSetup(t *testing.T, env *testEnv, want string) meshStatusResponse {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		code, body := env.do(t, http.MethodGet, "/api/bluetooth/mesh/status", nil)
		if code != http.StatusOK {
			t.Fatalf("mesh status = %d %s", code, body)
		}
		status := decodeMeshStatus(t, body)
		if status.Setup.State == want {
			return status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("mesh setup never reached %q", want)
	return meshStatusResponse{}
}

func TestDefaultMeshOpenerHonoursMockBackend(t *testing.T) {
	opener := defaultMeshOpener(Config{MeshBackend: "mock"})
	if opener == nil {
		t.Fatal("opener is nil")
	}
	if _, err := opener(); !errors.Is(err, errMeshMockBackend) {
		t.Fatalf("err = %v, want errMeshMockBackend", err)
	}
}
