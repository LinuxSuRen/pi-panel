// Package system reads host facts used by the panel header.
package system

import (
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Temperature is the SoC temperature reported by the Linux thermal sysfs.
type Temperature struct {
	Celsius float64 `json:"celsius"`
	Source  string  `json:"source,omitempty"`
}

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

// ReadTemperature reads the first valid thermal zone temperature. It returns
// nil when the host does not expose a usable sensor.
func ReadTemperature() *Temperature {
	return readTemperature("/sys/class/thermal")
}

func readTemperature(root string) *Temperature {
	paths, err := filepath.Glob(filepath.Join(root, "thermal_zone*/temp"))
	if err != nil {
		return nil
	}
	sort.Strings(paths)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		milli, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || milli <= 0 || milli > 200000 {
			continue
		}
		return &Temperature{
			Celsius: math.Round(milli/100) / 10,
			Source:  filepath.Base(filepath.Dir(path)),
		}
	}
	return nil
}
