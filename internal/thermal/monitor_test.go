package thermal

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/settings"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/system"
)

func TestMonitorRequiresSustainedHighTemperature(t *testing.T) {
	st := newTestStore(t)
	reading := &system.Temperature{Celsius: 86, Source: "thermal_zone0"}
	calls := 0
	m := newTestMonitor(t, st, func() *system.Temperature { return reading }, func(_ context.Context, celsius float64) error {
		calls++
		if celsius != 86 {
			t.Fatalf("shutdown temperature = %v", celsius)
		}
		return nil
	})

	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	m.checkAt(base)
	m.checkAt(base.Add(time.Second))
	if calls != 0 {
		t.Fatalf("shutdown called after %d hot readings", calls)
	}
	if status := m.Status(); status.Streak != 2 || status.Triggered {
		t.Fatalf("status before threshold = %+v", status)
	}
	m.checkAt(base.Add(2 * time.Second))
	if calls != 1 {
		t.Fatalf("shutdown calls = %d, want 1", calls)
	}
	status := m.Status()
	if !status.Triggered || status.Attempts != 1 || status.Streak != 0 {
		t.Fatalf("status after trigger = %+v", status)
	}
	if value := st.Settings().Thermal; value.LastTriggeredAt == nil || value.LastTriggeredCelsius != 86 ||
		value.LastError != "" {
		t.Fatalf("persisted trigger state = %+v", value)
	}
}

func TestMonitorResetsOnCoolTemperatureAndDisabled(t *testing.T) {
	st := newTestStore(t)
	configureThermal(t, st, settings.ThermalUpdate{
		SustainedReadings: intPtr(2),
		CooldownMinutes:   intPtr(0),
	})
	reading := &system.Temperature{Celsius: 88}
	calls := 0
	m := newTestMonitor(t, st, func() *system.Temperature { return reading }, func(context.Context, float64) error {
		calls++
		return nil
	})

	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	m.checkAt(base)
	m.checkAt(base.Add(time.Second))
	if calls != 1 {
		t.Fatalf("first trigger calls = %d", calls)
	}

	reading = &system.Temperature{Celsius: 70}
	m.checkAt(base.Add(2 * time.Second))
	if status := m.Status(); status.Triggered || status.Streak != 0 {
		t.Fatalf("cool reading should clear trigger: %+v", status)
	}

	reading = &system.Temperature{Celsius: 88}
	m.checkAt(base.Add(3 * time.Second))
	m.checkAt(base.Add(4 * time.Second))
	if calls != 2 {
		t.Fatalf("shutdown calls after reset = %d, want 2", calls)
	}

	enabled := false
	if _, err := st.UpdateThermalProtection(settings.ThermalUpdate{Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	m.checkAt(base.Add(5 * time.Second))
	m.checkAt(base.Add(6 * time.Second))
	if calls != 2 {
		t.Fatalf("disabled monitor triggered shutdown: %d calls", calls)
	}
}

func TestMonitorRetriesFailedShutdownAfterCooldown(t *testing.T) {
	st := newTestStore(t)
	configureThermal(t, st, settings.ThermalUpdate{
		SustainedReadings: intPtr(1),
		CooldownMinutes:   intPtr(1),
	})
	reading := &system.Temperature{Celsius: 90}
	calls := 0
	m := newTestMonitor(t, st, func() *system.Temperature { return reading }, func(context.Context, float64) error {
		calls++
		return errors.New("permission denied")
	})

	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	m.checkAt(base)
	m.checkAt(base.Add(30 * time.Second))
	if calls != 1 {
		t.Fatalf("retried inside cooldown: %d calls", calls)
	}
	m.checkAt(base.Add(61 * time.Second))
	if calls != 2 {
		t.Fatalf("did not retry after cooldown: %d calls", calls)
	}
	value := st.Settings().Thermal
	if value.LastError != "permission denied" {
		t.Fatalf("shutdown error was not persisted: %+v", value)
	}
	if value.LastTriggeredAt == nil || !value.LastTriggeredAt.Equal(base.Add(61*time.Second)) {
		t.Fatalf("last trigger time = %v", value.LastTriggeredAt)
	}
}

func TestMonitorWithoutSensorDoesNotTrigger(t *testing.T) {
	st := newTestStore(t)
	m := newTestMonitor(t, st, func() *system.Temperature { return nil }, func(context.Context, float64) error {
		t.Fatal("shutdown should not run without a temperature sensor")
		return nil
	})
	m.checkAt(time.Now())
	if status := m.Status(); status.Celsius != nil || status.Streak != 0 || status.Triggered {
		t.Fatalf("status without sensor = %+v", status)
	}
}

func TestStartValidatesDependencies(t *testing.T) {
	st := newTestStore(t)
	reader := func() *system.Temperature { return nil }
	shutdown := func(context.Context, float64) error { return nil }
	if _, err := Start(context.Background(), Config{ReadTemperature: reader, Shutdown: shutdown}); err == nil {
		t.Fatal("expected an error without a store")
	}
	if _, err := Start(context.Background(), Config{Store: st, Shutdown: shutdown}); err == nil {
		t.Fatal("expected an error without a temperature reader")
	}
	if _, err := Start(context.Background(), Config{Store: st, ReadTemperature: reader}); err == nil {
		t.Fatal("expected an error without a shutdown callback")
	}
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func newTestMonitor(t *testing.T, st *store.Store, reader ReadTemperature, shutdown Shutdown) *Monitor {
	t.Helper()
	m, err := Start(context.Background(), Config{
		Store:           st,
		ReadTemperature: reader,
		Shutdown:        shutdown,
		Interval:        time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	return m
}

func configureThermal(t *testing.T, st *store.Store, update settings.ThermalUpdate) {
	t.Helper()
	if _, err := st.UpdateThermalProtection(update); err != nil {
		t.Fatal(err)
	}
}

func intPtr(value int) *int { return &value }
