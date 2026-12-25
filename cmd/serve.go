package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
	"github.com/LinuxSuRen/pi-panel/internal/board"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/mcpserver"
	"github.com/LinuxSuRen/pi-panel/internal/meshsetup"
	"github.com/LinuxSuRen/pi-panel/internal/scheduler"
	"github.com/LinuxSuRen/pi-panel/internal/sensor"
	"github.com/LinuxSuRen/pi-panel/internal/server"
	"github.com/LinuxSuRen/pi-panel/internal/settings"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/system"
	"github.com/LinuxSuRen/pi-panel/internal/thermal"
	"github.com/LinuxSuRen/pi-panel/internal/w1"
	"github.com/LinuxSuRen/pi-panel/web"
	"github.com/spf13/cobra"
)

type serveOptions struct {
	listen      string
	dataDir     string
	chip        string
	backend     string
	debug       bool
	mcp         bool
	mcpToken    string
	meshState   string
	meshUnicast string
	meshBackend string
	sso         ssoOptions
}

type ssoOptions struct {
	issuer       string
	clientID     string
	clientSecret string
	redirectURL  string
	allowedGroup string
	dialAddress  string
}

func newServeCmd(info BuildInfo) *cobra.Command {
	opts := &serveOptions{}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "启动树莓派设备管理面板",
		Long:  "启动树莓派设备管理 Web 面板。默认监听所有网卡的 8090 端口，首次启动会创建管理员并生成随机密码。",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runServe(cmd.Context(), info, opts)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.listen, "listen", ":8090", "HTTP 监听地址")
	flags.StringVar(&opts.dataDir, "data-dir", "./data", "数据目录，保存管理员、GPIO 状态、传感器、定时任务与系统设置")
	flags.StringVar(&opts.chip, "chip", "gpiochip0", "GPIO 字符设备名称")
	flags.StringVar(&opts.backend, "backend", "auto", "GPIO 后端：auto、native 或 mock")
	flags.BoolVar(&opts.debug, "debug", false, "输出调试日志")
	flags.BoolVar(&opts.mcp, "mcp", true, "启用 MCP 服务（Streamable HTTP，位于 /mcp）")
	flags.StringVar(&opts.mcpToken, "mcp-token", envOrDefault("PI_PANEL_MCP_TOKEN", ""), "MCP 访问令牌；留空时自动生成并保存到数据目录")
	flags.StringVar(&opts.meshState, "mesh-state", envOrDefault("PI_PANEL_MESH_STATE", ""), "BLE Mesh 节点状态文件路径，重启后复用同一节点；留空表示不持久化")
	flags.StringVar(&opts.meshUnicast, "mesh-unicast", envOrDefault("PI_PANEL_MESH_UNICAST", "0x0100"), "面板节点在蓝牙 Mesh 网络中的 unicast 地址（0x0001-0x7FFF）")
	flags.StringVar(&opts.meshBackend, "mesh-backend", envOrDefault("PI_PANEL_MESH_BACKEND", "auto"), "蓝牙 Mesh 后端：auto、real 或 mock；mock 不访问系统 D-Bus，与 GPIO 后端无关")
	flags.StringVar(&opts.sso.issuer, "sso-issuer", envOrDefault("PI_PANEL_SSO_ISSUER", ""), "home-gate 的 issuer 地址，例如 http://raspberrypi.local")
	flags.StringVar(&opts.sso.clientID, "sso-client-id", envOrDefault("PI_PANEL_SSO_CLIENT_ID", ""), "OIDC 客户端 ID")
	flags.StringVar(&opts.sso.clientSecret, "sso-client-secret", envOrDefault("PI_PANEL_SSO_CLIENT_SECRET", ""), "OIDC 客户端密钥，建议用环境变量提供")
	flags.StringVar(&opts.sso.redirectURL, "sso-redirect-url", envOrDefault("PI_PANEL_SSO_REDIRECT_URL", ""), "OIDC 回调地址，必须与 home-gate 中注册的一致")
	flags.StringVar(&opts.sso.allowedGroup, "sso-allowed-group", envOrDefault("PI_PANEL_SSO_ALLOWED_GROUP", ""), "仅允许门户中指定分组的用户登录，逗号分隔")
	flags.StringVar(&opts.sso.dialAddress, "sso-dial", envOrDefault("PI_PANEL_SSO_DIAL", ""), "强制 SSO 服务端请求拨号到 host:port，保持 issuer 的浏览器地址不变")
	return cmd
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func runServe(ctx context.Context, info BuildInfo, opts *serveOptions) error {
	level := slog.LevelInfo
	if opts.debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(opts.dataDir)
	if err != nil {
		return err
	}
	if err := ensureAdmin(st, opts.dataDir); err != nil {
		return err
	}

	var mcpToken, mcpTokenPath string
	if opts.mcp {
		mcpToken, mcpTokenPath, err = mcpserver.ResolveToken(opts.dataDir, opts.mcpToken)
		if err != nil {
			return fmt.Errorf("准备 MCP 访问令牌: %w", err)
		}
		if mcpTokenPath != "" {
			slog.Info("MCP 访问令牌已就绪", "path", mcpTokenPath)
		}
	}

	controller, err := openController(opts.backend, opts.chip)
	if err != nil {
		return err
	}
	defer func() {
		if err := controller.Close(); err != nil {
			slog.Warn("释放 GPIO 失败", "error", err)
		}
	}()
	if opts.backend == "mock" {
		slog.Warn("使用 mock 后端，不会操作真实 GPIO")
	}
	restorePins(st, controller)
	tasks := scheduler.Start(runCtx, st, controller)
	defer tasks.Stop()

	// The mock backend is used for development and CI; never power off a
	// developer machine or test runner from that mode.
	var thermalMonitor *thermal.Monitor
	if opts.backend == "mock" {
		slog.Info("mock 后端不启动高温关机保护")
	} else {
		thermalMonitor, err = thermal.Start(runCtx, thermal.Config{
			Store:           st,
			ReadTemperature: system.ReadTemperature,
			Shutdown:        shutdownSystem,
		})
		if err != nil {
			return err
		}
		defer thermalMonitor.Stop()
	}

	// Legacy SSO startup flags are migrated into the persisted settings so the
	// UI becomes the source of truth going forward.
	if err := applySSOFlags(st, opts.sso); err != nil {
		return err
	}

	// Only real hardware configures the boot overlay. The mock backend leaves
	// a nil manager so developer machines never touch /boot.
	var oneWire server.OneWireManager
	var powerAction func(context.Context, string, string) error
	if opts.backend != "mock" {
		manager := &w1.Manager{}
		syncOneWire(manager, st)
		oneWire = manager
		powerAction = system.Power
	}

	meshUnicast, err := parseMeshUnicast(opts.meshUnicast)
	if err != nil {
		return err
	}
	meshBackend, err := parseMeshBackend(opts.meshBackend)
	if err != nil {
		return err
	}
	// 面板节点 token 默认落在数据目录：同一个安装重启后直接 Attach 原节点，
	// 不再因为重复 Import 拿到 AlreadyExists。
	meshStatePath := strings.TrimSpace(opts.meshState)
	if meshStatePath == "" {
		meshStatePath = filepath.Join(opts.dataDir, "mesh-state.json")
	}
	// The mock backend reports a fixed, Debian-like mesh host so demos and e2e
	// runs never depend on the BlueZ packages of the machine running them.
	var meshSetup server.MeshSetup
	if meshBackend == "mock" {
		meshSetup = meshsetup.NewMock()
	}

	srv, err := server.New(server.Config{
		Store:         st,
		GPIO:          controller,
		Sessions:      auth.NewSessions(server.SessionTTL),
		WebFS:         web.Dist(),
		PasswordFile:  auth.InitialPasswordPath(opts.dataDir),
		Version:       info.Version,
		Commit:        info.Commit,
		Date:          info.Date,
		Hostname:      system.Hostname(),
		Model:         system.Model(),
		Board:         board.Detect(),
		ThermalStatus: thermalMonitorStatus(thermalMonitor),
		OneWire:       oneWire,
		PowerAction:   powerAction,
		MeshStatePath: meshStatePath,
		MeshUnicast:   meshUnicast,
		MeshBackend:   meshBackend,
		MeshSetup:     meshSetup,
		MCPToken:      mcpToken,
		StartedAt:     time.Now(),
	})
	if err != nil {
		return err
	}
	if err := srv.VerifySSO(runCtx); err != nil {
		slog.Warn("home-gate 暂时不可达，单点登录将在门户恢复后自动重试", "error", err)
	} else if srv.SSOEnabled() {
		slog.Info("已启用 home-gate 单点登录", "issuer", st.Settings().SSO.Issuer)
	}
	defer func() {
		if err := srv.Close(); err != nil {
			slog.Warn("释放蓝牙 Mesh 连接失败", "error", err)
		}
	}()

	listener, err := net.Listen("tcp", opts.listen)
	if err != nil {
		return fmt.Errorf("监听 %s: %w", opts.listen, err)
	}
	srv.StartBluetoothStatusRefresh(runCtx)
	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(listener)
	}()

	port := 0
	if addr, ok := listener.Addr().(*net.TCPAddr); ok {
		port = addr.Port
	}
	slog.Info("pi-panel 已启动",
		"listen", listener.Addr().String(),
		"url", fmt.Sprintf("http://127.0.0.1:%d", port),
		"backend", controller.Name(),
		"data", opts.dataDir,
		"mcp", opts.mcp && st.Settings().MCP.Enabled,
	)
	if opts.mcp && st.Settings().MCP.Enabled {
		slog.Info("MCP 服务已启用", "url", fmt.Sprintf("http://127.0.0.1:%d/mcp", port), "auth", "Authorization: Bearer <token>")
	}

	select {
	case <-runCtx.Done():
		slog.Info("收到退出信号，正在停止")
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}

	stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Warn("优雅停止超时", "error", err)
		_ = httpServer.Close()
	}
	return nil
}

