package steps

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Page 50.4 as CDC drew it for 10bcfca1 on 2026-11-22 and 2026-11-23: the IBAN on
// the page, its status in words, no image (known-issues #453).
const page50IBANNotVerified = `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="Y">` +
	`<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y"><input type="hidden" id="P50_PMD_VERIFIED" value="Y">` +
	`<input type="text" id="P50_IBAN" value="PK36SCBL0000001123456702">` +
	`<textarea id="P50_IBAN_STATUS_NON_VER">IBAN has not been verified. Please input correct IBAN in 'Identity Verification' section or contact CDCPL at Toll-Free number 0800-12345.</textarea>`

// Owner, 2026-11-23 (option A): CDC takes an IBAN it has not verified and lets the
// application on (page 62 opened with it), so the IBAN step completes, with CDC's
// words as a warning (iban_verified false; digits masked). Identity is done.
func TestIBANNotVerifiedByCDCGoesOnWithAWarning(t *testing.T) {
	st := newIDStore(t)
	fs := &fakeIDSession{ibanAfter: page50IBANNotVerified}
	job := idJobIn(t, st, `{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`)
	if err := Identity(&fakeProvider{sess: fs}, st)(context.Background(), job); err != nil {
		t.Fatalf("an IBAN CDC took but did not verify: %v, want done with a warning", err)
	}
	got, _ := st.GetJob(context.Background(), "t1", "app1", job.ID)
	if !strings.Contains(got.Result, `"iban_verified":false`) || !strings.Contains(got.Result, "has not been verified") || strings.Contains(got.Result, "12345") || !strings.Contains(got.Result, `"ok":true`) {
		t.Fatalf("result: %s", got.Result)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if !app.IdentityDone() {
		t.Fatalf("progress %q: identity must be done", app.CurrentPage)
	}
}

// A verdict CDC does not give (no status on the page) is left as before: done.
func TestIBANWithNoVerdictIsAsBefore(t *testing.T) {
	st := newIDStore(t)
	job, err := runIdentityJob(t, st, &fakeProvider{sess: &fakeIDSession{}}, `{"password":"pw","sub_step":"iban_verify","iban":"PK36SCBL0000001123456702"}`)
	if err != nil {
		t.Fatalf("iban_verify: %v", err)
	}
	if strings.Contains(job.Result, "iban_verified") {
		t.Fatalf("no warning without CDC's verdict: %s", job.Result)
	}
}

// hubGateCDC is CDC's new order with the hub's "Submit Asset Class" drawn disabled
// until page 50.4's "Verify IBAN & Proceed Next" is pressed (as read on 10bcfca1:
// disabled on 2026-11-22, enabled on 2026-11-23 right after that press), or for
// good when stuck is set. A press of the disabled button fails as the live
// session's does (a step error at once).
type hubGateCDC struct {
	newOrderCDC
	stuck bool
	mu2   sync.Mutex
	ibans int
}

const hubForwardButton = `<button class="t-Button t-Button--hot" %s type="button" id="Button2"><span class="t-Button-label">Submit Asset Class</span></button>`

func (f *hubGateCDC) enabled() bool {
	f.mu2.Lock()
	defer f.mu2.Unlock()
	return f.ibans > 0 && !f.stuck
}
func (f *hubGateCDC) Get(ctx context.Context, url string) (string, error) {
	html, err := f.newOrderCDC.Get(ctx, url)
	if strings.Contains(url, "investor-documents") {
		attr := `disabled=""`
		if f.enabled() {
			attr = ""
		}
		html = strings.Replace(html, "</html>", strings.Replace(hubForwardButton, "%s", attr, 1)+"</html>", 1)
	}
	return html, err
}
func (f *hubGateCDC) Submit(ctx context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	if spec.Request == "Proceed_RAAST_Verification" {
		f.mu2.Lock()
		f.ibans++
		f.mu2.Unlock()
		f.mu.Lock()
		f.calls = append(f.calls, "verify_iban")
		f.mu.Unlock()
		return cgp.SubmitResult{OK: true}, nil
	}
	if spec.PageID == "56" && spec.ClickLabel == cgp.HubForwardLabel && !f.enabled() {
		return cgp.SubmitResult{}, &cgp.StepError{Page: "56", Request: spec.ClickLabel, Message: "CDC drew \"Submit Asset Class\" disabled, so pressing it does nothing"}
	}
	return f.newOrderCDC.Submit(ctx, spec)
}

func runHubGate(t *testing.T, cdc *hubGateCDC) (store.Store, store.Job, error) {
	t.Helper()
	st := store.NewMemory()
	ctx := context.Background()
	if _, err := st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"}); err != nil {
		t.Fatal(err)
	}
	completeDraft(t, st)
	cdc.page50 = page50IBANNotVerified
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j)
	got, _ := st.GetJob(ctx, "t1", "app1", j.ID)
	return st, got, err
}

