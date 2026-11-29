// Package task describes deferred and recurring GPIO switches.
// Times are interpreted in the server's local timezone.
package task

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	ActionOn  = "on"
	ActionOff = "off"

	RepeatOnce   = "once"
	RepeatDaily  = "daily"
	RepeatWeekly = "weekly"

	timeLayout = "15:04"
)

var (
	ErrActionInvalid  = errors.New("任务动作只能是 on 或 off")
	ErrRepeatInvalid  = errors.New("重复方式只能是 once、daily 或 weekly")
	ErrTimeInvalid    = errors.New("时间格式应为 HH:MM")
	ErrAtInvalid      = errors.New("一次性任务时间必须在将来")
	ErrWeekdayInvalid = errors.New("星期只能是 0（周日）到 6（周六）")
)

// Task is a persisted GPIO switch task. Weekdays use Go's convention:
// 0 = Sunday, 1 = Monday, ... 6 = Saturday.
type Task struct {
	ID        string     `json:"id"`
	Pin       int        `json:"pin"`
	Action    string     `json:"action"`
	Repeat    string     `json:"repeat"`
	At        time.Time  `json:"at,omitempty"`
	Time      string     `json:"time,omitempty"`
	Weekdays  []int      `json:"weekdays,omitempty"`
	Enabled   bool       `json:"enabled"`
	Temporary bool       `json:"temporary,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	LastRun   *time.Time `json:"last_run,omitempty"`
}

// MarshalJSON omits the zero time for recurring tasks. encoding/json does not
// honor omitempty on a time.Time value, so override just that field.
func (t Task) MarshalJSON() ([]byte, error) {
	type plain Task
	value := struct {
		plain
		At *time.Time `json:"at,omitempty"`
	}{plain: plain(t)}
	if !t.At.IsZero() {
		value.At = &t.At
	}
	return json.Marshal(value)
}

// New validates input and builds a new enabled task.
func New(pin int, action, repeat, at string, clock string, weekdays []int, temporary bool) (Task, error) {
	task := Task{
		Pin:       pin,
		Action:    strings.TrimSpace(action),
		Repeat:    strings.TrimSpace(repeat),
		Time:      strings.TrimSpace(clock),
		Weekdays:  append([]int(nil), weekdays...),
		Enabled:   true,
		Temporary: temporary,
		CreatedAt: time.Now(),
	}
	if task.Action != ActionOn && task.Action != ActionOff {
		return Task{}, ErrActionInvalid
	}
	switch task.Repeat {
	case RepeatOnce:
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(at))
		if err != nil || !parsed.After(time.Now()) {
			return Task{}, ErrAtInvalid
		}
		task.At = parsed
	case RepeatDaily, RepeatWeekly:
		if _, err := time.Parse(timeLayout, task.Time); err != nil {
			return Task{}, ErrTimeInvalid
		}
		if task.Repeat == RepeatWeekly && len(task.Weekdays) == 0 {
			return Task{}, ErrWeekdayInvalid
		}
	default:
		return Task{}, ErrRepeatInvalid
	}
	for _, day := range task.Weekdays {
		if day < 0 || day > 6 {
			return Task{}, ErrWeekdayInvalid
		}
	}
	id, err := randomID()
	if err != nil {
		return Task{}, err
	}
	task.ID = id
	return task, nil
}

// NewTemporary builds the automatic off task created by "temporary on".
func NewTemporary(pin int, at time.Time) (Task, error) {
	task := Task{
		ID:        "",
		Pin:       pin,
		Action:    ActionOff,
		Repeat:    RepeatOnce,
		At:        at,
		Enabled:   true,
		Temporary: true,
		CreatedAt: time.Now(),
	}
	id, err := randomID()
	if err != nil {
		return Task{}, err
	}
	task.ID = id
	return task, nil
}

// PhysicalLevel maps a device-level action to the electrical level.
func (t Task) PhysicalLevel(inverted bool) int {
	level := 0
	if t.Action == ActionOn {
		level = 1
	}
	if inverted {
		level = 1 - level
	}
	return level
}

// NextRun returns the next scheduled time, or zero when the task is finished.
func (t Task) NextRun(now time.Time) time.Time {
	if !t.Enabled {
		return time.Time{}
	}
	if t.Repeat == RepeatOnce {
		if t.LastRun != nil || t.At.Before(now) || t.At.Equal(now) {
			return time.Time{}
		}
		return t.At
	}
	return t.previousOrNextRun(now, true)
}

// ScheduledAt returns the occurrence that is currently due, or the upcoming
// occurrence for recurring tasks.
func (t Task) ScheduledAt(now time.Time) time.Time {
	if t.Repeat == RepeatOnce {
		return t.At
	}
	return t.previousOrNextRun(now, false)
}

// Due reports whether the task should run at now.
func (t Task) Due(now time.Time) bool {
	if !t.Enabled {
		return false
	}
	if t.Repeat == RepeatOnce {
		return t.LastRun == nil && !now.Before(t.At)
	}
	scheduled := t.ScheduledAt(now)
	if scheduled.IsZero() {
		return false
	}
	if now.Before(scheduled.Add(time.Minute)) {
		return t.LastRun == nil || !t.LastRun.Equal(scheduled)
	}
	return false
}

func (t Task) previousOrNextRun(now time.Time, next bool) time.Time {
	clock, err := time.Parse(timeLayout, t.Time)
	if err != nil {
		return time.Time{}
	}
	days := 1
	if next {
		days = 8
	}
	for i := 0; i < days; i++ {
		offset := i
		if !next {
			offset = -i
		}
		candidate := time.Date(
			now.AddDate(0, 0, offset).Year(),
			now.AddDate(0, 0, offset).Month(),
			now.AddDate(0, 0, offset).Day(),
			clock.Hour(), clock.Minute(), 0, 0, now.Location(),
		)
		if t.Repeat == RepeatWeekly && !contains(t.Weekdays, int(candidate.Weekday())) {
			continue
		}
		if next && candidate.After(now) {
			return candidate
		}
		if !next && !candidate.After(now) {
			return candidate
		}
	}
	return time.Time{}
}

func contains(values []int, want int) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func randomID() (string, error) {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("生成任务 ID 失败: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
