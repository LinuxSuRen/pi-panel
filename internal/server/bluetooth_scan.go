package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
)

// bluetoothScanHeartbeatGrace is how long a background scan session survives
// without a heartbeat. The page sends a heartbeat every 3 seconds; a few
// missed beats must not stop the scan, but a closed page must.
var bluetoothScanHeartbeatGrace = 8 * time.Second

// bluetoothScanCyclePause rests between two discovery cycles so the radio
// and the event stream get a predictable rhythm. A failed cycle backs off
// longer before retrying; the session still ends with the heartbeat timeout.
const (
	bluetoothScanCyclePause = 500 * time.Millisecond
	bluetoothScanErrorPause = 5 * time.Second
)

const bluetoothScanSubscriberBuffer = 64

// scanEvent is one SSE message pushed to a scan stream subscriber.
type scanEvent struct {
	name string
	data any
}

// bluetoothScanSession is the in-memory state of one background scan: the
// cached candidates in arrival order, the heartbeat deadline and the
// subscribers of the event stream. It stays readable after the session stops.
type bluetoothScanSession struct {
	mu       sync.Mutex
	devices  map[string]bluetooth.Candidate
	order    []string
	active   bool
	scanning bool
	lastBeat time.Time
	subs     map[chan scanEvent]struct{}
	cancel   context.CancelFunc
	reason   string
}

func newBluetoothScanSession() *bluetoothScanSession {
	return &bluetoothScanSession{
		devices: make(map[string]bluetooth.Candidate),
		subs:    make(map[chan scanEvent]struct{}),
	}
}

func (session *bluetoothScanSession) beat() {
	session.mu.Lock()
	session.lastBeat = time.Now()
	session.mu.Unlock()
}

func (session *bluetoothScanSession) beatAge() time.Duration {
	session.mu.Lock()
	defer session.mu.Unlock()
	return time.Since(session.lastBeat)
}

func (session *bluetoothScanSession) isActive() bool {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.active
}

func (session *bluetoothScanSession) stopReason() string {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.reason == "" {
		return "stopped"
	}
	return session.reason
}

func (session *bluetoothScanSession) snapshot() map[string]any {
	session.mu.Lock()
	defer session.mu.Unlock()
	devices := make([]bluetooth.Candidate, 0, len(session.order))
	for _, id := range session.order {
		if device, ok := session.devices[id]; ok {
			devices = append(devices, device)
		}
	}
	return map[string]any{"active": session.active, "scanning": session.scanning, "devices": devices}
}

func (session *bluetoothScanSession) copyCache() (map[string]bluetooth.Candidate, []string) {
	session.mu.Lock()
	defer session.mu.Unlock()
	devices := make(map[string]bluetooth.Candidate, len(session.devices))
	for id, device := range session.devices {
		devices[id] = device
	}
	return devices, append([]string(nil), session.order...)
}

func scanCandidateSignature(candidate bluetooth.Candidate) string {
	bucket := int64(candidate.RSSI/10) * 10
	return fmt.Sprintf("%s|%s|%s|%s|%s|%t|%d",
		candidate.ID, candidate.Name, candidate.Serial, candidate.MAC,
		candidate.Type, candidate.Unsupported, bucket)
}

// upsert records a streamed candidate and reports whether it changed.
func (session *bluetoothScanSession) upsert(candidate bluetooth.Candidate) bool {
	session.mu.Lock()
	previous, exists := session.devices[candidate.ID]
	if exists && scanCandidateSignature(previous) == scanCandidateSignature(candidate) {
		session.mu.Unlock()
		return false
	}
	if !exists {
		session.order = append(session.order, candidate.ID)
	}
	session.devices[candidate.ID] = candidate
	session.mu.Unlock()
	return true
}

// replace swaps the cache for the authoritative result of a full discovery
// cycle and returns the resulting device and removal events.
func (session *bluetoothScanSession) replace(devices []bluetooth.Candidate) []scanEvent {
	session.mu.Lock()
	next := make(map[string]bluetooth.Candidate, len(devices))
	order := make([]string, 0, len(devices))
	for _, device := range devices {
		if _, exists := next[device.ID]; exists {
			continue
		}
		next[device.ID] = device
		order = append(order, device.ID)
	}
	events := make([]scanEvent, 0, len(devices))
	for _, device := range devices {
		if previous, exists := session.devices[device.ID]; !exists || scanCandidateSignature(previous) != scanCandidateSignature(device) {
			events = append(events, scanEvent{name: "device", data: map[string]any{"device": device}})
		}
	}
	for _, id := range session.order {
		if _, exists := next[id]; !exists {
			events = append(events, scanEvent{name: "removed", data: map[string]string{"id": id}})
		}
	}
	session.devices = next
	session.order = order
	session.mu.Unlock()
	return events
}

