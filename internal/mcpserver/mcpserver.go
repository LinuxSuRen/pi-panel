// Package mcpserver exposes the panel's switches and sensors over the Model
// Context Protocol (MCP). It shares the store and GPIO controller with the web
// server so MCP and browser actions always agree.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/board"
	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/sensor"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/system"
	"github.com/LinuxSuRen/pi-panel/internal/task"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	instructions = "pi-panel 是树莓派设备管理面板。使用 list_switches 查看已命名（alias）的 GPIO 开关和蓝牙电子开关；未命名引脚不会列出；蓝牙状态是上次读取的结果，null 为未知。" +
		"使用 get_bluetooth_switch 和 set_bluetooth_switch 按蓝牙设备 ID 读取或控制，使用 set_switch 按别名或 GPIO 打开/关闭设备，使用 list_sensors 或 read_sensor 读取 DS18B20 温度，" +
		"使用 get_system_status 查看 SoC 温度、CPU、内存和磁盘，使用 get_system_time 查看系统时间。使用 reboot_system 或 shutdown_system 请求本机重启或关机，并在面板确认页面输入密码。设备状态中的 on 已按“低电平开启”反相语义换算，" +
		"level 始终是物理电平。写操作会被客户端自动回读验证，工具返回文本不代表最终结论。"
	defaultTemporaryMinutes = 10
	maxTemporaryMinutes     = 1440
	// contractExtension is the tools/list extension key carrying the
	// audio-wake tool execution contract (docs/mcp-tool-contract.md §1-§2).
	// The official go-sdk exposes tool-level extension data through the
	// standard `_meta` field (mcp.Meta), so the contract travels there.
	contractExtension = "audio-wake/contract"
)

// contractPreflight mirrors the preflight object of the contract schema v1.
type contractPreflight struct {
	Type        string   `json:"type"`
	ListTool    string   `json:"listTool"`
	ArgField    string   `json:"argField"`
	NameField   string   `json:"nameField"`
	AliasFields []string `json:"aliasFields,omitempty"`
	OnAmbiguous string   `json:"onAmbiguous"`
	OnMiss      string   `json:"onMiss"`
	FanOut      bool     `json:"fanOut"`
}

// contractExpect describes how the expected state derives from tool arguments.
type contractExpect struct {
	Arg        string `json:"arg"`
	TrueValue  string `json:"trueValue"`
	FalseValue string `json:"falseValue"`
}

// contractVerify mirrors the verify object of the contract schema v1.
type contractVerify struct {
	ReadTool      string            `json:"readTool"`
	KeyMap        map[string]string `json:"keyMap"`
	StateField    string            `json:"stateField"`
	Expect        contractExpect    `json:"expect"`
	RetryDelaysMS []int             `json:"retryDelaysMS"`
}

// toolContract mirrors the contract schema v1 (docs/mcp-tool-contract.md §2).
type toolContract struct {
	Version   int                `json:"version"`
	Preflight *contractPreflight `json:"preflight,omitempty"`
	Verify    *contractVerify    `json:"verify,omitempty"`
}

// switchContract is the contract for set_switch and set_switch_temporary.
func switchContract() toolContract {
	return toolContract{
		Version: 1,
		Preflight: &contractPreflight{
			Type:     "entity-list",
			ListTool: "list_switches",
			ArgField: "name",
			// list_switches 的开关条目没有 name 字段；alias 就是
			// set_switch/get_switch 的 name 参数取值（规范名）。
			NameField:   "alias",
			AliasFields: nil,
			OnAmbiguous: "clarify",
			OnMiss:      "reject",
			FanOut:      true,
		},
		Verify: &contractVerify{
			ReadTool:      "get_switch",
			KeyMap:        map[string]string{"name": "name"},
			StateField:    "state",
			Expect:        contractExpect{Arg: "on", TrueValue: "on", FalseValue: "off"},
			RetryDelaysMS: []int{500, 1500, 3000},
		},
	}
}

