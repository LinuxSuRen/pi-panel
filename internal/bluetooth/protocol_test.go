package bluetooth

import (
	"context"
	"errors"
	"testing"
)

type testWire struct {
	events chan []byte
	write  func([]byte) error
}

func (w *testWire) Write(p []byte) error         { return w.write(p) }
func (w *testWire) Notifications() <-chan []byte { return w.events }
func (w *testWire) Close() error                 { return nil }

func TestPowerCommandAndFragmentedResponse(t *testing.T) {
	identity := append([]byte{0xfa}, []byte("12345678")...)
	identity = append(identity, []byte{1, 2, 3, 4, 5, 6}...)
	wire := &testWire{events: make(chan []byte, 4)}
	session, err := newFanSession(wire, identity)
	if err != nil {
		t.Fatal(err)
	}
	session.sessionKey = make([]byte, 16)
	wire.write = func(frame []byte) error {
		plain, err := openMessage(session.sessionKey, frame[5:len(frame)-1])
		if err != nil {
			return err
		}
		if plain[0] != 4 {
			t.Fatalf("unexpected command %d", plain[0])
		}
		appliance := plain[6 : len(plain)-1]
		if appliance[9] != 2 || appliance[14] != 1 || appliance[18] != 0x80 || appliance[24] != 0xff {
			t.Fatalf("incorrect power command: %x", appliance)
		}
		status := make([]byte, 26)
		status[4], status[23] = 1, 2
		reply := applianceFrame(2, status)
		biz := append([]byte{0x20, byte(len(reply) + 4), 0}, reply...)
		biz = append(biz, negativeSum(biz))
		security := append([]byte{4, 1, byte(len(biz))}, biz...)
		encrypted, err := seal(session.sessionKey, security)
		if err != nil {
			return err
		}
		packet := append([]byte{0xaa, 0x55, byte(len(encrypted) + 4), 1, 3}, encrypted...)
		packet = append(packet, negativeSum(packet[2:]))
		wire.events <- packet[:1]
		wire.events <- packet[1:12]
		wire.events <- packet[12:]
		return nil
	}
	status, err := session.setPower(context.Background(), 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Power || status.Subtype != 2 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if _, err := session.setPower(context.Background(), 99, true); err == nil {
		t.Fatal("unsupported subtype accepted")
	}
}

func TestReceiveRejectsBadChecksum(t *testing.T) {
	wire := &testWire{events: make(chan []byte, 1)}
	session, err := newFanSession(wire, append([]byte{0xfa}, make([]byte, 14)...))
	if err != nil {
		t.Fatal(err)
	}
	wire.events <- []byte{0xaa, 0x55, 4, 1, 2, 0}
	if _, _, err = session.receive(context.Background()); err == nil {
		t.Fatal("bad checksum accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err = session.receive(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel = %v", err)
	}
}