func thermalMonitorStatus(monitor *thermal.Monitor) func() thermal.Status {
	if monitor == nil {
		return nil
	}
	return monitor.Status
}

// syncOneWire applies the boot overlay for sensors saved before this feature
// existed, so a restart also fixes an already configured DS18B20.
func syncOneWire(manager *w1.Manager, st *store.Store) {
	for _, value := range st.Sensors() {
		if !value.Enabled || value.Type != sensor.TypeDS18B20 {
			continue
		}
		info := manager.Enable(value.Pin)
		if info.Error != "" {
			slog.Warn("自动配置 1-Wire 失败，请检查运行权限", "pin", value.Pin, "error", info.Error)
		} else if info.RebootRequired {
			slog.Info("1-Wire 已写入启动配置，重启后生效",
				"pin", value.Pin, "config", info.ConfigPath, "backup", info.BackupPath)
		}
		return
	}
}

func shutdownSystem(ctx context.Context, celsius float64) error {
	message := fmt.Sprintf("pi-panel: SoC %.1f°C，触发高温自动关机保护", celsius)
	args := []string{"/sbin/shutdown", "-h", "now", message}
	if os.Geteuid() != 0 {
		args = append([]string{"sudo", "-n"}, args...)
	}
	output, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			return err
		}
		return fmt.Errorf("%w: %s", err, detail)
	}
	return nil
}

