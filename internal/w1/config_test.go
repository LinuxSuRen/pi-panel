package w1

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpsertAndParseOverlay(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		pin      int
		want     string
		changed  bool
		wantPin  int
		wantSeen bool
	}{
		{name: "append to empty", pin: 18, want: "dtoverlay=w1-gpio,gpiopin=18\n", changed: true, wantPin: 18, wantSeen: true},
		{name: "append to existing", content: "dtparam=i2c_arm=on\n", pin: 18,
			want: "dtparam=i2c_arm=on\ndtoverlay=w1-gpio,gpiopin=18\n", changed: true, wantPin: 18, wantSeen: true},
		{name: "replace default pin", content: "# temperature sensor\ndtoverlay=w1-gpio\n", pin: 18,
			want: "# temperature sensor\ndtoverlay=w1-gpio,gpiopin=18\n", changed: true, wantPin: 18, wantSeen: true},
		{name: "replace pullup variant", content: "dtoverlay=w1-gpio-pullup,gpiopin=4\n", pin: 18,
			want: "dtoverlay=w1-gpio,gpiopin=18\n", changed: true, wantPin: 18, wantSeen: true},
		{name: "idempotent", content: "dtoverlay=w1-gpio,gpiopin=18\n", pin: 18,
			want: "dtoverlay=w1-gpio,gpiopin=18\n", changed: false, wantPin: 18, wantSeen: true},
		{name: "keep other overlays", content: "dtoverlay=vc4-kms-v3d\ndtoverlay=w1-gpio,gpiopin=4\n",
			pin: 18, want: "dtoverlay=vc4-kms-v3d\ndtoverlay=w1-gpio,gpiopin=18\n", changed: true, wantPin: 18, wantSeen: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := Upsert(tc.content, tc.pin)
			if got != tc.want || changed != tc.changed {
				t.Fatalf("Upsert = %q, %v; want %q, %v", got, changed, tc.want, tc.changed)
			}
			pin, found := ParseOverlay(got)
			if pin != tc.wantPin || found != tc.wantSeen {
				t.Fatalf("ParseOverlay = %d, %v; want %d, %v", pin, found, tc.wantPin, tc.wantSeen)
			}
		})
	}
}

func TestEnableWritesOverlayAndBackup(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.txt")
	original := "dtparam=i2c_arm=on\n"
	if err := os.WriteFile(config, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := &Manager{
		Paths: []string{config},
		Root:  filepath.Join(dir, "missing-sysfs"),
		Now:   func() time.Time { return time.Date(2026, 11, 29, 21, 0, 0, 0, time.UTC) },
	}

	status := manager.Enable(18)
	if status.Error != "" {
		t.Fatal(status.Error)
	}
	if !status.Configured || status.Pin != 18 || !status.RebootRequired || status.Active {
		t.Fatalf("status = %+v", status)
	}
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != original+"dtoverlay=w1-gpio,gpiopin=18\n" {
		t.Fatalf("config = %q", raw)
	}
	backup := config + ".20261129210000" + backupSuffix
	raw, err = os.ReadFile(backup)
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if string(raw) != original {
		t.Fatalf("backup = %q", raw)
	}
	info, err := os.Stat(config)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}

	// A second call is a no-op and does not create another backup.
	second := manager.Enable(18)
	if second.BackupPath != "" || second.RebootRequired != status.RebootRequired {
		t.Fatalf("second status = %+v", second)
	}
	backups, err := filepath.Glob(config + ".*" + backupSuffix)
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v, %v", backups, err)
	}
}

func TestStatusIsActiveWhenSysfsExists(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.txt")
	sysfs := filepath.Join(dir, "w1")
	if err := os.WriteFile(config, []byte("dtoverlay=w1-gpio,gpiopin=18\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sysfs, 0o755); err != nil {
		t.Fatal(err)
	}
	manager := &Manager{Paths: []string{config}, Root: sysfs}
	status := manager.Status()
	if !status.Configured || status.Pin != 18 || !status.Active || status.RebootRequired {
		t.Fatalf("status = %+v", status)
	}
}

func TestEnableWithoutConfigReportsError(t *testing.T) {
	manager := &Manager{Paths: []string{filepath.Join(t.TempDir(), "absent.txt")}}
	status := manager.Enable(18)
	if status.Error != ErrConfigMissing.Error() {
		t.Fatalf("error = %q", status.Error)
	}
	if strings.TrimSpace(status.Error) == "" {
		t.Fatal("expected a readable error")
	}
}
