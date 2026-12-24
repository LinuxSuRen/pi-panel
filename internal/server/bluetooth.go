package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
	"github.com/LinuxSuRen/pi-panel/internal/mcpserver"
	"github.com/LinuxSuRen/pi-panel/internal/store"
)

type bluetoothReading struct {
	status   any
	err      bool
	pending  bool
	revision uint64
}

func (s *Server) handleBluetoothDevices(w http.ResponseWriter, _ *http.Request) {
	type deviceWithStatus struct {
		bluetooth.Device
		LastStatus    any    `json:"last_status,omitempty"`
		StatusError   string `json:"status_error,omitempty"`
		StatusPending bool   `json:"status_pending,omitempty"`
	}
	saved := s.cfg.Store.BluetoothDevices()
	devices := make([]deviceWithStatus, 0, len(saved))
	s.bluetoothMu.Lock()
	for _, device := range saved {
		reading := s.bluetoothReadings[device.ID]
		item := deviceWithStatus{Device: device, LastStatus: reading.status, StatusPending: reading.pending}
		if reading.err {
			item.StatusError = "读取或控制失败"
		}
		devices = append(devices, item)
	}
	s.bluetoothMu.Unlock()
	writeData(w, http.StatusOK, devices)
}

func (s *Server) handleBluetoothVersion(w http.ResponseWriter, r *http.Request) {
	provider, ok := s.cfg.Bluetooth.(bluetooth.AdapterVersionProvider)
	if !ok {
		writeData(w, http.StatusOK, map[string]any{"version": nil})
		return
	}
	version, err := provider.BluetoothVersion(r.Context())
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	writeData(w, http.StatusOK, map[string]string{"version": version})
}

// StartBluetoothStatusRefresh reads each device saved at startup without delaying the HTTP server.
func (s *Server) StartBluetoothStatusRefresh(ctx context.Context) <-chan struct{} {
	devices := s.cfg.Store.BluetoothDevices()
	revisions := make(map[string]uint64, len(devices))
	done := make(chan struct{})
	s.bluetoothMu.Lock()
	if s.bluetoothReadings == nil {
		s.bluetoothReadings = make(map[string]bluetoothReading)
	}
	for _, device := range devices {
		reading := s.bluetoothReadings[device.ID]
		s.bluetoothRevision++
		reading.revision = s.bluetoothRevision
		reading.pending = true
		s.bluetoothReadings[device.ID] = reading
		revisions[device.ID] = reading.revision
	}
	s.bluetoothMu.Unlock()
	go func() {
		defer close(done)
		for _, device := range devices {
			if ctx.Err() != nil {
				return
			}
			s.bluetoothMu.Lock()
			current := s.bluetoothReadings[device.ID]
			s.bluetoothMu.Unlock()
			if current.revision != revisions[device.ID] || !current.pending {
				continue
			}
			readCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
			status, power, err := s.readBluetoothStatus(readCtx, device)
			cancel()
			if ctx.Err() != nil {
				return
			}
			s.recordBluetoothStatus(device, revisions[device.ID], status, power, err)
			if err != nil {
				slog.Warn("启动时读取蓝牙设备状态失败", "device", device.ID, "error", err)
			}
		}
	}()
	return done
}

func (s *Server) beginBluetoothStatus(id string) uint64 {
	s.bluetoothMu.Lock()
	defer s.bluetoothMu.Unlock()
	if s.bluetoothReadings == nil {
		s.bluetoothReadings = make(map[string]bluetoothReading)
	}
	reading := s.bluetoothReadings[id]
	s.bluetoothRevision++
	reading.revision = s.bluetoothRevision
	reading.pending = false
	s.bluetoothReadings[id] = reading
	return reading.revision
}

func (s *Server) readBluetoothStatus(ctx context.Context, device bluetooth.Device) (any, *bool, error) {
	if device.Type == "xiaomi_battery" {
		reader, ok := s.cfg.Bluetooth.(bluetooth.BeaconPresenceReader)
		if !ok {
			return nil, nil, bluetooth.ErrUnavailable
		}
		present, err := reader.ReadBeaconPresence(ctx, device)
		return map[string]any{"present": present}, nil, err
	}
	if device.Type != "" && device.Type != "midea_ac" {
		classic, ok := s.cfg.Bluetooth.(bluetooth.ClassicController)
		if !ok {
			return nil, nil, bluetooth.ErrUnavailable
		}
		status, err := classic.ClassicStatus(ctx, device)
		return status, nil, err
	}
	var power bool
	var speed *int
	var err error
	if device.Type == "midea_ac" {
		if ac, ok := s.cfg.Bluetooth.(bluetooth.AirConditionerController); ok {
			power, err = ac.AirConditionerStatus(ctx, device)
		} else {
			err = bluetooth.ErrUnavailable
		}
	} else if reader, ok := s.cfg.Bluetooth.(bluetooth.FanReader); ok {
		var reading bluetooth.FanReading
		reading, err = reader.ReadFan(ctx, device)
		power, speed = reading.Power, &reading.Speed
	} else {
		power, err = s.cfg.Bluetooth.Status(ctx, device)
	}
	status := map[string]any{"power": power}
	if speed != nil {
		status["speed_raw"] = *speed
	}
	return status, &power, err
}

