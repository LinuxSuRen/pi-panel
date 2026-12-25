// Package store persists the panel configuration next to the running service.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
	"github.com/LinuxSuRen/pi-panel/internal/board"
	"github.com/LinuxSuRen/pi-panel/internal/sensor"
	"github.com/LinuxSuRen/pi-panel/internal/settings"
	"github.com/LinuxSuRen/pi-panel/internal/task"
)

const (
	fileName       = "panel.json"
	currentVersion = 1
	maxAliasRunes  = 32
)

var (
	// ErrAdminExists means the administrator account was already initialized.
	ErrAdminExists = errors.New("管理员账号已初始化")
	// ErrAdminMissing means the administrator account has not been initialized.
	ErrAdminMissing = errors.New("管理员账号未初始化")
	// ErrAliasConflict means another pin already uses the same alias.
	ErrAliasConflict = errors.New("别名已被其他引脚使用")
	// ErrAliasInvalid means the alias is empty after trimming, too long or
	// contains control characters.
	ErrAliasInvalid = errors.New("别名格式不正确")
	// ErrPinInvalid means the pin is not exposed by the supported board.
	ErrPinInvalid = errors.New("引脚编号无效")
	// ErrLevelInvalid means the requested level is not 0 or 1.
	ErrLevelInvalid = errors.New("电平只能是 0 或 1")
	// ErrTaskMissing means the task ID does not exist.
	ErrTaskMissing = errors.New("定时任务不存在")
	// ErrSensorMissing means the sensor ID does not exist.
	ErrSensorMissing = errors.New("传感器不存在")
	// ErrSensorInvalid means the sensor definition is not usable.
	ErrSensorInvalid = errors.New("传感器配置不正确")
	// ErrSensorConflict means another sensor already uses the same name.
	ErrSensorConflict    = errors.New("传感器名称已被使用")
	ErrBluetoothMissing  = errors.New("蓝牙设备不存在")
	ErrBluetoothConflict = errors.New("蓝牙设备已添加")
	// ErrXiaomiMissing means the Xiaomi Mesh device or login state does not exist.
	ErrXiaomiMissing = errors.New("小米蓝牙设备不存在或未登录")
	// ErrXiaomiInvalid means the extracted Mesh keys are not usable.
	ErrXiaomiInvalid = errors.New("小米 Mesh 密钥格式不正确")
)

// Admin is the single administrator account of the panel.
type Admin struct {
	Username           string `json:"username"`
	PasswordHash       string `json:"password_hash"`
	MustChangePassword bool   `json:"must_change_password"`
}

// PinState is the persisted state of one GPIO pin.
type PinState struct {
	Alias string `json:"alias,omitempty"`
	Level int    `json:"level"`
	// Inverted means a low level turns the device on (low-trigger relay).
	Inverted bool `json:"inverted,omitempty"`
	Managed  bool `json:"managed"`
}

// Data is the on-disk document.
type Data struct {
	Version          int                `json:"version"`
	Admin            *Admin             `json:"admin,omitempty"`
	Pins             map[int]PinState   `json:"pins"`
	Tasks            []task.Task        `json:"tasks,omitempty"`
	Settings         settings.Settings  `json:"settings,omitempty"`
	Sensors          []sensor.Config    `json:"sensors,omitempty"`
	BluetoothDevices []bluetooth.Device `json:"bluetooth_devices,omitempty"`
	Xiaomi           *XiaomiState       `json:"xiaomi,omitempty"`
}

// XiaomiState is the persisted Mi Home Bluetooth Mesh login state.
type XiaomiState struct {
	Keys    *XiaomiKeys    `json:"keys,omitempty"`
	Devices []XiaomiDevice `json:"devices,omitempty"`
}

// XiaomiKeys is the Mesh key material extracted from a Mi Home account.
// The panel file is written with mode 0600, so the keys can live next to the
// rest of the configuration without a separate secret store.
type XiaomiKeys struct {
	NetKey  string `json:"net_key"`
	AppKey  string `json:"app_key"`
	IVIndex int    `json:"iv_index"`
	// Imported is true once the local BlueZ Mesh node accepted the keys.
	Imported bool `json:"imported"`
}