// bluetoothContract is the contract for set_bluetooth_switch. The device is
// addressed by the bluetooth_switches `id` field, and `name` is the spoken
// alias used for fuzzy matching.
func bluetoothContract() toolContract {
	return toolContract{
		Version: 1,
		Preflight: &contractPreflight{
			Type:        "entity-list",
			ListTool:    "list_switches",
			ArgField:    "id",
			NameField:   "id",
			AliasFields: []string{"name"},
			OnAmbiguous: "clarify",
			OnMiss:      "reject",
			FanOut:      true,
		},
		Verify: &contractVerify{
			ReadTool:      "get_bluetooth_switch",
			KeyMap:        map[string]string{"id": "id"},
			StateField:    "state",
			Expect:        contractExpect{Arg: "on", TrueValue: "on", FalseValue: "off"},
			RetryDelaysMS: []int{500, 1500, 3000},
		},
	}
}

// contractMeta packs a contract as the tool's `_meta` extension payload.
func contractMeta(contract toolContract) mcp.Meta {
	raw, err := json.Marshal(contract)
	if err != nil {
		// The contract is composed of fixed literals; marshaling cannot fail.
		panic(fmt.Sprintf("marshal tool contract: %v", err))
	}
	return mcp.Meta{contractExtension: json.RawMessage(raw)}
}

// stateString renders the stable on/off state value read back by clients
// (docs/mcp-tool-contract.md §4.2).
func stateString(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// SensorReader supplies live readings for configured sensors.
type SensorReader interface {
	Read(sensor.Config) (*sensor.Reading, error)
	Discover() []sensor.Device
}

// Config wires the MCP server to the panel's shared state.
type Config struct {
	Store             *store.Store
	GPIO              gpio.Controller
	Sensors           SensorReader
	Temperature       func() *system.Temperature
	Buses             func() system.Buses
	Metrics           func() system.Metrics
	Hostname          string
	Model             string
	Version           string
	StartedAt         time.Time
	RequestPower      func(action string) (string, error)
	BluetoothSwitches func() []BluetoothSwitch
	XiaomiSwitches    func() []XiaomiSwitch
	// RequestSwitchConfirm queues a switch operation when confirmation is
	// required and reports whether the operation was queued instead of run.
	RequestSwitchConfirm func(kind, target string, on bool) (bool, error)
	XiaomiStatus         func(string) (bool, error)
	XiaomiSet            func(string, bool) (bool, error)
	BluetoothStatus      func(context.Context, string) (bool, error)
	BluetoothSet         func(context.Context, string, bool) (bool, error)
}

// Server registers the MCP tools and serves the Streamable HTTP transport.
type Server struct {
	cfg     Config
	server  *mcp.Server
	handler http.Handler
}

// New validates cfg, registers every tool and returns a ready server.
func New(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, errors.New("store is required")
	}
	if cfg.GPIO == nil {
		return nil, errors.New("gpio controller is required")
	}
	if cfg.Sensors == nil {
		cfg.Sensors = sensor.NewReader("")
	}
	if cfg.Temperature == nil {
		cfg.Temperature = system.ReadTemperature
	}
	if cfg.Buses == nil {
		cfg.Buses = system.DetectBuses
	}
	if cfg.Metrics == nil {
		cfg.Metrics = system.ReadMetrics
	}
	if cfg.StartedAt.IsZero() {
		cfg.StartedAt = time.Now()
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}

	s := &Server{cfg: cfg}
	s.server = mcp.NewServer(&mcp.Implementation{
		Name:        "pi-panel",
		Title:       "pi-panel 设备管理",
		Description: "控制树莓派电子开关并读取传感器",
		Version:     cfg.Version,
	}, &mcp.ServerOptions{
		Instructions: instructions + " MCP Skills 使用指南：" + skillURI,
		Capabilities: &mcp.ServerCapabilities{
			Logging:    &mcp.LoggingCapabilities{},
			Extensions: map[string]any{skillsExtension: map[string]any{}},
		},
	})
	if err := registerSkill(s.server); err != nil {
		return nil, err
	}
	s.registerTools()
	s.handler = mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return s.server },
		&mcp.StreamableHTTPOptions{
			SessionTimeout: 30 * time.Minute,
			// Every request needs a bearer token, which browsers do not attach
			// automatically. Disabling the localhost check keeps reverse
			// proxies that forward a public Host header working.
			DisableLocalhostProtection: true,
		},
	)
	return s, nil
}