// The 22 Nov case, replayed: every page and document sent, then the hub's button
// disabled. The submission presses page 50.4's last button again, the button is
// enabled, and the application is submitted with its broker request. Before the
// fix the press of the disabled button waited, failed, and the job tried 8 times.
func TestSubmissionPressesPage50AgainWhenTheHubButtonIsDisabled(t *testing.T) {
	cdc := &hubGateCDC{newOrderCDC: newOrderCDC{newFakeCDC("67", "69", "70", "73")}}
	st, job, err := runHubGate(t, cdc)
	if err != nil {
		t.Fatalf("submission: %v (%s)", err, job.Result)
	}
	order := cdc.callOrder()
	if !strings.Contains(order, "verify_iban,submit_asset_class,submit_profile,declaration") || strings.Index(order, "upload") > strings.Index(order, "verify_iban") {
		t.Fatalf("buttons pressed: %s", order)
	}
	app, _ := st.GetApplication(context.Background(), "t1", "app1")
	if app.Status != "SUBMITTED" {
		t.Fatalf("status %s, want SUBMITTED", app.Status)
	}
}

// The button stays disabled even after page 50.4: the run stops at once for a
// person (no eight tries, nothing submitted), and the owner is emailed.
func TestSubmissionStopsWhenTheHubButtonStaysDisabled(t *testing.T) {
	var mu sync.Mutex
	var mails []string
	SetOwnerAlert(func(_ context.Context, subject, text string) error {
		mu.Lock()
		mails = append(mails, subject+"\n"+text)
		mu.Unlock()
		return nil
	})
	defer SetOwnerAlert(nil)
	cdc := &hubGateCDC{newOrderCDC: newOrderCDC{newFakeCDC("67", "69", "70", "73")}, stuck: true}
	st, job, err := runHubGate(t, cdc)
	if err == nil || !worker.IsTerminal(err) {
		t.Fatalf("a hub button disabled for good: %v, want a final stop", err)
	}
	if order := cdc.callOrder(); strings.Contains(order, "submit_asset_class") || strings.Contains(order, "submit_profile") || !strings.Contains(order, "verify_iban") {
		t.Fatalf("buttons pressed: %s", order)
	}
	if !strings.Contains(job.Result, `"action_required":true`) || !strings.Contains(job.Result, "disabled") {
		t.Fatalf("result: %s", job.Result)
	}
	// The worker's dead letter tells the owner, with no CNIC in it.
	SubmissionDeadLetter(st)(job, err.Error())
	mu.Lock()
	defer mu.Unlock()
	if len(mails) != 1 || !strings.Contains(mails[0], "did not reach CDC") || !strings.Contains(mails[0], "asset_class") || strings.Contains(mails[0], "4210100000011") {
		t.Fatalf("owner mail: %q", mails)
	}
}

// Page 50.4 verified, as CDC drew it for test account 2009 on 2026-11-23.
const page50IBANVerified = `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="Y">` +
	`<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y"><input type="hidden" id="P50_PMD_VERIFIED" value="Y">` +
	`<input type="hidden" id="P50_IBAN_DISABLE_CHECK" value="disabled"><input type="hidden" id="P50_RAAST_CHECK" value="Y">` +
	`<input type="hidden" id="P50_RAAST_VERIFIED1" value="cgp/r/101/files/static/v692/tick_green.png">` +
	`<input type="text" id="P50_IBAN" value="PK36SCBL0000001123456702">` +
	`<textarea id="P50_IBAN_STATUS">Your IBAN has been verified successfully.
 Click "Proceed to Next Step" to proceed.</textarea>`

// Owner, 2026-11-23: CDC gives the IBAN's verdict on the page refresh after the
// press; when the identity step did not get it, the submission checks again. An
// IBAN CDC has verified by then clears the IBAN step's warning; one still not
// verified keeps it, and the submission goes on either way.
func TestSubmissionChecksTheIBANAgain(t *testing.T) {
	for _, tc := range []struct {
		name, page50 string
		cleared      bool
	}{
		{"verified by now", page50IBANVerified, true},
		{"still not verified", page50IBANNotVerified, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := store.NewMemory()
			if _, err := st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"}); err != nil {
				t.Fatal(err)
			}
			completeDraft(t, st)
			ij, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "identity", Payload: []byte(`{"sub_step":"iban_verify"}`)})
			_ = st.SetJobResult(ctx, ij.ID, `{"ok":true,"sub_step":"iban_verify","iban_verified":false,"detail":"IBAN PK36…6702 sent; CDC has not verified it: IBAN has not been verified."}`)
			_ = st.CompleteJob(ctx, ij.ID)
			cdc := &hubGateCDC{newOrderCDC: newOrderCDC{newFakeCDC("67", "69", "70", "73")}, ibans: 1}
			cdc.page50 = tc.page50
			j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
			if err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j); err != nil {
				t.Fatalf("submission: %v", err)
			}
			got, _ := st.GetJob(ctx, "t1", "app1", ij.ID)
			if cleared := strings.Contains(got.Result, `"iban_verified":true`); cleared != tc.cleared {
				t.Fatalf("IBAN step after the submission: %s", got.Result)
			}
			if tc.cleared && (!strings.Contains(got.Result, "CDC verified it at submission") || !strings.Contains(got.Result, "has not been verified")) {
				t.Fatalf("the press's words and the later verdict both kept: %s", got.Result)
			}
			if app, _ := st.GetApplication(ctx, "t1", "app1"); app.Status != "SUBMITTED" {
				t.Fatalf("status %s, want SUBMITTED", app.Status)
			}
		})
	}
}
