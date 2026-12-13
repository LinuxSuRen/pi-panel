package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/sensor"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/system"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeSensorReader struct {
	reading *sensor.Reading
	devices []sensor.Device
	err     error
}

func (f *fakeSensorReader) Read(sensor.Config) (*sensor.Reading, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.reading, nil
}

func (f *fakeSensorReader) Discover() []sensor.Device {
	return f.devices
}

type testPanel struct {
	store  *store.Store
	mock   *gpio.Mock
	reader *fakeSensorReader
	server *Server
	client *mcp.ClientSession
}

func newTestPanel(t *testing.T) *testPanel {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mock := gpio.NewMock()
	reader := &fakeSensorReader{
		reading: &sensor.Reading{
			Celsius: 23.5,
			Source:  "1-wire",
			Address: "28-0316a4b1c2d3",
			At:      time.Now().UTC(),
		},
		devices: []sensor.Device{{Address: "28-0316a4b1c2d3", Celsius: 23.5}},
	}
	srv, err := New(Config{
		Store:   st,
		GPIO:    mock,
		Sensors: reader,
		Temperature: func() *system.Temperature {
			return &system.Temperature{Celsius: 42.8, Source: "thermal_zone0"}
		},
		Buses: func() system.Buses {
			return system.Buses{I2C: system.BusStatus{Enabled: true, Devices: []string{"i2c-1"}}}
		},
		Metrics: func() system.Metrics {
			return system.Metrics{
				CPUPercent: 12.5,
				Memory:     system.Usage{TotalBytes: 1024, UsedBytes: 512, Percent: 50},
				Disk:       system.Usage{TotalBytes: 2048, UsedBytes: 1024, Percent: 50},
			}
		},
		Hostname:  "pi-test",
		Model:     "Raspberry Pi 2 Model B",
		Version:   "v0.0.0-test",
		StartedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := srv.MCP().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		session.Close()
		serverSession.Close()
	})
	return &testPanel{store: st, mock: mock, reader: reader, server: srv, client: session}
}

func callTool[T any](t *testing.T, session *mcp.ClientSession, name string, args map[string]any) T {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if result.IsError {
		t.Fatalf("call %s returned tool error: %+v", name, result.Content)
	}
	var out T
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("marshal %s result: %v", name, err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s result: %v (%s)", name, err, raw)
	}
	return out
}

func callToolError(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if !result.IsError {
		t.Fatalf("call %s unexpectedly succeeded: %+v", name, result.StructuredContent)
	}
	var text strings.Builder
	for _, content := range result.Content {
		if value, ok := content.(*mcp.TextContent); ok {
			text.WriteString(value.Text)
		}
	}
	return text.String()
}

