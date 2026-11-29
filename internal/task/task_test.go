package task

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMarshalJSONOmitsEmptyAt(t *testing.T) {
	raw, err := json.Marshal(Task{
		ID: "daily", Pin: 17, Action: ActionOn, Repeat: RepeatDaily,
		Time: "08:00", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"at"`) {
		t.Fatalf("zero at time should be omitted: %s", raw)
	}
	if !strings.Contains(string(raw), `"time":"08:00"`) {
		t.Fatalf("task fields missing: %s", raw)
	}
}

func TestNewValidatesInput(t *testing.T) {
	if _, err := New(17, "bad", RepeatDaily, "", "08:00", nil, false); !errors.Is(err, ErrActionInvalid) {
		t.Fatalf("bad action = %v", err)
	}
	if _, err := New(17, ActionOn, "hourly", "", "08:00", nil, false); !errors.Is(err, ErrRepeatInvalid) {
		t.Fatalf("bad repeat = %v", err)
	}
	if _, err := New(17, ActionOn, RepeatDaily, "", "25:00", nil, false); !errors.Is(err, ErrTimeInvalid) {
		t.Fatalf("bad clock = %v", err)
	}
	if _, err := New(17, ActionOn, RepeatWeekly, "", "08:00", nil, false); !errors.Is(err, ErrWeekdayInvalid) {
		t.Fatalf("weekly without weekdays = %v", err)
	}
	if _, err := New(17, ActionOn, RepeatWeekly, "", "08:00", []int{7}, false); !errors.Is(err, ErrWeekdayInvalid) {
		t.Fatalf("bad weekday = %v", err)
	}
	if _, err := New(17, ActionOn, RepeatOnce, time.Now().Add(-time.Hour).Format(time.RFC3339), "", nil, false); !errors.Is(err, ErrAtInvalid) {
		t.Fatalf("past one-shot = %v", err)
	}

	value, err := New(17, ActionOn, RepeatWeekly, "", "08:30", []int{1, 3}, false)
	if err != nil {
		t.Fatal(err)
	}
	if value.ID == "" || !value.Enabled || len(value.Weekdays) != 2 {
		t.Fatalf("unexpected task: %+v", value)
	}
}

func TestRecurringSchedule(t *testing.T) {
	now := time.Date(2026, 11, 29, 7, 0, 30, 0, time.Local)
	daily := Task{
		ID: "daily", Pin: 17, Action: ActionOn, Repeat: RepeatDaily,
		Time: "07:00", Enabled: true,
	}
	if !daily.Due(now) {
		t.Fatal("daily task should be due shortly after its scheduled time")
	}
	if got := daily.ScheduledAt(now); !got.Equal(time.Date(2026, 11, 29, 7, 0, 0, 0, time.Local)) {
		t.Fatalf("daily scheduled time = %s", got)
	}
	next := daily.NextRun(now)
	if !next.Equal(time.Date(2026, 11, 30, 7, 0, 0, 0, time.Local)) {
		t.Fatalf("daily next run = %s", next)
	}

	ran := time.Date(2026, 11, 29, 7, 0, 0, 0, time.Local)
	daily.LastRun = &ran
	if daily.Due(now) {
		t.Fatal("daily task must not run twice for one occurrence")
	}

	weekly := Task{
		ID: "weekly", Pin: 18, Action: ActionOff, Repeat: RepeatWeekly,
		Time: "07:00", Weekdays: []int{7}, Enabled: true,
	}
	weekly.Weekdays = []int{0}
	if !weekly.Due(now) {
		t.Fatal("weekly task should be due on Sunday")
	}
	if got := weekly.ScheduledAt(now); !got.Equal(ran) {
		t.Fatalf("weekly scheduled time = %s", got)
	}
	if next := weekly.NextRun(now); !next.Equal(time.Date(2026, 12, 6, 7, 0, 0, 0, time.Local)) {
		t.Fatalf("weekly next run = %s", next)
	}
}

func TestOneShotAndPhysicalLevel(t *testing.T) {
	now := time.Date(2026, 11, 29, 7, 0, 30, 0, time.Local)
	at := time.Date(2026, 11, 29, 7, 0, 0, 0, time.Local)
	one := Task{ID: "once", Pin: 17, Action: ActionOn, Repeat: RepeatOnce, At: at, Enabled: true}
	if !one.Due(now) {
		t.Fatal("one-shot task should be due after its time")
	}
	if !one.NextRun(now).IsZero() {
		t.Fatal("past one-shot task must not report a next run")
	}
	one.LastRun = &at
	one.Enabled = false
	if one.Due(now) {
		t.Fatal("completed one-shot task must not run again")
	}

	if got := one.PhysicalLevel(false); got != 1 {
		t.Fatalf("normal on level = %d", got)
	}
	if got := one.PhysicalLevel(true); got != 0 {
		t.Fatalf("inverted on level = %d", got)
	}
	one.Action = ActionOff
	if got := one.PhysicalLevel(true); got != 1 {
		t.Fatalf("inverted off level = %d", got)
	}
}
