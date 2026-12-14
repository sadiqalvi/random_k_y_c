package opshold

import (
	"context"
	"log"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Watchdog is kyc-api's half (guardrail 1 of 2026-12-14): it runs where the worker is not,
// so a dead worker cannot hide its own outage. A submission runnable for WatchdogAfter and
// still not claimed while the worker's heartbeat (Loop) is older than WorkerStaleAfter is an
// outage: told once (its record in kyc_managed_state, ops:submission-watchdog), and told
// once more when submissions move again. A lane paused by the breaker is not an outage.
type Watchdog struct {
	Store store.Store
	Send  func(ctx context.Context, subject, text string) error
	Logf  func(format string, a ...any)
	Now   func() time.Time
	Every time.Duration // default 1 minute
}

func (d *Watchdog) now() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d *Watchdog) logf(format string, a ...any) {
	if d.Logf != nil {
		d.Logf(format, a...)
		return
	}
	log.Printf(format, a...)
}

// Run ticks every Every until ctx ends.
func (d *Watchdog) Run(ctx context.Context) {
	every := d.Every
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		d.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick looks once. It reports whether an outage is open after it.
func (d *Watchdog) Tick(ctx context.Context) bool {
	hs, err := holds(d.Store)
	if err != nil {
		return false
	}
	now := d.now()
	job, err := hs.OldestWaitingSubmission(ctx, now.Add(-WatchdogAfter))
	if err != nil {
		d.logf("[ops-hold] watchdog: queue not read: %v", err)
		return false
	}
	w, _ := Worker(ctx, d.Store)
	b, _ := Breaker(ctx, d.Store)
	outage := job != nil && !b.Tripped && (w.BeatAt.IsZero() || now.Sub(w.BeatAt) > WorkerStaleAfter)
	var subject, text string
	err = update(ctx, d.Store, keyWatchdog, func(s *watchdogState) error {
		subject, text = "", ""
		switch {
		case outage && s.AlertedAt.IsZero():
			s.AlertedAt, s.Since, s.JobID, s.RecoveredAt = now, job.AvailableAt, job.ID, time.Time{}
			subject, text = outageMail(*job, w, now)
		case !outage && !s.AlertedAt.IsZero():
			subject, text = recoveredMail(*s, now)
			s.RecoveredAt, s.AlertedAt, s.JobID = now, time.Time{}, ""
		}
		return nil
	})
	if err != nil {
		d.logf("[ops-hold] watchdog: state not written: %v", err)
		return outage
	}
	if subject != "" {
		d.logf("[ops-hold] watchdog: %s", subject)
		if d.Send != nil {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			if err := d.Send(sctx, subject, text); err != nil {
				d.logf("[ops-hold] watchdog: email not sent (tried again next tick): %v", err)
				if outage { // not told: the next tick tells it
					_ = update(ctx, d.Store, keyWatchdog, func(s *watchdogState) error { s.AlertedAt = time.Time{}; return nil })
				}
			}
			cancel()
		}
	}
	return outage
}
