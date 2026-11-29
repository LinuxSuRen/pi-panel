package sensor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const healthySlave = "70 01 4b 46 7f ff 0c 10 4d : crc=4d YES\n" +
	"70 01 4b 46 7f ff 0c 10 4d t=23125\n"

func TestNormalizeAndUpdate(t *testing.T) {
	value, err := Normalize(Config{
		Name: "  环境温度  ", Type: " DS18B20 ", Pin: 4, Address: " 28-0316A4B1C2D3 ", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if value.Name != "环境温度" || value.Type != TypeDS18B20 || value.Address != "28-0316a4b1c2d3" {
		t.Fatalf("normalization = %+v", value)
	}

	name := "机箱温度"
	next, err := (Update{Name: &name}).Apply(value)
	if err != nil {
		t.Fatal(err)
	}
	if next.Name != "机箱温度" || next.Pin != 4 || next.Address != value.Address {
		t.Fatalf("partial update = %+v", next)
	}

	for _, invalid := range []Config{
		{Name: "", Type: TypeDS18B20, Pin: 4, Enabled: true},
		{Name: "温度", Type: "dht11", Pin: 4, Enabled: true},
		{Name: "温度", Type: TypeDS18B20, Pin: 0, Enabled: true},
		{Name: "温度", Type: TypeDS18B20, Pin: 4, Address: "28-bad", Enabled: true},
	} {
		if _, err := Normalize(invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("normalize %+v = %v, want ErrInvalid", invalid, err)
		}
	}
}

func TestReaderReadsAndDiscoversDS18B20(t *testing.T) {
	root := t.TempDir()
	address := "28-0316a4b1c2d3"
	writeSlave(t, root, address, healthySlave)
	reader := NewReader(root)

	devices := reader.Discover()
	if len(devices) != 1 || devices[0].Address != address || devices[0].Celsius != 23.1 {
		t.Fatalf("discovered = %+v", devices)
	}

	reading, err := reader.Read(Config{Type: TypeDS18B20, Pin: 4, Address: address, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if reading.Celsius != 23.1 || reading.Address != address || reading.Source != "1-wire" {
		t.Fatalf("reading = %+v", reading)
	}

	// An empty address selects the first discovered device.
	reading, err = reader.Read(Config{Type: TypeDS18B20, Pin: 4, Enabled: true})
	if err != nil || reading.Celsius != 23.1 {
		t.Fatalf("auto-discovered reading = %+v, %v", reading, err)
	}
}

func TestReaderDiscoversSysfsSymlinks(t *testing.T) {
	root := t.TempDir()
	realRoot := filepath.Join(root, "real")
	address := "28-0000007ff0b6"
	writeSlave(t, realRoot, address, healthySlave)
	if err := os.Symlink(filepath.Join(realRoot, address), filepath.Join(root, address)); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(root)

	devices := reader.Discover()
	if len(devices) != 1 || devices[0].Address != address || devices[0].Celsius != 23.1 {
		t.Fatalf("symlinked device was not discovered: %+v", devices)
	}
	reading, err := reader.Read(Config{Type: TypeDS18B20, Pin: 18, Enabled: true})
	if err != nil || reading.Celsius != 23.1 || reading.Address != address {
		t.Fatalf("auto-discovered reading = %+v, %v", reading, err)
	}
}

func TestReaderErrors(t *testing.T) {
	root := t.TempDir()
	address := "28-0316a4b1c2d3"
	reader := NewReader(root)
	config := Config{Type: TypeDS18B20, Pin: 4, Address: address, Enabled: true}
	if _, err := reader.Read(config); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing device = %v, want ErrNotFound", err)
	}

	writeSlave(t, root, address, "70 01 4b 46 7f ff 0c 10 4d : crc=00 NO\nt=23125\n")
	if _, err := reader.Read(config); !errors.Is(err, ErrRead) {
		t.Fatalf("bad CRC = %v, want ErrRead", err)
	}
	if devices := reader.Discover(); len(devices) != 0 {
		t.Fatalf("invalid sample was discovered: %+v", devices)
	}
}

func writeSlave(t *testing.T, root, address, content string) {
	t.Helper()
	dir := filepath.Join(root, address)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "w1_slave"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
