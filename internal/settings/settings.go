// Package settings contains persistent, user-editable system settings.
// New system settings should be added as additional sections of Settings so
// the store and API can reuse the same patterns.
package settings

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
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
	Thermal  ThermalProtection `json:"thermal"`
	MCP      MCP               `json:"mcp"`
	Switches Switches          `json:"switches"`
	SSO      SSO               `json:"sso"`
}

// Switches controls how MCP switch operations are executed.
type Switches struct {
	// RequireConfirm queues MCP switch operations for manual confirmation in
	// the panel instead of executing them immediately. Defaults to false.
	RequireConfirm bool `json:"require_confirm"`
}

// MCP controls whether the MCP endpoint accepts requests.
type MCP struct {
	Enabled bool `json:"enabled"`
}

// SSO configures the optional home-gate single sign-on login. When Enabled is
// true the panel acts as an OIDC relying party and the login page shows the
// portal login button. The client secret is persisted in the panel document
// (written with mode 0600) but never returned by the settings API.
type SSO struct {
	Enabled       bool   `json:"enabled"`
	Issuer        string `json:"issuer"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret"`
	RedirectURL   string `json:"redirect_url"`
	AllowedGroups string `json:"allowed_groups"`
	DialAddress   string `json:"dial_address"`
}

// SSOUpdate carries a full replacement for the SSO section. ClientSecret is
// left empty to keep the previously stored secret.
type SSOUpdate struct {
	Enabled       bool   `json:"enabled"`
	Issuer        string `json:"issuer"`
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret"`
	RedirectURL   string `json:"redirect_url"`
	AllowedGroups string `json:"allowed_groups"`
	DialAddress   string `json:"dial_address"`
}

// Apply validates and merges an update into the current configuration.
func (u SSOUpdate) Apply(current SSO) (SSO, error) {
	next := current
	next.Enabled = u.Enabled
	next.Issuer = strings.TrimSpace(u.Issuer)
	next.ClientID = strings.TrimSpace(u.ClientID)
	if secret := strings.TrimSpace(u.ClientSecret); secret != "" {
		next.ClientSecret = secret
	}
	next.RedirectURL = strings.TrimSpace(u.RedirectURL)
	next.AllowedGroups = strings.TrimSpace(u.AllowedGroups)
	next.DialAddress = strings.TrimSpace(u.DialAddress)
	if err := next.Validate(); err != nil {
		return SSO{}, err
	}
	return next, nil
}

// Validate rejects incomplete or malformed configurations when SSO is enabled.
// A disabled configuration may be empty or partial so that a user can turn the
// feature off without first filling in every field.
func (s SSO) Validate() error {
	if !s.Enabled {
		return nil
	}
	if !isHTTPURL(s.Issuer) {
		return fmt.Errorf("%w：请填写有效的 Issuer 地址（http(s)）", ErrInvalid)
	}
	if s.ClientID == "" {
		return fmt.Errorf("%w：请填写客户端 ID", ErrInvalid)
	}
	if s.ClientSecret == "" {
		return fmt.Errorf("%w：请填写客户端密钥", ErrInvalid)
	}
	if !isHTTPURL(s.RedirectURL) {
		return fmt.Errorf("%w：请填写有效的回调地址（http(s)）", ErrInvalid)
	}
	return nil
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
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
	return Settings{Thermal: DefaultThermalProtection(), MCP: MCP{Enabled: true}, Switches: Switches{}}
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
