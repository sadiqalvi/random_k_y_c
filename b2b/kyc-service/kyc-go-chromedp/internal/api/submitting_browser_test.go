package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
)

// The hosted page after Submit, in Chromium on the real script (owner, 2026-12-14): while
// the send runs the person sees "being submitted", not the form, even with an older failed
// send in the list; a failed newest send goes back to Review (rightly: nothing reached CDC);
// once sent, the page says so with CDC's reference. The job list comes newest first
// (TestSubmissionReadsAsBeingSentUntilCDCHasIt).
func TestHostedPageShowsBeingSubmittedInChromium(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	srv, _, _, _, _ := embedServer(t)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "hosted-submitting", 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(ts.URL+"/kyc/hosted/"), chromedp.Poll(`typeof showStep==='function'&&typeof sentJob==='function'`, nil, chromedp.WithPollingTimeout(20*time.Second))); err != nil {
		t.Fatal(err)
	}
	script := `(async()=>{
window.fetch=()=>new Promise(()=>{}); // no server round trips: the page is driven by appState alone
const out={};
const failed={job_id:'old',step:'submission',status:'FAILED',done:true,succeeded:false,message:'CDC did not accept a document.'};
appState={application:{status:'IN_PROGRESS'},jobs:[{job_id:'new',step:'submission',status:'CLAIMED',done:false,succeeded:false},failed]};
showStep();
out.running=current;out.runningText=$('sentStatus').textContent;out.navHidden=$('stepNav').hidden;
appState={application:{status:'IN_PROGRESS'},jobs:[failed]};
const j=sentJob();out.failedIsSent=!!(j&&!(j.done&&!j.succeeded));
appState={application:{status:'SUBMITTED'},jobs:[{job_id:'new',step:'submission',status:'COMPLETED',done:true,succeeded:true,result:{reference_id:'2026-158010'}},failed]};
showStep();
out.sent=current;out.sentText=$('sentStatus').textContent;
return JSON.stringify(out)})()`
	var raw string
	if err := chromedp.Run(tab.Ctx, chromedp.Evaluate(script, &raw, func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) })); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Running      string `json:"running"`
		RunningText  string `json:"runningText"`
		NavHidden    bool   `json:"navHidden"`
		FailedIsSent bool   `json:"failedIsSent"`
		Sent         string `json:"sent"`
		SentText     string `json:"sentText"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	if out.Running != "sent" || out.RunningText != "Status: being submitted to CDC." || !out.NavHidden {
		t.Errorf("while the send runs: screen %q, %q, nav hidden %v", out.Running, out.RunningText, out.NavHidden)
	}
	if out.FailedIsSent {
		t.Error("a failed newest send was shown as sent: Review must open with why")
	}
	if out.Sent != "sent" || out.SentText != "Submitted to CDC (reference 2026-158010)." {
		t.Errorf("once sent: screen %q, %q", out.Sent, out.SentText)
	}
}
