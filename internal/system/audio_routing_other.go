//go:build !linux

package system

import (
	"context"
	"fmt"
)

type unavailableAudioRouter struct{}

func newAudioRouter() AudioRouter {
	return unavailableAudioRouter{}
}

func (unavailableAudioRouter) List(context.Context) (AudioRouting, error) {
	return AudioRouting{Note: "此系统暂不支持音频设备选择"}, nil
}

func (unavailableAudioRouter) SetDefault(context.Context, string, string) error {
	return fmt.Errorf("%w: 此系统暂不支持音频设备选择", ErrAudioRoutingUnavailable)
}

func (unavailableAudioRouter) SetProfile(context.Context, string, string) error {
	return fmt.Errorf("%w: 此系统暂不支持音频配置切换", ErrAudioRoutingUnavailable)
}
