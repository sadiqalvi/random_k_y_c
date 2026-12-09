package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// codeTiming is what the hosted page's code form shows: until when CDC's two codes are
// taken and when new ones may be asked for (issues 2 and 7, owner 2026-12-03). The page
// holds no rule of its own; the seconds are for a clock that differs from ours. Nothing
// here stops a code from being typed: CDC may deliver one late (P9), and CDC decides.
type codeTiming struct {
	Kind              string     `json:"kind"`                      // registration, recovery
	CodeExpiresAt     *time.Time `json:"code_expires_at,omitempty"` // absent: pyPSX did not see CDC send them
	ExpiresInSeconds  *int       `json:"expires_in_seconds,omitempty"`
	ResendWaitSeconds int        `json:"resend_wait_seconds"`
}

func codesFor(app store.Application, jobs []store.Job, now time.Time) *codeTiming {
	c := &codeTiming{}
	var sent time.Time
	var wait time.Duration
	switch {
	case app.CurrentPage == "signup:awaiting_otp":
		c.Kind, sent, wait = "registration", feed.RegistrationCodesSentAt(jobs), registrationWait(jobs, now)
	case recoveryPending(jobs):
		c.Kind, sent, wait = "recovery", steps.ResetCodesSentAt(jobs), steps.ResetResendWait(jobs, now)
	default:
		return nil
	}
	if !sent.IsZero() {
		at := sent.Add(kycstate.CodeTTL).UTC()
		left := max(0, ceilSeconds(at.Sub(now)))
		c.CodeExpiresAt, c.ExpiresInSeconds = &at, &left
	}
	c.ResendWaitSeconds = max(0, ceilSeconds(wait))
	return c
}

func ceilSeconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

// recoveryPending: the newest job left the recovery at its codes (the page's own rule).
func recoveryPending(all []store.Job) bool {
	jobs := append([]store.Job(nil), all...)
	store.NewestJobs(jobs)
	if len(jobs) == 0 || jobs[0].Step != steps.PasswordResetStep {
		return false
	}
	var r struct {
		Next string `json:"next"`
	}
	return json.Unmarshal([]byte(jobs[0].Result), &r) == nil && r.Next == "reset"
}

// registrationResendGap spaces page-66 "Resend OTP" presses, from the first send on
// (owner, 2026-12-03; the first send was not counted). CDC's own gap for this button is
// not recorded; its password-reset page waits 30 s (steps.resetResendGap), so a minute
// stays clear of it and of SMS bursts.
const registrationResendGap = time.Minute

func registrationWait(jobs []store.Job, now time.Time) time.Duration {
	last := feed.RegistrationCodesSentAt(jobs)
	for _, j := range jobs { // an asked-for resend counts from the press, whatever came of it
		if j.Step == "signup" && subStepOf(j.Payload) == "resend_otp" && j.CreatedAt.After(last) {
			last = j.CreatedAt
		}
	}
	if last.IsZero() {
		return 0
	}
	return max(0, registrationResendGap-now.Sub(last))
}

// refuseResend: new codes were just asked for; the answer says how long to wait.
func refuseResend(w http.ResponseWriter, wait time.Duration) {
	writeJSON(w, 429, map[string]any{"code": "PYPSX-2904", "state": "try_later", "retry_after_seconds": ceilSeconds(wait),
		"detail": "Codes were just sent. Wait a moment before asking for new ones."})
}
