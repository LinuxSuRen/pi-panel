package bluetooth

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
)

// xiaomiCompanyID is the Bluetooth SIG member ID (Xiaomi Inc.) used by
// battery-powered Xiaomi devices for their "present" advertisements.
const xiaomiCompanyID uint16 = 0x038f

// xiaomiBatteryType marks a Xiaomi battery-powered beacon device. Such
// devices only broadcast their presence and are not connectable, so
// remote power control is impossible.
const xiaomiBatteryType = "xiaomi_battery"

// parseXiaomiBeacon decodes the manufacturer-specific payload of a Xiaomi
// presence beacon: frame control (0x100a), product id, frame counter, a
// reversed MAC address and a trailing checksum byte.
func parseXiaomiBeacon(data []byte) (mac, product string, ok bool) {
	if len(data) < 12 || data[0] != 0x0a || data[1] != 0x10 {
		return "", "", false
	}
	product = fmt.Sprintf("%04X", binary.LittleEndian.Uint16(data[2:4]))
	reversed := data[5:11]
	var address []byte
	for i := len(reversed) - 1; i >= 0; i-- {
		address = append(address, reversed[i])
	}
	mac = strings.ToUpper(hex.EncodeToString(address))
	if !isUppercaseHex(mac, 12) || !isUppercaseHex(product, 4) {
		return "", "", false
	}
	return mac, product, true
}

// xiaomiBatteryDevice builds the persisted identity of a Xiaomi battery
// beacon discovered at the given adapter address.
func xiaomiBatteryDevice(address, mac, product string) Device {
	return Device{
		ID:        "xiaomi-" + mac,
		Name:      "小米电池",
		Address:   address,
		Serial:    product,
		MAC:       mac,
		Type:      xiaomiBatteryType,
		Transport: "ble",
	}
}

func isUppercaseHex(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
