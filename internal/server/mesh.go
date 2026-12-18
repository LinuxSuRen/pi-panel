package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/meshsetup"
)

const (
	// meshProbeTimeout bounds the read-only host inspection that runs inside a
	// request.
	meshProbeTimeout = 10 * time.Second
	// meshSetupTimeout bounds a background install + service start.
	meshSetupTimeout = 5 * time.Minute
)

// MeshSetup inspects the host Bluetooth Mesh state and repairs it. The real
// implementation is meshsetup.NewProbe; tests inject a fake.
type MeshSetup interface {
	Status(context.Context) meshsetup.Status
	Setup(context.Context) (meshsetup.Status, error)
}

// meshSetupState is the progress of the install the panel is running, kept in
// memory because the installer is a one-shot background job.
type meshSetupState struct {
	State      string     `json:"state"`
	Message    string     `json:"message,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// meshStatusResponse is the API payload: the host report plus the progress of
// a setup the panel started.
type meshStatusResponse struct {
	meshsetup.Status
	Setup meshSetupState `json:"setup"`
}

func (s *Server) meshSetupSnapshot() meshSetupState {
	s.meshSetupMu.Lock()
	defer s.meshSetupMu.Unlock()
	if s.meshSetupJob.State == "" {
		return meshSetupState{State: "idle"}
	}
	return s.meshSetupJob
}

func (s *Server) beginMeshSetup() bool {
	s.meshSetupMu.Lock()
	defer s.meshSetupMu.Unlock()
	if s.meshSetupJob.State == "running" {
		return false
	}
	now := time.Now()
	s.meshSetupJob = meshSetupState{State: "running", StartedAt: &now}
	return true
}

func (s *Server) finishMeshSetup(state, message string) {
	s.meshSetupMu.Lock()
	defer s.meshSetupMu.Unlock()
	now := time.Now()
	s.meshSetupJob.State = state
	s.meshSetupJob.Message = message
	s.meshSetupJob.FinishedAt = &now
}

func (s *Server) meshStatus(ctx context.Context) meshStatusResponse {
	return meshStatusResponse{Status: s.cfg.MeshSetup.Status(ctx), Setup: s.meshSetupSnapshot()}
}

// handleMeshStatus reports whether this host can run Bluetooth Mesh and what is
// missing. It only reads the host, so it is safe to poll from the UI.
func (s *Server) handleMeshStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), meshProbeTimeout)
	defer cancel()
	writeData(w, http.StatusOK, s.meshStatus(ctx))
}

// handleMeshSetup starts the background repair on explicit confirmation.
//
// The panel refuses to touch the system unless it runs as root: a non-root
// process gets a structured conflict and the UI shows the commands a human has
// to run. That keeps the panel from escalating its own privileges.
func (s *Server) handleMeshSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), meshProbeTimeout)
	defer cancel()
	status := s.cfg.MeshSetup.Status(ctx)
	if status.Available {
		writeData(w, http.StatusOK, meshStatusResponse{Status: status, Setup: s.meshSetupSnapshot()})
		return
	}
	if !status.Privileged {
		writeError(w, http.StatusConflict, "mesh_setup_requires_root")
		return
	}
	if !status.MeshdInstalled && !status.InstallSupported {
		writeError(w, http.StatusConflict, "mesh_setup_unsupported")
		return
	}
	// algif_aead disabled by a modprobe policy is a security decision for the
	// administrator, not something the panel may override.
	if !status.CryptoAvailable && len(status.CryptoBlockedFiles) > 0 {
		writeError(w, http.StatusConflict, "mesh_setup_crypto_blocked")
		return
	}
	if !s.beginMeshSetup() {
		writeError(w, http.StatusConflict, "mesh_setup_busy")
		return
	}
	go s.runMeshSetup()
	writeData(w, http.StatusAccepted, meshStatusResponse{Status: status, Setup: s.meshSetupSnapshot()})
}

func (s *Server) runMeshSetup() {
	ctx, cancel := context.WithTimeout(context.Background(), meshSetupTimeout)
	defer cancel()
	status, err := s.cfg.MeshSetup.Setup(ctx)
	if err != nil {
		slog.Error("[mesh] 安装蓝牙 Mesh 服务失败", "error", err)
		s.finishMeshSetup("failed", meshSetupFailureMessage(err))
		return
	}
	// The daemon owns the org.bluez.mesh name now; drop the old node so the
	// next control reconnects instead of reusing a stale D-Bus connection.
	s.resetXiaomiMesh()
	slog.Info("[mesh] 蓝牙 Mesh 服务已就绪", "detail", status.Detail)
	s.finishMeshSetup("succeeded", status.Detail)
}

// meshSetupFailureMessage keeps command output in the server log; the API only
// returns a stable, user readable reason.
func meshSetupFailureMessage(err error) string {
	switch {
	case errors.Is(err, meshsetup.ErrRequiresRoot):
		return "需要 root 权限才能安装蓝牙 Mesh 服务"
	case errors.Is(err, meshsetup.ErrInstallUnsupported):
		return "当前系统不支持自动安装蓝牙 Mesh 服务，请按提示手动执行命令"
	case errors.Is(err, meshsetup.ErrPlatformUnsupported):
		return "当前系统不支持蓝牙 Mesh"
	case errors.Is(err, meshsetup.ErrNoAdapter):
		return "没有检测到蓝牙适配器"
	case errors.Is(err, meshsetup.ErrCryptoBlocked):
		return "algif_aead 被系统配置禁用，请按提示确认后手动放行"
	case errors.Is(err, meshsetup.ErrCryptoUnavailable):
		return "内核未启用 AF_ALG AEAD，无法完成 Mesh 加密初始化"
	case errors.Is(err, meshsetup.ErrStillUnavailable):
		return "安装完成但服务仍未就绪，请查看服务端日志"
	default:
		return "安装蓝牙 Mesh 服务失败，请查看服务端日志"
	}
}