func TestToolContracts(t *testing.T) {
	panel := newTestPanel(t)
	result, err := panel.client.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// contractJSON mirrors docs/mcp-tool-contract.md §2 exactly.
	type contractJSON struct {
		Version   int `json:"version"`
		Preflight *struct {
			Type        string   `json:"type"`
			ListTool    string   `json:"listTool"`
			ArgField    string   `json:"argField"`
			NameField   string   `json:"nameField"`
			AliasFields []string `json:"aliasFields"`
			OnAmbiguous string   `json:"onAmbiguous"`
			OnMiss      string   `json:"onMiss"`
			FanOut      bool     `json:"fanOut"`
		} `json:"preflight"`
		Verify *struct {
			ReadTool   string            `json:"readTool"`
			KeyMap     map[string]string `json:"keyMap"`
			StateField string            `json:"stateField"`
			Expect     struct {
				Arg        string `json:"arg"`
				TrueValue  string `json:"trueValue"`
				FalseValue string `json:"falseValue"`
			} `json:"expect"`
			RetryDelaysMS []int `json:"retryDelaysMS"`
		} `json:"verify"`
	}

	switchPreflight := contractJSON{}
	switchPreflight.Version = 1
	contracts := map[string]func(got contractJSON){
		"set_switch": func(got contractJSON) {
			if got.Preflight == nil {
				t.Fatal("set_switch contract has no preflight")
			}
			p := got.Preflight
			if p.Type != "entity-list" || p.ListTool != "list_switches" || p.ArgField != "name" ||
				p.NameField != "alias" || len(p.AliasFields) != 0 ||
				p.OnAmbiguous != "clarify" || p.OnMiss != "reject" || !p.FanOut {
				t.Fatalf("set_switch preflight = %+v", p)
			}
			v := got.Verify
			if v == nil || v.ReadTool != "get_switch" || v.KeyMap["name"] != "name" ||
				v.StateField != "state" || v.Expect.Arg != "on" || v.Expect.TrueValue != "on" ||
				v.Expect.FalseValue != "off" || strings.Join(toStrings(v.RetryDelaysMS), ",") != "500,1500,3000" {
				t.Fatalf("set_switch verify = %+v", v)
			}
		},
		"set_switch_temporary": func(got contractJSON) {
			if got.Verify == nil || got.Verify.KeyMap["name"] != "name" || len(got.Verify.KeyMap) != 1 {
				t.Fatalf("set_switch_temporary verify keyMap = %+v", got.Verify)
			}
			if got.Preflight == nil || got.Preflight.ArgField != "name" {
				t.Fatalf("set_switch_temporary preflight = %+v", got.Preflight)
			}
		},
		"set_bluetooth_switch": func(got contractJSON) {
			if got.Preflight == nil {
				t.Fatal("set_bluetooth_switch contract has no preflight")
			}
			p := got.Preflight
			if p.ListTool != "list_switches" || p.ArgField != "id" || p.NameField != "id" ||
				strings.Join(p.AliasFields, ",") != "name" || p.OnAmbiguous != "clarify" ||
				p.OnMiss != "reject" || !p.FanOut {
				t.Fatalf("set_bluetooth_switch preflight = %+v", p)
			}
			v := got.Verify
			if v == nil || v.ReadTool != "get_bluetooth_switch" || v.KeyMap["id"] != "id" ||
				v.StateField != "state" || v.Expect.Arg != "on" || v.Expect.TrueValue != "on" ||
				v.Expect.FalseValue != "off" || strings.Join(toStrings(v.RetryDelaysMS), ",") != "500,1500,3000" {
				t.Fatalf("set_bluetooth_switch verify = %+v", v)
			}
		},
	}

	found := map[string]bool{}
	for _, tool := range result.Tools {
		raw, ok := tool.Meta[contractExtension]
		if !ok {
			continue
		}
		found[tool.Name] = true
		if tool.Annotations == nil || tool.Annotations.ReadOnlyHint {
			t.Errorf("%s should declare readOnlyHint=false", tool.Name)
		}
		payload, err := json.Marshal(raw)
		if err != nil {
			t.Fatalf("marshal contract of %s: %v", tool.Name, err)
		}
		var got contractJSON
		if err := json.Unmarshal(payload, &got); err != nil {
			t.Fatalf("unmarshal contract of %s: %v (%s)", tool.Name, err, payload)
		}
		if got.Version != 1 {
			t.Fatalf("%s contract version = %d, want 1", tool.Name, got.Version)
		}
		if check, ok := contracts[tool.Name]; ok {
			check(got)
			delete(contracts, tool.Name)
		} else {
			t.Errorf("tool %q carries an unexpected contract", tool.Name)
		}
	}
	if len(contracts) != 0 {
		t.Fatalf("missing contracts: %v", contracts)
	}

	// Read tools must not carry a contract and must stay read-only.
	readOnly := map[string]bool{
		"list_switches": true, "get_switch": true, "get_bluetooth_switch": true,
		"list_sensors": true, "read_sensor": true, "discover_sensors": true,
		"get_system_status": true, "get_system_time": true,
	}
	for _, tool := range result.Tools {
		if readOnly[tool.Name] {
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Errorf("%s should declare readOnlyHint=true", tool.Name)
			}
			if _, ok := tool.Meta[contractExtension]; ok {
				t.Errorf("%s must not carry a contract", tool.Name)
			}
			delete(readOnly, tool.Name)
		}
	}
	if len(readOnly) != 0 {
		t.Fatalf("missing read tools: %v", readOnly)
	}
}

