//go:build linux

package system

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestPasswordValidationRequiresAskpass(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "password")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(dir, "askpass")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nIFS= read -r password < '"+fifo+"'\nprintf '%s\\n' \"$password\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, script, password string
		wantErr                bool
	}{
		{"valid password", `test "$("$SUDO_ASKPASS")" = correct`, "correct", false},
		{"invalid password", `test "$("$SUDO_ASKPASS")" = correct`, "wrong", true},
		{"password not requested", "exit 0", "wrong", true},
		{"missing sudo", "exit 1", "correct", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", tc.script)
			cmd.Env = append(os.Environ(), "SUDO_ASKPASS="+helper)
			err := runPasswordValidation(ctx, cmd, fifo, tc.password)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validation error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
