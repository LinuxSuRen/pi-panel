// Package auth handles the administrator password and browser sessions.
package auth

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// InitialPasswordFile is the file name used to hand the generated password to
// the operator on first start.
const InitialPasswordFile = "initial-admin-password"

const (
	passwordLength   = 20
	minPasswordRunes = 10
	maxPasswordBytes = 72 // bcrypt input limit
)

var (
	// ErrPasswordTooShort is returned when a new password has too few characters.
	ErrPasswordTooShort = fmt.Errorf("密码至少需要 %d 个字符", minPasswordRunes)
	// ErrPasswordTooLong is returned when a new password exceeds bcrypt's limit.
	ErrPasswordTooLong = errors.New("密码过长")
	// ErrPasswordEmpty is returned when a password is empty.
	ErrPasswordEmpty = errors.New("密码不能为空")
)

// Character classes exclude characters that are easy to confuse when read from
// a terminal: 0/O, 1/l/I.
var passwordClasses = []string{
	"ABCDEFGHJKLMNPQRSTUVWXYZ",
	"abcdefghijkmnopqrstuvwxyz",
	"23456789",
	"!@#$%^&*",
}

// GeneratePassword returns a cryptographically random password that contains at
// least one character from every class.
func GeneratePassword() (string, error) {
	all := strings.Join(passwordClasses, "")
	for {
		var b strings.Builder
		for i := 0; i < passwordLength; i++ {
			idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(all))))
			if err != nil {
				return "", err
			}
			b.WriteByte(all[idx.Int64()])
		}
		password := b.String()
		if hasEveryClass(password) {
			return password, nil
		}
	}
}

func hasEveryClass(password string) bool {
	for _, class := range passwordClasses {
		if !strings.ContainsAny(password, class) {
			return false
		}
	}
	return true
}

// HashPassword hashes password with bcrypt.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// VerifyPassword reports whether password matches hash.
func VerifyPassword(hash, password string) bool {
	if hash == "" || password == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// ValidateNewPassword enforces the password policy for user-chosen passwords.
func ValidateNewPassword(password string) error {
	if password == "" {
		return ErrPasswordEmpty
	}
	if utf8.RuneCountInString(password) < minPasswordRunes {
		return ErrPasswordTooShort
	}
	if len(password) > maxPasswordBytes {
		return ErrPasswordTooLong
	}
	return nil
}

// WriteInitialPasswordFile stores the bootstrap password with mode 0600 and
// returns its path.
func WriteInitialPasswordFile(dir, password string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := InitialPasswordPath(dir)
	file, err := os.CreateTemp(dir, ".password-*.tmp")
	if err != nil {
		return "", err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return "", err
	}
	if _, err := file.WriteString(password + "\n"); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return path, nil
}

// RemoveInitialPasswordFile deletes the bootstrap password file. A missing file
// is not an error.
func RemoveInitialPasswordFile(dir string) error {
	err := os.Remove(InitialPasswordPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// InitialPasswordPath returns the bootstrap password path for dir.
func InitialPasswordPath(dir string) string {
	return filepath.Join(dir, InitialPasswordFile)
}