// XiaomiDevice is one Mi Home device controlled over Bluetooth Mesh.
type XiaomiDevice struct {
	DID        string `json:"did"`
	Name       string `json:"name"`
	Model      string `json:"model"`
	MAC        string `json:"mac,omitempty"`
	Room       string `json:"room,omitempty"`
	Unicast    uint16 `json:"unicast"`
	HasUnicast bool   `json:"has_unicast"`
	On         *bool  `json:"on,omitempty"`
	// Direct GATT control secrets (never logged).
	GattLTMK  string `json:"gatt_ltmk,omitempty"`
	DeviceKey string `json:"device_key,omitempty"`
}

// Store guards the panel document and writes it atomically.
type Store struct {
	mu   sync.RWMutex
	dir  string
	path string
	data Data
}

// Open loads the document from dir, creating the directory when needed.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("数据目录不能为空")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录 %s: %w", dir, err)
	}
	s := &Store{dir: dir, path: filepath.Join(dir, fileName)}
	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.data = Data{
			Version:  currentVersion,
			Pins:     map[int]PinState{},
			Settings: settings.Default(),
			Sensors:  []sensor.Config{},
		}
	case err != nil:
		return nil, fmt.Errorf("读取 %s: %w", s.path, err)
	default:
		s.data.Settings = settings.Default()
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, fmt.Errorf("解析 %s: %w", s.path, err)
		}
		if s.data.Version > currentVersion {
			return nil, fmt.Errorf("%s 的数据版本 %d 高于本程序支持的版本 %d", s.path, s.data.Version, currentVersion)
		}
		if s.data.Version == 0 {
			s.data.Version = currentVersion
		}
		if s.data.Pins == nil {
			s.data.Pins = map[int]PinState{}
		}
		if s.data.Settings.Thermal.IsZero() {
			s.data.Settings.Thermal = settings.DefaultThermalProtection()
		}
		// The file contains a password hash; keep it private even if it was
		// copied in with a wider mode.
		if info, statErr := os.Stat(s.path); statErr == nil && info.Mode().Perm() != 0o600 {
			if chmodErr := os.Chmod(s.path, 0o600); chmodErr != nil {
				return nil, fmt.Errorf("收紧 %s 权限: %w", s.path, chmodErr)
			}
		}
	}
	return s, nil
}

// Path returns the document path.
func (s *Store) Path() string { return s.path }

// Pins returns a copy of every persisted pin state.
func (s *Store) Pins() map[int]PinState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[int]PinState, len(s.data.Pins))
	for pin, state := range s.data.Pins {
		out[pin] = state
	}
	return out
}

// Pin returns the state of a single pin.
func (s *Store) Pin(pin int) (PinState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, ok := s.data.Pins[pin]
	return state, ok
}

// Admin returns the administrator account.
func (s *Store) Admin() (Admin, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.Admin == nil {
		return Admin{}, false
	}
	return *s.data.Admin, true
}

// Settings returns a copy of the persistent system settings.
func (s *Store) Settings() settings.Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Settings.Clone()
}

// SetSwitchesRequireConfirm persists the switch confirmation policy.
func (s *Store) SetSwitchesRequireConfirm(enabled bool) error {
	return s.update(func(d *Data) error {
		d.Settings.Switches.RequireConfirm = enabled
		return nil
	})
}

// SetMCPEnabled persists the MCP endpoint setting.
func (s *Store) SetMCPEnabled(enabled bool) error {
	return s.update(func(d *Data) error {
		d.Settings.MCP.Enabled = enabled
		return nil
	})
}

// UpdateSSO validates and persists the home-gate single sign-on configuration.
func (s *Store) UpdateSSO(update settings.SSOUpdate) (settings.SSO, error) {
	var next settings.SSO
	err := s.update(func(d *Data) error {
		value, err := update.Apply(d.Settings.SSO)
		if err != nil {
			return err
		}
		d.Settings.SSO = value
		next = value
		return nil
	})
	return next, err
}

// UpdateThermalProtection validates and persists user-editable thermal fields.
func (s *Store) UpdateThermalProtection(update settings.ThermalUpdate) (settings.ThermalProtection, error) {
	var next settings.ThermalProtection
	err := s.update(func(d *Data) error {
		value, err := update.Apply(d.Settings.Thermal)
		if err != nil {
			return err
		}
		d.Settings.Thermal = value
		next = value
		return nil
	})
	return next, err
}

