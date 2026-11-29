package system

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// BusStatus describes whether a bus is usable from userspace.
type BusStatus struct {
	Enabled    bool     `json:"enabled"`
	Configured bool     `json:"configured,omitempty"`
	Devices    []string `json:"devices,omitempty"`
	Config     []string `json:"config,omitempty"`
	Note       string   `json:"note,omitempty"`
}

// Buses describes the common Raspberry Pi expansion buses.
type Buses struct {
	I2C  BusStatus `json:"i2c"`
	SPI  BusStatus `json:"spi"`
	UART BusStatus `json:"uart"`
}

type busPaths struct {
	dev     string
	sys     string
	config  string
	cmdline string
}

// DetectBuses inspects device nodes and boot configuration. It is read-only:
// a bus is considered enabled only when its userspace device node exists.
func DetectBuses() Buses {
	return readBuses(busPaths{
		dev:     "/dev",
		sys:     "/sys",
		config:  firstExisting("/boot/firmware/config.txt", "/boot/config.txt"),
		cmdline: firstExisting("/boot/firmware/cmdline.txt", "/boot/cmdline.txt"),
	})
}

func readBuses(paths busPaths) Buses {
	configLines := activeConfigLines(readFile(paths.config))
	cmdline := readFile(paths.cmdline)

	i2cDevices := globBase(paths.dev, "i2c-*")
	i2cConfig := filterLines(configLines, func(line string) bool {
		return strings.Contains(strings.ToLower(line), "i2c")
	})
	i2c := BusStatus{
		Enabled:    len(i2cDevices) > 0,
		Configured: anyLine(i2cConfig, isI2CEnabled),
		Devices:    i2cDevices,
		Config:     i2cConfig,
	}
	if !i2c.Enabled {
		if i2c.Configured {
			i2c.Note = "配置已启用，但尚无可用的 I2C 设备节点；可能需要重启"
		} else if hasDir(filepath.Join(paths.sys, "bus/i2c/devices")) {
			i2c.Note = "内核存在 I2C 适配器，但未暴露 /dev/i2c-*；请启用 i2c-dev 并重启"
		}
	}

	spiDevices := globBase(paths.dev, "spidev*")
	spiConfig := filterLines(configLines, func(line string) bool {
		return strings.Contains(strings.ToLower(line), "spi")
	})
	spi := BusStatus{
		Enabled:    len(spiDevices) > 0,
		Configured: anyLine(spiConfig, isSPIEnabled),
		Devices:    spiDevices,
		Config:     spiConfig,
	}
	if !spi.Enabled && spi.Configured {
		spi.Note = "配置已启用，但尚无可用的 SPI 设备节点；可能需要重启"
	}
	if anyLine(spiConfig, func(line string) bool {
		return strings.Contains(strings.ToLower(line), "nospi")
	}) {
		appendNote(&spi.Note, "nospi overlay 已禁用部分 SPI 引脚")
	}

	uartDevices := globUART(paths.dev)
	uartConfig := filterLines(configLines, func(line string) bool {
		value := strings.ToLower(line)
		return strings.Contains(value, "uart") || strings.Contains(value, "serial")
	})
	uart := BusStatus{
		Enabled:    len(uartDevices) > 0,
		Configured: anyLine(uartConfig, isUARTEnabled),
		Devices:    uartDevices,
		Config:     uartConfig,
	}
	for _, token := range strings.Fields(cmdline) {
		if strings.HasPrefix(token, "console=") &&
			(strings.Contains(token, "serial") || strings.Contains(token, "ttyAMA")) {
			appendNote(&uart.Note, "串口已被内核控制台占用，连接外设前需移除 console 参数")
			break
		}
	}
	if !uart.Enabled && uart.Configured {
		appendNote(&uart.Note, "配置已启用，但尚无可用的串口设备节点；可能需要重启")
	}

	return Buses{I2C: i2c, SPI: spi, UART: uart}
}

func isI2CEnabled(line string) bool {
	value := strings.ToLower(line)
	return strings.Contains(value, "dtparam=i2c_arm=on") ||
		strings.Contains(value, "dtparam=i2c=on") ||
		strings.HasPrefix(value, "dtoverlay=i2c")
}

func isSPIEnabled(line string) bool {
	value := strings.ToLower(line)
	return strings.Contains(value, "dtparam=spi=on") || strings.HasPrefix(value, "dtoverlay=spi")
}

func isUARTEnabled(line string) bool {
	value := strings.ToLower(line)
	return strings.Contains(value, "enable_uart=1") || strings.HasPrefix(value, "dtoverlay=uart")
}

func activeConfigLines(raw string) []string {
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

func filterLines(lines []string, keep func(string) bool) []string {
	var out []string
	for _, line := range lines {
		if keep(line) {
			out = append(out, line)
		}
	}
	return out
}

func anyLine(lines []string, match func(string) bool) bool {
	for _, line := range lines {
		if match(line) {
			return true
		}
	}
	return false
}

func globBase(dir, pattern string) []string {
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(matches))
	for _, path := range matches {
		names = append(names, filepath.Base(path))
	}
	sort.Strings(names)
	return names
}

func globUART(dir string) []string {
	seen := map[string]bool{}
	var names []string
	for _, pattern := range []string{"serial*", "ttyAMA*", "ttyS*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			continue
		}
		for _, path := range matches {
			name := filepath.Base(path)
			if target, err := os.Readlink(path); err == nil {
				name = fmt.Sprintf("%s → %s", name, filepath.Base(target))
			}
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

func firstExisting(paths ...string) string {
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

func readFile(path string) string {
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func hasDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func appendNote(current *string, note string) {
	if *current == "" {
		*current = note
		return
	}
	*current += "；" + note
}
