package server

import "context"

type contextKey int

const userContextKey contextKey = iota

func contextWithUser(ctx context.Context, username string) context.Context {
	return context.WithValue(ctx, userContextKey, username)
}
