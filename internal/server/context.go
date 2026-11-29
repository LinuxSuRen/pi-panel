package server

import (
	"context"

	"github.com/LinuxSuRen/pi-panel/internal/auth"
)

type contextKey int

const identityContextKey contextKey = iota

func contextWithIdentity(ctx context.Context, identity auth.Identity) context.Context {
	return context.WithValue(ctx, identityContextKey, identity)
}

func identityFromContext(ctx context.Context) auth.Identity {
	identity, _ := ctx.Value(identityContextKey).(auth.Identity)
	return identity
}
