// Package server exposes the HTTP API and the embedded management UI.
package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
	"github.com/LinuxSuRen/pi-panel/internal/board"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/mcpserver"
	"github.com/LinuxSuRen/pi-panel/internal/meshsetup"
	"github.com/LinuxSuRen/pi-panel/internal/sensor"
	"github.com/LinuxSuRen/pi-panel/internal/settings"
	"github.com/LinuxSuRen/pi-panel/internal/sso"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/system"
	"github.com/LinuxSuRen/pi-panel/internal/task"
	"github.com/LinuxSuRen/pi-panel/internal/thermal"
	"github.com/LinuxSuRen/pi-panel/internal/w1"
	"github.com/LinuxSuRen/pi-panel/internal/xiaomi"
)

const (
	sessionCookie = "pi_panel_session"
	ssoSkipCookie = "pi_panel_sso_skip"
	ssoSkipMaxAge = 5 * 60
	// SessionTTL is how long a browser login stays valid.
	SessionTTL = 7 * 24 * time.Hour
	// DashboardStreamInterval controls how often live dashboard data is pushed.
	DashboardStreamInterval = 2 * time.Second
)

// Config wires the server to its dependencies.
type Config struct {
	Store         *store.Store
	GPIO          gpio.Controller
	Sessions      *auth.Sessions
	WebFS         fs.FS
	PasswordFile  string
	Version       string
	Commit        string
	Date          string
	Hostname      string
	Model         string
	Board         board.Info
	Temperature   func() *system.Temperature
	Buses         func() system.Buses
	Audio         func() system.Audio
	Metrics       func() system.Metrics
	ThermalStatus func() thermal.Status
	Sensors       SensorReader
	OneWire       OneWireManager
	PowerAction   func(context.Context, string, string) error
	Bluetooth     bluetooth.Controller
	// XiaomiAuth starts Mi Home QR logins. Nil uses the real Mi Cloud client.
	XiaomiAuth XiaomiAuth
	// XiaomiMesh lazily opens the BlueZ Mesh client. Nil uses the real client
	// unless the GPIO backend is mock.
	XiaomiMesh func() (MeshController, error)
	// MeshBackend selects the Bluetooth Mesh client: "mock" never touches
	// D-Bus, anything else uses the real BlueZ mesh daemon. It is independent
	// of the GPIO backend.
	MeshBackend string
	// MeshSetup inspects and repairs the host Bluetooth Mesh service. Nil uses
	// the real host probe.
	MeshSetup MeshSetup
	// MeshStatePath is the optional BlueZ node state file used to reuse a node
	// after a restart.
	MeshStatePath string
	// MeshUnicast is the panel node address inside the Bluetooth Mesh network.
	MeshUnicast uint16
	// MCPToken enables the MCP endpoint at /mcp when non-empty. Requests must
	// send it as an "Authorization: Bearer <token>" header.
	MCPToken  string
	StartedAt time.Time
}

// SensorReader supplies live readings for configured sensors.
type SensorReader interface {
	Read(sensor.Config) (*sensor.Reading, error)
	Discover() []sensor.Device
}

// OneWireManager keeps the DS18B20 boot overlay in sync with sensor edits.
type OneWireManager interface {
	Enable(pin int) w1.Info
	Status() w1.Info
}

// noopOneWire is used by mock/testing environments that must not touch /boot.
type noopOneWire struct{}

func (noopOneWire) Enable(int) w1.Info { return w1.Info{} }
func (noopOneWire) Status() w1.Info    { return w1.Info{} }

// Server serves the panel API and UI.
type Server struct {
	cfg                 Config
	mux                 *http.ServeMux
	limiter             *loginLimiter
	dummyHash           string
	mcp                 http.Handler
	ssoMgr              *sso.Manager
	power               *powerRequests
	bluetoothMu         sync.Mutex
	bluetoothCandidates map[string]bluetooth.Candidate
	bluetoothPairing    *bluetoothPairing
	bluetoothStates     map[string]mcpserver.BluetoothSwitch
	bluetoothReadings   map[string]bluetoothReading
	bluetoothRevision   uint64
	pendingSwitchMu     sync.Mutex
	pendingSwitches     map[string]*pendingSwitchOp
	xiaomiMu            sync.Mutex
	xiaomiLogins        map[string]*xiaomiLoginSession
	xiaomiMeshMu        sync.Mutex
	xiaomiMesh          MeshController
	xiaomiMeshReady     bool
	xiaomiStatusMu      sync.Mutex
	xiaomiStatusWaiters map[uint16]chan bool
	xiaomiRefreshSeen   map[uint16]bool
	meshSetupMu         sync.Mutex
	meshSetupJob        meshSetupState
}

