package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// The hosted page's code form in a real browser (issues 2, 3, 7 and 9 of the 2026-12-02
// report): what was typed stays until CDC took it, a wrong code can be corrected, Resend
// is there with the server's times, and a phone's SMS code never lands in the email boxes.
func TestHostedCodeFormInBrowser(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, raw, v := newRetainingServer(t)
	st := raw.(*store.Memory)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st, Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	srv := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "")
	handler := srv.Router()
	app := createApp(t, handler, "good")
	app.Tenant = "t1"
	server := testutil.BrowserServer(t, handler)
	defer server.Close()
	srv.hostedOrigin = server.URL
	// A verified session on a registration whose codes CDC sent two minutes ago.
	st.SetClock(func() time.Time { return time.Now().Add(-2 * time.Minute) })
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: "signup", Payload: []byte(`{"sub_step":"start"}`)})
	_ = st.SetJobResult(ctx, j.ID, `{"ok":true,"sub_step":"signup_start"}`)
	_ = st.CompleteJob(ctx, j.ID)
	st.SetClock(time.Now)
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:awaiting_otp")
	hand, e := m.Handoff(ctx, app)
	if e != nil {
		t.Fatal(e)
	}
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, e := pool.Acquire(ctx, "hosted-codes", 2*time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	defer tab.Release()
	eval := func(expr string, out any) {
		t.Helper()
		if e := chromedp.Run(tab.Ctx, chromedp.Evaluate(expr, out)); e != nil {
			t.Fatalf("%s: %v", expr, e)
		}
	}
	poll := func(what, expr string) {
		t.Helper()
		pctx, stop := context.WithTimeout(tab.Ctx, 25*time.Second)
		defer stop()
		if e := chromedp.Run(pctx, chromedp.Poll(expr, nil)); e != nil {
			var at string
			_ = chromedp.Run(tab.Ctx, chromedp.Evaluate(`document.body.innerText.slice(0,600)`, &at))
			t.Fatalf("%s: %v\n%s", what, e, at)
		}
	}
	if e := chromedp.Run(tab.Ctx, chromedp.Navigate(server.URL+"/kyc/hosted/#"+hand)); e != nil {
		t.Fatal(e)
	}
	poll("the first card", `typeof call==='function'&&!location.hash&&!$('entry').hidden`)
	eval(`(()=>{$('cnic').value='`+app.CNIC+`';$('path').value='new';$('email').value='owner@example.test';$('mobile').value='03000000000';$('intakeIssueDate').value='01/01/2015';$('intakeIBAN').value='PK36SCBL0000001123456702';$('consent').checked=true;$('entry').requestSubmit();return 1})()`, nil)
	poll("the code card", `!busy&&!$('verification').hidden`)
	eval(`(()=>{$('code').value='`+mail.code+`';$('verification').requestSubmit();return 1})()`, nil)
	poll("the code form with Resend", `!busy&&!$('work').hidden&&!$('codes').hidden&&!$('resendCodes').hidden`)
	finishFixtureWarm(t, st, app)

	// The phone's SMS code fills the SMS boxes only.
	var fills struct{ Email, SMS, Verify string }
	var b string
	eval(`JSON.stringify(Object.fromEntries([['Email','emailOTP'],['SMS','smsOTP'],['Verify','identityEmailCode']].map(([k,id])=>[k,[...$(id).nextElementSibling.querySelectorAll('input')].map(i=>i.autocomplete).join(',')])))`, &b)
	_ = json.Unmarshal([]byte(b), &fills)
	if strings.Contains(fills.Email, "one-time-code") || strings.Contains(fills.Verify, "one-time-code") || !strings.HasPrefix(fills.SMS, "one-time-code,") {
		t.Fatalf("autofill: %+v", fills)
	}
	// Two minutes in: about two minutes left, Resend ready.
	var timer string
	eval(`$('codeTimer').textContent+'|'+$('resendCodes').textContent+'|'+$('resendCodes').disabled`, &timer)
	if !strings.Contains(timer, "These codes work for 1:") && !strings.Contains(timer, "These codes work for 2:0") || !strings.HasSuffix(timer, "|Resend codes|false") {
		t.Fatalf("timer: %s", timer)
	}

	next := func(subStep string) store.Job { // kyc-worker takes the newest queued sign-up step
		t.Helper()
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			jobs, _ := st.ListJobs(ctx, app.Tenant, app.ID)
			for _, j := range jobs {
				if j.Step == "signup" && activeJob(j.Status) && subStepOf(j.Payload) == subStep {
					return j
				}
			}
		}
		t.Fatalf("no %s job", subStep)
		return store.Job{}
	}
	// A wrong code: while CDC checks, the boxes keep it and the button says Verifying; then
	// the reason is in the form, the boxes still hold what was typed, the button is back.
	eval(`(()=>{$('emailOTP').value='111111';$('smsOTP').value='222222';$('register').click();return 1})()`, nil)
	poll("Verifying", `$('register').textContent==='Verifying…'&&$('emailOTP').value==='111111'&&$('smsOTP').value==='222222'`)
	job := next("register")
	if e := st.FailJob(ctx, job.ID, "OTP doesn't match. Please input correct SMS OTP.", true, 0); e != nil {
		t.Fatal(e)
	}
	poll("the reason in the form", `!busy&&$('codes').querySelector('.codeError')?.textContent.includes('SMS OTP')`)
	var kept string
	eval(`$('emailOTP').value+'|'+$('smsOTP').value+'|'+$('register').textContent+'|'+$('register').classList.contains('pending')+'|'+$('codes').hidden+'|'+$('resendCodes').hidden`, &kept)
	if kept != "111111|222222|Complete CDC registration|false|false|false" {
		t.Fatalf("after a wrong code: %s", kept)
	}
	// Resend: the old codes go, the server's minute starts, and the server holds it.
	eval(`(()=>{$('resendCodes').click();return 1})()`, nil)
	job = next("resend_otp")
	_ = st.SetJobResult(ctx, job.ID, `{"ok":true,"sub_step":"signup_resend"}`)
	_ = st.CompleteJob(ctx, job.ID)
	poll("the wait", `!busy&&$('emailOTP').value===''&&$('smsOTP').value===''&&$('resendCodes').disabled&&/^Resend codes in [1-9][0-9]? s$/.test($('resendCodes').textContent)&&$('codeTimer').textContent.startsWith('These codes work for 3:')&&!$('codes').querySelector('.codeError').textContent`)
	eval(`(()=>{codeAt-=70000;paintCodes();$('resendCodes').click();return 1})()`, nil) // a clock that runs ahead
	poll("the server's own wait", `!busy&&$('codes').querySelector('.codeError').textContent.includes('Codes were just sent')`)

	// The right codes: taken, and only now the boxes empty.
	eval(`(()=>{$('emailOTP').value='333333';$('smsOTP').value='444444';$('register').click();return 1})()`, nil)
	job = next("register")
	_ = st.SetJobResult(ctx, job.ID, `{"ok":true,"sub_step":"signup_register","next":"sign_in"}`)
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:complete")
	_ = st.CompleteJob(ctx, job.ID)
	poll("the boxes empty after success", `!busy&&$('emailOTP').value===''&&$('smsOTP').value===''&&$('codes').hidden&&$('resendCodes').hidden`)

	// The code forms after the sign-in keep their codes the same way.
	for _, f := range [][3]string{{"verifyEmail", "identityEmailCode", "email_verify"}, {"verifySMS", "identitySMSCode", "sms_verify"}} {
		var got string
		if e := chromedp.Run(tab.Ctx, chromedp.Evaluate(`(async()=>{const real=call,seen=[];call=async(a,x)=>{seen.push(x?.operation+':'+x?.otp);throw Error('OTP is not right')};
$('`+f[1]+`').value='987654';$('`+f[0]+`').requestSubmit();await new Promise(r=>setTimeout(r,300));
const bad=$('`+f[1]+`').value+'|'+$('`+f[0]+`').querySelector('.codeError')?.textContent;
const refreshed=refresh;refresh=async()=>{};call=async()=>({});$('`+f[0]+`').requestSubmit();await new Promise(r=>setTimeout(r,300));
const good=$('`+f[1]+`').value+'|'+$('`+f[0]+`').querySelector('.codeError').textContent;call=real;refresh=refreshed;return seen[0]+' '+bad+' '+good})()`, &got, awaitPromise)); e != nil {
			t.Fatal(e)
		}
		if got != f[2]+":987654 987654|OTP is not right |" {
			t.Errorf("%s: %q", f[0], got)
		}
	}
	// A CDC password is still emptied at once.
	var pw string
	if e := chromedp.Run(tab.Ctx, chromedp.Evaluate(`(async()=>{const real=call;call=async()=>{throw Error('no')};$('cdcPassword').value='typed';$('login').requestSubmit();const now=$('cdcPassword').value;await new Promise(r=>setTimeout(r,200));call=real;return '['+now+']'})()`, &pw, awaitPromise)); e != nil || pw != "[]" {
		t.Fatalf("the CDC password box: %q %v", pw, e)
	}

	// Issue 9: without the canonical journey the fallback waits for the form (the line was
	// commented out by a missing line break).
	var guard string
	eval(`(()=>{const c=appState.canonical_journey,k=appState.canonical;appState.canonical_journey=false;appState.canonical=null;const ready=formModel.form_ready,was=current;const on=r=>{formModel.form_ready=r;$('loading').hidden=r?false:true;$('profileForms').hidden=r;firstOpen=()=>'profile';shown=allowed=()=>true;current='profile';showStepInner();return $('loading').hidden+','+$('profileForms').hidden+','+$('stepNext').disabled+','+current};
const out=on(false)+' '+on(true);appState.canonical_journey=c;appState.canonical=k;formModel.form_ready=ready;current=was;hideWait();return out})()`, &guard)
	if !strings.HasPrefix(guard, "false,true,true,profile true,false,") {
		t.Fatalf("the fallback's loading guard: %s", guard)
	}
}

func awaitPromise(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) }
