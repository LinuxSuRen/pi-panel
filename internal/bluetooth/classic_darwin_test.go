//go:build darwin && cgo

package bluetooth

import "testing"

func TestParseClassicProfiler(t *testing.T) {
	data := []byte(`{"SPBluetoothDataType":[{"controller_properties":{"controller_state":"attrib_on"},"device_connected":[{"Headphones":{"device_address":"01:02:03:04:05:06","device_minorType":"Headphones","device_batteryLevelMain":"0%","device_firmwareVersion":"1.4.12"}},{"Mouse":{"device_address":"01:02:03:04:05:07","device_minorType":"Mouse"}}],"device_not_connected":[{"Phone":{"device_address":"01:02:03:04:05:08","device_minorType":"Mobile Phone"}}]}]}`)
	records, err := parseClassicProfiler(data)
	if err != nil || len(records) != 3 {
		t.Fatalf("records = %#v, %v", records, err)
	}
	if records[0].device.Type != "headphones" || records[0].status.Battery == nil || *records[0].status.Battery != 0 || !records[0].status.Connected {
		t.Fatalf("headphones = %#v", records[0])
	}
	if records[0].device.FirmwareVersion != "1.4.12" || records[0].status.FirmwareVersion != "1.4.12" {
		t.Fatalf("headphone firmware version = device %q, status %q", records[0].device.FirmwareVersion, records[0].status.FirmwareVersion)
	}
	if records[2].device.Type != "phone" || records[2].status.Connected || records[2].status.Battery != nil {
		t.Fatalf("phone = %#v", records[2])
	}
	if _, err := parseClassicProfiler([]byte(`{"SPBluetoothDataType":[]}`)); err == nil {
		t.Fatal("missing controller accepted")
	}
	if _, err := parseClassicProfiler([]byte(`{"SPBluetoothDataType":[{"controller_properties":{"controller_state":"attrib_off"}}]}`)); err == nil {
		t.Fatal("disabled controller accepted")
	}
}
