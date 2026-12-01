package server

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/LinuxSuRen/pi-panel/internal/system"
)

func TestSystemIncludesBoardLayout(t *testing.T) {
	env := newTestEnv(t)
	changePasswordForTasks(t, env)

	status, body := env.do(t, http.MethodGet, "/api/system", nil)
	if status != http.StatusOK {
		t.Fatalf("system = %d %s", status, body)
	}
	var info struct {
		Model       string       `json:"model"`
		Backend     string       `json:"backend"`
		Board       boardView    `json:"board"`
		Buses       system.Buses `json:"buses"`
		Audio       system.Audio `json:"audio"`
		Temperature *struct {
			Celsius float64 `json:"celsius"`
			Source  string  `json:"source"`
		} `json:"temperature"`
	}
	if err := decodeData(body, &info); err != nil {
		t.Fatal(err)
	}
	if info.Model != "Raspberry Pi 3 Model B Rev 1.2" {
		t.Fatalf("model = %q", info.Model)
	}
	if info.Board.Revision != "A02082" || !info.Board.Detected {
		t.Fatalf("revision/detected = %q/%v", info.Board.Revision, info.Board.Detected)
	}
	if info.Board.HeaderPins != 40 || len(info.Board.Pinout) != 40 {
		t.Fatalf("header = %d pins, pinout = %d", info.Board.HeaderPins, len(info.Board.Pinout))
	}
	if !bytes.Contains(body, []byte(`"name":"5V","role":"power"`)) ||
		!bytes.Contains(body, []byte(`"name":"GND","role":"ground"`)) ||
		!bytes.Contains(body, []byte(`"bcm":18,"name":"GPIO18","role":"gpio"`)) {
		t.Fatalf("pinout is missing roles: %s", body)
	}
	if info.Backend == "" {
		t.Fatal("backend is missing")
	}
	if info.Temperature == nil || info.Temperature.Celsius != 42.8 || info.Temperature.Source != "thermal_zone0" {
		t.Fatalf("temperature = %+v", info.Temperature)
	}
	if !info.Buses.I2C.Enabled || len(info.Buses.I2C.Devices) != 1 || info.Buses.I2C.Devices[0] != "i2c-1" {
		t.Fatalf("I2C bus = %+v", info.Buses.I2C)
	}
	if info.Buses.SPI.Enabled || len(info.Buses.SPI.Config) != 1 {
		t.Fatalf("SPI bus = %+v", info.Buses.SPI)
	}
	if !info.Buses.UART.Enabled || len(info.Buses.UART.Devices) != 1 {
		t.Fatalf("UART bus = %+v", info.Buses.UART)
	}
	if !info.Audio.Output.Enabled || len(info.Audio.Output.Devices) != 1 {
		t.Fatalf("audio output = %+v", info.Audio.Output)
	}
	if info.Audio.Input.Enabled || len(info.Audio.Cards) != 1 {
		t.Fatalf("audio = %+v", info.Audio)
	}
}

type boardView struct {
	Model      string `json:"model"`
	Revision   string `json:"revision"`
	Processor  string `json:"processor"`
	Memory     string `json:"memory"`
	HeaderPins int    `json:"header_pins"`
	Detected   bool   `json:"detected"`
	Pinout     []struct {
		Number   int    `json:"number"`
		BCM      int    `json:"bcm"`
		Name     string `json:"name"`
		Role     string `json:"role"`
		Function string `json:"function"`
	} `json:"pinout"`
}