func toStrings(values []int) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = strconv.Itoa(value)
	}
	return out
}

func TestGetSwitchReturnsStableState(t *testing.T) {
	panel := newTestPanel(t)
	if err := panel.store.SetAlias(17, "摄像头开关"); err != nil {
		t.Fatal(err)
	}
	if err := panel.store.SetInverted(4, true); err != nil {
		t.Fatal(err)
	}
	info := callTool[switchInfo](t, panel.client, "get_switch", map[string]any{"name": "摄像头开关"})
	if info.State != "off" || info.On {
		t.Fatalf("get_switch state = %+v, want off", info)
	}
	callTool[switchInfo](t, panel.client, "set_switch", map[string]any{"name": "摄像头开关", "on": true})
	info = callTool[switchInfo](t, panel.client, "get_switch", map[string]any{"pin": 17})
	if info.State != "on" || !info.On {
		t.Fatalf("get_switch state = %+v, want on", info)
	}
	// 低电平开启的开关反相后 on=true，state 仍须与 on 一致。
	inverted := callTool[switchInfo](t, panel.client, "set_switch", map[string]any{"pin": 4, "on": true})
	if inverted.State != "on" || !inverted.On || inverted.Level != 0 {
		t.Fatalf("inverted state = %+v", inverted)
	}
}

func TestToolsAreRegistered(t *testing.T) {
	panel := newTestPanel(t)
	result, err := panel.client.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range result.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{
		"list_switches", "get_switch", "set_switch", "set_switch_temporary", "get_bluetooth_switch", "set_bluetooth_switch",
		"get_xiaomi_switch", "set_xiaomi_switch", "confirm_xiaomi_switch",
		"list_sensors", "read_sensor", "discover_sensors", "get_system_status", "get_system_time", "reboot_system", "shutdown_system",
	} {
		if !names[want] {
			t.Errorf("tool %q is not registered", want)
		}
	}
}

func TestToolReadOnlyAnnotations(t *testing.T) {
	panel := newTestPanel(t)
	result, err := panel.client.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	readOnly := map[string]bool{
		"list_switches": true, "get_switch": true, "list_sensors": true,
		"get_bluetooth_switch": true, "set_bluetooth_switch": false,
		"get_xiaomi_switch": true, "set_xiaomi_switch": false, "confirm_xiaomi_switch": false,
		"read_sensor": true, "discover_sensors": true, "get_system_status": true, "get_system_time": true,
		"set_switch": false, "set_switch_temporary": false, "reboot_system": false, "shutdown_system": false,
	}
	for _, tool := range result.Tools {
		want, ok := readOnly[tool.Name]
		if !ok {
			t.Errorf("unexpected tool %q", tool.Name)
			continue
		}
		got := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		if got != want {
			t.Errorf("%s readOnlyHint = %v, want %v", tool.Name, got, want)
		}
		delete(readOnly, tool.Name)
	}
	if len(readOnly) != 0 {
		t.Fatalf("missing tools: %v", readOnly)
	}
}