// applySSOFlags migrates legacy --sso-* startup flags into the persisted
// settings. When the data directory already holds an SSO configuration, the
// saved values win and the flags are ignored.
func applySSOFlags(st *store.Store, opts ssoOptions) error {
	if opts.issuer == "" && opts.clientID == "" && opts.clientSecret == "" &&
		opts.redirectURL == "" && opts.allowedGroup == "" && opts.dialAddress == "" {
		return nil
	}
	current := st.Settings().SSO
	if current.Issuer != "" || current.ClientID != "" {
		slog.Warn("检测到 SSO 启动参数，但数据目录已保存统一身份认证配置，以已保存配置为准")
		return nil
	}
	if _, err := st.UpdateSSO(settings.SSOUpdate{
		Enabled:       true,
		Issuer:        opts.issuer,
		ClientID:      opts.clientID,
		ClientSecret:  opts.clientSecret,
		RedirectURL:   opts.redirectURL,
		AllowedGroups: opts.allowedGroup,
		DialAddress:   opts.dialAddress,
	}); err != nil {
		return fmt.Errorf("迁移单点登录启动参数: %w", err)
	}
	return nil
}

// parseMeshBackend validates --mesh-backend. GPIO and Bluetooth Mesh are
// independent backends: a machine without /dev/gpiochip* still uses the real
// bluetooth-mesh daemon, and CI can force the mock one to stay off D-Bus.
func parseMeshBackend(value string) (string, error) {
	switch backend := strings.TrimSpace(value); backend {
	case "", "auto", "real":
		return "auto", nil
	case "mock":
		return "mock", nil
	default:
		return "", fmt.Errorf("未知的蓝牙 Mesh 后端 %q，可选 auto、real、mock", value)
	}
}

