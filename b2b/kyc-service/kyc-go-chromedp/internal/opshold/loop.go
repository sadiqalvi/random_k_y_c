package opshold

import (
	"context"
	"encoding/json"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Loop is kyc-worker's half of the hold: it tells the team about each new hold (D7, at
// once: the worker nudges it on every hold), trips the lane breaker (D6), makes the
// automatic retries of CDC being down (D1), finishes the replays the team asked for (D9),
// sends the 4-hour reminders and the 24-hour escalations (D7), and writes the worker's
// heartbeat kyc-api's watchdog reads. One Loop per worker process.
type Loop struct {
	Store store.Store
	// Send emails the team (KYC_REPAIR_OWNER_EMAIL); nil only logs.
	Send  func(ctx context.Context, subject, text string) error
	Logf  func(format string, a ...any)
	Now   func() time.Time
	Every time.Duration // default 30 s
	Build string        // this worker's build (Build())

	once  sync.Once
	nudge chan struct{}
}

func (l *Loop) init() { l.once.Do(func() { l.nudge = make(chan struct{}, 1) }) }

func (l *Loop) now() time.Time {
	if l.Now != nil {
		return l.Now().UTC()
	}
	return time.Now().UTC()
}

func (l *Loop) logf(format string, a ...any) {
	if l.Logf != nil {
		l.Logf(format, a...)
		return
	}
	log.Printf(format, a...)
}

// Nudge asks for a tick now (the worker calls it on every hold). Never blocks.
func (l *Loop) Nudge() {
	l.init()
	select {
	case l.nudge <- struct{}{}:
	default:
	}
}

// Run records the worker's build and start, then ticks every Every, or at once when
// nudged, until ctx ends.
func (l *Loop) Run(ctx context.Context) {
	l.init()
	every := l.Every
	if every <= 0 {
		every = 30 * time.Second
	}
	start := l.now()
	if err := update(ctx, l.Store, keyWorker, func(w *WorkerState) error {
		w.Build, w.StartedAt, w.BeatAt = l.Build, start, start
		return nil
	}); err != nil {
		l.logf("[ops-hold] worker line not written: %v", err)
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		l.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-l.nudge:
		}
	}
}

// Tick does one round. Each part is best effort: a failure is logged and the next tick
// tries again.
func (l *Loop) Tick(ctx context.Context) {
	now := l.now()
	if err := update(ctx, l.Store, keyWorker, func(w *WorkerState) error {
		if w.Build == "" {
			w.Build = l.Build
		}
		w.BeatAt = now
		return nil
	}); err != nil {
		l.logf("[ops-hold] heartbeat not written: %v", err)
	}
	hs, err := holds(l.Store)
	if err != nil {
		return
	}
	list, err := hs.ListOpsHolds(ctx)
	if err != nil {
		l.logf("[ops-hold] holds not read: %v", err)
		return
	}
	l.alert(ctx, hs, list, now)
	l.retries(ctx, hs, list, now)
	l.replays(ctx, hs, list)
	l.remind(ctx, list, now)
}

