package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The owner (2026-12-14): after Submit, a person who opens the application at once must
// see it being sent, never the form, until CDC has it; then the steps after it. On 12-09
// the two returns to the form came after the send had failed (the province 14:14, a
// document 17:35, b4931fa1), the case that rightly reopens Review. This keeps both: a
// running send reads "submitting" for partners and the journey, and the hosted page's job
// list puts the running send before an older failed one (sentJob takes the first).
func TestSubmissionReadsAsBeingSentUntilCDCHasIt(t *testing.T) {
	f := newUIFixture(t)
	f.verify("existing")
	ctx := context.Background()
	st := f.s.st
	tenant, id := f.app.Tenant, f.app.ID
	// What a hosted partner reads for the application (safeApp: GET /v1/kyc/applications/{id}
	// of a sealed, hosted application, as test3's are).
	partner := func() (string, string) {
		t.Helper()
		m := f.application()
		status, _ := m["status"].(string)
		stage, _ := m["stage_key"].(string) // "stage" is its words
		return status, stage
	}
	firstSend := func() (string, bool) {
		t.Helper()
		rec := f.hosted("state", map[string]any{})
		var out struct {
			Jobs []struct {
				JobID string `json:"job_id"`
				Step  string `json:"step"`
				Done  bool   `json:"done"`
			} `json:"jobs"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("hosted state: %d %s", rec.Code, rec.Body.String())
		}
		for _, j := range out.Jobs {
			if j.Step == "submission" {
				return j.JobID, j.Done
			}
		}
		return "", false
	}

	// An earlier send CDC refused: not sent, so the form (Review) is right.
	old, err := st.EnqueueJob(ctx, store.Job{Tenant: tenant, ApplicationID: id, Step: "submission", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FailJob(ctx, old.ID, "submission: action required in documents", true, 0); err != nil {
		t.Fatal(err)
	}
	if status, stage := partner(); status == "submitting" || stage != "submission_failed" {
		t.Fatalf("after a failed send: %s / %s, want not submitting / submission_failed", status, stage)
	}
	time.Sleep(5 * time.Millisecond) // the next send is newer on every clock

	// Submit again: while it runs, everyone reads "being sent".
	cur, err := st.EnqueueJob(ctx, store.Job{Tenant: tenant, ApplicationID: id, Step: "submission", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if status, stage := partner(); status != "submitting" || stage != "submitting" {
		t.Fatalf("while the send runs: %s / %s, want submitting / submitting", status, stage)
	}
	if next := f.journey()["next"]; next != "submitting" {
		t.Fatalf("journey next while the send runs: %v", next)
	}
	if job, done := firstSend(); job != cur.ID || done {
		t.Fatalf("hosted page's first send: %s done=%v, want the running %s (the failed %s is older)", job, done, cur.ID, old.ID)
	}

	// CDC has it: submitted, and the steps after it.
	if err := st.CompleteJob(ctx, cur.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionStatus(ctx, tenant, id, ledger.Submitted); err != nil {
		t.Fatal(err)
	}
	if status, stage := partner(); status != "submitted" || stage != "submitted" {
		t.Fatalf("after CDC has it: %s / %s, want submitted / submitted", status, stage)
	}
}
