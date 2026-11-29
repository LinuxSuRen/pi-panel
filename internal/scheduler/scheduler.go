// Package scheduler runs persisted GPIO switch tasks in the background.
package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/gpio"
	"github.com/LinuxSuRen/pi-panel/internal/store"
	"github.com/LinuxSuRen/pi-panel/internal/task"
)

// Scheduler periodically checks due tasks and applies them to the GPIO chip.
type Scheduler struct {
	store  *store.Store
	gpio   gpio.Controller
	now    func() time.Time
	cancel context.CancelFunc
	done   chan struct{}
}

// Start launches the scheduler. Call Stop before closing the GPIO controller.
func Start(ctx context.Context, st *store.Store, controller gpio.Controller) *Scheduler {
	runCtx, cancel := context.WithCancel(ctx)
	s := &Scheduler{
		store:  st,
		gpio:   controller,
		now:    time.Now,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go s.loop(runCtx)
	return s
}

// Stop waits for the scheduler goroutine to exit.
func (s *Scheduler) Stop() {
	s.cancel()
	<-s.done
}

func (s *Scheduler) loop(ctx context.Context) {
	defer close(s.done)
	s.tick()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.tickAt(now)
		}
	}
}

func (s *Scheduler) tick() {
	s.tickAt(s.now())
}

func (s *Scheduler) tickAt(now time.Time) {
	for _, value := range s.store.Tasks() {
		if !value.Due(now) {
			continue
		}
		if err := s.apply(value); err != nil {
			slog.Error("执行定时任务失败", "id", value.ID, "pin", value.Pin, "error", err)
			continue
		}
		if err := s.store.MarkTaskRun(value.ID, value.ScheduledAt(now)); err != nil {
			slog.Error("记录定时任务执行结果失败", "id", value.ID, "error", err)
		}
	}
}

func (s *Scheduler) apply(value task.Task) error {
	state, _ := s.store.Pin(value.Pin)
	level := value.PhysicalLevel(state.Inverted)
	if err := s.gpio.Set(value.Pin, gpio.Level(level)); err != nil {
		return err
	}
	return s.store.SetLevel(value.Pin, level)
}
