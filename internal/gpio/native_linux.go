//go:build linux

package gpio

import (
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/warthog618/go-gpiocdev"
)

// Native controls pins through the Linux GPIO character device.
type Native struct {
	mu    sync.Mutex
	chip  *gpiocdev.Chip
	name  string
	lines map[int]*gpiocdev.Line
}

// OpenNative opens a GPIO character device such as gpiochip0.
func OpenNative(chipName string) (Controller, error) {
	chip, err := gpiocdev.NewChip(chipName, gpiocdev.WithConsumer("pi-panel"))
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("无法打开 /dev/%s：当前用户没有 GPIO 权限，请将运行用户加入 gpio 组后重新登录", chipName)
		}
		return nil, fmt.Errorf("打开 /dev/%s: %w", chipName, err)
	}
	return &Native{
		chip:  chip,
		name:  chipName,
		lines: map[int]*gpiocdev.Line{},
	}, nil
}

// Set drives pin to level, requesting the line as an output on first use.
func (n *Native) Set(pin int, level Level) error {
	if !level.Valid() {
		return ErrInvalidLevel
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if line, ok := n.lines[pin]; ok {
		if err := line.SetValue(int(level)); err != nil {
			return fmt.Errorf("设置 GPIO%d: %w", pin, err)
		}
		return nil
	}
	line, err := n.chip.RequestLine(pin, gpiocdev.AsOutput(int(level)))
	if err != nil {
		return fmt.Errorf("申请 GPIO%d: %w", pin, err)
	}
	n.lines[pin] = line
	return nil
}

// Get reports the level of a line this controller owns.
func (n *Native) Get(pin int) (Level, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	line, ok := n.lines[pin]
	if !ok {
		return Low, false, nil
	}
	value, err := line.Value()
	if err != nil {
		return Low, true, fmt.Errorf("读取 GPIO%d: %w", pin, err)
	}
	return Level(value), true, nil
}

// Name implements Controller.
func (n *Native) Name() string { return n.name }

// Close releases all requested lines and the chip.
func (n *Native) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	var errs []error
	for pin, line := range n.lines {
		if err := line.Close(); err != nil {
			errs = append(errs, fmt.Errorf("释放 GPIO%d: %w", pin, err))
		}
		delete(n.lines, pin)
	}
	if err := n.chip.Close(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
