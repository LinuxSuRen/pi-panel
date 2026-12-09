//go:build linux || (darwin && cgo)

package bluetooth

import "context"

func (n *native) ClassicStatus(ctx context.Context, device Device) (ClassicStatus, error) {
	records, err := readClassicDevices(ctx)
	if err != nil {
		return ClassicStatus{}, err
	}
	for _, record := range records {
		if record.device.ID == device.ID {
			return record.status, nil
		}
	}
	return ClassicStatus{}, ErrNotFound
}
