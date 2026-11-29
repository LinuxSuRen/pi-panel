package board

import "testing"

func TestPins(t *testing.T) {
	pins := Pins()
	if len(pins) != 26 {
		t.Fatalf("got %d pins, want 26", len(pins))
	}
	seenBCM := map[int]bool{}
	seenPhysical := map[int]bool{}
	for _, p := range pins {
		if p.BCM < 2 || p.BCM > 27 {
			t.Errorf("BCM %d out of range", p.BCM)
		}
		if p.Physical < 1 || p.Physical > 40 {
			t.Errorf("physical pin %d out of range", p.Physical)
		}
		if seenBCM[p.BCM] {
			t.Errorf("duplicate BCM %d", p.BCM)
		}
		if seenPhysical[p.Physical] {
			t.Errorf("duplicate physical pin %d", p.Physical)
		}
		seenBCM[p.BCM] = true
		seenPhysical[p.Physical] = true
	}
}

func TestPhysical(t *testing.T) {
	if got, ok := Physical(17); !ok || got != 11 {
		t.Fatalf("Physical(17) = %d, %v; want 11, true", got, ok)
	}
	if _, ok := Physical(0); ok {
		t.Fatal("GPIO0 must not be exposed")
	}
	if !Valid(27) {
		t.Fatal("GPIO27 must be valid")
	}
	if Valid(28) {
		t.Fatal("GPIO28 must not be valid")
	}
}