// New validates cfg and registers every route.
func New(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, errors.New("store is required")
	}
	if cfg.GPIO == nil {
		return nil, errors.New("gpio controller is required")
	}
	if cfg.Sessions == nil {
		return nil, errors.New("session store is required")
	}
	if cfg.StartedAt.IsZero() {
		cfg.StartedAt = time.Now()
	}
	if cfg.Temperature == nil {
		cfg.Temperature = system.ReadTemperature
	}
	if cfg.Buses == nil {
		cfg.Buses = system.DetectBuses
	}
	if cfg.Audio == nil {
		cfg.Audio = system.DetectAudio
	}
	if cfg.Metrics == nil {
		cfg.Metrics = system.ReadMetrics
	}
	if cfg.Sensors == nil {
		cfg.Sensors = sensor.NewReader("")
	}
	if cfg.OneWire == nil {
		cfg.OneWire = noopOneWire{}
	}
	if cfg.Bluetooth == nil {
		cfg.Bluetooth = bluetooth.NewController()
	}
	if cfg.XiaomiAuth == nil {
		cfg.XiaomiAuth = xiaomiCloudAuth{client: xiaomi.NewCloudClient()}
	}
	if cfg.MeshUnicast == 0 {
		cfg.MeshUnicast = meshUnicastFromEnv()
	} else if cfg.MeshUnicast > 0x7fff {
		return nil, fmt.Errorf("蓝牙 Mesh 主地址 0x%04X 超出 0x0001-0x7FFF", cfg.MeshUnicast)
	}
	if cfg.XiaomiMesh == nil {
		cfg.XiaomiMesh = defaultMeshOpener(cfg)
	}
	if cfg.MeshSetup == nil {
		cfg.MeshSetup = meshsetup.NewProbe()
	}
	s := &Server{
		cfg:     cfg,
		mux:     http.NewServeMux(),
		limiter: newLoginLimiter(),
	}
	s.power = newPowerRequests(cfg.PowerAction)
	// Used to keep the failed-login path as expensive as the successful one
	// even when the username does not exist.
	if hash, err := auth.HashPassword("pi-panel-dummy-password"); err == nil {
		s.dummyHash = hash
	}
	// The SSO client is owned by the server and follows the persisted system
	// settings, so it can be enabled, disabled, or reconfigured from the UI.
	s.ssoMgr = sso.NewManager()
	if err := s.ssoMgr.Reload(ssoConfigFromSettings(cfg.Store.Settings().SSO)); err != nil {
		return nil, fmt.Errorf("配置单点登录: %w", err)
	}
	if cfg.MCPToken != "" {
		mcpSrv, err := mcpserver.New(mcpserver.Config{
			Store:                cfg.Store,
			GPIO:                 cfg.GPIO,
			Sensors:              cfg.Sensors,
			Temperature:          cfg.Temperature,
			Buses:                cfg.Buses,
			Metrics:              cfg.Metrics,
			Hostname:             cfg.Hostname,
			Model:                cfg.Model,
			Version:              cfg.Version,
			StartedAt:            cfg.StartedAt,
			RequestPower:         s.power.create,
			BluetoothSwitches:    s.bluetoothSwitches,
			BluetoothStatus:      s.readBluetoothSwitch,
			BluetoothSet:         s.setBluetoothSwitch,
			XiaomiSwitches:       s.xiaomiSwitches,
			XiaomiStatus:         s.readXiaomiSwitch,
			XiaomiSet:            s.controlXiaomiSwitch,
			RequestSwitchConfirm: s.RequestSwitchConfirm,
		})
		if err != nil {
			return nil, fmt.Errorf("create mcp server: %w", err)
		}
		s.mcp = mcpSrv.Handler()
	}
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/sso", s.handleSSOInfo)
	s.mux.HandleFunc("GET /oauth/login", s.handleSSOLogin)
	s.mux.HandleFunc("GET /oauth/callback", s.handleSSOCallback)
	s.mux.HandleFunc("GET /oauth/logout", s.handleSSOLogout)
	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/logout", s.requireAuth(s.handleLogout))
	s.mux.HandleFunc("GET /api/me", s.requireAuth(s.handleMe))
	s.mux.HandleFunc("PUT /api/password", s.requireAuth(s.handleChangePassword))
	s.mux.HandleFunc("GET /api/settings", s.requireAuth(s.handleGetSettings))
	s.mux.HandleFunc("PUT /api/settings/thermal", s.requireAuth(s.handleUpdateThermal))
	s.mux.HandleFunc("PUT /api/settings/mcp", s.requireAuth(s.handleUpdateMCP))
	s.mux.HandleFunc("PUT /api/settings/switches", s.requireAuth(s.handleUpdateSwitches))
	s.mux.HandleFunc("PUT /api/settings/sso", s.requireAuth(s.handleUpdateSSO))
	s.mux.HandleFunc("GET /api/switches/pending", s.requireAuth(s.handlePendingSwitches))
	s.mux.HandleFunc("POST /api/switches/pending/{id}/confirm", s.requireAuth(s.handleConfirmPendingSwitch))
	s.mux.HandleFunc("DELETE /api/switches/pending/{id}", s.requireAuth(s.handleCancelPendingSwitch))
	s.mux.HandleFunc("GET /api/settings/mcp/token", s.requireAuth(s.handleMCPToken))
	s.mux.HandleFunc("GET /api/system", s.requireAuth(s.handleSystem))
	s.mux.HandleFunc("GET /api/dashboard", s.requireAuth(s.handleDashboard))
	s.mux.HandleFunc("GET /api/dashboard/stream", s.requireAuth(s.handleDashboardStream))
	s.mux.HandleFunc("GET /api/metrics", s.requireAuth(s.handleMetrics))
	s.mux.HandleFunc("GET /api/sensors", s.requireAuth(s.handleListSensors))
	s.mux.HandleFunc("POST /api/sensors", s.requireAuth(s.handleCreateSensor))
	s.mux.HandleFunc("PUT /api/sensors/{id}", s.requireAuth(s.handleUpdateSensor))
	s.mux.HandleFunc("DELETE /api/sensors/{id}", s.requireAuth(s.handleDeleteSensor))
	s.mux.HandleFunc("GET /api/bluetooth/devices", s.requireAuth(s.handleBluetoothDevices))
	s.mux.HandleFunc("GET /api/bluetooth/version", s.requireAuth(s.handleBluetoothVersion))
	s.mux.HandleFunc("POST /api/bluetooth/scan", s.requireAuth(s.handleBluetoothScan))
	s.mux.HandleFunc("POST /api/bluetooth/discover", s.requireAuth(s.handleBluetoothDiscover))
	s.mux.HandleFunc("POST /api/bluetooth/pairings", s.requireAuth(s.handleBluetoothPairStart))
	s.mux.HandleFunc("GET /api/bluetooth/pairings/{id}", s.requireAuth(s.handleBluetoothPairStatus))
	s.mux.HandleFunc("POST /api/bluetooth/pairings/{id}/reply", s.requireAuth(s.handleBluetoothPairReply))
	s.mux.HandleFunc("DELETE /api/bluetooth/pairings/{id}", s.requireAuth(s.handleBluetoothPairCancel))
	s.mux.HandleFunc("POST /api/bluetooth/devices", s.requireAuth(s.handleBluetoothAdd))
	s.mux.HandleFunc("DELETE /api/bluetooth/devices/{id}", s.requireAuth(s.handleBluetoothDelete))
	s.mux.HandleFunc("GET /api/bluetooth/devices/{id}/status", s.requireAuth(s.handleBluetoothStatus))
	s.mux.HandleFunc("PUT /api/bluetooth/devices/{id}/power", s.requireAuth(s.handleBluetoothPower))
	s.mux.HandleFunc("POST /api/xiaomi/login", s.requireAuth(s.handleXiaomiLoginStart))
	s.mux.HandleFunc("GET /api/xiaomi/login/{id}", s.requireAuth(s.handleXiaomiLoginPoll))
	s.mux.HandleFunc("GET /api/xiaomi/devices", s.requireAuth(s.handleXiaomiDevices))
	s.mux.HandleFunc("PUT /api/xiaomi/devices/{id}/power", s.requireAuth(s.handleXiaomiPower))
	s.mux.HandleFunc("POST /api/xiaomi/devices/refresh", s.requireAuth(s.handleXiaomiRefresh))
	s.mux.HandleFunc("GET /api/xiaomi/status", s.requireAuth(s.handleXiaomiStatus))
	s.mux.HandleFunc("GET /api/bluetooth/mesh/status", s.requireAuth(s.handleMeshStatus))
	s.mux.HandleFunc("POST /api/bluetooth/mesh/setup", s.requireAuth(s.handleMeshSetup))
	s.mux.HandleFunc("GET /api/gpios", s.requireAuth(s.handleListGPIO))
	s.mux.HandleFunc("PUT /api/gpios/{pin}", s.requireAuth(s.handleSetPinConfig))
	s.mux.HandleFunc("PUT /api/gpios/{pin}/level", s.requireAuth(s.handleSetLevel))
	s.mux.HandleFunc("POST /api/gpios/{pin}/temporary", s.requireAuth(s.handleTemporaryOn))
	s.mux.HandleFunc("GET /api/tasks", s.requireAuth(s.handleListTasks))
	s.mux.HandleFunc("POST /api/tasks", s.requireAuth(s.handleCreateTask))
	s.mux.HandleFunc("PUT /api/tasks/{id}", s.requireAuth(s.handleSetTaskEnabled))
	s.mux.HandleFunc("DELETE /api/tasks/{id}", s.requireAuth(s.handleDeleteTask))
	s.mux.HandleFunc("GET /power/{id}", s.requireAuth(s.handlePowerPage))
	s.mux.HandleFunc("POST /power/{id}", s.requireAuth(s.handlePowerConfirm))
	if s.mcp != nil {
		authenticated := s.requireMCPToken(s.mcp)
		s.mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
			if !s.cfg.Store.Settings().MCP.Enabled {
				writeError(w, http.StatusNotFound, "not_found")
				return
			}
			authenticated.ServeHTTP(w, r)
		})
	} else {
		s.mux.HandleFunc("/mcp", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "not_found")
		})
	}
	s.mux.Handle("/", s.staticHandler())
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.securityHeaders(s.mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleSSOInfo(w http.ResponseWriter, r *http.Request) {
	autoLogin := s.ssoEnabled()
	if cookie, err := r.Cookie(ssoSkipCookie); err == nil && cookie.Value == "1" {
		autoLogin = false
	}
	writeData(w, http.StatusOK, map[string]any{
		"enabled":    s.ssoEnabled(),
		"auto_login": autoLogin,
		"login_url":  "/oauth/login",
		"logout_url": "/oauth/logout",
	})
}

// ssoClient returns the active SSO client, or nil when SSO is disabled.
func (s *Server) ssoClient() *sso.Client { return s.ssoMgr.Client() }

// ssoEnabled reports whether the persisted settings enabled SSO and the client
// was built successfully.
func (s *Server) ssoEnabled() bool { return s.ssoMgr.Enabled() }

// SSOEnabled reports whether single sign-on is currently active. It is used at
// startup to log the effective state.
func (s *Server) SSOEnabled() bool { return s.ssoEnabled() }

// VerifySSO performs a live provider discovery used at startup for logging.
func (s *Server) VerifySSO(ctx context.Context) error { return s.ssoMgr.Verify(ctx) }

// ssoConfigFromSettings converts persisted settings into an SSO client config.
// A disabled configuration yields an empty config, which disables the client.
func ssoConfigFromSettings(value settings.SSO) sso.Config {
	if !value.Enabled {
		return sso.Config{}
	}
	var groups []string
	for _, group := range strings.Split(value.AllowedGroups, ",") {
		if trimmed := strings.TrimSpace(group); trimmed != "" {
			groups = append(groups, trimmed)
		}
	}
	return sso.Config{
		Issuer:        value.Issuer,
		ClientID:      value.ClientID,
		ClientSecret:  value.ClientSecret,
		RedirectURL:   value.RedirectURL,
		AllowedGroups: groups,
		DialAddress:   value.DialAddress,
	}
}

// skipSSOAutoLogin stops the browser from immediately retrying silent SSO
// after a failed or unavailable portal session.
func (s *Server) skipSSOAutoLogin(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: ssoSkipCookie, Value: "1", Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: ssoSkipMaxAge,
	})
}

