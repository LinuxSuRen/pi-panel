package gpio

import "sync"

// Mock is an in-memory controller used for development, tests and demos.
type Mock struct {
	mu     sync.Mutex
	levels map[int]Level
}

// NewMock creates an empty mock controller.
func NewMock() *Mock {
	return &Mock{levels: map[int]Level{}}
}

// Set records the level of pin.
func (m *Mock) Set(pin int, level Level) error {
	if !level.Valid() {
		return ErrInvalidLevel
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.levels[pin] = level
	return nil
}

// Get returns the recorded level of pin.
func (m *Mock) Get(pin int) (Level, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	level, ok := m.levels[pin]
	return level, ok, nil
}

// Name implements Controller.
func (m *Mock) Name() string { return "mock" }

// Close implements Controller.
func (m *Mock) Close() error { return nil }
