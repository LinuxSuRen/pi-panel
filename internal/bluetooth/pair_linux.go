//go:build linux

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

func (n *native) DiscoverClassic(ctx context.Context) ([]Candidate, error) {
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer conn.Close()
	if _, err := linuxObjects(ctx, conn); err != nil {
		return nil, err
	}
	for _, options := range [][]dbus.MatchOption{
		{dbus.WithMatchSender("org.bluez"), dbus.WithMatchInterface("org.freedesktop.DBus.ObjectManager"), dbus.WithMatchMember("InterfacesAdded")},
		{dbus.WithMatchSender("org.bluez"), dbus.WithMatchInterface("org.freedesktop.DBus.Properties"), dbus.WithMatchMember("PropertiesChanged")},
	} {
		if err := conn.AddMatchSignal(options...); err != nil {
			return nil, fmt.Errorf("订阅蓝牙发现事件: %w", err)
		}
	}
	signals := make(chan *dbus.Signal, 256)
	conn.Signal(signals)
	defer conn.RemoveSignal(signals)
	adapter := conn.Object("org.bluez", "/org/bluez/hci0")
	if err := adapter.CallWithContext(ctx, "org.bluez.Adapter1.SetDiscoveryFilter", 0, map[string]dbus.Variant{
		"Transport":     dbus.MakeVariant("auto"),
		"DuplicateData": dbus.MakeVariant(true),
	}).Err; err != nil {
		return nil, fmt.Errorf("设置蓝牙扫描参数: %w", err)
	}
	if err := adapter.CallWithContext(ctx, "org.bluez.Adapter1.StartDiscovery", 0).Err; err != nil {
		return nil, fmt.Errorf("启动蓝牙扫描: %w", err)
	}
	stop := func() error {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return adapter.CallWithContext(stopCtx, "org.bluez.Adapter1.StopDiscovery", 0).Err
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	seen := make(map[dbus.ObjectPath]bool)
scan:
	for {
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), stop())
		case <-timer.C:
			break scan
		case signal, ok := <-signals:
			if !ok {
				return nil, errors.Join(errors.New("蓝牙发现事件连接已关闭"), stop())
			}
			if signal.Name == "org.freedesktop.DBus.ObjectManager.InterfacesAdded" && len(signal.Body) > 0 {
				if path, ok := signal.Body[0].(dbus.ObjectPath); ok {
					seen[path] = true
				}
			} else if signal.Name == "org.freedesktop.DBus.Properties.PropertiesChanged" && len(signal.Body) > 0 && signal.Body[0] == "org.bluez.Device1" {
				seen[signal.Path] = true
			}
		}
	}
	objects, err := linuxObjects(ctx, conn)
	stopErr := stop()
	if err != nil || stopErr != nil {
		return nil, errors.Join(err, stopErr)
	}
	for path, interfaces := range objects {
		if _, ok := interfaces["org.bluez.Device1"]; ok && !seen[path] {
			delete(objects, path)
		}
	}
	records := linuxClassicRecords(objects, true)
	result := make([]Candidate, 0, len(records))
	for _, record := range records {
		result = append(result, Candidate{Device: record.device, Paired: record.paired})
	}
	return result, nil
}

type bluezAgent struct {
	ctx     context.Context
	device  dbus.ObjectPath
	request func(PairingPrompt) (string, error)
}

func (a *bluezAgent) ask(device dbus.ObjectPath, prompt PairingPrompt) (string, *dbus.Error) {
	if device != a.device || a.ctx.Err() != nil {
		return "", dbus.NewError("org.bluez.Error.Rejected", nil)
	}
	value, err := a.request(prompt)
	if err != nil {
		return "", dbus.NewError("org.bluez.Error.Rejected", nil)
	}
	return value, nil
}

func (a *bluezAgent) RequestPinCode(device dbus.ObjectPath) (string, *dbus.Error) {
	return a.ask(device, PairingPrompt{Kind: "pin"})
}
func (a *bluezAgent) RequestPasskey(device dbus.ObjectPath) (uint32, *dbus.Error) {
	value, err := a.ask(device, PairingPrompt{Kind: "passkey"})
	if err != nil {
		return 0, err
	}
	number, parseErr := strconv.ParseUint(value, 10, 32)
	if parseErr != nil || number > 999999 {
		return 0, dbus.NewError("org.bluez.Error.Rejected", nil)
	}
	return uint32(number), nil
}
func (a *bluezAgent) RequestConfirmation(device dbus.ObjectPath, passkey uint32) *dbus.Error {
	_, err := a.ask(device, PairingPrompt{Kind: "confirm", Passkey: fmt.Sprintf("%06d", passkey)})
	return err
}
func (a *bluezAgent) RequestAuthorization(device dbus.ObjectPath) *dbus.Error {
	_, err := a.ask(device, PairingPrompt{Kind: "authorize"})
	return err
}
func (a *bluezAgent) DisplayPinCode(device dbus.ObjectPath, pin string) *dbus.Error {
	_, err := a.ask(device, PairingPrompt{Kind: "display_pin", Passkey: pin})
	return err
}
func (a *bluezAgent) DisplayPasskey(device dbus.ObjectPath, passkey uint32, entered uint16) *dbus.Error {
	_, err := a.ask(device, PairingPrompt{Kind: "display_passkey", Passkey: fmt.Sprintf("%06d", passkey), Entered: entered})
	return err
}
func (a *bluezAgent) AuthorizeService(dbus.ObjectPath, string) *dbus.Error {
	return dbus.NewError("org.bluez.Error.Rejected", nil)
}
func (a *bluezAgent) Cancel() *dbus.Error  { return nil }
func (a *bluezAgent) Release() *dbus.Error { return nil }

func (n *native) PairClassic(ctx context.Context, device Device, request func(PairingPrompt) (string, error)) error {
	if err := Validate(device); err != nil || !strings.HasPrefix(device.ID, "classic-") {
		return errors.New("蓝牙设备标识无效")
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
	var parts []string
	for i := 0; i < len(device.MAC); i += 2 {
		parts = append(parts, device.MAC[i:i+2])
	}
	path := dbus.ObjectPath("/org/bluez/hci0/dev_" + strings.Join(parts, "_"))
	props, ok := objects[path]["org.bluez.Device1"]
	if !ok {
		return ErrNotFound
	}
	if paired, _ := props["Paired"].Value().(bool); paired {
		return nil
	}
	agentPath := dbus.ObjectPath("/org/linuxsuren/pipanel/bluetooth/agent")
	agent := &bluezAgent{ctx: ctx, device: path, request: request}
	if err := conn.Export(agent, agentPath, "org.bluez.Agent1"); err != nil {
		return fmt.Errorf("注册蓝牙配对代理: %w", err)
	}
	manager := conn.Object("org.bluez", "/org/bluez")
	if err := manager.CallWithContext(ctx, "org.bluez.AgentManager1.RegisterAgent", 0, agentPath, "KeyboardDisplay").Err; err != nil {
		return fmt.Errorf("注册蓝牙配对代理: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		manager.CallWithContext(cleanup, "org.bluez.AgentManager1.UnregisterAgent", 0, agentPath)
	}()
	target := conn.Object("org.bluez", path)
	err = target.CallWithContext(ctx, "org.bluez.Device1.Pair", 0).Err
	if ctx.Err() != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cancelErr := target.CallWithContext(cleanup, "org.bluez.Device1.CancelPairing", 0).Err
		return errors.Join(ctx.Err(), cancelErr)
	}
	if err != nil {
		return fmt.Errorf("蓝牙配对失败: %w", err)
	}
	return nil
}
