package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func loginAndChangePassword(t *testing.T, env *testEnv) {
	t.Helper()
	env.login(t, initialPassword)
	env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})
}

func TestDashboardSnapshot(t *testing.T) {
	env := newTestEnv(t)
	if status, _ := env.do(t, http.MethodGet, "/api/dashboard", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated dashboard = %d", status)
	}
	loginAndChangePassword(t, env)

	status, body := env.do(t, http.MethodGet, "/api/dashboard", nil)
	if status != http.StatusOK {
		t.Fatalf("dashboard snapshot = %d %s", status, body)
	}
	for _, key := range []string{`"system"`, `"metrics"`, `"gpios"`, `"sensors"`, `"at"`} {
		if !strings.Contains(string(body), key) {
			t.Fatalf("dashboard snapshot missing %s: %s", key, body)
		}
	}
	if !strings.Contains(string(body), `"cpu_percent":12.5`) ||
		!strings.Contains(string(body), `"celsius":23.5`) {
		t.Fatalf("dashboard snapshot has stale metrics or sensors: %s", body)
	}
}

func TestDashboardStream(t *testing.T) {
	env := newTestEnv(t)
	if status, _ := env.do(t, http.MethodGet, "/api/dashboard/stream", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated stream = %d", status)
	}
	loginAndChangePassword(t, env)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, env.server.URL+"/api/dashboard/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		t.Fatalf("stream content type = %q", contentType)
	}

	reader := bufio.NewReader(resp.Body)
	var payload map[string]any
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read stream: %v", err)
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatalf("decode stream event: %v (%s)", err, raw)
		}
		break
	}
	cancel()

	data, ok := payload["data"].(map[string]any)
	if !ok {
		t.Fatalf("stream payload = %+v", payload)
	}
	for _, key := range []string{"system", "metrics", "gpios", "sensors", "at"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("stream event missing %s: %+v", key, data)
		}
	}
	metrics, ok := data["metrics"].(map[string]any)
	if !ok || metrics["cpu_percent"] != 12.5 {
		t.Fatalf("stream metrics = %+v", data["metrics"])
	}
	gpios, ok := data["gpios"].([]any)
	if !ok || len(gpios) == 0 {
		t.Fatalf("stream gpios = %+v", data["gpios"])
	}
	sensors, ok := data["sensors"].(map[string]any)
	if !ok {
		t.Fatalf("stream sensors = %+v", data["sensors"])
	}
	discovered, ok := sensors["discovered"].([]any)
	if !ok || len(discovered) == 0 {
		t.Fatalf("stream discovered sensors = %+v", sensors["discovered"])
	}
}
