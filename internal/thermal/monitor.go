// Package thermal watches the SoC temperature and protects the host from
// overheating by shutting it down after sustained high readings.
package thermal

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/settings"
	"github.com/LinuxSuRen/pi-panel/internal/system"
)

const shutdownTimeout = 20 * time.Second

// Store is the part of the persistent store required by the monitor.
type Store interface {
	Settings() settings.Settings
	MarkThermalTriggered(at time.Time, celsius float64, actionErr error) error
}

// ReadTemperature returns the current SoC temperature, or nil when no sensor
// is available.
type ReadTemperature func() *system.Temperature

// Shutdown powers off the host. The callback is injectable for tests.
type Shutdown func(ctx context.Context, celsius float64) error

// Config wires a Monitor to its dependencies.
type Config struct {
	Store           Store
	ReadTemperature ReadTemperature
	Shutdown        Shutdown
	Now             func() time.Time
	Interval        time.Duration
}

// Status is the live state of the monitor.
type Status struct {
	LastCheckAt *time.Time `json:"last_check_at,omitempty"`
	Celsius     *float64   `json:"celsius,omitempty"`
	Streak      int        `json:"streak"`
	Triggered   bool       `json:"triggered"`
	Attempts    int        `json:"attempts"`
}

// Monitor periodically evaluates the configured thermal protection settings.
type Monitor struct {
	store           Store
	readTemperature ReadTemperature
	shutdown        Shutdown
	now             func() time.Time
	interval        time.Duration
	ctx             context.Context
	cancel          context.CancelFunc
	done            chan struct{}

	mu          sync.RWMutex
	lastCheckAt *time.Time
	celsius     *float64
	streak      int
	triggered   bool
	attempts    int
	lastAttempt time.Time
}

// Start validates cfg and launches the monitor goroutine.
func Start(ctx context.Context, cfg Config) (*Monitor, error) {
	if cfg.Store == nil {
		return nil, errors.New("thermal monitor requires a store")
	}
	if cfg.ReadTemperature == nil {
		return nil, errors.New("thermal monitor requires a temperature reader")
	}
	if cfg.Shutdown == nil {
		return nil, errors.New("thermal monitor requires a shutdown callback")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Interval <= 0 {
		cfg.Interval = time.Second
	}
	runCtx, cancel := context.WithCancel(ctx)
	m := &Monitor{
		store:           cfg.Store,
		readTemperature: cfg.ReadTemperature,
		shutdown:        cfg.Shutdown,
		now:             cfg.Now,
		interval:        cfg.Interval,
		ctx:             runCtx,
		cancel:          cancel,
		done:            make(chan struct{}),
	}
	go m.loop()
	return m, nil
}

// Stop waits for the monitor goroutine to exit.
func (m *Monitor) Stop() {
	m.cancel()
	<-m.done
}

// Status returns a snapshot of the live monitor state.
func (m *Monitor) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	status := Status{
		Streak:    m.streak,
		Triggered: m.triggered,
		Attempts:  m.attempts,
	}
	if m.lastCheckAt != nil {
		lastCheckAt := *m.lastCheckAt
		status.LastCheckAt = &lastCheckAt
	}
	if m.celsius != nil {
		celsius := *m.celsius
		status.Celsius = &celsius
	}
	return status
}

func (m *Monitor) loop() {
	defer close(m.done)
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case now := <-ticker.C:
			interval := m.store.Settings().Thermal.SampleSeconds
			if interval < 1 {
				interval = settings.DefaultSampleSeconds
			}
			if now.Sub(m.lastCheckedAt()) < time.Duration(interval)*time.Second {
				continue
			}
			m.checkAt(now)
		}
	}
}

func (m *Monitor) lastCheckedAt() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.lastCheckAt == nil {
		return time.Time{}
	}
	return *m.lastCheckAt
}

func (m *Monitor) checkAt(now time.Time) {
	config := m.store.Settings().Thermal
	if !config.Enabled {
		m.reset(now, nil)
		return
	}
	temperature := m.readTemperature()
	if temperature == nil || temperature.Celsius <= 0 {
		m.reset(now, nil)
		return
	}
	celsius := temperature.Celsius

	m.mu.Lock()
	checkedAt := now
	m.lastCheckAt = &checkedAt
	m.celsius = &celsius
	if m.triggered && celsius <= config.ResumeCelsius {
		m.triggered = false
		m.streak = 0
		m.lastAttempt = time.Time{}
	}
	if celsius < config.ShutdownCelsius {
		m.streak = 0
		m.mu.Unlock()
		return
	}
	if m.triggered {
		cooldown := time.Duration(config.CooldownMinutes) * time.Minute
		if cooldown > 0 && !m.lastAttempt.IsZero() && now.Sub(m.lastAttempt) < cooldown {
			m.mu.Unlock()
			return
		}
	}
	m.streak++
	if m.streak < config.SustainedReadings {
		m.mu.Unlock()
		return
	}
	m.triggered = true
	m.lastAttempt = now
	m.attempts++
	m.streak = 0
	m.mu.Unlock()

	m.runShutdown(now, celsius)
}

func (m *Monitor) reset(now time.Time, celsius *float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	checkedAt := now
	m.lastCheckAt = &checkedAt
	m.celsius = celsius
	m.streak = 0
}

func (m *Monitor) runShutdown(at time.Time, celsius float64) {
	if err := m.ctx.Err(); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, shutdownTimeout)
	defer cancel()
	err := m.shutdown(ctx, celsius)
	if err != nil {
		slog.Error("高温保护关机失败", "temperature", celsius, "error", err)
	}
	if err := m.store.MarkThermalTriggered(at, celsius, err); err != nil {
		slog.Error("记录高温保护结果失败", "error", err)
	}
}
