//go:build !linux && (!darwin || !cgo)

package bluetooth

import (
	"context"
	"errors"
	"testing"
)

func TestUnavailableAdapter(t *testing.T) {
	controller := NewController()
	if _, err := controller.Scan(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("scan error = %v", err)
	}
	if _, err := controller.Status(context.Background(), Device{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("status error = %v", err)
	}
}
