//go:build linux || (darwin && cgo)

package bluetooth

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	ble "tinygo.org/x/bluetooth"
)

// observedSnapshot is one advertisement's view of a device address.
type observedSnapshot struct {
	serial        string
	mac           string
	rssi          int16
	name          string
	kind          string
	xiaomiMac     string
	xiaomiProduct string
}

type native struct {
	gate        chan struct{}
	adapter     *ble.Adapter
	enabled     bool
	disconnects chan string
}

var (
	controllerOnce sync.Once
	controller     *native
)

func NewController() Controller {
	controllerOnce.Do(func() {
		n := &native{adapter: ble.DefaultAdapter, disconnects: make(chan string, 16), gate: make(chan struct{}, 1)}
		n.adapter.SetConnectionStateHandler(func(device ble.Device, state ble.ConnectionState) {
			if !state.Connected {
				select {
				case n.disconnects <- device.Address.String():
				default:
				}
			}
		})
		controller = n
	})
	return controller
}

func (n *native) enable() error {
	if n.enabled {
		return nil
	}
	if err := n.adapter.Enable(); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	n.enabled = true
	return nil
}

func advertisement(data []byte) (serial, mac string) {
	if len(data) == 0 || data[0] != 1 {
		return "", ""
	}
	if len(data) >= 15 {
		candidate := string(data[1:15])
		if candidate[8:10] == "FA" || candidate[8:10] == "AC" {
			serial = candidate
		}
	}
	var reverse []byte
	switch {
	case len(data) >= 25:
		reverse = data[19:25]
	case len(data) == 11 && data[10] == 0:
		reverse = data[4:10]
	}
	if reverse != nil {
		address := make([]byte, 6)
		for i := range address {
			address[i] = reverse[5-i]
		}
		mac = strings.ToUpper(hex.EncodeToString(address))
	}
	return serial, mac
}

func (n *native) Scan(ctx context.Context) ([]Candidate, error) {
	return n.scan(ctx, false, nil)
}

func (n *native) DiscoverBLE(ctx context.Context) ([]Candidate, error) {
	return n.scan(ctx, true, nil)
}

// DiscoverBLEStream reports every device as soon as its identity is observed
// and additionally returns the authoritative list at the end of the scan
// window.
func (n *native) DiscoverBLEStream(ctx context.Context, observer func(Candidate)) ([]Candidate, error) {
	return n.scan(ctx, true, observer)
}

