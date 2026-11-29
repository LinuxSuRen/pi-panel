// Package sensor manages user-configured readout sensors.
package sensor

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LinuxSuRen/pi-panel/internal/board"
)

const (
	// TypeDS18B20 is the 1-Wire digital temperature sensor supported now.
	TypeDS18B20 = "ds18b20"
	// MaxNameRunes is the maximum user-visible length of a sensor name.
	MaxNameRunes = 32
	// DefaultRoot is the Linux sysfs root used by the w1-gpio driver.
	DefaultRoot = "/sys/bus/w1/devices"
)

var (
	// ErrInvalid means a sensor configuration is not usable.
	ErrInvalid = errors.New("sensor configuration is invalid")
	// ErrNotFound means no device matched the configured sensor.
	ErrNotFound = errors.New("sensor device was not found")
	// ErrRead means the kernel exposed an unreadable sensor sample.
	ErrRead = errors.New("sensor reading is invalid")

	addressPattern = regexp.MustCompile(`^28-[0-9a-f]{12}$`)
)

// Type describes a sensor model the UI can offer.
type Type struct {
	Type        string `json:"type"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Config is one persisted sensor definition.
type Config struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Pin     int    `json:"pin"`
	Address string `json:"address,omitempty"`
	Enabled bool   `json:"enabled"`
}

// Update is a partial sensor edit. Nil fields keep their current value.
type Update struct {
	Name    *string `json:"name"`
	Type    *string `json:"type"`
	Pin     *int    `json:"pin"`
	Address *string `json:"address"`
	Enabled *bool   `json:"enabled"`
}

// Reading is one temperature sample from a sensor.
type Reading struct {
	Celsius float64   `json:"celsius"`
	Source  string    `json:"source,omitempty"`
	Address string    `json:"address,omitempty"`
	At      time.Time `json:"at"`
}

// Device is a sensor currently visible in sysfs.
type Device struct {
	Address string  `json:"address"`
	Celsius float64 `json:"celsius"`
}

// SupportedTypes returns the models exposed by the management page.
func SupportedTypes() []Type {
	return []Type{{
		Type:        TypeDS18B20,
		Label:       "DS18B20",
		Description: "1-Wire 数字温度传感器，需启用 w1-gpio 并接 4.7kΩ 上拉电阻",
	}}
}

// Apply returns a new configuration with the requested fields changed.
func (u Update) Apply(current Config) (Config, error) {
	next := current
	if u.Name != nil {
		next.Name = *u.Name
	}
	if u.Type != nil {
		next.Type = *u.Type
	}
	if u.Pin != nil {
		next.Pin = *u.Pin
	}
	if u.Address != nil {
		next.Address = *u.Address
	}
	if u.Enabled != nil {
		next.Enabled = *u.Enabled
	}
	return Normalize(next)
}

// Normalize trims user input and validates a complete configuration.
func Normalize(value Config) (Config, error) {
	value.Name = strings.TrimSpace(value.Name)
	value.Type = strings.ToLower(strings.TrimSpace(value.Type))
	value.Address = strings.ToLower(strings.TrimSpace(value.Address))

	if value.Name == "" || utf8.RuneCountInString(value.Name) > MaxNameRunes {
		return Config{}, fmt.Errorf("%w: 名称需为 1–%d 个字符", ErrInvalid, MaxNameRunes)
	}
	for _, r := range value.Name {
		if unicode.IsControl(r) {
			return Config{}, fmt.Errorf("%w: 名称不能包含控制字符", ErrInvalid)
		}
	}
	if value.Type != TypeDS18B20 {
		return Config{}, fmt.Errorf("%w: 暂不支持型号 %q", ErrInvalid, value.Type)
	}
	if !board.Valid(value.Pin) {
		return Config{}, fmt.Errorf("%w: GPIO %d 不是可用引脚", ErrInvalid, value.Pin)
	}
	if value.Address != "" && !addressPattern.MatchString(value.Address) {
		return Config{}, fmt.Errorf("%w: DS18B20 地址格式应为 28-xxxxxxxxxxxx", ErrInvalid)
	}
	return value, nil
}

// Reader reads DS18B20 samples from Linux 1-Wire sysfs.
type Reader struct {
	// Root is injectable for tests; DefaultRoot is used when it is empty.
	Root string
}

// NewReader returns a reader rooted at root, or at DefaultRoot when empty.
func NewReader(root string) *Reader {
	if root == "" {
		root = DefaultRoot
	}
	return &Reader{Root: root}
}

// Discover lists DS18B20 devices currently present in sysfs.
func (r *Reader) Discover() []Device {
	entries, err := os.ReadDir(r.root())
	if err != nil {
		return nil
	}
	devices := make([]Device, 0, len(entries))
	for _, entry := range entries {
		address := strings.ToLower(entry.Name())
		// sysfs exposes w1 devices as symlinks, so DirEntry.IsDir() is false.
		// Match the address and try the sample instead of trusting the type bit.
		if !addressPattern.MatchString(address) {
			continue
		}
		celsius, err := r.readAddress(address)
		if err != nil {
			continue
		}
		devices = append(devices, Device{Address: address, Celsius: celsius})
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].Address < devices[j].Address })
	return devices
}

// Read takes a sample for cfg. An empty address means "the first discovered
// DS18B20", which is convenient when only one sensor is wired.
func (r *Reader) Read(cfg Config) (*Reading, error) {
	if cfg.Type != TypeDS18B20 {
		return nil, fmt.Errorf("%w: 暂不支持型号 %q", ErrInvalid, cfg.Type)
	}
	address := strings.ToLower(strings.TrimSpace(cfg.Address))
	if address == "" {
		devices := r.Discover()
		if len(devices) == 0 {
			return nil, fmt.Errorf("%w: 未发现 DS18B20，请检查接线与 w1-gpio 配置", ErrNotFound)
		}
		address = devices[0].Address
	}
	celsius, err := r.readAddress(address)
	if err != nil {
		return nil, err
	}
	return &Reading{
		Celsius: celsius,
		Source:  "1-wire",
		Address: address,
		At:      time.Now().UTC(),
	}, nil
}

func (r *Reader) root() string {
	if r == nil || r.Root == "" {
		return DefaultRoot
	}
	return r.Root
}

func (r *Reader) readAddress(address string) (float64, error) {
	if !addressPattern.MatchString(address) {
		return 0, fmt.Errorf("%w: DS18B20 地址格式应为 28-xxxxxxxxxxxx", ErrInvalid)
	}
	path := filepath.Join(r.root(), address, "w1_slave")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, fmt.Errorf("%w: %s", ErrNotFound, address)
		}
		return 0, fmt.Errorf("%w: %s: %v", ErrRead, address, err)
	}
	return parseSlave(raw)
}

func parseSlave(raw []byte) (float64, error) {
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 || !strings.HasSuffix(strings.TrimSpace(strings.ToUpper(lines[0])), "YES") {
		return 0, fmt.Errorf("%w: CRC 校验未通过", ErrRead)
	}
	content := strings.TrimSpace(lines[1])
	index := strings.LastIndex(content, "t=")
	if index < 0 {
		return 0, fmt.Errorf("%w: 缺少 t= 温度字段", ErrRead)
	}
	milli, err := strconv.ParseFloat(strings.TrimSpace(content[index+2:]), 64)
	if err != nil || milli < -55000 || milli > 125000 {
		return 0, fmt.Errorf("%w: 温度值超出 DS18B20 量程", ErrRead)
	}
	// w1_slave reports milli-degrees; expose one decimal place.
	return math.Round(milli/100) / 10, nil
}