func openController(backend, chip string) (gpio.Controller, error) {
	switch backend {
	case "auto", "native":
		return gpio.OpenNative(chip)
	case "mock":
		return gpio.NewMock(), nil
	default:
		return nil, fmt.Errorf("未知的 GPIO 后端 %q，可选 auto、native、mock", backend)
	}
}

// parseMeshUnicast accepts decimal or 0x-prefixed mesh unicast addresses.
func parseMeshUnicast(value string) (uint16, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0x0100, nil
	}
	parsed, err := strconv.ParseUint(trimmed, 0, 16)
	if err != nil || parsed == 0 || parsed > 0x7fff {
		return 0, fmt.Errorf("无效的蓝牙 Mesh 主地址 %q，应为 0x0001-0x7FFF", value)
	}
	return uint16(parsed), nil
}

func restorePins(st *store.Store, controller gpio.Controller) {
	restored := 0
	for pin, state := range st.Pins() {
		if !state.Managed {
			continue
		}
		if err := controller.Set(pin, gpio.Level(state.Level)); err != nil {
			slog.Warn("恢复 GPIO 状态失败", "pin", pin, "level", state.Level, "error", err)
			continue
		}
		restored++
	}
	if restored > 0 {
		slog.Info("已恢复上次的 GPIO 状态", "pins", restored)
	}
}

func ensureAdmin(st *store.Store, dataDir string) error {
	if _, ok := st.Admin(); ok {
		return nil
	}
	password, err := auth.GeneratePassword()
	if err != nil {
		return fmt.Errorf("生成初始密码: %w", err)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return fmt.Errorf("计算密码哈希: %w", err)
	}
	if err := st.BootstrapAdmin("admin", hash); err != nil {
		return err
	}
	path, err := auth.WriteInitialPasswordFile(dataDir, password)
	if err != nil {
		printAdminBlock("初始管理员已创建", password, auth.InitialPasswordPath(dataDir))
		return fmt.Errorf("初始管理员已创建，但密码文件写入失败: %w", err)
	}
	printAdminBlock("初始管理员已创建", password, path)
	return nil
}

func printAdminBlock(title, password, path string) {
	interactive := stdoutIsTerminal()
	fmt.Fprintln(os.Stdout, "====================================================")
	fmt.Fprintln(os.Stdout, " "+title)
	fmt.Fprintln(os.Stdout, " 账号：admin")
	if interactive {
		fmt.Fprintf(os.Stdout, " 密码：%s\n", password)
	}
	fmt.Fprintf(os.Stdout, " 密码文件：%s（权限 0600）\n", path)
	if !interactive {
		fmt.Fprintf(os.Stdout, " 请通过 SSH 读取：cat %s\n", path)
	}
	fmt.Fprintln(os.Stdout, " 登录后请立即修改密码，修改成功后密码文件会自动删除")
	fmt.Fprintln(os.Stdout, "====================================================")
}

func stdoutIsTerminal() bool {
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
