package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The job error b2c's tester saw in the review section on 2026-11-23 (H52).
const h52JobError = "max attempts (8) reached: submission: open page 62: CDC did not answer 56/ within 30s (no response, page did not move)"

// failedSubmission is the newest submission job as the hosted page's state lists it
// (pageJob; the secure fields' model listed it the same way until Step 2b).
func failedSubmission(t *testing.T, f *uiFixture) jobStatusResp {
	t.Helper()
	ctx := context.Background()
	jobs, err := f.s.st.ListJobs(ctx, f.app.Tenant, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	var newest *store.Job
	for i := range jobs {
		if jobs[i].Step == "submission" && (newest == nil || !jobs[i].CreatedAt.Before(newest.CreatedAt)) {
			newest = &jobs[i]
		}
	}
	if newest == nil {
		t.Fatal("no submission job")
	}
	return f.s.pageJob(ctx, *newest)
}

// Partner report H52 (2026-11-23, application 10bcfca1): after a failed send the
// review section printed the job's error. The model now carries the error log's
// kind and a fixed sentence for it, and the review section shows the sentence.
func TestAFailedSendSaysWhatToDo(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, result, errText, logged, kind, says string
	}{
		{"CDC did not answer, before the error log", `{"ok":false,"sub_step":"submission","phase":"asset_class"}`, h52JobError, "", errlog.CDCDown, "CDC did not answer. Your answers are saved: submit again in a few minutes."},
		{"the bank account not verified", `{"ok":false,"sub_step":"submission","action_required":true,"section":"asset_class","reason":"iban_not_verified"}`, "submission: action required in asset_class: CDC keeps \"Submit Asset Class\" disabled", "", errlog.IBANNotVerified, "CDC has not verified your bank account yet"},
		{"CDC holds it for its own reason", `{"ok":false,"sub_step":"submission","action_required":true,"section":"asset_class","reason":"cdc_held"}`, "submission: action required in asset_class: ...", "", errlog.CDCHeld, "CDC did not take your application yet."},
		{"from the error log", `{"ok":false,"sub_step":"submission"}`, "submission: page 52: cgp validation 52/Save: ...", errlog.CDCRefused, errlog.CDCRefused, "CDC did not accept one of your answers."},
		{"nothing says why", `{"ok":false,"sub_step":"submission"}`, "submission: something else", "", "", "Your application was not sent to CDC. Your answers are saved: submit again."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUIFixture(t)
			job, _ := f.s.st.EnqueueJob(ctx, store.Job{Tenant: f.app.Tenant, ApplicationID: f.app.ID, Step: "submission", Payload: []byte(`{"sub_step":"submission"}`)})
			_ = f.s.st.SetJobResult(ctx, job.ID, tc.result)
			_ = f.s.st.FailJob(ctx, job.ID, tc.errText, true, 0)
			if tc.logged != "" {
				el := f.s.st.(store.ErrorLog)
				if err := el.RecordErrors(ctx, []store.ErrorEntry{{At: time.Now().UTC(), Tenant: f.app.Tenant, ApplicationID: f.app.ID, Source: errlog.SourceStep, Kind: tc.logged, Step: "submission", JobID: job.ID, Outcome: store.OutcomeFailed}}); err != nil {
					t.Fatal(err)
				}
			}
			j := failedSubmission(t, f)
			if j.Kind != tc.kind || !strings.HasPrefix(j.Message, tc.says) {
				t.Fatalf("kind %q message %q; want %q, %q", j.Kind, j.Message, tc.kind, tc.says)
			}
			for _, internal := range []string{"max attempts", "page 62", "56/", "action required", "cgp validation", "Submit Asset Class"} {
				if strings.Contains(j.Message, internal) {
					t.Fatalf("the sentence carries %q: %q", internal, j.Message)
				}
			}
		})
	}
}
