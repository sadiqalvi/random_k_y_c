package ratelimit

import (
	"context"
	"testing"
	"time"
)

func fixedClock(start time.Time) (*Memory, *time.Time) {
	m := NewMemory()
	t := start
	m.nowFunc = func() time.Time { return t }
	return m, &t
}

func TestMemory_BurstThenBlock(t *testing.T) {
	m, _ := fixedClock(time.Unix(1000, 0))
	b := Bucket{Key: "acct:A", RatePerMin: 60, Burst: 3}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		d, _ := m.Acquire(ctx, b)
		if !d.Allowed {
			t.Fatalf("token %d should be allowed", i)
		}
	}
	d, _ := m.Acquire(ctx, b)
	if d.Allowed {
		t.Fatal("4th within burst should be blocked")
	}
	if d.Scope != "acct:A" {
		t.Fatalf("scope = %q", d.Scope)
	}
	if d.RetryAfter != time.Second { // 60/min => 1 token/sec
		t.Fatalf("retryAfter = %v, want 1s", d.RetryAfter)
	}
}

func TestMemory_RefillOverTime(t *testing.T) {
	m, clk := fixedClock(time.Unix(2000, 0))
	b := Bucket{Key: "ip:1.2.3.4", RatePerMin: 60, Burst: 1}
	ctx := context.Background()
	if d, _ := m.Acquire(ctx, b); !d.Allowed {
		t.Fatal("first allowed")
	}
	if d, _ := m.Acquire(ctx, b); d.Allowed {
		t.Fatal("second blocked (burst 1)")
	}
	*clk = clk.Add(1 * time.Second) // one token refills
	if d, _ := m.Acquire(ctx, b); !d.Allowed {
		t.Fatal("after 1s should be allowed again")
	}
}

func TestMemory_AllOrNothing(t *testing.T) {
	m, _ := fixedClock(time.Unix(3000, 0))
	ctx := context.Background()
	acct := Bucket{Key: "acct:A", RatePerMin: 60, Burst: 5}
	ip := Bucket{Key: "ip:x", RatePerMin: 60, Burst: 1}

	// First multi-bucket acquire spends 1 from each.
	if d, _ := m.Acquire(ctx, acct, ip); !d.Allowed {
		t.Fatal("first allowed")
	}
	// ip is now empty; a second acquire must be blocked AND must NOT have spent
	// another acct token.
	d, _ := m.Acquire(ctx, acct, ip)
	if d.Allowed || d.Scope != "ip:x" {
		t.Fatalf("want block on ip:x, got %+v", d)
	}
	// acct should still have 4 tokens (5 - 1), so 4 acct-only acquires pass.
	for i := 0; i < 4; i++ {
		if d, _ := m.Acquire(ctx, acct); !d.Allowed {
			t.Fatalf("acct token %d should remain (all-or-nothing must not have spent it)", i)
		}
	}
	if d, _ := m.Acquire(ctx, acct); d.Allowed {
		t.Fatal("acct now exhausted")
	}
}

func TestMemory_EmptyBucketsAllowed(t *testing.T) {
	m := NewMemory()
	if d, _ := m.Acquire(context.Background()); !d.Allowed {
		t.Fatal("no buckets => allow")
	}
}