func (session *bluetoothScanSession) broadcast(name string, data any) {
	session.mu.Lock()
	defer session.mu.Unlock()
	for sub := range session.subs {
		select {
		case sub <- scanEvent{name: name, data: data}:
		default: // a slow subscriber must not block the scan loop
		}
	}
}

func (session *bluetoothScanSession) subscribe() (<-chan scanEvent, func()) {
	channel := make(chan scanEvent, bluetoothScanSubscriberBuffer)
	session.mu.Lock()
	session.subs[channel] = struct{}{}
	session.mu.Unlock()
	return channel, func() {
		session.mu.Lock()
		delete(session.subs, channel)
		session.mu.Unlock()
	}
}

func (session *bluetoothScanSession) setScanning(scanning bool) {
	session.mu.Lock()
	session.scanning = scanning
	session.mu.Unlock()
}

// stop marks the session inactive, cancels the scan context and notifies the
// subscribers exactly once.
func (session *bluetoothScanSession) stop(reason string) {
	session.mu.Lock()
	if !session.active {
		session.mu.Unlock()
		return
	}
	session.active = false
	session.scanning = false
	session.reason = reason
	session.mu.Unlock()
	if session.cancel != nil {
		session.cancel()
	}
	session.broadcast("stopped", map[string]string{"reason": reason})
}

// startBluetoothScanSession returns the running session or starts a new one,
// seeded with the cached results of the previous session.
func (s *Server) startBluetoothScanSession() *bluetoothScanSession {
	s.bluetoothScanMu.Lock()
	defer s.bluetoothScanMu.Unlock()
	if session := s.bluetoothScan; session != nil && session.isActive() {
		session.beat()
		return session
	}
	ctx, cancel := context.WithCancel(context.Background())
	session := newBluetoothScanSession()
	if previous := s.bluetoothScan; previous != nil {
		session.devices, session.order = previous.copyCache()
	}
	session.active = true
	session.lastBeat = time.Now()
	session.cancel = cancel
	s.bluetoothScan = session
	// The grace is captured once so tests can safely adjust the package
	// default between sessions.
	go s.runBluetoothScanLoop(ctx, session)
	go s.watchBluetoothScanHeartbeat(ctx, session, bluetoothScanHeartbeatGrace)
	return session
}

func (s *Server) watchBluetoothScanHeartbeat(ctx context.Context, session *bluetoothScanSession, grace time.Duration) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if session.beatAge() > grace {
				slog.Info("后台蓝牙扫描心跳超时，停止扫描")
				session.stop("heartbeat_timeout")
				return
			}
		}
	}
}

