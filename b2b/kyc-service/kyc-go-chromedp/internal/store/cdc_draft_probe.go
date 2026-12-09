package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The weekly draft probe's record (Phase B2, 2026-12-07; owner H13, HOSTED_ROADMAP.md
// Step 5; steps/draft_probe_weekly.go): the Karachi week it last ran in, how that run
// ended, what it found, and whether automated runs are paused for the owner. One row
// in kyc_managed_state, as the nightly walk's (cdc_walk.go).
const cdcDraftProbeKey = "cdc:draft-probe-weekly"

// Draft probe outcomes.
const (
	DraftProbeRunning     = "RUNNING"
	DraftProbeCompleted   = "COMPLETED"    // every draft restored, nothing differs from the map
	DraftProbeDrift       = "DRIFT"        // every draft restored; CDC's answers differ from the map
	DraftProbeFailed      = "FAILED"       // did not run to the end; nothing left changed
	DraftProbeNotRestored = "NOT_RESTORED" // a draft may be left on CDC; the sealed copy is kept
)

// DraftProbeSlot is when the weekly probe may start: on Day, from Minute (minutes
// after midnight, Karachi) for Window. A start missed in the window waits for the next
// week, as a missed night's walk is not replayed (ClaimCDCWalk).
type DraftProbeSlot struct {
	Day    time.Weekday
	Minute int
	Window time.Duration
}

var karachi = time.FixedZone("Asia/Karachi", 5*3600)

// Open: now is inside the slot.
func (s DraftProbeSlot) Open(now time.Time) bool {
	local := now.In(karachi)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, s.Minute, 0, 0, karachi)
	return local.Weekday() == s.Day && !local.Before(start) && local.Before(start.Add(s.Window))
}

// KarachiWeek is the ISO week of t in Karachi ("2026-W50"); it sorts as text.
func KarachiWeek(t time.Time) string {
	y, w := t.In(karachi).ISOWeek()
	return fmt.Sprintf("%04d-W%02d", y, w)
}

