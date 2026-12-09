package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// Step 1b in Chromium, on the real page and its real script (owner, 2026-12-04, issues
// #4, #5, #6): one account-type pill with the type in use, opening a two-way choice with
// no "Switch to" (Normal asks first, Q10), or disabled with its reason in words; no gate
// pills on the form: the liveness and mobile questions are in the Verify panel, and only
// CDC's remarks stay above the form; the remembered device shows a lone "Sign out".
func TestHostedTypePillAndCalmCanvasInChromium(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	srv, _, _, _, _ := embedServer(t)
	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	truth := kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GateVerified}}
	draft := map[string]json.RawMessage{"personal": json.RawMessage(`{"details":{"x":1}}`)}
	open := kycstate.Evaluate(kycstate.Input{RequestedType: "ASN", Truth: truth, Draft: draft, Signals: kycstate.Signals{Mode: "hosted", NadraRead: true, CDCAccountExists: true}})
	truth.ProfileStatus = kycstate.ProfileSubmitted
	locked := kycstate.Evaluate(kycstate.Input{RequestedType: "ASN", Truth: truth, Draft: draft, Signals: kycstate.Signals{Mode: "hosted", NadraRead: true, CDCAccountExists: true}})
	a, _ := json.Marshal(open)
	b, _ := json.Marshal(locked)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "hosted-stage2", 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(ts.URL+"/kyc/hosted/"), chromedp.Poll(`typeof renderDrawer==='function'&&typeof renderAccountType==='function'`, nil, chromedp.WithPollingTimeout(20*time.Second))); err != nil {
		t.Fatal(err)
	}
	script := `(async()=>{
const sent=[];const realFetch=window.fetch;window.fetch=(u,o)=>{sent.push(String(u));return realFetch(u,o)};
const out={};
appState={canonical:` + string(a) + `};
appState.canonical.drawer=Object.assign(appState.canonical.drawer||{},{step:'biometric',biometric_required:true,biometric_help:{status_message:'Do the check',instructions:['Open CDC Access'],can_confirm_now:true},
 mobile_scrutiny_form:true,mobile_fields:[{item:'P50_BELONG_TO',label:'Number belongs to',required:true}]});
appState.canonical.remarks=[{section:'Documents',field:'CNIC Back',note:'blurry image'}];
renderDrawer();
const box=$('accountType'),pill=box.querySelector('button.type-pill'),menu=box.querySelector('.type-menu');
out.pills=box.querySelectorAll('button.type-pill').length;out.pillText=pill.textContent;out.popup=pill.getAttribute('aria-haspopup');out.menuHidden=menu.hidden;
pill.click();out.menuOpen=!menu.hidden;
out.options=[...menu.querySelectorAll('button[data-type]')].map(x=>x.textContent+'|'+x.disabled+'|'+x.getAttribute('aria-checked'));
menu.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true}));out.escClosed=menu.hidden;
pill.click();menu.querySelector('button[data-type=NOR]').click();
out.confirmOpen=$('typeConfirm').open;out.confirmTitle=$('typeConfirm').querySelector('h2,h3,strong,b')?.textContent||'';out.confirmText=$('typeConfirmText').textContent;
$('typeConfirmCancel').click();await new Promise(r=>setTimeout(r,300));out.sentAfterCancel=sent.filter(u=>u.includes('account_type')).length;
out.gatePills=document.querySelectorAll('.pills,.pill').length;
out.drawerInPanel=$('drawer').closest('dialog')?.id||'';out.liveness=!!$('drawer').querySelector('#biometricDrawer');out.mobile=!!$('drawer').querySelector('#mobileScrutiny');
out.urgent=!$('urgent').hidden&&$('urgent').querySelectorAll('li.remark').length;out.urgentInPanel=!!$('urgent').closest('dialog');
appState={canonical:` + string(b) + `};renderDrawer();
const p2=$('accountType').querySelector('button.type-pill');
out.lockedDisabled=p2.disabled;out.lockedReason=$('accountType').querySelector('.type-reason')?.textContent||'';out.lockedMenu=$('accountType').querySelectorAll('.type-menu').length;
out.signOut=$('deviceNote').textContent.trim();
out.allText=document.body.innerText;
window.fetch=realFetch;return JSON.stringify(out)})()`
	var raw string
	if err := chromedp.Run(tab.Ctx, chromedp.Evaluate(script, &raw, func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) })); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Pills           int      `json:"pills"`
		PillText        string   `json:"pillText"`
		Popup           string   `json:"popup"`
		MenuHidden      bool     `json:"menuHidden"`
		MenuOpen        bool     `json:"menuOpen"`
		Options         []string `json:"options"`
		EscClosed       bool     `json:"escClosed"`
		ConfirmOpen     bool     `json:"confirmOpen"`
		ConfirmTitle    string   `json:"confirmTitle"`
		ConfirmText     string   `json:"confirmText"`
		SentAfterCancel int      `json:"sentAfterCancel"`
		GatePills       int      `json:"gatePills"`
		DrawerInPanel   string   `json:"drawerInPanel"`
		Liveness        bool     `json:"liveness"`
		Mobile          bool     `json:"mobile"`
		Urgent          int      `json:"urgent"`
		UrgentInPanel   bool     `json:"urgentInPanel"`
		LockedDisabled  bool     `json:"lockedDisabled"`
		LockedReason    string   `json:"lockedReason"`
		LockedMenu      int      `json:"lockedMenu"`
		SignOut         string   `json:"signOut"`
		AllText         string   `json:"allText"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	// #4
	if out.Pills != 1 || out.PillText != "Sahulat" || out.Popup != "menu" || !out.MenuHidden || !out.MenuOpen || !out.EscClosed {
		t.Errorf("#4 pill: %+v", out)
	}
	if strings.Join(out.Options, ",") != "Sahulat|true|true,Normal|false|false" {
		t.Errorf("#4 choice: %v", out.Options)
	}
	if !out.ConfirmOpen || out.ConfirmText != kycstate.NormalSwitchNotice || out.SentAfterCancel != 0 {
		t.Errorf("Q10 confirm: open=%v text=%q sent=%d", out.ConfirmOpen, out.ConfirmText, out.SentAfterCancel)
	}
	if !out.LockedDisabled || out.LockedMenu != 0 || out.LockedReason == "" || plainRef.MatchString(out.LockedReason) {
		t.Errorf("#4 locked: %+v", out)
	}
	// #5
	if out.GatePills != 0 || out.DrawerInPanel != "verifyPanel" || !out.Liveness || !out.Mobile || out.Urgent != 1 || out.UrgentInPanel {
		t.Errorf("#5 canvas: %+v", out)
	}
	// #6 and #8
	if out.SignOut != "Sign out" || bannedCopy.MatchString(out.AllText) {
		t.Errorf("#6 copy: sign-out %q; banned %q", out.SignOut, bannedCopy.FindString(out.AllText))
	}
}
