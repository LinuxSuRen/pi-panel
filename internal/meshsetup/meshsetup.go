// Package meshsetup inspects the local host for Bluetooth Mesh support and,
// when the process runs with enough privileges, installs and starts the BlueZ
// mesh daemon.
//
// The panel needs it for two questions a user asks when a Mi Home Mesh switch
// stops responding:
//
//   - "can this computer run Bluetooth Mesh at all?" — the Status report lists
//     platform, adapters, the bluetooth-meshd executable and the systemd unit;
//   - "can the panel fix it for me?" — Setup only runs when the process is root
//     and the distribution is known to package the daemon, otherwise Status
//     carries the exact commands a human has to run.
//
// Nothing here executes shell strings: commands are fixed argv arrays, so a
// malicious web request can never influence what runs.
package meshsetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Reason codes returned in Status.Reason. The UI switches on these stable
// identifiers; Status.Detail carries the human explanation.
const (
	ReasonOK                  = "ok"
	ReasonPlatformUnsupported = "platform_unsupported"
	ReasonNoAdapter           = "no_adapter"
	ReasonMeshdMissing        = "meshd_missing"
	ReasonServiceUnitMissing  = "service_unit_missing"
	ReasonCryptoUnavailable   = "crypto_unavailable"
	ReasonServiceInactive     = "service_inactive"
)

// Errors returned by Setup. Callers map them to user facing codes; the wrapped
// error keeps the command output for the server log.
var (
	ErrPlatformUnsupported = errors.New("当前系统不支持蓝牙 Mesh")
	ErrNoAdapter           = errors.New("没有可用的蓝牙适配器")
	ErrRequiresRoot        = errors.New("需要 root 权限才能安装或启动蓝牙 Mesh 服务")
	ErrInstallUnsupported  = errors.New("当前发行版不支持自动安装蓝牙 Mesh 服务")
	ErrCryptoUnavailable   = errors.New("内核未启用 AF_ALG AEAD，蓝牙 Mesh 服务无法完成加密初始化")
	ErrCryptoBlocked       = errors.New("algif_aead 被系统配置禁用，需要管理员确认后放行")
	ErrStillUnavailable    = errors.New("安装后蓝牙 Mesh 服务仍不可用")
)

const (
	meshUnit       = "bluetooth-mesh"
	meshService    = "bluetooth"
	meshPackage    = "bluez-meshd"
	installTimeout = 5 * time.Minute
	outputTail     = 600
)

var (
	// meshdPaths are the locations the BlueZ packages install the daemon to.
	meshdPaths = []string{
		"/usr/libexec/bluetooth/bluetooth-meshd",
		"/usr/lib/bluetooth/bluetooth-meshd",
		"/usr/sbin/bluetooth-meshd",
	}
	// unitPaths are the locations systemd reads bluetooth-mesh.service from.
	unitPaths = []string{
		"/usr/lib/systemd/system/bluetooth-mesh.service",
		"/lib/systemd/system/bluetooth-mesh.service",
		"/etc/systemd/system/bluetooth-mesh.service",
	}
)

// Adapter is one local Bluetooth controller discovered through sysfs.
type Adapter struct {
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
}

// Status is the host-side Bluetooth Mesh capability report.
//
// Supported means the machine could run Mesh (Linux plus at least one
// adapter); Available means the mesh daemon is running right now.
type Status struct {
	Platform               string    `json:"platform"`
	Supported              bool      `json:"supported"`
	Available              bool      `json:"available"`
	Reason                 string    `json:"reason"`
	Detail                 string    `json:"detail"`
	Adapters               []Adapter `json:"adapters"`
	BluetoothServiceActive bool      `json:"bluetooth_service_active"`
	MeshdInstalled         bool      `json:"meshd_installed"`
	ServiceUnitInstalled   bool      `json:"service_unit_installed"`
	ServiceActive          bool      `json:"service_active"`
	CryptoAvailable        bool      `json:"crypto_available"`
	CryptoBlockedFiles     []string  `json:"crypto_blocked_files"`
	PackageManager         string    `json:"package_manager"`
	PackageName            string    `json:"package_name"`
	InstallSupported       bool      `json:"install_supported"`
	Privileged             bool      `json:"privileged"`
	Commands               []string  `json:"commands"`
	Notes                  []string  `json:"notes"`
}

// Options overrides the host access functions. Tests fill these in to simulate
// a machine without touching the real one; nil fields fall back to the OS.
type Options struct {
	GOOS     string
	Euid     func() int
	LookPath func(string) (string, error)
	Exists   func(string) (bool, error)
	Glob     func(string) ([]string, error)
	ReadFile func(string) ([]byte, error)
	Run      func(context.Context, string, ...string) (string, error)
	// Crypto reports whether AF_ALG can do AES-CCM ("ccm(aes)"); nil probes
	// the running kernel.
	Crypto func() bool
}

