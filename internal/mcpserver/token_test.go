package mcpserver

import (
	"os"
	"testing"
)

func TestResolveTokenGeneratesAndReuses(t *testing.T) {
	dir := t.TempDir()
	token, path, err := ResolveToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != tokenSize*2 {
		t.Fatalf("token length = %d, want %d", len(token), tokenSize*2)
	}
	if path != TokenPath(dir) {
		t.Fatalf("path = %q, want %q", path, TokenPath(dir))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("token file mode = %o, want 600", mode)
	}

	again, againPath, err := ResolveToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if again != token || againPath != path {
		t.Fatalf("second resolve = %q %q, want %q %q", again, againPath, token, path)
	}
}

func TestResolveTokenUsesExplicitTokenWithoutFile(t *testing.T) {
	dir := t.TempDir()
	token, path, err := ResolveToken(dir, "my-explicit-token")
	if err != nil {
		t.Fatal(err)
	}
	if token != "my-explicit-token" || path != "" {
		t.Fatalf("explicit token = %q %q", token, path)
	}
	if _, err := os.Stat(TokenPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("explicit token should not create a file: %v", err)
	}
}

func TestResolveTokenRejectsEmptyFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(TokenPath(dir), []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveToken(dir, ""); err == nil {
		t.Fatal("empty token file should be rejected")
	}
}