func TestBluetoothSwitchTools(t *testing.T) {
	panel := newTestPanel(t)
	if err := panel.store.SetAlias(17, "摄像头"); err != nil {
		t.Fatal(err)
	}
	panel.server.cfg.BluetoothSwitches = func() []BluetoothSwitch {
		return []BluetoothSwitch{
			{ID: "fan-id", Name: "Fan", Type: "midea_fan"},
			{ID: "empty-id", Type: "midea_fan"},
		}
	}
	on := false
	panel.server.cfg.BluetoothStatus = func(_ context.Context, id string) (bool, error) {
		if id != "fan-id" {
			return false, errors.New("unknown device")
		}
		return on, nil
	}
	panel.server.cfg.BluetoothSet = func(ctx context.Context, id string, value bool) (bool, error) {
		if _, err := panel.server.cfg.BluetoothStatus(ctx, id); err != nil {
			return false, err
		}
		on = value
		return on, nil
	}
	list := callTool[switchList](t, panel.client, "list_switches", nil)
	if len(list.Switches) != 1 || list.Switches[0].Alias != "摄像头" || list.Switches[0].Pin != 17 {
		// 未命名引脚必须被过滤掉，只留下带别名的设备。
		t.Fatalf("switch list = %+v, want only the aliased pin 17", list)
	}
	if len(list.BluetoothSwitches) != 1 || list.BluetoothSwitches[0].On != nil {
		t.Fatalf("bluetooth list = %+v, want only the named device", list)
	}
	got := callTool[bluetoothSwitchResult](t, panel.client, "get_bluetooth_switch", map[string]any{"id": "fan-id"})
	if got.On || got.State != "off" {
		t.Fatal("fan unexpectedly on")
	}
	got = callTool[bluetoothSwitchResult](t, panel.client, "set_bluetooth_switch", map[string]any{"id": "fan-id", "on": true})
	if !got.On || got.State != "on" || !on {
		t.Fatal("fan was not turned on")
	}
	if msg := callToolError(t, panel.client, "set_bluetooth_switch", map[string]any{"id": "missing", "on": true}); !strings.Contains(msg, "unknown device") {
		t.Fatalf("missing device error = %q", msg)
	}
}

func TestSetSwitchByNameAndInvertedSemantics(t *testing.T) {
	panel := newTestPanel(t)
	if err := panel.store.SetAlias(17, "摄像头开关"); err != nil {
		t.Fatal(err)
	}
	if err := panel.store.SetInverted(4, true); err != nil {
		t.Fatal(err)
	}

	info := callTool[switchInfo](t, panel.client, "set_switch", map[string]any{
		"name": "摄像头开关",
		"on":   true,
	})
	if info.Pin != 17 || !info.On || info.Level != 1 || info.State != "on" {
		t.Fatalf("set by alias = %+v", info)
	}
	if level, _, _ := panel.mock.Get(17); level != gpio.High {
		t.Fatalf("mock level = %v, want high", level)
	}
	if state, _ := panel.store.Pin(17); state.Level != 1 {
		t.Fatalf("stored level = %d, want 1", state.Level)
	}

	// A low-trigger relay must be driven low to turn on.
	inverted := callTool[switchInfo](t, panel.client, "set_switch", map[string]any{
		"pin": 4,
		"on":  true,
	})
	if !inverted.On || inverted.Level != 0 || !inverted.Inverted {
		t.Fatalf("inverted on = %+v", inverted)
	}
	if level, _, _ := panel.mock.Get(4); level != gpio.Low {
		t.Fatalf("inverted mock level = %v, want low", level)
	}

	// Unknown aliases must produce a readable tool error, not a protocol error.
	message := callToolError(t, panel.client, "set_switch", map[string]any{"name": "不存在", "on": true})
	if !strings.Contains(message, "未找到别名") {
		t.Fatalf("unknown alias error = %q", message)
	}
}

func TestTemporarySwitchSchedulesAutoOff(t *testing.T) {
	panel := newTestPanel(t)
	if err := panel.store.SetAlias(22, "风扇"); err != nil {
		t.Fatal(err)
	}
	info := callTool[switchInfo](t, panel.client, "set_switch_temporary", map[string]any{
		"name":    "风扇",
		"minutes": 5,
	})
	if !info.On || info.Pin != 22 || info.TemporaryUntil == "" {
		t.Fatalf("temporary on = %+v", info)
	}
	pending, ok := panel.store.TemporaryTask(22)
	if !ok || !pending.Temporary {
		t.Fatal("no temporary task was stored")
	}
	if remaining := time.Until(pending.At); remaining < 4*time.Minute || remaining > 6*time.Minute {
		t.Fatalf("temporary task at %v, want about 5 minutes", pending.At)
	}

	// A manual switch cancels the pending automatic off.
	callTool[switchInfo](t, panel.client, "set_switch", map[string]any{"name": "风扇", "on": false})
	if _, ok := panel.store.TemporaryTask(22); ok {
		t.Fatal("temporary task should be canceled by manual switch")
	}
}