func (s *Server) handleSSOLogin(w http.ResponseWriter, r *http.Request) {
	client := s.ssoClient()
	if client == nil {
		http.NotFound(w, r)
		return
	}
	target, err := client.Begin(r.Context(), r.URL.Query().Get("prompt"))
	if err != nil {
		slog.Warn("start sso login", "error", err)
		s.skipSSOAutoLogin(w)
		writeSSOErrorPage(w, err.Error())
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) handleSSOCallback(w http.ResponseWriter, r *http.Request) {
	client := s.ssoClient()
	if client == nil {
		http.NotFound(w, r)
		return
	}
	if code := r.URL.Query().Get("error"); code != "" {
		// prompt=none returns login_required here when the portal has no session.
		// Show the normal panel login instead of an error page, and avoid an
		// immediate silent-login retry.
		slog.Info("sso login skipped", "error", code)
		s.skipSSOAutoLogin(w)
		http.Redirect(w, r, "/?sso=skip", http.StatusFound)
		return
	}
	identity, err := client.Complete(r.Context(), r.URL.Query().Get("state"), r.URL.Query().Get("code"))
	if err != nil {
		slog.Warn("complete sso login", "error", err)
		s.skipSSOAutoLogin(w)
		http.Redirect(w, r, "/?sso=error", http.StatusFound)
		return
	}
	token, err := s.cfg.Sessions.CreateSSO(identity.Username)
	if err != nil {
		slog.Error("create sso session", "error", err)
		s.skipSSOAutoLogin(w)
		http.Redirect(w, r, "/?sso=error", http.StatusFound)
		return
	}
	s.setSessionCookie(w, r, token, int(SessionTTL.Seconds()))
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleSSOLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.cfg.Sessions.Delete(cookie.Value)
	}
	s.setSessionCookie(w, r, "", -1)
	if s.ssoEnabled() {
		s.skipSSOAutoLogin(w)
		if target, err := s.ssoClient().LogoutURL(r.Context()); err == nil && target != "" {
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func writeSSOErrorPage(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>单点登录失败</title></head><body><h1>单点登录失败</h1><p>`+
		html.EscapeString(message)+`</p><p><a href="/?sso=skip">返回面板</a></p></body></html>`)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	key := clientKey(r)
	if s.limiter.blocked(key) {
		w.Header().Set("Retry-After", "120")
		writeError(w, http.StatusTooManyRequests, "too_many_attempts")
		return
	}
	admin, ok := s.cfg.Store.Admin()
	if !ok {
		slog.Error("login attempted before administrator bootstrap")
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	hash := admin.PasswordHash
	if req.Username != admin.Username {
		hash = s.dummyHash
	}
	passwordOK := auth.VerifyPassword(hash, req.Password)
	if req.Username != admin.Username || !passwordOK {
		s.limiter.failure(key)
		writeError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	s.limiter.success(key)
	token, err := s.cfg.Sessions.Create(admin.Username)
	if err != nil {
		slog.Error("create session", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	s.setSessionCookie(w, r, token, int(SessionTTL.Seconds()))
	writeData(w, http.StatusOK, map[string]any{
		"username":             admin.Username,
		"must_change_password": admin.MustChangePassword,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		s.cfg.Sessions.Delete(cookie.Value)
	}
	s.setSessionCookie(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.cfg.Store.Admin()
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	identity := identityFromContext(r.Context())
	username := identity.Username
	if username == "" {
		username = admin.Username
	}
	writeData(w, http.StatusOK, map[string]any{
		"username":             username,
		"must_change_password": admin.MustChangePassword && !identity.SSO,
	})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	admin, ok := s.cfg.Store.Admin()
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !auth.VerifyPassword(admin.PasswordHash, req.CurrentPassword) {
		writeError(w, http.StatusBadRequest, "invalid_credentials")
		return
	}
	if err := auth.ValidateNewPassword(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password")
		return
	}
	if auth.VerifyPassword(admin.PasswordHash, req.NewPassword) {
		writeError(w, http.StatusBadRequest, "same_password")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		slog.Error("hash new password", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	if err := s.cfg.Store.SetAdminPassword(hash, false); err != nil {
		slog.Error("save new password", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	if s.cfg.PasswordFile != "" {
		if err := auth.RemoveInitialPasswordFile(filepath.Dir(s.cfg.PasswordFile)); err != nil {
			slog.Warn("remove initial password file", "path", s.cfg.PasswordFile, "error", err)
		}
	}
	s.cfg.Sessions.DeleteAll()
	token, err := s.cfg.Sessions.Create(admin.Username)
	if err != nil {
		slog.Error("create session after password change", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	s.setSessionCookie(w, r, token, int(SessionTTL.Seconds()))
	writeData(w, http.StatusOK, map[string]any{
		"username":             admin.Username,
		"must_change_password": false,
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, s.settingsData())
}

func (s *Server) handleUpdateThermal(w http.ResponseWriter, r *http.Request) {
	var update settings.ThermalUpdate
	if !decodeJSON(w, r, &update) {
		return
	}
	thermalSettings, err := s.cfg.Store.UpdateThermalProtection(update)
	if err != nil {
		if errors.Is(err, settings.ErrInvalid) {
			writeError(w, http.StatusBadRequest, "settings_invalid")
			return
		}
		slog.Error("save thermal settings", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	result := s.settingsData()
	result["thermal"] = thermalSettings
	writeData(w, http.StatusOK, result)
}

func (s *Server) handleUpdateSwitches(w http.ResponseWriter, r *http.Request) {
	var update struct {
		RequireConfirm *bool `json:"require_confirm"`
	}
	if !decodeJSON(w, r, &update) {
		return
	}
	if update.RequireConfirm == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err := s.cfg.Store.SetSwitchesRequireConfirm(*update.RequireConfirm); err != nil {
		slog.Error("save switch settings", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	result := s.settingsData()
	result["switches"] = s.cfg.Store.Settings().Switches
	writeData(w, http.StatusOK, result)
}

func (s *Server) handleUpdateSSO(w http.ResponseWriter, r *http.Request) {
	var update settings.SSOUpdate
	if !decodeJSON(w, r, &update) {
		return
	}
	stored, err := s.cfg.Store.UpdateSSO(update)
	if err != nil {
		if errors.Is(err, settings.ErrInvalid) {
			writeError(w, http.StatusBadRequest, "settings_invalid")
			return
		}
		slog.Error("save sso settings", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	// Apply the change to the live client so the login page updates without a
	// restart. The store already validated the shape, so this cannot fail on
	// configuration; only on an unexpected internal error.
	if err := s.ssoMgr.Reload(ssoConfigFromSettings(stored)); err != nil {
		slog.Error("reload sso client", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	writeData(w, http.StatusOK, s.settingsData())
}

func (s *Server) handleUpdateMCP(w http.ResponseWriter, r *http.Request) {
	var update struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &update) {
		return
	}
	if update.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if s.mcp == nil {
		writeError(w, http.StatusConflict, "mcp_unavailable")
		return
	}
	if err := s.cfg.Store.SetMCPEnabled(*update.Enabled); err != nil {
		slog.Error("save MCP settings", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	writeData(w, http.StatusOK, s.settingsData())
}

func (s *Server) handleMCPToken(w http.ResponseWriter, _ *http.Request) {
	if s.mcp == nil {
		writeError(w, http.StatusConflict, "mcp_unavailable")
		return
	}
	writeData(w, http.StatusOK, map[string]string{"token": s.cfg.MCPToken})
}

func (s *Server) settingsData() map[string]any {
	stored := s.cfg.Store.Settings()
	value := stored.Thermal
	if value.IsZero() {
		value = settings.Default().Thermal
	}
	status := thermal.Status{}
	if s.cfg.ThermalStatus != nil {
		status = s.cfg.ThermalStatus()
	}
	return map[string]any{
		"thermal": value,
		"status":  status,
		"mcp": map[string]bool{
			"enabled":   stored.MCP.Enabled && s.mcp != nil,
			"available": s.mcp != nil,
		},
		"switches": stored.Switches,
		"sso":      s.ssoData(),
	}
}

// ssoData renders the persisted SSO settings without ever exposing the client
// secret to the browser.
func (s *Server) ssoData() map[string]any {
	stored := s.cfg.Store.Settings().SSO
	return map[string]any{
		"enabled":           stored.Enabled,
		"issuer":            stored.Issuer,
		"client_id":         stored.ClientID,
		"client_secret_set": stored.ClientSecret != "",
		"redirect_url":      stored.RedirectURL,
		"allowed_groups":    stored.AllowedGroups,
		"dial_address":      stored.DialAddress,
	}
}

func (s *Server) systemData() map[string]any {
	model := s.cfg.Board.Model
	if model == "" {
		model = s.cfg.Model
	}
	return map[string]any{
		"hostname":    s.cfg.Hostname,
		"model":       model,
		"backend":     s.cfg.GPIO.Name(),
		"version":     s.cfg.Version,
		"commit":      s.cfg.Commit,
		"build_date":  s.cfg.Date,
		"started_at":  s.cfg.StartedAt.Format(time.RFC3339),
		"sso_enabled": s.ssoEnabled(),
		"board":       s.cfg.Board,
		"temperature": s.cfg.Temperature(),
		"buses":       s.cfg.Buses(),
		"audio":       s.cfg.Audio(),
	}
}

func (s *Server) handleSystem(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, s.systemData())
}

// dashboardSnapshot is one consistent set of live data for the overview page.
type dashboardSnapshot struct {
	System            map[string]any              `json:"system"`
	Metrics           system.Metrics              `json:"metrics"`
	GPIOs             []gpioView                  `json:"gpios"`
	BluetoothSwitches []mcpserver.BluetoothSwitch `json:"bluetooth_switches"`
	Sensors           map[string]any              `json:"sensors"`
	At                time.Time                   `json:"at"`
}

func (s *Server) dashboardSnapshot() dashboardSnapshot {
	return dashboardSnapshot{
		System:            s.systemData(),
		Metrics:           s.cfg.Metrics(),
		GPIOs:             s.gpioViews(),
		BluetoothSwitches: s.bluetoothSwitches(),
		Sensors:           s.sensorData(),
		At:                time.Now().UTC(),
	}
}

func (s *Server) handleDashboard(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, s.dashboardSnapshot())
}

// handleDashboardStream pushes a snapshot immediately and then on an interval.
// EventSource keeps the session cookie, so the same auth wrapper applies.
func (s *Server) handleDashboardStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	// The global server WriteTimeout would otherwise close a long-lived stream.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ticker := time.NewTicker(DashboardStreamInterval)
	defer ticker.Stop()
	for {
		payload, err := json.Marshal(map[string]any{"data": s.dashboardSnapshot()})
		if err != nil {
			slog.Error("encode dashboard snapshot", "error", err)
			return
		}
		if _, err := fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", payload); err != nil {
			return
		}
		flusher.Flush()

		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, s.cfg.Metrics())
}

type sensorView struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Type    string          `json:"type"`
	Pin     int             `json:"pin"`
	Address string          `json:"address,omitempty"`
	Enabled bool            `json:"enabled"`
	Reading *sensor.Reading `json:"reading,omitempty"`
	Error   string          `json:"error,omitempty"`
	// OneWire is only set by add/edit responses so the UI can prompt a reboot.
	OneWire *w1.Info `json:"one_wire,omitempty"`
}

func (s *Server) sensorView(value sensor.Config) sensorView {
	view := sensorView{
		ID:      value.ID,
		Name:    value.Name,
		Type:    value.Type,
		Pin:     value.Pin,
		Address: value.Address,
		Enabled: value.Enabled,
	}
	if !value.Enabled {
		return view
	}
	reading, err := s.cfg.Sensors.Read(value)
	if err != nil {
		view.Error = err.Error()
		return view
	}
	view.Reading = reading
	return view
}

func (s *Server) sensorData() map[string]any {
	values := s.cfg.Store.Sensors()
	views := make([]sensorView, 0, len(values))
	for _, value := range values {
		views = append(views, s.sensorView(value))
	}
	return map[string]any{
		"types":      sensor.SupportedTypes(),
		"sensors":    views,
		"discovered": s.cfg.Sensors.Discover(),
		"one_wire":   s.cfg.OneWire.Status(),
	}
}

func (s *Server) handleListSensors(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, s.sensorData())
}

func (s *Server) handleCreateSensor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		Pin     int    `json:"pin"`
		Address string `json:"address"`
		Enabled *bool  `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Type == "" {
		req.Type = sensor.TypeDS18B20
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	stored, err := s.cfg.Store.AddSensor(sensor.Config{
		Name:    req.Name,
		Type:    req.Type,
		Pin:     req.Pin,
		Address: req.Address,
		Enabled: enabled,
	})
	if err != nil {
		writeSensorError(w, err)
		return
	}
	view := s.sensorView(stored)
	s.applyOneWire(&view, stored)
	writeData(w, http.StatusOK, view)
}

// applyOneWire configures the boot overlay for an enabled DS18B20. A failure
// is reported in the response instead of rejecting the saved sensor.
func (s *Server) applyOneWire(view *sensorView, value sensor.Config) {
	if !value.Enabled || value.Type != sensor.TypeDS18B20 {
		return
	}
	info := s.cfg.OneWire.Enable(value.Pin)
	view.OneWire = &info
}

func (s *Server) handleUpdateSensor(w http.ResponseWriter, r *http.Request) {
	var update sensor.Update
	if !decodeJSON(w, r, &update) {
		return
	}
	stored, err := s.cfg.Store.UpdateSensor(strings.TrimSpace(r.PathValue("id")), update)
	if err != nil {
		writeSensorError(w, err)
		return
	}
	view := s.sensorView(stored)
	s.applyOneWire(&view, stored)
	writeData(w, http.StatusOK, view)
}

func (s *Server) handleDeleteSensor(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Store.DeleteSensor(strings.TrimSpace(r.PathValue("id"))); err != nil {
		writeSensorError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeSensorError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sensor.ErrInvalid), errors.Is(err, store.ErrSensorInvalid):
		writeError(w, http.StatusBadRequest, "sensor_invalid")
	case errors.Is(err, store.ErrSensorConflict):
		writeError(w, http.StatusConflict, "sensor_conflict")
	case errors.Is(err, store.ErrSensorMissing):
		writeError(w, http.StatusNotFound, "sensor_missing")
	default:
		slog.Error("save sensor", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
	}
}

func (s *Server) gpioViews() []gpioView {
	pins := board.Pins()
	views := make([]gpioView, 0, len(pins))
	for _, pin := range pins {
		views = append(views, s.gpioView(pin))
	}
	return views
}

func (s *Server) handleListGPIO(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, s.gpioViews())
}

func (s *Server) handleSetPinConfig(w http.ResponseWriter, r *http.Request) {
	pin, ok := parsePin(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "pin_invalid")
		return
	}
	var req struct {
		Alias    *string `json:"alias"`
		Inverted *bool   `json:"inverted"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Alias == nil && req.Inverted == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err := s.cfg.Store.SetPinConfig(pin, req.Alias, req.Inverted); err != nil {
		switch {
		case errors.Is(err, store.ErrAliasConflict):
			writeError(w, http.StatusConflict, "alias_conflict")
		case errors.Is(err, store.ErrAliasInvalid):
			writeError(w, http.StatusBadRequest, "alias_invalid")
		case errors.Is(err, store.ErrPinInvalid):
			writeError(w, http.StatusBadRequest, "pin_invalid")
		default:
			slog.Error("save pin config", "pin", pin, "error", err)
			writeError(w, http.StatusInternalServerError, "internal")
		}
		return
	}
	writeData(w, http.StatusOK, s.gpioView(board.Pin{BCM: pin, Physical: mustPhysical(pin)}))
}

func (s *Server) handleSetLevel(w http.ResponseWriter, r *http.Request) {
	pin, ok := parsePin(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "pin_invalid")
		return
	}
	var req struct {
		Level *int `json:"level"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Level == nil || (*req.Level != 0 && *req.Level != 1) {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err := s.applyLevel(pin, *req.Level); err != nil {
		writeError(w, http.StatusInternalServerError, "gpio_unavailable")
		return
	}
	// Any manual switch cancels a pending temporary-on timer so it cannot
	// change a state the user set afterwards.
	if err := s.cfg.Store.DeleteTemporaryTask(pin); err != nil {
		slog.Warn("cancel temporary task", "pin", pin, "error", err)
	}
	writeData(w, http.StatusOK, s.gpioView(board.Pin{BCM: pin, Physical: mustPhysical(pin)}))
}

// applyLevel drives the physical pin and persists the resulting state.
func (s *Server) applyLevel(pin, level int) error {
	if err := s.cfg.GPIO.Set(pin, gpio.Level(level)); err != nil {
		slog.Error("set gpio level", "pin", pin, "level", level, "error", err)
		return err
	}
	if err := s.cfg.Store.SetLevel(pin, level); err != nil {
		slog.Error("save gpio level", "pin", pin, "error", err)
		return err
	}
	return nil
}

func (s *Server) handleTemporaryOn(w http.ResponseWriter, r *http.Request) {
	pin, ok := parsePin(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "pin_invalid")
		return
	}
	var req struct {
		Minutes *int `json:"minutes"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	minutes := 10
	if req.Minutes != nil {
		minutes = *req.Minutes
	}
	if minutes < 1 || minutes > 1440 {
		writeError(w, http.StatusBadRequest, "duration_invalid")
		return
	}
	previous, _ := s.cfg.Store.Pin(pin)
	level := 1
	if previous.Inverted {
		level = 0
	}
	if err := s.applyLevel(pin, level); err != nil {
		writeError(w, http.StatusInternalServerError, "gpio_unavailable")
		return
	}
	value, err := task.NewTemporary(pin, time.Now().Add(time.Duration(minutes)*time.Minute))
	if err != nil {
		slog.Error("create temporary task", "pin", pin, "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	if err := s.cfg.Store.ReplaceTemporaryTask(value); err != nil {
		slog.Error("save temporary task", "pin", pin, "error", err)
		// Roll back the pin so it is not left on without an auto-off timer.
		if rollbackErr := s.applyLevel(pin, previous.Level); rollbackErr != nil {
			slog.Error("roll back temporary switch", "pin", pin, "error", rollbackErr)
		}
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	writeData(w, http.StatusOK, s.gpioView(board.Pin{BCM: pin, Physical: mustPhysical(pin)}))
}

type taskView struct {
	ID        string     `json:"id"`
	Pin       int        `json:"pin"`
	Action    string     `json:"action"`
	Repeat    string     `json:"repeat"`
	At        *time.Time `json:"at,omitempty"`
	Time      string     `json:"time,omitempty"`
	Weekdays  []int      `json:"weekdays,omitempty"`
	Enabled   bool       `json:"enabled"`
	Temporary bool       `json:"temporary,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	LastRun   *time.Time `json:"last_run,omitempty"`
	Alias     string     `json:"alias"`
	NextRun   string     `json:"next_run,omitempty"`
}

func (s *Server) taskViews() []taskView {
	values := s.cfg.Store.Tasks()
	views := make([]taskView, 0, len(values))
	now := time.Now()
	for _, value := range values {
		views = append(views, s.taskView(value, now))
	}
	return views
}

func (s *Server) taskView(value task.Task, now time.Time) taskView {
	state, _ := s.cfg.Store.Pin(value.Pin)
	view := taskView{
		ID:        value.ID,
		Pin:       value.Pin,
		Action:    value.Action,
		Repeat:    value.Repeat,
		Time:      value.Time,
		Weekdays:  value.Weekdays,
		Enabled:   value.Enabled,
		Temporary: value.Temporary,
		CreatedAt: value.CreatedAt,
		LastRun:   value.LastRun,
		Alias:     state.Alias,
	}
	if !value.At.IsZero() {
		at := value.At
		view.At = &at
	}
	if next := value.NextRun(now); !next.IsZero() {
		view.NextRun = next.Format(time.RFC3339)
	}
	return view
}

func (s *Server) handleListTasks(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, s.taskViews())
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pin      int    `json:"pin"`
		Action   string `json:"action"`
		Repeat   string `json:"repeat"`
		At       string `json:"at,omitempty"`
		Time     string `json:"time,omitempty"`
		Weekdays []int  `json:"weekdays,omitempty"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	value, err := task.New(req.Pin, req.Action, req.Repeat, req.At, req.Time, req.Weekdays, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, "task_invalid")
		return
	}
	stored, err := s.cfg.Store.AddTask(value)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrPinInvalid):
			writeError(w, http.StatusBadRequest, "pin_invalid")
		default:
			slog.Error("save task", "error", err)
			writeError(w, http.StatusInternalServerError, "internal")
		}
		return
	}
	writeData(w, http.StatusOK, s.taskView(stored, time.Now()))
}

func (s *Server) handleSetTaskEnabled(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) || req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.cfg.Store.SetTaskEnabled(id, *req.Enabled); err != nil {
		if errors.Is(err, store.ErrTaskMissing) {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		slog.Error("set task enabled", "id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	for _, value := range s.cfg.Store.Tasks() {
		if value.ID == id {
			writeData(w, http.StatusOK, s.taskView(value, time.Now()))
			return
		}
	}
	writeError(w, http.StatusNotFound, "not_found")
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.cfg.Store.DeleteTask(id); err != nil {
		if errors.Is(err, store.ErrTaskMissing) {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		slog.Error("delete task", "id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	writeData(w, http.StatusOK, map[string]bool{"deleted": true})
}

type gpioView struct {
	Pin         int    `json:"pin"`
	PhysicalPin int    `json:"physical_pin"`
	Alias       string `json:"alias"`
	Level       int    `json:"level"`
	// Inverted is true when a low level means the device is on.
	Inverted bool `json:"inverted"`
	Managed  bool `json:"managed"`
	// TemporaryUntil is the RFC3339 time when an automatic off timer fires.
	TemporaryUntil string `json:"temporary_until,omitempty"`
}

func (s *Server) gpioView(pin board.Pin) gpioView {
	state, _ := s.cfg.Store.Pin(pin.BCM)
	level := state.Level
	managed := false
	if current, owned, err := s.cfg.GPIO.Get(pin.BCM); err == nil {
		managed = owned
		if owned {
			level = int(current)
		}
	} else {
		slog.Warn("read gpio level", "pin", pin.BCM, "error", err)
	}
	view := gpioView{
		Pin:         pin.BCM,
		PhysicalPin: pin.Physical,
		Alias:       state.Alias,
		Level:       level,
		Inverted:    state.Inverted,
		Managed:     managed,
	}
	if temporary, ok := s.cfg.Store.TemporaryTask(pin.BCM); ok {
		view.TemporaryUntil = temporary.At.Format(time.RFC3339)
	}
	return view
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		identity, ok := s.cfg.Sessions.LookupIdentity(cookie.Value)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		admin, ok := s.cfg.Store.Admin()
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		// SSO users already authenticated at the portal; they must not be
		// forced to change the panel's local emergency password.
		if admin.MustChangePassword && !identity.SSO {
			switch r.URL.Path {
			case "/api/password", "/api/me", "/api/logout":
			default:
				writeError(w, http.StatusForbidden, "password_change_required")
				return
			}
		}
		ctx := contextWithIdentity(r.Context(), identity)
		next(w, r.WithContext(ctx))
	}
}

// requireMCPToken protects the MCP endpoint with a dedicated bearer token so
// agents do not need an interactive browser session.
func (s *Server) requireMCPToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.MCPToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="pi-panel-mcp"`)
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		// The standalone SSE stream is long-lived; lift the server-wide write
		// deadline for it just like the dashboard stream does.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		next.ServeHTTP(w, r)
	})
}

