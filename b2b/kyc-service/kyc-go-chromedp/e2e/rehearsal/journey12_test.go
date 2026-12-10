//go:build rehearsal

package rehearsal

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// ---- 12. Phase B1: true form-first, the header Verify panel, Q4, #510 (2026-11-30) ----
//
// The owner's Phase B1 (ERRATA §4i) as a person meets it, in Chromium, on both pages
// from one server contract (canonical: next, verify_badge, verification, notice):
//
//   - test2 (pyPSX's hosted page): the five things up front (CNIC, date of issue,
//     email, mobile, IBAN, with the type), pyPSX's email code, then straight to the
//     form: no CDC account page, no date page, no wait for NADRA. The whole form and
//     the documents are given before any CDC check is done, while kyc-api runs CDC's
//     page 50 chain from the intake. The header's Verify button counts what is left;
//     CDC's codes are typed in its panel; the count falls to 0. A question CDC fills
//     is never drawn; the name typed before NADRA's read is the one kept; then Submit.
//   - test1 (the partner's own page, the real SDK): the intake through the secure
//     fields and kyc.saveIntake(), the 'verify_badge' event, the Verify panel in the
//     'verification' group with the registration and email codes typed there.
//   - #510: another broker's application waiting for CDC's approval stops the hosted
//     application early with the notice (no form, Submit refused); one CDC approved
//     ("Account Opened") is recognised as opened on the partner's page: connect to
//     this broker, never a pending block.
//   - Case B (owner, 2026-12-01): "I already have a CDC account" asks no date of issue
//     or IBAN; after pyPSX's code the CDC sign-in comes first, with the form closed;
//     CDC's home then routes (#510 above) or opens the account's draft.
//   - Case A (owner, 2026-12-01; since 2026-12-10, #532): a new browser on a fresh link,
//     for a person who passed the code and saved the intake, opens their form at once:
//     no sign-in, and no date of issue or IBAN asked or sent again.

func TestJourney12FormFirstAndPriorAccount(t *testing.T) {
	if os.Getenv("REHEARSAL_BROWSER") != "1" {
		t.Skip("runs in the journeys-browser service (Chromium)")
	}
	t.Setenv("REHEARSAL_NGINX", env("REHEARSAL_NGINX_HOSTED", "nginx:443"))
	s := newStack(t)
	start := time.Now()
	b := newBrowser11(t)
	defer b.close()
	journey12Hosted(t, s, b)
	// (journey12Elements, test1's page, was removed with the secure fields in Step 2b, 2026-12-08.)
	journey12PriorApplication(t, s, b)
	journey12NewBrowser(t, s, b)
	t.Logf("JOURNEY 12 PASS (%s)", fmtDur(time.Since(start)))
}

// refreshUntil reads the hosted page's state again (its own refresh) until expr holds.
func (b *browser11) refreshUntil(what, expr string, wait time.Duration) {
	b.t.Helper()
	for end := time.Now().Add(wait); ; time.Sleep(2 * time.Second) {
		var ok bool
		b.eval(`(async()=>{if(!busy)await refresh().catch(()=>{});return !!(`+expr+`)})()`, &ok)
		if ok {
			return
		}
		if time.Now().After(end) {
			b.poll(what, expr, time.Second) // fails with the page's state
		}
	}
}

// fillAllJS saves every form on the hosted page from its own model, as a person who
// answers each question would (journey 9's fillForms, in the page).
const fillAllJS = `(async(typed)=>{const known={_mailing_same:false,mailing_address:'HOUSE 9 STREET 9',SourceOfIncome:'P014',GrossAnnualIncome:'J08',JobTitle:'ENGINEER',Department:'IT',
 ProfessionIndustry:'Information Technology & Telecommunications',EmployerOrBusinessName:'ACME',EmployerAddress:'HOUSE 1',EmployerCountry:'PAK',EmployerCity:'0332',
 Status:'5',_fatca_none:true,_sdd_none:true,IsPEP:false,AccountOpenRefused:false,OffshoreTaxLinks:false,DealsPreciousItems:false,IsDualNational:false,...typed};
 const m=await call('forms');const saved=[];
 for(const f of m.forms){if(f.section==='broker'||f.section==='nominee')continue;const out={};
  for(const fd of f.fields){if(fd.readonly||fd.hidden)continue;if(fd.key in known){out[fd.key]=known[fd.key];continue}if(fd.value!=null&&fd.value!==''){out[fd.key]=fd.value;continue}
   if(!fd.required||(fd.show_if||[]).length)continue;out[fd.key]=fd.options?.length?fd.options[0].value:fd.kind==='date'?'01/01/1990':['boolean','checkbox'].includes(fd.kind)?false:'TEST'}
  await call('save_form',{section:f.section,group:f.group,fields:out});saved.push(f.section+'.'+f.group)}
 return JSON.stringify(saved)})`

