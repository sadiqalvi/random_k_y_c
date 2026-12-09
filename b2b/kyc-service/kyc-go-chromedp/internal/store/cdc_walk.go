package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

type CDCWalkStore interface {
	RecordCDCWalkObservation(context.Context, cdcmap.Observation) error
}
type CDCWalkState struct {
	Day    string `json:"day"`
	Status string `json:"status"` // RUNNING, COMPLETED, FAILED, or RETRY (CDC's portal was down)
	// RetryAt: when a RETRY walk runs again; Retries: how many times today
	// (MaxCDCWalkRetries). Owner, 2026-11-12: "if the portal is not working then we
	// need to do the flow test after a little while (not within the deepseek peak time)".
	RetryAt time.Time `json:"retry_at,omitempty"`
	Retries int       `json:"retries,omitempty"`
	// Skipped: test accounts (by fingerprint) whose login failed while the portal
	// was up, and when to try each alone again; SkipTries counts those tries today
	// (owner, 2026-11-12: "login failure should skip it for a few hours").
	Skipped   map[string]time.Time `json:"skipped,omitempty"`
	SkipTries map[string]int       `json:"skip_tries,omitempty"`
}

// MaxCDCWalkRetries bounds the portal-down retries in a day, and MaxCDCSkipTries
// the tries of one account whose login fails: the once-a-day claim exists so a
// restart cannot hammer CDC's login (below), and retries keep to that.
const (
	MaxCDCWalkRetries = 3
	MaxCDCSkipTries   = 2
)

