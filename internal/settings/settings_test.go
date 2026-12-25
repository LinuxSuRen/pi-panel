package settings

import (
	"errors"
	"testing"
	"time"
)

func TestDefaultsAreValid(t *testing.T) {
	value := Default()
	if err := value.Thermal.Validate(); err != nil {
		t.Fatalf("default thermal settings are invalid: %v", err)
	}
	if !value.Thermal.Enabled || value.Thermal.ShutdownCelsius != 85 ||
		value.Thermal.ResumeCelsius != 75 || value.Thermal.SampleSeconds != 10 ||
		value.Thermal.SustainedReadings != 3 || value.Thermal.CooldownMinutes != 10 {
		t.Fatalf("unexpected defaults: %+v", value.Thermal)
	}
}

func TestThermalValidation(t *testing.T) {
	cases := []struct {
		name   string
		update ThermalUpdate
	}{
		{name: "shutdown too low", update: ThermalUpdate{ShutdownCelsius: ptr(59.0)}},
		{name: "resume too close", update: ThermalUpdate{ResumeCelsius: ptr(84.0)}},
		{name: "sample too long", update: ThermalUpdate{SampleSeconds: ptr(61)}},
		{name: "sustained too high", update: ThermalUpdate{SustainedReadings: ptr(31)}},
		{name: "cooldown too long", update: ThermalUpdate{CooldownMinutes: ptr(1441)}},
	}
	current := DefaultThermalProtection()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.update.Apply(current); !errors.Is(err, ErrInvalid) {
				t.Fatalf("apply = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestThermalUpdatePreservesRuntimeState(t *testing.T) {
	triggeredAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	current := DefaultThermalProtection()
	current.LastTriggeredAt = &triggeredAt
	current.LastTriggeredCelsius = 87.5
	current.LastError = "old failure"

	enabled := false
	shutdown := 90.0
	next, err := ThermalUpdate{Enabled: &enabled, ShutdownCelsius: &shutdown}.Apply(current)
	if err != nil {
		t.Fatal(err)
	}
	if next.Enabled || next.ShutdownCelsius != 90 || next.ResumeCelsius != current.ResumeCelsius {
		t.Fatalf("merged settings = %+v", next)
	}
	if next.LastTriggeredAt == nil || !next.LastTriggeredAt.Equal(triggeredAt) ||
		next.LastTriggeredCelsius != 87.5 {
		t.Fatalf("runtime trigger state was lost: %+v", next)
	}
	if next.LastError != "" {
		t.Fatalf("stale error was kept: %q", next.LastError)
	}
}

func TestSettingsClone(t *testing.T) {
	original := Default()
	triggeredAt := time.Now().UTC()
	original.Thermal.LastTriggeredAt = &triggeredAt
	clone := original.Clone()
	*clone.Thermal.LastTriggeredAt = triggeredAt.Add(time.Hour)
	if !original.Thermal.LastTriggeredAt.Equal(triggeredAt) {
		t.Fatal("clone shares the timestamp pointer")
	}
}

func ptr[T any](value T) *T { return &value }

func TestSSOValidation(t *testing.T) {
	valid := SSO{
		Enabled:      true,
		Issuer:       "http://raspberrypi.local",
		ClientID:     "pi-panel",
		ClientSecret: "secret",
		RedirectURL:  "http://raspberrypi.local:18090/oauth/callback",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid SSO rejected: %v", err)
	}

	// A disabled configuration may be empty.
	if err := (SSO{}).Validate(); err != nil {
		t.Fatalf("disabled SSO rejected: %v", err)
	}

	cases := []struct {
		name string
		ss   SSO
	}{
		{name: "missing issuer", ss: func() SSO { v := valid; v.Issuer = ""; return v }()},
		{name: "bad issuer scheme", ss: func() SSO { v := valid; v.Issuer = "ftp://host"; return v }()},
		{name: "missing client id", ss: func() SSO { v := valid; v.ClientID = ""; return v }()},
		{name: "missing secret", ss: func() SSO { v := valid; v.ClientSecret = ""; return v }()},
		{name: "missing redirect", ss: func() SSO { v := valid; v.RedirectURL = ""; return v }()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.ss.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestSSOUpdateKeepsSecretWhenEmpty(t *testing.T) {
	current := SSO{Enabled: true, ClientSecret: "kept-secret"}
	next, err := (SSOUpdate{Enabled: true, Issuer: "http://issuer", ClientID: "id",
		RedirectURL: "http://issuer/cb", ClientSecret: "  "}).Apply(current)
	if err != nil {
		t.Fatal(err)
	}
	if next.ClientSecret != "kept-secret" {
		t.Fatalf("secret was not kept: %q", next.ClientSecret)
	}
	next, err = (SSOUpdate{Enabled: true, Issuer: "http://issuer", ClientID: "id",
		RedirectURL: "http://issuer/cb", ClientSecret: "new-secret"}).Apply(current)
	if err != nil {
		t.Fatal(err)
	}
	if next.ClientSecret != "new-secret" {
		t.Fatalf("secret was not replaced: %q", next.ClientSecret)
	}
}
