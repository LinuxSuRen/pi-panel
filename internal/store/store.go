// Package store persists the panel configuration next to the running service.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/LinuxSuRen/pi-panel/internal/board"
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
)

// Admin is the single administrator account of the panel.
type Admin struct {
	Username           string `json:"username"`
	PasswordHash       string `json:"password_hash"`
	MustChangePassword bool   `json:"must_change_password"`
}

// PinState is the persisted state of one GPIO pin.
type PinState struct {
	Alias   string `json:"alias,omitempty"`
	Level   int    `json:"level"`
	Managed bool   `json:"managed"`
}

// Data is the on-disk document.
type Data struct {
	Version int              `json:"version"`
	Admin   *Admin           `json:"admin,omitempty"`
	Pins    map[int]PinState `json:"pins"`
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
		s.data = Data{Version: currentVersion, Pins: map[int]PinState{}}
	case err != nil:
		return nil, fmt.Errorf("读取 %s: %w", s.path, err)
	default:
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
	if !board.Valid(pin) {
		return ErrPinInvalid
	}
	alias = strings.TrimSpace(alias)
	if err := validateAlias(alias); err != nil {
		return err
	}
	return s.update(func(d *Data) error {
		if alias != "" {
			for other, state := range d.Pins {
				if other != pin && state.Alias != "" && strings.EqualFold(state.Alias, alias) {
					return ErrAliasConflict
				}
			}
		}
		state := d.Pins[pin]
		state.Alias = alias
		if alias == "" && !state.Managed {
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
	out.Pins = make(map[int]PinState, len(d.Pins))
	for pin, state := range d.Pins {
		out.Pins[pin] = state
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