func (n *native) scan(ctx context.Context, includeOther bool, observer func(Candidate)) ([]Candidate, error) {
	type result struct {
		devices []Candidate
		err     error
	}
	done := make(chan result, 1)
	go func() {
		select {
		case n.gate <- struct{}{}:
			defer func() { <-n.gate }()
		case <-ctx.Done():
			done <- result{err: ctx.Err()}
			return
		}
		devices, err := n.scanLocked(ctx, includeOther)
		done <- result{devices: devices, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-done:
		return result.devices, result.err
	}
}

func (n *native) scanLocked(parent context.Context, includeOther bool) ([]Candidate, error) {
	return n.scanLockedObserved(parent, includeOther, nil)
}

func (n *native) scanLockedObserved(parent context.Context, includeOther bool, observer func(Candidate)) ([]Candidate, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if err := n.enable(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	stopperDone := make(chan struct{})
	var stopErr error
	go func() {
		defer close(stopperDone)
		select {
		case <-ctx.Done():
			stopErr = n.adapter.StopScan()
		case <-stopped:
		}
	}()
	var resultsMu sync.Mutex
	results := make(map[string]observedSnapshot)
	emitted := make(map[string]string)
	notify := func(address string, current observedSnapshot) {
		if observer == nil {
			return
		}
		candidate, ok := observedCandidate(address, current)
		if !ok {
			return
		}
		signature := observedSignature(candidate)
		if emitted[address] == signature {
			return
		}
		emitted[address] = signature
		observer(candidate)
	}
	err := n.adapter.Scan(func(_ *ble.Adapter, r ble.ScanResult) {
		address := r.Address.String()
		if includeOther {
			resultsMu.Lock()
			current := results[address]
			if name := r.LocalName(); name != "" {
				current.name = name
			}
			if r.HasServiceUUID(ble.New16BitUUID(0x1812)) {
				current.kind = "peripheral"
			} else if r.HasServiceUUID(ble.New16BitUUID(0x180d)) {
				current.kind = "health"
			}
			current.rssi = r.RSSI
			results[address] = current
			resultsMu.Unlock()
			notify(address, current)
		}
		for _, data := range r.ManufacturerData() {
			if data.CompanyID == xiaomiCompanyID {
				if mac, product, ok := parseXiaomiBeacon(data.Data); ok {
					resultsMu.Lock()
					current := results[address]
					current.xiaomiMac, current.xiaomiProduct = mac, product
					current.rssi = r.RSSI
					results[address] = current
					resultsMu.Unlock()
					notify(address, current)
				}
				continue
			}
			if data.CompanyID != 0x06a8 {
				continue
			}
			serial, mac := advertisement(data.Data)
			if mac == "" {
				if address, err := net.ParseMAC(r.Address.String()); err == nil && len(address) == 6 {
					mac = strings.ToUpper(hex.EncodeToString(address))
				}
			}
			resultsMu.Lock()
			current := results[address]
			if serial != "" {
				current.serial = serial
			}
			if mac != "" {
				current.mac = mac
			}
			current.rssi = r.RSSI
			results[address] = current
			resultsMu.Unlock()
			notify(address, current)
		}
	})
	close(stopped)
	<-stopperDone
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if stopErr != nil {
		return nil, fmt.Errorf("停止蓝牙扫描失败: %w", stopErr)
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	resultsMu.Lock()
	defer resultsMu.Unlock()
	out := make([]Candidate, 0, len(results))
	for address, current := range results {
		if current.xiaomiMac != "" && includeOther {
			device := xiaomiBatteryDevice(address, current.xiaomiMac, current.xiaomiProduct)
			if Validate(device) == nil {
				out = append(out, Candidate{Device: device, RSSI: current.rssi})
				continue
			}
		}
		device := Device{ID: current.mac, Name: "美的蓝牙风扇", Address: address, Serial: current.serial, MAC: current.mac}
		if len(current.serial) == 14 && current.serial[8:10] == "AC" {
			device.Name = "美的蓝牙空调"
			device.Type = "midea_ac"
		}
		if Validate(device) == nil {
			out = append(out, Candidate{Device: device, RSSI: current.rssi})
		} else if includeOther {
			candidate, err := genericBLECandidate(address, current.name, current.kind, current.rssi)
			if err == nil {
				out = append(out, candidate)
			}
		}
	}
	return out, nil
}

type nativeWire struct {
	device      ble.Device
	write       ble.DeviceCharacteristic
	events      chan []byte
	disconnects <-chan string
	done        chan struct{}
}

func (w *nativeWire) Write(p []byte) error {
	_, err := w.write.Write(p)
	return err
}
func (w *nativeWire) Notifications() <-chan []byte { return w.events }
func (w *nativeWire) Close() error {
	close(w.done)
	if err := w.device.Disconnect(); err != nil {
		return err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case address := <-w.disconnects:
			if strings.EqualFold(address, w.device.Address.String()) {
				return nil
			}
		case <-timer.C:
			return errors.New("等待蓝牙断开超时")
		}
	}
}

func (n *native) connect(device Device) (wire, error) {
	for len(n.disconnects) > 0 {
		<-n.disconnects
	}
	var address ble.Address
	address.Set(device.Address)
	conn, err := n.adapter.Connect(address, ble.ConnectionParams{})
	if err != nil {
		return nil, fmt.Errorf("连接美的设备失败: %w", err)
	}
	if !strings.EqualFold(conn.Address.String(), address.String()) {
		return nil, errors.New("蓝牙连接失败，设备已断开")
	}
	result := &nativeWire{device: conn, events: make(chan []byte, 128), disconnects: n.disconnects, done: make(chan struct{})}
	closeOnError := func(err error) (wire, error) {
		if closeErr := result.Close(); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	services, err := conn.DiscoverServices(nil)
	if err != nil {
		return closeOnError(err)
	}
	var foundWrite, foundNotify bool
	for _, service := range services {
		if !strings.HasPrefix(strings.ToLower(service.UUID().String()), "0000ffa0-") {
			continue
		}
		chars, err := service.DiscoverCharacteristics(nil)
		if err != nil {
			return closeOnError(err)
		}
		for _, ch := range chars {
			switch {
			case strings.HasPrefix(strings.ToLower(ch.UUID().String()), "0000ffa1-"):
				result.write, foundWrite = ch, true
			case strings.HasPrefix(strings.ToLower(ch.UUID().String()), "0000ffa2-"):
				if err := ch.EnableNotifications(func(p []byte) {
					select {
					case result.events <- append([]byte(nil), p...):
					case <-result.done:
					}
				}); err != nil {
					return closeOnError(err)
				}
				foundNotify = true
			}
		}
	}
	if !foundWrite || !foundNotify {
		return closeOnError(fmt.Errorf("%w: 未找到控制服务", ErrUnsupported))
	}
	return result, nil
}

func (n *native) connectMidea(ctx context.Context, d Device, kind byte) (wire, *fanSession, error) {
	if err := Validate(d); err != nil {
		return nil, nil, err
	}
	if err := n.enable(); err != nil {
		return nil, nil, err
	}
	mac, err := hex.DecodeString(d.MAC)
	if err != nil {
		return nil, nil, err
	}
	conn, err := n.connect(d)
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return nil, nil, err
		}
		candidates, scanErr := n.scanLocked(ctx, false)
		if scanErr != nil {
			return nil, nil, errors.Join(err, scanErr)
		}
		found := false
		for _, candidate := range candidates {
			if candidate.MAC == d.MAC && candidate.Serial == d.Serial {
				d.Address = candidate.Address
				found = true
				break
			}
		}
		if !found {
			return nil, nil, fmt.Errorf("%w: %v", ErrNotFound, err)
		}
		conn, err = n.connect(d)
		if err != nil {
			return nil, nil, err
		}
	}
	identity := append([]byte{kind}, []byte(d.Serial[:8])...)
	identity = append(identity, mac...)
	session, err := newFanSession(conn, identity)
	if err == nil {
		err = session.handshake(ctx)
	}
	if err != nil {
		return nil, nil, errors.Join(err, conn.Close())
	}
	return conn, session, nil
}

func (n *native) operate(ctx context.Context, d Device, desired *bool) (reading FanReading, resultErr error) {
	if d.Type != "" {
		return FanReading{}, ErrUnsupported
	}
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return FanReading{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return FanReading{}, err
	}
	wire, session, err := n.connectMidea(ctx, d, 0xfa)
	if err != nil {
		return FanReading{}, err
	}
	defer func() {
		if err := wire.Close(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	status, err := session.query(ctx)
	if err != nil {
		return FanReading{}, err
	}
	if status.Error != 0 {
		return FanReading{}, fmt.Errorf("风扇报告错误 %d", status.Error)
	}
	if status.Subtype != 2 && status.Subtype != 5 {
		return FanReading{}, fmt.Errorf("%w: 协议类型 %d", ErrUnsupported, status.Subtype)
	}
	if desired == nil || status.Power == *desired {
		return FanReading{Power: status.Power, Speed: int(status.Speed)}, nil
	}
	status, err = session.setPower(ctx, status.Subtype, *desired)
	if err != nil {
		return FanReading{}, err
	}
	if status.Error != 0 || status.Power != *desired {
		return FanReading{}, errors.New("风扇没有确认所请求的开关状态")
	}
	return FanReading{Power: status.Power, Speed: int(status.Speed)}, nil
}

func (n *native) Status(ctx context.Context, d Device) (bool, error) {
	status, err := n.runOperation(ctx, d, nil)
	return status.Power, err
}

// ReadBeaconPresence reports whether the Xiaomi battery beacon is still
// advertising nearby. The beacon cannot be connected to, so a passive
// scan is the only way to observe it.
func (n *native) ReadBeaconPresence(ctx context.Context, d Device) (bool, error) {
	if d.Type != xiaomiBatteryType {
		return false, ErrUnsupported
	}
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	candidates, err := n.scanLocked(ctx, true)
	if err != nil {
		return false, err
	}
	for _, candidate := range candidates {
		if candidate.ID == d.ID {
			return true, nil
		}
	}
	return false, nil
}

func (n *native) ReadFan(ctx context.Context, d Device) (FanReading, error) {
	return n.runOperation(ctx, d, nil)
}

func (n *native) acOperation(ctx context.Context, d Device, desired *bool) (power bool, resultErr error) {
	if d.Type != "midea_ac" {
		return false, ErrUnsupported
	}
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	conn, session, err := n.connectMidea(ctx, d, 0xac)
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, conn.Close()) }()
	status, err := session.acRequest(ctx, acQuery())
	if err != nil {
		return false, err
	}
	if desired == nil || status.power == *desired {
		return status.power, nil
	}
	control, err := acPowerFrame(status, *desired)
	if err != nil {
		return false, err
	}
	status, err = session.acRequest(ctx, control)
	if err != nil {
		return false, err
	}
	if status.power != *desired {
		status, err = session.acRequest(ctx, acQuery())
		if err != nil {
			return false, err
		}
	}
	if status.power != *desired {
		return false, errors.New("空调没有确认所请求的开关状态")
	}
	return status.power, nil
}

func (n *native) runACOperation(ctx context.Context, d Device, desired *bool) (bool, error) {
	type result struct {
		power bool
		err   error
	}
	done := make(chan result, 1)
	go func() {
		power, err := n.acOperation(ctx, d, desired)
		done <- result{power, err}
	}()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case value := <-done:
		return value.power, value.err
	}
}

