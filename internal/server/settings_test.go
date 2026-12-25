package server

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/LinuxSuRen/pi-panel/internal/settings"
)

func TestSystemSettingsAPI(t *testing.T) {
	env := newTestEnv(t)
	if status, body := env.do(t, http.MethodGet, "/api/settings", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated settings = %d %s", status, body)
	}
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})

	status, body := env.do(t, http.MethodGet, "/api/settings", nil)
	if status != http.StatusOK {
		t.Fatalf("get settings = %d %s", status, body)
	}
	var initial struct {
		Thermal settings.ThermalProtection `json:"thermal"`
	}
	if err := decodeData(body, &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Thermal.ShutdownCelsius != settings.DefaultShutdownCelsius || !bytes.Contains(body, []byte(`"status":{`)) {
		t.Fatalf("unexpected initial settings: %s", body)
	}

	status, body = env.do(t, http.MethodPut, "/api/settings/thermal", map[string]any{
		"enabled":            true,
		"shutdown_celsius":   88,
		"resume_celsius":     76,
		"sample_seconds":     6,
		"sustained_readings": 2,
		"cooldown_minutes":   4,
	})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"shutdown_celsius":88`)) {
		t.Fatalf("update thermal = %d %s", status, body)
	}

	status, body = env.do(t, http.MethodGet, "/api/settings", nil)
	if status != http.StatusOK {
		t.Fatalf("reload settings = %d %s", status, body)
	}
	var reloaded struct {
		Thermal settings.ThermalProtection `json:"thermal"`
	}
	if err := decodeData(body, &reloaded); err != nil {
		t.Fatal(err)
	}
	if reloaded.Thermal.ShutdownCelsius != 88 || reloaded.Thermal.ResumeCelsius != 76 ||
		reloaded.Thermal.SampleSeconds != 6 || reloaded.Thermal.SustainedReadings != 2 ||
		reloaded.Thermal.CooldownMinutes != 4 {
		t.Fatalf("settings were not persisted: %+v", reloaded.Thermal)
	}

	status, body = env.do(t, http.MethodPut, "/api/settings/thermal", map[string]any{
		"shutdown_celsius": 20,
	})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("settings_invalid")) {
		t.Fatalf("invalid settings = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPut, "/api/settings/thermal", map[string]any{
		"unknown": true,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("unknown setting = %d %s", status, body)
	}
}

func TestSSOSettingsAPI(t *testing.T) {
	env := newTestEnv(t)
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})

	status, body := env.do(t, http.MethodGet, "/api/settings", nil)
	if status != http.StatusOK {
		t.Fatalf("get settings = %d %s", status, body)
	}
	var initial struct {
		SSO struct {
			Enabled         bool   `json:"enabled"`
			ClientSecretSet bool   `json:"client_secret_set"`
			ClientSecret    string `json:"client_secret"`
		} `json:"sso"`
	}
	if err := decodeData(body, &initial); err != nil {
		t.Fatal(err)
	}
	if initial.SSO.Enabled || initial.SSO.ClientSecretSet || initial.SSO.ClientSecret != "" {
		t.Fatalf("SSO should default to disabled without leaking a secret: %s", body)
	}

	status, body = env.do(t, http.MethodPut, "/api/settings/sso", map[string]any{
		"enabled":       true,
		"issuer":        "http://raspberrypi.local",
		"client_id":     "pi-panel",
		"client_secret": "super-secret",
		"redirect_url":  "http://raspberrypi.local:18090/oauth/callback",
	})
	if status != http.StatusOK {
		t.Fatalf("update sso = %d %s", status, body)
	}
	if !bytes.Contains(body, []byte(`"client_secret_set":true`)) || bytes.Contains(body, []byte("super-secret")) {
		t.Fatalf("SSO secret should be masked: %s", body)
	}

	status, body = env.do(t, http.MethodGet, "/api/sso", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"enabled":true`)) {
		t.Fatalf("SSO should be advertised once enabled: %d %s", status, body)
	}

	status, body = env.do(t, http.MethodPut, "/api/settings/sso", map[string]any{
		"enabled": false,
	})
	if status != http.StatusOK {
		t.Fatalf("disable sso = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodGet, "/api/sso", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"enabled":false`)) {
		t.Fatalf("SSO should be hidden once disabled: %d %s", status, body)
	}

	status, body = env.do(t, http.MethodPut, "/api/settings/sso", map[string]any{
		"enabled": true,
	})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("settings_invalid")) {
		t.Fatalf("incomplete sso = %d %s", status, body)
	}
}
