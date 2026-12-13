package bluetooth

import (
	"testing"
)

// Golden frames captured with btmon on Raspberry Pi OS (BlueZ 5.82), 2026-12.
func TestParseMiBeaconCapturedFrames(t *testing.T) {
	// yutai.plug.fsov7m, adv address 98:17:1A:5C:88:9E
	frame, err := ParseMiBeacon([]byte{
		0xb0, 0x54, 0x30, 0x66, 0x00, 0x9e, 0x88, 0x5c, 0x1a, 0x17, 0x98, 0x08, 0x0e, 0x00,
	})
	if err != nil {
		t.Fatalf("parse yutai: %v", err)
	}
	if frame.ProductID != 0x6630 {
		t.Errorf("yutai product id = %#x, want 0x6630", frame.ProductID)
	}
	if frame.MAC != "98171A5C889E" {
		t.Errorf("yutai mac = %q, want 98171A5C889E", frame.MAC)
	}
	if frame.FrameCounter != 0 {
		t.Errorf("yutai counter = %d, want 0", frame.FrameCounter)
	}

	// ax01.switch.bln31, adv address 34:F0:15:E5:48:53
	frame, err = ParseMiBeacon([]byte{
		0x90, 0x54, 0x6f, 0x6c, 0x00, 0x53, 0x48, 0xe5, 0x15, 0xf0, 0x34, 0x0e, 0x00,
	})
	if err != nil {
		t.Fatalf("parse ax01: %v", err)
	}
	if frame.ProductID != 0x6c6f {
		t.Errorf("ax01 product id = %#x, want 0x6c6f", frame.ProductID)
	}
	if frame.MAC != "34F015E54853" {
		t.Errorf("ax01 mac = %q, want 34F015E54853", frame.MAC)
	}
}

func TestParseMiBeaconSensorObjects(t *testing.T) {
	// Synthetic v3 frame with MAC bit + temperature/humidity/battery objects.
	payload := []byte{
		0x00, 0x58, // frame control: version 5? keep simple — v3 style with object bit
	}
	_ = payload
	// Build a v3 frame: fc=0x5806? Use documented layout: MAC bit + object bit.
	fc := uint16(0x0806) // bit11 version 0? versions: keep 3 -> 0x3006
	fc = 0x3006 | miFlagMACPresent | miFlagObjectPresent
	data := []byte{byte(fc), byte(fc >> 8), 0x30, 0x66, 0x07,
		0x9e, 0x88, 0x5c, 0x1a, 0x17, 0x98, // MAC reversed
		// objects: temperature 23.5C = 235 = 0x00eb
		0x04, 0x02, 0xeb, 0x00,
		// humidity 55.5% = 555 = 0x022b
		0x06, 0x02, 0x2b, 0x02,
		// battery 87%
		0x0a, 0x01, 0x57,
	}
	frame, err := ParseMiBeacon(data)
	if err != nil {
		t.Fatalf("parse sensor frame: %v", err)
	}
	if frame.Version != 3 {
		t.Errorf("version = %d, want 3", frame.Version)
	}
	if frame.MAC != "98171A5C889E" {
		t.Errorf("mac = %q", frame.MAC)
	}
	readings := frame.Readings()
	if readings.TemperatureC == nil || *readings.TemperatureC != 23.5 {
		t.Errorf("temperature = %v, want 23.5", readings.TemperatureC)
	}
	if readings.HumidityPct == nil || *readings.HumidityPct != 55.5 {
		t.Errorf("humidity = %v, want 55.5", readings.HumidityPct)
	}
	if readings.BatteryPct == nil || *readings.BatteryPct != 87 {
		t.Errorf("battery = %v, want 87", readings.BatteryPct)
	}
}

func TestParseMiBeaconRejectsShortFrames(t *testing.T) {
	if _, err := ParseMiBeacon([]byte{0x95, 0xfe, 0x01}); err == nil {
		t.Fatal("expected error for short frame")
	}
}
