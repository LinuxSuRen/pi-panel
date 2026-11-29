package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadTemperature(t *testing.T) {
	root := t.TempDir()
	writeTemp := func(zone, value string) {
		t.Helper()
		dir := filepath.Join(root, zone)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "temp"), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeTemp("thermal_zone1", "61234\n")
	writeTemp("thermal_zone0", "45678\n")

	got := readTemperature(root)
	if got == nil {
		t.Fatal("expected a temperature")
	}
	if got.Celsius != 45.7 || got.Source != "thermal_zone0" {
		t.Fatalf("temperature = %+v", got)
	}
}

func TestReadTemperatureIgnoresInvalidZones(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "thermal_zone0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "temp"), []byte("unknown"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readTemperature(root); got != nil {
		t.Fatalf("invalid sensor should be ignored: %+v", got)
	}
}
