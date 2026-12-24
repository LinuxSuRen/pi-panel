package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/LinuxSuRen/pi-panel/internal/mcpserver"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/xiaomi"
)

const (
	// xiaomiLoginTTL bounds how long an unfinished QR login stays in memory.
	xiaomiLoginTTL = 10 * time.Minute
	// xiaomiQRDataPrefix is the data URI used to render the PNG in the browser.
	xiaomiQRDataPrefix = "data:image/png;base64,"
	// xiaomiLoginFailedMessage is the only error text shown to the browser. It
	// deliberately omits cloud URLs, tokens and low-level causes.
	xiaomiLoginFailedMessage = "登录失败，请重新生成二维码后再试"
	// defaultMeshUnicast is the panel node address used when none is given.
	defaultMeshUnicast = uint16(0x0100)
	// meshStateEnv is read by the BlueZ client to reuse a mesh node token.
	meshStateEnv = "PI_PANEL_MESH_STATE"
	// meshUnicastEnv provides the panel node address when no flag is given.
	meshUnicastEnv = "PI_PANEL_MESH_UNICAST"
)

var (
	// errXiaomiNotLoggedIn means no Mesh keys have been extracted yet.
	errXiaomiNotLoggedIn = errors.New("小米账号未登录")
	// errXiaomiUnicastMissing means the device has no Mesh address.
	errXiaomiUnicastMissing = errors.New("设备缺少蓝牙 Mesh 地址")
	// errMeshUnavailable means the local BlueZ Mesh node could not be opened or
	// the extracted network could not be imported.
	errMeshUnavailable = errors.New("蓝牙 Mesh 不可用")
	// errMeshMockBackend is returned when the panel runs with
	// --mesh-backend mock.
	errMeshMockBackend = errors.New("蓝牙 Mesh 后端被设为 mock")
	// errMeshControlFailed means the on/off PDU could not be sent.
	errMeshControlFailed = errors.New("蓝牙 Mesh 控制失败")
)

// XiaomiAuth starts Mi Home QR login sessions.
type XiaomiAuth interface {
	Start(ctx context.Context) (XiaomiLogin, error)
}

// XiaomiLogin is one in-flight QR login. Poll must be called from one
// goroutine at a time; the server serialises calls per session.
type XiaomiLogin interface {
	Image() []byte
	ExpiresAt() time.Time
	Poll(ctx context.Context) (xiaomi.PollResult, error)
}

// MeshController drives devices on one Bluetooth Mesh network.
type MeshController interface {
	ImportNetwork(netKey, appKey []byte, ivIndex uint32, unicast uint16) error
	SetOnOff(dst uint16, on bool) error
	// RequestStatus asks one device for its current Generic OnOff state.
	RequestStatus(dst uint16) error
	// OnStatus registers the callback that receives device state reports
	// (Generic OnOff Status) from the mesh daemon.
	OnStatus(func(unicast uint16, on bool))
	Close() error
}

var (
	// xiaomiMeshConfirmTimeout 是等待设备回报 OnOff Status 的上限。Mesh 往返通常
	// 在 1 秒内完成，这里留出中继与重传的余量。
	xiaomiMeshConfirmTimeout = 3 * time.Second
	// xiaomiMeshRefreshWindow 是一次手工刷新最多等待设备回报的时长。
	xiaomiMeshRefreshWindow = 4 * time.Second
)

// XiaomiGATT 通过 MIoT BLE v2 直连（FE95 服务 + 安全芯片登录）控制一台设备。
// 这条路径不需要 Mesh 网络密钥，也不需要网关，是插座类设备的首选通道。
type XiaomiGATT interface {
	SetPower(ctx context.Context, mac string, ltmk []byte, siid, piid int, on bool) error
}

// openXiaomiGATT 是变量，测试可替换为假实现；默认使用独立的 hci0 适配器。
var openXiaomiGATT = func() (XiaomiGATT, error) { return xiaomi.OpenGATTMesh() }

