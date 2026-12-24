// Package bluetooth discovers and manages supported Bluetooth devices.
package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrUnavailable             = errors.New("蓝牙不可用")
	ErrNotFound                = errors.New("未找到蓝牙设备")
	ErrUnsupported             = errors.New("不支持的风扇")
	ErrUnsafeSettings          = errors.New("空调设置无法安全还原")
	ErrPairRequired            = errors.New("请先完成蓝牙配对")
	ErrAudioProfileUnavailable = errors.New("蓝牙音频配置不可用")
)

// Device is a persisted Bluetooth device identity.
type Device struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Address         string `json:"address"`
	Serial          string `json:"serial"`
	MAC             string `json:"mac"`
	Type            string `json:"type,omitempty"`
	Transport       string `json:"transport,omitempty"`
	FirmwareVersion string `json:"firmware_version,omitempty"`
}

// Candidate is a fan advertisement, not yet verified by a connection.
type Candidate struct {
	Device
	RSSI          int16          `json:"rssi"`
	Paired        bool           `json:"paired,omitempty"`
	Unsupported   bool           `json:"unsupported,omitempty"`
	DeviceProfile *DeviceProfile `json:"device_profile,omitempty"`
}

type ClassicStatus struct {
	Name            string `json:"name"`
	Connected       bool   `json:"connected"`
	Battery         *int   `json:"battery"`
	FirmwareVersion string `json:"firmware_version,omitempty"`
}

type FanReading struct {
	Power bool `json:"power"`
	Speed int  `json:"speed_raw"`
}

type FanReader interface {
	ReadFan(context.Context, Device) (FanReading, error)
}

type AirConditionerController interface {
	AirConditionerStatus(context.Context, Device) (bool, error)
	SetAirConditionerPower(context.Context, Device, bool) (bool, error)
}

type Controller interface {
	Scan(context.Context) ([]Candidate, error)
	Status(context.Context, Device) (bool, error)
	SetPower(context.Context, Device, bool) (bool, error)
}

type ClassicController interface {
	ClassicStatus(context.Context, Device) (ClassicStatus, error)
}

type ClassicConnectionController interface {
	ConnectClassic(context.Context, Device) error
	DisconnectClassic(context.Context, Device) error
}

type AdapterVersionProvider interface {
	BluetoothVersion(context.Context) (string, error)
}

type PairingPrompt struct {
	Kind    string `json:"kind"`
	Passkey string `json:"passkey,omitempty"`
	Entered uint16 `json:"entered,omitempty"`
}

type ClassicPairer interface {
	DiscoverClassic(context.Context) ([]Candidate, error)
	PairClassic(context.Context, Device, func(PairingPrompt) (string, error)) error
}

type MideaVerifier interface {
	VerifyMidea(context.Context, Device) error
}

type BLEDiscoverer interface {
	DiscoverBLE(context.Context) ([]Candidate, error)
}

// BLEStreamDiscoverer discovers BLE devices and reports each device as soon
// as it is observed instead of waiting for the whole scan window to finish.
type BLEStreamDiscoverer interface {
	DiscoverBLEStream(ctx context.Context, observer func(Candidate)) ([]Candidate, error)
}

// BeaconPresenceReader reports whether a battery-powered beacon device is
// currently advertising nearby. Such devices cannot be connected to.
type BeaconPresenceReader interface {
	ReadBeaconPresence(ctx context.Context, d Device) (bool, error)
}

func Validate(d Device) error {
	if strings.TrimSpace(d.Name) == "" || utf8.RuneCountInString(d.Name) > 32 {
		return errors.New("设备名称需为 1–32 个字符")
	}
	for _, r := range d.Name {
		if unicode.IsControl(r) {
			return errors.New("设备名称不能包含控制字符")
		}
	}
	switch d.Type {
	case "xiaomi_battery":
		if !isUppercaseHex(d.MAC, 12) || d.ID != "xiaomi-"+d.MAC || !isUppercaseHex(d.Serial, 4) || d.Address == "" {
			return errors.New("小米电池设备标识无效")
		}
		return nil
	case "headphones", "phone", "computer", "network", "audio", "peripheral", "imaging", "wearable", "toy", "health", "unknown":
		if len(d.MAC) != 12 || d.Address != d.MAC || d.ID != "classic-"+d.MAC || d.Serial != "" {
			return errors.New("蓝牙设备标识无效")
		}
		for _, c := range d.MAC {
			if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'F') {
				return errors.New("蓝牙地址无效")
			}
		}
		return nil
	case "", "midea_ac":
	default:
		return errors.New("不支持的蓝牙设备类型")
	}
	expectedType := "FA"
	if d.Type == "midea_ac" {
		expectedType = "AC"
	}
	if len(d.Serial) != 14 || d.Serial[8:10] != expectedType || len(d.MAC) != 12 || d.Address == "" || d.ID == "" {
		return errors.New("蓝牙设备标识无效")
	}
	for _, c := range d.Serial {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') {
			return errors.New("美的设备序列号无效")
		}
	}
	for _, c := range d.MAC {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'F') {
			return fmt.Errorf("蓝牙地址无效")
		}
	}
	if d.ID != d.MAC {
		return errors.New("蓝牙设备 ID 无效")
	}
	return nil
}
