package meshsetup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// fakeHost simulates one Linux machine: which binaries exist, which files are
// present, which systemd units are active and what the commands report.
type fakeHost struct {
	lookPath  map[string]bool
	files     map[string]bool
	units     map[string]bool
	adapters  []string
	runs      []string
	installOK bool
	euid      int
	crypto    bool
	// modprobeFiles maps a glob pattern to matching config files; their
	// contents come from modprobeContent.
	modprobeFiles   map[string][]string
	modprobeContent map[string]string
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		lookPath:        map[string]bool{},
		files:           map[string]bool{},
		units:           map[string]bool{},
		installOK:       true,
		euid:            1000,
		crypto:          true,
		modprobeFiles:   map[string][]string{},
		modprobeContent: map[string]string{},
	}
}

func (f *fakeHost) probe() *Probe {
	return &Probe{opts: Options{
		GOOS: "linux",
		Euid: func() int { return f.euid },
		LookPath: func(name string) (string, error) {
			if f.lookPath[name] {
				return "/usr/bin/" + name, nil
			}
			return "", exec.ErrNotFound
		},
		Exists: func(path string) (bool, error) { return f.files[path], nil },
		Glob: func(pattern string) ([]string, error) {
			if strings.Contains(pattern, "hci") {
				return f.adapters, nil
			}
			return f.modprobeFiles[pattern], nil
		},
		ReadFile: func(path string) ([]byte, error) {
			content, ok := f.modprobeContent[path]
			if !ok {
				return nil, os.ErrNotExist
			}
			return []byte(content), nil
		},
		Crypto: func() bool { return f.crypto },
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			f.runs = append(f.runs, name+" "+strings.Join(args, " "))
			switch {
			case name == "systemctl" && len(args) == 2 && args[0] == "is-active":
				if f.units[args[1]] {
					return "active", nil
				}
				return "inactive", errors.New("exit status 3")
			case name == "apt-get":
				if !f.installOK {
					return "E: Unable to locate package", errors.New("exit status 100")
				}
				f.files[meshdPaths[0]] = true
				f.files[unitPaths[0]] = true
				return "", nil
			case name == "systemctl" && len(args) == 3 && args[0] == "enable":
				f.units[args[2]] = true
				return "", nil
			case name == "modprobe" && len(args) == 1 && args[0] == "algif_aead":
				if f.installOK {
					f.crypto = true
					return "", nil
				}
				return "modprobe: ERROR: could not insert 'algif_aead'", errors.New("exit status 1")
			}
			return "", nil
		},
	}}
}

func (f *fakeHost) calls() []string { return append([]string(nil), f.runs...) }

func TestStatusRejectsNonLinux(t *testing.T) {
	host := newFakeHost()
	probe := host.probe()
	probe.opts.GOOS = "darwin"

	status := probe.Status(context.Background())
	if status.Supported || status.Available {
		t.Fatalf("darwin supported=%v available=%v, want false/false", status.Supported, status.Available)
	}
	if status.Reason != ReasonPlatformUnsupported {
		t.Fatalf("reason = %q, want %q", status.Reason, ReasonPlatformUnsupported)
	}
	if len(status.Commands) != 0 {
		t.Fatalf("commands = %v, want none", status.Commands)
	}
	if len(status.Notes) == 0 || !strings.Contains(status.Notes[0], "macOS") {
		t.Fatalf("notes = %v, want a macOS hint", status.Notes)
	}
}

func TestStatusWithoutAdapter(t *testing.T) {
	status := newFakeHost().probe().Status(context.Background())
	if status.Reason != ReasonNoAdapter || status.Supported {
		t.Fatalf("reason=%q supported=%v, want %q/false", status.Reason, status.Supported, ReasonNoAdapter)
	}
	if len(status.Commands) != 0 {
		t.Fatalf("commands = %v, want none without hardware", status.Commands)
	}
}

func TestStatusReportsMissingDaemon(t *testing.T) {
	host := newFakeHost()
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.lookPath["apt-get"] = true
	host.lookPath["systemctl"] = true

	status := host.probe().Status(context.Background())
	if !status.Supported || status.Available {
		t.Fatalf("supported=%v available=%v, want true/false", status.Supported, status.Available)
	}
	if status.Reason != ReasonMeshdMissing {
		t.Fatalf("reason = %q, want %q", status.Reason, ReasonMeshdMissing)
	}
	if !status.InstallSupported || status.PackageName != meshPackage {
		t.Fatalf("install_supported=%v package=%q", status.InstallSupported, status.PackageName)
	}
	want := []string{
		"sudo apt-get install -y " + meshPackage,
		"sudo systemctl enable --now " + meshUnit,
	}
	if len(status.Commands) != len(want) {
		t.Fatalf("commands = %v, want %v", status.Commands, want)
	}
	for i := range want {
		if status.Commands[i] != want[i] {
			t.Fatalf("commands[%d] = %q, want %q", i, status.Commands[i], want[i])
		}
	}
	if !strings.Contains(strings.Join(status.Notes, " "), "非 root") {
		t.Fatalf("notes = %v, want a non-root hint", status.Notes)
	}
}

