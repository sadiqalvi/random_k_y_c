// Package ratelimit is the KYC service's shared throttle (SOP-12 §8.3). CDC blocks
// by IP AND by access-account regardless of how many workers you run, so the limit
// must be honored across ALL workers (and customer-hosted ones) — not per-process.
//
// A submit checks several buckets at once — per CDC access-account, per egress-IP,
// and a global product-wide ceiling — and is admitted only if EVERY bucket has a
// token (all-or-nothing), so N workers sharing one Redis budget can never
// collectively trip a block. The Limiter interface has a Redis implementation
// (distributed, production) and an in-memory one (single-node dev + tests).
package ratelimit

import (
	"context"
	"time"
)

// Bucket is one token bucket: a stable Key, a sustained RatePerMin, and a Burst
// (bucket capacity — the most that can be spent in an instant).
type Bucket struct {
	Key        string
	RatePerMin int
	Burst      int
}

// Decision is the result of an Acquire.
type Decision struct {
	Allowed    bool
	RetryAfter time.Duration // when blocked, the shortest wait until a token frees
	Scope      string        // the Key of the tightest bucket that blocked (empty if allowed)
}

// Limiter admits work against one or more buckets atomically.
type Limiter interface {
	// Acquire takes one token from EVERY bucket atomically. If any bucket lacks a
	// token, none are consumed, Allowed is false, Scope names the blocking bucket,
	// and RetryAfter is how long until that bucket refills one token.
	Acquire(ctx context.Context, buckets ...Bucket) (Decision, error)
	Close() error
}

// refill returns tokens available now given a stored (tokens, lastRefillUnixNano)
// and the bucket params, plus the new lastRefill timestamp to persist.
func refill(tokens float64, lastNano int64, b Bucket, now time.Time) (float64, int64) {
	if b.Burst <= 0 {
		b.Burst = b.RatePerMin
	}
	perSec := float64(b.RatePerMin) / 60.0
	last := time.Unix(0, lastNano)
	if lastNano == 0 {
		return float64(b.Burst), now.UnixNano()
	}
	elapsed := now.Sub(last).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	tokens += elapsed * perSec
	if max := float64(b.Burst); tokens > max {
		tokens = max
	}
	return tokens, now.UnixNano()
}

// retryAfter is how long until one token accrues at the bucket's rate.
func retryAfter(b Bucket) time.Duration {
	if b.RatePerMin <= 0 {
		return time.Minute
	}
	return time.Duration(float64(time.Minute) / float64(b.RatePerMin))
}
