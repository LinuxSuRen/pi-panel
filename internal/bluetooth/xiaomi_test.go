package bluetooth

import "testing"

// The payload below was captured from a real Xiaomi battery beacon
// (manufacturer ID 0x038F) advertising nearby.
func TestParseXiaomiBeacon(t *testing.T) {
	mac, product, ok := parseXiaomiBeacon([]byte{0x0a, 0x10, 0x1c, 0x00, 0x00, 0xfc, 0xa2, 0x1c, 0x35, 0x3a, 0xc4, 0xec})
	if !ok || mac != "C43A351CA2FC" || product != "001C" {
		t.Fatalf("parse = %q %q %v", mac, product, ok)
	}

	if _, _, ok := parseXiaomiBeacon([]byte{0x0a, 0x10, 0x1c, 0x00, 0x00, 0xfc, 0xa2, 0x1c, 0x35, 0x3a, 0xc4}); ok {
		t.Fatal("short payload accepted")
	}
	if _, _, ok := parseXiaomiBeacon([]byte{0x0a, 0x11, 0x1c, 0x00, 0x00, 0xfc, 0xa2, 0x1c, 0x35, 0x3a, 0xc4, 0xec}); ok {
		t.Fatal("unknown frame control accepted")
	}
}

func TestXiaomiBatteryDeviceIdentity(t *testing.T) {
	device := xiaomiBatteryDevice("06e6d9cf-d9a2-5487-5b5c-9f461fd7c36d", "C43A351CA2FC", "001C")
	if device.ID != "xiaomi-C43A351CA2FC" || device.Name != "小米电池" || device.Type != "xiaomi_battery" || device.Transport != "ble" {
		t.Fatalf("device = %+v", device)
	}
	if err := Validate(device); err != nil {
		t.Fatalf("validate = %v", err)
	}

	device.ID = "xiaomi-C43A351CA2FD"
	if err := Validate(device); err == nil {
		t.Fatal("mismatched id accepted")
	}
	device.ID = "xiaomi-C43A351CA2FC"
	device.MAC = "c43a351ca2fc"
	if err := Validate(device); err == nil {
		t.Fatal("lowercase mac accepted")
	}
	device.MAC = "C43A351CA2FC"
	device.Serial = "001c"
	if err := Validate(device); err == nil {
		t.Fatal("lowercase serial accepted")
	}
}
