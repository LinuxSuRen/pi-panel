package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBootstrapAndReload(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Admin(); ok {
		t.Fatal("fresh store must not have an admin")
	}
	if err := s.BootstrapAdmin("admin", "hash-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.BootstrapAdmin("admin", "hash-2"); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("second bootstrap = %v, want ErrAdminExists", err)
	}

	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	admin, ok := reloaded.Admin()
	if !ok || admin.Username != "admin" || admin.PasswordHash != "hash-1" || !admin.MustChangePassword {
		t.Fatalf("unexpected admin after reload: %+v", admin)
	}
	info, err := os.Stat(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("panel.json mode = %o, want 600", info.Mode().Perm())
	}
}

func TestAliasRules(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAlias(17, "  摄像头开关  "); err != nil {
		t.Fatal(err)
	}
	state, ok := s.Pin(17)
	if !ok || state.Alias != "摄像头开关" {
		t.Fatalf("alias not trimmed: %+v", state)
	}
	if err := s.SetAlias(18, "摄像头开关"); !errors.Is(err, ErrAliasConflict) {
		t.Fatalf("duplicate alias = %v, want ErrAliasConflict", err)
	}
	if err := s.SetAlias(18, "camera switch"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAlias(19, "CAMERA SWITCH"); !errors.Is(err, ErrAliasConflict) {
		t.Fatalf("case-insensitive duplicate = %v, want ErrAliasConflict", err)
	}
	if err := s.SetAlias(17, string(make([]rune, 33))); !errors.Is(err, ErrAliasInvalid) {
		t.Fatalf("long alias = %v, want ErrAliasInvalid", err)
	}
	if err := s.SetAlias(0, "reserved"); !errors.Is(err, ErrPinInvalid) {
		t.Fatalf("reserved pin = %v, want ErrPinInvalid", err)
	}
	if err := s.SetAlias(17, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Pin(17); ok {
		t.Fatal("clearing an unmanaged alias should remove the pin entry")
	}
}

func TestSetLevelKeepsAlias(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAlias(17, "摄像头开关"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLevel(17, 1); err != nil {
		t.Fatal(err)
	}
	state, _ := s.Pin(17)
	if !state.Managed || state.Level != 1 || state.Alias != "摄像头开关" {
		t.Fatalf("unexpected state: %+v", state)
	}
	if err := s.SetLevel(17, 2); !errors.Is(err, ErrLevelInvalid) {
		t.Fatalf("level 2 = %v, want ErrLevelInvalid", err)
	}
	if err := s.SetAlias(17, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Pin(17); !ok {
		t.Fatal("clearing the alias must keep a managed pin")
	}
}

func TestCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("expected an error for corrupt JSON")
	}
}
