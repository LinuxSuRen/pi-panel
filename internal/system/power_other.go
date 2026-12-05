//go:build !linux

package system

import (
	"context"
	"errors"
)

func Power(context.Context, string, string) error {
	return errors.New("电源操作仅支持 Linux")
}
