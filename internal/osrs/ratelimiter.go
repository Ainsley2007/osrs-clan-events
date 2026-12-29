package osrs

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/time/rate"
)

// RateLimiter limits hiscore requests to one per second, with bursts of up to 5.
type RateLimiter struct {
	limiter *rate.Limiter
}

// NewRateLimiter returns a RateLimiter.
func NewRateLimiter() *RateLimiter {
	return &RateLimiter{
		limiter: rate.NewLimiter(rate.Every(1*time.Second), 5),
	}
}

// Wait blocks until a request may be sent or ctx is done. If the turn of the
// request comes after ctx's deadline, it returns ErrOutOfTime at once.
func (r *RateLimiter) Wait(ctx context.Context) error {
	err := r.limiter.Wait(ctx)
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("%w: %w", ErrOutOfTime, err)
	}
	return err
}
