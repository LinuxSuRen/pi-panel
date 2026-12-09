//go:build darwin && cgo

package bluetooth

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

type profilerDevice struct {
	Address         string `json:"device_address"`
	Type            string `json:"device_minorType"`
	Battery         string `json:"device_batteryLevelMain"`
	FirmwareVersion string `json:"device_firmwareVersion"`
}

type profilerController struct {
	Properties struct {
		State string `json:"controller_state"`
	} `json:"controller_properties"`
	Connected    []map[string]profilerDevice `json:"device_connected"`
	Disconnected []map[string]profilerDevice `json:"device_not_connected"`
}

type classicRecord struct {
	device Device
	status ClassicStatus
}

func parseClassicProfiler(data []byte) ([]classicRecord, error) {
	var report struct {
		Controllers []profilerController `json:"SPBluetoothDataType"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("解析系统蓝牙信息: %w", err)
	}
	if len(report.Controllers) == 0 {
		return nil, fmt.Errorf("%w: 未找到蓝牙控制器", ErrUnavailable)
	}
	var result []classicRecord
	for _, controller := range report.Controllers {
		if controller.Properties.State != "attrib_on" {
			return nil, fmt.Errorf("%w: 蓝牙未开启", ErrUnavailable)
		}
		for i, devices := range [][]map[string]profilerDevice{controller.Connected, controller.Disconnected} {
			for _, entry := range devices {
				for name, info := range entry {
					var kind string
					switch info.Type {
					case "Headphones", "Headset":
						kind = "headphones"
					case "Mobile Phone", "Smart Phone", "Smartphone":
						kind = "phone"
					case "Desktop Computer", "Laptop", "Computer":
						kind = "computer"
					case "Speaker":
						kind = "audio"
					case "Mouse", "Keyboard", "Keyboard/Mouse":
						kind = "peripheral"
					default:
						kind = "unknown"
					}
					device, err := classicDevice(name, info.Address, kind)
					if err != nil {
						continue
					}
					firmwareVersion := strings.TrimSpace(info.FirmwareVersion)
					device.FirmwareVersion = firmwareVersion
					status := ClassicStatus{Name: name, Connected: i == 0, FirmwareVersion: firmwareVersion}
					if kind == "headphones" && status.Connected && strings.HasSuffix(info.Battery, "%") {
						value, err := strconv.Atoi(strings.TrimSuffix(info.Battery, "%"))
						if err == nil && value >= 0 && value <= 100 {
							status.Battery = &value
						}
					}
					result = append(result, classicRecord{device: device, status: status})
				}
			}
		}
	}
	return result, nil
}

func readClassicDevices(ctx context.Context) ([]classicRecord, error) {
	data, err := exec.CommandContext(ctx, "/usr/sbin/system_profiler", "SPBluetoothDataType", "-json").Output()
	if err != nil {
		return nil, fmt.Errorf("读取系统蓝牙设备: %w", err)
	}
	return parseClassicProfiler(data)
}
