//go:build !linux && (!darwin || !cgo)

package bluetooth

import "context"

type unavailable struct{}

func NewController() Controller { return unavailable{} }

func (unavailable) Scan(context.Context) ([]Candidate, error) {
	return nil, ErrUnavailable
}

func (unavailable) Status(context.Context, Device) (bool, error) {
	return false, ErrUnavailable
}

func (unavailable) SetPower(context.Context, Device, bool) (bool, error) {
	return false, ErrUnavailable
}