// Handler returns the HTTP handler for the MCP Streamable HTTP transport.
func (s *Server) Handler() http.Handler { return s.handler }

// MCP returns the underlying protocol server, useful for stdio or in-memory
// transports in tests.
func (s *Server) MCP() *mcp.Server { return s.server }

func (s *Server) registerTools() {
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "list_switches",
		Title:       "列出电子开关",
		Description: "列出已设置别名的 GPIO 开关，以及 bluetooth_switches 中支持开关的蓝牙设备。未命名的引脚不会出现在列表中；可用别名来自 alias 字段。蓝牙状态为上次读取结果，null 表示未知。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.listSwitches)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "get_switch",
		Title:       "查询电子开关",
		Description: "按别名（name）或 BCM GPIO 编号（pin）查询一个开关的当前状态。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.getSwitch)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "set_switch",
		Title:       "打开或关闭电子开关",
		Description: "按别名（name）或 BCM GPIO 编号（pin）打开或关闭设备。会自动处理“低电平开启”的反相语义，并取消该引脚上已有的临时开启定时器。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false},
		Meta:        contractMeta(switchContract()),
	}, s.setSwitch)
	mcp.AddTool(s.server, &mcp.Tool{
		Name: "get_bluetooth_switch", Title: "读取蓝牙开关",
		Description: "按 list_switches 返回的设备 ID 实时读取蓝牙开关状态。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.getBluetoothSwitch)
	mcp.AddTool(s.server, &mcp.Tool{
		Name: "get_xiaomi_switch", Title: "读取小米蓝牙开关",
		Description: "按 list_switches 返回的 xiaomi_switches 中的 DID 读取小米蓝牙开关/插座上次记录的状态。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.getXiaomiSwitch)
	mcp.AddTool(s.server, &mcp.Tool{
		Name: "set_xiaomi_switch", Title: "控制小米蓝牙开关",
		Description: "按 DID 打开或关闭小米蓝牙开关/插座（经 BlueZ Mesh 网络下发）。",
	}, s.setXiaomiSwitch)
	mcp.AddTool(s.server, &mcp.Tool{
		Name: "set_bluetooth_switch", Title: "控制蓝牙开关",
		Description: "按设备 ID 打开或关闭蓝牙开关；空调可能影响无法读取的高级设置。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false},
		Meta:        contractMeta(bluetoothContract()),
	}, s.setBluetoothSwitch)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "set_switch_temporary",
		Title:       "临时打开电子开关",
		Description: "打开设备并在指定分钟数后自动关闭。默认 10 分钟，范围 1-1440 分钟；重复调用会替换旧的临时任务。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false},
		Meta:        contractMeta(switchContract()),
	}, s.setSwitchTemporary)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "list_sensors",
		Title:       "列出传感器",
		Description: "列出已配置的 DS18B20 传感器及其当前读数，同时列出 sysfs 中发现但尚未配置的 1-Wire 设备。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.listSensors)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "read_sensor",
		Title:       "读取传感器",
		Description: "按传感器 ID、名称或 1-Wire 地址读取一个已配置的 DS18B20 温度。只有一个传感器时可省略参数。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.readSensor)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "discover_sensors",
		Title:       "发现 1-Wire 传感器",
		Description: "列出当前 sysfs 中可直接读取的 DS18B20 设备，用于确认接线和地址。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.discoverSensors)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "get_system_status",
		Title:       "查询系统状态",
		Description: "查询树莓派主机名、型号、SoC 温度、CPU/内存/磁盘占用以及 I2C/SPI/UART 总线状态。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.getSystemStatus)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "get_system_time",
		Title:       "查询系统时间",
		Description: "查询树莓派当前系统时间、时区名称和 UTC 偏移。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.getSystemTime)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "reboot_system",
		Title:       "请求重启树莓派",
		Description: "请求重启本机，返回需要用户在浏览器打开的确认页面路径；确认并验证 sudo 密码之前不会执行。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: new(true)},
	}, s.rebootSystem)
	mcp.AddTool(s.server, &mcp.Tool{
		Name:        "shutdown_system",
		Title:       "请求关闭树莓派",
		Description: "请求关闭本机，返回需要用户在浏览器打开的确认页面路径；确认并验证 sudo 密码之前不会执行。",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: new(true)},
	}, s.shutdownSystem)
}

