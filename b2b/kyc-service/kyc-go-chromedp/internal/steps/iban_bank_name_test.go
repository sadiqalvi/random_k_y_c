package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Partner report H38 (2026-11-20 22:40 PKT): CDC's bank lookup gave no bank name,
// the IBAN went to CDC with it empty and CDC answered "Bank name must be filled".
// Now the IBAN is never sent without the name: the job is tried again, and after
// the last try it fails with bank_not_found for the partner.
func TestIBANIsNotSentWithoutTheBankName(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{noBankName: true}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`)
	for try := 1; try <= bankLookupAttempts; try++ {
		job.Attempts = try
		err := Identity(&fakeProvider{sess: fs}, st)(context.Background(), job)
		if err == nil {
			t.Fatalf("try %d: no bank name must not complete", try)
		}
		if last := try == bankLookupAttempts; worker.IsTerminal(err) != last {
			t.Fatalf("try %d: terminal=%v, want %v (%v)", try, worker.IsTerminal(err), last, err)
		}
		for _, s := range fs.submits {
			if s.Request == "Proceed_RAAST_Verification" {
				t.Fatalf("try %d: the IBAN was sent without a bank name: %+v", try, s.Items)
			}
		}
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, `"bank_not_found":true`) {
		t.Fatalf("the last try must say bank_not_found: %q", got.Result)
	}
}

// With the name, it goes with the IBAN, as CDC's own page sends it.
func TestIBANGoesWithTheBankName(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{}
	if _, err := runIdentityJob(t, st, &fakeProvider{sess: fs}, `{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`); err != nil {
		t.Fatalf("iban_verify: %v", err)
	}
	for _, s := range fs.submits {
		if s.Request == "Proceed_RAAST_Verification" {
			if s.Items["P50_BANK_NAME"] != "STANDARD CHARTERED BANK" || s.Items["P50_BANK_NAME_1"] != "STANDARD CHARTERED BANK" {
				t.Fatalf("bank name not sent: %+v", s.Items)
			}
			return
		}
	}
	t.Fatal("the IBAN was not sent")
}

// CDC's own refusal for a missing bank name is the same outcome.
func TestCDCBankNameRefusalIsBankNotFound(t *testing.T) {
	err := &cgp.ValidationError{PortalErrors: []string{"Bank name must be filled"}}
	if !isBankNameMissing(err) || isBankNameMissing(&cgp.ValidationError{PortalErrors: []string{"Invalid IBAN"}}) {
		t.Fatal("only CDC's bank-name refusal counts")
	}
}