// ClaimCDCWalk reserves once per Karachi day at/after 04:00. Crashes consume
// today's reservation: restarting must not hammer login or replay a missed day.
func ClaimCDCWalk(ctx context.Context, repo ManagedRepository, now time.Time) (bool, error) {
	local := now.In(time.FixedZone("Asia/Karachi", 5*3600))
	if local.Hour() < 4 {
		return false, nil
	}
	day := local.Format("2006-01-02")
	claimed := false
	err := repo.ManagedUpdate(ctx, "cdc:readonly-walk", func(raw *json.RawMessage) error {
		var state CDCWalkState
		if json.Unmarshal(*raw, &state) != nil {
			return errors.New("invalid CDC walk state")
		}
		if state.Day == day && state.Status == "RETRY" && !now.Before(state.RetryAt) {
			state.Status = "RUNNING" // the portal-down retry (RetryCDCWalk)
			b, _ := json.Marshal(state)
			*raw = b
			claimed = true
			return nil
		}
		if state.Day >= day {
			return nil
		}
		state = CDCWalkState{Day: day, Status: "RUNNING"}
		b, _ := json.Marshal(state)
		*raw = b
		claimed = true
		return nil
	})
	return claimed, err
}
func FinishCDCWalk(ctx context.Context, repo ManagedRepository, now time.Time, success bool) error {
	day := now.In(time.FixedZone("Asia/Karachi", 5*3600)).Format("2006-01-02")
	return repo.ManagedUpdate(ctx, "cdc:readonly-walk", func(raw *json.RawMessage) error {
		var state CDCWalkState
		if json.Unmarshal(*raw, &state) != nil {
			return errors.New("invalid CDC walk state")
		}
		if state.Day != day || state.Status != "RUNNING" {
			return ErrConflict
		}
		state.Status, state.RetryAt = "FAILED", time.Time{}
		if success {
			state.Status = "COMPLETED"
		}
		b, _ := json.Marshal(state)
		*raw = b
		return nil
	})
}
func (m *Memory) RecordCDCWalkObservation(_ context.Context, o cdcmap.Observation) error {
	if err := o.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.cdcMapsLocked().versions[o.Version]
	if !ok {
		return ErrNotFound
	}
	s, err := cdcmap.DecodeArtifact(raw)
	if err != nil {
		return err
	}
	changes, err := cdcmap.Detect(s, o)
	if err != nil {
		return err
	}
	state := m.cdcWatchLocked()
	evidence, _ := json.Marshal(o)
	state.observations = append(state.observations, evidence)
	state.records = append(state.records, memoryCDCObservation{o: o, at: m.now().UTC()})
	if len(changes) > 0 {
		key := cdcmap.ChangeID(o.Version, o.Page, changes)
		state.changes[key] = cdcChangeRecord{version: o.Version, page: o.Page, blocking: cdcmap.AnyBlocking(changes), list: changes, created: m.now().UTC()}
	}
	return nil
}
func (p *Postgres) RecordCDCWalkObservation(ctx context.Context, o cdcmap.Observation) error {
	if err := o.Validate(); err != nil {
		return err
	}
	s, err := p.LoadCDCMap(ctx, o.Version)
	if err != nil {
		return err
	}
	changes, err := cdcmap.Detect(s, o)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	evidence, _ := json.Marshal(o)
	if _, err = tx.Exec(ctx, `INSERT INTO kyc_cdc_observations(map_version,page,evidence) VALUES($1,$2,$3::jsonb)`, o.Version, o.Page, evidence); err != nil {
		return err
	}
	if len(changes) > 0 {
		raw, _ := json.Marshal(changes)
		if _, err = tx.Exec(ctx, `INSERT INTO kyc_cdc_changes(id,map_version,page,changes,blocking) VALUES($1,$2,$3,$4::jsonb,$5) ON CONFLICT(id) DO UPDATE SET resolved_at=NULL`, cdcmap.ChangeID(o.Version, o.Page, changes), o.Version, o.Page, raw, cdcmap.AnyBlocking(changes)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// RetryCDCWalk: today's walk stopped because CDC's portal did not load. It runs
// again at `at` (the caller keeps it off DeepSeek's peak), up to
// MaxCDCWalkRetries times a day; after that the day is FAILED. It reports
// whether a retry was booked.
func RetryCDCWalk(ctx context.Context, repo ManagedRepository, claimed, at time.Time) (bool, error) {
	day := claimed.In(time.FixedZone("Asia/Karachi", 5*3600)).Format("2006-01-02")
	booked := false
	err := repo.ManagedUpdate(ctx, "cdc:readonly-walk", func(raw *json.RawMessage) error {
		var state CDCWalkState
		if json.Unmarshal(*raw, &state) != nil {
			return errors.New("invalid CDC walk state")
		}
		if state.Day != day || state.Status != "RUNNING" {
			return ErrConflict
		}
		state.Status = "FAILED"
		if state.Retries < MaxCDCWalkRetries {
			state.Status, state.RetryAt, booked = "RETRY", at, true
			state.Retries++
		}
		b, _ := json.Marshal(state)
		*raw = b
		return nil
	})
	return booked, err
}

// SkipCDCTestAccount: one test account's login failed while the portal was up.
// It is tried alone again at `at`, at most MaxCDCSkipTries times a day; countTry
// is false when the try did not happen (the portal was down then). It returns
// the account's tries so far and whether another try was booked.
func SkipCDCTestAccount(ctx context.Context, repo ManagedRepository, fingerprint string, at time.Time, countTry bool) (int, bool, error) {
	tries, booked := 0, false
	err := repo.ManagedUpdate(ctx, "cdc:readonly-walk", func(raw *json.RawMessage) error {
		var state CDCWalkState
		if json.Unmarshal(*raw, &state) != nil {
			return errors.New("invalid CDC walk state")
		}
		if state.Skipped == nil {
			state.Skipped = map[string]time.Time{}
		}
		if state.SkipTries == nil {
			state.SkipTries = map[string]int{}
		}
		if countTry {
			state.SkipTries[fingerprint]++
		}
		tries = state.SkipTries[fingerprint]
		if tries < MaxCDCSkipTries {
			state.Skipped[fingerprint], booked = at, true
		}
		b, _ := json.Marshal(state)
		*raw = b
		return nil
	})
	return tries, booked, err
}

// ClaimSkippedCDCAccounts takes the skipped test accounts whose time has come,
// when no walk is running. Taken accounts leave the list: a crash does not
// retry them (the once-a-day rule above).
func ClaimSkippedCDCAccounts(ctx context.Context, repo ManagedRepository, now time.Time) ([]string, error) {
	var due []string
	err := repo.ManagedUpdate(ctx, "cdc:readonly-walk", func(raw *json.RawMessage) error {
		var state CDCWalkState
		if json.Unmarshal(*raw, &state) != nil {
			return errors.New("invalid CDC walk state")
		}
		if state.Status == "RUNNING" || len(state.Skipped) == 0 {
			return nil
		}
		for fp, at := range state.Skipped {
			if !now.Before(at) {
				due = append(due, fp)
				delete(state.Skipped, fp)
			}
		}
		if len(due) == 0 {
			return nil
		}
		b, _ := json.Marshal(state)
		*raw = b
		return nil
	})
	return due, err
}