// switchInfo is the MCP view of one GPIO switch.
type switchInfo struct {
	Pin            int    `json:"pin" jsonschema:"BCM GPIO 编号"`
	PhysicalPin    int    `json:"physical_pin" jsonschema:"40-pin 排针上的物理引脚编号"`
	Alias          string `json:"alias,omitempty" jsonschema:"用户设置的开关别名"`
	State          string `json:"state" jsonschema:"设备状态：on 开启，off 关闭"`
	On             bool   `json:"on" jsonschema:"设备是否开启，已按反相语义换算"`
	Level          int    `json:"level" jsonschema:"物理电平：0 表示低电平，1 表示高电平"`
	Inverted       bool   `json:"inverted" jsonschema:"为 true 时低电平表示设备开启"`
	Managed        bool   `json:"managed" jsonschema:"面板是否已接管该引脚并驱动输出"`
	TemporaryUntil string `json:"temporary_until,omitempty" jsonschema:"临时开启的自动关闭时间（RFC3339）"`
	Pending        bool   `json:"pending,omitempty" jsonschema:"操作已提交待人工确认，尚未执行"`
	Note           string `json:"note,omitempty" jsonschema:"给调用方的说明"`
}

type switchList struct {
	Switches          []switchInfo      `json:"switches"`
	BluetoothSwitches []BluetoothSwitch `json:"bluetooth_switches"`
	XiaomiSwitches    []XiaomiSwitch    `json:"xiaomi_switches"`
}

// XiaomiSwitch is a Mi Home BLE Mesh switch/plug controlled through pi-panel.
type XiaomiSwitch struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Model        string `json:"model"`
	MAC          string `json:"mac,omitempty"`
	On           *bool  `json:"on" jsonschema:"上次记录的开关状态，null 表示未知"`
	Controllable bool   `json:"controllable"`
}

type xiaomiSwitchRef struct {
	ID string `json:"id" jsonschema:"小米设备 DID"`
}

type xiaomiSwitchInput struct {
	ID string `json:"id" jsonschema:"小米设备 DID"`
	On bool   `json:"on" jsonschema:"true 打开，false 关闭"`
}

type xiaomiSwitchResult struct {
	ID      string `json:"id"`
	On      bool   `json:"on"`
	Pending bool   `json:"pending,omitempty"`
	Note    string `json:"note,omitempty"`
}

