package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/LinuxSuRen/pi-panel/internal/bluetooth"
)

func TestBluetoothPairingPromptCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pairing := &bluetoothPairing{state: "pairing"}
	done := make(chan error, 1)
	go func() {
		_, err := pairing.request(ctx, bluetooth.PairingPrompt{Kind: "confirm", Passkey: "000123"})
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		pairing.mu.Lock()
		pending := pairing.reply != nil
		pairing.mu.Unlock()
		if pending {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("confirmation not requested")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("request error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled pairing did not unblock")
	}
}