// Probe inspects and repairs the host Bluetooth Mesh setup.
type Probe struct {
	opts Options
}

// NewProbe returns a probe backed by the real operating system.
func NewProbe() *Probe { return &Probe{} }

// NewMock returns a deterministic Debian-like host. The mock backend uses it so
// demos, tests and the panel's own e2e runs show the same diagnosis everywhere
// instead of depending on the machine running the tests.
func NewMock() *Probe {
	return &Probe{opts: Options{
		GOOS: "linux",
		Euid: func() int { return 1000 },
		LookPath: func(name string) (string, error) {
			if name == "apt-get" || name == "systemctl" {
				return "/usr/bin/" + name, nil
			}
			return "", exec.ErrNotFound
		},
		Exists:   func(string) (bool, error) { return false, nil },
		Glob:     func(string) ([]string, error) { return []string{"/sys/class/bluetooth/hci0"}, nil },
		ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
		Crypto:   func() bool { return true },
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			if name == "systemctl" && len(args) == 2 && args[0] == "is-active" {
				if args[1] == meshService {
					return "active", nil
				}
				return "inactive", errors.New("exit status 3")
			}
			return "", errors.New("mock 后端不会修改系统")
		},
	}}
}

func (p *Probe) defaults() Options {
	opts := p.opts
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.Euid == nil {
		opts.Euid = os.Geteuid
	}
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	if opts.Exists == nil {
		opts.Exists = pathExists
	}
	if opts.Glob == nil {
		opts.Glob = filepath.Glob
	}
	if opts.ReadFile == nil {
		opts.ReadFile = os.ReadFile
	}
	if opts.Run == nil {
		opts.Run = runCommand
	}
	if opts.Crypto == nil {
		opts.Crypto = aeadAvailable
	}
	return opts
}

// Status reports whether this host can run Bluetooth Mesh and what is missing.
//
// It is read-only: at most it runs `systemctl is-active`, which every systemd
// host supports without privileges.
func (p *Probe) Status(ctx context.Context) Status {
	opts := p.defaults()
	status := Status{
		Platform:           opts.GOOS,
		Adapters:           []Adapter{},
		Commands:           []string{},
		Notes:              []string{},
		CryptoBlockedFiles: []string{},
		Reason:             ReasonOK,
	}
	status.Privileged = opts.Euid() == 0
	if opts.GOOS != "linux" {
		status.Reason = ReasonPlatformUnsupported
		status.Detail = fmt.Sprintf("蓝牙 Mesh 依赖 Linux 上的 BlueZ，本机是 %s", opts.GOOS)
		status.Notes = p.notes(status)
		return status
	}

	status.Adapters = p.adapters(opts)
	status.BluetoothServiceActive = p.serviceActive(ctx, opts, meshService)
	status.ServiceActive = p.serviceActive(ctx, opts, meshUnit)
	status.MeshdInstalled = p.meshdInstalled(opts)
	status.ServiceUnitInstalled = p.anyPathExists(opts, unitPaths)
	status.PackageManager = p.packageManager(opts)
	status.PackageName = packageName(status.PackageManager)
	status.InstallSupported = status.PackageName != ""
	status.CryptoAvailable = opts.Crypto()
	status.CryptoBlockedFiles = aeadBlockingConfigs(opts)

	switch {
	case len(status.Adapters) == 0:
		status.Reason = ReasonNoAdapter
		status.Detail = "没有检测到蓝牙适配器；蓝牙 Mesh 需要至少一个支持 BLE 的适配器。"
	case !status.MeshdInstalled:
		status.Reason = ReasonMeshdMissing
		status.Detail = "系统缺少 BlueZ Mesh 守护进程 bluetooth-meshd，安装并启动 bluetooth-mesh 服务后即可控制小米 Mesh 设备。"
	case !status.ServiceUnitInstalled:
		status.Reason = ReasonServiceUnitMissing
		status.Detail = "已找到 bluetooth-meshd，但缺少 bluetooth-mesh.service 单元，BlueZ 安装可能不完整。"
	case status.ServiceActive:
		status.Available = true
		status.Detail = "蓝牙 Mesh 服务可用。"
	case !status.CryptoAvailable:
		status.Reason = ReasonCryptoUnavailable
		status.Detail = cryptoDetail(status.CryptoBlockedFiles)
	default:
		status.Reason = ReasonServiceInactive
		status.Detail = "bluetooth-mesh 服务未运行，启动后即可控制小米 Mesh 设备。"
	}
	// Supported 只描述硬性条件（Linux + 有适配器）：服务没起来也能修。
	status.Supported = len(status.Adapters) > 0
	status.Commands = p.commands(status)
	status.Notes = p.notes(status)
	return status
}