func TestStatusAvailable(t *testing.T) {
	host := newFakeHost()
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.files[meshdPaths[0]] = true
	host.files[unitPaths[0]] = true
	host.units[meshUnit] = true
	host.lookPath["systemctl"] = true

	status := host.probe().Status(context.Background())
	if !status.Supported || !status.Available || status.Reason != ReasonOK {
		t.Fatalf("supported=%v available=%v reason=%q", status.Supported, status.Available, status.Reason)
	}
	if len(status.Commands) != 0 {
		t.Fatalf("commands = %v, want none when available", status.Commands)
	}
}

func TestStatusReportsInactiveService(t *testing.T) {
	host := newFakeHost()
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.files[meshdPaths[0]] = true
	host.files[unitPaths[0]] = true
	host.lookPath["systemctl"] = true

	status := host.probe().Status(context.Background())
	if status.Reason != ReasonServiceInactive {
		t.Fatalf("reason = %q, want %q", status.Reason, ReasonServiceInactive)
	}
	if len(status.Commands) != 1 || status.Commands[0] != "sudo systemctl enable --now "+meshUnit {
		t.Fatalf("commands = %v", status.Commands)
	}
}

func TestSetupRequiresRoot(t *testing.T) {
	host := newFakeHost()
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.lookPath["apt-get"] = true
	host.lookPath["systemctl"] = true

	if _, err := host.probe().Setup(context.Background()); !errors.Is(err, ErrRequiresRoot) {
		t.Fatalf("err = %v, want ErrRequiresRoot", err)
	}
	for _, call := range host.calls() {
		if strings.HasPrefix(call, "apt-get") || strings.HasPrefix(call, "systemctl enable") {
			t.Fatalf("unexpected privileged command: %s", call)
		}
	}
}

func TestSetupInstallsAndStartsService(t *testing.T) {
	host := newFakeHost()
	host.euid = 0
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.lookPath["apt-get"] = true
	host.lookPath["systemctl"] = true

	status, err := host.probe().Setup(context.Background())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if !status.Available {
		t.Fatalf("status after setup = %+v, want available", status)
	}
	calls := host.calls()
	installed := false
	for _, call := range calls {
		if strings.HasPrefix(call, "apt-get install -y "+meshPackage) {
			installed = true
		}
	}
	if !installed {
		t.Fatalf("calls = %v, want the package install", calls)
	}
	found := false
	for _, call := range calls {
		if call == "systemctl enable --now "+meshUnit {
			found = true
		}
	}
	if !found {
		t.Fatalf("calls = %v, want a service start", calls)
	}
}

func TestSetupReportsInstallFailure(t *testing.T) {
	host := newFakeHost()
	host.euid = 0
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.lookPath["apt-get"] = true
	host.lookPath["systemctl"] = true
	host.installOK = false

	_, err := host.probe().Setup(context.Background())
	if err == nil || !strings.Contains(err.Error(), "安装") {
		t.Fatalf("err = %v, want an install failure", err)
	}
}

func TestSetupRejectsUnknownDistro(t *testing.T) {
	host := newFakeHost()
	host.euid = 0
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.lookPath["dnf"] = true
	host.lookPath["systemctl"] = true

	status, err := host.probe().Setup(context.Background())
	if !errors.Is(err, ErrInstallUnsupported) {
		t.Fatalf("err = %v, want ErrInstallUnsupported", err)
	}
	if status.PackageManager != "dnf" {
		t.Fatalf("package manager = %q, want dnf", status.PackageManager)
	}
	if !strings.Contains(strings.Join(status.Notes, " "), "apt-get") {
		t.Fatalf("notes = %v, want the apt-get-only hint", status.Notes)
	}
}

func TestSetupNoopWhenAvailable(t *testing.T) {
	host := newFakeHost()
	host.euid = 0
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.files[meshdPaths[0]] = true
	host.files[unitPaths[0]] = true
	host.units[meshUnit] = true
	host.lookPath["apt-get"] = true
	host.lookPath["systemctl"] = true

	if _, err := host.probe().Setup(context.Background()); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for _, call := range host.calls() {
		if strings.HasPrefix(call, "apt-get") || strings.HasPrefix(call, "systemctl enable") {
			t.Fatalf("unexpected command when already available: %s", call)
		}
	}
}

func TestMockProbeIsDeterministic(t *testing.T) {
	status := NewMock().Status(context.Background())
	if status.Platform != "linux" || !status.Supported || status.Available {
		t.Fatalf("mock status = %+v", status)
	}
	if status.Reason != ReasonMeshdMissing || len(status.Adapters) != 1 {
		t.Fatalf("reason=%q adapters=%v", status.Reason, status.Adapters)
	}
	if _, err := NewMock().Setup(context.Background()); !errors.Is(err, ErrRequiresRoot) {
		t.Fatalf("mock setup err = %v, want ErrRequiresRoot", err)
	}
}

