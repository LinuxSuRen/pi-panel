//go:build !linux

package gpio

import "errors"

// OpenNative is unavailable outside Linux.
func OpenNative(chipName string) (Controller, error) {
	return nil, errors.New("原生 GPIO 仅支持 Linux；开发调试请使用 --backend mock")
}
