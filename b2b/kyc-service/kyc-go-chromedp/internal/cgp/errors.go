package cgp

import "fmt"

// Error taxonomy addendum — the R1 classifier (classify.go) already raises the
// deterministic portal-state errors ChallengeError, ProtectedItemError,
// UnavailableError and SessionExpiredError (port of errors.py). This file adds the
// one remaining distinction the Python worker leaned on: a CGP *validation*
// rejection of the applicant's own input, which is the user's problem to fix and
// must NOT be retried (retrying re-sends the same rejected answers, and on CGP's
// HTTP-200-on-failure that loops forever "making progress"). See steps.classify for
// how each type maps to retry vs. terminal.

// ValidationError is CGP rejecting the applicant's input (an APEX inline field
// error). Terminal. It wraps a StepError so it keeps page/request context and still
// satisfies errors.As(&StepError); classify matches it FIRST to surface the portal
// message. PortalErrors carries APEX's own inline messages for the UI.
type ValidationError struct {
	StepError
	PortalErrors []string
}

func (e *ValidationError) Error() string {
	if len(e.PortalErrors) > 0 {
		return fmt.Sprintf("cgp validation %s/%s: %s", e.Page, e.Request, e.PortalErrors[0])
	}
	return fmt.Sprintf("cgp validation %s/%s: %s", e.Page, e.Request, e.Message)
}

// NewValidationError builds a ValidationError from a classified Response's errors.
func NewValidationError(page, request string, portalErrors []string) *ValidationError {
	msg := "input rejected by CGP"
	if len(portalErrors) > 0 {
		msg = portalErrors[0]
	}
	return &ValidationError{
		StepError:    StepError{Page: page, Request: request, Message: msg},
		PortalErrors: portalErrors,
	}
}

// StepAlreadyPerformed is the idempotent step guard (port of errors.StepAlreadyPerformed).
// A repeated submit of a completed registration / account-type step returns current
// state and must NOT re-drive CGP. Terminal in the worker classifier.
type StepAlreadyPerformed struct {
	Step    string
	Message string
	State   map[string]any // optional current-state snapshot for the caller
}

func (e *StepAlreadyPerformed) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Step != "" {
		return "step already performed: " + e.Step
	}
	return "step already performed"
}

// ScanThrottled is raised when the daily biometric-scan allowance is spent
// (port of errors.ScanThrottled / runtime.ThrottledError). Terminal — do not retry.
type ScanThrottled struct {
	Reason    string
	Remaining int
}

func (e *ScanThrottled) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return "biometric scan throttled"
}

// BiometricPendingError is page 50 saying the liveness check (formerly "the NADRA
// biometric"; P50_NADRA_VERIFIED_1 not 'Y') is not done yet on a Normal account.
// The applicant does it in CDC's own CDC Access app; nothing on page 50 (email,
// mobile, IBAN) may be driven until CDC shows step 1 cleared — Python only ever
// reached page 50 after biometric_scan had cleared the gate. Terminal: retrying
// cannot help until the applicant acts.
type BiometricPendingError struct {
	Text string // CGP's own wording, e.g. "Not Verified"
}

func (e *BiometricPendingError) Error() string {
	msg := "Your liveness check is not complete yet"
	if e.Text != "" {
		msg += " (CDC: " + e.Text + ")"
	}
	return msg + ". " + BiometricInstruction +
		" Email, mobile and bank account (IBAN) verification stay locked until CDC confirms it."
}

// BiometricInstruction is what the applicant is told to do at the liveness step
// (Normal accounts), word for word the same everywhere (job errors, results, docs).
// CDC now calls the old biometric the "liveness check".
const BiometricInstruction = "Download the CDC Access app, complete the liveness check there, " +
	"then come back here and press Proceed."

// IssueDatePendingError is page 50's step 1 still needing the CNIC's date of
// issuance (identity_step1.go): the field is empty, or CDC did not accept the
// date given (Rejected, with CDC's own message). Terminal: the applicant has to
// enter the date.
type IssueDatePendingError struct {
	Text     string // CDC's message, when it rejected a date
	Rejected bool
	// CNICNotVerified: CDC's answer was "citizen number is not verified", which is
	// about the CNIC, not the date (read 2026-11-18 on an application whose same
	// date got it three times and a different date got "incorrect issue date").
	CNICNotVerified bool
}

func (e *IssueDatePendingError) Error() string {
	if e.CNICNotVerified {
		msg := "CDC could not verify this CNIC"
		if e.Text != "" {
			msg += " (CDC: " + e.Text + ")"
		}
		return msg + ". " + CNICNotVerifiedInstruction
	}
	if e.Rejected {
		msg := "CDC did not accept the date of issuance"
		if e.Text != "" {
			msg += " (CDC: " + e.Text + ")"
		}
		return msg + ". " + IssueDateInstruction
	}
	return "CDC needs your CNIC's date of issuance first. " + IssueDateInstruction +
		" Email, mobile and bank account (IBAN) verification stay locked until CDC confirms it."
}

// CNICNotVerifiedInstruction is what the applicant is told when CDC cannot verify
// the CNIC at step 1. It is not about the date: CDC says "incorrect issue date"
// when the date is wrong, so the person keeps the date (2026-11-18: told the date
// was wrong, a tester changed a date that was probably right).
const CNICNotVerifiedInstruction = "This is not about the date of issuance: keep the date printed on your CNIC and try again later. " +
	"If CDC keeps saying this, check that your CNIC is valid and not expired, or contact support."

// IssueDateInstruction is what the applicant is told at the date-of-issuance step.
const IssueDateInstruction = "Enter the date of issuance printed on your CNIC (DD/MM/YYYY)."
