package auth

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf8"
)

func TestGeneratePassword(t *testing.T) {
	password, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(password) != passwordLength {
		t.Fatalf("length = %d, want %d", len(password), passwordLength)
	}
	if !hasEveryClass(password) {
		t.Fatalf("password %q misses a character class", password)
	}
	other, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	if password == other {
		t.Fatal("two generated passwords must differ")
	}
}

func TestHashAndVerify(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(hash, "correct horse battery") {
		t.Fatal("valid password rejected")
	}
	if VerifyPassword(hash, "wrong") {
		t.Fatal("wrong password accepted")
	}
	if VerifyPassword("", "anything") {
		t.Fatal("empty hash accepted")
	}
}

func TestValidateNewPassword(t *testing.T) {
	if err := ValidateNewPassword("1234567890"); err != nil {
		t.Fatalf("10 characters rejected: %v", err)
	}
	if err := ValidateNewPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := ValidateNewPassword(""); err == nil {
		t.Fatal("empty password accepted")
	}
}

func TestInitialPasswordFile(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteInitialPasswordFile(dir, "secret")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(filepath.Join(dir, InitialPasswordFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "secret\n" {
		t.Fatalf("content = %q", raw)
	}
	if err := RemoveInitialPasswordFile(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("password file still exists")
	}
	if err := RemoveInitialPasswordFile(dir); err != nil {
		t.Fatalf("removing a missing file must be a no-op: %v", err)
	}
}

func TestSessions(t *testing.T) {
	s := NewSessions(time.Minute)
	now := time.Now()
	s.now = func() time.Time { return now }
	token, err := s.Create("admin")
	if err != nil {
		t.Fatal(err)
	}
	if user, ok := s.Lookup(token); !ok || user != "admin" {
		t.Fatalf("lookup = %q, %v", user, ok)
	}
	now = now.Add(2 * time.Minute)
	if _, ok := s.Lookup(token); ok {
		t.Fatal("expired session accepted")
	}
	token, _ = s.Create("admin")
	s.DeleteAll()
	if _, ok := s.Lookup(token); ok {
		t.Fatal("session survived DeleteAll")
	}
}
