package steps

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

func TestSignupPrefillDoesNotSubmitAndIsOneUse(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome disabled")
	}
	var posts, gets atomic.Int32
	server := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			fmt.Fprint(w, `{"redirectURL":"/signup-2"}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/signup-1") {
			gets.Add(1)
		}
		page := apexStubPage("form")
		page = strings.Replace(page, `<input id="P50_EMAIL_ADDRESS">`, `<input type="hidden" name="p_instance" value="synthetic-token"><input id="P63_USER"><input id="P63_EMAIL" onchange="apex.submit({request:'BAD'})"><input id="P63_MOBILE" oninput="apex.submit({request:'BAD'})">`, 1)
		fmt.Fprint(w, page)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, e := pool.Acquire(ctx, "prefill-guard", time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	defer tab.Release()
	session := newLiveSession(tab.Ctx, server.URL)
	sc := cgp.SignupContext{CNIC: "0000000000000", Email: "synthetic@example.test", Mobile: "03000000000", IntermediaryCode: "synthetic"}
	before := time.Now()
	if e = session.PrepareSignupIdentity(ctx, sc); e != nil {
		t.Fatal(e)
	}
	preparedMS := time.Since(before).Milliseconds()
	var filled bool
	if e = chromedp.Run(tab.Ctx, chromex.Evaluate(`document.querySelector('#P63_USER').value==='0000000000000'&&document.querySelector('#P63_EMAIL').value==='synthetic@example.test'&&document.querySelector('#P63_MOBILE').value==='03000000000'`, &filled)); e != nil || !filled || posts.Load() != 0 {
		t.Fatal("preparation did not quietly fill without submit")
	}
	spec := cgp.SubmitSpec{PageID: "63", Request: "Next", URL: cgp.SignupWarmURL(sc.IntermediaryCode), Items: map[string]string{"P63_USER": sc.CNIC, "P63_EMAIL": sc.Email, "P63_MOBILE": sc.Mobile}}
	if !session.consumePreparedSignup(tab.Ctx, spec) || session.consumePreparedSignup(tab.Ctx, spec) {
		t.Fatal("prepared form is not strictly one-use")
	}
	if e = session.PrepareSignupIdentity(ctx, sc); e != nil {
		t.Fatal(e)
	}
	_ = chromedp.Run(tab.Ctx, chromex.Evaluate(`document.querySelector('[name="p_instance"]').value='changed-token'`, nil))
	if session.consumePreparedSignup(tab.Ctx, spec) {
		t.Fatal("reused a changed protected form")
	}
	if e = session.PrepareSignupIdentity(ctx, sc); e != nil {
		t.Fatal(e)
	}
	spec.Items["P63_EMAIL"] = "changed@example.test"
	if session.consumePreparedSignup(tab.Ctx, spec) {
		t.Fatal("reused preparation for different contact details")
	}
	if posts.Load() != 0 || gets.Load() != 1 {
		t.Fatal("unexpected CDC operation during preparation")
	}
	t.Logf("synthetic_prepare_ms=%d submit_count=0", preparedMS)
}
