// Package w1 keeps the Raspberry Pi 1-Wire boot overlay in sync with the
// DS18B20 sensors configured in the panel.
package w1

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/sensor"
)

const (
	overlayPrefix = "dtoverlay=w1-gpio"
	backupSuffix  = ".pi-panel.bak"
)

// DefaultPaths lists the boot config locations used by Raspberry Pi OS.
// Bookworm uses /boot/firmware; older releases use /boot.
var DefaultPaths = []string{"/boot/firmware/config.txt", "/boot/config.txt"}

// ErrConfigMissing means no supported boot config was found on this host.
var ErrConfigMissing = errors.New("未找到 Raspberry Pi 启动配置文件")

// Info describes the current 1-Wire boot configuration and whether it is live.
type Info struct {
	Configured     bool   `json:"configured"`
	Pin            int    `json:"pin,omitempty"`
	Active         bool   `json:"active"`
	RebootRequired bool   `json:"reboot_required"`
	ConfigPath     string `json:"config_path,omitempty"`
	BackupPath     string `json:"backup_path,omitempty"`
	Error          string `json:"error,omitempty"`
}

// Manager updates and inspects the boot config. Paths, Root and Now are
// injectable so tests never touch a real Raspberry Pi.
type Manager struct {
	Paths []string
	Root  string
	Now   func() time.Time
}

func (m *Manager) paths() []string {
	if len(m.Paths) > 0 {
		return m.Paths
	}
	return DefaultPaths
}

func (m *Manager) configPath() (string, error) {
	for _, candidate := range m.paths() {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", ErrConfigMissing
}

func (m *Manager) sysfsRoot() string {
	if m.Root != "" {
		return m.Root
	}
	return sensor.DefaultRoot
}

func (m *Manager) timestamp() string {
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	return now().UTC().Format("20060102150405")
}

// Status reports the overlay line and whether the driver is already active.
// A configured overlay without sysfs devices means the Pi needs a reboot.
func (m *Manager) Status() Info {
	path, err := m.configPath()
	if err != nil {
		return Info{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Info{ConfigPath: path, Error: err.Error()}
	}
	pin, present := ParseOverlay(string(raw))
	active := directoryExists(m.sysfsRoot())
	return Info{
		Configured:     present,
		Pin:            pin,
		Active:         active,
		RebootRequired: present && !active,
		ConfigPath:     path,
	}
}

// Enable ensures config.txt loads w1-gpio on the requested pin. It backs up
// the original file before the first change and is safe to call repeatedly.
// Failures are returned in Info.Error so the sensor can still be saved.
func (m *Manager) Enable(pin int) Info {
	status := m.Status()
	path, err := m.configPath()
	if err != nil {
		status.Error = err.Error()
		return status
	}
	status.ConfigPath = path

	raw, err := os.ReadFile(path)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	updated, changed := Upsert(string(raw), pin)
	if !changed {
		return status
	}

	backup := fmt.Sprintf("%s.%s%s", path, m.timestamp(), backupSuffix)
	if err := os.WriteFile(backup, raw, 0o644); err != nil {
		status.Error = fmt.Sprintf("备份启动配置失败: %v", err)
		return status
	}
	status.BackupPath = backup

	if err := atomicWrite(path, []byte(updated)); err != nil {
		status.Error = fmt.Sprintf("写入启动配置失败: %v", err)
		return status
	}
	status.Configured = true
	status.Pin = pin
	status.RebootRequired = !status.Active
	return status
}

func directoryExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func atomicWrite(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".pi-panel-config-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// Upsert replaces every active w1-gpio overlay line with one targeting pin,
// or appends it when absent. It reports whether the content changed.
func Upsert(content string, pin int) (string, bool) {
	target := fmt.Sprintf("%s,gpiopin=%d", overlayPrefix, pin)
	lines := strings.Split(content, "\n")
	found, changed := false, false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		commented := strings.HasPrefix(trimmed, "#")
		body := strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
		if !isOneWireOverlay(body) {
			continue
		}
		if !found {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			if line != indent+target {
				lines[i] = indent + target
				changed = true
			}
			found = true
		} else if !commented {
			lines[i] = "# " + trimmed + " # disabled by pi-panel"
			changed = true
		}
	}
	if !found {
		switch {
		case content == "":
			return target + "\n", true
		case strings.HasSuffix(content, "\n"):
			return content + target + "\n", true
		default:
			return content + "\n" + target + "\n", true
		}
	}
	return strings.Join(lines, "\n"), changed
}

// ParseOverlay returns the configured 1-Wire pin and whether an overlay line
// exists. When gpiopin is omitted the kernel default (GPIO 4) is assumed.
func ParseOverlay(content string) (int, bool) {
	pin, found := 4, false
	for _, line := range strings.Split(content, "\n") {
		body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
		if !isOneWireOverlay(body) {
			continue
		}
		found = true
		if value := parsePin(body); value > 0 {
			pin = value
		}
	}
	return pin, found
}

func isOneWireOverlay(body string) bool {
	if !strings.HasPrefix(body, "dtoverlay=") {
		return false
	}
	name := strings.TrimSpace(strings.SplitN(strings.TrimPrefix(body, "dtoverlay="), ",", 2)[0])
	return name == "w1-gpio" || name == "w1-gpio-pullup"
}

func parsePin(body string) int {
	for _, part := range strings.Split(body, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && kv[0] == "gpiopin" {
			if value, err := strconv.Atoi(strings.TrimSpace(kv[1])); err == nil {
				return value
			}
		}
	}
	return 0
}
