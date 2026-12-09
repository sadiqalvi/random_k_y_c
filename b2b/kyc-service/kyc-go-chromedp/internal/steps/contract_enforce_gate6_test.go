package steps

import (
	"errors"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap/contracts"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Cross-gate audit fix 1 (owner, 2026-11-27): under KYC_CONTRACTS_ENFORCE_P50 a failed
// precondition of the IBAN press (CDC's page without the bank name) is an error the
// step retries and then answers bank_not_found, never a soft warning; pending and
// unread stay warnings (D4); proven is clean.
func TestEnforcedIBANPreconditionIsNotAWarning(t *testing.T) {
	w, err := enforcedIBANWarning(contracts.Result{Verdict: contracts.VerdictPreconditionFailed}, cgp.VerificationState{IBANText: "x"})
	if err == nil || w != "" || !errors.Is(err, errNoBankName) || !isBankNameMissing(err) {
		t.Fatalf("precondition failed: %q %v", w, err)
	}
	for _, v := range []string{contracts.VerdictPending, contracts.VerdictUnread, contracts.VerdictFailed} {
		if w, err := enforcedIBANWarning(contracts.Result{Verdict: v}, cgp.VerificationState{}); err != nil || w == "" {
			t.Fatalf("%s: %q %v", v, w, err)
		}
	}
	if w, err := enforcedIBANWarning(contracts.Result{Verdict: contracts.VerdictProven}, cgp.VerificationState{}); err != nil || w != "" {
		t.Fatalf("proven: %q %v", w, err)
	}
}

// F25 companion (owner, 2026-11-27): with P50_RAAST_CHECK not drawn (unread), only an
// affirmative verified signal CDC drew on 50.4 (the image or its words) counts; no
// signal, or one saying not verified, is still the warning, never a silent pass.
func TestEnforcedIBANUnreadNeedsAPositiveSignal(t *testing.T) {
	yes, no := true, false
	unread := contracts.Result{Verdict: contracts.VerdictUnread}
	if w, err := enforcedIBANWarning(unread, cgp.VerificationState{IBAN: &yes}); err != nil || w != "" {
		t.Fatalf("a verified image: %q %v", w, err)
	}
	for name, vs := range map[string]cgp.VerificationState{"no signal": {}, "not verified": {IBAN: &no}} {
		if w, err := enforcedIBANWarning(unread, vs); err != nil || !strings.Contains(w, "not given its verdict") {
			t.Fatalf("%s: %q %v", name, w, err)
		}
	}
	// A drawn flag wins over the image: N is the warning even with a green image.
	if w, _ := enforcedIBANWarning(contracts.Result{Verdict: contracts.VerdictPending}, cgp.VerificationState{IBAN: &yes}); w == "" {
		t.Fatal("N with a verified image must stay a warning (D4)")
	}
}