func (s *Server) recordBluetoothStatus(device bluetooth.Device, revision uint64, status any, power *bool, err error) {
	s.bluetoothMu.Lock()
	defer s.bluetoothMu.Unlock()
	reading, ok := s.bluetoothReadings[device.ID]
	if !ok || reading.revision != revision {
		return
	}
	reading.pending = false
	reading.err = err != nil
	if err != nil {
		reading.status = nil
	} else {
		reading.status = status
	}
	s.bluetoothReadings[device.ID] = reading
	if power != nil {
		s.recordBluetoothPowerLocked(device, *power, err)
	}
}

func (s *Server) handleBluetoothScan(w http.ResponseWriter, r *http.Request) {
	s.bluetoothMu.Lock()
	s.bluetoothCandidates = nil
	s.bluetoothMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	devices, err := s.cfg.Bluetooth.Scan(ctx)
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	s.writeBluetoothCandidates(w, devices)
}

func (s *Server) handleBluetoothDiscover(w http.ResponseWriter, r *http.Request) {
	s.bluetoothMu.Lock()
	s.bluetoothCandidates = nil
	s.bluetoothMu.Unlock()
	classic, ok := s.cfg.Bluetooth.(bluetooth.ClassicPairer)
	if !ok {
		writeBluetoothError(w, bluetooth.ErrUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	var devices []bluetooth.Candidate
	var err error
	if discoverer, ok := s.cfg.Bluetooth.(bluetooth.BLEDiscoverer); ok {
		devices, err = discoverer.DiscoverBLE(ctx)
	} else {
		devices, err = s.cfg.Bluetooth.Scan(ctx)
	}
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	classicDevices, err := classic.DiscoverClassic(ctx)
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	devices = append(devices, classicDevices...)
	s.writeBluetoothCandidatesWithOptions(w, devices, r.URL.Query().Get("include_added") == "true")
}

func (s *Server) writeBluetoothCandidates(w http.ResponseWriter, devices []bluetooth.Candidate) {
	s.writeBluetoothCandidatesWithOptions(w, devices, false)
}

func (s *Server) writeBluetoothCandidatesWithOptions(w http.ResponseWriter, devices []bluetooth.Candidate, includeAdded bool) {
	available, addable, err := s.mergeBluetoothCandidates(devices, includeAdded)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "bluetooth_profile_database_error")
		return
	}
	s.bluetoothMu.Lock()
	s.bluetoothCandidates = addable
	s.bluetoothMu.Unlock()
	writeData(w, http.StatusOK, available)
}

// mergeBluetoothCandidates deduplicates a discovery result, attaches the
// device profile database entries and splits the result into the visible list
// and the map of devices that can still be added to the panel.
func (s *Server) mergeBluetoothCandidates(devices []bluetooth.Candidate, includeAdded bool) ([]bluetooth.Candidate, map[string]bluetooth.Candidate, error) {
	added := make(map[string]struct{})
	for _, device := range s.cfg.Store.BluetoothDevices() {
		added[device.ID] = struct{}{}
	}
	mideaMACs := make(map[string]bool)
	for _, device := range devices {
		if device.Serial != "" {
			mideaMACs[device.MAC] = true
		}
	}
	unique := make(map[string]bluetooth.Candidate)
	for _, device := range devices {
		if device.Serial == "" && device.MAC != "" && mideaMACs[device.MAC] {
			continue
		}
		if previous, exists := unique[device.ID]; !exists || (previous.Type == "unknown" && device.Type != "unknown") {
			unique[device.ID] = device
		}
	}
	available := make([]bluetooth.Candidate, 0, len(unique))
	addable := make(map[string]bluetooth.Candidate, len(unique))
	for _, device := range unique {
		profile, err := bluetooth.DeviceProfileForName(device.Name)
		if err != nil {
			return nil, nil, err
		}
		device.DeviceProfile = profile
		_, isAdded := added[device.ID]
		if !isAdded {
			addable[device.ID] = device
		}
		if includeAdded || !isAdded {
			available = append(available, device)
		}
	}
	return available, addable, nil
}

