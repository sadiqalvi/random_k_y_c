package steps

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// homesSession serves CDC's home from a list, the last one again after its end.
type homesSession struct {
	*fakeCDC
	homes []string
	reads int
}

func (h *homesSession) Get(ctx context.Context, url string) (string, error) {
	i := min(h.reads, len(h.homes)-1)
	h.reads++
	return h.homes[i], nil
}

const emptyHomeHTML = `<html><body><a href="/cdc/cgp/r/centralized-gateway-portal/home">Home</a></body></html>`

// known-issues #557: CDC's home now and then opens with nothing on it for a submitted
// person. It cleared the status and notes, and the partner got a false "submitted" and
// then "needs_correction" webhook.
func TestStatusScan_EmptyHomeKeepsWhatCDCSaid(t *testing.T) {
	was := emptyHomeRetry
	emptyHomeRetry = 0
	defer func() { emptyHomeRetry = was }()
	ctx := context.Background()
	note := []cgp.Discrepancy{{Section: "Documents", FieldName: "CNIC Back", Note: "blurry"}}

	filled := newFakeCDC()
	filled.submitted, filled.tagged = true, true
	full, err := filled.Get(ctx, cgp.HomePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		homes []string
		reads int
		kept  bool
	}{
		{"empty twice: kept", []string{emptyHomeHTML}, 2, true},
		{"empty once: the second read is stored", []string{emptyHomeHTML, full}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newIDStore(t)
			if ok, err := st.TransitionStatus(ctx, "t1", "app1", ledger.Submitted); !ok || err != nil {
				t.Fatalf("submitted: %v %v", ok, err)
			}
			recordCDC(ctx, st, "t1", "app1", cgp.ResumeState{AccountType: "ASN", DiscrepancyCheck: true, Discrepancies: note,
				ProfileDrafts: []cgp.ProfileDraft{{ProfileID: "P1", Status: "Discrepant"}},
				Applications:  []cgp.ApplicationRow{{TranID: "2026-127953", Status: "Approval Pending at Intermediary"}}})
			before, _ := st.GetApplication(ctx, "t1", "app1")
			if before.ReviewStatus() != "needs_correction" {
				t.Fatalf("before: %s", before.ReviewStatus())
			}
			sess := &homesSession{fakeCDC: newFakeCDC(), homes: tc.homes}
			j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: StatusScanStep, Payload: []byte(`{"password":"pw"}`)})
			if err := StatusScan(&fakeWarmProvider{sessions: []cgp.IdentitySession{sess}, instance: "1"}, st)(ctx, j); err != nil {
				t.Fatal(err)
			}
			if sess.reads < 2 || tc.reads > 0 && sess.reads != tc.reads {
				t.Fatalf("home read %d times", sess.reads)
			}
			got, _ := st.GetJob(ctx, "t1", "app1", j.ID)
			var res struct {
				Empty bool `json:"empty_home"`
			}
			_ = json.Unmarshal([]byte(got.Result), &res)
			if res.Empty != tc.kept {
				t.Fatalf("result %s", got.Result)
			}
			if !tc.kept {
				return
			}
			after, _ := st.GetApplication(ctx, "t1", "app1")
			row, _ := st.(store.ApplicationStates).GetApplicationState(ctx, "t1", "app1")
			if after.ReviewStatus() != "needs_correction" || after.CDCStatus != before.CDCStatus || row.CurrentStage != kycstate.StageNeedsCorrection {
				t.Fatalf("after an empty home: %s, CDC %q, stage %s", after.ReviewStatus(), after.CDCStatus, row.CurrentStage)
			}
			if after.CDCCheckedAt == nil || !after.CDCCheckedAt.Equal(*before.CDCCheckedAt) {
				t.Fatal("an empty home counts as a status read")
			}
		})
	}
}

// An empty home is only refused for a submitted application CDC has already spoken of,
// and an answer CDC does give (notes gone, a new status) is stored as before.
func TestEmptyHomeOnlyWhereCDCHasSpoken(t *testing.T) {
	sub := store.Application{Status: string(ledger.Submitted), CDCStatus: "Approval Pending at Intermediary"}
	for _, tc := range []struct {
		name string
		app  store.Application
		home cgp.ResumeState
		want bool
	}{
		{"submitted, nothing shown", sub, cgp.ResumeState{AccountType: "ASN"}, true},
		{"not submitted yet", store.Application{Status: "IN_PROGRESS"}, cgp.ResumeState{}, false},
		{"just submitted, no status read", store.Application{Status: string(ledger.Submitted)}, cgp.ResumeState{}, false},
		{"a profile card is shown", sub, cgp.ResumeState{ProfileDrafts: []cgp.ProfileDraft{{Status: "Approved"}}}, false},
		{"another broker's row is shown", sub, cgp.ResumeState{Applications: []cgp.ApplicationRow{{ElementName: "OTHER"}}}, false},
		{"notes are shown", sub, cgp.ResumeState{DiscrepancyCheck: true}, false},
	} {
		if got := emptyHome(tc.app, tc.home); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
