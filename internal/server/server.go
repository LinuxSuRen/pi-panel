// Package server exposes the HTTP API and the embedded management UI.
package server

import (
	"bytes"
	"encoding/json"
	"errors"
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
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/board"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/store"
)

const (
	sessionCookie = "pi_panel_session"
	// SessionTTL is how long a browser login stays valid.
	SessionTTL = 7 * 24 * time.Hour
)

// Config wires the server to its dependencies.
type Config struct {
	Store        *store.Store
	GPIO         gpio.Controller
	Sessions     *auth.Sessions
	WebFS        fs.FS
	PasswordFile string
	Version      string
	Commit       string
	Date         string
	Hostname     string
	Model        string
	StartedAt    time.Time
}

// Server serves the panel API and UI.
type Server struct {
	cfg       Config
	mux       *http.ServeMux
	limiter   *loginLimiter
	dummyHash string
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
	s := &Server{
		cfg:     cfg,
		mux:     http.NewServeMux(),
		limiter: newLoginLimiter(),
	}
	// Used to keep the failed-login path as expensive as the successful one
	// even when the username does not exist.
	if hash, err := auth.HashPassword("pi-panel-dummy-password"); err == nil {
		s.dummyHash = hash
	}
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/logout", s.requireAuth(s.handleLogout))
	s.mux.HandleFunc("GET /api/me", s.requireAuth(s.handleMe))
	s.mux.HandleFunc("PUT /api/password", s.requireAuth(s.handleChangePassword))
	s.mux.HandleFunc("GET /api/system", s.requireAuth(s.handleSystem))
	s.mux.HandleFunc("GET /api/gpios", s.requireAuth(s.handleListGPIO))
	s.mux.HandleFunc("PUT /api/gpios/{pin}", s.requireAuth(s.handleSetAlias))
	s.mux.HandleFunc("PUT /api/gpios/{pin}/level", s.requireAuth(s.handleSetLevel))
	s.mux.Handle("/", s.staticHandler())
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.securityHeaders(s.mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, map[string]string{"status": "ok"})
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
	writeData(w, http.StatusOK, map[string]any{
		"username":             admin.Username,
		"must_change_password": admin.MustChangePassword,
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

func (s *Server) handleSystem(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, map[string]any{
		"hostname":   s.cfg.Hostname,
		"model":      s.cfg.Model,
		"backend":    s.cfg.GPIO.Name(),
		"version":    s.cfg.Version,
		"commit":     s.cfg.Commit,
		"build_date": s.cfg.Date,
		"started_at": s.cfg.StartedAt.Format(time.RFC3339),
	})
}

func (s *Server) handleListGPIO(w http.ResponseWriter, _ *http.Request) {
	pins := board.Pins()
	views := make([]gpioView, 0, len(pins))
	for _, pin := range pins {
		views = append(views, s.gpioView(pin))
	}
	writeData(w, http.StatusOK, views)
}

func (s *Server) handleSetAlias(w http.ResponseWriter, r *http.Request) {
	pin, ok := parsePin(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "pin_invalid")
		return
	}
	var req struct {
		Alias *string `json:"alias"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Alias == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err := s.cfg.Store.SetAlias(pin, *req.Alias); err != nil {
		switch {
		case errors.Is(err, store.ErrAliasConflict):
			writeError(w, http.StatusConflict, "alias_conflict")
		case errors.Is(err, store.ErrAliasInvalid):
			writeError(w, http.StatusBadRequest, "alias_invalid")
		case errors.Is(err, store.ErrPinInvalid):
			writeError(w, http.StatusBadRequest, "pin_invalid")
		default:
			slog.Error("save alias", "pin", pin, "error", err)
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
	if err := s.cfg.GPIO.Set(pin, gpio.Level(*req.Level)); err != nil {
		slog.Error("set gpio level", "pin", pin, "level", *req.Level, "error", err)
		writeError(w, http.StatusInternalServerError, "gpio_unavailable")
		return
	}
	if err := s.cfg.Store.SetLevel(pin, *req.Level); err != nil {
		slog.Error("save gpio level", "pin", pin, "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	writeData(w, http.StatusOK, s.gpioView(board.Pin{BCM: pin, Physical: mustPhysical(pin)}))
}

type gpioView struct {
	Pin         int    `json:"pin"`
	PhysicalPin int    `json:"physical_pin"`
	Alias       string `json:"alias"`
	Level       int    `json:"level"`
	Managed     bool   `json:"managed"`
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
	return gpioView{
		Pin:         pin.BCM,
		PhysicalPin: pin.Physical,
		Alias:       state.Alias,
		Level:       level,
		Managed:     managed,
	}
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		username, ok := s.cfg.Sessions.Lookup(cookie.Value)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		admin, ok := s.cfg.Store.Admin()
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if admin.MustChangePassword {
			switch r.URL.Path {
			case "/api/password", "/api/me", "/api/logout":
			default:
				writeError(w, http.StatusForbidden, "password_change_required")
				return
			}
		}
		ctx := contextWithUser(r.Context(), username)
		next(w, r.WithContext(ctx))
	}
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
