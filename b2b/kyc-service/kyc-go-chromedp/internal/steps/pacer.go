package steps

import (
	"context"
	"log"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
)

// Pacer gates every outbound CGP request the live session makes (a page render or
// a submit POST) — the Go counterpart of Python's process-wide cgp_limiter(), which
// wrapped every send()/get(). Hammering CDC is what earns an IP block or a
// Cloudflare wall (SOP-01), so N concurrent lanes must share one honest budget.
// A nil Pacer means "no pacing" (dev).
type Pacer func(ctx context.Context) error

// LimiterPacer builds a Pacer over the shared token-bucket limiter (Redis in
// production, so every worker process shares the budget). It waits — bounded by
// ctx — until every bucket has a token. A limiter infrastructure error fails OPEN
// (logged): an unreachable Redis must not stop every applicant mid-OTP.
func LimiterPacer(l ratelimit.Limiter, buckets []ratelimit.Bucket) Pacer {
	if l == nil || len(buckets) == 0 {
		return nil
	}
	return func(ctx context.Context) error {
		for {
			dec, err := l.Acquire(ctx, buckets...)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				log.Printf("[pacer] limiter unavailable, proceeding unpaced: %v", err)
				return nil
			}
			if dec.Allowed {
				return nil
			}
			wait := dec.RetryAfter
			if wait <= 0 {
				wait = time.Second
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	}
}

func (p Pacer) wait(ctx context.Context) error {
	if p == nil {
		return nil
	}
	return p(ctx)
}