// MarkThermalTriggered records a protection action and its optional error.
func (s *Store) MarkThermalTriggered(at time.Time, celsius float64, actionErr error) error {
	return s.update(func(d *Data) error {
		triggeredAt := at.UTC()
		d.Settings.Thermal.LastTriggeredAt = &triggeredAt
		d.Settings.Thermal.LastTriggeredCelsius = celsius
		d.Settings.Thermal.LastError = ""
		if actionErr != nil {
			d.Settings.Thermal.LastError = actionErr.Error()
		}
		return nil
	})
}

// BootstrapAdmin creates the administrator account. It fails if one exists.
func (s *Store) BootstrapAdmin(username, passwordHash string) error {
	if username == "" || passwordHash == "" {
		return errors.New("管理员用户名和密码哈希不能为空")
	}
	return s.update(func(d *Data) error {
		if d.Admin != nil {
			return ErrAdminExists
		}
		d.Admin = &Admin{
			Username:           username,
			PasswordHash:       passwordHash,
			MustChangePassword: true,
		}
		return nil
	})
}

// SetAdminPassword replaces the password hash and the change-password flag.
func (s *Store) SetAdminPassword(passwordHash string, mustChange bool) error {
	if passwordHash == "" {
		return errors.New("密码哈希不能为空")
	}
	return s.update(func(d *Data) error {
		if d.Admin == nil {
			return ErrAdminMissing
		}
		d.Admin.PasswordHash = passwordHash
		d.Admin.MustChangePassword = mustChange
		return nil
	})
}

// SetAlias sets or clears the alias of pin.
func (s *Store) SetAlias(pin int, alias string) error {
	return s.setPin(pin, &alias, nil)
}

// SetInverted controls whether a low level means the device is on.
func (s *Store) SetInverted(pin int, inverted bool) error {
	return s.setPin(pin, nil, &inverted)
}

// SetPinConfig applies the alias and the level interpretation in one write.
// Nil fields are left untouched.
func (s *Store) SetPinConfig(pin int, alias *string, inverted *bool) error {
	return s.setPin(pin, alias, inverted)
}

func (s *Store) setPin(pin int, alias *string, inverted *bool) error {
	if !board.Valid(pin) {
		return ErrPinInvalid
	}
	var trimmed string
	if alias != nil {
		trimmed = strings.TrimSpace(*alias)
		if err := validateAlias(trimmed); err != nil {
			return err
		}
	}
	return s.update(func(d *Data) error {
		state := d.Pins[pin]
		if alias != nil {
			if trimmed != "" {
				for other, otherState := range d.Pins {
					if other != pin && otherState.Alias != "" && strings.EqualFold(otherState.Alias, trimmed) {
						return ErrAliasConflict
					}
				}
			}
			state.Alias = trimmed
		}
		if inverted != nil {
			state.Inverted = *inverted
		}
		if state.Alias == "" && !state.Managed && !state.Inverted {
			delete(d.Pins, pin)
			return nil
		}
		d.Pins[pin] = state
		return nil
	})
}

// SetLevel records the level of pin and marks the pin as managed.
func (s *Store) SetLevel(pin int, level int) error {
	if !board.Valid(pin) {
		return ErrPinInvalid
	}
	if level != 0 && level != 1 {
		return ErrLevelInvalid
	}
	return s.update(func(d *Data) error {
		state := d.Pins[pin]
		state.Level = level
		state.Managed = true
		d.Pins[pin] = state
		return nil
	})
}

// Tasks returns a copy of every saved task.
func (s *Store) Tasks() []task.Task {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]task.Task, len(s.data.Tasks))
	copy(out, s.data.Tasks)
	return out
}

// AddTask stores a new task. An empty ID is generated by the task package.
func (s *Store) AddTask(value task.Task) (task.Task, error) {
	if !board.Valid(value.Pin) {
		return task.Task{}, ErrPinInvalid
	}
	stored := value
	err := s.update(func(d *Data) error {
		if stored.ID == "" {
			return errors.New("任务 ID 不能为空")
		}
		for _, existing := range d.Tasks {
			if existing.ID == stored.ID {
				return errors.New("任务 ID 已存在")
			}
		}
		if stored.CreatedAt.IsZero() {
			stored.CreatedAt = time.Now()
		}
		d.Tasks = append(d.Tasks, stored)
		return nil
	})
	return stored, err
}

