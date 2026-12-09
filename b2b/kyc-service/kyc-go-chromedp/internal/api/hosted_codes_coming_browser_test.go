package api

import (
	"context"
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

// Owner, 2026-12-06: "your cdc account, should be create your account or verify your account,
// with the email and sms otp already open so that i can enter them. also make sure to keep the
// resend button". While pyPSX registers from the start screen in the background, the step is
// "Create your CDC account" and CDC's two code boxes are open with Resend; Complete and Resend
// work once CDC has sent the codes.
func TestHostedCodeBoxesOpenWhileCodesComeInBrowser(t *testing.T) {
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
	hand, e := m.Handoff(ctx, app)
	if e != nil {
		t.Fatal(e)
	}
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, e := pool.Acquire(ctx, "hosted-codes-coming", 2*time.Minute)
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
		pctx, stop := context.WithTimeout(tab.Ctx, 30*time.Second)
		defer stop()
		if e := chromedp.Run(pctx, chromedp.Poll(expr, nil)); e != nil {
			var at string
			_ = chromedp.Run(tab.Ctx, chromedp.Evaluate(`document.body.innerText.slice(0,800)`, &at))
			t.Fatalf("%s: %v\n%s", what, e, at)
		}
	}
	if e := chromedp.Run(tab.Ctx, chromedp.Navigate(server.URL+"/kyc/hosted/#"+hand)); e != nil {
		t.Fatal(e)
	}
	poll("the first card", `typeof call==='function'&&!location.hash&&!$('entry').hidden`)
	// The CNIC gets its dashes as it is typed (owner, 2026-12-06).
	var shaped string
	eval(`(()=>{const c=$('cnic'),out=[];for(const v of ['42101','421010000','4210100003011','42101-0000301-19']){c.value=v;c.dispatchEvent(new Event('input'));out.push(c.value)}c.value='';return out.join('|')})()`, &shaped)
	if shaped != "42101|42101-0000|42101-0000301-1|42101-0000301-1" {
		t.Fatalf("CNIC as typed: %s", shaped)
	}
	eval(`(()=>{$('cnic').value='`+app.CNIC+`';$('path').value='new';$('email').value='owner@example.test';$('mobile').value='03000000000';$('intakeIssueDate').value='01/01/2015';$('intakeIBAN').value='PK36SCBL0000001123456702';$('consent').checked=true;$('entry').requestSubmit();return 1})()`, nil)
	poll("the code card", `!busy&&!$('verification').hidden`)
	eval(`(()=>{$('code').value='`+mail.code+`';$('verification').requestSubmit();return 1})()`, nil)
	poll("the work screen", `!busy&&!$('work').hidden`)
	finishFixtureWarm(t, st, app)

	// pyPSX registers in the background (no worker here: the sign-up stays queued).
	poll("the boxes open before CDC sent the codes",
		`$('accountTitle').textContent==='Create your CDC account'&&!$('codes').hidden&&!$('codesComing').hidden&&$('registration').hidden`+
			`&&$('register').disabled&&!$('resendCodes').hidden&&$('resendCodes').disabled&&$('resendCodes').textContent==='Resend codes'`)
	var queued bool
	for _, j := range mustJobs(t, st, app) {
		queued = queued || j.Step == "signup" && subStepOf(j.Payload) == "start"
	}
	if !queued {
		t.Fatal("the background registration was not queued")
	}
	// Typing while the codes come is kept; Enter sends nothing yet.
	eval(`(()=>{$('emailOTP').value='123456';$('codes').requestSubmit();return 1})()`, nil)
	time.Sleep(300 * time.Millisecond)
	var still string
	eval(`$('emailOTP').value+'|'+$('register').textContent`, &still)
	if still != "123456|Complete CDC registration" {
		t.Fatalf("a press before the codes: %s", still)
	}

	// CDC sent the codes: Complete works, Resend waits its minute, the boxes keep what was typed.
	for _, j := range mustJobs(t, st, app) {
		if j.Step == "signup" && activeJob(j.Status) {
			_ = st.SetJobResult(ctx, j.ID, `{"ok":true,"sub_step":"signup_start"}`)
			_ = st.CompleteJob(ctx, j.ID)
		}
	}
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:awaiting_otp")
	poll("the codes sent", `$('codesComing').hidden&&!$('register').disabled&&!$('codes').hidden&&!$('resendCodes').hidden&&$('emailOTP').value==='123456'`)

	// The date of issue pyPSX sends itself: no "Enter your CNIC's date of issue" while it runs;
	// the instruction (and the box) only once CDC refused it (owner, 2026-12-06).
	var lines string
	eval(`(()=>{const real=appState.canonical,out=[];for(const st of ['auto','failed']){appState.canonical={...real,checking_cdc:false,drawer:{step:'issue_date'},verification:{items:[{key:'account',status:'done'},{key:'issue_date',status:st}]}};renderDrawer();out.push(st+':'+$('drawer').textContent)}appState.canonical=real;renderDrawer();return out.join('|')})()`, &lines)
	if lines != "auto:|failed:Enter your CNIC's date of issue" {
		t.Fatalf("the date step's words: %q", lines)
	}

	// "I forgot my CDC password" is the whole Verify panel, from its top (owner, 2026-12-07: "it
	// should become the whole page of the popup rather than scroll down version"): no list, no
	// drawer, no sign-in; the two codes, Resend and Back. Back returns to the sign-in. A refused
	// code (a failed reset job, no "next") keeps the view.
	var recovery string
	eval(`(()=>{const real=appState,out=[];const shown=(id)=>{const e=$(id);return !!e&&e.offsetParent!==null};`+
		`const fake={...real,path:'existing',reconnect_required:true,credential_available:false,application:{...real.application,current_page:'',credential_linked_at:null},jobs:[{result:{next:'reset'}}]};`+
		`appState=fake;$('verifyPanel').showModal();$('verifySteps').querySelector('[data-step=account]').classList.remove('on');renderAccount(fake);`+
		`out.push([$('verifyPanel').classList.contains('recovering'),shown('verifyItems'),shown('verifyTitle'),shown('login'),shown('recover'),shown('codes'),[...$('codes').querySelectorAll('input')].some((i)=>i.offsetParent!==null),shown('reset'),shown('recoverIntro'),shown('recoverBack'),$('accountTitle').textContent].join(','));`+
		`$('recoverBack').click();out.push([$('verifyPanel').classList.contains('recovering'),shown('verifyItems'),shown('recoverBack')].join(','));`+
		`recoverLeft=false;recoverPressed=true;renderAccount({...fake,jobs:[{status:'FAILED'}]});out.push(String($('verifyPanel').classList.contains('recovering')));`+
		`recoverPressed=false;appState=real;renderAccount(real);$('verifyPanel').close();return out.join('|')})()`, &recovery)
	if recovery != "true,false,false,false,false,true,true,true,true,true,Reset your CDC password|false,true,false|true" {
		t.Fatalf("the recovery view: %s", recovery)
	}
	// Known issue #521 (2026-12-07): a press while the page's own background work holds it (a
	// redraw after CDC's form read) waits and runs; it was dropped, so "Change to a Normal account?"
	// closed and nothing was sent. A press during another press, and a second press while one
	// waits, are still refused (nothing is sent twice).
	var presses string
	awaitEval := func(expr string, out any) {
		t.Helper()
		if e := chromedp.Run(tab.Ctx, chromedp.Evaluate(expr, out, func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) })); e != nil {
			t.Fatalf("%s: %v", expr, e)
		}
	}
	awaitEval(`(async()=>{const out=[];const wait=(ms)=>new Promise((r)=>setTimeout(r,ms));`+
		`window.__ran=[];const bg=run(()=>wait(700),true);await wait(50);`+
		`const p1=run(async()=>{__ran.push('first')});const p2=run(async()=>{__ran.push('second')});await Promise.all([bg,p1,p2]);out.push(__ran.join('+'));`+
		`__ran=[];const u=run(()=>wait(300));await wait(50);await run(async()=>{__ran.push('during a press')});await u;out.push(__ran.join('+')||'refused');`+
		`$('message').textContent='';return out.join('|')})()`, &presses)
	if presses != "first|refused" {
		t.Fatalf("presses while the page is busy: %s", presses)
	}
}

func mustJobs(t *testing.T, st store.Store, app store.Application) []store.Job {
	t.Helper()
	jobs, e := st.ListJobs(context.Background(), app.Tenant, app.ID)
	if e != nil {
		t.Fatal(e)
	}
	return jobs
}