// journey12Codes is Step 1a (owner, 2026-12-03; the report's issues 1, 2, 3 and 7) on the
// hosted page with CDC's two codes waiting: the code form came by itself in the panel; a
// wrong SMS code is said in the form and the boxes keep what was typed; Resend waits for
// the server's minute, from the first send on, then CDC sends new codes; and the 24-hour
// enrollment is gone, as two days later on a remembered browser (#518): the registration
// after this must still end signed in, with no password asked.
func journey12Codes(t *testing.T, s *stack, b *browser11, app string, a applicant, fs fakeState) fakeState {
	t.Helper()
	b.poll("the code form by itself", `!busy&&$('codes').checkVisibility()&&$('resendCodes').checkVisibility()&&!$('identity').checkVisibility()`, 30*time.Second)
	b.poll("the first send's wait and the codes' time", `$('resendCodes').textContent.startsWith('Resend codes')&&/^These codes (work for [0-3]:[0-5][0-9] more|may have expired)/.test($('codeTimer').textContent)`, 10*time.Second)
	wrong := "000000"
	if fs.SMSCode == wrong {
		wrong = "999999"
	}
	b.eval(fmt.Sprintf(`(()=>{$('emailOTP').value=%q;$('smsOTP').value=%q;$('register').click();return 1})()`, fs.EmailCode, wrong), nil)
	b.poll("CDC's reason in the form", `!busy&&($('codes').querySelector('.codeError')?.textContent||'').includes('SMS OTP')`, 90*time.Second)
	var kept string
	b.eval(`$('emailOTP').value+'|'+$('smsOTP').value+'|'+$('register').textContent`, &kept)
	if want := fs.EmailCode + "|" + wrong + "|Complete CDC registration"; kept != want {
		t.Fatalf("issue 3: after a wrong code the boxes hold %q, want %q", kept, want)
	}
	b.poll("Resend ready", `!busy&&!$('resendCodes').disabled`, 90*time.Second)
	sends := s.fakeState(t, a.CNIC).pressed("66", "OTP")
	b.eval(`(()=>{$('resendCodes').click();return 1})()`, nil)
	b.poll("new codes asked for", `!busy&&$('resendCodes').disabled&&/^Resend codes in [1-9][0-9]? s$/.test($('resendCodes').textContent)&&$('emailOTP').value===''&&$('smsOTP').value===''`, 90*time.Second)
	after := s.fakeState(t, a.CNIC)
	if after.pressed("66", "OTP") != sends+1 || after.EmailCode == fs.EmailCode && after.SMSCode == fs.SMSCode {
		t.Fatalf("issue 2: CDC's resend was pressed %d times, want 1 more than %d; new codes %v", after.pressed("66", "OTP"), sends, after.EmailCode != fs.EmailCode)
	}
	s.endEnrollment(t, app)
	b.eval(`window.__asked=0;window.__pw=setInterval(()=>{if($('cdcPassword').checkVisibility())__asked++},200)`, nil)
	t.Log("Step 1a: the code form by itself, a wrong code kept, Resend after the server's minute, the enrollment ended")
	return after
}

// endEnrollment removes the application's 24-hour enrollment, as time does. Since the custody
// split (Stage 3, migration 0029) the enrollment is in the person's row of kyc_custody_shards,
// not in the one kyc_managed_state 'custody' row: exactly one row must hold it, and after the
// removal no custody row, new or old, may.
func (s *stack) endEnrollment(t *testing.T, app string) {
	t.Helper()
	var removed int
	if err := s.db.QueryRow(`WITH k AS (SELECT tenant || ':' || id AS k FROM kyc_applications WHERE id = $1),
		u AS (UPDATE kyc_custody_shards c SET value = c.value #- ARRAY['Enrollment', k.k], updated_at = now()
			FROM k WHERE c.value->'Enrollment' ? k.k RETURNING 1)
		SELECT count(*) FROM u`, app).Scan(&removed); err != nil || removed != 1 {
		t.Fatalf("enrollment: %v, removed from %d custody rows, want 1", err, removed)
	}
	var left int
	if err := s.db.QueryRow(`WITH k AS (SELECT tenant || ':' || id AS k FROM kyc_applications WHERE id = $1)
		SELECT (SELECT count(*) FROM kyc_custody_shards c, k WHERE c.value->'Enrollment' ? k.k)
		     + (SELECT count(*) FROM kyc_managed_state m, k WHERE m.key = 'custody' AND m.value->'Enrollment' ? k.k)`, app).Scan(&left); err != nil || left != 0 {
		t.Fatalf("enrollment: %v, still in %d custody rows", err, left)
	}
}