// alert tells the team about each hold not told yet: one email each, or, when its
// signature has BreakerCount holds in BreakerWindow, one breaker email for all of them
// (and the lane pauses). While the breaker stays tripped a new hold's email is folded into
// it (guardrail 3); `ops-hold list` and the reminders still show every one.
func (l *Loop) alert(ctx context.Context, hs store.OpsHolds, list []store.OpsHold, now time.Time) {
	told, err := read[alertState](ctx, l.Store, keyAlerts)
	if err != nil {
		l.logf("[ops-hold] alert state not read: %v", err)
		return
	}
	var fresh []store.OpsHold
	for _, h := range list {
		if told.Jobs[h.JobID] == nil {
			fresh = append(fresh, h)
		}
	}
	held := map[string]bool{}
	for _, h := range list {
		held[h.JobID] = true
	}
	if len(fresh) == 0 {
		if len(told.Jobs) > 0 { // forget the jobs no longer held
			_ = update(ctx, l.Store, keyAlerts, func(a *alertState) error {
				for id := range a.Jobs {
					if !held[id] {
						delete(a.Jobs, id)
					}
				}
				return nil
			})
		}
		return
	}
	// The breaker first (its own row): a signature with BreakerCount holds since the
	// window opened, or since the last clear, trips it.
	b, _ := Breaker(ctx, l.Store)
	since := now.Add(-BreakerWindow)
	if b.ClearedAt != nil && b.ClearedAt.After(since) {
		since = *b.ClearedAt
	}
	trip := ""
	if !b.Tripped {
		counted := map[string]bool{}
		for _, h := range fresh {
			if counted[h.Signature] {
				continue
			}
			counted[h.Signature] = true
			if n, err := hs.CountOpsHolds(ctx, h.Signature, since); err == nil && n >= BreakerCount {
				trip = h.Signature
				break
			}
		}
	}
	tripped, trippedNow := b.Tripped, false
	var breaker BreakerState
	if trip != "" || tripped {
		_ = update(ctx, l.Store, keyBreaker, func(s *BreakerState) error {
			if !s.Tripped && trip != "" {
				var jobs []string
				for _, h := range list {
					if h.Signature == trip {
						jobs = append(jobs, h.JobID)
					}
				}
				*s = BreakerState{Tripped: true, TrippedAt: now, Signature: trip, Jobs: jobs}
				trippedNow = true
			} else if s.Tripped {
				s.Suppressed += len(fresh)
			}
			tripped, breaker = s.Tripped, *s
			return nil
		})
	}
	var mine []store.OpsHold // marked here, under the lock: no other tick sends them
	_ = update(ctx, l.Store, keyAlerts, func(a *alertState) error {
		if a.Jobs == nil {
			a.Jobs = map[string]*jobAlerts{}
		}
		for id := range a.Jobs {
			if !held[id] {
				delete(a.Jobs, id)
			}
		}
		mine = mine[:0]
		for _, h := range fresh {
			if a.Jobs[h.JobID] == nil {
				a.Jobs[h.JobID] = &jobAlerts{AlertedAt: now, Coalesced: tripped}
				mine = append(mine, h)
			}
		}
		return nil
	})
	for _, h := range mine {
		_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: "kyc-worker", Action: "held", JobID: h.JobID, ApplicationID: h.ApplicationID,
			Tenant: h.Tenant, Fault: h.Fault, Build: h.Build, Note: "signature " + h.Signature})
		l.logf("[ops-hold] HELD job=%s application=%.8s fault=%s signature=%s coalesced=%v", h.JobID, h.ApplicationID, h.Fault, h.Signature, tripped)
	}
	var unsent []string
	switch {
	case trippedNow:
		_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: "kyc-worker", Action: "breaker_tripped", Fault: breaker.Signature,
			Note: "jobs " + joinIDs(breaker.Jobs)})
		subject, text := breakerMail(breaker, list, now)
		if !l.send(ctx, subject, text) {
			for _, h := range mine {
				unsent = append(unsent, h.JobID)
			}
		}
	case !tripped:
		for _, h := range mine {
			subject, text := holdMail(h, now)
			if !l.send(ctx, subject, text) {
				unsent = append(unsent, h.JobID)
			}
		}
	}
	if len(unsent) > 0 { // told no one: the next tick tries again
		_ = update(ctx, l.Store, keyAlerts, func(a *alertState) error {
			for _, id := range unsent {
				delete(a.Jobs, id)
			}
			return nil
		})
	}
}

func (l *Loop) send(ctx context.Context, subject, text string) bool {
	l.logf("[ops-hold] alert: %s", subject)
	if l.Send == nil {
		return true
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := l.Send(sctx, subject, text); err != nil {
		l.logf("[ops-hold] alert not sent (tried again next tick): %v", err)
		return false
	}
	return true
}

// retries makes the automatic retries that are due (CDC did not answer, D1). Not while the
// breaker is tripped: the lane claims nothing then, and the job is better shown held.
func (l *Loop) retries(ctx context.Context, hs store.OpsHolds, list []store.OpsHold, now time.Time) {
	if b, err := Breaker(ctx, l.Store); err != nil || b.Tripped {
		return
	}
	for _, h := range list {
		if h.RetryAt == nil || h.RetryAt.After(now) || h.ReplayRequestedAt != nil {
			continue
		}
		ok, err := hs.ReleaseOpsRetry(ctx, h.JobID, now)
		if err != nil {
			l.logf("[ops-hold] retry of %s not made: %v", h.JobID, err)
			continue
		}
		if ok {
			l.logf("[ops-hold] automatic retry job=%s (held %s ago, %s)", h.JobID, now.Sub(h.HeldAt).Round(time.Minute), h.Fault)
			_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: "kyc-worker", Action: "auto_retry", JobID: h.JobID, ApplicationID: h.ApplicationID,
				Tenant: h.Tenant, Fault: h.Fault, Note: "CDC did not answer; tried again (D1)"})
		}
	}
}

