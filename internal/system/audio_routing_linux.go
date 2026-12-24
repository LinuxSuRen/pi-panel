//go:build linux

package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type pactlAudioRouter struct{}

func newAudioRouter() AudioRouter {
	return pactlAudioRouter{}
}

func (pactlAudioRouter) List(ctx context.Context) (AudioRouting, error) {
	if _, err := exec.LookPath("pactl"); err != nil {
		return AudioRouting{Note: "未安装 pactl；请先安装并运行 PipeWire/PulseAudio 兼容音频服务"}, nil
	}
	sinks, err := runPactl(ctx, "list", "short", "sinks")
	if err != nil {
		return audioRoutingFailure(ctx, err)
	}
	sources, err := runPactl(ctx, "list", "short", "sources")
	if err != nil {
		return audioRoutingFailure(ctx, err)
	}
	routing := AudioRouting{
		Available: true,
		Backend:   "PulseAudio 兼容接口",
		Outputs:   parsePactlDevices(string(sinks), false),
		Inputs:    parsePactlDevices(string(sources), true),
	}
	sinkDetails, err := runPactl(ctx, "list", "sinks")
	if err != nil {
		return audioRoutingFailure(ctx, err)
	}
	sourceDetails, err := runPactl(ctx, "list", "sources")
	if err != nil {
		return audioRoutingFailure(ctx, err)
	}
	cards, err := runPactl(ctx, "list", "cards")
	if err != nil {
		return audioRoutingFailure(ctx, err)
	}
	routing.Outputs = addPactlDescriptions(routing.Outputs, string(sinkDetails))
	routing.Inputs = addPactlDescriptions(routing.Inputs, string(sourceDetails))
	routing.Cards = parsePactlCards(string(cards))
	if len(routing.Outputs) > 0 {
		defaultOutput, err := runPactl(ctx, "get-default-sink")
		if err != nil {
			return AudioRouting{}, fmt.Errorf("读取默认音频输出: %w", err)
		}
		routing.DefaultOutput = strings.TrimSpace(string(defaultOutput))
	}
	if len(routing.Inputs) > 0 {
		defaultInput, err := runPactl(ctx, "get-default-source")
		if err != nil {
			return AudioRouting{}, fmt.Errorf("读取默认音频输入: %w", err)
		}
		routing.DefaultInput = strings.TrimSpace(string(defaultInput))
	}
	if len(routing.Outputs) == 0 && len(routing.Inputs) == 0 {
		routing.Note = "音频服务已连接，但尚未发现可用的输入或输出设备"
	}
	return routing, nil
}

func (pactlAudioRouter) SetDefault(ctx context.Context, direction, name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrAudioDeviceNotFound
	}
	routing, err := (pactlAudioRouter{}).List(ctx)
	if err != nil {
		return err
	}
	if !routing.Available {
		return fmt.Errorf("%w: %s", ErrAudioRoutingUnavailable, routing.Note)
	}
	var devices []AudioDevice
	var command string
	switch direction {
	case "output":
		devices, command = routing.Outputs, "set-default-sink"
	case "input":
		devices, command = routing.Inputs, "set-default-source"
	default:
		return ErrAudioDirectionInvalid
	}
	if !audioDeviceExists(devices, name) {
		return ErrAudioDeviceNotFound
	}
	if _, err := runPactl(ctx, command, name); err != nil {
		return fmt.Errorf("设置默认音频设备失败: %w", err)
	}
	return nil
}

func (pactlAudioRouter) SetProfile(ctx context.Context, cardName, profileName string) error {
	if cardName == "" || profileName == "" {
		return ErrAudioProfileNotFound
	}
	routing, err := (pactlAudioRouter{}).List(ctx)
	if err != nil {
		return err
	}
	if !routing.Available {
		return fmt.Errorf("%w: %s", ErrAudioRoutingUnavailable, routing.Note)
	}
	cardExists := false
	for _, card := range routing.Cards {
		if card.Name == cardName {
			cardExists = true
			break
		}
	}
	if !cardExists {
		return ErrAudioCardNotFound
	}
	if !audioProfileExists(routing.Cards, cardName, profileName) {
		return ErrAudioProfileNotFound
	}
	if _, err := runPactl(ctx, "set-card-profile", cardName, profileName); err != nil {
		return fmt.Errorf("切换蓝牙音频配置失败: %w", err)
	}
	return nil
}

func unavailableAudioRouting(err error) AudioRouting {
	return AudioRouting{
		Note: fmt.Sprintf("无法访问 PipeWire/PulseAudio 音频服务：%v", err),
	}
}

func audioRoutingFailure(ctx context.Context, err error) (AudioRouting, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		return AudioRouting{}, err
	}
	return unavailableAudioRouting(err), nil
}

func runPactl(ctx context.Context, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "pactl", args...)
	cmd.Env = pactlEnvironment()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		if runCtx.Err() != nil {
			return nil, runCtx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return nil, fmt.Errorf("pactl %s: %w: %s", strings.Join(args, " "), err, detail)
		}
		return nil, fmt.Errorf("pactl %s: %w", strings.Join(args, " "), err)
	}
	return output, nil
}

func pactlEnvironment() []string {
	env := os.Environ()
	if os.Getenv("XDG_RUNTIME_DIR") != "" || os.Getenv("PULSE_SERVER") != "" {
		return env
	}
	runtimeDir := "/run/user/" + strconv.Itoa(os.Getuid())
	socket := runtimeDir + "/pulse/native"
	if info, err := os.Stat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
		env = append(env, "XDG_RUNTIME_DIR="+runtimeDir, "PULSE_SERVER=unix:"+socket)
	}
	return env
}
