package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/task"
)

func changePasswordForTasks(t *testing.T, env *testEnv) {
	t.Helper()
	env.login(t, initialPassword)
	status, body := env.do(t, http.MethodPut, "/api/password", map[string]string{
		"current_password": initialPassword,
		"new_password":     changedPassword,
	})
	if status != http.StatusOK {
		t.Fatalf("change password = %d %s", status, body)
	}
}

func TestTemporaryOnAPI(t *testing.T) {
	env := newTestEnv(t)
	changePasswordForTasks(t, env)

	status, body := env.do(t, http.MethodPost, "/api/gpios/17/temporary", map[string]int{"minutes": 5})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"level":1`)) {
		t.Fatalf("temporary on = %d %s", status, body)
	}
	var view gpioView
	if err := decodeData(body, &view); err != nil {
		t.Fatal(err)
	}
	if view.TemporaryUntil == "" {
		t.Fatalf("temporary response missing auto-off time: %s", body)
	}
	if level, managed, _ := env.mock.Get(17); level != gpio.High || !managed {
		t.Fatalf("mock level = %d managed=%v", level, managed)
	}
	if _, ok := env.store.TemporaryTask(17); !ok {
		t.Fatal("temporary task was not stored")
	}

	// Manual switching cancels the pending auto-off task.
	status, body = env.do(t, http.MethodPut, "/api/gpios/17/level", map[string]int{"level": 0})
	if status != http.StatusOK || bytes.Contains(body, []byte("temporary_until")) {
		t.Fatalf("manual off = %d %s", status, body)
	}
	if _, ok := env.store.TemporaryTask(17); ok {
		t.Fatal("manual switch must cancel the temporary task")
	}

	// Inverted pins turn on at physical low level, with a 10 minute default.
	status, body = env.do(t, http.MethodPut, "/api/gpios/17", map[string]any{"inverted": true})
	if status != http.StatusOK {
		t.Fatalf("set inverted = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPost, "/api/gpios/17/temporary", map[string]any{})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"level":0`)) {
		t.Fatalf("inverted temporary on = %d %s", status, body)
	}
	stored, ok := env.store.TemporaryTask(17)
	if !ok || stored.Action != task.ActionOff || stored.Repeat != task.RepeatOnce {
		t.Fatalf("unexpected temporary task: %+v", stored)
	}
	if want := stored.At.Sub(time.Now()); want < 9*time.Minute || want > 10*time.Minute {
		t.Fatalf("default temporary duration = %v", want)
	}

	if status, body = env.do(t, http.MethodPost, "/api/gpios/17/temporary", map[string]int{"minutes": 0}); status != http.StatusBadRequest || !bytes.Contains(body, []byte("duration_invalid")) {
		t.Fatalf("invalid duration = %d %s", status, body)
	}
	if status, body = env.do(t, http.MethodPost, "/api/gpios/99/temporary", map[string]int{"minutes": 5}); status != http.StatusBadRequest || !bytes.Contains(body, []byte("pin_invalid")) {
		t.Fatalf("invalid pin = %d %s", status, body)
	}
}

func TestTaskAPI(t *testing.T) {
	env := newTestEnv(t)
	changePasswordForTasks(t, env)

	status, body := env.do(t, http.MethodPost, "/api/tasks", map[string]any{
		"pin": 18, "action": "off", "repeat": "daily", "time": "08:30",
	})
	if status != http.StatusOK {
		t.Fatalf("create task = %d %s", status, body)
	}
	var created taskView
	if err := decodeData(body, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.NextRun == "" || created.Repeat != task.RepeatDaily {
		t.Fatalf("unexpected created task: %+v", created)
	}

	status, body = env.do(t, http.MethodGet, "/api/tasks", nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(created.ID)) {
		t.Fatalf("list tasks = %d %s", status, body)
	}
	var listed struct {
		Data []taskView `json:"data"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data) != 1 {
		t.Fatalf("got %d tasks, want 1", len(listed.Data))
	}

	status, body = env.do(t, http.MethodPut, "/api/tasks/"+created.ID, map[string]bool{"enabled": false})
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"enabled":false`)) {
		t.Fatalf("pause task = %d %s", status, body)
	}
	if values := env.store.Tasks(); len(values) != 1 || values[0].Enabled {
		t.Fatalf("task was not paused: %+v", values)
	}
	if status, body = env.do(t, http.MethodPut, "/api/tasks/missing", map[string]bool{"enabled": true}); status != http.StatusNotFound {
		t.Fatalf("missing task = %d %s", status, body)
	}

	status, body = env.do(t, http.MethodDelete, "/api/tasks/"+created.ID, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(`"deleted":true`)) {
		t.Fatalf("delete task = %d %s", status, body)
	}
	if values := env.store.Tasks(); len(values) != 0 {
		t.Fatalf("task was not deleted: %+v", values)
	}

	status, body = env.do(t, http.MethodPost, "/api/tasks", map[string]any{
		"pin": 18, "action": "off", "repeat": "weekly", "time": "08:30",
	})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("task_invalid")) {
		t.Fatalf("invalid weekly task = %d %s", status, body)
	}
	status, body = env.do(t, http.MethodPost, "/api/tasks", map[string]any{
		"pin": 99, "action": "on", "repeat": "daily", "time": "08:30",
	})
	if status != http.StatusBadRequest || !bytes.Contains(body, []byte("pin_invalid")) {
		t.Fatalf("invalid task pin = %d %s", status, body)
	}
	if _, ok := env.store.TemporaryTask(18); ok {
		t.Fatal("regular tasks must not create a temporary auto-off timer")
	}
}

func decodeData(body []byte, dst any) error {
	var payload struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return err
	}
	return json.Unmarshal(payload.Data, dst)
}
