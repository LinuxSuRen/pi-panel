package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type busFixture struct {
	root    string
	dev     string
	sys     string
	config  string
	cmdline string
}

func newBusFixture(t *testing.T) busFixture {
	t.Helper()
	root := t.TempDir()
	f := busFixture{
		root:    root,
		dev:     filepath.Join(root, "dev"),
		sys:     filepath.Join(root, "sys"),
		config:  filepath.Join(root, "boot/firmware/config.txt"),
		cmdline: filepath.Join(root, "boot/firmware/cmdline.txt"),
	}
	for _, dir := range []string{f.dev, filepath.Dir(f.config)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f busFixture) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f busFixture) paths() busPaths {
	return busPaths{dev: f.dev, sys: f.sys, config: f.config, cmdline: f.cmdline}
}

func TestReadBusesEnabled(t *testing.T) {
	f := newBusFixture(t)
	f.write(t, filepath.Join(f.dev, "i2c-1"), "")
	f.write(t, filepath.Join(f.dev, "spidev0.0"), "")
	f.write(t, filepath.Join(f.dev, "ttyAMA0"), "")
	if err := os.Symlink("ttyAMA0", filepath.Join(f.dev, "serial0")); err != nil {
		t.Fatal(err)
	}
	f.write(t, f.config, strings.Join([]string{
		"#dtparam=i2c_arm=on",
		"dtparam=spi=on",
		"dtoverlay=nospi10",
		"enable_uart=1",
	}, "\n"))
	f.write(t, f.cmdline, "console=serial0,115200 console=tty1 rootwait")

	buses := readBuses(f.paths())
	if !buses.I2C.Enabled || len(buses.I2C.Devices) != 1 || buses.I2C.Devices[0] != "i2c-1" {
		t.Fatalf("I2C = %+v", buses.I2C)
	}
	if buses.I2C.Configured || buses.I2C.Note != "" {
		t.Fatalf("commented I2C config should be ignored: %+v", buses.I2C)
	}
	if !buses.SPI.Enabled || !buses.SPI.Configured || !strings.Contains(buses.SPI.Note, "nospi") {
		t.Fatalf("SPI = %+v", buses.SPI)
	}
	if !buses.UART.Enabled || !buses.UART.Configured || !strings.Contains(buses.UART.Note, "console") {
		t.Fatalf("UART = %+v", buses.UART)
	}
	foundSerial := false
	for _, device := range buses.UART.Devices {
		if device == "serial0 → ttyAMA0" {
			foundSerial = true
		}
	}
	if !foundSerial {
		t.Fatalf("serial0 target missing: %+v", buses.UART.Devices)
	}
}

func TestReadBusesPendingAndKernelOnly(t *testing.T) {
	f := newBusFixture(t)
	f.write(t, f.config, "dtparam=i2c_arm=on\ndtparam=spi=on\n")

	buses := readBuses(f.paths())
	if buses.I2C.Enabled || !buses.I2C.Configured || !strings.Contains(buses.I2C.Note, "重启") {
		t.Fatalf("pending I2C = %+v", buses.I2C)
	}
	if buses.SPI.Enabled || !buses.SPI.Configured || !strings.Contains(buses.SPI.Note, "重启") {
		t.Fatalf("pending SPI = %+v", buses.SPI)
	}

	if err := os.MkdirAll(filepath.Join(f.sys, "bus/i2c/devices"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, f.config, "dtparam=audio=on\n")
	buses = readBuses(f.paths())
	if buses.I2C.Enabled || buses.I2C.Configured || !strings.Contains(buses.I2C.Note, "i2c-dev") {
		t.Fatalf("kernel-only I2C = %+v", buses.I2C)
	}
}
