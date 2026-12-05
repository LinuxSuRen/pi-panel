//go:build linux

package bluetooth

import (
	"context"
	"fmt"
	"strings"

	"github.com/godbus/dbus/v5"
)

type classicRecord struct {
	device Device
	status ClassicStatus
	paired bool
}

func linuxClassicRecords(objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant, includeUnpaired bool) []classicRecord {
	var records []classicRecord
	for path, interfaces := range objects {
		if !strings.HasPrefix(string(path), "/org/bluez/hci0/dev_") {
			continue
		}
		props, ok := interfaces["org.bluez.Device1"]
		if !ok {
			continue
		}
		paired, _ := props["Paired"].Value().(bool)
		class, _ := props["Class"].Value().(uint32)
		name, _ := props["Name"].Value().(string)
		address, _ := props["Address"].Value().(string)
		if !includeUnpaired && !paired {
			continue
		}
		if name == "" {
			name = "未命名蓝牙设备"
		}
		kind := classicKind(class)
		device, err := classicDevice(name, address, kind)
		if err != nil {
			continue
		}
		connected, _ := props["Connected"].Value().(bool)
		status := ClassicStatus{Name: name, Connected: connected}
		if battery, ok := interfaces["org.bluez.Battery1"]; ok && connected && kind == "headphones" {
			if percentage, ok := battery["Percentage"].Value().(byte); ok && percentage <= 100 {
				value := int(percentage)
				status.Battery = &value
			}
		}
		records = append(records, classicRecord{device: device, status: status, paired: paired})
	}
	return records
}

func readClassicDevices(ctx context.Context) ([]classicRecord, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer conn.Close()
	objects, err := linuxObjects(ctx, conn)
	if err != nil {
		return nil, err
	}
	return linuxClassicRecords(objects, false), nil
}

func linuxObjects(ctx context.Context, conn *dbus.Conn) (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := conn.Object("org.bluez", "/").CallWithContext(ctx, "org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objects)
	if err != nil {
		return nil, fmt.Errorf("读取 BlueZ 设备: %w", err)
	}
	adapter, ok := objects["/org/bluez/hci0"]["org.bluez.Adapter1"]
	if !ok {
		return nil, fmt.Errorf("%w: 未找到 hci0 蓝牙适配器", ErrUnavailable)
	}
	powered, ok := adapter["Powered"].Value().(bool)
	if !ok || !powered {
		return nil, fmt.Errorf("%w: 蓝牙未开启", ErrUnavailable)
	}
	return objects, nil
}
