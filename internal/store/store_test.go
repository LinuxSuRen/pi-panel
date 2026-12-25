package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/sensor"
	"github.com/LinuxSuRen/pi-panel/internal/settings"
	"github.com/LinuxSuRen/pi-panel/internal/task"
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

func TestInvertedPinPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetInverted(17, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAlias(17, "低电平继电器"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLevel(17, 0); err != nil {
		t.Fatal(err)
	}
	state, _ := s.Pin(17)
	if !state.Inverted || state.Level != 0 || state.Alias != "低电平继电器" {
		t.Fatalf("unexpected state: %+v", state)
	}

	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	state, ok := reloaded.Pin(17)
	if !ok || !state.Inverted || state.Level != 0 {
		t.Fatalf("inverted state not reloaded: %+v", state)
	}
	if err := s.SetAlias(17, ""); err != nil {
		t.Fatal(err)
	}
	state, ok = s.Pin(17)
	if !ok || !state.Inverted || !state.Managed {
		t.Fatalf("clearing alias must keep an inverted managed pin: %+v", state)
	}
	if err := s.SetInverted(17, false); err != nil {
		t.Fatal(err)
	}
	if state, _ = s.Pin(17); state.Inverted {
		t.Fatalf("inverted flag not cleared: %+v", state)
	}
}

func TestInvertedEntryWithoutAliasOrLevel(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetInverted(18, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Pin(18); !ok {
		t.Fatal("an inverted pin must be persisted even without an alias")
	}
	if err := s.SetInverted(18, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Pin(18); ok {
		t.Fatal("clearing inversion should remove an otherwise empty pin entry")
	}
	if err := s.SetInverted(0, true); !errors.Is(err, ErrPinInvalid) {
		t.Fatalf("reserved pin = %v, want ErrPinInvalid", err)
	}
}

func TestSetPinConfigKeepsUnspecifiedFields(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := "  机箱风扇  "
	inverted := true
	if err := s.SetPinConfig(18, &alias, &inverted); err != nil {
		t.Fatal(err)
	}
	state, _ := s.Pin(18)
	if state.Alias != "机箱风扇" || !state.Inverted {
		t.Fatalf("unexpected state: %+v", state)
	}
	notInverted := false
	if err := s.SetPinConfig(18, nil, &notInverted); err != nil {
		t.Fatal(err)
	}
	state, _ = s.Pin(18)
	if state.Alias != "机箱风扇" || state.Inverted {
		t.Fatalf("alias changed while updating inversion: %+v", state)
	}
}

func TestSystemSettingsDefaultAndUpdatePersist(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Settings().Thermal; got.ShutdownCelsius != settings.DefaultShutdownCelsius || !got.Enabled {
		t.Fatalf("default thermal settings = %+v", got)
	}

	enabled := true
	shutdown := 90.0
	resume := 78.0
	sample := 5
	sustained := 2
	cooldown := 3
	updated, err := s.UpdateThermalProtection(settings.ThermalUpdate{
		Enabled:           &enabled,
		ShutdownCelsius:   &shutdown,
		ResumeCelsius:     &resume,
		SampleSeconds:     &sample,
		SustainedReadings: &sustained,
		CooldownMinutes:   &cooldown,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ShutdownCelsius != 90 || updated.SampleSeconds != 5 {
		t.Fatalf("updated thermal settings = %+v", updated)
	}
	invalid := 200.0
	if _, err := s.UpdateThermalProtection(settings.ThermalUpdate{ShutdownCelsius: &invalid}); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("invalid update = %v, want ErrInvalid", err)
	}

	triggeredAt := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	if err := s.MarkThermalTriggered(triggeredAt, 91.2, errors.New("shutdown failed")); err != nil {
		t.Fatal(err)
	}

	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	value := reloaded.Settings().Thermal
	if value.ShutdownCelsius != 90 || value.ResumeCelsius != 78 || value.SampleSeconds != 5 ||
		value.SustainedReadings != 2 || value.CooldownMinutes != 3 {
		t.Fatalf("thermal settings not reloaded: %+v", value)
	}
	if value.LastTriggeredAt == nil || !value.LastTriggeredAt.Equal(triggeredAt) ||
		value.LastTriggeredCelsius != 91.2 || value.LastError != "shutdown failed" {
		t.Fatalf("trigger state not reloaded: %+v", value)
	}
}

func TestOldSettingsDocumentGetsDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	raw := `{"version":1,"pins":{}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Settings().Thermal; got.ShutdownCelsius != settings.DefaultShutdownCelsius {
		t.Fatalf("old document defaults = %+v", got)
	}
}

func TestMCPSettingsMigrationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	raw := `{"version":1,"pins":{},"settings":{"thermal":{"enabled":false,"shutdown_celsius":90,"resume_celsius":75,"sample_seconds":10,"sustained_readings":3,"cooldown_minutes":10}}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Settings().MCP.Enabled || s.Settings().Thermal.ShutdownCelsius != 90 {
		t.Fatalf("old settings not preserved: %+v", s.Settings())
	}
	if err := s.SetMCPEnabled(false); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Settings().MCP.Enabled || reloaded.Settings().Thermal.ShutdownCelsius != 90 {
		t.Fatalf("settings not reloaded: %+v", reloaded.Settings())
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"pins":{},"settings":{"mcp":{"enabled":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Settings().MCP.Enabled || reloaded.Settings().Thermal.ShutdownCelsius != settings.DefaultShutdownCelsius {
		t.Fatalf("missing thermal defaults reset MCP: %+v", reloaded.Settings())
	}
}

func TestSSOSettingsPersistence(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Settings().SSO.Enabled {
		t.Fatal("SSO should default to disabled")
	}
	next, err := s.UpdateSSO(settings.SSOUpdate{
		Enabled:      true,
		Issuer:       "http://raspberrypi.local",
		ClientID:     "pi-panel",
		ClientSecret: "secret",
		RedirectURL:  "http://raspberrypi.local:18090/oauth/callback",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !next.Enabled || next.ClientSecret != "secret" {
		t.Fatalf("unexpected SSO settings: %+v", next)
	}
	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Settings().SSO; !got.Enabled || got.ClientSecret != "secret" || got.ClientID != "pi-panel" {
		t.Fatalf("SSO settings not reloaded: %+v", got)
	}
	// An empty secret keeps the previously stored value.
	next, err = s.UpdateSSO(settings.SSOUpdate{Enabled: true, Issuer: "http://raspberrypi.local",
		ClientID: "pi-panel", RedirectURL: "http://raspberrypi.local:18090/oauth/callback"})
	if err != nil {
		t.Fatal(err)
	}
	if next.ClientSecret != "secret" {
		t.Fatalf("secret was not preserved: %+v", next)
	}
	if _, err := s.UpdateSSO(settings.SSOUpdate{Enabled: true}); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("incomplete SSO config = %v, want ErrInvalid", err)
	}
}

func TestSensorCRUDPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.AddSensor(sensor.Config{
		Name: "环境温度", Type: sensor.TypeDS18B20, Pin: 4,
		Address: "28-0316a4b1c2d3", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" {
		t.Fatal("sensor ID was not generated")
	}
	if _, err := s.AddSensor(sensor.Config{
		Name: "环境温度2", Type: sensor.TypeDS18B20, Pin: 17, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddSensor(sensor.Config{
		Name: "环境温度", Type: sensor.TypeDS18B20, Pin: 18, Enabled: true,
	}); !errors.Is(err, ErrSensorConflict) {
		t.Fatalf("duplicate name = %v, want ErrSensorConflict", err)
	}
	if _, err := s.AddSensor(sensor.Config{
		Name: "无效", Type: sensor.TypeDS18B20, Pin: 0, Enabled: true,
	}); !errors.Is(err, ErrSensorInvalid) {
		t.Fatalf("invalid sensor = %v, want ErrSensorInvalid", err)
	}

	name := "机箱温度"
	pin := 27
	enabled := false
	updated, err := s.UpdateSensor(created.ID, sensor.Update{
		Name: &name, Pin: &pin, Enabled: &enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "机箱温度" || updated.Pin != 27 || updated.Enabled || updated.Address != created.Address {
		t.Fatalf("updated sensor = %+v", updated)
	}
	if _, err := s.UpdateSensor("missing", sensor.Update{Name: &name}); !errors.Is(err, ErrSensorMissing) {
		t.Fatalf("missing sensor = %v, want ErrSensorMissing", err)
	}

	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	values := reloaded.Sensors()
	if len(values) != 2 {
		t.Fatalf("saved sensors = %+v", values)
	}
	if values[0].Name != "机箱温度" || values[0].Pin != 27 || values[0].Enabled {
		t.Fatalf("sensor not reloaded: %+v", values[0])
	}
	if err := reloaded.DeleteSensor(created.ID); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.DeleteSensor(created.ID); !errors.Is(err, ErrSensorMissing) {
		t.Fatalf("second delete = %v, want ErrSensorMissing", err)
	}
	if len(reloaded.Sensors()) != 1 {
		t.Fatalf("sensor was not deleted: %+v", reloaded.Sensors())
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

func TestTasksPersist(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	first, err := task.New(18, task.ActionOn, task.RepeatDaily, "", "08:30", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTask(first); err != nil {
		t.Fatal(err)
	}
	second, err := task.NewTemporary(18, time.Now().Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceTemporaryTask(second); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceTemporaryTask(second); err != nil {
		t.Fatal(err)
	}
	if values := s.Tasks(); len(values) != 2 {
		t.Fatalf("got %d tasks, want 2", len(values))
	}
	if got, ok := s.TemporaryTask(18); !ok || got.ID != second.ID {
		t.Fatalf("temporary task = %+v, ok=%v", got, ok)
	}

	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	values := reloaded.Tasks()
	if len(values) != 2 {
		t.Fatalf("reloaded %d tasks, want 2", len(values))
	}
	found := false
	for _, value := range values {
		if value.ID == first.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("daily task was not persisted")
	}
	if err := reloaded.SetTaskEnabled(first.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.DeleteTask(second.ID); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.DeleteTemporaryTask(18); err != nil {
		t.Fatal(err)
	}
	if values := reloaded.Tasks(); len(values) != 1 || values[0].Enabled {
		t.Fatalf("unexpected tasks after updates: %+v", values)
	}
}

func TestXiaomiStatePersists(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveXiaomiLogin(XiaomiKeys{
		NetKey:  "00112233445566778899AABBCCDDEEFF",
		AppKey:  "ffeeddccbbaa99887766554433221100",
		IVIndex: 3,
	}, []XiaomiDevice{
		{DID: "did-1", Name: "客厅灯", Model: "yeelink.light.bslamp2", Unicast: 0x0104, HasUnicast: true},
		{DID: "did-2", Name: "台灯", Model: "yeelink.light.lamp1"},
	}); err != nil {
		t.Fatal(err)
	}
	state := s.Xiaomi()
	if state.Keys == nil || state.Keys.NetKey != "00112233445566778899aabbccddeeff" {
		t.Fatalf("keys not canonicalised: %+v", state.Keys)
	}
	if state.Keys.Imported {
		t.Fatal("fresh keys must not be marked imported")
	}
	if len(state.Devices) != 2 || state.Devices[0].On != nil {
		t.Fatalf("devices = %+v", state.Devices)
	}
	if _, err := s.SetXiaomiDevicePower("did-1", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetXiaomiKeysImported(true); err != nil {
		t.Fatal(err)
	}

	// A repeated login for the same account must keep the on/off state and the
	// local Mesh import flag instead of resetting them.
	if _, err := s.SaveXiaomiLogin(XiaomiKeys{
		NetKey:  "00112233445566778899aabbccddeeff",
		AppKey:  "ffeeddccbbaa99887766554433221100",
		IVIndex: 3,
	}, []XiaomiDevice{
		{DID: "did-1", Name: "客厅灯", Unicast: 0x0104, HasUnicast: true},
		{DID: "did-2", Name: "台灯"},
	}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	state = reloaded.Xiaomi()
	if state.Keys == nil || !state.Keys.Imported {
		t.Fatalf("import flag was not preserved: %+v", state.Keys)
	}
	if len(state.Devices) != 2 || state.Devices[0].On == nil || !*state.Devices[0].On {
		t.Fatalf("device power was not preserved: %+v", state.Devices)
	}
	if _, err := reloaded.SetXiaomiDevicePower("missing", true); !errors.Is(err, ErrXiaomiMissing) {
		t.Fatalf("missing device = %v, want ErrXiaomiMissing", err)
	}
	if _, err := reloaded.SaveXiaomiLogin(XiaomiKeys{NetKey: "bad", AppKey: "bad"}, nil); !errors.Is(err, ErrXiaomiInvalid) {
		t.Fatalf("bad keys = %v, want ErrXiaomiInvalid", err)
	}
}
