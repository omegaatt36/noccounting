// Package idempotency carries the name of one logical write from the request that
// asked for it down to the backend call that performs it.
package idempotency

import "context"

type keyType struct{}

// WithKey names the write the context leads to: the same key sent twice means
// the same write, so the backend may answer the second with the first one's result.
func WithKey(ctx context.Context, key string) context.Context {
	if key == "" {
		return ctx
	}
	return context.WithValue(ctx, keyType{}, key)
}

// Key is the name WithKey gave, or empty when the write has none.
func Key(ctx context.Context) string {
	key, _ := ctx.Value(keyType{}).(string)
	return key
}
