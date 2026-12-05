//go:build linux || (darwin && cgo)

package bluetooth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAdvertisement(t *testing.T) {
	payload := append([]byte{1}, []byte("12345678FA0001")...)
	payload = append(payload, []byte{1, 2, 3, 4, 6, 5, 4, 3, 2, 1, 0}...)
	serial, mac := advertisement(payload)
	if serial != "12345678FA0001" || mac != "010203040506" {
		t.Fatalf("advertisement = %q %q", serial, mac)
	}
	if serial, mac := advertisement(payload[:15]); serial != "12345678FA0001" || mac != "" {
		t.Fatalf("serial-only advertisement = %q %q", serial, mac)
	}
	payload[9] = 'D'
	if serial, _ := advertisement(payload); serial != "" {
		t.Fatal("non-fan serial accepted")
	}
	copy(payload[9:11], "AC")
	if serial, _ := advertisement(payload); serial != "12345678AC0001" {
		t.Fatalf("air conditioner serial = %q", serial)
	}
	if serial, mac := advertisement([]byte{1, 2, 3, 4, 6, 5, 4, 3, 2, 1, 0}); serial != "" || mac != "010203040506" {
		t.Fatalf("address-only advertisement = %q %q", serial, mac)
	}
}

func TestBusyAdapterHonorsCancellation(t *testing.T) {
	n := &native{gate: make(chan struct{}, 1)}
	n.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := n.Status(ctx, Device{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("status error = %v", err)
	}
	if _, err := n.Scan(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("scan error = %v", err)
	}
}