// SetTaskEnabled pauses or resumes a task without deleting it.
func (s *Store) SetTaskEnabled(id string, enabled bool) error {
	return s.update(func(d *Data) error {
		for i := range d.Tasks {
			if d.Tasks[i].ID == id {
				d.Tasks[i].Enabled = enabled
				return nil
			}
		}
		return ErrTaskMissing
	})
}

// DeleteTask removes a task by ID.
func (s *Store) DeleteTask(id string) error {
	return s.update(func(d *Data) error {
		for i, existing := range d.Tasks {
			if existing.ID == id {
				d.Tasks = append(d.Tasks[:i], d.Tasks[i+1:]...)
				return nil
			}
		}
		return ErrTaskMissing
	})
}

// ReplaceTemporaryTask atomically replaces the pending auto-off task for a pin.
func (s *Store) ReplaceTemporaryTask(value task.Task) error {
	if !board.Valid(value.Pin) {
		return ErrPinInvalid
	}
	return s.update(func(d *Data) error {
		kept := d.Tasks[:0]
		for _, existing := range d.Tasks {
			if existing.Pin == value.Pin && existing.Temporary {
				continue
			}
			kept = append(kept, existing)
		}
		d.Tasks = append(kept, value)
		return nil
	})
}

// DeleteTemporaryTask removes the pending auto-off task for a pin, if any.
func (s *Store) DeleteTemporaryTask(pin int) error {
	return s.update(func(d *Data) error {
		kept := d.Tasks[:0]
		for _, existing := range d.Tasks {
			if existing.Pin == pin && existing.Temporary {
				continue
			}
			kept = append(kept, existing)
		}
		d.Tasks = kept
		return nil
	})
}

// TemporaryTask returns the pending auto-off task for a pin.
func (s *Store) TemporaryTask(pin int) (task.Task, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var found task.Task
	for _, existing := range s.data.Tasks {
		if existing.Pin == pin && existing.Temporary && existing.Enabled &&
			(found.ID == "" || existing.At.After(found.At)) {
			found = existing
		}
	}
	return found, found.ID != ""
}

// MarkTaskRun records the execution time and disables one-shot tasks.
func (s *Store) MarkTaskRun(id string, at time.Time) error {
	return s.update(func(d *Data) error {
		for i := range d.Tasks {
			if d.Tasks[i].ID != id {
				continue
			}
			run := at
			d.Tasks[i].LastRun = &run
			if d.Tasks[i].Repeat == task.RepeatOnce {
				d.Tasks[i].Enabled = false
			}
			return nil
		}
		return ErrTaskMissing
	})
}

// Sensors returns a copy of every configured sensor.
func (s *Store) Sensors() []sensor.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]sensor.Config(nil), s.data.Sensors...)
}

// BluetoothDevices returns a copy of the configured Bluetooth devices.
func (s *Store) BluetoothDevices() []bluetooth.Device {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]bluetooth.Device(nil), s.data.BluetoothDevices...)
}

func (s *Store) AddBluetoothDevice(device bluetooth.Device) error {
	device.Name = strings.TrimSpace(device.Name)
	if err := bluetooth.Validate(device); err != nil {
		return err
	}
	return s.update(func(d *Data) error {
		for _, existing := range d.BluetoothDevices {
			if existing.ID == device.ID {
				return ErrBluetoothConflict
			}
		}
		d.BluetoothDevices = append(d.BluetoothDevices, device)
		return nil
	})
}

func (s *Store) DeleteBluetoothDevice(id string) error {
	return s.update(func(d *Data) error {
		for i, device := range d.BluetoothDevices {
			if device.ID == id {
				d.BluetoothDevices = append(d.BluetoothDevices[:i], d.BluetoothDevices[i+1:]...)
				return nil
			}
		}
		return ErrBluetoothMissing
	})
}

// Xiaomi returns a copy of the persisted Mi Home Bluetooth Mesh state.
func (s *Store) Xiaomi() XiaomiState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.Xiaomi == nil {
		return XiaomiState{}
	}
	out := XiaomiState{Devices: append([]XiaomiDevice(nil), s.data.Xiaomi.Devices...)}
	for i := range out.Devices {
		if s.data.Xiaomi.Devices[i].On != nil {
			on := *s.data.Xiaomi.Devices[i].On
			out.Devices[i].On = &on
		}
	}
	if s.data.Xiaomi.Keys != nil {
		keys := *s.data.Xiaomi.Keys
		out.Keys = &keys
	}
	return out
}

