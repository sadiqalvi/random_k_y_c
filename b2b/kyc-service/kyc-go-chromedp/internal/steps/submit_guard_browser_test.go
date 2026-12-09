package steps

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// In a real Chrome: with the guard on, only the listed Save As Draft leaves the browser.
func TestDraftGuardInChrome(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	var accepts, background atomic.Int32
	var last atomic.Value
	srv := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/wwv_flow.ajax" || r.URL.Path == "/other" {
			background.Add(1)
			return
		}
		if r.URL.Path == "/wwv_flow.accept" {
			accepts.Add(1)
			_ = r.ParseForm()
			last.Store(r.PostForm.Get("p_request"))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"redirectURL":"/done"}`)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><form id="wwvFlowForm" method="post" action="/wwv_flow.accept"><input type="hidden" name="p_flow_step_id" value="54"><input type="hidden" name="p_request" id="pRequest"><input id="P54_ZAKAT_STATUS" name="P54_ZAKAT_STATUS"></form>
<script>window.apex={submit:function(o){document.getElementById('pRequest').value=o.request;document.getElementById('wwvFlowForm').submit()},item:function(){return {setValue:function(){},getValue:function(){return ''}}}};</script>`)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "draft-guard", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	s := newLiveSession(tab.Ctx, srv.URL)
	if err := s.setGuard(tab.Ctx, draftGuard); err != nil {
		t.Fatal(err)
	}
	if err := s.navigate(tab.Ctx, "/page"); err != nil {
		t.Fatal(err)
	}
	for _, js := range []string{
		`apex.submit({request:'Submit'})`,
		`document.getElementById('wwvFlowForm').submit()`,
		`fetch('/wwv_flow.accept',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:'p_flow_step_id=62&p_request=Submit'}).catch(function(){});1`,
		`fetch('/wwv_flow.accept',{method:'POST',headers:{'` + replayHeader + `':'1','Content-Type':'application/x-www-form-urlencoded'},body:'p_flow_step_id=62&p_request=Submit'}).catch(function(){});1`,
	} {
		_ = chromedp.Run(tab.Ctx, chromex.Evaluate(js, nil))
		cgp.SleepCtx(ctx, 700*time.Millisecond)
		if n := accepts.Load(); n != 0 {
			t.Fatalf("%s reached the server", js)
		}
		_ = s.navigate(tab.Ctx, "/page")
	}
	_ = chromedp.Run(tab.Ctx, chromex.Evaluate(`['POST','GET'].forEach(function(m){fetch('/wwv_flow.ajax',{method:m}).catch(function(){})});fetch('/other',{method:'POST'}).catch(function(){});1`, nil))
	cgp.SleepCtx(ctx, 700*time.Millisecond)
	if n := background.Load(); n != 0 {
		t.Fatalf("%d background requests reached the server", n)
	}
	if _, err := s.Submit(ctx, cgp.SubmitSpec{URL: "/page", PageID: "54", Request: "Proceed_mobile", ExpectRedirect: true}); err == nil || accepts.Load() != 0 {
		t.Fatalf("a forward press was sent: %v", err)
	}
	if _, err := s.Submit(ctx, cgp.SubmitSpec{URL: "/page", PageID: "54", Request: "Save_as_Draft_zakat", ExpectRedirect: true, SkipValidate: true}); err != nil || accepts.Load() != 1 || last.Load() != "Save_as_Draft_zakat" {
		t.Fatalf("the draft did not go once: err %v, %d sent, %v", err, accepts.Load(), last.Load())
	}
}
