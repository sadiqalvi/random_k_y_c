package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// runH53 is a submission against CDC's new order with page 50.4 as given, after an
// IBAN step whose result is ibanResult; stuck keeps the hub's button disabled.
func runH53(t *testing.T, page50, ibanResult string, stuck bool) (store.Store, store.Job, store.Job, error) {
	t.Helper()
	ctx := context.Background()
	st := store.NewMemory()
	if _, err := st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"}); err != nil {
		t.Fatal(err)
	}
	completeDraft(t, st)
	ij, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "identity", Payload: []byte(`{"sub_step":"iban_verify"}`)})
	_ = st.SetJobResult(ctx, ij.ID, ibanResult)
	_ = st.CompleteJob(ctx, ij.ID)
	cdc := &hubGateCDC{newOrderCDC: newOrderCDC{newFakeCDC("67", "69", "70", "73")}, stuck: stuck}
	cdc.page50 = page50
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j)
	got, _ := st.GetJob(ctx, "t1", "app1", j.ID)
	iban, _ := st.GetJob(ctx, "t1", "app1", ij.ID)
	return st, got, iban, err
}

const oldIBANStep = `{"ok":true,"sub_step":"iban_verify","detail":"IBAN PK36****6702 verified; identity complete"}`

// Partner report H53 (2026-11-23, 10bcfca1): the send failed on a "Submit Asset
// Class" CDC kept disabled while its RAAST check said N, and nothing told the
// partner why. The stop now names it: iban_not_verified when page 50.4 says N,
// cdc_held otherwise; the error log reads the same kind from the error.
func TestADisabledHubSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name, page50, kind string
	}{
		{"CDC has not verified the IBAN", page50IBANNotVerified, errlog.IBANNotVerified},
		{"the IBAN is verified", page50IBANVerified, errlog.CDCHeld},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, job, _, err := runH53(t, tc.page50, oldIBANStep, true)
			if err == nil {
				t.Fatal("a hub disabled for good went through")
			}
			if !strings.Contains(job.Result, `"reason":"`+tc.kind+`"`) {
				t.Fatalf("result: %s", job.Result)
			}
			if got := errlog.ForJob(err); got != tc.kind {
				t.Fatalf("error log kind %q, want %q (%v)", got, tc.kind, err)
			}
		})
	}
}

// The IBAN read at submission is written onto the IBAN step both ways: an old
// step that said verified now says CDC has not verified it (the journey's
// cdc_checks.iban "unconfirmed"), keeping what was seen at the press; a step
// already saying the same is left alone.
func TestTheSubmissionWritesTheIBANVerdictBothWays(t *testing.T) {
	_, _, iban, err := runH53(t, page50IBANNotVerified, oldIBANStep, false)
	if err != nil {
		t.Fatalf("submission: %v", err)
	}
	if !strings.Contains(iban.Result, `"iban_verified":false`) || !strings.Contains(iban.Result, "Later: CDC has not verified it at submission") || !strings.Contains(iban.Result, "IBAN PK36****6702 verified; identity complete") {
		t.Fatalf("IBAN step after a submission that read N: %s", iban.Result)
	}
	_, _, same, err := runH53(t, page50IBANVerified, oldIBANStep, false)
	if err != nil {
		t.Fatalf("submission: %v", err)
	}
	if same.Result != oldIBANStep {
		t.Fatalf("a verified IBAN read verified again changed the step: %s", same.Result)
	}
}
