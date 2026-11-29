// Package system reads host facts used by the panel header.
package system

import (
	"os"
	"strings"
)

// Model returns the Raspberry Pi model from the device tree. It returns an
// empty string on hosts that do not expose one.
func Model() string {
	raw, err := os.ReadFile("/proc/device-tree/model")
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(raw), "\x00\n ")
}

// Hostname returns the host name.
func Hostname() string {
	name, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return name
}
