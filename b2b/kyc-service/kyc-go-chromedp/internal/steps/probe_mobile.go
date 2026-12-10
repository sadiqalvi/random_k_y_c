package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// ProbeMobileStep signs in to one application's CDC account with its stored
// credential, in a tab that refuses every send (enableReadOnly), opens page 50's
// mobile sub-step (50.3) and returns its structure: every page item (id, kind,
// shown, disabled, with values masked), buttons and their requests, CDC's Dynamic
// Actions (trigger, event, actions, the items they submit and affect), hidden
// regions, and every element or script line that mentions "belong" or "OTP".
//
// Owner, 2026-11-13: CDC answers every mobile press with "Mobile Number Belongs To
// must be selected" while no P50_BELONG_TO is on the page; find the root cause
// before another fix. Read only: nothing is filled, pressed or sent.
func ProbeMobileStep(ctx context.Context, rc RuntimeConfig, v *vault.Vault, tenant, appID string) (string, error) {
	if rc.Pool == nil || v == nil {
		return "", errors.New("needs a browser pool and the vault")
	}
	app, password, err := probeAccount(ctx, rc, v, tenant, appID)
	if err != nil {
		return "", err
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-probe-mobile", 10*time.Minute)
	if err != nil {
		return "", errors.New("browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 10*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	login, err := cgp.Login(browser, rc.Endpoints, cgp.Digits(app.CNIC), password)
	if err != nil || !login.OK {
		return "", errors.New("sign-in refused")
	}
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	if err := s.enableReadOnly(browser); err != nil {
		return "", errors.New("read-only protection unavailable")
	}
	c := cgp.IdentityContext{CNIC: cgp.Digits(app.CNIC), Instance: readProfileInstance(browser), AccountType: app.AccountType}
	// PROBE_HOME=1 reads CDC's home instead: the account type it shows and whether
	// it still offers Create Profile (known-issues #432, 2026-11-20). Read only.
	if os.Getenv("PROBE_HOME") == "1" {
		html, err := s.Get(ctx, homeURLFor(c.Instance))
		if err != nil {
			return "", errors.New("home did not open")
		}
		home, err := cgp.ParseHome(html, c.Instance)
		if err != nil {
			return "", errors.New("home did not render")
		}
		// Statuses and CDC's note headings only, never a value (owner, 2026-12-10: confirm on
		// CDC why a corrected application still read "needs correction").
		var profiles, apps, notes []string
		for _, d := range home.ProfileDrafts {
			profiles = append(profiles, d.Status)
		}
		for _, a := range home.Applications {
			apps = append(apps, a.ElementName+": "+a.Status)
		}
		for _, d := range home.Discrepancies {
			notes = append(notes, d.Section+" / "+d.FieldName)
		}
		return fmt.Sprintf("home: account type %q, Create Profile choices %v, needs account type %v, applications %d %q, profile cards %q, discrepancy flag %v, notes listed %q, notes open %v",
			home.AccountType, home.AccountTypeChoices, home.NeedsAccountType(), len(home.Applications), apps, profiles, home.DiscrepancyCheck, notes, home.NotesOpen()), nil
	}
	// PROBE_IBAN_READ=1 (owner, 2026-11-23: 2009's page 50.4 shows "Your IBAN has
	// been verified successfully" with a tick; why does our parser not see it):
	// our verdict on the HTML the worker reads, then again after CDC's scripts ran,
	// and every element on 50.4 that names the IBAN, RAAST or a status image.
	if os.Getenv("PROBE_IBAN_READ") == "1" {
		html, err := s.Get(ctx, c.WithStep(cgp.StepIBAN).URL())
		if err != nil {
			return "", errors.New("page 50.4 did not open")
		}
		verdict := func(h string) string {
			vs := cgp.ParseIdentityState(h)
			r := "nil"
			if vs.IBAN != nil {
				r = strconv.FormatBool(*vs.IBAN)
			}
			return "verdict=" + r + " " + vs.IBANSignals + " words=" + strconv.Quote(vs.IBANText) + " iban_shown=" + strconv.FormatBool(vs.IBANValue != "")
		}
		lines := []string{"worker html: " + verdict(html)}
		time.Sleep(6 * time.Second)
		var dom string
		_ = chromedp.Run(browser, chromex.Evaluate(`document.documentElement.outerHTML`, &dom))
		lines = append(lines, "after scripts: "+verdict(dom))
		var els string
		_ = chromedp.Run(browser, chromex.Evaluate(ibanElementsJS, &els))
		lines = append(lines, els)
		out := strings.Join(lines, "\n")
		out = regexp.MustCompile(`PK\d{2}[A-Z]{4}\d{6,}`).ReplaceAllString(out, "<iban>")
		return regexp.MustCompile(`\d{5,}`).ReplaceAllString(out, "#"), nil
	}
	// PROBE_STEP reads another page-50 sub-step the same way (owner, 2026-11-18:
	// step 1, "citizen number is not verified" on a new account).
	step := cgp.StepMobile
	if v := os.Getenv("PROBE_STEP"); v == "1" || v == "2" || v == "4" {
		step = v
	}
	if _, err := s.Get(ctx, c.WithStep(step).URL()); err != nil {
		return "", errors.New("page 50.3 did not open")
	}
	var out string
	if err := chromedp.Run(browser, chromex.Evaluate(probeMobileJS, &out)); err != nil {
		return "", errors.New("page read failed")
	}
	// The applicant's own values never leave: long digit runs and emails masked.
	out = regexp.MustCompile(`\d{5,}`).ReplaceAllString(out, "#")
	out = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`).ReplaceAllString(out, "<email>")
	return out, nil
}

const probeMobileJS = `(function(){
function vis(e){return !!(e.offsetParent||e.getClientRects().length)}
var out={url_step:(location.search.match(/p50_current_step=([^&]*)/i)||[])[1]||''};
out.items=[].slice.call(document.querySelectorAll('input,select,textarea')).filter(function(e){return /^P50_/.test(e.id||e.name||'')}).map(function(e){
 var name=e.id||e.name;var v=String(e.value||'');
 var keep=/^(Y|N|S|ASN|NOR|Self|Father|Mother|Husband|Son|Daughter|Business|disabled|enabled|[0-9]{1,2})$/.test(v)||/^P50_(DISABLE|DISABLE_SMS|DISABLE_EMAIL|PMD_VERIFIED1?|PMD_NEXT_CHECK|AGREE_PMD|NEXT_PROCESS_[0-9]|READONLY|NEW|CDS_ACCOUNT_TYPE|STATUS)$/.test(name); // CDC status flags, not personal data
 return {id:name,tag:e.tagName.toLowerCase(),type:e.type||'',shown:vis(e),disabled:!!e.disabled,readonly:!!e.readOnly,checked:e.type==='checkbox'?!!e.checked:undefined,
  value:keep?v:(v?'<'+v.length+' chars>':''),
  options:e.tagName==='SELECT'?[].slice.call(e.options).map(function(o){return o.value+'='+o.text}).slice(0,15):undefined}});
out.buttons=[].slice.call(document.querySelectorAll('button,a.t-Button,input[type=button]')).map(function(b){
 return {id:b.id,text:(b.innerText||b.value||'').trim().slice(0,40),shown:vis(b),onclick:(b.getAttribute('onclick')||'').slice(0,200)}}).filter(function(b){return b.onclick||/Btn|Button|OTP/i.test(b.id)}).map(function(b){if(!b.onclick&&!/Btn|Button|OTP/i.test(b.id))b.text='';return b});
var da=null;try{if(window.apex&&apex.da&&apex.da.gEventList)da=apex.da.gEventList.map(function(e){return {name:e.name,trig:e.triggeringElement,ev:e.bindEventType,
 cond:e.triggeringConditionType,expr:e.triggeringExpression,actions:(e.actionList||[]).map(function(a){return {action:a.action,name:a.name,when:a.eventResult,onload:a.executeOnPageInit,
 a1:String(a.attribute01||'').slice(0,500),a2:String(a.attribute02||'').slice(0,200),a3:String(a.attribute03||'').slice(0,200),a4:String(a.attribute04||'').slice(0,200),
 affected:a.affectedElements,affType:a.affectedElementsType,ajax:!!a.ajaxIdentifier,submit:a.pageItemsToSubmit||a.attribute05||''}})}})}catch(x){da='error '+x}
out.dynamic_actions=da;
out.regions=[].slice.call(document.querySelectorAll('[id]')).filter(function(r){return /region|R[0-9]{6,}/i.test(r.id)||r.classList.contains('t-Region')}).map(function(r){return {id:r.id,shown:vis(r),title:((r.querySelector('.t-Region-title,h2,h3')||{}).innerText||'').trim().slice(0,60)}}).slice(0,60);
var html=document.documentElement.outerHTML;var lines=[];var re=/[^\n]{0,160}(belong|BELONG|otp|OTP|UIN|ISSUE|NADRA|citizen|Citizen|VERIFIED|Verified)[^\n]{0,160}/g;var m;while((m=re.exec(html))&&lines.length<60)lines.push(m[0].replace(/\s+/g,' '));
out.mentions=lines;var dt=(document.getElementById('P50_UIN_DATE_OF_ISSUE')||{}).value||'',dh=(document.getElementById('P50_UIN_DATE_OF_ISSUE_1')||{}).value||'',d=dt.replace(/\D/g,''),h=dh.replace(/\D/g,'');var ymd=d.length===8?d.slice(4)+d.slice(2,4)+d.slice(0,2):'',mdy=d.length===8?d.slice(2,4)+d.slice(0,2)+d.slice(4):'';out.date_check={typed_shape:dt.replace(/\d/g,'9'),hidden_shape:dh.replace(/\d/g,'9'),same_ddmmyyyy:!!d&&d===h,same_as_yyyymmdd:!!ymd&&ymd===h,same_as_mmddyyyy:!!mdy&&mdy===h,same_year:d.length===8&&h.indexOf(d.slice(4))>=0};
return JSON.stringify(out,null,1)})()`

// ProbeMobileChange does on page 50.3 what a person does on CDC's own page and
// nothing more: it sets the mobile number box to the number CDC already shows and
// lets CDC's change handler run (CDC's own server check on the number, then CDC's
// own page submit). It records CDC's server answers (status and text, digits and
// emails masked), any message or alert CDC shows, whether the page reloads (up to
// 30 s), and the page's structure afterwards. It presses no button: no Verify
// Mobile Number, no Generate OTP, no Next.
//
// Owner, 2026-11-13: the SIM is registered to the applicant's CNIC, yet every
// mobile press gets "Mobile Number Belongs To must be selected" and "Provided
// Mobile Number is not registered with the CNIC", and P50_BELONG_TO is not drawn.
// The read-only capture showed the number's change handler runs a server check
// (items P50_MOBILE_NUMBER, P50_RELATIVE_CNIC) and then submits the page; this
// reads what that check answers.
func ProbeMobileChange(ctx context.Context, rc RuntimeConfig, v *vault.Vault, tenant, appID string) (string, error) {
	if rc.Pool == nil || v == nil {
		return "", errors.New("needs a browser pool and the vault")
	}
	app, password, err := probeAccount(ctx, rc, v, tenant, appID)
	if err != nil {
		return "", err
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-probe-mobile-change", 10*time.Minute)
	if err != nil {
		return "", errors.New("browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 10*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	login, err := cgp.Login(browser, rc.Endpoints, cgp.Digits(app.CNIC), password)
	if err != nil || !login.OK {
		return "", errors.New("sign-in refused")
	}
	// A plain tab, not newLiveSession: that session aborts every page submit it is
	// not making itself ("fetch: aborting unarmed submit"), CDC's own change submit
	// included, which is what this run is here to see go through.
	c := cgp.IdentityContext{CNIC: cgp.Digits(app.CNIC), Instance: readProfileInstance(browser), AccountType: app.AccountType}
	if err := cgp.NavigateReady(browser, strings.TrimRight(rc.Endpoints.BaseURL, "/")+c.WithStep(cgp.StepMobile).URL(), cgp.DefaultNavTimeout); err != nil {
		return "", errors.New("page 50.3 did not open")
	}
	_ = cgp.WaitAPEXReady(browser, 15*time.Second)
	var before string
	_ = chromedp.Run(browser, chromex.Evaluate(probeMobileJS, &before))
	var started string
	if err := chromedp.Run(browser, chromex.Evaluate(probeChangeJS, &started)); err != nil {
		return "", errors.New("change could not be started")
	}
	reloaded, log := false, ""
	start := time.Now()
	for time.Since(start) < 30*time.Second && browser.Err() == nil {
		var st string
		if chromedp.Run(browser, chromex.Evaluate(`(function(){return (window.__probeMark?'same':'new')+'|'+document.readyState+'|'+(sessionStorage.getItem('__probeLog')||'')})()`, &st)) == nil {
			parts := strings.SplitN(st, "|", 3)
			if len(parts) == 3 {
				log = parts[2]
				if parts[0] == "new" && parts[1] == "complete" {
					reloaded = true
					break
				}
			}
		}
		cgp.SleepCtx(browser, 300*time.Millisecond)
	}
	cgp.SleepCtx(browser, 1500*time.Millisecond)
	var after string
	_ = chromedp.Run(browser, chromex.Evaluate(probeMobileJS, &after))
	_ = chromedp.Run(browser, chromex.Evaluate(`(function(){var l=sessionStorage.getItem('__probeLog')||'';sessionStorage.removeItem('__probeLog');return l})()`, &log))
	out := `{"change_started":` + strconv.Quote(started) + `,"page_reloaded":` + map[bool]string{true: "true", false: "false"}[reloaded] +
		`,"after_ms":` + strconv.Itoa(int(time.Since(start).Milliseconds())) + `,"cdc_answers":` + strconv.Quote(log) + `,"before":` + before + `,"after":` + after + `}`
	out = regexp.MustCompile(`\d{5,}`).ReplaceAllString(out, "#")
	out = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`).ReplaceAllString(out, "<email>")
	return out, nil
}

// probeChangeJS records CDC's answers to its own requests (jQuery AJAX: the
// request's x01.. / p_request names only, status, the answer's text), CDC's
// messages (apex.message, alert), then sets P50_MOBILE_NUMBER to the value CDC
// already holds and fires change exactly as typing does. The log goes to
// sessionStorage so it survives CDC's own page reload.
const probeChangeJS = `(function(){
window.__probeMark=1;sessionStorage.setItem('__probeLog','');
function rec(o){try{var l=JSON.parse(sessionStorage.getItem('__probeLog')||'[]');l.push(o);sessionStorage.setItem('__probeLog',JSON.stringify(l))}catch(e){}}
var jq=(window.apex&&apex.jQuery)||window.jQuery;
if(jq){jq(document).ajaxComplete(function(e,x,s){var d=String(s.data||'');var names=(d.match(/(?:^|&)(p_request|x0[0-9]|p_flow_step_id|pageItems)[^=]*=/g)||[]).join(',');
 var req=(d.match(/p_request=([^&]*)/)||[])[1]||'';
 rec({kind:'ajax',url:String(s.url||'').split('?')[0].slice(-40),request:decodeURIComponent(req).slice(0,80),params:names.slice(0,120),status:x.status,answer:String(x.responseText||'').slice(0,700)})})}
if(window.apex&&apex.message){var se=apex.message.showErrors;apex.message.showErrors=function(a){rec({kind:'showErrors',errors:JSON.stringify(a).slice(0,600)});return se.apply(this,arguments)};
 var sp=apex.message.showPageSuccess;if(sp)apex.message.showPageSuccess=function(m){rec({kind:'success',text:String(m).slice(0,300)});return sp.apply(this,arguments)};
 var al=apex.message.alert;if(al)apex.message.alert=function(m){rec({kind:'apexAlert',text:String(m).slice(0,300)});return al.apply(this,arguments)}}
var wa=window.alert;window.alert=function(m){rec({kind:'alert',text:String(m).slice(0,300)});};
if(window.apex){var sub=apex.submit;apex.submit=function(o){rec({kind:'submit',request:String(typeof o==='string'?o:((o&&o.request)||'')).slice(0,40)});return sub.apply(this,arguments)}}
var el=document.getElementById('P50_MOBILE_NUMBER');if(!el)return 'no number box';
var v=el.value;if(!v)return 'number box empty';
// Once, as typing does: APEX's setter fires the change event itself.
if(window.apex&&apex.item){apex.item('P50_MOBILE_NUMBER').setValue(v,null,false)}else{el.value=v;el.dispatchEvent(new Event('change',{bubbles:true}))}
return 'change fired on the number CDC shows ('+v.length+' digits)'})()`

// MobileStepTest runs the worker's own mobile-step code once against CDC for one
// application, outside the job queue, so a fix is proven live before it ships
// (owner, 2026-11-13: "find the actual fix, test it and then we push it").
// action "send": SubmitMobileNumber when "Generate OTP" is not drawn, then
// SendSMSOTP (CDC sends one SMS code). action "verify": VerifySMSOTP with otp.
// The session is the worker's (newLiveSession, its submit filter included). The
// answer is CDC's words and the mobile flags only; digits are masked by the caller.
func MobileStepTest(ctx context.Context, rc RuntimeConfig, v *vault.Vault, tenant, appID, action, otp string) (string, error) {
	app, password, err := probeAccount(ctx, rc, v, tenant, appID)
	if err != nil {
		return "", err
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-mobile-test", 10*time.Minute)
	if err != nil {
		return "", errors.New("browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 10*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	login, err := cgp.Login(browser, rc.Endpoints, cgp.Digits(app.CNIC), password)
	if err != nil || !login.OK {
		return "", errors.New("sign-in refused")
	}
	f := cgp.IdentityFlow{S: newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)}
	c := cgp.IdentityContext{CNIC: cgp.Digits(app.CNIC), Instance: readProfileInstance(browser), AccountType: app.AccountType}.WithStep(cgp.StepMobile)
	state := func(label string) string {
		vs, e := f.ReadState(ctx, c)
		if e != nil {
			return label + ": read failed"
		}
		return label + ": mobile_verified=" + strconv.FormatBool(isVerified(vs.Mobile)) + " generate_otp_drawn=" + strconv.FormatBool(vs.OffersSMSSend) + " cdc_words=" + strconv.Quote(vs.MobileText)
	}
	var lines []string
	lines = append(lines, state("before"))
	vs, _ := f.ReadState(ctx, c)
	mobile := vs.MobileValue // the number CDC holds for this application
	if mobile == "" {
		return "", errors.New("CDC shows no mobile number on 50.3")
	}
	switch action {
	case "send":
		if !vs.OffersSMSSend {
			res, e := f.SubmitMobileNumber(ctx, c, mobile)
			lines = append(lines, "number submitted: landed="+strconv.FormatBool(res.OK)+errText(e))
			lines = append(lines, state("after number"))
		}
		_, e := f.SendSMSOTP(ctx, c, mobile, cgp.OwnerSelf, "", "", false)
		lines = append(lines, "generate otp:"+errText(e)+okText(e, "CDC accepted"))
	case "switch-asn":
		// Owner, 2026-11-13: CDC's own site shows "Mobile Number Belongs To must be
		// selected" on a Normal account with no field to select it. Switch this
		// unsubmitted draft to Sahulat with the service's own code (ensureProfileOn,
		// canConvertNormalDraft), then record CDC's type on the application.
		home, e := readHome(ctx, f.S, c.Instance)
		if e != nil {
			return strings.Join(lines, "\n"), errors.New("home did not open")
		}
		lines = append(lines, "home: account_type="+home.AccountType+" convertible="+strconv.FormatBool(canConvertNormalDraft(home)))
		if e = ensureProfileOn(ctx, f.S, home, c.CNIC, cgp.AccountAsaan); e != nil {
			lines = append(lines, "switch:"+errText(e))
			break
		}
		if after, e2 := f.ReadState(ctx, c.WithStep(cgp.StepBiometric)); e2 == nil {
			lines = append(lines, "page 50 now: account_type="+after.AccountType+" step1_done="+strconv.FormatBool(after.Step1Done())+" email_verified="+strconv.FormatBool(isVerified(after.Email)))
			if strings.EqualFold(after.AccountType, cgp.AccountAsaan) {
				if app.ID != "" {
					_ = rc.Store.SetAccountType(ctx, tenant, appID, cgp.AccountAsaan)
				}
				lines = append(lines, "application account type set to ASN")
			}
		}
	case "send-verify":
		// One CDC session for both, as in the worker's warm window: CDC refused a
		// code generated in another sign-in ("Entered OTP is incorrect", 2026-11-13).
		// The code arrives in the file otp names, read once and deleted.
		// The number is always submitted first in this session, as a person on
		// CDC's page does before Generate OTP: with "Generate OTP" already drawn and
		// the number not submitted in the session, CDC answered the verify with
		// "Mobile Number Belongs To must be selected" (2026-11-13 18:16 UTC).
		res, e0 := f.SubmitMobileNumber(ctx, c, mobile)
		lines = append(lines, "number submitted: landed="+strconv.FormatBool(res.OK)+errText(e0))
		lines = append(lines, func() string {
			vs2, _ := f.ReadState(ctx, c)
			return "after number: generate_otp_drawn=" + strconv.FormatBool(vs2.OffersSMSSend)
		}())
		// The SIM's owner, as the person chooses it (owner, 2026-11-18: 9899's SIM is
		// not in that CNIC's name, and CDC refused Self). From the environment, never
		// an argument: MOBILE_TEST_OWNER (Self, Father, Husband, Mother, Son, Daughter,
		// Business), MOBILE_TEST_RELATIVE_CNIC, MOBILE_TEST_RELATIVE_NAME.
		owner, relCNIC, relName := os.Getenv("MOBILE_TEST_OWNER"), os.Getenv("MOBILE_TEST_RELATIVE_CNIC"), os.Getenv("MOBILE_TEST_RELATIVE_NAME")
		if owner == "" {
			owner = cgp.OwnerSelf
		}
		lines = append(lines, "owner: "+owner)
		// As the worker does (identity.go sms_send): only "Verify Mobile Number"
		// drawn after the number -> press it with the owner, then Generate OTP.
		if vs3, _ := f.ReadState(ctx, c); vs3.MobileByPMD() {
			_, pe := f.VerifyMobileByPMD(ctx, c, mobile, owner, relCNIC, relName, true)
			lines = append(lines, "verify mobile number (no code):"+errText(pe)+okText(pe, "CDC accepted"))
			lines = append(lines, state("after verify mobile number"))
		}
		_, e := f.SendSMSOTP(ctx, c, mobile, owner, relCNIC, relName, true)
		lines = append(lines, "generate otp:"+errText(e)+okText(e, "CDC accepted"))
		lines = append(lines, state("after generate otp"))
		if e != nil {
			break
		}
		fmt.Println(strings.Join(lines, "\n") + "\nwaiting for the code")
		code := ""
		for start := time.Now(); time.Since(start) < 10*time.Minute && code == "" && ctx.Err() == nil; {
			if b, err := os.ReadFile(otp); err == nil {
				code = strings.TrimSpace(string(b))
				_ = os.Remove(otp)
				break
			}
			cgp.SleepCtx(ctx, 2*time.Second)
		}
		if code == "" {
			return strings.Join(lines, "\n"), errors.New("no code arrived")
		}
		_, e = f.VerifySMSOTP(ctx, c, mobile, code, owner, relCNIC, relName, true)
		lines = append(lines, "verify:"+errText(e)+okText(e, "CDC accepted"))
	case "iban":
		// Owner, 2026-11-18: the IBAN CDC already holds for this account is verified
		// as the worker does it (identity.go iban_verify): CDC's own bank lookup, then
		// "Verify" (Proceed_RAAST_Verification). Nothing is typed but the IBAN CDC shows.
		ic := c.WithStep(cgp.StepIBAN)
		iv, ie := f.ReadState(ctx, ic)
		if ie != nil {
			return strings.Join(lines, "\n"), errors.New("page 50.4 did not open")
		}
		lines = append(lines, "iban before: verified="+strconv.FormatBool(isVerified(iv.IBAN))+" shown="+strconv.FormatBool(iv.IBANValue != "")+" cdc_words="+strconv.Quote(iv.IBANText))
		if isVerified(iv.IBAN) || iv.IBANValue == "" {
			break
		}
		bank, _ := f.LookupBankName(ctx, ic, iv.IBANValue)
		lines = append(lines, "bank found="+strconv.FormatBool(bank != ""))
		_, ie = f.VerifyIBAN(ctx, ic, iv.IBANValue, bank)
		lines = append(lines, "verify iban:"+errText(ie)+okText(ie, "CDC accepted"))
		if after, e := f.ReadState(ctx, ic); e == nil {
			lines = append(lines, "iban after: verified="+strconv.FormatBool(isVerified(after.IBAN))+" cdc_words="+strconv.Quote(after.IBANText))
		}
	case "verify":
		if otp == "" {
			return "", errors.New("no code given")
		}
		_, e := f.VerifySMSOTP(ctx, c, mobile, otp, cgp.OwnerSelf, "", "", false)
		lines = append(lines, "verify:"+errText(e)+okText(e, "CDC accepted"))
	default:
		return "", errors.New("action is send or verify")
	}
	lines = append(lines, state("after"))
	return strings.Join(lines, "\n"), nil
}

func errText(e error) string {
	if e == nil {
		return ""
	}
	return " error=" + strconv.Quote(e.Error())
}

func okText(e error, s string) string {
	if e != nil {
		return ""
	}
	return " " + s
}

// probeAccount is the account a probe signs in to. TENANT/APPLICATION uses the
// application's stored CDC credential; "label/NAME" uses a test account from the
// sealed list (Admin > KYC test accounts) by its label, for an account with no
// stored credential (owner, 2026-11-18: the CNIC ending 9899, test account
// form-saved, whose application here has none). The application returned for a
// label carries only the CNIC.
func probeAccount(ctx context.Context, rc RuntimeConfig, v *vault.Vault, tenant, appID string) (store.Application, string, error) {
	if tenant == "label" {
		ids, err := walkIdentities(ctx, rc, "")
		if err != nil {
			return store.Application{}, "", err
		}
		for _, id := range ids {
			if id.Label == appID && id.Password != "" {
				return store.Application{CNIC: id.CNIC}, id.Password, nil
			}
		}
		return store.Application{}, "", errors.New("no signed-up test account with that label")
	}
	app, err := rc.Store.GetApplication(ctx, tenant, appID)
	if err != nil {
		return app, "", errors.New("application not found")
	}
	password := ""
	if s, e := v.Get(ctx, tenant, appID); e == nil {
		password = s.Password
	}
	if password == "" {
		if s, e := v.GetRetained(ctx, app.CNIC); e == nil {
			password = s.Password
		}
	}
	if password == "" {
		return app, "", errors.New("no stored credential for this application")
	}
	return app, password, nil
}

// ibanElementsJS lists page 50.4's elements that name the IBAN, RAAST, a bank or a
// status image: tag, id, value or text (cut short), image src, shown; and the
// lines of the page's text around "IBAN Verification Status".
const ibanElementsJS = `(function(){
function vis(e){return !!(e.offsetParent||e.getClientRects().length)}
var out=[];[].slice.call(document.querySelectorAll('[id],img')).forEach(function(e){
 var id=e.id||'';var src=e.getAttribute&&e.getAttribute('src')||'';
 if(!/IBAN|RAAST|BANK|VERIF/i.test(id)&&!/verif|tick|raast/i.test(src))return;
 var val=('value' in e&&e.tagName!=='BUTTON')?String(e.value||''):'';var txt=(e.innerText||'').trim().slice(0,160);
 out.push({tag:e.tagName.toLowerCase(),id:id,type:e.type||'',shown:vis(e),value:val.slice(0,160),text:txt,src:src.split('/').pop(),html:e.tagName==='SPAN'||e.tagName==='DIV'?'':e.outerHTML.slice(0,200)})});
var t=document.body.innerText.split('\n').map(function(l){return l.trim()}).filter(Boolean);var i=t.findIndex(function(l){return /IBAN Verification Status/i.test(l)});
return JSON.stringify({elements:out,status_text:i<0?[]:t.slice(i,i+4)},null,1)})()`