type BluetoothSwitch struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	On         *bool      `json:"on" jsonschema:"上次读取的开关状态，null 表示未知"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
	Error      string     `json:"error,omitempty"`
}

type bluetoothSwitchRef struct {
	ID string `json:"id" jsonschema:"蓝牙设备 ID"`
}

type bluetoothSwitchInput struct {
	ID string `json:"id" jsonschema:"蓝牙设备 ID"`
	On bool   `json:"on" jsonschema:"true 打开，false 关闭"`
}

type bluetoothSwitchResult struct {
	ID      string `json:"id"`
	State   string `json:"state" jsonschema:"设备状态：on 开启，off 关闭"`
	On      bool   `json:"on"`
	Pending bool   `json:"pending,omitempty"`
	Note    string `json:"note,omitempty"`
}

type switchRef struct {
	Pin  int    `json:"pin,omitempty" jsonschema:"BCM GPIO 编号，例如 17；与 name 二选一"`
	Name string `json:"name,omitempty" jsonschema:"开关别名，例如 摄像头开关；与 pin 二选一"`
}

type setSwitchInput struct {
	Pin  int    `json:"pin,omitempty" jsonschema:"BCM GPIO 编号；与 name 二选一"`
	Name string `json:"name,omitempty" jsonschema:"开关别名；与 pin 二选一"`
	On   bool   `json:"on" jsonschema:"true 表示打开设备，false 表示关闭设备"`
}

type temporaryOnInput struct {
	Pin     int    `json:"pin,omitempty" jsonschema:"BCM GPIO 编号；与 name 二选一"`
	Name    string `json:"name,omitempty" jsonschema:"开关别名；与 pin 二选一"`
	Minutes int    `json:"minutes,omitempty" jsonschema:"保持开启的分钟数，可为 1-1440，默认 10"`
}

type sensorInfo struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Type    string          `json:"type"`
	Pin     int             `json:"pin"`
	Address string          `json:"address,omitempty"`
	Enabled bool            `json:"enabled"`
	Reading *sensor.Reading `json:"reading,omitempty" jsonschema:"当前温度读数，读取失败时省略"`
	Error   string          `json:"error,omitempty" jsonschema:"读取失败原因"`
}

type sensorList struct {
	Sensors    []sensorInfo    `json:"sensors"`
	Discovered []sensor.Device `json:"discovered"`
}

type readSensorInput struct {
	Sensor string `json:"sensor,omitempty" jsonschema:"传感器 ID、名称或 1-Wire 地址；只有一个传感器时可省略"`
}

type discoverSensorsOutput struct {
	Devices []sensor.Device `json:"devices"`
}

type systemStatus struct {
	Hostname    string              `json:"hostname"`
	Model       string              `json:"model,omitempty"`
	Version     string              `json:"version"`
	Backend     string              `json:"backend"`
	StartedAt   time.Time           `json:"started_at"`
	Temperature *system.Temperature `json:"temperature,omitempty"`
	Metrics     system.Metrics      `json:"metrics"`
	Buses       system.Buses        `json:"buses"`
}

type systemTime struct {
	Time             string `json:"time" jsonschema:"当前时间（RFC3339，含 UTC 偏移）"`
	TimeZone         string `json:"timezone" jsonschema:"当前时区缩写，例如 GMT 或 CST"`
	UTCOffsetSeconds int    `json:"utc_offset_seconds" jsonschema:"相对于 UTC 的偏移秒数"`
}

type powerRequest struct {
	ConfirmationPath string `json:"confirmation_path" jsonschema:"相对于面板地址的确认页面路径，须在浏览器登录并确认"`
}

func (s *Server) requestPower(action string) (*mcp.CallToolResult, powerRequest, error) {
	if s.cfg.RequestPower == nil {
		return nil, powerRequest{}, errors.New("本机电源操作不可用")
	}
	path, err := s.cfg.RequestPower(action)
	if err != nil {
		return nil, powerRequest{}, err
	}
	return nil, powerRequest{ConfirmationPath: path}, nil
}

func (s *Server) rebootSystem(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, powerRequest, error) {
	return s.requestPower("reboot")
}

func (s *Server) shutdownSystem(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, powerRequest, error) {
	return s.requestPower("shutdown")
}

func (s *Server) getSystemTime(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, systemTime, error) {
	now := time.Now()
	zone, offset := now.Zone()
	return nil, systemTime{
		Time:             now.Format(time.RFC3339),
		TimeZone:         zone,
		UTCOffsetSeconds: offset,
	}, nil
}

func (s *Server) listSwitches(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, switchList, error) {
	out := switchList{Switches: make([]switchInfo, 0), BluetoothSwitches: []BluetoothSwitch{}, XiaomiSwitches: []XiaomiSwitch{}}
	for _, pin := range board.Pins() {
		info := s.switchInfo(pin.BCM)
		// 只返回带别名的开关：未命名的裸引脚对调用方没有可引用的名称，
		// 留在列表里只会让真正的设备被淹没。
		if info.Alias == "" {
			continue
		}
		out.Switches = append(out.Switches, info)
	}
	if s.cfg.XiaomiSwitches != nil {
		out.XiaomiSwitches = append(out.XiaomiSwitches, s.cfg.XiaomiSwitches()...)
	}
	if s.cfg.BluetoothSwitches != nil {
		for _, device := range s.cfg.BluetoothSwitches() {
			if device.Name == "" && device.Error == "" {
				continue
			}
			out.BluetoothSwitches = append(out.BluetoothSwitches, device)
		}
	}
	return nil, out, nil
}

func (s *Server) getXiaomiSwitch(_ context.Context, _ *mcp.CallToolRequest, input xiaomiSwitchRef) (*mcp.CallToolResult, xiaomiSwitchResult, error) {
	if s.cfg.XiaomiStatus == nil {
		return nil, xiaomiSwitchResult{}, errors.New("小米蓝牙开关不可用")
	}
	on, err := s.cfg.XiaomiStatus(input.ID)
	return nil, xiaomiSwitchResult{ID: input.ID, On: on}, err
}

func (s *Server) setXiaomiSwitch(_ context.Context, _ *mcp.CallToolRequest, input xiaomiSwitchInput) (*mcp.CallToolResult, xiaomiSwitchResult, error) {
	if s.cfg.XiaomiSet == nil {
		return nil, xiaomiSwitchResult{}, errors.New("小米蓝牙开关不可用")
	}
	if queued, err := s.queueSwitchConfirm("xiaomi", input.ID, input.On); err != nil {
		return nil, xiaomiSwitchResult{}, err
	} else if queued {
		return nil, xiaomiSwitchResult{ID: input.ID, On: input.On, Pending: true, Note: pendingSwitchNote}, nil
	}
	on, err := s.cfg.XiaomiSet(input.ID, input.On)
	return nil, xiaomiSwitchResult{ID: input.ID, On: on}, err
}

func (s *Server) getBluetoothSwitch(ctx context.Context, _ *mcp.CallToolRequest, input bluetoothSwitchRef) (*mcp.CallToolResult, bluetoothSwitchResult, error) {
	if s.cfg.BluetoothStatus == nil {
		return nil, bluetoothSwitchResult{}, errors.New("蓝牙开关不可用")
	}
	on, err := s.cfg.BluetoothStatus(ctx, input.ID)
	return nil, bluetoothSwitchResult{ID: input.ID, State: stateString(on), On: on}, err
}

func (s *Server) setBluetoothSwitch(ctx context.Context, _ *mcp.CallToolRequest, input bluetoothSwitchInput) (*mcp.CallToolResult, bluetoothSwitchResult, error) {
	if s.cfg.BluetoothSet == nil {
		return nil, bluetoothSwitchResult{}, errors.New("蓝牙开关不可用")
	}
	on, err := s.cfg.BluetoothSet(ctx, input.ID, input.On)
	return nil, bluetoothSwitchResult{ID: input.ID, State: stateString(on), On: on}, err
}

func (s *Server) getSwitch(_ context.Context, _ *mcp.CallToolRequest, input switchRef) (*mcp.CallToolResult, switchInfo, error) {
	pin, err := s.resolvePin(input.Pin, input.Name)
	if err != nil {
		return nil, switchInfo{}, err
	}
	return nil, s.switchInfo(pin), nil
}

const pendingSwitchNote = "已提交待人工确认，请在 pi-panel 面板的“后台设置 → 开关操作确认”中确认后执行。"

// queueSwitchConfirm asks the host to queue the operation when confirmation is
// required. It returns true when the caller must stop and report a pending op.
func (s *Server) queueSwitchConfirm(kind, target string, on bool) (bool, error) {
	if s.cfg.RequestSwitchConfirm == nil {
		return false, nil
	}
	return s.cfg.RequestSwitchConfirm(kind, target, on)
}

func (s *Server) setSwitch(_ context.Context, _ *mcp.CallToolRequest, input setSwitchInput) (*mcp.CallToolResult, switchInfo, error) {
	pin, err := s.resolvePin(input.Pin, input.Name)
	if err != nil {
		return nil, switchInfo{}, err
	}
	if queued, err := s.queueSwitchConfirm("gpio", fmt.Sprint(pin), input.On); err != nil {
		return nil, switchInfo{}, err
	} else if queued {
		info := s.switchInfo(pin)
		info.Pending = true
		info.Note = pendingSwitchNote
		return nil, info, nil
	}
	if err := s.applySwitch(pin, input.On); err != nil {
		return nil, switchInfo{}, err
	}
	// A manual switch cancels any pending temporary-off task, matching the UI.
	if err := s.cfg.Store.DeleteTemporaryTask(pin); err != nil {
		return nil, switchInfo{}, fmt.Errorf("取消临时任务失败: %w", err)
	}
	return nil, s.switchInfo(pin), nil
}

func (s *Server) setSwitchTemporary(_ context.Context, _ *mcp.CallToolRequest, input temporaryOnInput) (*mcp.CallToolResult, switchInfo, error) {
	pin, err := s.resolvePin(input.Pin, input.Name)
	if err != nil {
		return nil, switchInfo{}, err
	}
	minutes := input.Minutes
	if minutes == 0 {
		minutes = defaultTemporaryMinutes
	}
	if minutes < 1 || minutes > maxTemporaryMinutes {
		return nil, switchInfo{}, fmt.Errorf("保持时长需在 1-%d 分钟之间", maxTemporaryMinutes)
	}
	previous, _ := s.cfg.Store.Pin(pin)
	if err := s.applySwitch(pin, true); err != nil {
		return nil, switchInfo{}, err
	}
	value, err := task.NewTemporary(pin, time.Now().Add(time.Duration(minutes)*time.Minute))
	if err != nil {
		return nil, switchInfo{}, fmt.Errorf("创建临时任务失败: %w", err)
	}
	if err := s.cfg.Store.ReplaceTemporaryTask(value); err != nil {
		// Do not leave the device on without an automatic off timer.
		if rollbackErr := s.applyLevel(pin, previous.Level); rollbackErr != nil {
			return nil, switchInfo{}, fmt.Errorf("保存临时任务失败: %w（回滚电平也失败: %v）", err, rollbackErr)
		}
		return nil, switchInfo{}, fmt.Errorf("保存临时任务失败: %w", err)
	}
	return nil, s.switchInfo(pin), nil
}

func (s *Server) listSensors(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, sensorList, error) {
	values := s.cfg.Store.Sensors()
	out := sensorList{
		Sensors:    make([]sensorInfo, 0, len(values)),
		Discovered: s.cfg.Sensors.Discover(),
	}
	for _, value := range values {
		out.Sensors = append(out.Sensors, s.sensorInfo(value))
	}
	return nil, out, nil
}

func (s *Server) readSensor(_ context.Context, _ *mcp.CallToolRequest, input readSensorInput) (*mcp.CallToolResult, sensorInfo, error) {
	value, err := s.findSensor(input.Sensor)
	if err != nil {
		return nil, sensorInfo{}, err
	}
	if !value.Enabled {
		return nil, sensorInfo{}, fmt.Errorf("传感器 %q 已停用", value.Name)
	}
	view := s.sensorInfo(value)
	if view.Error != "" {
		return nil, sensorInfo{}, fmt.Errorf("读取传感器 %q 失败: %s", value.Name, view.Error)
	}
	return nil, view, nil
}

func (s *Server) discoverSensors(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, discoverSensorsOutput, error) {
	devices := s.cfg.Sensors.Discover()
	if devices == nil {
		devices = []sensor.Device{}
	}
	return nil, discoverSensorsOutput{Devices: devices}, nil
}

func (s *Server) getSystemStatus(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, systemStatus, error) {
	model := s.cfg.Model
	if info := board.Detect(); info.Model != "" {
		model = info.Model
	}
	return nil, systemStatus{
		Hostname:    s.cfg.Hostname,
		Model:       model,
		Version:     s.cfg.Version,
		Backend:     s.cfg.GPIO.Name(),
		StartedAt:   s.cfg.StartedAt,
		Temperature: s.cfg.Temperature(),
		Metrics:     s.cfg.Metrics(),
		Buses:       s.cfg.Buses(),
	}, nil
}

// resolvePin accepts either a BCM pin number or an alias. Both may be provided
// as long as they refer to the same switch.
func (s *Server) resolvePin(pin int, name string) (int, error) {
	name = strings.TrimSpace(name)
	if pin > 0 {
		if !board.Valid(pin) {
			return 0, fmt.Errorf("GPIO %d 不是当前板卡可用的引脚", pin)
		}
		if name != "" {
			state, _ := s.cfg.Store.Pin(pin)
			if !strings.EqualFold(state.Alias, name) {
				return 0, fmt.Errorf("GPIO %d 的别名不是 %q", pin, name)
			}
		}
		return pin, nil
	}
	if name == "" {
		return 0, errors.New("请提供开关的 name（别名）或 pin（BCM GPIO 编号）")
	}
	for _, candidate := range board.Pins() {
		state, _ := s.cfg.Store.Pin(candidate.BCM)
		if state.Alias != "" && strings.EqualFold(state.Alias, name) {
			return candidate.BCM, nil
		}
	}
	return 0, fmt.Errorf("未找到别名 %q 对应的开关，请先用面板为引脚设置别名，或改用 pin 参数", name)
}

func (s *Server) switchInfo(pin int) switchInfo {
	state, _ := s.cfg.Store.Pin(pin)
	level := state.Level
	managed := false
	if current, owned, err := s.cfg.GPIO.Get(pin); err == nil {
		managed = owned
		if owned {
			level = int(current)
		}
	}
	physical, _ := board.Physical(pin)
	on := isOn(level, state.Inverted)
	info := switchInfo{
		Pin:         pin,
		PhysicalPin: physical,
		Alias:       state.Alias,
		State:       stateString(on),
		On:          on,
		Level:       level,
		Inverted:    state.Inverted,
		Managed:     managed,
	}
	if temporary, ok := s.cfg.Store.TemporaryTask(pin); ok {
		info.TemporaryUntil = temporary.At.Format(time.RFC3339)
	}
	return info
}

func (s *Server) applySwitch(pin int, on bool) error {
	state, _ := s.cfg.Store.Pin(pin)
	return s.applyLevel(pin, physicalLevel(on, state.Inverted))
}

func (s *Server) applyLevel(pin, level int) error {
	if err := s.cfg.GPIO.Set(pin, gpio.Level(level)); err != nil {
		return fmt.Errorf("设置 GPIO %d 失败: %w", pin, err)
	}
	if err := s.cfg.Store.SetLevel(pin, level); err != nil {
		return fmt.Errorf("保存 GPIO %d 状态失败: %w", pin, err)
	}
	return nil
}

func (s *Server) sensorInfo(value sensor.Config) sensorInfo {
	info := sensorInfo{
		ID:      value.ID,
		Name:    value.Name,
		Type:    value.Type,
		Pin:     value.Pin,
		Address: value.Address,
		Enabled: value.Enabled,
	}
	if !value.Enabled {
		return info
	}
	reading, err := s.cfg.Sensors.Read(value)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.Reading = reading
	return info
}

func (s *Server) findSensor(ref string) (sensor.Config, error) {
	ref = strings.TrimSpace(ref)
	values := s.cfg.Store.Sensors()
	if ref == "" {
		if len(values) == 1 {
			return values[0], nil
		}
		if len(values) == 0 {
			return sensor.Config{}, errors.New("尚未配置传感器，请先在面板的“传感器”页添加")
		}
		return sensor.Config{}, errors.New("存在多个传感器，请通过 sensor 参数指定 ID、名称或地址")
	}
	for _, value := range values {
		if value.ID == ref || strings.EqualFold(value.Name, ref) || strings.EqualFold(value.Address, ref) {
			return value, nil
		}
	}
	return sensor.Config{}, fmt.Errorf("未找到传感器 %q", ref)
}

func physicalLevel(on, inverted bool) int {
	level := 0
	if on {
		level = 1
	}
	if inverted {
		level = 1 - level
	}
	return level
}

func isOn(level int, inverted bool) bool {
	on := level == 1
	if inverted {
		on = !on
	}
	return on
}