// replays finishes each replay asked for, once its read of CDC's home is done (D9).
func (l *Loop) replays(ctx context.Context, hs store.OpsHolds, list []store.OpsHold) {
	for _, h := range list {
		if h.ReplayRequestedAt == nil || h.ReplayCheckJob == "" {
			continue
		}
		check, err := l.Store.GetJob(ctx, h.Tenant, h.ApplicationID, h.ReplayCheckJob)
		if err != nil {
			continue
		}
		switch check.Status {
		case store.JobCompleted:
			var res struct {
				Submitted bool `json:"submitted"`
			}
			_ = json.Unmarshal([]byte(check.Result), &res)
			if res.Submitted {
				out, _ := json.Marshal(map[string]any{"ok": true, "sub_step": SubmissionStep, "next": "done",
					"detail": "CDC already showed this application sent to its broker; nothing was sent again."})
				if ok, err := hs.CloseOpsHold(ctx, h.JobID, string(out)); err == nil && ok {
					_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: h.ReplayBy, Action: "replay_found_sent", JobID: h.JobID,
						ApplicationID: h.ApplicationID, Tenant: h.Tenant, Fault: h.Fault, Note: "CDC's home showed it sent; the hold is closed"})
					l.logf("[ops-hold] replay job=%s: CDC already had it; closed, nothing sent", h.JobID)
				}
				continue
			}
			next, newer, err := hs.ContinueOpsHold(ctx, h.JobID)
			if err != nil {
				l.logf("[ops-hold] replay job=%s not continued: %v", h.JobID, err)
				continue
			}
			action, note := "replay_continued", "CDC's home did not show it sent; the submission runs again"
			if newer {
				action, note = "replay_superseded", "a newer submission of the application was already queued; it runs instead"
			}
			_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: h.ReplayBy, Action: action, JobID: h.JobID, ContinuationJobID: next,
				ApplicationID: h.ApplicationID, Tenant: h.Tenant, Fault: h.Fault, Note: note})
			l.logf("[ops-hold] replay job=%s -> %s (%s)", h.JobID, next, action)
		case store.JobFailed, store.JobSuperseded:
			_ = hs.ClearOpsReplay(ctx, h.JobID)
			_ = hs.RecordOpsAudit(ctx, store.OpsAudit{Operator: h.ReplayBy, Action: "replay_check_failed", JobID: h.JobID,
				ApplicationID: h.ApplicationID, Tenant: h.Tenant, Fault: h.Fault, Note: "CDC's home could not be read; still held: " + Mask(check.LastError)})
			subject, text := replayCheckMail(h, check)
			l.send(ctx, subject, text)
		}
	}
}

// remind sends one digest of the holds past ReminderAfter not reminded yet, and one of those
// past EscalateAfter not escalated in the last EscalateEvery (D7). Holds folded into the
// breaker are reminded too.
func (l *Loop) remind(ctx context.Context, list []store.OpsHold, now time.Time) {
	var remind, escalate []store.OpsHold
	err := update(ctx, l.Store, keyAlerts, func(a *alertState) error {
		remind, escalate = remind[:0], escalate[:0]
		for _, h := range list {
			ja := a.Jobs[h.JobID]
			if ja == nil {
				continue // not told yet: alert() first
			}
			age := now.Sub(h.HeldAt)
			switch {
			case age >= EscalateAfter && (ja.EscalatedAt.IsZero() || now.Sub(ja.EscalatedAt) >= EscalateEvery):
				ja.EscalatedAt = now
				if ja.RemindedAt.IsZero() {
					ja.RemindedAt = now
				}
				escalate = append(escalate, h)
			case age >= ReminderAfter && ja.RemindedAt.IsZero():
				ja.RemindedAt = now
				remind = append(remind, h)
			}
		}
		return nil
	})
	if err != nil {
		return
	}
	if len(escalate) > 0 {
		subject, text := digestMail(escalate, now, true)
		l.send(ctx, subject, text)
	}
	if len(remind) > 0 {
		subject, text := digestMail(remind, now, false)
		l.send(ctx, subject, text)
	}
}

func joinIDs(ids []string) string {
	sort.Strings(ids)
	out := ""
	for i, id := range ids {
		if i > 0 {
			out += ", "
		}
		out += id
	}
	return out
}
