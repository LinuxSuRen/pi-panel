package gpio

import "errors"

var (
	// ErrInvalidLevel is returned when a level other than 0 or 1 is requested.
	ErrInvalidLevel = errors.New("GPIO 电平只能是 0 或 1")
)