func journey12Hosted(t *testing.T, s *stack, b *browser11) {
	a := newApplicant(151, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := s.createApp(t, a.CNIC, "ASN")
	r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
	if r.Code != 201 {
		t.Fatalf("handoff: %d %s", r.Code, r.Body)
	}
	b.navigate(str(r.json(t), "url"), `typeof call==='function'&&!$('entry').hidden`)

	// The intake: the five things and the type, on the first card.
	b.eval(fmt.Sprintf(`(()=>{$('cnic').value=%q;$('path').value='new';$('email').value=%q;$('mobile').value=%q;$('intakeIssueDate').value=%q;$('intakeIBAN').value=%q;$('consent').checked=true;$('entry').requestSubmit();return 1})()`,
		a.CNIC, a.Email, a.Mobile, a.IssueDate, a.IBAN), nil)
	b.poll("the code card", `!busy&&!$('verification').hidden`, 60*time.Second)
	b.eval(fmt.Sprintf(`(()=>{$('code').value=%q;$('verification').requestSubmit();return 1})()`, s.mailCode(t, a.Email)), nil)

	// G1/G2: straight to the form. No CDC account page, no date page, no NADRA wait.
	b.poll("the form at once", `!busy&&!$('work').hidden&&current==='profile'&&$('loading').hidden&&!$('profileForms').hidden`, 90*time.Second)
	var shown string
	b.eval(`JSON.stringify({steps:[...$('steps').children].map(l=>l.textContent),bar:!$('verifyBar').hidden,badge:+$('verifyBadge').textContent,next:appState.canonical.next,step:appState.canonical.drawer.step,form:appState.canonical.form_open,upload:(appState.canonical.actions||[]).find(x=>x.key==='upload_documents')?.enabled})`, &shown)
	var first struct {
		Steps  []string
		Bar    bool
		Badge  int
		Next   string
		Step   string
		Form   bool
		Upload bool
	}
	_ = json.Unmarshal([]byte(shown), &first)
	for _, st := range first.Steps {
		if st == "CDC account" || st == "Issue date" || st == "Email" || st == "Mobile" || st == "Bank" || st == "Liveness" {
			t.Fatalf("G1: a verification is a page of the wizard: %s", shown)
		}
	}
	// The badge counts only what the person does (owner, 2026-12-06: "they should only be asked to
	// verify their email and phone otp"): the CDC account and the two codes. The date of issue and
	// the IBAN from the intake run in the background (kycstate VerifyAuto) and are not counted, so a
	// Sahulat intake shows 3 (4 or more before 2026-12-06, when the date of issue was the person's).
	if !first.Bar || first.Badge != 3 || first.Next != "personal" || !first.Form || !first.Upload || first.Step == "" {
		t.Fatalf("G1/G2: %s", shown)
	}
	b.eval(`window.__badges=[];window.__rec=setInterval(()=>__badges.push(+$('verifyBadge').textContent),400)`, nil)
	t.Logf("G1/G2 hosted: the form at once, next %s, the drawer's step %s, Verify %d", first.Next, first.Step, first.Badge)

	// Q4: what CDC fills is never drawn; the person types the name before NADRA's read.
	var q4 string
	b.eval(`JSON.stringify({shownFills:formModel.forms.flatMap(f=>f.fields).filter(x=>x.cdc_fills&&!x.hidden).map(x=>x.key),fills:formModel.forms.flatMap(f=>f.fields).filter(x=>x.cdc_fills).length,labels:[...$('profileForms').querySelectorAll('label')].map(l=>l.textContent)})`, &q4)
	if !strings.Contains(q4, `"shownFills":[]`) || strings.Contains(q4, `"fills":0`) {
		t.Fatalf("Q4: what CDC fills must be marked and hidden: %s", q4)
	}
	if low := strings.ToLower(q4[strings.Index(q4, "labels"):]); strings.Contains(low, "salutation") || strings.Contains(low, "permanent address") {
		t.Fatalf("Q4: drawn: %s", q4)
	}
	var saved string
	b.eval(fillAllJS+`({full_name:'AHMAD TYPED KHAN',father_husband_name:'TYPED FATHER',cnic_issue_date:'`+a.IssueDate+`'})`, &saved)
	if !strings.Contains(saved, "personal.details") || !strings.Contains(saved, "zakat.answers") {
		t.Fatalf("the form saved before any verification: %s", saved)
	}
	// G1: the documents, required and one optional, before any verification.
	docs := map[string]string{}
	var kinds string
	b.eval(`call('forms').then(m=>JSON.stringify((m.document_slots||[]).filter(d=>d.required).map(d=>d.kind)))`, &kinds)
	var req []string
	_ = json.Unmarshal([]byte(kinds), &req)
	if len(req) == 0 {
		t.Fatalf("no required document on the form: %s", kinds)
	}
	for _, k := range append(req, "other1") {
		docs[k] = base64.StdEncoding.EncodeToString(png(200 << 10))
	}
	for k, data := range docs {
		var res string
		b.eval(fmt.Sprintf(`call('document',{kind:%q,filename:%q,file_base64:%q}).then(r=>JSON.stringify(r)).catch(e=>'ERR '+e.message)`, k, k+".png", data), &res)
		if strings.HasPrefix(res, "ERR") {
			t.Fatalf("document %s before verifying: %s", k, res)
		}
	}
	t.Logf("G1 hosted: the form (%s) and %d documents saved before any CDC check", saved, len(docs))

	// The Verify panel: CDC's codes as they come (sent eagerly, owner Q1). Registration
	// was started from the intake; its two codes are typed in the panel.
	b.poll("registration's codes due", `appState.canonical?.drawer?.step==='register_codes'`, 4*time.Minute)
	b.poll("the codes notice", `$('verifyNotice').textContent.includes('codes expire in 4 minutes')`, 30*time.Second)
	b.eval(`(()=>{$('verifyOpen').click();return 1})()`, nil)
	b.poll("the panel shows the account step", `$('verifyPanel').open&&!!$('verifySteps').querySelector('.step.on[data-step="account"]')`, 30*time.Second)
	fs := s.fakeState(t, a.CNIC)
	fs = journey12Codes(t, s, b, app, a, fs)
	b.eval(fmt.Sprintf(`(()=>{$('emailOTP').value=%q;$('smsOTP').value=%q;$('codes').requestSubmit();return 1})()`, fs.EmailCode, fs.SMSCode), nil)
	// The kept sign-in, the date from the intake, CDC's own check of the email and of a
	// SIM in the person's name (I6), the IBAN from the intake: all by themselves (the
	// chain), while the page polls; then CDC's form read (the worker queues it).
	b.poll("every verification done", `!busy&&appState.canonical?.verify_badge===0&&appState.canonical?.stage==='form'`, 10*time.Minute)
	// The IBAN from the intake: CDC draws P50_RAAST_CHECK N before the press (E10), so the
	// count can be 0 first; the chain presses it once all the same.
	for end := time.Now().Add(6 * time.Minute); ; time.Sleep(3 * time.Second) {
		if st := s.fakeState(t, a.CNIC); st.Account.IBANPressed && st.Account.RaastFlag == "Y" && st.Account.Step1Done {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("CDC after the chain: the IBAN was not pressed: %+v", s.fakeState(t, a.CNIC).Account)
		}
	}
	var asked int
	b.eval(`clearInterval(__pw),__asked`, &asked)
	if asked != 0 {
		t.Fatalf("issue 1 (#518): a CDC password nobody made was asked for (%d readings)", asked)
	}
	var badges string
	b.eval(`clearInterval(__rec),JSON.stringify(__badges)`, &badges)
	var bs []int
	_ = json.Unmarshal([]byte(badges), &bs)
	for i := 1; i < len(bs); i++ {
		if bs[i] > bs[i-1] {
			t.Fatalf("the Verify count went up: %v", bs)
		}
	}
	if len(bs) == 0 || bs[0] != 3 || bs[len(bs)-1] != 0 { // 3: the account and the two codes (owner, 2026-12-06)
		t.Fatalf("the Verify count: %v", bs)
	}
	t.Logf("the Verify count fell %d -> 0, never up (%d readings)", bs[0], len(bs))

	// NADRA's read: the typed name and father stay; what CDC fills is still hidden.
	b.poll("CDC's form read", `appState.canonical&&!(appState.canonical.submit_blockers||[]).includes('nadra_not_read')&&!todoItems().some(t=>t.title==='Your details from CDC')`, 6*time.Minute)
	var after string
	b.eval(`call('forms').then(m=>{const d=m.forms.find(f=>f.section==='personal'&&f.group==='details');const v=k=>d.fields.find(x=>x.key===k);return JSON.stringify({name:v('full_name')?.value,father:v('father_husband_name')?.value,fills:m.forms.flatMap(f=>f.fields).filter(x=>x.cdc_fills).map(x=>x.key+':'+x.hidden),ready:m.nadra_ready})})`, &after)
	if !strings.Contains(after, `"name":"AHMAD TYPED KHAN"`) || !strings.Contains(after, `"father":"TYPED FATHER"`) || strings.Contains(after, ":false") {
		t.Fatalf("Q4 after NADRA's read: %s", after)
	}
	t.Logf("Q4 hosted: %s", after)

	// Submit from the page.
	b.eval(`(async()=>{await refresh();current='review';showStep();return 1})()`, nil)
	b.poll("nothing left to do", `!busy&&todoItems().length===0&&appState.canonical?.can_submit===true`, 2*time.Minute)
	b.eval(`(()=>{$('finalAccepted').checked=true;syncFinal();$('submitProfile').click();return 1})()`, nil)
	b.poll("the application sent", `current==='sent'`, 3*time.Minute)
	for end := time.Now().Add(12 * time.Minute); ; time.Sleep(5 * time.Second) {
		if st := s.fakeState(t, a.CNIC); st.Account.App != nil && st.Account.App.Status == "Approval Pending at Intermediary" {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("CDC holds no submitted application: %+v", s.fakeState(t, a.CNIC).Account.App)
		}
	}
	t.Log("hosted: submitted; CDC holds the application")
}

// #510: another broker's application, pending (hosted, stopped early) and opened
// (the partner's page, recognised as opened and connected, never a pending block).
func journey12PriorApplication(t *testing.T, s *stack, b *browser11) {
	broker := s.firstBroker(t)
	for _, c := range []struct {
		n      int
		status string
		stage  string
	}{{153, "Approval Pending at Intermediary", kycstate.StagePendingElsewhere}, {154, "Account Opened", kycstate.StageBrokerConnect}, {156, "", ""}} {
		a := newApplicant(c.n, "ASN")
		seed := map[string]any{"cnic": a.CNIC, "email": a.Email, "mobile": a.Mobile, "password": pw, "type": "ASN", "verified": true, "form_done": c.status != ""}
		if c.status != "" {
			seed["app"] = map[string]any{"broker": "ZETA SECURITIES LIMITED", "status": c.status}
		}
		s.fakePost(t, "/_admin/seed", seed)
		r := s.call(t, "POST", "/v1/kyc/applications", map[string]any{"cnic": a.CNIC, "account_type": "ASN", "broker_code": broker})
		if r.Code != 201 {
			t.Fatalf("create with broker %s: %d %.300s", broker, r.Code, r.Body)
		}
		app := str(r.json(t), "id")
		h := s.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
		if h.Code != 201 {
			t.Fatalf("handoff: %d %s", h.Code, h.Body)
		}
		// A link that differs from the open page only after "#" does not reload it: start blank.
		b.navigate("about:blank", `true`)
		b.navigate(str(h.json(t), "url"), `typeof call==='function'&&!$('entry').hidden`)
		// Case B: "I already have a CDC account", from the server's descriptor: the CNIC,
		// email and mobile only (no date of issue, no IBAN, no type).
		var boxes string
		b.eval(`(()=>{$('path').value='existing';$('path').dispatchEvent(new Event('change'));return JSON.stringify({label:$('path').selectedOptions[0].textContent,date:$('intakeIssueDate').hidden,iban:$('intakeIBAN').hidden,type:$('typeChoice').hidden,mobile:$('mobile').hidden})})()`, &boxes)
		if boxes != `{"label":"I already have a CDC account","date":true,"iban":true,"type":true,"mobile":false}` {
			t.Fatalf("the existing-account card: %s", boxes)
		}
		b.eval(fmt.Sprintf(`(()=>{$('cnic').value=%q;$('email').value=%q;$('mobile').value=%q;$('consent').checked=true;$('entry').requestSubmit();return 1})()`,
			a.CNIC, a.Email, a.Mobile), nil)
		b.poll("the code card", `!busy&&!$('verification').hidden`, 60*time.Second)
		b.eval(fmt.Sprintf(`(()=>{$('code').value=%q;$('verification').requestSubmit();return 1})()`, s.mailCode(t, a.Email)), nil)
		// The CDC sign-in first, the form closed (no registration, no form before CDC's home).
		b.poll("the sign-in first, form closed", `!busy&&current==='blocked'&&appState.canonical?.next==='sign_in'&&appState.canonical?.form_open===false&&$('verifyPanel').open&&!$('login').hidden&&$('steps').children.length===0`, 90*time.Second)
		if jobs := s.jobSteps(t, app); strings.Contains(jobs, "signup") {
			t.Fatalf("registration started on the existing-account path: %s", jobs)
		}
		b.eval(fmt.Sprintf(`(()=>{$('cdcPassword').value=%q;$('login').requestSubmit();return 1})()`, pw), nil)
		if c.stage == "" {
			// An account with a draft and nothing elsewhere: CDC's home opens the form.
			b.eval(`(()=>{$('verifyPanel').close();return 1})()`, nil)
			b.refreshUntil("the form after the sign-in", `appState.canonical?.form_open===true&&current==='profile'&&!$('profileForms').hidden`, 4*time.Minute)
			t.Log("Case B: an existing CDC account signed in first, then its draft opened as the form")
			continue
		}
		// CDC's home is read right after the sign-in.
		var j kycstate.Journey
		for end := time.Now().Add(4 * time.Minute); ; time.Sleep(2 * time.Second) {
			if j = s.canonicalAPI(t, app); j.Stage == c.stage {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s: stage %s next %s, want %s", c.status, j.Stage, j.Next, c.stage)
			}
		}
		up, _ := action(j, "upload_documents")
		cb, _ := action(j, "connect_broker")
		if j.FormOpen || j.CanSubmit || up.Enabled || j.Notice == nil || leaks(j.Notice.Message) {
			t.Fatalf("%s: form_open %v can_submit %v upload %v notice %+v", c.status, j.FormOpen, j.CanSubmit, up.Enabled, j.Notice)
		}
		switch c.stage {
		case kycstate.StagePendingElsewhere:
			if j.Status != kycstate.StagePendingElsewhere || cb.Enabled || j.Notice.Message != kycstate.PendingElsewhereNotice {
				t.Fatalf("pending elsewhere: status %s connect %v notice %+v", j.Status, cb.Enabled, j.Notice)
			}
			b.eval(`(()=>{$('verifyPanel').close();return 1})()`, nil)
			b.refreshUntil("the pending notice, no form", fmt.Sprintf(`current==='status'&&$('statusLead').textContent===%q&&$('steps').children.length===0`, kycstate.PendingElsewhereNotice), 2*time.Minute)
			var res string
			b.eval(`call('submit',{declaration_accepted:true,declaration_version:'x'}).then(r=>'OK '+JSON.stringify(r)).catch(e=>'ERR '+e.message)`, &res)
			if !strings.HasPrefix(res, "ERR") || !strings.Contains(res, "waiting for approval") {
				t.Fatalf("submit while another broker's application is pending: %s", res)
			}
			t.Log("#510 pending at another broker: stopped right after CDC's home, the notice, no form, Submit refused")
		case kycstate.StageBrokerConnect:
			if j.Status == kycstate.StagePendingElsewhere || !cb.Enabled || j.Notice.Message != kycstate.OpenedElsewhereNotice || j.Next != kycstate.StageBrokerConnect {
				t.Fatalf("opened elsewhere: status %s connect %v notice %+v next %s", j.Status, cb.Enabled, j.Notice, j.Next)
			}
			b.eval(`(()=>{$('verifyPanel').close();return 1})()`, nil)
			b.refreshUntil("the broker connection, no form, no pending block", `current==='broker'&&$('route').textContent.includes('approved CDC account')&&!$('statusLead').textContent.includes('waiting for approval')&&![...$('steps').children].some(l=>l.textContent==='Your details')`, 2*time.Minute)
			t.Log("#510 opened at another broker: recognised as opened, routed to the broker connection, never blocked as pending")
		}
	}
}

// leaks: words a person must not see (#9's rule): a CDC page or item, an issue number.
func leaks(s string) bool { return len(plainLeaks([]byte(`{"message":`+mustJSON(s)+`}`))) > 0 }

func mustJSON(s string) string { b, _ := json.Marshal(s); return string(b) }

// jobSteps: the CDC steps queued for app, in order ("signup identity ...").
func (s *stack) jobSteps(t *testing.T, app string) string {
	t.Helper()
	rows, err := s.db.Query(`SELECT step FROM kyc_jobs WHERE application_id=$1 ORDER BY created_at`, app)
	if err != nil {
		t.Fatalf("jobs: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var step string
		_ = rows.Scan(&step)
		out = append(out, step)
	}
	return strings.Join(out, " ")
}

// Case A (owner, 2026-12-01): a person who gave the intake opens a fresh link in a new
// browser (here: the same one signed out with "Not you?", which forgets the device and
// the session). Until 2026-12-10 the first card asked the CNIC, email and mobile again;
// since #532 (owner) the partner's link vouches for a person who passed the email code,
// so the form opens at once and the saved date of issue and IBAN are never asked or sent.
func journey12NewBrowser(t *testing.T, s *stack, b *browser11) {
	a := newApplicant(155, "ASN")
	s.fakePost(t, "/_admin/scenario", map[string]any{"cnic": a.CNIC, "issue_date": a.IssueDate})
	app := s.createApp(t, a.CNIC, "ASN")
	open := func() {
		r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
		if r.Code != 201 {
			t.Fatalf("handoff: %d %s", r.Code, r.Body)
		}
		b.navigate("about:blank", `true`)
		b.navigate(str(r.json(t), "url"), `typeof call==='function'&&!$('entry').hidden`)
	}
	code := func() {
		b.poll("the code card", `!busy&&!$('verification').hidden`, 60*time.Second)
		b.eval(fmt.Sprintf(`(()=>{$('code').value=%q;$('verification').requestSubmit();return 1})()`, s.mailCode(t, a.Email)), nil)
		b.poll("the form at once", `!busy&&!$('work').hidden&&current==='profile'&&!$('profileForms').hidden`, 90*time.Second)
	}
	open()
	b.eval(fmt.Sprintf(`(()=>{$('cnic').value=%q;$('path').value='new';$('path').dispatchEvent(new Event('change'));$('email').value=%q;$('mobile').value=%q;$('intakeIssueDate').value=%q;$('intakeIBAN').value=%q;$('consent').checked=true;$('entry').requestSubmit();return 1})()`,
		a.CNIC, a.Email, a.Mobile, a.IssueDate, a.IBAN), nil)
	code()
	b.poll("the intake kept", `appState.canonical?.intake_saved===true`, 30*time.Second)
	// A new browser: no session, no remembered device. Since 2026-12-10 (owner, #532) the
	// partner's fresh link vouches for a person who passed the code: the page opens at once,
	// with no CNIC, no code and no saved intake asked or sent again.
	b.eval(`call('forget_device').then(()=>1)`, nil)
	r := s.call(t, "POST", "/v1/kyc/applications/"+app+"/handoff", map[string]any{})
	if r.Code != 201 {
		t.Fatalf("handoff: %d %s", r.Code, r.Body)
	}
	b.navigate("about:blank", `true`)
	b.navigate(str(r.json(t), "url"), `typeof call==='function'`)
	b.eval(`(()=>{window.intakeSent=0;const c=call;call=(a,x)=>{if(a==='intake')window.intakeSent++;return c(a,x)};return 1})()`, nil)
	b.poll("the form at once, no sign-in", `!busy&&$('entry').hidden&&$('verification').hidden&&!$('work').hidden&&current==='profile'`, 90*time.Second)
	var sent int
	b.eval(`window.intakeSent`, &sent)
	if sent != 0 {
		t.Fatalf("the intake was sent again from the new browser: %d", sent)
	}
	t.Log("Case A: a new browser on a fresh partner link opened the person's form at once (#532)")
}

func mustJSONAny(v any) string { b, _ := json.Marshal(v); return string(b) }
