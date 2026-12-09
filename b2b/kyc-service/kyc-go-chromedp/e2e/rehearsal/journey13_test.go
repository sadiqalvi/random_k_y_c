//go:build rehearsal

package rehearsal

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// ---- 13. Stage 2: the type switch on CDC (B3) and the no-redirect mode (2026-12-04) ----
//
// The owner's Stage 2 as a person meets it, in Chromium, through nginx, on fake-cdc:
//
//   - B3 (hosted only, H1): an existing CDC account signed in on pyPSX's hosted page,
//     with a draft and nothing submitted. The one type pill (#4) offers the switch with
//     contract 113/Save. Normal asks first (Q10); Continue makes the worker press CDC's
//     Change Account Type button on page 52.1 (CDC draws no link there: its script asks
//     the server for page 113's address), save page 113, and read CDC's home again. CDC
//     holds Normal; the liveness and the mobile are asked again (L22); a Sahulat income
//     on the saved form is asked again ("choose again"). Back to Sahulat: no words first,
//     CDC holds Sahulat, the income on the form is valid again.
//   - The no-redirect mode: the partner's page on https://partner.test:8443 (registered
//     for REHEARSAL_PARTNER in KYC_PARTNER_EMBED_ORIGINS) loads
//     https://kyc.pypsx.com/kyc/hosted/assets/pypsx-embed.js through nginx and opens the
//     handoff's embed_url in its modal. The page in the frame works with its session in
//     memory (a header, no third-party cookie), reaches the form, tells the partner
//     'ready' and each step with no personal data, and closes on the ×.

func TestJourney13TypeSwitchOnCDCAndEmbed(t *testing.T) {
	if os.Getenv("REHEARSAL_BROWSER") != "1" {
		t.Skip("runs in the journeys-browser service (Chromium)")
	}
	t.Setenv("REHEARSAL_NGINX", env("REHEARSAL_NGINX_HOSTED", "nginx:443"))
	s := newStack(t)
	start := time.Now()
	b := newBrowser11(t)
	defer b.close()
	journey13TypeSwitch(t, s, b)
	journey13Embed(t, s, b)
	t.Logf("JOURNEY 13 PASS (%s)", fmtDur(time.Since(start)))
}

// typePick opens the pill's menu and picks ty (#4).
func typePick(ty string) string {
	return `(()=>{const box=$('accountType');box.querySelector('button.type-pill').click();box.querySelector('.type-menu button[data-type="` + ty + `"]').click();return 1})()`
}

func (fs fakeState) ajax(request string) (n int) {
	for _, e := range fs.Events {
		if e.Kind == "ajax" && e.Request == request {
			n++
		}
	}
	return n
}

func (fs fakeState) accepted(page string) (n int) {
	for _, e := range fs.Events {
		if e.Kind == "accept" && e.Page == page {
			n++
		}
	}
	return n
}

// waitType waits until CDC (fake-cdc) holds want after the n-th switch. On failure it
// says what the page said and every job of the application: step, sub-step, status,
// attempts and error (never the payload's values).
func (s *stack) waitType(t *testing.T, b *browser11, app, cnic, want string, n int) fakeState {
	t.Helper()
	for end := time.Now().Add(5 * time.Minute); ; time.Sleep(2 * time.Second) {
		fs := s.fakeState(t, cnic)
		if fs.Account != nil && fs.Account.Type == want && fs.Account.TypeSwitch == n {
			return fs
		}
		if time.Now().After(end) {
			var msg string
			b.eval(`JSON.stringify({message:$('message').textContent,busy,current})`, &msg)
			t.Fatalf("CDC does not hold %s after switch %d: %+v\npage: %s\njobs:\n%s", want, n, fs.Account, msg, s.jobTrail(t, app))
		}
	}
}

