package steps

import (
	"context"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// openedHomes are homes CDC showed on 2026-11-24 for test accounts the night then
// sent a wrong IBAN to (other-broker, submitted-correction), and a submitted one.
func openedHomes() map[string]cgp.ResumeState {
	return map[string]cgp.ResumeState{
		"other-broker":         {AccountType: "ASN", Applications: []cgp.ApplicationRow{{Status: "Account Opened"}, {Status: "Account Opened"}}},
		"submitted-correction": {AccountType: "NOR", Applications: []cgp.ApplicationRow{{Status: "Account Opened"}, {Status: "Rejected"}}},
		"phone-6301":           {AccountType: "ASN", Applications: []cgp.ApplicationRow{{Status: "Approval Pending at Intermediary"}}},
	}
}

// Gap 3 (owner, 2026-11-24, D1 and D3): on an opened or submitted account the
// night reads home and sends CDC nothing: no date, email, mobile or IBAN, with or
// without a saved IBAN pair.
func TestResponseChecksSendNothingToAnOpenedAccount(t *testing.T) {
	for label, home := range openedHomes() {
		for _, pair := range []bool{false, true} {
			st := store.NewMemory()
			cdc := unsubmitted()
			cdc.home = home
			acct := responseAccount{Fingerprint: "fp-" + label, Label: label}
			if pair {
				acct.OwnIBAN, acct.OtherIBAN = ownIBAN, otherIBAN
			}
			runResponseChecks(context.Background(), st, cdc, acct, &responseNight{})
			if len(cdc.sent) != 0 {
				t.Errorf("%s (pair %v): sent %v", label, pair, cdc.sent)
			}
			rows, _ := st.CDCResponsesSince(context.Background(), timeZero, 0)
			if len(rows) != 1 || rows[0].Check != checkHomeStatus {
				t.Errorf("%s (pair %v): answers %+v, want the home read only", label, pair, rows)
			}
		}
	}
}

// Drafts and the account type (D3: 2509 gets neither), and the code runs.
func TestDraftsAndCodeRunsStopOnAnOpenedAccount(t *testing.T) {
	for label, home := range openedHomes() {
		if testDraftsAllowed(home) == nil {
			t.Errorf("%s: drafts allowed", label)
		}
		if codeRunRefused(home, nil) == "" {
			t.Errorf("%s: code run allowed", label)
		}
	}
	free := cgp.ResumeState{AccountType: "ASN"}
	if err := testDraftsAllowed(free); err != nil || codeRunRefused(free, nil) != "" {
		t.Errorf("a free account is refused: %v %q", err, codeRunRefused(free, nil))
	}
	if codeRunRefused(free, errors.New("home did not render")) == "" {
		t.Error("a code run goes on without knowing what CDC holds")
	}
}
