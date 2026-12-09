package steps

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Cross-gate audit fix 5: page 87 opens, then the same run reads CDC's home, so the
// canonical truth moves from declared to submitted at once (a Friday-night applicant
// is not left until Monday's weekday status check). Both submission paths: the
// hosted one that stops before the broker (profile_only) and the one that tags.
func TestDeclarationThenHomeMarksSubmitted(t *testing.T) {
	for _, stage := range []string{"profile_only", "full"} {
		t.Run(stage, func(t *testing.T) {
			st := newIDStore(t)
			completeDraft(t, st)
			cdc := newFakeCDC("67", "69", "70", "73")
			body := map[string]any{"password": "pw", "declaration_accepted": true}
			if stage == "profile_only" {
				body["profile_only"] = true
			}
			raw, _ := json.Marshal(body)
			j, _ := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: raw})
			prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}
			if err := Submission(prov, st, cdc.handlers())(context.Background(), j); err != nil {
				t.Fatal(err)
			}
			row, err := st.(store.ApplicationStates).GetApplicationState(context.Background(), "t1", "app1")
			if err != nil {
				t.Fatal(err)
			}
			truth := kycstate.ParseTruth(row.CDCTruth)
			// (The fixture's declaration handler stands in for page 86/87; the real one
			// records "declared", TestWorkerWritesHomeIntoTheTruth and journey 1 cover it.)
			if truth.ProfileStatus != kycstate.ProfileSubmitted || truth.ReadAt[kycstate.SourceHome].IsZero() {
				t.Fatalf("home after the declaration in the same run: profile %q home read %v", truth.ProfileStatus, truth.ReadAt[kycstate.SourceHome])
			}
			if j := kycstate.Evaluate(kycstate.Input{Truth: truth}); j.Stage != kycstate.StageUnderReview && j.Stage != kycstate.StageSubmitted {
				t.Fatalf("stage %s", j.Stage)
			}
		})
	}
}
