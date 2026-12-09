package bluetooth

import (
	_ "embed"
	"fmt"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed device_database.yaml
var deviceDatabaseYAML []byte

type DeviceProfileSource struct {
	Label string `json:"label" yaml:"label"`
	URL   string `json:"url" yaml:"url"`
}

type DeviceProfile struct {
	Vendor     string                `json:"vendor" yaml:"vendor"`
	Product    string                `json:"product" yaml:"product"`
	Category   string                `json:"category" yaml:"category"`
	Protocol   string                `json:"protocol" yaml:"protocol"`
	Confidence string                `json:"confidence" yaml:"confidence"`
	Summary    string                `json:"summary" yaml:"summary"`
	Sources    []DeviceProfileSource `json:"sources" yaml:"sources"`
}

type deviceProfileRecord struct {
	Names   []string      `yaml:"names"`
	Profile DeviceProfile `yaml:"profile"`
}

type deviceProfileDatabase struct {
	Devices []deviceProfileRecord `yaml:"devices"`
}

var deviceProfileCatalog struct {
	once     sync.Once
	profiles map[string]DeviceProfile
	err      error
}

// DeviceProfileForName finds a known profile by case-insensitive advertised name.
func DeviceProfileForName(name string) (*DeviceProfile, error) {
	deviceProfileCatalog.once.Do(loadDeviceProfileCatalog)
	if deviceProfileCatalog.err != nil {
		return nil, deviceProfileCatalog.err
	}

	profile, ok := deviceProfileCatalog.profiles[normalizeProfileName(name)]
	if !ok {
		return nil, nil
	}
	profile.Sources = append([]DeviceProfileSource(nil), profile.Sources...)
	return &profile, nil
}

func loadDeviceProfileCatalog() {
	var database deviceProfileDatabase
	if err := yaml.Unmarshal(deviceDatabaseYAML, &database); err != nil {
		deviceProfileCatalog.err = fmt.Errorf("解析蓝牙设备信息数据库失败: %w", err)
		return
	}

	profiles := make(map[string]DeviceProfile)
	for index, record := range database.Devices {
		if len(record.Names) == 0 || record.Profile.Product == "" {
			deviceProfileCatalog.err = fmt.Errorf("蓝牙设备信息数据库第 %d 项缺少名称或产品信息", index+1)
			return
		}
		for _, name := range record.Names {
			key := normalizeProfileName(name)
			if key == "" {
				deviceProfileCatalog.err = fmt.Errorf("蓝牙设备信息数据库第 %d 项包含空名称", index+1)
				return
			}
			if _, exists := profiles[key]; exists {
				deviceProfileCatalog.err = fmt.Errorf("蓝牙设备信息数据库中的名称重复: %s", name)
				return
			}
			profiles[key] = record.Profile
		}
	}
	deviceProfileCatalog.profiles = profiles
}

func normalizeProfileName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
