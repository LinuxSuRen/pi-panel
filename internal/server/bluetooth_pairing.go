package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
)

type bluetoothPairing struct {
	mu       sync.Mutex
	id       string
	device   bluetooth.Device
	state    string
	prompt   *bluetooth.PairingPrompt
	promptID uint64
	failure  string
	reply    chan string
	cancel   context.CancelFunc
}

func (p *bluetoothPairing) snapshot() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	result := map[string]any{"id": p.id, "state": p.state, "prompt": p.prompt, "prompt_id": p.promptID, "device": p.device}
	if p.failure != "" {
		result["error"] = p.failure
	}
	return result
}

func (p *bluetoothPairing) request(ctx context.Context, prompt bluetooth.PairingPrompt) (string, error) {
	p.mu.Lock()
	p.promptID++
	p.prompt = &prompt
	if prompt.Kind == "display_pin" || prompt.Kind == "display_passkey" {
		p.mu.Unlock()
		return "", nil
	}
	reply := make(chan string, 1)
	p.reply = reply
	p.mu.Unlock()
	select {
	case value := <-reply:
		p.mu.Lock()
		p.reply = nil
		p.prompt = nil
		p.mu.Unlock()
		if value == "reject" {
			return "", errors.New("用户拒绝配对")
		}
		return value, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Server) handleBluetoothPairStart(w http.ResponseWriter, r *http.Request) {
	pairer, ok := s.cfg.Bluetooth.(bluetooth.ClassicPairer)
	if !ok {
		writeBluetoothError(w, bluetooth.ErrUnavailable)
		return
	}
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		slog.Error("generate bluetooth pairing id", "error", err)
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	s.bluetoothMu.Lock()
	candidate, found := s.bluetoothCandidates[req.ID]
	if !found || candidate.Unsupported || candidate.Type == "" || candidate.Type == "midea_ac" {
		s.bluetoothMu.Unlock()
		writeError(w, http.StatusNotFound, "bluetooth_not_found")
		return
	}
	if s.bluetoothPairing != nil {
		s.bluetoothPairing.mu.Lock()
		active := s.bluetoothPairing.state == "pairing"
		s.bluetoothPairing.mu.Unlock()
		if active {
			s.bluetoothMu.Unlock()
			writeError(w, http.StatusConflict, "bluetooth_pair_busy")
			return
		}
	}
	device := candidate.Device
	device.Name = strings.TrimSpace(req.Name)
	if err := bluetooth.Validate(device); err != nil {
		s.bluetoothMu.Unlock()
		writeError(w, http.StatusBadRequest, "bluetooth_invalid")
		return
	}
	if _, exists := s.bluetoothDevice(device.ID); exists {
		s.bluetoothMu.Unlock()
		writeError(w, http.StatusConflict, "bluetooth_conflict")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	pairing := &bluetoothPairing{id: hex.EncodeToString(random[:]), device: device, state: "pairing", cancel: cancel}
	s.bluetoothPairing = pairing
	s.bluetoothMu.Unlock()
	go func() {
		defer cancel()
		err := pairer.PairClassic(ctx, device, func(prompt bluetooth.PairingPrompt) (string, error) {
			return pairing.request(ctx, prompt)
		})
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = s.cfg.Store.AddBluetoothDevice(device)
		}
		pairing.mu.Lock()
		defer pairing.mu.Unlock()
		pairing.prompt = nil
		pairing.reply = nil
		if err != nil {
			pairing.failure = err.Error()
			slog.Warn("bluetooth pairing failed", "error", err)
			pairing.state = "failed"
		} else {
			pairing.state = "complete"
		}
	}()
	writeData(w, http.StatusAccepted, pairing.snapshot())
}

func (s *Server) pairing(id string) *bluetoothPairing {
	s.bluetoothMu.Lock()
	defer s.bluetoothMu.Unlock()
	if s.bluetoothPairing == nil || s.bluetoothPairing.id != id {
		return nil
	}
	return s.bluetoothPairing
}

func (s *Server) handleBluetoothPairStatus(w http.ResponseWriter, r *http.Request) {
	pairing := s.pairing(r.PathValue("id"))
	if pairing == nil {
		writeError(w, http.StatusNotFound, "bluetooth_not_found")
		return
	}
	writeData(w, http.StatusOK, pairing.snapshot())
}

func validPairReply(kind, value string) bool {
	if value == "reject" {
		return true
	}
	switch kind {
	case "confirm", "authorize":
		return value == "accept"
	case "pin":
		return len(value) >= 1 && len(value) <= 16 && utf8.ValidString(value) && !strings.ContainsAny(value, "\x00\r\n")
	case "passkey":
		if len(value) == 0 || len(value) > 6 {
			return false
		}
		for _, c := range value {
			if c < '0' || c > '9' {
				return false
			}
		}
		_, err := strconv.ParseUint(value, 10, 32)
		return err == nil
	}
	return false
}

func (s *Server) handleBluetoothPairReply(w http.ResponseWriter, r *http.Request) {
	pairing := s.pairing(r.PathValue("id"))
	if pairing == nil {
		writeError(w, http.StatusNotFound, "bluetooth_not_found")
		return
	}
	var req struct {
		PromptID uint64 `json:"prompt_id"`
		Value    string `json:"value"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	pairing.mu.Lock()
	defer pairing.mu.Unlock()
	if pairing.state != "pairing" || pairing.reply == nil || pairing.prompt == nil || pairing.promptID != req.PromptID || !validPairReply(pairing.prompt.Kind, req.Value) {
		writeError(w, http.StatusBadRequest, "bluetooth_invalid")
		return
	}
	select {
	case pairing.reply <- req.Value:
		pairing.reply = nil
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusConflict, "bluetooth_pair_busy")
	}
}

func (s *Server) handleBluetoothPairCancel(w http.ResponseWriter, r *http.Request) {
	pairing := s.pairing(r.PathValue("id"))
	if pairing == nil {
		writeError(w, http.StatusNotFound, "bluetooth_not_found")
		return
	}
	pairing.cancel()
	w.WriteHeader(http.StatusNoContent)
}
