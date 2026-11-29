package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/task"
)

func TestSchedulerRunsTemporaryTask(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mock := gpio.NewMock()
	if err := st.SetLevel(17, 1); err != nil {
		t.Fatal(err)
	}
	value, err := task.NewTemporary(17, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceTemporaryTask(value); err != nil {
		t.Fatal(err)
	}

	s := &Scheduler{store: st, gpio: mock, now: time.Now}
	s.tick()

	if level, managed, _ := mock.Get(17); level != gpio.Low || !managed {
		t.Fatalf("temporary task did not switch the pin off: level=%d managed=%v", level, managed)
	}
	stored := st.Tasks()
	if len(stored) != 1 || stored[0].Enabled || stored[0].LastRun == nil {
		t.Fatalf("temporary task was not completed: %+v", stored)
	}
	if got, want := stored[0].LastRun.Format(time.RFC3339Nano), value.At.Format(time.RFC3339Nano); got != want {
		t.Fatalf("last run = %s, want %s", got, want)
	}
}

func TestSchedulerRunsRecurringTaskOnce(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mock := gpio.NewMock()
	value := task.Task{
		ID: "daily", Pin: 18, Action: task.ActionOn, Repeat: task.RepeatDaily,
		Time: "07:00", Enabled: true,
	}
	if _, err := st.AddTask(value); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 29, 7, 0, 30, 0, time.Local)
	s := &Scheduler{store: st, gpio: mock, now: func() time.Time { return now }}
	s.tickAt(now)

	if level, managed, _ := mock.Get(18); level != gpio.High || !managed {
		t.Fatalf("daily task did not switch the pin on: level=%d managed=%v", level, managed)
	}
	stored := st.Tasks()
	if len(stored) != 1 || stored[0].LastRun == nil || !stored[0].Enabled {
		t.Fatalf("recurring task should stay enabled: %+v", stored)
	}
	occurrence := time.Date(2026, 11, 29, 7, 0, 0, 0, time.Local)
	if !stored[0].LastRun.Equal(occurrence) {
		t.Fatalf("last run = %s, want %s", stored[0].LastRun, occurrence)
	}

	if err := mock.Set(18, gpio.Low); err != nil {
		t.Fatal(err)
	}
	s.tickAt(now)
	if level, _, _ := mock.Get(18); level != gpio.Low {
		t.Fatal("recurring task ran twice for the same occurrence")
	}
}

func TestSchedulerStops(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Start(context.Background(), st, gpio.NewMock())
	s.Stop()
}
