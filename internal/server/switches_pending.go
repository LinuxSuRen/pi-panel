package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Pending switch operations created when MCP switch calls require manual
// confirmation. They are kept in memory with a short TTL.

const pendingSwitchTTL = 5 * time.Minute

type pendingSwitchOp struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"` // gpio | bluetooth | xiaomi
	Target    string    `json:"target"`
	Name      string    `json:"name,omitempty"`
	On        bool      `json:"on"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

var errPendingSwitchNotFound = errors.New("待确认操作不存在或已过期")

func (s *Server) switchesRequireConfirm() bool {
	return s.cfg.Store.Settings().Switches.RequireConfirm
}

// RequestSwitchConfirm queues an MCP switch operation when the setting is on.
func (s *Server) RequestSwitchConfirm(kind, target string, on bool) (bool, error) {
	if !s.switchesRequireConfirm() {
		return false, nil
	}
	op := pendingSwitchOp{
		ID:        newPendingSwitchID(),
		Kind:      kind,
		Target:    target,
		Name:      s.pendingSwitchName(kind, target),
		On:        on,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(pendingSwitchTTL),
	}
	s.pendingSwitchMu.Lock()
	if s.pendingSwitches == nil {
		s.pendingSwitches = make(map[string]*pendingSwitchOp)
	}
	// Drop expired entries lazily.
	for id, item := range s.pendingSwitches {
		if time.Now().After(item.ExpiresAt) {
			delete(s.pendingSwitches, id)
		}
	}
	s.pendingSwitches[op.ID] = &op
	s.pendingSwitchMu.Unlock()
	return true, nil
}

func (s *Server) pendingSwitchName(kind, target string) string {
	switch kind {
	case "gpio":
		if pin, err := strconv.Atoi(target); err == nil {
			if state, ok := s.cfg.Store.Pin(pin); ok && state.Alias != "" {
				return state.Alias
			}
		}
	case "bluetooth":
		if device, ok := s.bluetoothDevice(target); ok {
			return device.Name
		}
	case "xiaomi":
		for _, device := range s.cfg.Store.Xiaomi().Devices {
			if device.DID == target {
				return device.Name
			}
		}
	}
	return target
}

func newPendingSwitchID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

func (s *Server) pendingSwitchList() []pendingSwitchOp {
	now := time.Now()
	s.pendingSwitchMu.Lock()
	defer s.pendingSwitchMu.Unlock()
	out := make([]pendingSwitchOp, 0, len(s.pendingSwitches))
	for id, item := range s.pendingSwitches {
		if now.After(item.ExpiresAt) {
			delete(s.pendingSwitches, id)
			continue
		}
		out = append(out, *item)
	}
	return out
}

func (s *Server) takePendingSwitch(id string) (*pendingSwitchOp, error) {
	s.pendingSwitchMu.Lock()
	defer s.pendingSwitchMu.Unlock()
	item, ok := s.pendingSwitches[id]
	if !ok || time.Now().After(item.ExpiresAt) {
		delete(s.pendingSwitches, id)
		return nil, errPendingSwitchNotFound
	}
	delete(s.pendingSwitches, id)
	return item, nil
}

// executePendingSwitch performs the queued operation.
func (s *Server) executePendingSwitch(op *pendingSwitchOp) error {
	switch op.Kind {
	case "gpio":
		pin, err := strconv.Atoi(op.Target)
		if err != nil {
			return err
		}
		state, ok := s.cfg.Store.Pin(pin)
		if !ok {
			return fmt.Errorf("引脚 %d 未配置", pin)
		}
		level := 1
		if !op.On {
			level = 0
		}
		if state.Inverted {
			level = 1 - level
		}
		if err := s.applyLevel(pin, level); err != nil {
			return err
		}
		return s.cfg.Store.DeleteTemporaryTask(pin)
	case "bluetooth":
		_, err := s.setBluetoothSwitch(context.Background(), op.Target, op.On)
		return err
	case "xiaomi":
		_, err := s.controlXiaomiSwitch(op.Target, op.On)
		return err
	default:
		return fmt.Errorf("未知的开关类型 %q", op.Kind)
	}
}

func (s *Server) handlePendingSwitches(w http.ResponseWriter, _ *http.Request) {
	writeData(w, http.StatusOK, map[string]any{"pending": s.pendingSwitchList()})
}

func (s *Server) handleConfirmPendingSwitch(w http.ResponseWriter, r *http.Request) {
	op, err := s.takePendingSwitch(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "pending_not_found")
		return
	}
	if err := s.executePendingSwitch(op); err != nil {
		slogWarnPending(op, err)
		writeError(w, http.StatusBadGateway, "switch_failed")
		return
	}
	writeData(w, http.StatusOK, map[string]any{"pending": s.pendingSwitchList()})
}

func (s *Server) handleCancelPendingSwitch(w http.ResponseWriter, r *http.Request) {
	if _, err := s.takePendingSwitch(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "pending_not_found")
		return
	}
	writeData(w, http.StatusOK, map[string]any{"pending": s.pendingSwitchList()})
}

func slogWarnPending(op *pendingSwitchOp, err error) {
	slog.Warn("[switches] 执行待确认操作失败", "kind", op.Kind, "target", op.Target, "error", err)
}
