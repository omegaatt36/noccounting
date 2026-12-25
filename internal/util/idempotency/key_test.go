package idempotency_test

import (
	"context"
	"testing"

	"github.com/omegaatt36/noccounting/internal/util/idempotency"
)

func TestKey(t *testing.T) {
	t.Run("returns the key the context was given", func(t *testing.T) {
		ctx := idempotency.WithKey(context.Background(), "form-1")
		if got := idempotency.Key(ctx); got != "form-1" {
			t.Fatalf("Key() = %q, want %q", got, "form-1")
		}
	})

	t.Run("is empty for a context without one", func(t *testing.T) {
		if got := idempotency.Key(context.Background()); got != "" {
			t.Fatalf("Key() = %q, want empty", got)
		}
	})

	t.Run("an empty key leaves the context unnamed", func(t *testing.T) {
		parent := idempotency.WithKey(context.Background(), "outer")
		if got := idempotency.Key(idempotency.WithKey(parent, "")); got != "outer" {
			t.Fatalf("Key() = %q, want %q", got, "outer")
		}
	})
}

func TestRetried(t *testing.T) {
	ctx := idempotency.WithKey(context.Background(), "form-1")
	if idempotency.Retried(ctx) {
		t.Error("Retried() = true for a first try")
	}
	retry := idempotency.WithRetry(ctx)
	if !idempotency.Retried(retry) || idempotency.Key(retry) != "form-1" {
		t.Errorf("Retried() = %v under key %q, want true under the same key", idempotency.Retried(retry), idempotency.Key(retry))
	}
}