// Setup installs the mesh daemon and starts its service. It is a no-op when the
// service is already available; it refuses to do anything without root so the
// panel never escalates on its own.
func (p *Probe) Setup(ctx context.Context) (Status, error) {
	opts := p.defaults()
	status := p.Status(ctx)
	if status.Available {
		return status, nil
	}
	if status.Platform != "linux" {
		return status, ErrPlatformUnsupported
	}
	if !status.Supported {
		return status, ErrNoAdapter
	}
	if !status.Privileged {
		return status, ErrRequiresRoot
	}
	if !status.MeshdInstalled {
		if !status.InstallSupported {
			return status, ErrInstallUnsupported
		}
		installCtx, cancel := context.WithTimeout(ctx, installTimeout)
		defer cancel()
		if out, err := opts.Run(installCtx, "apt-get", "install", "-y", meshPackage); err != nil {
			return status, fmt.Errorf("安装 %s 失败: %w: %s", meshPackage, err, tail(out))
		}
	} else if !status.ServiceUnitInstalled {
		return status, fmt.Errorf("%w: 缺少 bluetooth-mesh.service 单元", ErrInstallUnsupported)
	}
	if !status.CryptoAvailable {
		if len(status.CryptoBlockedFiles) > 0 {
			return status, fmt.Errorf("%w: %s", ErrCryptoBlocked, strings.Join(status.CryptoBlockedFiles, "、"))
		}
		// 模块只是没加载时，加载它属于修复而不是绕过系统策略。
		if out, err := opts.Run(ctx, "modprobe", "algif_aead"); err != nil {
			return status, fmt.Errorf("加载 algif_aead 失败: %w: %s", err, tail(out))
		}
		status = p.Status(ctx)
		if !status.CryptoAvailable {
			return status, ErrCryptoUnavailable
		}
	}
	if out, err := opts.Run(ctx, "systemctl", "enable", "--now", meshUnit); err != nil {
		return status, fmt.Errorf("启动 bluetooth-mesh 服务失败: %w: %s", err, tail(out))
	}
	fresh := p.Status(ctx)
	if !fresh.Available {
		return fresh, ErrStillUnavailable
	}
	return fresh, nil
}