func bearerToken(r *http.Request) (string, bool) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	return token, token != ""
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'")
		if isMutating(r) && strings.HasPrefix(r.URL.Path, "/api/") {
			if !sameOrigin(r) {
				writeError(w, http.StatusForbidden, "forbidden_origin")
				return
			}
			if r.Body != nil && r.Header.Get("Content-Type") != "" {
				mediaType := r.Header.Get("Content-Type")
				if i := strings.IndexByte(mediaType, ';'); i >= 0 {
					mediaType = mediaType[:i]
				}
				if strings.TrimSpace(strings.ToLower(mediaType)) != "application/json" {
					writeError(w, http.StatusUnsupportedMediaType, "invalid_request")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) staticHandler() http.Handler {
	if s.cfg.WebFS == nil {
		return http.NotFoundHandler()
	}
	webFS := s.cfg.WebFS
	index, indexErr := fs.ReadFile(webFS, "index.html")
	fileServer := http.FileServer(http.FS(webFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if info, err := fs.Stat(webFS, name); err == nil && !info.IsDir() {
			if name == "index.html" {
				w.Header().Set("Cache-Control", "no-cache")
				http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
				return
			}
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			cloned := r.Clone(r.Context())
			cloned.URL.Path = "/" + name
			fileServer.ServeHTTP(w, cloned)
			return
		}
		if indexErr != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, missingFrontendPage)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
	})
}

func writeData(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code},
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return false
	}
	return true
}

func parsePin(r *http.Request) (int, bool) {
	pin, err := strconv.Atoi(r.PathValue("pin"))
	if err != nil || !board.Valid(pin) {
		return 0, false
	}
	return pin, true
}

func mustPhysical(pin int) int {
	physical, _ := board.Physical(pin)
	return physical
}

func isMutating(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

const missingFrontendPage = `<!doctype html><meta charset="utf-8"><title>pi-panel</title>
<p>前端资源未构建。请先在仓库根目录运行 <code>make build-web</code> 再编译，或使用带内嵌前端的发布二进制。</p>`
