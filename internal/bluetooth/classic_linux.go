//go:build linux

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

var bluetoothVersions = map[uint8]string{
	0x00: "1.0b",
	0x01: "1.1",
	0x02: "1.2",
	0x03: "2.0 + EDR",
	0x04: "2.1 + EDR",
	0x05: "3.0 + HS",
	0x06: "4.0",
	0x07: "4.1",
	0x08: "4.2",
	0x09: "5.0",
	0x0a: "5.1",
	0x0b: "5.2",
	0x0c: "5.3",
	0x0d: "5.4",
	0x0e: "6.0",
}

func bluetoothVersionForHCI(hciVersion uint8) (string, bool) {
	version, ok := bluetoothVersions[hciVersion]
	return version, ok
}

func (n *native) BluetoothVersion(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	version, err := linuxHCIVersionSysfs()
	if err != nil {
		// Newer kernels do not expose hci_version in sysfs; fall back to
		// btmgmt, which works on any BlueZ with management interface.
		version, err = linuxHCIVersionBtmgmt(ctx)
	}
	if err != nil {
		return "", fmt.Errorf("%w: 读取蓝牙适配器协议版本: %v", ErrUnavailable, err)
	}
	return version, nil
}

func linuxHCIVersionSysfs() (string, error) {
	data, err := os.ReadFile("/sys/class/bluetooth/hci0/hci_version")
	if err != nil {
		return "", err
	}
	raw := strings.TrimSpace(string(data))
	value, err := strconv.ParseUint(raw, 0, 8)
	if err != nil {
		value, err = strconv.ParseUint(raw, 16, 8)
	}
	if err != nil {
		return "", fmt.Errorf("解析 %q 失败: %v", raw, err)
	}
	version, ok := bluetoothVersionForHCI(uint8(value))
	if !ok {
		return "", fmt.Errorf("未知 HCI 版本 %d", value)
	}
	return version, nil
}

var btmgmtVersionPattern = regexp.MustCompile(`\bversion\s+(\d+)\b`)

func linuxHCIVersionBtmgmt(ctx context.Context) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "btmgmt", "info")
	// btmgmt's event loop puts stdin into epoll; a /dev/null stdin fails with
	// EPERM and deadlocks the command. An empty pipe behaves like EOF on a
	// pollable fd and keeps the non-interactive path working.
	cmd.Stdin = bytes.NewReader(nil)
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	match := btmgmtVersionPattern.FindSubmatch(bytes.TrimSpace(output))
	if match == nil {
		return "", fmt.Errorf("btmgmt 输出中未找到版本信息")
	}
	value, err := strconv.ParseUint(string(match[1]), 10, 8)
	if err != nil {
		return "", err
	}
	version, ok := bluetoothVersionForHCI(uint8(value))
	if !ok {
		return "", fmt.Errorf("未知 HCI 版本 %d", value)
	}
	return version, nil
}

type classicRecord struct {
	device Device
	status ClassicStatus
	paired bool
}

func classicObjectPath(device Device) (dbus.ObjectPath, error) {
	if err := Validate(device); err != nil || !strings.HasPrefix(device.ID, "classic-") {
		return "", errors.New("蓝牙设备标识无效")
	}
	var parts []string
	for i := 0; i < len(device.MAC); i += 2 {
		parts = append(parts, device.MAC[i:i+2])
	}
	return dbus.ObjectPath("/org/bluez/hci0/dev_" + strings.Join(parts, "_")), nil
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

func (n *native) ConnectClassic(ctx context.Context, device Device) error {
	path, err := classicObjectPath(device)
	if err != nil {
		return err
	}
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer conn.Close()
	objects, err := linuxObjects(ctx, conn)
	if err != nil {
		return err
	}
	props, ok := objects[path]["org.bluez.Device1"]
	if !ok {
		return ErrNotFound
	}
	paired, _ := props["Paired"].Value().(bool)
	if !paired {
		return ErrPairRequired
	}
	connected, _ := props["Connected"].Value().(bool)
	if connected {
		return nil
	}
	if err := conn.Object("org.bluez", path).CallWithContext(ctx, "org.bluez.Device1.Connect", 0).Err; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "br-connection-profile-unavailable") {
			return fmt.Errorf("%w: %v", ErrAudioProfileUnavailable, err)
		}
		return fmt.Errorf("连接蓝牙设备: %w", err)
	}
	return nil
}

func (n *native) DisconnectClassic(ctx context.Context, device Device) error {
	path, err := classicObjectPath(device)
	if err != nil {
		return err
	}
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer conn.Close()
	objects, err := linuxObjects(ctx, conn)
	if err != nil {
		return err
	}
	props, ok := objects[path]["org.bluez.Device1"]
	if !ok {
		return ErrNotFound
	}
	connected, _ := props["Connected"].Value().(bool)
	if !connected {
		return nil
	}
	if err := conn.Object("org.bluez", path).CallWithContext(ctx, "org.bluez.Device1.Disconnect", 0).Err; err != nil {
		return fmt.Errorf("断开蓝牙设备: %w", err)
	}
	return nil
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