// waitIdle waits until no job of the application is queued or running: the hosted
// page refuses a CDC step while another runs (409 busy, managed.go refuseRunning), as a
// person would see "Another CDC step is still running".
func (s *stack) waitIdle(t *testing.T, app string) {
	t.Helper()
	for end := time.Now().Add(4 * time.Minute); ; time.Sleep(time.Second) {
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM kyc_jobs WHERE application_id=$1 AND status IN ('PENDING','CLAIMED','RETRY')`, app).Scan(&n); err != nil {
			t.Fatalf("jobs: %v", err)
		}
		if n == 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("the application's jobs never finished:\n%s", s.jobTrail(t, app))
		}
	}
}

func (s *stack) jobTrail(t *testing.T, app string) string {
	t.Helper()
	rows, err := s.db.Query(`SELECT step, COALESCE(payload->>'sub_step',''), status, attempts, LEFT(COALESCE(last_error,''), 300) FROM kyc_jobs WHERE application_id=$1 ORDER BY created_at`, app)
	if err != nil {
		return "jobs: " + err.Error()
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var step, sub, status, last string
		var attempts int
		_ = rows.Scan(&step, &sub, &status, &attempts, &last)
		out = append(out, fmt.Sprintf("  %s/%s %s x%d %s", step, sub, status, attempts, last))
	}
	return strings.Join(out, "\n")
}

func journey13TypeSwitch(t *testing.T, s *stack, b *browser11) {
	a := newApplicant(157, "ASN")
	s.fakePost(t, "/_admin/seed", map[string]any{"cnic": a.CNIC, "email": a.Email, "mobile": a.Mobile, "password": pw, "type": "ASN", "verified": true})
	r := s.call(t, "POST", "/v1/kyc/applications", map[string]any{"cnic": a.CNIC, "account_type": "ASN", "broker_code": s.firstBroker(t)})
	if r.Code != 201 {
		t.Fatalf("create: %d %.300s", r.Code, r.Body)
	}
	app := str(r.json(t), "id")
	h := s.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
	if h.Code != 201 {
		t.Fatalf("handoff: %d %s", h.Code, h.Body)
	}
	b.navigate("about:blank", `true`)
	b.navigate(str(h.json(t), "url"), `typeof call==='function'&&!$('entry').hidden`)
	// Case B: the existing account, pyPSX's code, the CDC sign-in, then the draft as the form.
	b.eval(`(()=>{$('path').value='existing';$('path').dispatchEvent(new Event('change'));return 1})()`, nil)
	b.eval(fmt.Sprintf(`(()=>{$('cnic').value=%q;$('email').value=%q;$('mobile').value=%q;$('consent').checked=true;$('entry').requestSubmit();return 1})()`,
		a.CNIC, a.Email, a.Mobile), nil)
	b.poll("the code card", `!busy&&!$('verification').hidden`, 60*time.Second)
	b.eval(fmt.Sprintf(`(()=>{$('code').value=%q;$('verification').requestSubmit();return 1})()`, s.mailCode(t, a.Email)), nil)
	b.poll("the sign-in first", `!busy&&appState.canonical?.next==='sign_in'&&!$('login').hidden`, 90*time.Second)
	b.eval(fmt.Sprintf(`(()=>{$('cdcPassword').value=%q;$('login').requestSubmit();return 1})()`, pw), nil)
	b.eval(`(()=>{$('verifyPanel').close();return 1})()`, nil)
	b.refreshUntil("the form after the sign-in", `appState.canonical?.form_open===true&&current==='profile'&&!$('profileForms').hidden`, 4*time.Minute)

	// After CDC: the switch is offered on page 113 while nothing is submitted.
	// The route (CDC's page 113) is read on the full descriptor (canonOK, the database); the
	// partner's answer carries no contract name since PR 2 (api.partnerView).
	var sw kycstate.Action
	for end := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
		if full, _, _, ok := s.canonOK(t, app); ok && switchAction(full).Enabled && switchAction(full).Contract == "113/Save" {
			if sw = switchAction(s.canonicalAPI(t, app)); sw.Enabled {
				break
			}
		}
		if time.Now().After(end) {
			full, _, _, _ := s.canonOK(t, app)
			t.Fatalf("B3: the switch after CDC: partner %+v, full %+v", sw, switchAction(full))
		}
	}
	if sw.Contract != "" {
		t.Fatalf("B3: the partner's answer names the contract: %+v", sw)
	}
	if sw.Current != "ASN" || sw.Reason != kycstate.PostCDCSwitchReason || leaks(sw.Reason) {
		t.Fatalf("B3: the switch's words: %+v", sw)
	}
	var saved string
	b.eval(fillAllJS+`({})`, &saved)
	if !strings.Contains(saved, "profession.answers") {
		t.Fatalf("the form: %s", saved)
	}
	before := s.fakeState(t, a.CNIC)

	// To Normal: the owner's words first, then Continue.
	s.waitIdle(t, app)
	b.refreshUntil("the pill offers the switch", `!busy&&$('accountType').dataset.enabled==='1'&&$('accountType').querySelector('button.type-pill').textContent==='Sahulat'`, time.Minute)
	b.eval(typePick("NOR"), nil)
	b.poll("Q10 before Normal", fmt.Sprintf(`$('typeConfirm').open&&$('typeConfirmText').textContent===%q`, normalNotice), 10*time.Second)
	// The page takes no press while a step runs (run(), busy): Continue waits for it.
	b.poll("the page free before Continue", `!busy`, time.Minute)
	b.eval(`$('typeConfirmGo').click()`, nil)
	fs := s.waitType(t, b, app, a.CNIC, "NOR", before.Account.TypeSwitch+1)
	if fs.ajax("ACCOUNT_TYPE_DIALOG") <= before.ajax("ACCOUNT_TYPE_DIALOG") || fs.accepted("113") <= before.accepted("113") {
		t.Fatalf("B3: page 113 was not reached by the button's press: ajax %d -> %d, 113 saves %d -> %d",
			before.ajax("ACCOUNT_TYPE_DIALOG"), fs.ajax("ACCOUNT_TYPE_DIALOG"), before.accepted("113"), fs.accepted("113"))
	}
	if fs.Account.Liveness || fs.Account.MobileVerified || fs.Account.App != nil {
		t.Fatalf("L22: CDC after the switch to Normal: %+v", fs.Account)
	}
	var j kycstate.Journey
	for end := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
		j = s.canonicalAPI(t, app)
		if switchAction(j).Current == "NOR" && rawGate(j, "liveness") != nil {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the journey after the switch: %+v", switchAction(j))
		}
	}
	if rawGate(j, "liveness").Status == kycstate.GateVerified || gateOf(j, "mobile") == kycstate.GateVerified || j.CanSubmit {
		t.Fatalf("ASN -> NOR reopens the liveness and the mobile: liveness %s mobile %s can_submit %v", rawGate(j, "liveness").Status, gateOf(j, "mobile"), j.CanSubmit)
	}
	b.refreshUntil("Normal on the pill", `!busy&&$('accountType').querySelector('button.type-pill').textContent==='Normal'`, 2*time.Minute)
	// The lists follow CDC's form read, queued by the switch (the income's: Normal J01-J06).
	var stale string
	for end := time.Now().Add(3 * time.Minute); ; time.Sleep(2 * time.Second) {
		b.eval(`call('forms').then(m=>JSON.stringify(m.incomplete||[]))`, &stale)
		if strings.Contains(stale, "choose again") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("B3: Sahulat's income on a Normal form is not asked again: %s\njobs:\n%s", stale, s.jobTrail(t, app))
		}
	}
	t.Logf("B3 to Normal: page 52.1's button pressed, page 113 saved, CDC holds NOR (switch %d); liveness %s, mobile %s; the income asked again",
		fs.Account.TypeSwitch, rawGate(j, "liveness").Status, gateOf(j, "mobile"))

	// Back to Sahulat: no words first.
	s.waitIdle(t, app)
	b.refreshUntil("the pill offers Sahulat", `!busy&&$('accountType').dataset.enabled==='1'`, 2*time.Minute)
	b.poll("the page free before Sahulat", `!busy`, time.Minute)
	b.eval(typePick("ASN"), nil)
	b.poll("no words before Sahulat", `!$('typeConfirm').open`, 5*time.Second)
	fs = s.waitType(t, b, app, a.CNIC, "ASN", before.Account.TypeSwitch+2)
	b.refreshUntil("Sahulat on the pill", `!busy&&$('accountType').querySelector('button.type-pill').textContent==='Sahulat'`, 2*time.Minute)
	s.waitIdle(t, app) // CDC's form read after the switch back
	b.eval(`call('forms').then(m=>JSON.stringify(m.incomplete||[]))`, &stale)
	if strings.Contains(stale, "choose again") {
		t.Fatalf("B3: a Sahulat income on a Sahulat form is asked again: %s", stale)
	}
	if fs.Account.App != nil {
		t.Fatalf("B3: something was submitted: %+v", fs.Account.App)
	}
	t.Logf("B3 back to Sahulat: CDC holds ASN (switch %d), the income valid again, nothing submitted", fs.Account.TypeSwitch)
}

// rawGate is the gate itself, whatever its status (gateOf skips an unknown one).
func rawGate(j kycstate.Journey, key string) *kycstate.Gate {
	for i := range j.Gates {
		if j.Gates[i].Key == key {
			return &j.Gates[i]
		}
	}
	return nil
}

// inHosted runs expr in the framed hosted page (path /kyc/hosted/, embedded); "" when
// none answers.
func (b *browser11) inHosted(expr string) string {
	b.cmu.Lock()
	ids := []runtime.ExecutionContextID{}
	for id := range b.contexts {
		ids = append(ids, id)
	}
	b.cmu.Unlock()
	for _, id := range ids {
		var out string
		_ = chromedp.Run(b.ctx, chromedp.ActionFunc(func(c context.Context) error {
			v, ex, e := runtime.Evaluate(`(async()=>{if(location.pathname!=='/kyc/hosted/'||!new URLSearchParams(location.search).get('embed')||window===window.top)return '';` + expr + `})()`).
				WithContextID(id).WithReturnByValue(true).WithAwaitPromise(true).Do(c)
			if e == nil && ex == nil {
				_ = json.Unmarshal(v.Value, &out)
			}
			return nil
		}))
		if out != "" {
			return out
		}
	}
	return ""
}

func (b *browser11) untilHosted(what, expr string, wait time.Duration) {
	b.t.Helper()
	end := time.Now().Add(wait)
	for b.inHosted(expr) != "ok" {
		if time.Now().After(end) {
			var ev string
			_ = chromedp.Run(b.ctx, chromedp.Evaluate(`JSON.stringify(window.events||[])`, &ev))
			b.t.Fatalf("%s: not seen in %s (events %s; script errors %v)", what, wait, ev, b.errs)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func journey13Embed(t *testing.T, s *stack, b *browser11) {
	k := s.mint(t, false)
	own := s.withKey(k)
	a := newApplicant(158, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := own.createApp(t, a.CNIC, "ASN")
	h := own.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
	if h.Code != 201 {
		t.Fatalf("handoff: %d %s", h.Code, h.Body)
	}
	embed := str(h.json(t), "embed_url")
	if !strings.HasPrefix(embed, "https://kyc.pypsx.com/kyc/hosted/?embed="+partnerTenant+"#") {
		t.Fatalf("embed_url for a tenant with a registered origin: %q", embed)
	}
	// Another key's tenant, with no registered origin, gets no embed_url.
	if other := s.call(t, "POST", "/v1/kyc/applications/"+s.createApp(t, newApplicant(159, "ASN").CNIC, "ASN")+"/handoff", map[string]any{}); str(other.json(t), "embed_url") != "" {
		t.Fatalf("embed_url without a registered origin: %s", other.Body)
	}
	b.setPage(`<!doctype html><title>Partner</title><p>The partner's app</p>
<script src="https://kyc.pypsx.com/kyc/hosted/assets/pypsx-embed.js"></script>
<script>window.events=[];window.k=PyPSXKyc.open({handoffUrl:` + mustJSON(embed) + `,onEvent:e=>events.push(JSON.stringify(e))});</script>`)
	b.navigate("about:blank", `true`)
	b.navigate("https://partner.test:8443/embed", `typeof PyPSXKyc==='object'&&!!document.querySelector('iframe')`)
	b.poll("the frame says ready", `window.events.includes('{"type":"ready"}')`, time.Minute)

	// In the frame: the intake and pyPSX's code, with the session only in memory.
	b.untilHosted("the intake in the frame", `return typeof call==='function'&&!$('entry').hidden?'ok':''`, 30*time.Second)
	b.untilHosted("the intake sent", fmt.Sprintf(`$('cnic').value=%q;$('path').value='new';$('path').dispatchEvent(new Event('change'));$('email').value=%q;$('mobile').value=%q;$('intakeIssueDate').value=%q;$('intakeIBAN').value=%q;$('consent').checked=true;$('entry').requestSubmit();return 'ok'`,
		a.CNIC, a.Email, a.Mobile, a.IssueDate, a.IBAN), 10*time.Second)
	b.untilHosted("the code card in the frame", `return !busy&&!$('verification').hidden?'ok':''`, 60*time.Second)
	code := s.mailCode(t, a.Email)
	b.untilHosted("the code sent", fmt.Sprintf(`$('code').value=%q;$('verification').requestSubmit();return 'ok'`, code), 10*time.Second)
	b.untilHosted("the form in the frame", `return !busy&&!$('work').hidden&&current==='profile'?'ok':''`, 90*time.Second)
	if c := b.inHosted(`return document.cookie.includes('kyc_user')?'cookie':'none'`); c != "none" {
		t.Fatalf("the framed page's session is in a cookie: %s", c)
	}
	b.poll("the step reaches the partner", `window.events.includes('{"type":"step_changed","step":"profile"}')`, 30*time.Second)
	var events string
	b.eval(`JSON.stringify(window.events)`, &events)
	if strings.Contains(events, a.CNIC) || strings.Contains(events, a.Email) || strings.Contains(events, a.Mobile) || strings.Contains(events, app) {
		t.Fatalf("an event carries personal data: %s", events)
	}
	// The × closes the modal and gives the page its scroll back (the partner's own
	// close: the 'close' event is the frame's, when the page itself ends).
	b.eval(`(()=>{document.querySelector('[aria-label=Close]').click();return 1})()`, nil)
	b.poll("closed", `document.querySelectorAll('iframe').length===0&&document.documentElement.style.overflow===''`, 10*time.Second)
	b.eval(`JSON.stringify(window.events)`, &events)
	t.Logf("embed: the loader from kyc.pypsx.com, the frame's intake and code by header, the form; events %s", events)
}
