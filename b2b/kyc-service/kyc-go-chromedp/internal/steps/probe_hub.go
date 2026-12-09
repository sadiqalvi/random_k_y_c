package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// ProbeHub reads CDC's document hub (page 56) for one application, read only, and
// presses "Submit Asset Class" once in the read-only session, to learn why the
// submission's press did not open page 62 (known-issues #453; owner's permission
// for application 10bcfca1, 2026-11-22). It records the button (disabled, its
// script and the Dynamic Actions bound to it), any alert, confirm or APEX message
// CDC shows, any pop-up dialog, where the page goes, and every request the press
// tried to send (refused by the read-only session, path only). Nothing is sent to
// CDC: the read-only session aborts every request but GETs. Digits and emails are
// masked in the output.
func ProbeHub(ctx context.Context, rc RuntimeConfig, v *vault.Vault, tenant, appID string) (string, error) {
	if rc.Pool == nil || v == nil {
		return "", errors.New("needs a browser pool and the vault")
	}
	app, password, err := probeAccount(ctx, rc, v, tenant, appID)
	if err != nil {
		return "", err
	}
	label := probeHubLabel()
	tab, err := rc.Pool.Acquire(ctx, "cdc-probe-hub", 10*time.Minute)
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
	instance := readProfileInstance(browser)
	hub := cgp.HubPath
	if instance != "" {
		hub += "?session=" + instance
	}
	if _, err := s.Get(ctx, hub); err != nil {
		return "", errors.New("the hub did not open")
	}
	var before string
	if err := chromedp.Run(browser, chromex.Evaluate(fmt.Sprintf(probeHubJS, label), &before)); err != nil {
		return "", errors.New("hub read failed")
	}
	s.mu.Lock()
	mark := len(s.blocked)
	s.mu.Unlock()
	var start, clicked string
	_ = chromedp.Run(browser, chromex.Evaluate(`location.pathname`, &start))
	_ = chromedp.Run(browser, chromex.Evaluate(fmt.Sprintf(probeHubPressJS, label), &clicked))
	landed, after := "", ""
	for i := 0; i < 40 && browser.Err() == nil; i++ {
		cgp.SleepCtx(browser, 500*time.Millisecond)
		var path string
		_ = chromedp.Run(browser, chromex.Evaluate(`location.pathname`, &path))
		if path != "" && path != start {
			landed = path
			break
		}
	}
	cgp.SleepCtx(browser, 1500*time.Millisecond)
	_ = chromedp.Run(browser, chromex.Evaluate(probeHubAfterJS, &after))
	s.mu.Lock()
	blocked := append([]string(nil), s.blocked[mark:]...)
	s.mu.Unlock()
	// Page 50.4's bank-account verdict in CDC's words (the status boxes' text, tags
	// removed): CDC keeps the hub's button disabled while identity is not done.
	iban := ""
	c := cgp.IdentityContext{CNIC: cgp.Digits(app.CNIC), Instance: instance, AccountType: app.AccountType}
	if _, err := s.Get(ctx, c.WithStep(cgp.StepIBAN).URL()); err == nil {
		_ = chromedp.Run(browser, chromex.Evaluate(`(function(){function t(id){var e=document.getElementById(id);if(!e)return null;var d=document.createElement('div');d.innerHTML=e.value||e.textContent||'';var img=[...d.querySelectorAll('img')].map(function(i){return (i.getAttribute('src')||'').split('/').pop()});return {shown:!!(e.offsetParent||e.getClientRects().length),text:(d.innerText||'').replace(/\s+/g,' ').trim().slice(0,300),images:img}}return JSON.stringify({step:(location.search.match(/p50_current_step=([^&]*)/i)||[])[1]||'',status:t('P50_IBAN_STATUS'),not_verified:t('P50_IBAN_STATUS_NON_VER'),raast_check:(document.getElementById('P50_RAAST_CHECK')||{}).value||null})})()`, &iban))
	}
	cnic4 := cgp.Digits(app.CNIC)
	if len(cnic4) > 4 {
		cnic4 = cnic4[len(cnic4)-4:]
	}
	out := fmt.Sprintf(`{"label":%q,"cnic_last4":%q,"hub":%s,"press":%q,"landed":%q,"refused_requests":%q,"after":%s,"page50_iban":%s}`, label, cnic4, before, clicked, landed, strings.Join(blocked, " ; "), orNull(after), orNull(iban))
	out = regexp.MustCompile(`\d{5,}`).ReplaceAllString(out, "#")
	out = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`).ReplaceAllString(out, "<email>")
	return out, nil
}

// probeHubLabel is the hub button ProbeHub presses: PROBE_HUB_LABEL, else "Submit Asset
// Class". Owner, 2026-12-09: learn what the hub's "Submit Update" does on a Discrepant
// profile (test account CNIC …7009, label request-sent-needs-fix) before corrections are
// sent from pyPSX (ERRATA E5, roadmap Step 6). Still read only: the session refuses every
// request but GETs, so the press can only render pages.
func probeHubLabel() string {
	if l := strings.TrimSpace(os.Getenv("PROBE_HUB_LABEL")); l != "" {
		return l
	}
	return cgp.HubForwardLabel
}

func orNull(s string) string {
	if strings.TrimSpace(s) == "" {
		return "null"
	}
	return s
}

// probeHubJS: the forward button and what is bound to it, before the press.
const probeHubJS = `(function(label){
function vis(e){return !!(e.offsetParent||e.getClientRects().length)}
function t(x,n){return String(x==null?'':x).replace(/\s+/g,' ').slice(0,n||400)}
var all=[...document.querySelectorAll('button,a,input[type=button],input[type=submit]')];
var b=all.find(function(x){return (x.innerText||x.value||'').trim()===label});
var out={path:location.pathname,buttons:all.filter(vis).map(function(x){return t(x.innerText||x.value,40)+'#'+(x.id||'')}).filter(function(x){return x.length>1}).slice(0,30)};
if(!b){out.button=null;return JSON.stringify(out)}
var ev={};try{var d=window.apex&&apex.jQuery&&apex.jQuery._data(b,'events');if(d)for(var k in d)ev[k]=d[k].length}catch(e){}
out.button={tag:b.tagName,id:b.id,type:b.type||'',cls:t(b.className,200),disabled:!!b.disabled,aria_disabled:b.getAttribute('aria-disabled'),visible:vis(b),onclick:t(b.getAttribute('onclick'),400),href:t(b.getAttribute('href'),300),data:t([...b.attributes].filter(function(a){return a.name.indexOf('data-')===0}).map(function(a){return a.name+'='+a.value}).join(' '),300),jquery_events:ev,same_id:document.querySelectorAll('#'+CSS.escape(b.id||'x')).length};
var das=[];try{(apex.da&&apex.da.gEventList||[]).forEach(function(e){var trg=t(e.triggeringElement||'',120);if(b.id&&trg.indexOf(b.id)<0&&!(e.triggeringElementType==='BUTTON'))return;das.push({name:t(e.name,80),trigger:trg,type:e.triggeringElementType||'',event:e.bindEventType||'',condition:t(e.triggeringConditionType||'',40)+' '+t(e.triggeringExpression||'',120),actions:(e.actionList||[]).map(function(a){return t(a.action,60)+' '+t(a.javascriptFunction?String(a.javascriptFunction):'',500)+' '+t(a.attribute01,300)+' '+t(a.attribute02,100)})})})}catch(e){das.push('da read failed: '+e)}
out.dynamic_actions=das.slice(0,12);
var html=document.documentElement.outerHTML,snips=[],re=/asset[-_ ]?class|cgp-asset-class|Submit Asset Class/ig,m;while((m=re.exec(html))&&snips.length<10){snips.push(t(html.slice(Math.max(0,m.index-250),m.index+250),500))}
out.snippets=snips;
return JSON.stringify(out)})(%q)`

// probeHubPressJS records what CDC says (alerts, confirms, APEX messages) and
// presses the button once.
const probeHubPressJS = `(function(label){
window.__probe=[];var rec=function(k,m){window.__probe.push(k+': '+String(m).replace(/\s+/g,' ').slice(0,300))};
window.alert=function(m){rec('alert',m)};window.confirm=function(m){rec('confirm',m);return false};window.prompt=function(m){rec('prompt',m);return null};
try{if(window.apex&&apex.message){var a=apex.message.alert,c=apex.message.confirm,se=apex.message.showErrors;apex.message.alert=function(m){rec('apex.alert',m)};apex.message.confirm=function(m,cb){rec('apex.confirm',m);if(cb)cb(false)};apex.message.showErrors=function(e){rec('apex.showErrors',JSON.stringify(e))}}}catch(e){}
var oe=console.error;console.error=function(){rec('console.error',[].slice.call(arguments).join(' '));try{oe.apply(console,arguments)}catch(e){}};
window.addEventListener('error',function(e){rec('js error',e.message)});
var b=[...document.querySelectorAll('button,a,input[type=button],input[type=submit]')].find(function(x){return (x.innerText||x.value||'').trim()===label});
if(!b)return 'absent';
b.click();return 'clicked'})(%q)`

// probeHubAfterJS: what the page shows after the press.
const probeHubAfterJS = `(function(){
function vis(e){return !!(e.offsetParent||e.getClientRects().length)}
function t(x,n){return String(x==null?'':x).replace(/\s+/g,' ').slice(0,n||300)}
var msgs=[...document.querySelectorAll('#APEX_ERROR_MESSAGE,#APEX_SUCCESS_MESSAGE,.t-Alert,.a-Notification,.ui-dialog,.t-Dialog,.a-Dialog,[role=dialog],[role=alertdialog],.u-Processing')].filter(vis).map(function(e){return t(e.className,60)+': '+t(e.innerText,300)});
var frames=[...document.querySelectorAll('iframe')].map(function(f){return t(f.getAttribute('src'),200)}).filter(Boolean);
return JSON.stringify({path:location.pathname,said:window.__probe||[],shown:msgs.slice(0,8),iframes:frames.slice(0,6)})})()`
