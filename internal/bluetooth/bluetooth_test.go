package bluetooth

import "testing"

func TestValidateBluetoothDeviceTypes(t *testing.T) {
	tests := []struct {
		device Device
		valid  bool
	}{
		{Device{ID: "010203040506", Name: "空调", Address: "peripheral-id", MAC: "010203040506", Serial: "12345678AC0001", Type: "midea_ac"}, true},
		{Device{ID: "010203040506", Name: "空调", Address: "peripheral-id", MAC: "010203040506", Serial: "12345678FA0001", Type: "midea_ac"}, false},
		{Device{ID: "classic-010203040506", Name: "device\nname", Address: "010203040506", MAC: "010203040506", Type: "unknown"}, false},
		{Device{ID: "classic-010203040506", Name: "传感器", Address: "010203040506", MAC: "010203040506", Type: "health"}, true},
	}
	for _, test := range tests {
		if err := Validate(test.device); (err == nil) != test.valid {
			t.Errorf("Validate(%q, %q) = %v, valid %v", test.device.Name, test.device.Type, err, test.valid)
		}
	}
}

func TestClassicKind(t *testing.T) {
	for class, want := range map[uint32]string{
		0x020c: "phone", 0x0418: "headphones", 0x0500: "peripheral", 0: "unknown",
	} {
		if got := classicKind(class); got != want {
			t.Errorf("classicKind(%#x) = %q, want %q", class, got, want)
		}
	}
}
