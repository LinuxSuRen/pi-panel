//go:build !linux

package xiaomi

// 非 Linux 平台没有 BlueZ D-Bus，GATT 直连不可用。这里保留与
// gatt_linux.go 相同的 API，让服务端可以无条件引用并按错误回退 Mesh。

import (
	"context"
	"fmt"

	ble "tinygo.org/x/bluetooth"
)

// GATTClient 是非 Linux 平台上的占位类型。
type GATTClient struct{}

// OpenGATTMesh 在非 Linux 平台始终返回 ErrGATTUnsupported。
func OpenGATTMesh(_ *ble.Adapter) (*GATTClient, error) {
	return nil, fmt.Errorf("%w: 仅支持 Linux/BlueZ", ErrGATTUnsupported)
}

// SetPower 在非 Linux 平台始终返回 ErrGATTUnsupported。
func (*GATTClient) SetPower(_ context.Context, _ string, _ []byte, _, _ int, _ bool) error {
	return fmt.Errorf("%w: 仅支持 Linux/BlueZ", ErrGATTUnsupported)
}
