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

type retryType struct{}

// WithRetry says the context's write was tried before and seemed to fail. That
// try may have gone through with only its answer lost, and what it wrote may
// have been deleted since, so the answer the backend kept for the key is no
// proof that the write is there.
func WithRetry(ctx context.Context) context.Context {
	return context.WithValue(ctx, retryType{}, true)
}

// Retried reports what WithRetry said.
func Retried(ctx context.Context) bool {
	retried, _ := ctx.Value(retryType{}).(bool)
	return retried
}