func (s *Server) handleBluetoothAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	s.bluetoothMu.Lock()
	candidate, found := s.bluetoothCandidates[req.ID]
	s.bluetoothMu.Unlock()
	if !found || candidate.Unsupported {
		writeError(w, http.StatusNotFound, "bluetooth_not_found")
		return
	}
	device := candidate.Device
	device.Name = strings.TrimSpace(req.Name)
	if err := bluetooth.Validate(device); err != nil {
		writeError(w, http.StatusBadRequest, "bluetooth_invalid")
		return
	}
	if _, exists := s.bluetoothDevice(device.ID); exists {
		writeBluetoothError(w, store.ErrBluetoothConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	if device.Type == "midea_ac" {
		verifier, ok := s.cfg.Bluetooth.(bluetooth.MideaVerifier)
		if !ok {
			writeBluetoothError(w, bluetooth.ErrUnavailable)
			return
		}
		if err := verifier.VerifyMidea(ctx, device); err != nil {
			writeBluetoothError(w, err)
			return
		}
		if err := s.cfg.Store.AddBluetoothDevice(device); err != nil {
			writeBluetoothError(w, err)
			return
		}
		writeData(w, http.StatusOK, map[string]any{"device": device, "verified": true})
		return
	}
	if device.Type == "xiaomi_battery" {
		reader, ok := s.cfg.Bluetooth.(bluetooth.BeaconPresenceReader)
		if !ok {
			writeBluetoothError(w, bluetooth.ErrUnavailable)
			return
		}
		present, err := reader.ReadBeaconPresence(ctx, device)
		if err != nil {
			writeBluetoothError(w, err)
			return
		}
		if err = s.cfg.Store.AddBluetoothDevice(device); err != nil {
			writeBluetoothError(w, err)
			return
		}
		revision := s.beginBluetoothStatus(device.ID)
		s.recordBluetoothStatus(device, revision, map[string]any{"present": present}, nil, nil)
		writeData(w, http.StatusOK, map[string]any{"device": device, "present": present})
		return
	}
	if device.Type != "" {
		if !candidate.Paired {
			writeError(w, http.StatusBadRequest, "bluetooth_pair_required")
			return
		}
		classic, ok := s.cfg.Bluetooth.(bluetooth.ClassicController)
		if !ok {
			writeBluetoothError(w, bluetooth.ErrUnavailable)
			return
		}
		status, err := classic.ClassicStatus(ctx, device)
		if err != nil {
			writeBluetoothError(w, err)
			return
		}
		if err = s.cfg.Store.AddBluetoothDevice(device); err != nil {
			writeBluetoothError(w, err)
			return
		}
		revision := s.beginBluetoothStatus(device.ID)
		s.recordBluetoothStatus(device, revision, status, nil, nil)
		writeData(w, http.StatusOK, map[string]any{"device": device, "classic_status": status})
		return
	}
	power, err := s.cfg.Bluetooth.Status(ctx, device)
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	if err = s.cfg.Store.AddBluetoothDevice(device); err != nil {
		writeBluetoothError(w, err)
		return
	}
	revision := s.beginBluetoothStatus(device.ID)
	s.recordBluetoothStatus(device, revision, map[string]any{"power": power}, &power, nil)
	writeData(w, http.StatusOK, map[string]any{"device": device, "power": power})
}

func (s *Server) handleBluetoothDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Store.DeleteBluetoothDevice(r.PathValue("id")); err != nil {
		writeBluetoothError(w, err)
		return
	}
	s.bluetoothMu.Lock()
	delete(s.bluetoothStates, r.PathValue("id"))
	delete(s.bluetoothReadings, r.PathValue("id"))
	s.bluetoothMu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) bluetoothDevice(id string) (bluetooth.Device, bool) {
	for _, device := range s.cfg.Store.BluetoothDevices() {
		if device.ID == id {
			return device, true
		}
	}
	return bluetooth.Device{}, false
}

