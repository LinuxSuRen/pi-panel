package board

import "testing"

func TestHeader40(t *testing.T) {
	header := Header(40)
	if len(header) != 40 {
		t.Fatalf("got %d pins, want 40", len(header))
	}
	checks := map[int]HeaderPin{
		1:  {Number: 1, Name: "3V3", Role: RolePower},
		2:  {Number: 2, Name: "5V", Role: RolePower},
		6:  {Number: 6, Name: "GND", Role: RoleGround},
		12: {Number: 12, BCM: 18, Name: "GPIO18", Role: RoleGPIO},
		27: {Number: 27, BCM: 0, Name: "ID_SD", Role: RoleReserved},
		28: {Number: 28, BCM: 1, Name: "ID_SC", Role: RoleReserved},
	}
	for number, want := range checks {
		got := pinByNumber(Info{Pinout: header}, number)
		if got.Name != want.Name || got.Role != want.Role || got.BCM != want.BCM {
			t.Fatalf("pin %d = %+v, want %+v", number, got, want)
		}
	}

	seen := map[int]bool{}
	for _, pin := range header {
		if pin.Role != RoleGPIO {
			continue
		}
		if pin.BCM <= 1 {
			t.Fatalf("reserved line %d marked as GPIO", pin.BCM)
		}
		if seen[pin.BCM] {
			t.Fatalf("duplicate BCM %d", pin.BCM)
		}
		seen[pin.BCM] = true
	}
	if len(seen) != 26 {
		t.Fatalf("got %d controllable GPIOs, want 26", len(seen))
	}
}

func TestHeader26IsPrefix(t *testing.T) {
	header := Header(26)
	if len(header) != 26 {
		t.Fatalf("got %d pins, want 26", len(header))
	}
	if got := pinByNumber(Info{Pinout: header}, 26); got.BCM != 7 {
		t.Fatalf("pin 26 = %+v, want GPIO7", got)
	}
	if got := pinByNumber(Info{Pinout: header}, 27); got.Number != 0 {
		t.Fatal("26-pin header must not include pin 27")
	}
}

func TestHeaderCopy(t *testing.T) {
	header := Header(2)
	header[0].Name = "changed"
	if Header(2)[0].Name != "3V3" {
		t.Fatal("Header must return a copy")
	}
}