func (n *native) AirConditionerStatus(ctx context.Context, d Device) (bool, error) {
	return n.runACOperation(ctx, d, nil)
}

func (n *native) SetAirConditionerPower(ctx context.Context, d Device, on bool) (bool, error) {
	return n.runACOperation(ctx, d, &on)
}

func (n *native) VerifyMidea(ctx context.Context, d Device) (resultErr error) {
	if d.Type != "midea_ac" {
		return ErrUnsupported
	}
	if err := Validate(d); err != nil {
		return err
	}
	select {
	case n.gate <- struct{}{}:
		defer func() { <-n.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := n.enable(); err != nil {
		return err
	}
	mac, err := hex.DecodeString(d.MAC)
	if err != nil {
		return err
	}
	wire, err := n.connect(d)
	if err != nil {
		return err
	}
	defer func() {
		resultErr = errors.Join(resultErr, wire.Close())
	}()
	identity := append([]byte{0xac}, []byte(d.Serial[:8])...)
	identity = append(identity, mac...)
	session, err := newFanSession(wire, identity)
	if err != nil {
		return err
	}
	return session.handshake(ctx)
}

func (n *native) SetPower(ctx context.Context, d Device, on bool) (bool, error) {
	status, err := n.runOperation(ctx, d, &on)
	return status.Power, err
}

func (n *native) runOperation(ctx context.Context, d Device, desired *bool) (FanReading, error) {
	type result struct {
		reading FanReading
		err     error
	}
	done := make(chan result, 1)
	go func() {
		reading, err := n.operate(ctx, d, desired)
		done <- result{reading: reading, err: err}
	}()
	select {
	case <-ctx.Done():
		return FanReading{}, ctx.Err()
	case result := <-done:
		return result.reading, result.err
	}
}

// observedCandidate builds the preliminary view of a device that is currently
// being observed mid-scan, so streaming consumers can render it immediately.
func observedCandidate(address string, current observedSnapshot) (Candidate, bool) {
	if current.xiaomiMac != "" {
		device := xiaomiBatteryDevice(address, current.xiaomiMac, current.xiaomiProduct)
		if Validate(device) == nil {
			return Candidate{Device: device, RSSI: current.rssi}, true
		}
		return Candidate{}, false
	}
	if current.serial != "" {
		device := Device{ID: current.mac, Name: "美的蓝牙风扇", Address: address, Serial: current.serial, MAC: current.mac}
		if len(current.serial) == 14 && current.serial[8:10] == "AC" {
			device.Name = "美的蓝牙空调"
			device.Type = "midea_ac"
		}
		if Validate(device) == nil {
			return Candidate{Device: device, RSSI: current.rssi}, true
		}
		return Candidate{}, false
	}
	if address == "" {
		return Candidate{}, false
	}
	candidate, err := genericBLECandidate(address, current.name, current.kind, current.rssi)
	if err != nil {
		return Candidate{}, false
	}
	return candidate, true
}

// observedSignature identifies a meaningful change of a streamed candidate;
// the RSSI is bucketed so that minor fluctuations do not re-emit the device.
func observedSignature(candidate Candidate) string {
	bucket := int64(candidate.RSSI/10) * 10
	return fmt.Sprintf("%s|%s|%s|%s|%s|%t|%d",
		candidate.ID, candidate.Name, candidate.Serial, candidate.MAC, candidate.Type, candidate.Unsupported, bucket)
}