func TestSensorTools(t *testing.T) {
	panel := newTestPanel(t)
	stored, err := panel.store.AddSensor(sensor.Config{
		Name: "室内温度", Type: sensor.TypeDS18B20, Pin: 4, Address: "28-0316a4b1c2d3", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	list := callTool[sensorList](t, panel.client, "list_sensors", nil)
	if len(list.Sensors) != 1 || list.Sensors[0].ID != stored.ID {
		t.Fatalf("list sensors = %+v", list)
	}
	if list.Sensors[0].Reading == nil || list.Sensors[0].Reading.Celsius != 23.5 {
		t.Fatalf("sensor reading = %+v", list.Sensors[0])
	}
	if len(list.Discovered) != 1 || list.Discovered[0].Address != "28-0316a4b1c2d3" {
		t.Fatalf("discovered = %+v", list.Discovered)
	}

	read := callTool[sensorInfo](t, panel.client, "read_sensor", map[string]any{"sensor": "室内温度"})
	if read.Reading == nil || read.Reading.Celsius != 23.5 {
		t.Fatalf("read sensor = %+v", read)
	}

	found := callTool[discoverSensorsOutput](t, panel.client, "discover_sensors", nil)
	if len(found.Devices) != 1 {
		t.Fatalf("discover sensors = %+v", found)
	}

	panel.reader.err = errors.New("CRC 校验未通过")
	message := callToolError(t, panel.client, "read_sensor", map[string]any{"sensor": stored.ID})
	if !strings.Contains(message, "CRC 校验未通过") {
		t.Fatalf("sensor read error = %q", message)
	}
}

func TestSystemStatusTool(t *testing.T) {
	panel := newTestPanel(t)
	status := callTool[systemStatus](t, panel.client, "get_system_status", nil)
	if status.Hostname != "pi-test" || status.Backend != "mock" {
		t.Fatalf("system status = %+v", status)
	}

	if status.Temperature == nil || status.Temperature.Celsius != 42.8 {
		t.Fatalf("temperature = %+v", status.Temperature)
	}
	if status.Metrics.CPUPercent != 12.5 || !status.Buses.I2C.Enabled {
		t.Fatalf("metrics/buses = %+v", status)
	}
}

func TestSystemTimeTool(t *testing.T) {
	panel := newTestPanel(t)
	before := time.Now().Add(-time.Second)
	got := callTool[systemTime](t, panel.client, "get_system_time", nil)
	after := time.Now().Add(time.Second)
	parsed, err := time.Parse(time.RFC3339, got.Time)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Before(before) || parsed.After(after) {
		t.Fatalf("system time = %v, want between %v and %v", parsed, before, after)
	}
	_, offset := parsed.Zone()
	name, _ := time.Now().Zone()
	if got.TimeZone != name || got.UTCOffsetSeconds != offset {
		t.Fatalf("system time zone = %+v, want %s and %d", got, name, offset)
	}
}

// TestListSwitchesEntriesCarryContractNameField 保证契约声明与实际列表数据一致：
// 每个开关条目必须包含契约 nameField 指定的字段，否则客户端实体收集会全部落空。
func TestListSwitchesEntriesCarryContractNameField(t *testing.T) {
	panel := newTestPanel(t)
	if err := panel.store.SetAlias(2, "卧室摄像头"); err != nil {
		t.Fatal(err)
	}
	if err := panel.store.SetAlias(4, "客厅摄像头"); err != nil {
		t.Fatal(err)
	}
	type listResult struct {
		Switches []map[string]any `json:"switches"`
	}
	payload := callTool[listResult](t, panel.client, "list_switches", map[string]any{})
	if len(payload.Switches) == 0 {
		t.Fatal("list result has no switches")
	}
	for _, item := range payload.Switches {
		alias, _ := item["alias"].(string)
		if strings.TrimSpace(alias) == "" {
			t.Fatalf("switch entry missing alias (contract nameField): %v", item)
		}
	}
}
