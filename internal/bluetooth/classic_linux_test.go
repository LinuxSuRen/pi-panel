//go:build linux

package bluetooth

import (
	"bytes"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestBluetoothVersions(t *testing.T) {
	tests := map[uint8]string{
		0x00: "1.0b",
		0x04: "2.1 + EDR",
		0x06: "4.0",
		0x09: "5.0",
		0x0c: "5.3",
		0x0e: "6.0",
	}
	for hci, expected := range tests {
		if got, ok := bluetoothVersionForHCI(hci); !ok || got != expected {
			t.Errorf("HCI version %#x = %q, want %q", hci, got, expected)
		}
	}
	if _, ok := bluetoothVersionForHCI(0xff); ok {
		t.Fatal("unknown HCI version was mapped")
	}
}

func TestLinuxClassicRecords(t *testing.T) {
	objects := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		"/org/bluez/hci0/dev_01_02_03_04_05_06": {
			"org.bluez.Device1": {
				"Paired": dbus.MakeVariant(true), "Class": dbus.MakeVariant(uint32(0x0418)),
				"Name": dbus.MakeVariant("Headphones"), "Address": dbus.MakeVariant("01:02:03:04:05:06"),
				"Connected": dbus.MakeVariant(true),
			},
			"org.bluez.Battery1": {"Percentage": dbus.MakeVariant(byte(35))},
		},
		"/org/bluez/hci0/dev_01_02_03_04_05_07": {
			"org.bluez.Device1": {
				"Paired": dbus.MakeVariant(false), "Class": dbus.MakeVariant(uint32(0x0200)),
				"Name": dbus.MakeVariant("Phone"), "Address": dbus.MakeVariant("01:02:03:04:05:07"),
			},
		},
	}
	records := linuxClassicRecords(objects, false)
	if len(records) != 1 || records[0].device.Type != "headphones" || records[0].status.Battery == nil || *records[0].status.Battery != 35 {
		t.Fatalf("records = %#v", records)
	}
	if records := linuxClassicRecords(objects, true); len(records) != 2 {
		t.Fatalf("including unpaired: %#v", records)
	}
}

func TestClassicObjectPath(t *testing.T) {
	device := Device{ID: "classic-010203040506", Name: "Headphones", Address: "010203040506", MAC: "010203040506", Type: "headphones"}
	got, err := classicObjectPath(device)
	if err != nil {
		t.Fatal(err)
	}
	if want := dbus.ObjectPath("/org/bluez/hci0/dev_01_02_03_04_05_06"); got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	device.ID = "not-a-classic-device"
	if _, err := classicObjectPath(device); err == nil {
		t.Fatal("invalid classic device ID was accepted")
	}
}

func TestBtmgmtVersionPattern(t *testing.T) {
	sample := []byte("Index list with 1 item\nhci0:\tPrimary controller\n\taddr F4:4E:FC:2D:F2:AC version 12 manufacturer 992 class 0x400000\n")
	match := btmgmtVersionPattern.FindSubmatch(bytes.TrimSpace(sample))
	if match == nil {
		t.Fatal("version not found in btmgmt output")
	}
	version, ok := bluetoothVersionForHCI(12)
	if string(match[1]) != "12" || !ok || version != "5.3" {
		t.Fatalf("btmgmt parse = %q %q %v", match[1], version, ok)
	}
}