func (s *Server) runBluetoothScanLoop(ctx context.Context, session *bluetoothScanSession) {
	for ctx.Err() == nil {
		session.setScanning(true)
		err := s.runBluetoothScanCycle(ctx, session)
		session.setScanning(false)
		pause := bluetoothScanCyclePause
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			_, code := bluetoothErrorStatusAndCode(err)
			slog.Warn("后台蓝牙扫描失败", "error", err)
			session.broadcast("failure", map[string]string{"code": code})
			pause = bluetoothScanErrorPause
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func (s *Server) runBluetoothScanCycle(ctx context.Context, session *bluetoothScanSession) error {
	classic, ok := s.cfg.Bluetooth.(bluetooth.ClassicPairer)
	if !ok {
		return bluetooth.ErrUnavailable
	}
	cycleCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	var devices []bluetooth.Candidate
	var err error
	if streamer, ok := s.cfg.Bluetooth.(bluetooth.BLEStreamDiscoverer); ok {
		devices, err = streamer.DiscoverBLEStream(cycleCtx, func(candidate bluetooth.Candidate) {
			s.observeBluetoothScanCandidate(session, candidate)
		})
	} else if discoverer, ok := s.cfg.Bluetooth.(bluetooth.BLEDiscoverer); ok {
		devices, err = discoverer.DiscoverBLE(cycleCtx)
	} else {
		devices, err = s.cfg.Bluetooth.Scan(cycleCtx)
	}
	if err != nil {
		return err
	}
	classicDevices, err := classic.DiscoverClassic(cycleCtx)
	if err != nil {
		return err
	}
	return s.mergeBluetoothScanCandidates(session, append(devices, classicDevices...))
}

// observeBluetoothScanCandidate handles one device observed mid-scan: it is
// cached and streamed immediately so the page can render it without waiting
// for the cycle to finish.
func (s *Server) observeBluetoothScanCandidate(session *bluetoothScanSession, candidate bluetooth.Candidate) {
	added := make(map[string]struct{})
	for _, device := range s.cfg.Store.BluetoothDevices() {
		added[device.ID] = struct{}{}
	}
	if _, isAdded := added[candidate.ID]; isAdded {
		return
	}
	profile, err := bluetooth.DeviceProfileForName(candidate.Name)
	if err != nil {
		slog.Error("读取蓝牙设备信息数据库失败", "error", err)
		return
	}
	candidate.DeviceProfile = profile
	s.bluetoothMu.Lock()
	if s.bluetoothCandidates == nil {
		s.bluetoothCandidates = make(map[string]bluetooth.Candidate)
	}
	s.bluetoothCandidates[candidate.ID] = candidate
	s.bluetoothMu.Unlock()
	if session.upsert(candidate) {
		session.broadcast("device", map[string]any{"device": candidate})
	}
}

func (s *Server) mergeBluetoothScanCandidates(session *bluetoothScanSession, devices []bluetooth.Candidate) error {
	available, addable, err := s.mergeBluetoothCandidates(devices, false)
	if err != nil {
		return err
	}
	s.bluetoothMu.Lock()
	s.bluetoothCandidates = addable
	s.bluetoothMu.Unlock()
	for _, event := range session.replace(available) {
		session.broadcast(event.name, event.data)
	}
	return nil
}

func (s *Server) handleBluetoothScanStart(w http.ResponseWriter, _ *http.Request) {
	session := s.startBluetoothScanSession()
	writeData(w, http.StatusOK, session.snapshot())
}

func (s *Server) handleBluetoothScanHeartbeat(w http.ResponseWriter, _ *http.Request) {
	s.bluetoothScanMu.Lock()
	session := s.bluetoothScan
	s.bluetoothScanMu.Unlock()
	if session != nil && session.isActive() {
		session.beat()
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleBluetoothScanStream streams the scan session over SSE: a snapshot
// first, then one event per device as soon as it is observed.
func (s *Server) handleBluetoothScanStream(w http.ResponseWriter, r *http.Request) {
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
	s.bluetoothScanMu.Lock()
	session := s.bluetoothScan
	s.bluetoothScanMu.Unlock()
	if session == nil {
		writeScanEvent(w, flusher, "snapshot", s.bluetoothScanSnapshot())
		return
	}
	// Subscribe before taking the snapshot: events that arrive while the
	// snapshot is being built are queued and delivered right after it, so a
	// device can never fall into the gap between the two.
	events, cancel := session.subscribe()
	defer cancel()
	writeScanEvent(w, flusher, "snapshot", session.snapshot())
	if !session.isActive() {
		return
	}
	// Broadcasts to a full subscriber buffer are dropped, so the terminal
	// stopped event is additionally detected by polling the session state.
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if !session.isActive() {
				writeScanEvent(w, flusher, "stopped", map[string]string{"reason": session.stopReason()})
				return
			}
		case event := <-events:
			if !writeScanEvent(w, flusher, event.name, event.data) {
				return
			}
			if event.name == "stopped" {
				return
			}
		}
	}
}

func (s *Server) bluetoothScanSnapshot() map[string]any {
	s.bluetoothScanMu.Lock()
	session := s.bluetoothScan
	s.bluetoothScanMu.Unlock()
	if session == nil {
		return map[string]any{"active": false, "scanning": false, "devices": []bluetooth.Candidate{}}
	}
	return session.snapshot()
}

func writeScanEvent(w http.ResponseWriter, flusher http.Flusher, name string, data any) bool {
	payload, err := json.Marshal(data)
	if err != nil {
		slog.Error("encode bluetooth scan event", "error", err)
		return false
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, payload); err != nil {
		return false
	}
	flusher.Flush()
	return true
}
