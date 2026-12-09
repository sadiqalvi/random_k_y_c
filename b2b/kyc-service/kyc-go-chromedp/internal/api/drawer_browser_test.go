package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
)

// between returns the source from the line starting with start up to (not
// including) the line starting with end.
func between(t *testing.T, src, start, end string) string {
	t.Helper()
	i := strings.Index(src, start)
	j := strings.Index(src[i+1:], end)
	if i < 0 || j < 0 {
		t.Fatalf("markers %q..%q not found", start, end)
	}
	return src[i : i+1+j]
}

// Overhaul 4.4 (D11, G4d): the hosted page draws the verification drawer from the
// server's canonical descriptor alone. Its real drawer code (renderDrawer) runs in
// Chrome on descriptors kycstate.Evaluate produced: a Normal account before CDC
// (the biometric drawer, Normal's mobile questions, the type switch), the same once
// CDC has checked the date (Confirm unlocked), and one after CDC holds the type
// (the switch disabled with the server's reason, CDC's error beside its item).
func TestDrawersRenderTheDescriptor(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	// (The secure fields' frame.js drawerView was drawn beside it until Step 2b, 2026-12-08.)
	hosted := string(hostedJS) // hosted/hosted.js since Step 1b (the script left hosted.html)
	hostedDrawer := between(t, hosted, "const DRAWER_STEPS =", "function node(tag, text)")

	yes := true
	cases := map[string]kycstate.Journey{
		"nor_before_cdc": kycstate.Evaluate(kycstate.Input{RequestedType: "NOR", Signals: kycstate.Signals{EmailProved: true}}),
		"nor_date_locked": kycstate.Evaluate(kycstate.Input{RequestedType: "NOR", Truth: kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: "NOR",
			Page50: kycstate.Page50{Step1: kycstate.GateNotStarted, DateLocked: &yes, Liveness: kycstate.GateInProgress}}}),
		"asn_iban_refused": kycstate.Evaluate(kycstate.Input{RequestedType: "ASN", Truth: kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: "ASN",
			Page50: kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GateFailed}}}),
	}
	descriptors, _ := json.Marshal(cases)

	// A harness: the helpers the page already has (node, $), a recorder for what the
	// buttons send, and the drawer drawn into its box.
	script := `(()=>{const out={},sent=[];
const node=(tag,text)=>{const n=document.createElement(tag);if(text!==undefined)n.textContent=text;return n};
const $=id=>document.getElementById(id);document.body.innerHTML='<div id="hostedBox"><div id="accountType"></div><div id="drawer"></div></div><dialog id="typeConfirm"><p id="typeConfirmText"></p><button id="typeConfirmGo"></button><button id="typeConfirmCancel"></button></dialog><button id="biometric"></button>';
$('biometric').onclick=()=>sent.push('hosted:bio_ack');
const run=fn=>fn(),call=(a,b)=>{sent.push('hosted:'+a+':'+JSON.stringify(b));return Promise.resolve({})},refresh=()=>Promise.resolve();
let appState={};
` + hostedDrawer + `
const view=el=>({text:el.textContent,confirm:el.querySelector('button:not([data-type]):not(.type-pill)')?.disabled??null, // the pill (issue #4, Step 1b) is not the Confirm button
 types:[...el.querySelectorAll('button[data-type]')].map(b=>b.dataset.type+(b.disabled?'-':'+')),gates:[...el.querySelectorAll('[data-gate]')].map(s=>s.dataset.gate+'='+s.dataset.status),
 errorItems:[...el.querySelectorAll('.error')].map(e=>e.dataset.item),mobile:[...el.querySelectorAll('[data-item]')].filter(p=>p.closest('.pypsx-mobile-scrutiny,#mobileScrutiny')).length,
 hidden:el.hidden});
for(const [name,c] of Object.entries(D)){
 appState={canonical:c};renderDrawer();const h=view($('hostedBox')); // the account type sits beside the drawer since #505 (2026-11-30)
 for(const b of $('hostedBox').querySelectorAll('button'))if(!b.disabled)b.click();
 out[name]={hosted:h};}
out.sent=sent;return JSON.stringify(out)})()`
	script = "const D=" + string(descriptors) + ";" + script

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "drawers", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	var raw string
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate("about:blank"), chromedp.Evaluate(script, &raw)); err != nil {
		t.Fatal(err)
	}
	type view struct {
		Text       string   `json:"text"`
		Confirm    *bool    `json:"confirm"`
		Types      []string `json:"types"`
		Gates      []string `json:"gates"`
		ErrorItems []string `json:"errorItems"`
		Mobile     int      `json:"mobile"`
		Hidden     bool     `json:"hidden"`
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	for _, name := range []string{"nor_before_cdc", "nor_date_locked", "asn_iban_refused"} {
		var both map[string]view
		_ = json.Unmarshal(out[name], &both)
		for variant, v := range both {
			where := name + "/" + variant
			switch name {
			case "nor_before_cdc":
				// Before CDC: Verify Biometric shown, Confirm locked until CDC checks the date,
				// Normal's mobile questions, and the switch offered (NOR current).
				if !strings.Contains(v.Text, "Verify Biometric") || v.Confirm == nil || !*v.Confirm || v.Mobile != 4 || strings.Join(v.Types, ",") != "ASN+,NOR-" || v.Hidden {
					t.Errorf("%s: %+v", where, v)
				}
			case "nor_date_locked":
				// The date locked (P50_BIO_CHECK_NADRA_TABLE disabled): Confirm unlocked; the
				// switch is gone with the server's reason (CDC holds the type, #312), in plain
				// words since 2026-11-30 (#507: it named "#312" and the errata).
				if v.Confirm == nil || *v.Confirm || len(v.Types) != 0 || !strings.Contains(v.Text, "cannot be changed here") || strings.Contains(v.Text, "#312") {
					t.Errorf("%s: %+v", where, v)
				}
			case "asn_iban_refused":
				// Sahulat: no liveness pill; CDC's refusal beside its item.
				if strings.Contains(strings.Join(v.Gates, ","), "biometric") || strings.Join(v.ErrorItems, ",") != "P50_IBAN" || strings.Contains(v.Text, "Verify Biometric") {
					t.Errorf("%s: %+v", where, v)
				}
			}
		}
	}
	var sent []string
	_ = json.Unmarshal(out["sent"], &sent)
	got := strings.Join(sent, " ")
	for _, want := range []string{`hosted:account_type:{"account_type":"ASN"}`, "hosted:bio_ack"} {
		if !strings.Contains(got, want) {
			t.Errorf("the buttons did not send %q: %s", want, got)
		}
	}
}

