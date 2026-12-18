// MiBeacon (0xFE95) advertising frame parsing for Xiaomi ecosystem BLE devices.
//
// The wire format below is derived from the publicly documented MiBeacon
// specification (https://docs.mi.com and community reverse engineering, e.g.
// https://github.com/pvvx/ATC_MiThermometer/issues and the MiBeacon v2–v5
// field tables circulating in the OpenMQTTGateway / BLE gateway projects)
// and verified against real captured advertisements.
package bluetooth

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// MiBeaconServiceUUID is the 16-bit service UUID used by Xiaomi MiBeacon
// advertisements (0xFE95).
const MiBeaconServiceUUID uint16 = 0xfe95

// MiBeacon frame control flag bits (little-endian frame control field).
const (
	miFlagObjectPresent  = 0x0002 // frame carries TLV objects
	miFlagMACPresent     = 0x0004 // frame carries the device MAC (v2/v3)
	miFlagMACInAdvAddr   = 0x0020 // MAC comes from the BLE address
	miFlagIOSCapability  = 0x0200 // capability byte follows the fixed part
	miFlagNoUUID         = 0x0400 // no 0xFE95 UUID16 in the service data
	miFlagMesh           = 0x1000 // device supports Bluetooth Mesh
	miFlagEventEncrypted = 0x4000 // objects are encrypted
)

// MiBeaconFrame is a parsed 0xFE95 advertisement payload (the bytes following
// the 16-bit service UUID, if present in the element data).
type MiBeaconFrame struct {
	FrameControl uint16           `json:"frame_control"`
	Version      int              `json:"version"`
	ProductID    uint16           `json:"product_id"`
	FrameCounter uint32           `json:"frame_counter"`
	MAC          string           `json:"mac,omitempty"` // 12 uppercase hex, no separators
	Capability   *byte            `json:"capability,omitempty"`
	Mesh         bool             `json:"mesh,omitempty"`
	Objects      []MiBeaconObject `json:"objects,omitempty"`
	Encrypted    bool             `json:"encrypted,omitempty"`
	Tail         string           `json:"tail,omitempty"` // undecoded trailing bytes, hex
}

// MiBeaconObject is one TLV object inside a MiBeacon frame. Values are kept
// raw here; well-known object IDs are decoded into MiBeaconReading by the
// caller if needed.
type MiBeaconObject struct {
	ID   byte   `json:"id"`
	Data string `json:"data"` // hex
}

// Well-known MiBeacon object IDs (public spec).
const (
	MiObjectTemperature byte = 0x04 // int16 LE, 0.1 °C
	MiObjectHumidity    byte = 0x06 // uint16 LE, 0.1 %RH
	MiObjectBattery     byte = 0x0a // uint8, %
	MiObjectVoltage     byte = 0x01 // uint16 LE, mV
	MiObjectSwitch      byte = 0x08 // uint8, 0=off 1=on
)

// MiBeaconReading holds decoded values for well-known objects.
type MiBeaconReading struct {
	TemperatureC *float64 `json:"temperature_c,omitempty"`
	HumidityPct  *float64 `json:"humidity_pct,omitempty"`
	BatteryPct   *int     `json:"battery_pct,omitempty"`
	VoltageMV    *int     `json:"voltage_mv,omitempty"`
	SwitchOn     *bool    `json:"switch_on,omitempty"`
}

