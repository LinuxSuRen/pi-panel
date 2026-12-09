package bluetooth

import (
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"unicode"
)

func classicDevice(name, address, kind string) (Device, error) {
	mac, err := net.ParseMAC(address)
	if err != nil || len(mac) != 6 {
		return Device{}, errors.New("蓝牙设备地址无效")
	}

	id := strings.ToUpper(hex.EncodeToString(mac))
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if runes := []rune(name); len(runes) > 32 {
		name = string(runes[:32])
	}
	device := Device{ID: "classic-" + id, Name: name, Address: id, MAC: id, Type: kind}
	if err := Validate(device); err != nil {
		return Device{}, err
	}
	return device, nil
}

func classicKind(class uint32) string {
	switch class & 0x1f00 {
	case 0x0100:
		return "computer"
	case 0x0200:
		return "phone"
	case 0x0300:
		return "network"
	case 0x0400:
		switch (class & 0xfc) >> 2 {
		case 1, 2, 6:
			return "headphones"
		default:
			return "audio"
		}
	case 0x0500:
		return "peripheral"
	case 0x0600:
		return "imaging"
	case 0x0700:
		return "wearable"
	case 0x0800:
		return "toy"
	case 0x0900:
		return "health"
	default:
		return "unknown"
	}
}