// Gate 6 refinement 1: a CDC-locked field shows NADRA's value, and a different
// answer typed before is a note beside it; an editable field shows what was typed.
// The hosted page's real field code runs in Chrome on fields the server built
// (mergeCDCValue): its read-only row. (The secure fields' form loop ran beside it until
// Step 2b, 2026-12-08.)
func TestLockedFieldsShowNADRAsValueInBothVariants(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	locked := hostedField{Key: "full_name", Label: "Full name", Kind: "text", Value: "MY TYPD NAME"}
	mergeCDCValue(&locked, "MY TYPED NAME", true)
	editable := hostedField{Key: "place_of_birth", Label: "Place of birth", Kind: "text", Value: "KARACHI"}
	mergeCDCValue(&editable, "LAHORE", false)
	fields, _ := json.Marshal([]hostedField{locked, editable})

	hostedRow := between(t, string(hostedJS), "if (field.readonly) {\n        row = node('div');", "const input = control(field);")
	script := `(()=>{const F=` + string(fields) + `;
const node=(tag,text)=>{const n=document.createElement(tag);if(text!==undefined)n.textContent=text;return n};
// hosted: its read-only row, the editable control stubbed as an input with the value
const form=document.createElement('form');for(const field of F){let row;
` + hostedRow + `
 row=node('div');const i=node('input');i.value=field.value;row.append(i);form.append(row)}
` + `
return JSON.stringify({hosted:{text:form.textContent,inputs:[...form.querySelectorAll('input')].map(i=>i.value),notes:form.querySelectorAll('.draft-value').length}})})()`

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "locked-fields", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	var raw string
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate("about:blank"), chromedp.Evaluate(script, &raw)); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Hosted struct {
			Text   string   `json:"text"`
			Inputs []string `json:"inputs"`
			Notes  int      `json:"notes"`
		} `json:"hosted"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	h := out.Hosted
	if !strings.Contains(h.Text, "MY TYPED NAME") || !strings.Contains(h.Text, "you previously entered MY TYPD NAME") || h.Notes != 1 || strings.Join(h.Inputs, ",") != "KARACHI" {
		t.Errorf("hosted: %+v", h)
	}
}

// F22 (overhaul 5.4): the hosted page's steps follow the server's canonical journey.
// Its real routing code (done, shown, firstOpen) runs in Chrome on descriptors
// kycstate.Evaluate produced; the step it opens is the server's next step.
// Phase B1 (owner, 2026-11-30): next is the form while a verification is due, so the
// page opens the form ("profile") and the header's Verify panel shows the due
// verification's step (VERIFY_STEP, from canonical.verification); want is that step.
func TestHostedStepsFollowTheCanonicalJourney(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	yes := true
	verified := kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GateVerified, IBANFlag: "Y"}
	signed := func(p kycstate.Page50, at string) kycstate.CDCTruth {
		return kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: at, Page50: p}
	}
	pending := verified
	pending.IBAN, pending.IBANFlag = kycstate.GatePending, "N"
	cases := map[string]struct {
		J    kycstate.Journey `json:"j"`
		Want string           `json:"want"`
	}{
		// Phase B1: the email code is still first (Q3), and the form is the page.
		"email code first":   {kycstate.Evaluate(kycstate.Input{}), "account"},
		"registration":       {kycstate.Evaluate(kycstate.Input{Signals: kycstate.Signals{EmailProved: true}}), "account"},
		"date":               {kycstate.Evaluate(kycstate.Input{Truth: signed(kycstate.Page50{Step1: kycstate.GateNotStarted}, "ASN")}), "issue"},
		"liveness":           {kycstate.Evaluate(kycstate.Input{RequestedType: "NOR", Truth: signed(kycstate.Page50{Step1: kycstate.GateVerified, DateLocked: &yes, Liveness: kycstate.GateInProgress}, "NOR")}), "biometric"},
		"mobile next":        {kycstate.Evaluate(kycstate.Input{Truth: signed(kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateNotStarted}, "ASN")}), "mobile"},
		"IBAN pending: form": {kycstate.Evaluate(kycstate.Input{Truth: signed(pending, "ASN")}), "profile"},
		"submitted":          {kycstate.Evaluate(kycstate.Input{Truth: kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileSubmitted}}), "review"},
	}
	descs, _ := json.Marshal(cases)
	routing := between(t, string(hostedJS), "const ORDER = [", "function allowed(k) {")
	verifyStep := between(t, string(hostedJS), "const VERIFY_STEP =", "\nconst VERIFY_WORDS")
	script := `(()=>{const C=` + string(descs) + `;let busy=false;const $=()=>({querySelector:()=>null});let appState={};
` + verifyStep + `
` + routing + `
// The page (firstOpen) is the form while a verification is due; the verification is the
// Verify panel's due item (renderVerify shows VERIFY_STEP[due.key]).
const opens=c=>{const page=firstOpen(),due=(c.verification?.items||[]).find(i=>i.status==='due');return due&&page==='profile'?VERIFY_STEP[due.key]:page};
const out={};for(const [name,c] of Object.entries(C)){appState={canonical_journey:true,canonical:c.j,application:{}};out[name]=(c.j.next==='email_code'?'account':opens(c.j))+'|'+c.want;
 if(c.j.next!=='email_code'&&(c.j.stage==='registration'||c.j.stage==='identity')&&firstOpen()!=='profile')out[name+' (form-first)']=firstOpen()+'|profile'}
appState={application:{},cdc_checks:{email:'verified',mobile:'verified',iban:'verified',issue_date:'verified',liveness:'not_required'}};out.legacy=done('email')+'';
return JSON.stringify(out)})()`

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "hosted-routing", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	var raw string
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate("about:blank"), chromedp.Evaluate(script, &raw)); err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	_ = json.Unmarshal([]byte(raw), &out)
	for name, v := range out {
		if name == "legacy" {
			if v != "true" {
				t.Errorf("the legacy reading (no canonical journey) must still work: %s", v)
			}
			continue
		}
		parts := strings.SplitN(v, "|", 2)
		if parts[0] != parts[1] {
			t.Errorf("%s: the page opens %s, the server says %s", name, parts[0], parts[1])
		}
	}
}