func TestStatusReportsBlockedCrypto(t *testing.T) {
	host := newFakeHost()
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.files[meshdPaths[0]] = true
	host.files[unitPaths[0]] = true
	host.lookPath["systemctl"] = true
	host.crypto = false
	host.modprobeFiles["/etc/modprobe.d/*.conf"] = []string{"/etc/modprobe.d/disable-algif_aead.conf"}
	host.modprobeContent["/etc/modprobe.d/disable-algif_aead.conf"] = "# CVE workaround\ninstall algif_aead /bin/false\n"

	status := host.probe().Status(context.Background())
	if status.Reason != ReasonCryptoUnavailable || status.Available {
		t.Fatalf("reason=%q available=%v, want %q/false", status.Reason, status.Available, ReasonCryptoUnavailable)
	}
	if len(status.CryptoBlockedFiles) != 1 || status.CryptoBlockedFiles[0] != "/etc/modprobe.d/disable-algif_aead.conf" {
		t.Fatalf("blocked files = %v", status.CryptoBlockedFiles)
	}
	if len(status.Commands) != 0 {
		t.Fatalf("commands = %v, want none while the module is blocked", status.Commands)
	}
	notes := strings.Join(status.Notes, " ")
	if !strings.Contains(notes, "algif_aead") || !strings.Contains(notes, "CVE") {
		t.Fatalf("notes = %v, want the algif_aead/CVE hint", status.Notes)
	}
	if !strings.Contains(status.Detail, "disable-algif_aead.conf") {
		t.Fatalf("detail = %q, want the blocking file", status.Detail)
	}
}

func TestStatusReportsMissingCryptoModule(t *testing.T) {
	host := newFakeHost()
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.files[meshdPaths[0]] = true
	host.files[unitPaths[0]] = true
	host.lookPath["systemctl"] = true
	host.crypto = false

	status := host.probe().Status(context.Background())
	if status.Reason != ReasonCryptoUnavailable {
		t.Fatalf("reason = %q, want %q", status.Reason, ReasonCryptoUnavailable)
	}
	want := []string{"sudo modprobe algif_aead", "sudo systemctl restart " + meshUnit}
	if strings.Join(status.Commands, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands = %v, want %v", status.Commands, want)
	}
}

func TestSetupRefusesBlockedCrypto(t *testing.T) {
	host := newFakeHost()
	host.euid = 0
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.files[meshdPaths[0]] = true
	host.files[unitPaths[0]] = true
	host.lookPath["systemctl"] = true
	host.crypto = false
	host.modprobeFiles["/etc/modprobe.d/*.conf"] = []string{"/etc/modprobe.d/disable-algif_aead.conf"}
	host.modprobeContent["/etc/modprobe.d/disable-algif_aead.conf"] = "install algif_aead /bin/false\n"

	if _, err := host.probe().Setup(context.Background()); !errors.Is(err, ErrCryptoBlocked) {
		t.Fatalf("err = %v, want ErrCryptoBlocked", err)
	}
	for _, call := range host.calls() {
		if strings.HasPrefix(call, "modprobe") || strings.HasPrefix(call, "systemctl enable") {
			t.Fatalf("setup ran a privileged command despite the block: %s", call)
		}
	}
}

func TestSetupLoadsMissingCryptoModule(t *testing.T) {
	host := newFakeHost()
	host.euid = 0
	host.adapters = []string{"/sys/class/bluetooth/hci0"}
	host.files[meshdPaths[0]] = true
	host.files[unitPaths[0]] = true
	host.lookPath["systemctl"] = true
	host.crypto = false

	status, err := host.probe().Setup(context.Background())
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if !status.Available {
		t.Fatalf("status after setup = %+v, want available", status)
	}
	found := false
	for _, call := range host.calls() {
		if call == "modprobe algif_aead" {
			found = true
		}
	}
	if !found {
		t.Fatalf("calls = %v, want modprobe algif_aead", host.calls())
	}
}

func TestBlocksAEADConfig(t *testing.T) {
	blocked := []string{
		"install algif_aead /bin/false\n",
		"blacklist algif_aead\n",
		"# comment\ninstall algif_aead /usr/bin/false\n",
	}
	for _, content := range blocked {
		if !blocksAEAD(content) {
			t.Fatalf("content %q should block algif_aead", content)
		}
	}
	allowed := []string{
		"install algif_aead /sbin/modprobe -q -- algif_aead\n",
		"install algif_hash /bin/false\n",
		"# install algif_aead /bin/false\n",
	}
	for _, content := range allowed {
		if blocksAEAD(content) {
			t.Fatalf("content %q should not block algif_aead", content)
		}
	}
}
