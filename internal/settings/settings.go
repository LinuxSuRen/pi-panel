// Package settings contains persistent, user-editable system settings.
// New system settings should be added as additional sections of Settings so
// the store and API can reuse the same patterns.
package settings

import (
	"errors"
	"fmt"
	"math"
	"time"
)

const (
	// DefaultShutdownCelsius is the SoC temperature that triggers protection.
	DefaultShutdownCelsius = 85.0
	// DefaultResumeCelsius is the temperature that clears a triggered state.
	DefaultResumeCelsius = 75.0
	// DefaultSampleSeconds is the interval between temperature checks.
	DefaultSampleSeconds = 10
	// DefaultSustainedReadings is the number of consecutive hot readings
	// required before shutting down.
	DefaultSustainedReadings = 3
	// DefaultCooldownMinutes delays a retry if the shutdown command fails.
	DefaultCooldownMinutes = 10
)

// ErrInvalid means a settings update failed validation.
var ErrInvalid = errors.New("系统设置参数无效")

// Settings is the root document for system settings.
type Settings struct {
	Thermal ThermalProtection `json:"thermal"`
	MCP     MCP               `json:"mcp"`
	Voice   Voice             `json:"voice"`
}

// Voice controls how voice-originated (MCP) operations are confirmed.
type Voice struct {
	// ConfirmSamePerson requires a second confirmation from the same MCP
	// client before a voice-triggered operation is executed. Defaults to false.
	ConfirmSamePerson bool `json:"confirm_same_person"`
}

// MCP controls whether the MCP endpoint accepts requests.
type MCP struct {
	Enabled bool `json:"enabled"`
}

// ThermalProtection configures the high-temperature shutdown protection.
type ThermalProtection struct {
	Enabled              bool       `json:"enabled"`
	ShutdownCelsius      float64    `json:"shutdown_celsius"`
	ResumeCelsius        float64    `json:"resume_celsius"`
	SampleSeconds        int        `json:"sample_seconds"`
	SustainedReadings    int        `json:"sustained_readings"`
	CooldownMinutes      int        `json:"cooldown_minutes"`
	LastTriggeredAt      *time.Time `json:"last_triggered_at,omitempty"`
	LastTriggeredCelsius float64    `json:"last_triggered_celsius,omitempty"`
	LastError            string     `json:"last_error,omitempty"`
}

// ThermalUpdate contains only the user-editable thermal fields. Pointer
// fields make partial updates possible without zeroing omitted values.
type ThermalUpdate struct {
	Enabled           *bool    `json:"enabled,omitempty"`
	ShutdownCelsius   *float64 `json:"shutdown_celsius,omitempty"`
	ResumeCelsius     *float64 `json:"resume_celsius,omitempty"`
	SampleSeconds     *int     `json:"sample_seconds,omitempty"`
	SustainedReadings *int     `json:"sustained_readings,omitempty"`
	CooldownMinutes   *int     `json:"cooldown_minutes,omitempty"`
}

// Default returns settings initialized with safe defaults.
func Default() Settings {
	return Settings{Thermal: DefaultThermalProtection(), MCP: MCP{Enabled: true}, Voice: Voice{}}
}

// DefaultThermalProtection returns the built-in protection configuration.
func DefaultThermalProtection() ThermalProtection {
	return ThermalProtection{
		Enabled:           true,
		ShutdownCelsius:   DefaultShutdownCelsius,
		ResumeCelsius:     DefaultResumeCelsius,
		SampleSeconds:     DefaultSampleSeconds,
		SustainedReadings: DefaultSustainedReadings,
		CooldownMinutes:   DefaultCooldownMinutes,
	}
}

// Clone returns a copy that does not share timestamp pointers.
func (s Settings) Clone() Settings {
	out := s
	if s.Thermal.LastTriggeredAt != nil {
		triggeredAt := *s.Thermal.LastTriggeredAt
		out.Thermal.LastTriggeredAt = &triggeredAt
	}
	return out
}

// IsZero reports whether the section was absent from an older data file.
func (t ThermalProtection) IsZero() bool {
	return !t.Enabled && t.ShutdownCelsius == 0 && t.ResumeCelsius == 0 &&
		t.SampleSeconds == 0 && t.SustainedReadings == 0 && t.CooldownMinutes == 0
}

// Apply validates and merges an update into the current configuration.
func (u ThermalUpdate) Apply(current ThermalProtection) (ThermalProtection, error) {
	next := current
	if u.Enabled != nil {
		next.Enabled = *u.Enabled
	}
	if u.ShutdownCelsius != nil {
		next.ShutdownCelsius = *u.ShutdownCelsius
	}
	if u.ResumeCelsius != nil {
		next.ResumeCelsius = *u.ResumeCelsius
	}
	if u.SampleSeconds != nil {
		next.SampleSeconds = *u.SampleSeconds
	}
	if u.SustainedReadings != nil {
		next.SustainedReadings = *u.SustainedReadings
	}
	if u.CooldownMinutes != nil {
		next.CooldownMinutes = *u.CooldownMinutes
	}
	if err := next.Validate(); err != nil {
		return ThermalProtection{}, err
	}
	// A configuration change supersedes an old command error.
	next.LastError = ""
	return next, nil
}

// Validate rejects impossible or dangerously frequent configurations.
func (t ThermalProtection) Validate() error {
	if math.IsNaN(t.ShutdownCelsius) || math.IsInf(t.ShutdownCelsius, 0) ||
		t.ShutdownCelsius < 60 || t.ShutdownCelsius > 110 {
		return fmt.Errorf("%w：关机温度需在 60–110°C 之间", ErrInvalid)
	}
	if math.IsNaN(t.ResumeCelsius) || math.IsInf(t.ResumeCelsius, 0) ||
		t.ResumeCelsius < 30 || t.ResumeCelsius > t.ShutdownCelsius-2 {
		return fmt.Errorf("%w：解除温度需至少低于关机温度 2°C", ErrInvalid)
	}
	if t.SampleSeconds < 1 || t.SampleSeconds > 60 {
		return fmt.Errorf("%w：检测间隔需在 1–60 秒之间", ErrInvalid)
	}
	if t.SustainedReadings < 1 || t.SustainedReadings > 30 {
		return fmt.Errorf("%w：连续次数需在 1–30 次之间", ErrInvalid)
	}
	if t.CooldownMinutes < 0 || t.CooldownMinutes > 1440 {
		return fmt.Errorf("%w：重试间隔需在 0–1440 分钟之间", ErrInvalid)
	}
	return nil
}
