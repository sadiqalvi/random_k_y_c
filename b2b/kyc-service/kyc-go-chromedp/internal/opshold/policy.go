// Package opshold is the silent ops hold (owner, 2026-12-14, decisions D1 to D9;
// docs/OPS_HOLD.md): a submission that stops for a reason that is pyPSX's to fix is
// parked (kyc_jobs.status WAITING_PYPSX) instead of failing. The person and the partner
// read it as being sent ("submitting"); no rejection, failure, correction or
// action-required reaches them, and no partner error-log entry is written (D8).
// pyPSX's team is emailed at once, reminded at 4 hours and escalated at 24 hours and
// daily after (D7), and replays the submission after the fix (cmd/ops-hold, or
// POST /v1/internal/kyc/ops/holds/{job}/replay). A replay reads CDC's home first (D9) and
// never submits twice: the submission runner's own first step reads home again.
//
// What is held is decided here (Classify), only for the submission step. What a person
// must do (a missing or refused answer of theirs, a document CDC refused, a liveness check,
// an unverified IBAN, CDC's corrections or rejection) is never held.
package opshold

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// SubmissionStep is the only step that is ever held (steps.SubmissionStep).
const SubmissionStep = "submission"

// The replay's read of CDC's home (D9): a status_scan job with this sub-step reads home and
// records it, and marks the application sent when CDC already shows it sent to its broker.
const (
	StatusScanStep     = "status_scan"
	ReplayCheckSubStep = "ops_replay_check"
)

// Faults: why a submission is held. Fixed words, the first part of a hold's signature.
const (
	// FaultPyPSXField: CDC refused a question pyPSX or CDC fills, one the person never
	// answers (2026-12-09, b4931fa1: "Mailing Address Province must be filled", #525).
	FaultPyPSXField = "pypsx_filled_field"
	// FaultInternal: one of the submission's own stops that the person cannot fix (pyPSX's
	// code or setup, or a CDC answer only pyPSX's team can read): steps.runner.holdForOps.
	FaultInternal = "pypsx_internal"
	// FaultUnclassified: an error internal/errlog cannot name, after UnclassifiedTries tries (D3).
	FaultUnclassified = "unclassified"
	// FaultPanic: the worker panicked; held at once (a retry runs the same code).
	FaultPanic = "panic"
	// FaultInterrupted: the worker stopped during this submission UnclassifiedTries times.
	FaultInterrupted = "worker_interrupted"
	// FaultCDCDown: CDC did not answer after every try; retried every AutoRetryEvery for
	// AutoRetryFor, then held for the team (D1).
	FaultCDCDown = "cdc_unavailable"
)

// The numbers the owner chose (2026-12-14).
const (
	UnclassifiedTries = 3                // D3
	AutoRetryEvery    = 30 * time.Minute // D1
	AutoRetryFor      = 24 * time.Hour   // D1: then no more automatic tries; held, escalated
	ReminderAfter     = 4 * time.Hour    // D7
	EscalateAfter     = 24 * time.Hour   // D7, and every EscalateEvery after
	EscalateEvery     = 24 * time.Hour
	LongWait          = 2 * time.Hour // D4: the hosted page's calm line after this
	BreakerCount      = 3             // D6: holds of one signature ...
	BreakerWindow     = 60 * time.Minute
	WatchdogAfter     = 15 * time.Minute // a submission waiting this long with no live worker
	WorkerStaleAfter  = 2 * time.Minute  // the worker's heartbeat (Loop) is older than this: not live
)

// LongWaitNotice is the sentence the hosted page shows under "being submitted" once a
// submission has been on its way for LongWait (D4). Server data, never a page's own rule.
const LongWaitNotice = "This is taking longer than usual. You don't need to do anything; you can close this page."

// HoldError is a submission's own "hold this for pyPSX's team" (steps.runner.holdForOps):
// a stop the person cannot fix. It is final for the job (Terminal), and its error-log kind
// is pypsx_fault, which a submission never writes to the partners' log (D8).
type HoldError struct {
	Fault   string
	Section string // the submission's section where it stopped (asset_class, documents, ...)
	Page    string // CDC's page, when known
	Field   string // pyPSX's key of the question, when CDC named one
	Reason  string
}

func (e *HoldError) Error() string     { return e.Reason }
func (e *HoldError) ErrorKind() string { return errlog.PyPSXFault }
func (e *HoldError) Terminal() bool    { return true }

// reValidationPage is CDC's page in pyPSX's own validation prefix ("cgp validation 52/...").
var reValidationPage = regexp.MustCompile(`cgp validation (\d+)/`)

// Signature is what the lane breaker counts: one cause, at one place.
func Signature(fault, page, field string) string { return fault + "|" + page + "|" + field }

func spec(fault, page, field, reason string) store.OpsHoldSpec {
	return store.OpsHoldSpec{Fault: fault, Page: page, Field: field, Signature: Signature(fault, page, field), Reason: reason}
}

// Classify says whether a failed try of job is held for pyPSX's team, and how. attempt is
// the try that failed (1 for the first), maxAttempts the worker's limit. Only a submission
// is ever held; everything else, and every person's stop, goes on as before.
func Classify(job store.Job, attempt, maxAttempts int, err error) (store.OpsHoldSpec, bool) {
	if err == nil || job.Step != SubmissionStep {
		return store.OpsHoldSpec{}, false
	}
	var he *HoldError
	if errors.As(err, &he) {
		page := he.Page
		if page == "" {
			page = he.Section
		}
		return spec(he.Fault, page, he.Field, he.Reason), true
	}
	text := err.Error()
	if strings.HasPrefix(text, "worker panic:") {
		return spec(FaultPanic, "", "", text), true
	}
	switch errlog.ForJob(err) {
	case errlog.CDCRefused:
		// A question the person never answers is pyPSX's (2026-12-09, #526): CDC's
		// refusal of it is not the person's to fix.
		if r, ok := errlog.RefusedField(err); ok && r.PyPSXFills {
			page := ""
			if m := reValidationPage.FindStringSubmatch(text); m != nil {
				page = m[1]
			}
			return spec(FaultPyPSXField, page, r.Field, text), true
		}
	case errlog.PyPSXFault:
		if attempt >= UnclassifiedTries {
			return spec(FaultUnclassified, "", "", text), true
		}
	case errlog.CDCDown:
		if attempt >= maxAttempts {
			s := spec(FaultCDCDown, "", "", text)
			s.AutoRetry, s.RetryEvery, s.RetryFor = true, AutoRetryEvery, AutoRetryFor
			return s, true
		}
	}
	return store.OpsHoldSpec{}, false
}

// InterruptedSpec is the hold of a submission the worker stopped during UnclassifiedTries
// times (the reaper's, store.HoldStaleSubmissions).
func InterruptedSpec(build string) store.OpsHoldSpec {
	s := spec(FaultInterrupted, SubmissionStep, "", "the worker stopped during this submission on every try")
	s.Build = build
	return s
}

// QuietInPartnerLog: a submission's error of this kind is never written to the partners'
// error log (D8): pyPSX's own faults are the team's, retried, held and replayed.
func QuietInPartnerLog(step, kind string) bool {
	return step == SubmissionStep && kind == errlog.PyPSXFault
}

var (
	reDigits = regexp.MustCompile(`\d{4,}`)
	reEmail  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
)

// Mask is an error text as the team's views and emails show it: no run of four digits or
// more (CNIC, mobile, IBAN), no email address. Ids are shown elsewhere, never masked.
func Mask(s string) string {
	s = reEmail.ReplaceAllString(s, "<email>")
	return reDigits.ReplaceAllString(s, "#")
}
