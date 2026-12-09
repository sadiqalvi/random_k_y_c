package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// isSessionDead reports whether an error means the underlying browser/APEX session
// is no longer usable, so a warm window must be re-logged-in rather than retried on.
// It matches CGP's own session-expired signal plus the context/transport shapes a
// dead chromedp tab surfaces (deadline exceeded, cancelled, target closed).
func isSessionDead(err error) bool {
	if err == nil {
		return false
	}
	var se *cgp.SessionExpiredError
	if errors.As(err, &se) {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"context canceled",
		"context deadline exceeded",
		"deadline exceeded",
		"invalid context",
		"target closed",
		"not connected",
		"websocket",
		"session is no longer valid",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// shouldTearDownWindow reports whether a CGP error must dispose the warm identity
// window. Mirrors Python provide_email_otp / provide_sms_otp / submit_iban:
// CgpValidationError keeps the window; Challenge / Unavailable / SessionExpired
// (and other session-dead shapes) tear it down. Validation must be checked first
// because ValidationError embeds StepError.
func shouldTearDownWindow(err error) bool {
	if err == nil {
		return false
	}
	var ve *cgp.ValidationError
	if errors.As(err, &ve) {
		return false
	}
	var ce *cgp.ChallengeError
	var ue *cgp.UnavailableError
	var xe *cgp.SessionExpiredError
	if errors.As(err, &ce) || errors.As(err, &ue) || errors.As(err, &xe) {
		return true
	}
	return isSessionDead(err)
}

// isIBANAlreadyVerified treats CDC's "IBAN is already verified" as success
// (Python submit_iban, live 2026-09-17) — the IBAN IS verified, which is the goal.
func isIBANAlreadyVerified(err error) bool {
	if err == nil {
		return false
	}
	var ve *cgp.ValidationError
	if errors.As(err, &ve) {
		for _, p := range ve.PortalErrors {
			if strings.Contains(strings.ToLower(p), "already verified") {
				return true
			}
		}
		if strings.Contains(strings.ToLower(ve.Message), "already verified") {
			return true
		}
	}
	var se *cgp.StepError
	if errors.As(err, &se) && strings.Contains(strings.ToLower(se.Message), "already verified") {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "already verified")
}

// boolState renders a tri-state verification flag for the JSON snapshot: a nil flag
// (CGP did not render it) is "unknown", never silently "not verified".
func boolState(b *bool) string {
	if b == nil {
		return "unknown"
	}
	if *b {
		return "verified"
	}
	return "not_verified"
}

// maskEmail masks the local part of an email, keeping the domain and enough head/
// tail characters for the applicant to recognise it (e.g. "ap***t@example.com").
func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	at := strings.LastIndex(email, "@")
	if at <= 0 {
		return maskMiddle(email, 1, 0)
	}
	local, domain := email[:at], email[at:]
	return maskMiddle(local, 2, 1) + domain
}

// maskPhone keeps the leading 4 and trailing 2 digits (e.g. "0306*****37").
func maskPhone(phone string) string { return maskMiddle(strings.TrimSpace(phone), 4, 2) }

// maskIBAN keeps the leading 4 (PK + check) and trailing 4 (e.g. "PK36****6702").
func maskIBAN(iban string) string {
	return maskMiddle(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(iban), " ", "")), 4, 4)
}

// maskCNIC keeps the leading 5 and trailing 2 digits.
func maskCNIC(cnic string) string { return maskMiddle(cgp.Digits(cnic), 5, 2) }

// maskMiddle keeps head leading and tail trailing runes and replaces the middle
// with a fixed 4-star mask. If the value is too short to keep both ends distinct,
// it is fully masked so nothing sensitive leaks through a short string.
func maskMiddle(s string, head, tail int) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= head+tail {
		return strings.Repeat("*", len(r))
	}
	return string(r[:head]) + "****" + string(r[len(r)-tail:])
}

// sameMobile compares two Pakistani mobile numbers by their last ten digits
// (03XXXXXXXXX, +923XXXXXXXXX and 923XXXXXXXXX are the same number).
func sameMobile(a, b string) bool {
	da, db := cgp.Digits(a), cgp.Digits(b)
	if len(da) < 10 || len(db) < 10 {
		return false
	}
	return da[len(da)-10:] == db[len(db)-10:]
}

