//go:build linux

package bluetooth

func genericBLECandidate(address, name, kind string, rssi int16) (Candidate, error) {
	if name == "" {
		name = "未命名蓝牙设备"
	}
	if kind == "" {
		kind = "unknown"
	}
	device, err := classicDevice(name, address, kind)
	if err != nil {
		return Candidate{}, err
	}
	device.Transport = "ble"
	return Candidate{Device: device, RSSI: rssi}, nil
}