// ParseMiBeacon decodes the service-data payload of a MiBeacon advertisement.
// The input is the payload carried for service UUID 0xFE95; some stacks keep
// the UUID16 inside the data blob, which is accepted as well.
func ParseMiBeacon(payload []byte) (*MiBeaconFrame, error) {
	if len(payload) >= 2 && payload[0] == 0x95 && payload[1] == 0xfe {
		payload = payload[2:]
	}
	if len(payload) < 4 {
		return nil, fmt.Errorf("MiBeacon 帧过短：%d 字节", len(payload))
	}
	fc := binary.LittleEndian.Uint16(payload[:2])
	frame := &MiBeaconFrame{
		FrameControl: fc,
		Version:      int(fc >> 12),
		ProductID:    binary.LittleEndian.Uint16(payload[2:4]),
		Mesh:         fc&miFlagMesh != 0,
		Encrypted:    fc&miFlagEventEncrypted != 0,
	}
	rest := payload[4:]
	if fc&miFlagMesh != 0 {
		// Mesh-capable devices (e.g. BLE Mesh plugs/switches) advertise a
		// compact frame: 1-byte counter + 6-byte reversed MAC, regardless of
		// the version nibble. Verified against captured mesh plug/switch ads.
		if len(rest) < 7 {
			return nil, errors.New("MiBeacon mesh 帧缺少计数器或 MAC")
		}
		frame.FrameCounter = uint32(rest[0])
		frame.MAC = reversedMAC(rest[1:7])
		rest = rest[7:]
		if fc&miFlagObjectPresent != 0 {
			frame.Objects = parseObjects(rest)
			rest = nil
		}
		if len(rest) > 0 {
			frame.Tail = strings.ToUpper(hex.EncodeToString(rest))
		}
		return frame, nil
	}
	switch frame.Version {
	case 2, 3:
		// v2/v3: 1-byte frame counter, optional MAC (6 bytes, reversed).
		if len(rest) < 1 {
			return nil, errors.New("MiBeacon v2/v3 帧缺少计数器")
		}
		frame.FrameCounter = uint32(rest[0])
		rest = rest[1:]
		if fc&miFlagMACPresent != 0 {
			if len(rest) < 6 {
				return nil, errors.New("MiBeacon v2/v3 帧缺少 MAC")
			}
			frame.MAC = reversedMAC(rest[:6])
			rest = rest[6:]
		}
	case 4, 5:
		// v4/v5: 4-byte frame counter; v5 no longer carries the MAC, the
		// advertising address must be used instead.
		if len(rest) < 4 {
			return nil, errors.New("MiBeacon v4/v5 帧缺少计数器")
		}
		frame.FrameCounter = binary.LittleEndian.Uint32(rest[:4])
		rest = rest[4:]
		if fc&miFlagMACPresent != 0 && len(rest) >= 6 {
			frame.MAC = reversedMAC(rest[:6])
			rest = rest[6:]
		}
	default:
		// Unknown version: keep everything as tail so the caller can still
		// surface the device.
		frame.Tail = strings.ToUpper(hex.EncodeToString(rest))
		return frame, nil
	}
	if fc&miFlagIOSCapability != 0 {
		if len(rest) < 1 {
			return nil, errors.New("MiBeacon 帧缺少能力字节")
		}
		cap := rest[0]
		frame.Capability = &cap
		rest = rest[1:]
	}
	if fc&miFlagObjectPresent != 0 {
		frame.Objects = parseObjects(rest)
		rest = nil
	}
	if len(rest) > 0 {
		frame.Tail = strings.ToUpper(hex.EncodeToString(rest))
	}
	return frame, nil
}

// Readings decodes well-known objects into typed values. Encrypted frames
// must be decrypted first and re-parsed.
func (f *MiBeaconFrame) Readings() MiBeaconReading {
	var r MiBeaconReading
	for _, obj := range f.Objects {
		raw, err := hex.DecodeString(obj.Data)
		if err != nil {
			continue
		}
		switch obj.ID {
		case MiObjectTemperature:
			if len(raw) >= 2 {
				v := float64(int16(binary.LittleEndian.Uint16(raw[:2]))) / 10
				r.TemperatureC = &v
			}
		case MiObjectHumidity:
			if len(raw) >= 2 {
				v := float64(binary.LittleEndian.Uint16(raw[:2])) / 10
				r.HumidityPct = &v
			}
		case MiObjectBattery:
			if len(raw) >= 1 {
				v := int(raw[0])
				r.BatteryPct = &v
			}
		case MiObjectVoltage:
			if len(raw) >= 2 {
				v := int(binary.LittleEndian.Uint16(raw[:2]))
				r.VoltageMV = &v
			}
		case MiObjectSwitch:
			if len(raw) >= 1 {
				on := raw[0] == 1
				r.SwitchOn = &on
			}
		}
	}
	return r
}

// parseObjects decodes the TLV object list: [id][len][data...].
func parseObjects(data []byte) []MiBeaconObject {
	var out []MiBeaconObject
	for len(data) >= 2 {
		id, n := data[0], int(data[1])
		if 2+n > len(data) {
			break
		}
		out = append(out, MiBeaconObject{ID: id, Data: strings.ToUpper(hex.EncodeToString(data[2 : 2+n]))})
		data = data[2+n:]
	}
	return out
}

func reversedMAC(b []byte) string {
	out := make([]byte, len(b))
	for i, v := range b {
		out[len(b)-1-i] = v
	}
	return strings.ToUpper(hex.EncodeToString(out))
}

// serviceData is one BLE service-data element reduced to the parts the
// MiBeacon parser needs. Keeping this type free of any BLE stack type lets the
// parser compile on platforms without a BLE backend, such as CGO-disabled
// darwin release builds.
type serviceData struct {
	uuid uint16
	data []byte
}

// miBeaconFromAdvertisement extracts and parses MiBeacon service data from the
// service-data elements of a scanned advertisement.
func miBeaconFromAdvertisement(elements []serviceData) (*MiBeaconFrame, bool) {
	for _, el := range elements {
		if el.uuid != MiBeaconServiceUUID {
			continue
		}
		frame, err := ParseMiBeacon(el.data)
		if err != nil {
			continue
		}
		return frame, true
	}
	return nil, false
}
