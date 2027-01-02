package osrs

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestRateLimiterTellsWhenThereIsNoTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limiter := NewRateLimiter()
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		for i := range 6 {
			if err := limiter.Wait(ctx); err != nil {
				t.Fatalf("request %d: %v", i, err)
			}
		}
		if err := limiter.Wait(ctx); !errors.Is(err, ErrOutOfTime) || ctx.Err() != nil {
			t.Errorf("Wait() = %v with context error %v, want ErrOutOfTime before the deadline", err, ctx.Err())
		}
		cancel()
		if err := limiter.Wait(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, ErrOutOfTime) {
			t.Errorf("Wait() after a cancel = %v, want context.Canceled", err)
		}
	})
}