func (s *Server) handleBluetoothStatus(w http.ResponseWriter, r *http.Request) {
	device, ok := s.bluetoothDevice(r.PathValue("id"))
	if !ok {
		writeBluetoothError(w, store.ErrBluetoothMissing)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	revision := s.beginBluetoothStatus(device.ID)
	status, power, err := s.readBluetoothStatus(ctx, device)
	s.recordBluetoothStatus(device, revision, status, power, err)
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	writeData(w, http.StatusOK, status)
}

func (s *Server) handleBluetoothPower(w http.ResponseWriter, r *http.Request) {
	device, ok := s.bluetoothDevice(r.PathValue("id"))
	if !ok {
		writeBluetoothError(w, store.ErrBluetoothMissing)
		return
	}
	if device.Type != "" && device.Type != "midea_ac" {
		writeBluetoothError(w, bluetooth.ErrUnsupported)
		return
	}
	var req struct {
		Power *bool `json:"power"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Power == nil {
		writeError(w, http.StatusBadRequest, "bluetooth_invalid")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	power, err := s.setBluetoothSwitch(ctx, device.ID, *req.Power)
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	writeData(w, http.StatusOK, map[string]bool{"power": power})
}

func (s *Server) recordBluetoothPowerLocked(device bluetooth.Device, power bool, err error) {
	if s.bluetoothStates == nil {
		s.bluetoothStates = make(map[string]mcpserver.BluetoothSwitch)
	}
	value := mcpserver.BluetoothSwitch{ID: device.ID, Name: device.Name, Type: device.Type}
	if value.Type == "" {
		value.Type = "midea_fan"
	}
	if err != nil {
		value.Error = "读取或控制失败"
	} else {
		now := time.Now().UTC()
		value.On = &power
		value.ObservedAt = &now
	}
	s.bluetoothStates[device.ID] = value
}

func (s *Server) bluetoothSwitches() []mcpserver.BluetoothSwitch {
	devices := s.cfg.Store.BluetoothDevices()
	s.bluetoothMu.Lock()
	defer s.bluetoothMu.Unlock()
	result := make([]mcpserver.BluetoothSwitch, 0)
	for _, device := range devices {
		if device.Type != "" && device.Type != "midea_ac" {
			continue
		}
		value, ok := s.bluetoothStates[device.ID]
		if !ok {
			kind := device.Type
			if kind == "" {
				kind = "midea_fan"
			}
			value = mcpserver.BluetoothSwitch{ID: device.ID, Type: kind}
		}
		value.Name = device.Name
		result = append(result, value)
	}
	return result
}

func (s *Server) readBluetoothSwitch(ctx context.Context, id string) (bool, error) {
	device, ok := s.bluetoothDevice(id)
	if !ok {
		return false, store.ErrBluetoothMissing
	}
	if device.Type != "" && device.Type != "midea_ac" {
		return false, bluetooth.ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	revision := s.beginBluetoothStatus(device.ID)
	status, power, err := s.readBluetoothStatus(ctx, device)
	s.recordBluetoothStatus(device, revision, status, power, err)
	return *power, err
}

func (s *Server) setBluetoothSwitch(ctx context.Context, id string, on bool) (bool, error) {
	device, ok := s.bluetoothDevice(id)
	if !ok {
		return false, store.ErrBluetoothMissing
	}
	if device.Type != "" && device.Type != "midea_ac" {
		return false, bluetooth.ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	revision := s.beginBluetoothStatus(device.ID)
	var power bool
	var err error
	switch device.Type {
	case "":
		power, err = s.cfg.Bluetooth.SetPower(ctx, device, on)
	case "midea_ac":
		if ac, ok := s.cfg.Bluetooth.(bluetooth.AirConditionerController); ok {
			power, err = ac.SetAirConditionerPower(ctx, device, on)
		} else {
			err = bluetooth.ErrUnavailable
		}
	}
	s.recordBluetoothStatus(device, revision, map[string]any{"power": power}, &power, err)
	return power, err
}

func writeBluetoothError(w http.ResponseWriter, err error) {
	status, code := bluetoothErrorStatusAndCode(err)
	if status == http.StatusInternalServerError || status == http.StatusBadGateway {
		slog.Error("bluetooth operation", "error", err)
	} else {
		slog.Warn("bluetooth unavailable", "error", err)
	}
	writeError(w, status, code)
}

// bluetoothErrorStatusAndCode maps a bluetooth error to the stable HTTP
// status and error code shown to the user.
func bluetoothErrorStatusAndCode(err error) (int, string) {
	switch {
	case errors.Is(err, bluetooth.ErrUnavailable):
		return http.StatusServiceUnavailable, "bluetooth_unavailable"
	case errors.Is(err, bluetooth.ErrAudioProfileUnavailable):
		return http.StatusServiceUnavailable, "bluetooth_audio_unavailable"
	case errors.Is(err, bluetooth.ErrPairRequired):
		return http.StatusConflict, "bluetooth_pair_required"
	case errors.Is(err, bluetooth.ErrUnsupported):
		return http.StatusBadRequest, "bluetooth_unsupported"
	case errors.Is(err, bluetooth.ErrUnsafeSettings):
		return http.StatusConflict, "bluetooth_unsafe_settings"
	case errors.Is(err, bluetooth.ErrNotFound), errors.Is(err, store.ErrBluetoothMissing):
		return http.StatusNotFound, "bluetooth_not_found"
	case errors.Is(err, store.ErrBluetoothConflict):
		return http.StatusConflict, "bluetooth_conflict"
	default:
		return http.StatusBadGateway, "bluetooth_failed"
	}
}