// SaveXiaomiLogin replaces the stored keys and device list after a successful
// QR login. On/off states of devices that still exist are preserved.
func (s *Store) SaveXiaomiLogin(keys XiaomiKeys, devices []XiaomiDevice) ([]XiaomiDevice, error) {
	normalized, err := normalizeXiaomiKeys(keys)
	if err != nil {
		return nil, err
	}
	stored := make([]XiaomiDevice, 0, len(devices))
	for _, device := range devices {
		device.DID = strings.TrimSpace(device.DID)
		if device.DID == "" {
			continue
		}
		device.Name = strings.TrimSpace(device.Name)
		device.Model = strings.TrimSpace(device.Model)
		device.MAC = strings.TrimSpace(device.MAC)
		device.Room = strings.TrimSpace(device.Room)
		stored = append(stored, device)
	}
	err = s.update(func(d *Data) error {
		previous := make(map[string]bool, len(stored))
		if d.Xiaomi != nil && d.Xiaomi.Keys != nil &&
			d.Xiaomi.Keys.NetKey == normalized.NetKey && d.Xiaomi.Keys.AppKey == normalized.AppKey {
			// A repeated confirmation for the same account keeps the local Mesh
			// import flag instead of pretending the keys were never imported.
			normalized.Imported = d.Xiaomi.Keys.Imported
		}
		if d.Xiaomi != nil {
			for _, device := range d.Xiaomi.Devices {
				if device.On != nil {
					previous[device.DID] = *device.On
				}
			}
		}
		for i := range stored {
			if stored[i].On != nil {
				continue
			}
			if on, ok := previous[stored[i].DID]; ok {
				value := on
				stored[i].On = &value
			}
		}
		d.Xiaomi = &XiaomiState{Keys: &normalized, Devices: stored}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := append([]XiaomiDevice(nil), stored...)
	for i := range out {
		if stored[i].On != nil {
			on := *stored[i].On
			out[i].On = &on
		}
	}
	return out, nil
}

// SetXiaomiKeysImported records whether the local BlueZ node accepted the keys.
func (s *Store) SetXiaomiKeysImported(imported bool) error {
	return s.update(func(d *Data) error {
		if d.Xiaomi == nil || d.Xiaomi.Keys == nil {
			return ErrXiaomiMissing
		}
		d.Xiaomi.Keys.Imported = imported
		return nil
	})
}

// SetXiaomiDevicePower records the last known on/off state of a device.
func (s *Store) SetXiaomiDevicePower(did string, on bool) (XiaomiDevice, error) {
	var updated XiaomiDevice
	err := s.update(func(d *Data) error {
		if d.Xiaomi == nil {
			return ErrXiaomiMissing
		}
		for i := range d.Xiaomi.Devices {
			if d.Xiaomi.Devices[i].DID != did {
				continue
			}
			value := on
			d.Xiaomi.Devices[i].On = &value
			updated = d.Xiaomi.Devices[i]
			return nil
		}
		return ErrXiaomiMissing
	})
	if err != nil {
		return XiaomiDevice{}, err
	}
	if updated.On != nil {
		on := *updated.On
		updated.On = &on
	}
	return updated, nil
}

// normalizeXiaomiKeys validates the hex key material and canonicalises case.
func normalizeXiaomiKeys(keys XiaomiKeys) (XiaomiKeys, error) {
	keys.NetKey = strings.ToLower(strings.TrimSpace(keys.NetKey))
	keys.AppKey = strings.ToLower(strings.TrimSpace(keys.AppKey))
	if _, err := decodeXiaomiKey(keys.NetKey); err != nil {
		return XiaomiKeys{}, fmt.Errorf("%w：网络密钥无效", ErrXiaomiInvalid)
	}
	if _, err := decodeXiaomiKey(keys.AppKey); err != nil {
		return XiaomiKeys{}, fmt.Errorf("%w：应用密钥无效", ErrXiaomiInvalid)
	}
	if keys.IVIndex < 0 {
		return XiaomiKeys{}, fmt.Errorf("%w：IV 索引无效", ErrXiaomiInvalid)
	}
	return keys, nil
}

// decodeXiaomiKey turns a 32-character hex string into 16 key bytes.
func decodeXiaomiKey(value string) ([]byte, error) {
	raw, err := hex.DecodeString(value)
	if err != nil {
		return nil, err
	}
	if len(raw) != 16 {
		return nil, fmt.Errorf("密钥长度必须为 16 字节")
	}
	return raw, nil
}

// AddSensor validates and stores a new sensor. An empty ID is generated.
func (s *Store) AddSensor(value sensor.Config) (sensor.Config, error) {
	stored, err := sensor.Normalize(value)
	if err != nil {
		return sensor.Config{}, fmt.Errorf("%w: %v", ErrSensorInvalid, err)
	}
	if stored.ID == "" {
		stored.ID, err = newSensorID()
		if err != nil {
			return sensor.Config{}, err
		}
	}
	err = s.update(func(d *Data) error {
		for _, existing := range d.Sensors {
			if existing.ID == stored.ID {
				return fmt.Errorf("传感器 ID 已存在")
			}
			if strings.EqualFold(existing.Name, stored.Name) {
				return ErrSensorConflict
			}
		}
		d.Sensors = append(d.Sensors, stored)
		return nil
	})
	return stored, err
}

// UpdateSensor applies a partial edit to an existing sensor.
func (s *Store) UpdateSensor(id string, update sensor.Update) (sensor.Config, error) {
	var stored sensor.Config
	err := s.update(func(d *Data) error {
		for i := range d.Sensors {
			if d.Sensors[i].ID != id {
				continue
			}
			value, err := update.Apply(d.Sensors[i])
			if err != nil {
				return fmt.Errorf("%w: %v", ErrSensorInvalid, err)
			}
			value.ID = d.Sensors[i].ID
			for j, existing := range d.Sensors {
				if j != i && strings.EqualFold(existing.Name, value.Name) {
					return ErrSensorConflict
				}
			}
			d.Sensors[i] = value
			stored = value
			return nil
		}
		return ErrSensorMissing
	})
	return stored, err
}

// DeleteSensor removes a sensor by ID.
func (s *Store) DeleteSensor(id string) error {
	return s.update(func(d *Data) error {
		for i, existing := range d.Sensors {
			if existing.ID == id {
				d.Sensors = append(d.Sensors[:i], d.Sensors[i+1:]...)
				return nil
			}
		}
		return ErrSensorMissing
	})
}

func newSensorID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func validateAlias(alias string) error {
	if alias == "" {
		return nil
	}
	if utf8.RuneCountInString(alias) > maxAliasRunes {
		return fmt.Errorf("%w：最多 %d 个字符", ErrAliasInvalid, maxAliasRunes)
	}
	for _, r := range alias {
		if unicode.IsControl(r) {
			return ErrAliasInvalid
		}
	}
	return nil
}

func (s *Store) update(apply func(*Data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data.clone()
	if err := apply(&next); err != nil {
		return err
	}
	if err := s.write(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

func (d Data) clone() Data {
	out := d
	if d.Admin != nil {
		admin := *d.Admin
		out.Admin = &admin
	}
	out.Settings = d.Settings.Clone()
	out.Pins = make(map[int]PinState, len(d.Pins))
	for pin, state := range d.Pins {
		out.Pins[pin] = state
	}
	out.Tasks = append([]task.Task(nil), d.Tasks...)
	out.Sensors = append([]sensor.Config(nil), d.Sensors...)
	out.BluetoothDevices = append([]bluetooth.Device(nil), d.BluetoothDevices...)
	if d.Xiaomi != nil {
		state := &XiaomiState{Devices: append([]XiaomiDevice(nil), d.Xiaomi.Devices...)}
		if d.Xiaomi.Keys != nil {
			keys := *d.Xiaomi.Keys
			state.Keys = &keys
		}
		for i := range state.Devices {
			if d.Xiaomi.Devices[i].On != nil {
				on := *d.Xiaomi.Devices[i].On
				state.Devices[i].On = &on
			}
		}
		out.Xiaomi = state
	}
	return out
}

func (s *Store) write(data Data) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeAtomic(s.path, raw, 0o600)
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".panel-*.tmp")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(perm); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if dirFile, err := os.Open(dir); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return nil
}
