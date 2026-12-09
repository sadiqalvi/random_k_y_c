package steps

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap/contracts"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Page 50's v2 contracts beside the Go that drives it (KYC overhaul 1.7 and 1.8).
//
// Shadow (on unless KYC_CONTRACTS_SHADOW=off): after step 1's Next and after the
// IBAN press, the contract is evaluated on what the job has already read (no extra
// request to CDC) and one log line says whether it agrees with the Go decision.
// Nothing reads the verdict: the job does exactly what it did before.
//
// Enforcement (KYC_CONTRACTS_ENFORCE_P50=on, off by default): the contract's
// verdict decides instead. Step 1 is cleared only when proven; a step 1 the
// contract reads as failed goes to the liveness check (Normal) or the date
// (Sahulat); one it could not read is left to Go, so missing evidence never stops
// anyone. The IBAN is verified only when P50_RAAST_CHECK is Y; anything else is
// a warning and the application goes on (ERRATA D4, blocks_submit false): the
// IBAN press never fails a job on the contract's word.

var page50Contracts = contracts.Baseline()

func contractsShadowOn() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_CONTRACTS_SHADOW")), "off")
}

func contractsEnforceP50() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("KYC_CONTRACTS_ENFORCE_P50")))
	return v == "on" || v == "true" || v == "1"
}

// page50Readings turns page 50 states into the contract's readings, one per
// sub-step the job read.
func page50Readings(states ...cgp.VerificationState) []contracts.Reading {
	seen := map[string]bool{}
	var out []contracts.Reading
	add := func(step string, items map[string]string) {
		if step == "" || items == nil || seen[step] {
			return
		}
		seen[step] = true
		out = append(out, contracts.Reading{Page: "50", Step: "50." + step, Items: items})
	}
	for _, st := range states {
		for _, step := range []string{cgp.StepBiometric, cgp.StepEmail, cgp.StepMobile, cgp.StepIBAN} {
			add(step, st.StepItems[step])
		}
		add(st.ReadStep, st.ProofItems)
	}
	return out
}

// step1Evidence: CDC's answer to step 1's Next (vs.PressedTo) and step 1 as read
// after it.
func step1Evidence(vs cgp.VerificationState, accountType string) contracts.Evidence {
	ev := contracts.Evidence{AccountType: firstNonEmpty(vs.AccountType, accountType), After: page50Readings(vs)}
	if vs.PressedTo != "" {
		ev.Answered = true
		ev.Redirect = &contracts.Location{Page: "50", Step: "50." + vs.PressedTo}
	}
	return ev
}

// ibanEvidence: CDC's bank name before the press, and 50.4 as read after it
// (readErr when that read failed).
func ibanEvidence(after cgp.VerificationState, readErr error, bank, accountType string) contracts.Evidence {
	ev := contracts.Evidence{
		AccountType: firstNonEmpty(after.AccountType, accountType),
		Before:      []contracts.Reading{{Page: "50", Step: "50.4", Items: map[string]string{"P50_BANK_NAME": bank}}},
		Answered:    true,
	}
	if readErr == nil {
		ev.After = page50Readings(after)
	}
	return ev
}

// shadowPage50 evaluates one page 50 action and logs the verdict beside Go's.
// goProven is what the Go decided (step 1 cleared, IBAN verified); goWord names it.
func shadowPage50(applicationID, action string, ev contracts.Evidence, goProven bool, goWord string) contracts.Result {
	r := page50Contracts.Evaluate("50", action, ev)
	if contractsShadowOn() {
		log.Print(shadowLine(applicationID, r, goProven, goWord))
	}
	return r
}

// shadowLine is the log line: names, verdicts and CDC's flag codes, masked by the
// evaluator. Never a CNIC, value or session.
func shadowLine(applicationID string, r contracts.Result, goProven bool, goWord string) string {
	agree := "no"
	switch {
	case r.Verdict == contracts.VerdictUnread:
		agree = "unknown"
	case goProven == (r.Verdict == contracts.VerdictProven):
		agree = "yes"
	}
	var checks []string
	for _, c := range r.Checks {
		part := c.Name + "=" + c.Status
		if c.Got != "" {
			part += "(" + c.Got + ")"
		}
		checks = append(checks, part)
	}
	version := r.Version
	if len(version) > 12 {
		version = version[:12]
	}
	return fmt.Sprintf("[contracts] shadow application=%s page=50 action=%s account=%s go=%s contract=%s agree=%s blocks_submit=%v checks=%s contracts=%s",
		applicationID, r.Action, r.Account, goWord, r.Verdict, agree, r.BlocksSubmit, strings.Join(checks, ","), version)
}

// enforcedStep1 is the step-1 outcome under enforcement: nil keeps Go's, an error
// is the step-1 refusal to give instead.
func enforcedStep1(r contracts.Result, vs cgp.VerificationState) error {
	if !contractsEnforceP50() || r.Verdict != contracts.VerdictFailed {
		return nil
	}
	if r.Account == contracts.Normal {
		return &cgp.BiometricPendingError{Text: vs.BiometricText}
	}
	return &cgp.IssueDatePendingError{Rejected: true, Text: "CDC did not move on from step 1"}
}

// enforcedIBANWarning is the IBAN step's outcome under enforcement: "" only when the
// contract proved the IBAN; a warning while CDC has not verified it (D4: never a
// block). A failed precondition (CDC's page without the bank name for the IBAN,
// P50_BANK_NAME) is an error, not a warning: the press did not happen on a page CDC
// could verify (cross-gate audit, owner 2026-11-27; it was worded as a warning).
// The error is errNoBankName's, so the step retries and then answers bank_not_found.
func enforcedIBANWarning(r contracts.Result, after cgp.VerificationState) (string, error) {
	switch r.Verdict {
	case contracts.VerdictProven:
		return "", nil
	case contracts.VerdictPreconditionFailed:
		return "", fmt.Errorf("%w (the IBAN contract's precondition failed)", errNoBankName)
	case contracts.VerdictUnread:
		// F25 (owner, 2026-11-27, option a with a positive-signal guardrail): CDC drew
		// no P50_RAAST_CHECK on 50.4 (its image-only answer). Go's own reading counts
		// only when it is an affirmative verified signal CDC drew: the
		// P50_RAAST_VERIFIED1 status image, else CDC's status words. A redirect never
		// sets it. Anything else (no signal, or one saying not verified) is still the
		// warning. Where the flag is drawn it wins (Y proven, N pending: D4).
		if ibanAffirmed(after) {
			return "", nil
		}
		return "CDC has not given its verdict on the IBAN yet.", nil
	}
	if w := strings.TrimSpace(after.IBANText); w != "" {
		return w, nil
	}
	return "IBAN has not been verified.", nil
}

// ibanAffirmed: page 50.4 drew a verified IBAN signal of its own (the status image or
// CDC's words; cgp.ParseIdentityState sets IBAN from them only when P50_RAAST_CHECK
// is absent), never inferred from CDC moving on.
func ibanAffirmed(vs cgp.VerificationState) bool { return vs.IBAN != nil && *vs.IBAN }
