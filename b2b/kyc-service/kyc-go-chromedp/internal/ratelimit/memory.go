package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Memory is a single-process Limiter for dev and tests. It has the same
// all-or-nothing semantics as the Redis limiter but does NOT coordinate across
// processes — use Redis in production where many workers share one budget.
type Memory struct {
	mu      sync.Mutex
	state   map[string]*bucketState
	nowFunc func() time.Time
}

type bucketState struct {
	tokens   float64
	lastNano int64
}

// NewMemory returns an empty in-memory limiter.
func NewMemory() *Memory {
	return &Memory{state: map[string]*bucketState{}, nowFunc: time.Now}
}

func (m *Memory) Acquire(_ context.Context, buckets ...Bucket) (Decision, error) {
	if len(buckets) == 0 {
		return Decision{Allowed: true}, nil
	}
	now := m.nowFunc()
	m.mu.Lock()
	defer m.mu.Unlock()

	// Phase 1: refill all and find any that cannot afford a token (all-or-nothing).
	refilled := make([]float64, len(buckets))
	stamps := make([]int64, len(buckets))
	for i, b := range buckets {
		s := m.state[b.Key]
		if s == nil {
			s = &bucketState{}
			m.state[b.Key] = s
		}
		tok, stamp := refill(s.tokens, s.lastNano, b, now)
		refilled[i], stamps[i] = tok, stamp
		if tok < 1 {
			// Persist the refill (time advanced) but consume nothing.
			for j := 0; j <= i; j++ {
				st := m.state[buckets[j].Key]
				st.tokens, st.lastNano = refilled[j], stamps[j]
			}
			return Decision{Allowed: false, RetryAfter: retryAfter(b), Scope: b.Key}, nil
		}
	}
	// Phase 2: every bucket can pay — consume one token from each.
	for i, b := range buckets {
		s := m.state[b.Key]
		s.tokens = refilled[i] - 1
		s.lastNano = stamps[i]
	}
	return Decision{Allowed: true}, nil
}

func (m *Memory) Close() error { return nil }