const (
	// xiaomiGATTSwitchSIID / PIID 是米家 Switch 服务的开关属性（云 model 中
	// 插座与灯类设备普遍使用 siid=2, piid=1，类型 bool）。
	xiaomiGATTSwitchSIID = 2
	xiaomiGATTSwitchPIID = 1
)

// xiaomiCloudAuth adapts the Mi Home cloud client to XiaomiAuth.
type xiaomiCloudAuth struct {
	client *xiaomi.CloudClient
}

func (a xiaomiCloudAuth) Start(ctx context.Context) (XiaomiLogin, error) {
	session, err := a.client.StartQR(ctx)
	if err != nil {
		return nil, err
	}
	return xiaomiCloudLogin{session: session}, nil
}

// xiaomiCloudLogin adapts one QRSession to XiaomiLogin.
type xiaomiCloudLogin struct {
	session *xiaomi.QRSession
}

func (l xiaomiCloudLogin) Image() []byte        { return l.session.QRImage }
func (l xiaomiCloudLogin) ExpiresAt() time.Time { return l.session.ExpiresAt }
func (l xiaomiCloudLogin) Poll(ctx context.Context) (xiaomi.PollResult, error) {
	return l.session.Poll(ctx)
}

// xiaomiLoginSession is one in-memory QR login.
type xiaomiLoginSession struct {
	login     XiaomiLogin
	createdAt time.Time
	mu        sync.Mutex
}

func (s *xiaomiLoginSession) poll(ctx context.Context) (xiaomi.PollResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.login.Poll(ctx)
}

// defaultMeshOpener returns the lazy BlueZ Mesh factory used in production.
//
// The GPIO backend must not decide this: a developer machine without a GPIO
// chip still runs the real bluetooth-mesh daemon, and only --mesh-backend mock
// opts out of D-Bus (tests, CI, demos).
func defaultMeshOpener(cfg Config) func() (MeshController, error) {
	if cfg.MeshBackend == "mock" {
		return func() (MeshController, error) { return nil, errMeshMockBackend }
	}
	return func() (MeshController, error) {
		// The BlueZ client reads its optional state file from the environment;
		// exporting it here keeps the startup flag as the single source of truth.
		if path := strings.TrimSpace(cfg.MeshStatePath); path != "" {
			if err := os.Setenv(meshStateEnv, path); err != nil {
				return nil, fmt.Errorf("设置 Mesh 状态文件失败: %w", err)
			}
		}
		return xiaomi.OpenBlueZMesh()
	}
}

// meshUnicastFromEnv reads PI_PANEL_MESH_UNICAST, falling back to 0x0100.
func meshUnicastFromEnv() uint16 {
	raw := strings.TrimSpace(os.Getenv(meshUnicastEnv))
	if raw == "" {
		return defaultMeshUnicast
	}
	value, err := strconv.ParseUint(raw, 0, 16)
	if err != nil || value == 0 || value > 0x7fff {
		slog.Warn("忽略无效的蓝牙 Mesh 主地址环境变量", "name", meshUnicastEnv, "value", raw)
		return defaultMeshUnicast
	}
	return uint16(value)
}

