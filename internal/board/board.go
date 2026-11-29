// Package board describes the GPIO pins exposed by a Raspberry Pi 2B.
package board

// Pin is one usable GPIO on the 40-pin header. BCM is the Broadcom GPIO
// number used by the Linux GPIO character device; Physical is the pin number
// printed on the header.
type Pin struct {
	BCM      int
	Physical int
}

// pins2B lists every GPIO of the Raspberry Pi 2B that is routed to the 40-pin
// header. GPIO 0 and 1 are reserved for the HAT identification EEPROM and are
// deliberately omitted.
var pins2B = []Pin{
	{BCM: 2, Physical: 3},
	{BCM: 3, Physical: 5},
	{BCM: 4, Physical: 7},
	{BCM: 14, Physical: 8},
	{BCM: 15, Physical: 10},
	{BCM: 17, Physical: 11},
	{BCM: 18, Physical: 12},
	{BCM: 27, Physical: 13},
	{BCM: 22, Physical: 15},
	{BCM: 23, Physical: 16},
	{BCM: 24, Physical: 18},
	{BCM: 10, Physical: 19},
	{BCM: 9, Physical: 21},
	{BCM: 25, Physical: 22},
	{BCM: 11, Physical: 23},
	{BCM: 8, Physical: 24},
	{BCM: 7, Physical: 26},
	{BCM: 5, Physical: 29},
	{BCM: 6, Physical: 31},
	{BCM: 12, Physical: 32},
	{BCM: 13, Physical: 33},
	{BCM: 19, Physical: 35},
	{BCM: 16, Physical: 36},
	{BCM: 26, Physical: 37},
	{BCM: 20, Physical: 38},
	{BCM: 21, Physical: 40},
}

// Pins returns the supported pins ordered by their physical header position.
func Pins() []Pin {
	return append([]Pin(nil), pins2B...)
}

// Valid reports whether bcm is a GPIO exposed on the 40-pin header.
func Valid(bcm int) bool {
	for _, p := range pins2B {
		if p.BCM == bcm {
			return true
		}
	}
	return false
}

// Physical returns the header pin number for bcm.
func Physical(bcm int) (int, bool) {
	for _, p := range pins2B {
		if p.BCM == bcm {
			return p.Physical, true
		}
	}
	return 0, false
}
