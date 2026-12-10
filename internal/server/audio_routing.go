package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/system"
)

func (s *Server) handleAudioRouting(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	routing, err := s.cfg.AudioRouter.List(ctx)
	if err != nil {
		slog.Warn("读取音频路由失败", "error", err)
		writeError(w, http.StatusServiceUnavailable, "audio_unavailable")
		return
	}
	writeData(w, http.StatusOK, routing)
}

func (s *Server) handleSetAudioRoute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Direction string `json:"direction"`
		Device    string `json:"device"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Direction != "input" && req.Direction != "output" || req.Device == "" {
		writeError(w, http.StatusBadRequest, "audio_invalid")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if err := s.cfg.AudioRouter.SetDefault(ctx, req.Direction, req.Device); err != nil {
		switch {
		case errors.Is(err, system.ErrAudioDirectionInvalid):
			writeError(w, http.StatusBadRequest, "audio_invalid")
		case errors.Is(err, system.ErrAudioDeviceNotFound):
			writeError(w, http.StatusNotFound, "audio_device_not_found")
		case errors.Is(err, system.ErrAudioRoutingUnavailable):
			writeError(w, http.StatusServiceUnavailable, "audio_unavailable")
		default:
			slog.Warn("设置默认音频设备失败", "error", err)
			writeError(w, http.StatusBadGateway, "audio_failed")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSetAudioProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Card    string `json:"card"`
		Profile string `json:"profile"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Card == "" || req.Profile == "" {
		writeError(w, http.StatusBadRequest, "audio_invalid")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if err := s.cfg.AudioRouter.SetProfile(ctx, req.Card, req.Profile); err != nil {
		switch {
		case errors.Is(err, system.ErrAudioCardNotFound), errors.Is(err, system.ErrAudioProfileNotFound):
			writeError(w, http.StatusNotFound, "audio_device_not_found")
		case errors.Is(err, system.ErrAudioRoutingUnavailable):
			writeError(w, http.StatusServiceUnavailable, "audio_unavailable")
		default:
			slog.Warn("切换蓝牙音频配置失败", "error", err)
			writeError(w, http.StatusBadGateway, "audio_failed")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