// CDCDraftProbeState is the record. Drift holds CDC's structure and codes only (page
// and item ids, required or not), never a typed value or a CNIC.
type CDCDraftProbeState struct {
	Week      string    `json:"week,omitempty"`
	Status    string    `json:"status,omitempty"`
	Account   string    `json:"account,omitempty"` // the test account's fingerprint
	StartedAt time.Time `json:"started_at,omitzero"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	Restored  string    `json:"restored,omitempty"`
	Drift     []string  `json:"drift,omitempty"`
	Note      string    `json:"note,omitempty"`
	// Paused: why automated runs stopped. Only the owner clears it
	// (ResumeCDCDraftProbe, `draft-probe -mode weekly-resume`).
	Paused   string    `json:"paused,omitempty"`
	PausedAt time.Time `json:"paused_at,omitzero"`
}

// Holds: this run is on the account now, inside its budget. The nightly walk skips
// such an account (steps.probeHolds): a reading taken mid-probe is the probe's draft,
// not CDC's change.
func (s CDCDraftProbeState) Holds(fingerprint string, now time.Time, budget time.Duration) bool {
	return s.Status == DraftProbeRunning && s.Account == fingerprint && now.Before(s.StartedAt.Add(budget))
}

func updateDraftProbe(ctx context.Context, repo ManagedRepository, fn func(*CDCDraftProbeState) error) error {
	return repo.ManagedUpdate(ctx, cdcDraftProbeKey, func(raw *json.RawMessage) error {
		var st CDCDraftProbeState
		if json.Unmarshal(*raw, &st) != nil {
			return errors.New("invalid draft probe state")
		}
		if err := fn(&st); err != nil {
			return err
		}
		b, _ := json.Marshal(st)
		*raw = b
		return nil
	})
}

// LoadCDCDraftProbe reads the record, without a write when the store can.
func LoadCDCDraftProbe(ctx context.Context, repo ManagedRepository) (CDCDraftProbeState, error) {
	var st CDCDraftProbeState
	if r, ok := repo.(ManagedReader); ok {
		raw, err := r.ManagedGet(ctx, cdcDraftProbeKey)
		if err != nil {
			return st, err
		}
		if json.Unmarshal(raw, &st) != nil {
			return st, errors.New("invalid draft probe state")
		}
		return st, nil
	}
	err := updateDraftProbe(ctx, repo, func(s *CDCDraftProbeState) error { st = *s; return nil })
	return st, err
}

// ClaimCDCDraftProbe reserves this week's run once, inside the slot, unless the owner
// has not cleared a pause. A crash uses up the week (a restart must not sign in to CDC
// again); the start's restore (steps.weeklyProbeStart) finishes what it left.
func ClaimCDCDraftProbe(ctx context.Context, repo ManagedRepository, now time.Time, slot DraftProbeSlot, fingerprint string) (bool, error) {
	if !slot.Open(now) {
		return false, nil
	}
	week := KarachiWeek(now)
	claimed := false
	err := updateDraftProbe(ctx, repo, func(st *CDCDraftProbeState) error {
		if st.Paused != "" || st.Week >= week {
			return nil
		}
		*st = CDCDraftProbeState{Week: week, Status: DraftProbeRunning, Account: fingerprint, StartedAt: now.UTC()}
		claimed = true
		return nil
	})
	return claimed, err
}

// FinishCDCDraftProbe records how the claimed run ended; a pause reason stops the
// next weeks until the owner resumes.
func FinishCDCDraftProbe(ctx context.Context, repo ManagedRepository, now time.Time, fingerprint string, end CDCDraftProbeState) error {
	return updateDraftProbe(ctx, repo, func(st *CDCDraftProbeState) error {
		if st.Status != DraftProbeRunning || st.Account != fingerprint {
			return ErrConflict
		}
		st.Status, st.EndedAt, st.Restored, st.Drift, st.Note = end.Status, now.UTC(), end.Restored, end.Drift, end.Note
		if end.Paused != "" {
			st.Paused, st.PausedAt = end.Paused, now.UTC()
		}
		return nil
	})
}

// PauseCDCDraftProbe stops automated runs outside a claimed run (the start's restore).
func PauseCDCDraftProbe(ctx context.Context, repo ManagedRepository, now time.Time, why string) error {
	return updateDraftProbe(ctx, repo, func(st *CDCDraftProbeState) error {
		if st.Paused == "" {
			st.Paused, st.PausedAt = why, now.UTC()
		}
		return nil
	})
}

// ResumeCDCDraftProbe is the owner's: automated runs may start again next slot.
func ResumeCDCDraftProbe(ctx context.Context, repo ManagedRepository) error {
	return updateDraftProbe(ctx, repo, func(st *CDCDraftProbeState) error {
		st.Paused, st.PausedAt = "", time.Time{}
		return nil
	})
}

// RecoverCDCDraftProbe marks a run the worker stopped in the middle of: RUNNING at a
// start is a run that never finished. It reports whether there was one.
func RecoverCDCDraftProbe(ctx context.Context, repo ManagedRepository, now time.Time) (bool, error) {
	was := false
	err := updateDraftProbe(ctx, repo, func(st *CDCDraftProbeState) error {
		if st.Status != DraftProbeRunning {
			return nil
		}
		was = true
		st.Status, st.EndedAt, st.Note = DraftProbeFailed, now.UTC(), "the worker stopped during the run"
		return nil
	})
	return was, err
}

// LoadCDCWalkState reads the nightly walk's record (cdc_walk.go), without a write when
// the store can: the weekly probe waits while the walk runs or has a retry booked.
func LoadCDCWalkState(ctx context.Context, repo ManagedRepository) (CDCWalkState, error) {
	var st CDCWalkState
	if r, ok := repo.(ManagedReader); ok {
		raw, err := r.ManagedGet(ctx, "cdc:readonly-walk")
		if err != nil {
			return st, err
		}
		if json.Unmarshal(raw, &st) != nil {
			return st, errors.New("invalid CDC walk state")
		}
		return st, nil
	}
	err := repo.ManagedUpdate(ctx, "cdc:readonly-walk", func(raw *json.RawMessage) error {
		if json.Unmarshal(*raw, &st) != nil {
			return errors.New("invalid CDC walk state")
		}
		return nil
	})
	return st, err
}
