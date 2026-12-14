package opshold

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// kyc_managed_state keys. Each is one JSON value, changed under its row lock
// (store.ManagedUpdate), so two processes never send the same alert twice.
const (
	keyWorker   = "ops:worker"             // the worker's build, start and heartbeat (WorkerState)
	keyAlerts   = "ops:hold-alerts"        // what each hold has been told (alertState)
	keyBreaker  = "ops:submission-breaker" // the lane breaker (BreakerState)
	keyWatchdog = "ops:submission-watchdog"
)

// WorkerState is the worker's own line: its build (Build), when it started, and its
// heartbeat (the Loop's tick). kyc-api's watchdog reads the heartbeat; a replay compares
// the build a job was held on with the one running now.
type WorkerState struct {
	Build     string    `json:"build"`
	StartedAt time.Time `json:"started_at"`
	BeatAt    time.Time `json:"beat_at"`
}

// BreakerState is the submission lane breaker (D6): tripped when BreakerCount holds of one
// signature come within BreakerWindow. While tripped the submission lane claims nothing
// (and only it: guardrail 1), the automatic retries wait, and hold emails are coalesced into
// the one breaker email (guardrail 3). Cleared by a person (ops-hold breaker-clear).
type BreakerState struct {
	Tripped   bool      `json:"tripped"`
	TrippedAt time.Time `json:"tripped_at,omitempty"`
	Signature string    `json:"signature,omitempty"`
	Jobs      []string  `json:"jobs,omitempty"`
	// Suppressed: holds whose own email was folded into the breaker while it was tripped.
	Suppressed int        `json:"suppressed,omitempty"`
	ClearedAt  *time.Time `json:"cleared_at,omitempty"`
	ClearedBy  string     `json:"cleared_by,omitempty"`
	ClearNote  string     `json:"clear_note,omitempty"`
}

// alertState is what each held job has been told, by job id.
type alertState struct {
	Jobs map[string]*jobAlerts `json:"jobs"`
}

type jobAlerts struct {
	AlertedAt   time.Time `json:"alerted_at"`
	Coalesced   bool      `json:"coalesced,omitempty"` // told inside the breaker's email
	RemindedAt  time.Time `json:"reminded_at,omitempty"`
	EscalatedAt time.Time `json:"escalated_at,omitempty"`
}

// watchdogState is kyc-api's outage record: one alert per outage, one "moving again" after.
type watchdogState struct {
	AlertedAt   time.Time `json:"alerted_at,omitempty"`
	Since       time.Time `json:"since,omitempty"`
	JobID       string    `json:"job_id,omitempty"`
	RecoveredAt time.Time `json:"recovered_at,omitempty"`
}

func managed(st store.Store) (store.ManagedRepository, bool) {
	r, ok := st.(store.ManagedRepository)
	return r, ok
}

func holds(st store.Store) (store.OpsHolds, error) {
	h, ok := st.(store.OpsHolds)
	if !ok {
		return nil, errors.New("this store keeps no ops holds")
	}
	return h, nil
}

// update reads key into v, lets fn change it, and writes it back, all under the row lock.
func update[T any](ctx context.Context, st store.Store, key string, fn func(*T) error) error {
	repo, ok := managed(st)
	if !ok {
		return errors.New("this store keeps no managed state")
	}
	return repo.ManagedUpdate(ctx, key, func(raw *json.RawMessage) error {
		var v T
		if len(*raw) > 0 {
			if err := json.Unmarshal(*raw, &v); err != nil {
				return err
			}
		}
		if err := fn(&v); err != nil {
			return err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		*raw = b
		return nil
	})
}

// read reads key into a T ({} when never written).
func read[T any](ctx context.Context, st store.Store, key string) (T, error) {
	var v T
	r, ok := st.(store.ManagedReader)
	if !ok {
		return v, errors.New("this store keeps no managed state")
	}
	raw, err := r.ManagedGet(ctx, key)
	if err != nil || len(raw) == 0 {
		return v, err
	}
	return v, json.Unmarshal(raw, &v)
}

// Breaker reads the lane breaker.
func Breaker(ctx context.Context, st store.Store) (BreakerState, error) {
	return read[BreakerState](ctx, st, keyBreaker)
}

// Worker reads the worker's line.
func Worker(ctx context.Context, st store.Store) (WorkerState, error) {
	return read[WorkerState](ctx, st, keyWorker)
}

var (
	buildOnce sync.Once
	buildID   string
)

// Build is this binary's identity: the first 12 hex of the sha256 of the running
// executable (the deploy builds from a git archive, so the binary carries no commit). The
// CDC map is compiled in, so a map fix changes it too. "unknown" when it cannot be read.
func Build() string {
	buildOnce.Do(func() {
		buildID = "unknown"
		path, err := os.Executable()
		if err != nil {
			return
		}
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		buildID = hex.EncodeToString(h.Sum(nil))[:12]
	})
	return buildID
}

// Pauser answers whether the submission lane is paused, from the breaker, at most every
// cacheFor (the lane asks before every claim).
type Pauser struct {
	Store    store.Store
	CacheFor time.Duration
	mu       sync.Mutex
	at       time.Time
	paused   bool
}

// Paused: only a lane that claims the submission step alone is ever paused (guardrail 1:
// never status_scan, identity, signup, schema or any other lane).
func (p *Pauser) Paused(ctx context.Context, steps []string) bool {
	if len(steps) != 1 || steps[0] != SubmissionStep {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	every := p.CacheFor
	if every <= 0 {
		every = 5 * time.Second
	}
	if !p.at.IsZero() && time.Since(p.at) < every {
		return p.paused
	}
	b, err := Breaker(ctx, p.Store)
	if err == nil {
		p.paused, p.at = b.Tripped, time.Now()
	}
	return p.paused
}
