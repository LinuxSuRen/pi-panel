//go:build darwin && cgo

package bluetooth

import (
	"errors"
	"strings"
)

func genericBLECandidate(address, name, kind string, rssi int16) (Candidate, error) {
	if address == "" {
		return Candidate{}, errors.New("缺少 BLE 标识")
	}
	if name == "" {
		name = "未命名蓝牙设备"
	}
	if kind == "" {
		kind = "unknown"
	}
	return Candidate{
		Device: Device{ID: "ble-" + strings.ToUpper(address), Name: name, Address: address, Type: kind, Transport: "ble"},
		RSSI:   rssi, Unsupported: true,
	}, nil
}