// mobileRefusal is CDC's own status words after "Verify Mobile Number" left the
// number unverified (digits masked), or a plain sentence when CDC shows none.
func mobileRefusal(vs cgp.VerificationState) string {
	if words := strings.TrimSpace(maskDigits.ReplaceAllString(vs.MobileText, "#")); words != "" {
		return ownerHint("CDC did not verify this mobile number: " + words)
	}
	return "CDC did not verify this mobile number. It must be a SIM registered to your CNIC, or choose who the SIM belongs to."
}

// ownerHint adds what to do when CDC says the SIM is not registered to the CNIC:
// CDC then lets the person say whose SIM it is (Belongs To) and checks it with an
// SMS code (owner on CDC's own page, 2026-11-18).
func ownerHint(text string) string {
	text = maskDigits.ReplaceAllString(text, "#")
	if strings.Contains(strings.ToLower(text), "not registered") {
		return strings.TrimRight(text, ". ") + ". If the SIM is not in your name, choose who it belongs to and send again."
	}
	return text
}

// errNoBankName: CDC's own bank lookup gave page 50 no bank name for the IBAN.
// CDC fills P50_BANK_NAME from the IBAN's 4-letter bank code and refuses the IBAN
// without it. Partner report H38, 2026-11-20 22:40 PKT (application 10bcfca1):
// both lookups timed out a few seconds after step 1 passed, the IBAN was sent with
// the bank name empty ("best-effort ... never block on it" since the Python port),
// CDC answered "Bank name must be filled" and the partner got only "invalid". The
// same IBAN passed 11 minutes later, when the lookup answered MEEZAN BANK LIMITED.
var errNoBankName = errors.New("identity/iban_verify: CDC did not give the bank name for this IBAN")

// bankLookupAttempts: the job is tried this many times (the worker's backoff, 2 s
// then 4 s) before the person is asked to check the IBAN or try later. Each try
// signs in or resumes and reads page 50 again, as the job that passed did.
const bankLookupAttempts = 3

// isBankNameMissing: no bank name from the lookup, or CDC's own refusal for it.
func isBankNameMissing(err error) bool {
	if errors.Is(err, errNoBankName) {
		return true
	}
	var ve *cgp.ValidationError
	if errors.As(err, &ve) {
		for _, p := range ve.PortalErrors {
			if strings.Contains(strings.ToLower(p), "bank name must be filled") {
				return true
			}
		}
	}
	return false
}

// bankNameOutcome retries the job while tries are left; then it fails with
// bank_not_found in its result, which the partner gets as the job's state.
func bankNameOutcome(ctx context.Context, st store.Store, job store.Job, err error) error {
	if job.Attempts < bankLookupAttempts {
		return fmt.Errorf("%w (try %d of %d)", err, job.Attempts, bankLookupAttempts)
	}
	setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": false, "sub_step": "iban_verify", "bank_not_found": true,
		"detail": "CDC did not find the bank for this IBAN. Check the 4 letters after PK and the account number, or try again later."}))
	return worker.Terminal(err.Error())
}

// mergeIssueDate carries step 1's date fields onto the later read across the
// sub-steps (#471, cross-gate audit fix 4, owner 2026-11-27). The later read wins
// where it drew the date itself: CDC locks the date after the press, so a lock it
// shows is never overwritten by the read made before the press, and a lock either
// read saw stays (CDC does not unlock a checked date). Only when the later read did
// not draw the date (step 1 has moved on) are step 1's own fields copied. Before,
// they were always copied, so IssueDateLocked could be the pre-press false.
func mergeIssueDate(later, step1 cgp.VerificationState) cgp.VerificationState {
	if !later.IssueDateRendered {
		later.IssueDate, later.IssueDateRendered, later.IssueDateLocked = step1.IssueDate, step1.IssueDateRendered, step1.IssueDateLocked
		return later
	}
	if later.IssueDate == "" {
		later.IssueDate = step1.IssueDate
	}
	later.IssueDateLocked = later.IssueDateLocked || step1.IssueDateLocked
	return later
}
