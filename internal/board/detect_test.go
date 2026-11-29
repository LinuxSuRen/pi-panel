package board

import "testing"

func TestParseRevisionNewStyle(t *testing.T) {
	info, ok := ParseRevision("a02082")
	if !ok {
		t.Fatal("a02082 should be recognized")
	}
	if info.Model != "Raspberry Pi 3 Model B Rev 1.2" {
		t.Fatalf("model = %q", info.Model)
	}
	if info.Revision != "A02082" {
		t.Fatalf("revision = %q", info.Revision)
	}
	if info.Processor != "BCM2837" || info.Memory != "1 GB" || info.Manufacturer != "Sony UK" {
		t.Fatalf("unexpected board facts: %+v", info)
	}
	if info.HeaderPins != 40 || len(info.Pinout) != 40 || !info.Detected {
		t.Fatalf("unexpected header: %+v", info)
	}

	four, ok := ParseRevision("0xc03111")
	if !ok {
		t.Fatal("c03111 should be recognized")
	}
	if four.Model != "Raspberry Pi 4 Model B Rev 1.1" || four.Processor != "BCM2711" {
		t.Fatalf("unexpected Pi 4: %+v", four)
	}
	if four.HeaderPins != 40 {
		t.Fatalf("Pi 4 header = %d", four.HeaderPins)
	}
}

func TestParseRevisionOldStyle(t *testing.T) {
	info, ok := ParseRevision("000e")
	if !ok {
		t.Fatal("000e should be recognized")
	}
	if info.Model != "Raspberry Pi Model B Rev 2.0" || info.Memory != "512 MB" {
		t.Fatalf("unexpected board: %+v", info)
	}
	if info.HeaderPins != 26 || len(info.Pinout) != 26 {
		t.Fatalf("unexpected 26-pin header: %+v", info)
	}

	rev1, ok := ParseRevision("0002")
	if !ok {
		t.Fatal("0002 should be recognized")
	}
	if got := pinByNumber(rev1, 26); got.BCM != 21 || got.Name != "GPIO21" {
		t.Fatalf("early rev1 pin 26 = %+v", got)
	}
	pins := PinsFor(rev1)
	found := false
	for _, pin := range pins {
		if pin.BCM == 21 && pin.Physical == 26 {
			found = true
		}
		if pin.BCM == 7 {
			t.Fatal("GPIO7 was not routed to the header on early rev1 boards")
		}
	}
	if !found {
		t.Fatal("GPIO21 was not exposed on early rev1 boards")
	}
}

func TestParseRevisionRejectsInvalid(t *testing.T) {
	for _, raw := range []string{"", "xyz", "0x", "not-a-revision"} {
		if _, ok := ParseRevision(raw); ok {
			t.Fatalf("%q should not be recognized", raw)
		}
	}
}

func pinByNumber(info Info, number int) HeaderPin {
	for _, pin := range info.Pinout {
		if pin.Number == number {
			return pin
		}
	}
	return HeaderPin{}
}