// handleXiaomiLoginStart creates a QR login session and returns its PNG.
func (s *Server) handleXiaomiLoginStart(w http.ResponseWriter, r *http.Request) {
	s.cleanupXiaomiLogins()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	login, err := s.cfg.XiaomiAuth.Start(ctx)
	if err != nil {
		slog.Warn("[xiaomi][登录] 生成扫码会话失败", "error", err)
		writeError(w, http.StatusBadGateway, "xiaomi_cloud_error")
		return
	}
	if login == nil {
		slog.Error("[xiaomi][登录] 云端返回了空登录会话")
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	now := time.Now()
	expiresAt := now.Add(xiaomiLoginTTL)
	if deadline := login.ExpiresAt(); !deadline.IsZero() && deadline.Before(expiresAt) {
		expiresAt = deadline
	}
	id, err := newXiaomiLoginID()
	if err != nil {
		slog.Error("[xiaomi][登录] 生成会话 ID 失败", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	session := &xiaomiLoginSession{login: login, createdAt: now}
	s.xiaomiMu.Lock()
	if s.xiaomiLogins == nil {
		s.xiaomiLogins = make(map[string]*xiaomiLoginSession)
	}
	s.xiaomiLogins[id] = session
	s.xiaomiMu.Unlock()

	writeData(w, http.StatusOK, map[string]any{
		"session_id":  id,
		"qr_data_uri": xiaomiQRDataURI(login.Image()),
		"expires_at":  expiresAt.UTC().Format(time.RFC3339),
	})
}

// handleXiaomiLoginPoll advances one QR login and persists confirmed keys.
func (s *Server) handleXiaomiLoginPoll(w http.ResponseWriter, r *http.Request) {
	s.cleanupXiaomiLogins()
	id := r.PathValue("id")
	session, ok := s.xiaomiLogin(id)
	if !ok {
		writeError(w, http.StatusNotFound, "xiaomi_login_not_found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	result, err := session.poll(ctx)
	if err != nil && result.State == xiaomi.PollError {
		slog.Warn("[xiaomi][登录] 轮询扫码状态失败", "error", err)
	}
	switch result.State {
	case xiaomi.PollWaiting:
		writeData(w, http.StatusOK, map[string]any{"state": "waiting"})
	case xiaomi.PollExpired:
		s.deleteXiaomiLogin(id)
		writeData(w, http.StatusOK, map[string]any{"state": "expired"})
	case xiaomi.PollConfirmed:
		if result.Keys == nil {
			slog.Error("[xiaomi][登录] 扫码确认但未返回 Mesh 密钥")
			writeData(w, http.StatusOK, map[string]any{"state": "error", "error": xiaomiLoginFailedMessage})
			return
		}
		devices, saveErr := s.saveXiaomiLogin(*result.Keys)
		if saveErr != nil {
			slog.Error("[xiaomi][登录] 保存 Mesh 密钥失败", "error", saveErr)
			writeError(w, http.StatusInternalServerError, "internal")
			return
		}
		s.deleteXiaomiLogin(id)
		writeData(w, http.StatusOK, map[string]any{"state": "done", "devices": publicXiaomiDevices(devices)})
	default: // xiaomi.PollError
		writeData(w, http.StatusOK, map[string]any{"state": "error", "error": xiaomiLoginFailedMessage})
	}
}

// handleXiaomiDevices lists the stored Mi Home devices.
func (s *Server) handleXiaomiDevices(w http.ResponseWriter, _ *http.Request) {
	state := s.cfg.Store.Xiaomi()
	devices := state.Devices
	if devices == nil {
		devices = []store.XiaomiDevice{}
	}
	writeData(w, http.StatusOK, publicXiaomiDevices(devices))
}

// handleXiaomiStatus summarises the login and Mesh readiness.
func (s *Server) handleXiaomiStatus(w http.ResponseWriter, _ *http.Request) {
	state := s.cfg.Store.Xiaomi()
	s.xiaomiMeshMu.Lock()
	ready := s.xiaomiMeshReady
	s.xiaomiMeshMu.Unlock()
	writeData(w, http.StatusOK, map[string]any{
		"keys_imported": state.Keys != nil && state.Keys.Imported,
		"mesh_ready":    ready,
		"devices_count": len(state.Devices),
	})
}

// handleXiaomiPower switches one Mesh device on or off.
func (s *Server) handleXiaomiPower(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Power *bool `json:"power"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Power == nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	state := s.cfg.Store.Xiaomi()
	if state.Keys == nil {
		writeError(w, http.StatusConflict, "xiaomi_not_logged_in")
		return
	}
	var device *store.XiaomiDevice
	for i := range state.Devices {
		if state.Devices[i].DID == r.PathValue("id") {
			device = &state.Devices[i]
			break
		}
	}
	if device == nil {
		writeXiaomiError(w, store.ErrXiaomiMissing)
		return
	}
	power := *req.Power
	ctx := r.Context()

	confirmed, err := s.controlXiaomiDevice(ctx, device, power)
	if err != nil {
		writeXiaomiError(w, err)
		return
	}

	updated, ok := s.xiaomiDevice(device.DID)
	if !ok {
		writeXiaomiError(w, store.ErrXiaomiMissing)
		return
	}
	reported := power
	if updated.On != nil {
		reported = *updated.On
	}
	writeData(w, http.StatusOK, map[string]any{
		"device":    publicXiaomiDevice(updated),
		"power":     reported,
		"confirmed": confirmed,
	})
}

// controlXiaomiDevice applies a power state and reports whether the device
// confirmed it.
//
// GATT direct connections read the attribute back, so they are always
// confirmed. Mesh is acknowledged at the access layer: the device answers with
// a Generic OnOff Status, and only that report is treated as truth. When the
// device stays silent the command is still considered delivered (the panel
// keeps working with devices that are slow to report), but the caller gets
// confirmed=false and the stored state is the requested one instead of a
// device report.
func (s *Server) controlXiaomiDevice(ctx context.Context, device *store.XiaomiDevice, power bool) (bool, error) {
	var gattErr error
	if shouldUseXiaomiGATT(device) && s.cfg.GPIO.Name() != "mock" {
		if err := s.setXiaomiPowerViaGATT(ctx, device, power); err != nil {
			gattErr = err
			slog.Warn("[xiaomi][控制] GATT 直连失败，回退蓝牙 Mesh", "device", device.DID, "error", err)
		} else {
			return true, s.saveXiaomiPower(device.DID, power)
		}
	}
	if !device.HasUnicast || device.Unicast == 0 {
		return false, errXiaomiUnicastMissing
	}
	if err := s.ensureXiaomiMesh(); err != nil {
		return false, err
	}
	mesh := s.xiaomiMeshInstance()
	if mesh == nil {
		return false, errMeshUnavailable
	}
	wait := s.expectXiaomiStatus(device.Unicast)
	defer s.forgetXiaomiStatus(device.Unicast)
	if err := mesh.SetOnOff(device.Unicast, power); err != nil {
		slog.Warn("[xiaomi][控制] 发送开关指令失败", "device", device.DID, "unicast", device.Unicast, "error", err)
		if gattErr != nil {
			err = errors.Join(err, gattErr)
		}
		return false, fmt.Errorf("%w: %v", errMeshControlFailed, err)
	}
	select {
	case <-wait:
		// 设备回报已由 onXiaomiMeshStatus 写进存储，直接返回真实状态。
		return true, nil
	case <-time.After(xiaomiMeshConfirmTimeout):
		slog.Warn("[xiaomi][控制] 设备未回报开关状态，按请求值保存", "device", device.DID, "unicast", device.Unicast)
		return false, s.saveXiaomiPower(device.DID, power)
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (s *Server) saveXiaomiPower(did string, on bool) error {
	if _, err := s.cfg.Store.SetXiaomiDevicePower(did, on); err != nil {
		slog.Error("[xiaomi][控制] 保存设备状态失败", "device", did, "error", err)
		return errors.New("保存设备状态失败")
	}
	return nil
}

func (s *Server) xiaomiDevice(did string) (store.XiaomiDevice, bool) {
	for _, device := range s.cfg.Store.Xiaomi().Devices {
		if device.DID == did {
			return device, true
		}
	}
	return store.XiaomiDevice{}, false
}

func (s *Server) expectXiaomiStatus(unicast uint16) <-chan bool {
	channel := make(chan bool, 1)
	s.xiaomiStatusMu.Lock()
	if s.xiaomiStatusWaiters == nil {
		s.xiaomiStatusWaiters = make(map[uint16]chan bool)
	}
	s.xiaomiStatusWaiters[unicast] = channel
	s.xiaomiStatusMu.Unlock()
	return channel
}

func (s *Server) forgetXiaomiStatus(unicast uint16) {
	s.xiaomiStatusMu.Lock()
	delete(s.xiaomiStatusWaiters, unicast)
	s.xiaomiStatusMu.Unlock()
}

// onXiaomiMeshStatus persists every device report and wakes the control request
// that is waiting for it.
func (s *Server) onXiaomiMeshStatus(unicast uint16, on bool) {
	s.xiaomiStatusMu.Lock()
	if channel, ok := s.xiaomiStatusWaiters[unicast]; ok {
		select {
		case channel <- on:
		default:
		}
	}
	if s.xiaomiRefreshSeen != nil {
		s.xiaomiRefreshSeen[unicast] = true
	}
	s.xiaomiStatusMu.Unlock()

	device, ok := s.xiaomiDeviceByUnicast(unicast)
	if !ok {
		return
	}
	if _, err := s.cfg.Store.SetXiaomiDevicePower(device.DID, on); err != nil {
		slog.Warn("[xiaomi][Mesh] 保存设备回报状态失败", "device", device.DID, "error", err)
		return
	}
	slog.Debug("[xiaomi][Mesh] 收到设备状态回报", "device", device.DID, "unicast", unicast, "on", on)
}

func (s *Server) xiaomiDeviceByUnicast(unicast uint16) (store.XiaomiDevice, bool) {
	for _, device := range s.cfg.Store.Xiaomi().Devices {
		if device.HasUnicast && device.Unicast == unicast {
			return device, true
		}
	}
	return store.XiaomiDevice{}, false
}

// handleXiaomiRefresh asks every controllable device for its current state.
// Reports arrive asynchronously; the handler waits a bounded window and then
// returns what was confirmed plus the devices that stayed silent.
func (s *Server) handleXiaomiRefresh(w http.ResponseWriter, r *http.Request) {
	state := s.cfg.Store.Xiaomi()
	if state.Keys == nil {
		writeError(w, http.StatusConflict, "xiaomi_not_logged_in")
		return
	}
	if err := s.ensureXiaomiMesh(); err != nil {
		writeXiaomiError(w, err)
		return
	}
	mesh := s.xiaomiMeshInstance()
	if mesh == nil {
		writeError(w, http.StatusServiceUnavailable, "mesh_unavailable")
		return
	}

	deviceList := make([]store.XiaomiDevice, 0, len(state.Devices))
	for _, device := range state.Devices {
		if device.HasUnicast && device.Unicast != 0 {
			deviceList = append(deviceList, device)
		}
	}
	if len(deviceList) == 0 {
		writeData(w, http.StatusOK, map[string]any{"devices": publicXiaomiDevices(state.Devices), "unanswered": []string{}})
		return
	}

	s.xiaomiStatusMu.Lock()
	s.xiaomiRefreshSeen = make(map[uint16]bool)
	s.xiaomiStatusMu.Unlock()
	defer func() {
		s.xiaomiStatusMu.Lock()
		s.xiaomiRefreshSeen = nil
		s.xiaomiStatusMu.Unlock()
	}()

	for _, device := range deviceList {
		if err := mesh.RequestStatus(device.Unicast); err != nil {
			slog.Warn("[xiaomi][Mesh] 查询设备状态失败", "device", device.DID, "unicast", device.Unicast, "error", err)
		}
	}

	deadline := time.Now().Add(xiaomiMeshRefreshWindow)
	for time.Now().Before(deadline) {
		s.xiaomiStatusMu.Lock()
		seen := len(s.xiaomiRefreshSeen)
		s.xiaomiStatusMu.Unlock()
		if seen >= len(deviceList) {
			break
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}

	s.xiaomiStatusMu.Lock()
	unanswered := make([]string, 0, len(deviceList))
	for _, device := range deviceList {
		if !s.xiaomiRefreshSeen[device.Unicast] {
			unanswered = append(unanswered, device.DID)
		}
	}
	s.xiaomiStatusMu.Unlock()

	writeData(w, http.StatusOK, map[string]any{
		"devices":    publicXiaomiDevices(s.cfg.Store.Xiaomi().Devices),
		"unanswered": unanswered,
	})
}

// shouldUseXiaomiGATT 判断设备是否应优先尝试 GATT 直连：只有插座类设备
// （云 model 含 .plug.）且云端下发了 gatt_ltmk 时才走这条路径。
func shouldUseXiaomiGATT(device *store.XiaomiDevice) bool {
	return device != nil &&
		strings.Contains(strings.ToLower(device.Model), ".plug.") &&
		strings.TrimSpace(device.GattLTMK) != ""
}

// setXiaomiPowerViaGATT 用 gatt_ltmk 建立一次直连会话并回读确认。
// 密钥只在本函数内解码，任何错误信息与日志都不包含密钥内容。
func (s *Server) setXiaomiPowerViaGATT(ctx context.Context, device *store.XiaomiDevice, on bool) error {
	ltmk, err := decodeGATTLTMK(device.GattLTMK)
	if err != nil {
		return err
	}
	if strings.TrimSpace(device.MAC) == "" {
		return errors.New("设备缺少蓝牙地址")
	}
	client, err := openXiaomiGATT()
	if err != nil {
		return err
	}
	if client == nil {
		return errors.New("GATT 直连客户端不可用")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return client.SetPower(ctx, device.MAC, ltmk, xiaomiGATTSwitchSIID, xiaomiGATTSwitchPIID, on)
}

// decodeGATTLTMK 解码云端 gatt_ltmk。米家返回 64 位十六进制；兼容 base64。
func decodeGATTLTMK(value string) ([]byte, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return nil, errors.New("设备缺少 gatt_ltmk")
	}
	if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	return nil, errors.New("gatt_ltmk 格式无效")
}

// publicXiaomiDevice 去掉只能留在服务端的直连密钥，避免它们随 API 响应
// 进入浏览器、日志或前端状态。GattLTMK/DeviceKey 从不下发。
func publicXiaomiDevice(device store.XiaomiDevice) store.XiaomiDevice {
	device.GattLTMK = ""
	device.DeviceKey = ""
	return device
}

func publicXiaomiDevices(devices []store.XiaomiDevice) []store.XiaomiDevice {
	out := make([]store.XiaomiDevice, 0, len(devices))
	for _, device := range devices {
		out = append(out, publicXiaomiDevice(device))
	}
	return out
}

// saveXiaomiLogin converts the cloud result into the persisted shape.
func (s *Server) saveXiaomiLogin(keys xiaomi.MeshKeys) ([]store.XiaomiDevice, error) {
	previous := s.cfg.Store.Xiaomi()
	devices := make([]store.XiaomiDevice, 0, len(keys.Devices))
	for _, device := range keys.Devices {
		devices = append(devices, store.XiaomiDevice{
			DID:        device.DID,
			Name:       device.Name,
			Model:      device.Model,
			MAC:        device.MAC,
			Room:       device.Room,
			Unicast:    device.Unicast,
			HasUnicast: device.HasUnicast,
			GattLTMK:   device.GattLTMK,
			DeviceKey:  device.DeviceKey,
		})
	}
	stored, err := s.cfg.Store.SaveXiaomiLogin(store.XiaomiKeys{
		NetKey:  keys.NetKey,
		AppKey:  keys.AppKey,
		IVIndex: keys.IVIndex,
	}, devices)
	if err != nil {
		return nil, err
	}
	if meshKeysChanged(previous.Keys, keys) {
		// A different account cannot reuse the node imported for the old
		// network; drop it so the next control re-imports the new keys.
		s.resetXiaomiMesh()
	}
	return stored, nil
}

func meshKeysChanged(previous *store.XiaomiKeys, next xiaomi.MeshKeys) bool {
	if previous == nil {
		return false
	}
	return !strings.EqualFold(previous.NetKey, next.NetKey) ||
		!strings.EqualFold(previous.AppKey, next.AppKey) ||
		previous.IVIndex != next.IVIndex
}

// resetXiaomiMesh closes the current BlueZ node so new keys can be imported.
func (s *Server) resetXiaomiMesh() {
	s.xiaomiMeshMu.Lock()
	mesh := s.xiaomiMesh
	s.xiaomiMesh = nil
	s.xiaomiMeshReady = false
	s.xiaomiMeshMu.Unlock()
	if mesh == nil {
		return
	}
	if err := mesh.Close(); err != nil {
		slog.Warn("[xiaomi][Mesh] 重置 Mesh 连接失败", "error", err)
	}
}

// ensureXiaomiMesh lazily opens the BlueZ node and imports the Mesh network.
func (s *Server) ensureXiaomiMesh() error {
	s.xiaomiMeshMu.Lock()
	defer s.xiaomiMeshMu.Unlock()
	if s.xiaomiMesh != nil && s.xiaomiMeshReady {
		return nil
	}
	state := s.cfg.Store.Xiaomi()
	if state.Keys == nil {
		return errXiaomiNotLoggedIn
	}
	netKey, err := decodeMeshKey(state.Keys.NetKey)
	if err != nil {
		slog.Warn("[xiaomi][Mesh] 网络密钥格式无效", "error", err)
		return fmt.Errorf("%w: 网络密钥格式无效", errMeshUnavailable)
	}
	appKey, err := decodeMeshKey(state.Keys.AppKey)
	if err != nil {
		slog.Warn("[xiaomi][Mesh] 应用密钥格式无效", "error", err)
		return fmt.Errorf("%w: 应用密钥格式无效", errMeshUnavailable)
	}
	if s.xiaomiMesh == nil {
		mesh, openErr := s.cfg.XiaomiMesh()
		if openErr != nil {
			slog.Warn("[xiaomi][Mesh] 打开 BlueZ Mesh 失败", "error", openErr)
			return fmt.Errorf("%w: %v", errMeshUnavailable, openErr)
		}
		s.xiaomiMesh = mesh
	}
	if mesh := s.xiaomiMesh; mesh != nil {
		mesh.OnStatus(s.onXiaomiMeshStatus)
	}
	if err := s.xiaomiMesh.ImportNetwork(netKey, appKey, uint32(state.Keys.IVIndex), s.cfg.MeshUnicast); err != nil {
		slog.Warn("[xiaomi][Mesh] 导入 Mesh 网络失败", "unicast", s.cfg.MeshUnicast, "error", err)
		return fmt.Errorf("%w: %v", errMeshUnavailable, err)
	}
	s.xiaomiMeshReady = true
	if err := s.cfg.Store.SetXiaomiKeysImported(true); err != nil {
		slog.Warn("[xiaomi][Mesh] 保存密钥导入状态失败", "error", err)
	}
	return nil
}

func (s *Server) xiaomiMeshInstance() MeshController {
	s.xiaomiMeshMu.Lock()
	defer s.xiaomiMeshMu.Unlock()
	return s.xiaomiMesh
}

// Close releases the long-lived BlueZ Mesh connection.
func (s *Server) Close() error {
	s.xiaomiMeshMu.Lock()
	mesh := s.xiaomiMesh
	s.xiaomiMesh = nil
	s.xiaomiMeshReady = false
	s.xiaomiMeshMu.Unlock()
	if mesh == nil {
		return nil
	}
	return mesh.Close()
}

func (s *Server) cleanupXiaomiLogins() {
	now := time.Now()
	s.xiaomiMu.Lock()
	defer s.xiaomiMu.Unlock()
	for id, session := range s.xiaomiLogins {
		if now.Sub(session.createdAt) > xiaomiLoginTTL {
			delete(s.xiaomiLogins, id)
		}
	}
}

func (s *Server) xiaomiLogin(id string) (*xiaomiLoginSession, bool) {
	if id == "" {
		return nil, false
	}
	s.xiaomiMu.Lock()
	defer s.xiaomiMu.Unlock()
	session, ok := s.xiaomiLogins[id]
	if !ok {
		return nil, false
	}
	if time.Since(session.createdAt) > xiaomiLoginTTL {
		delete(s.xiaomiLogins, id)
		return nil, false
	}
	return session, true
}

func (s *Server) deleteXiaomiLogin(id string) {
	s.xiaomiMu.Lock()
	defer s.xiaomiMu.Unlock()
	delete(s.xiaomiLogins, id)
}

func newXiaomiLoginID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func xiaomiQRDataURI(image []byte) string {
	if len(image) == 0 {
		return ""
	}
	return xiaomiQRDataPrefix + base64.StdEncoding.EncodeToString(image)
}

func decodeMeshKey(value string) ([]byte, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, err
	}
	if len(raw) != 16 {
		return nil, errors.New("密钥长度必须为 16 字节")
	}
	return raw, nil
}

func writeXiaomiError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrXiaomiMissing):
		writeError(w, http.StatusNotFound, "xiaomi_not_found")
	case errors.Is(err, errXiaomiNotLoggedIn):
		writeError(w, http.StatusConflict, "xiaomi_not_logged_in")
	case errors.Is(err, errXiaomiUnicastMissing):
		writeError(w, http.StatusBadRequest, "xiaomi_unicast_missing")
	case errors.Is(err, errMeshMockBackend), errors.Is(err, errMeshUnavailable):
		writeError(w, http.StatusServiceUnavailable, "mesh_unavailable")
	case errors.Is(err, errMeshControlFailed):
		writeError(w, http.StatusBadGateway, "mesh_control_failed")
	default:
		slog.Error("[xiaomi][控制] 操作失败", "error", err)
		writeError(w, http.StatusBadGateway, "xiaomi_failed")
	}
}

// xiaomiSwitches exposes Mi Home BLE Mesh switches to the MCP layer.
func (s *Server) xiaomiSwitches() []mcpserver.XiaomiSwitch {
	state := s.cfg.Store.Xiaomi()
	out := make([]mcpserver.XiaomiSwitch, 0, len(state.Devices))
	for _, device := range state.Devices {
		out = append(out, mcpserver.XiaomiSwitch{
			ID:           device.DID,
			Name:         device.Name,
			Model:        device.Model,
			MAC:          device.MAC,
			On:           device.On,
			Controllable: device.HasUnicast && device.Unicast != 0,
		})
	}
	return out
}

// readXiaomiSwitch returns the last known state of a Mi Home switch.
func (s *Server) readXiaomiSwitch(did string) (bool, error) {
	state := s.cfg.Store.Xiaomi()
	for _, device := range state.Devices {
		if device.DID == did {
			if device.On == nil {
				return false, errors.New("小米设备状态未知，请先在面板控制一次")
			}
			return *device.On, nil
		}
	}
	return false, store.ErrXiaomiMissing
}

// controlXiaomiSwitch sends an OnOff command through the BlueZ Mesh network.
func (s *Server) controlXiaomiSwitch(did string, on bool) (bool, error) {
	state := s.cfg.Store.Xiaomi()
	if state.Keys == nil {
		return false, errXiaomiNotLoggedIn
	}
	var device *store.XiaomiDevice
	for i := range state.Devices {
		if state.Devices[i].DID == did {
			device = &state.Devices[i]
			break
		}
	}
	if device == nil {
		return false, store.ErrXiaomiMissing
	}
	if !device.HasUnicast || device.Unicast == 0 {
		return false, errXiaomiUnicastMissing
	}
	if _, err := s.controlXiaomiDevice(context.Background(), device, on); err != nil {
		return false, err
	}
	if updated, ok := s.xiaomiDevice(device.DID); ok && updated.On != nil {
		return *updated.On, nil
	}
	return on, nil
}
