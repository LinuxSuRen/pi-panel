// Package gpio controls the output level of Raspberry Pi GPIO pins.
package gpio

// Level is the electrical level of a pin.
type Level int

const (
	// Low is 0 V (logic 0).
	Low Level = 0
	// High is 3.3 V (logic 1).
	High Level = 1
)

// Valid reports whether l is a level this panel can drive.
func (l Level) Valid() bool {
	return l == Low || l == High
}

// Controller drives GPIO pins.
type Controller interface {
	// Set drives pin to level, taking ownership of the line if necessary.
	Set(pin int, level Level) error
	// Get reports the current level and whether the controller currently owns
	// the line. When managed is false the level is unknown.
	Get(pin int) (level Level, managed bool, err error)
	// Name describes the backing device, for example gpiochip0 or mock.
	Name() string
	// Close releases every line held by the controller.
	Close() error
}
