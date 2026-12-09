package worker

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Lane is ONE CDC portal page's dedicated worker group: its own goroutines, its
// own job timeout, claiming only its own steps.
//
// Why lanes: with a single shared pool (2 goroutines for every step), one hung
// page — an OTP send CDC never answered, a render that never finished — held a
// worker, and two such jobs froze the whole service: every other page, and every
// other applicant, sat PENDING. A lane can only block itself.
//
// Lanes do NOT give a page its own CDC login. One applicant = one CDC account =
// one APEX session = one browser; every lane borrows that same browser through the
// session lease (steps.BrowserIdentitySessionProvider.GetOrOpen), which lets
// exactly one job drive it at a time. Separate logins per page would fight each
// other over the same account (and pay Cloudflare/reCAPTCHA each time).
type Lane struct {
	Name       string             // e.g. "page-50-identity"
	Page       string             // the CDC page(s) it drives, for logs/docs
	Handlers   map[string]Handler // step -> handler; the lane claims exactly these steps
	Workers    int                // goroutines (default 1); env KYC_LANE_<NAME>_WORKERS
	JobTimeout time.Duration      // per-job deadline; env KYC_LANE_<NAME>_TIMEOUT
}

// envKey turns a lane name into its env prefix: "page-50-identity" ->
// "KYC_LANE_PAGE_50_IDENTITY".
func (l Lane) envKey() string {
	up := strings.ToUpper(l.Name)
	up = strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(up)
	return "KYC_LANE_" + up
}

// NewLanePool builds the Pool for one lane from a base config (poll/backoff/reaper
// settings shared by all lanes).
func NewLanePool(st store.Store, lane Lane, base Config, hb Heartbeater) *Pool {
	reg := NewRegistry()
	for step, h := range lane.Handlers {
		reg.Register(step, h)
	}
	cfg := base
	cfg.Name = lane.Name
	cfg.Steps = reg.Steps()
	cfg.Concurrency = lane.Workers
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	if lane.JobTimeout > 0 {
		cfg.JobTimeout = lane.JobTimeout
	}
	key := lane.envKey()
	if v, err := strconv.Atoi(os.Getenv(key + "_WORKERS")); err == nil && v > 0 {
		cfg.Concurrency = v
	}
	if d, err := time.ParseDuration(os.Getenv(key + "_TIMEOUT")); err == nil && d > 0 {
		cfg.JobTimeout = d
	}
	return New(st, reg, cfg, hb)
}

// BuildLanePools builds one pool per lane. Only the first runs the stale-claim
// reaper (it is one global UPDATE; running it once per lane is pure load). It
// panics if two lanes claim the same step — that would recreate exactly the
// cross-page contention lanes exist to remove.
func BuildLanePools(st store.Store, lanes []Lane, base Config, hb Heartbeater) []*Pool {
	owner := map[string]string{}
	pools := make([]*Pool, 0, len(lanes))
	for i, l := range lanes {
		for step := range l.Handlers {
			if prev, dup := owner[step]; dup {
				panic(fmt.Sprintf("worker: step %q is claimed by two lanes (%s, %s)", step, prev, l.Name))
			}
			owner[step] = l.Name
		}
		cfg := base
		cfg.DisableReaper = i > 0
		pools = append(pools, NewLanePool(st, l, cfg, hb))
	}
	return pools
}

// CoveredSteps lists every step some lane claims (sorted) — for a startup check
// that the API cannot accept a job no lane will ever run.
func CoveredSteps(pools []*Pool) []string {
	var out []string
	for _, p := range pools {
		out = append(out, p.Steps()...)
	}
	sort.Strings(out)
	return out
}

// RunLanes runs every pool until ctx ends.
func RunLanes(ctx context.Context, pools []*Pool) {
	var wg sync.WaitGroup
	for _, p := range pools {
		wg.Add(1)
		go func(p *Pool) { defer wg.Done(); p.Run(ctx) }(p)
	}
	wg.Wait()
}

// Describe is a one-line-per-lane summary for startup logs.
func Describe(pools []*Pool) string {
	var b strings.Builder
	for _, p := range pools {
		fmt.Fprintf(&b, "\n  lane %-26s workers=%d timeout=%-6s steps=%v", p.Name(), p.Concurrency(), p.cfg.JobTimeout, p.Steps())
	}
	return b.String()
}
