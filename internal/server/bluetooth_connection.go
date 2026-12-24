package server

import (
	"context"
	"net/http"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
)

func (s *Server) handleBluetoothConnection(w http.ResponseWriter, r *http.Request) {
	device, ok := s.bluetoothDevice(r.PathValue("id"))
	if !ok {
		writeBluetoothError(w, bluetooth.ErrNotFound)
		return
	}
	if device.Type != "headphones" && device.Type != "audio" {
		writeBluetoothError(w, bluetooth.ErrUnsupported)
		return
	}
	var req struct {
		Connected *bool `json:"connected"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Connected == nil {
		writeError(w, http.StatusBadRequest, "bluetooth_invalid")
		return
	}
	connector, ok := s.cfg.Bluetooth.(bluetooth.ClassicConnectionController)
	if !ok {
		writeBluetoothError(w, bluetooth.ErrUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	var err error
	if *req.Connected {
		err = connector.ConnectClassic(ctx, device)
	} else {
		err = connector.DisconnectClassic(ctx, device)
	}
	if err != nil {
		writeBluetoothError(w, err)
		return
	}
	writeData(w, http.StatusOK, map[string]bool{"connected": *req.Connected})
}
