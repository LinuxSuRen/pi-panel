// Package board describes Raspberry Pi GPIO pins and their physical header.
package board

// Pin is one usable GPIO on the physical header. BCM is the Broadcom GPIO
// number used by the Linux GPIO character device; Physical is the pin number
// printed on the header.
type Pin struct {
	BCM      int
	Physical int
}

// Pins returns the controllable pins for the detected board, ordered by their
// physical header position. HAT identification lines (BCM 0 and 1) are not
// exposed as output GPIO.
func Pins() []Pin {
	return PinsFor(Detect())
}

// PinsFor returns the controllable pins for info.
func PinsFor(info Info) []Pin {
	out := make([]Pin, 0, len(info.Pinout))
	for _, pin := range info.Pinout {
		if pin.Role == RoleGPIO && pin.BCM > 1 {
			out = append(out, Pin{BCM: pin.BCM, Physical: pin.Number})
		}
	}
	return out
}

// Valid reports whether bcm is a controllable GPIO on the detected header.
func Valid(bcm int) bool {
	_, ok := Physical(bcm)
	return ok
}

// Physical returns the header pin number for bcm.
func Physical(bcm int) (int, bool) {
	for _, pin := range Pins() {
		if pin.BCM == bcm {
			return pin.Physical, true
		}
	}
	return 0, false
}
