package steps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// The submission's side of the silent ops hold (owner, 2026-12-14): a stop the person cannot
// fix is held for pyPSX's team, and nothing of it reaches the person or the partner.

// #525 (b4931fa1, 2026-12-09): CDC refused the mailing province, which the form never asks
// (CDC fills it from the city). Before, the person read "action required" on personal;
// now the job is held: no action-required page, no last error, the team's result kept.
func TestSubmission_PyPSXFilledRefusalIsHeld(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	cdc := newFakeCDC("67", "69", "70", "73")
	h := cdc.handlers()
	h.Personal = cdc.stub("personal", func() error {
		return worker.Terminal("cgp validation 52/Proceed_mobile: Mailing Address Province must be filled")
	})
	j, _ := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}

	err := Submission(prov, st, h)(context.Background(), j)
	var he *opshold.HoldError
	if !errors.As(err, &he) || he.Fault != opshold.FaultPyPSXField || he.Field != "mailing_province" || he.Page != "52" || he.Section != "personal" {
		t.Fatalf("want a hold of mailing_province on page 52, got %#v", err)
	}
	if got := cdc.callOrder(); got != "personal" {
		t.Fatalf("nothing may run after the refusal, got %s", got)
	}
	if spec, held := opshold.Classify(j, 1, 8, err); !held || spec.Signature != "pypsx_filled_field|52|mailing_province" {
		t.Fatalf("the worker would not hold it: %+v", spec)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", j.ID)
	if !strings.Contains(got.Result, `"held_for_ops":true`) || strings.Contains(got.Result, `"action_required"`) {
		t.Fatalf("result %s", got.Result)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if strings.HasPrefix(app.CurrentPage, "submission:action_required:") || app.LastError != "" || app.Status == string(ledger.Submitted) {
		t.Fatalf("the person would see it: page=%s last_error=%q status=%s", app.CurrentPage, app.LastError, app.Status)
	}
}

// The person's own answer refused by CDC is still theirs to fix (TestSubmission_CDCRefusal-
// IsActionRequired keeps the profession case); the mailing city, which they type, too.
func TestSubmission_PersonsRefusedAnswerIsNotHeld(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	cdc := newFakeCDC("67", "69", "70", "73")
	h := cdc.handlers()
	h.Personal = cdc.stub("personal", func() error {
		return worker.Terminal("cgp validation 52/Proceed_mobile: Mailing Address City must be filled")
	})
	j, _ := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, h)(context.Background(), j)
	var he *opshold.HoldError
	if errors.As(err, &he) {
		t.Fatalf("held the person's answer: %v", err)
	}
	if _, held := opshold.Classify(j, 1, 8, err); held {
		t.Fatal("the worker would hold the person's answer")
	}
	if app, _ := st.GetApplication(context.Background(), "t1", "app1"); app.CurrentPage != "submission:action_required:personal" {
		t.Fatalf("page %s", app.CurrentPage)
	}
}

// #258: CDC shows the broker request sent and pyPSX cannot send updates. The person cannot
// do anything: held for the team, the problem kept for it (TestSubmission_SentRequestView-
// PressesNothing reads the #258 reference).
func TestSubmission_SentRequestViewIsHeld(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	if _, err := st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"}); err != nil {
		t.Fatal(err)
	}
	completeDraft(t, st)
	_ = st.SaveDraftSection(ctx, "t1", "app1", "personal", json.RawMessage(`{"details":{"full_name":"A","father_husband_name":"B","date_of_birth":"01/01/2000","gender":"F"},"address":{"permanent_address":"H 1","permanent_city":"0133","mailing_differs":false}}`))
	cdc := sentViewCDC{newOrderCDC{newFakeCDC("67", "69", "70", "73")}}
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j)
	var he *opshold.HoldError
	if !errors.As(err, &he) || he.Fault != opshold.FaultInternal || he.Section != "asset_class" {
		t.Fatalf("want a hold in asset_class, got %v", err)
	}
	if app, _ := st.GetApplication(ctx, "t1", "app1"); strings.HasPrefix(app.CurrentPage, "submission:action_required:") {
		t.Fatalf("page %s", app.CurrentPage)
	}
}

// D9: the replay's read of CDC's home. Sent to its broker there: marked submitted, and the
// loop closes the hold. Not sent: nothing moves (no "under review" for an unsent application).
func TestStatusScan_ReplayCheck(t *testing.T) {
	for _, sent := range []bool{true, false} {
		st := newIDStore(t)
		cdc := newFakeCDC()
		cdc.submitted, cdc.tagged = sent, sent
		ctx := context.Background()
		_ = st.UpdateProgress(ctx, "t1", "app1", "submission:personal")
		j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: StatusScanStep, Payload: []byte(`{"sub_step":"` + opshold.ReplayCheckSubStep + `","password":"pw"}`)})
		if err := StatusScan(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st)(ctx, j); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetJob(ctx, "t1", "app1", j.ID)
		var res struct {
			SubStep   string `json:"sub_step"`
			Submitted bool   `json:"submitted"`
		}
		_ = json.Unmarshal([]byte(got.Result), &res)
		if res.SubStep != opshold.ReplayCheckSubStep || res.Submitted != sent {
			t.Fatalf("sent=%v result %s", sent, got.Result)
		}
		app, _ := st.GetApplication(ctx, "t1", "app1")
		switch {
		case sent && (app.Status != string(ledger.Submitted) || app.CurrentPage != "submitted"):
			t.Fatalf("sent: status %s page %s", app.Status, app.CurrentPage)
		case !sent && (app.Status == string(ledger.Submitted) || app.CurrentPage != "submission:personal"):
			t.Fatalf("not sent: status %s page %s", app.Status, app.CurrentPage)
		}
	}
}