func (p *Probe) adapters(opts Options) []Adapter {
	paths, err := opts.Glob("/sys/class/bluetooth/hci*")
	if err != nil {
		return []Adapter{}
	}
	out := make([]Adapter, 0, len(paths))
	for _, path := range paths {
		adapter := Adapter{Name: filepath.Base(path)}
		if data, err := opts.ReadFile(filepath.Join(path, "address")); err == nil {
			adapter.Address = strings.TrimSpace(string(data))
		}
		out = append(out, adapter)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (p *Probe) serviceActive(ctx context.Context, opts Options, unit string) bool {
	out, err := opts.Run(ctx, "systemctl", "is-active", unit)
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) == "active"
}

func (p *Probe) meshdInstalled(opts Options) bool {
	if _, err := opts.LookPath("bluetooth-meshd"); err == nil {
		return true
	}
	return p.anyPathExists(opts, meshdPaths)
}

func (p *Probe) anyPathExists(opts Options, paths []string) bool {
	for _, path := range paths {
		if ok, err := opts.Exists(path); err == nil && ok {
			return true
		}
	}
	return false
}

func pathExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (p *Probe) packageManager(opts Options) string {
	for _, name := range []string{"apt-get", "dnf", "pacman", "zypper"} {
		if _, err := opts.LookPath(name); err == nil {
			return name
		}
	}
	return ""
}

func packageName(manager string) string {
	// Only Debian/Ubuntu is verified: bluez-meshd ships the daemon and the
	// bluetooth-mesh.service unit. Other distributions need manual steps.
	if manager == "apt-get" {
		return meshPackage
	}
	return ""
}

func installCommand(manager string) string {
	if manager == "apt-get" {
		return "apt-get install -y " + meshPackage
	}
	return ""
}

func (p *Probe) commands(status Status) []string {
	if status.Available || status.Platform != "linux" {
		return []string{}
	}
	prefix := ""
	if !status.Privileged {
		prefix = "sudo "
	}
	commands := make([]string, 0, 3)
	installable := !status.MeshdInstalled && status.InstallSupported
	if installable {
		commands = append(commands, prefix+installCommand(status.PackageManager))
	}
	if !status.CryptoAvailable {
		// 被系统策略禁用时启动只会再失败一次，只把决定权留给管理员。
		if len(status.CryptoBlockedFiles) > 0 {
			return commands
		}
		return append(commands, prefix+"modprobe algif_aead", prefix+"systemctl restart "+meshUnit)
	}
	if status.ServiceUnitInstalled && !status.ServiceActive {
		return append(commands, prefix+"systemctl enable --now "+meshUnit)
	}
	if installable {
		// 安装包同时带来单元与依赖，启动一次即可。
		return append(commands, prefix+"systemctl enable --now "+meshUnit)
	}
	return commands
}

func (p *Probe) notes(status Status) []string {
	notes := []string{}
	if status.Platform != "linux" {
		return append(notes, "macOS 与 Windows 没有可用的 BlueZ Mesh 服务；面板在这些系统上只能控制普通蓝牙设备。")
	}
	if !status.Supported {
		notes = append(notes, "蓝牙 Mesh 需要 Linux 与至少一个支持 BLE 的蓝牙适配器。")
	}
	if !status.Privileged && !status.Available {
		notes = append(notes, "面板当前以非 root 用户运行，不能安装软件包或启动系统服务；请手动执行上面的命令，或让面板以 root 运行。")
	}
	if !status.MeshdInstalled && !status.InstallSupported {
		notes = append(notes, "自动安装目前只覆盖使用 apt-get 的 Debian/Ubuntu；其他发行版请用本机包管理器安装 bluetooth-meshd 并启用 bluetooth-mesh 服务。")
	}
	if !status.CryptoAvailable {
		if len(status.CryptoBlockedFiles) > 0 {
			notes = append(notes, fmt.Sprintf("%s 禁用了 algif_aead（常见于 CVE 缓解配置），而 bluetooth-meshd 需要 AES-CCM。确认内核已修复对应漏洞后，注释或删除该规则并执行 sudo modprobe algif_aead，再重启 bluetooth-mesh；未确认前不要移除，以免重新暴露风险。", strings.Join(status.CryptoBlockedFiles, "、")))
		} else {
			notes = append(notes, "可先执行 sudo modprobe algif_aead 再重启 bluetooth-mesh；仍失败时确认内核启用了 CONFIG_CRYPTO_USER_API_AEAD。")
		}
	}
	return notes
}

// modprobeDirs are the directories systemd's modprobe wrapper reads. /lib and
// /usr/lib are usually the same files on Ubuntu; duplicate file names are
// collapsed when reporting.
var modprobeDirs = []string{"/etc/modprobe.d", "/run/modprobe.d", "/usr/lib/modprobe.d", "/lib/modprobe.d"}

// aeadBlockingConfigs returns the modprobe configs that keep algif_aead from
// loading. BlueZ mesh cannot fall back to another crypto backend, so this is
// the difference between "service is not running" and "service cannot start".
func aeadBlockingConfigs(opts Options) []string {
	blocked := []string{}
	seen := make(map[string]struct{})
	for _, dir := range modprobeDirs {
		paths, err := opts.Glob(filepath.Join(dir, "*.conf"))
		if err != nil {
			continue
		}
		for _, path := range paths {
			data, err := opts.ReadFile(path)
			if err != nil || !blocksAEAD(string(data)) {
				continue
			}
			name := filepath.Base(path)
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			blocked = append(blocked, path)
		}
	}
	return blocked
}

// blocksAEAD reports whether a modprobe config prevents loading algif_aead.
func blocksAEAD(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "blacklist":
			if fields[1] == "algif_aead" {
				return true
			}
		case "install":
			if fields[1] != "algif_aead" || len(fields) < 3 {
				continue
			}
			// The standard rule is /sbin/modprobe ...; anything else blocks.
			if strings.HasPrefix(fields[2], "/sbin/modprobe") || strings.HasPrefix(fields[2], "/usr/sbin/modprobe") {
				continue
			}
			return true
		}
	}
	return false
}

func cryptoDetail(blocked []string) string {
	if len(blocked) > 0 {
		return fmt.Sprintf("内核未启用 AF_ALG AEAD：%s 禁用了 algif_aead，而 bluetooth-meshd 需要 AES-CCM，因此服务起不来。", strings.Join(blocked, "、"))
	}
	return "内核未启用 AF_ALG AEAD（algif_aead 未加载或内核缺少 CONFIG_CRYPTO_USER_API_AEAD），bluetooth-meshd 需要 AES-CCM，因此服务起不来。"
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func tail(output string) string {
	output = strings.TrimSpace(output)
	if len(output) <= outputTail {
		return output
	}
	return "…" + output[len(output)-outputTail:]
}
