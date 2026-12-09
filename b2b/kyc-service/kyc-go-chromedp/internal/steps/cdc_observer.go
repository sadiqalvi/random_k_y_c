package steps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// Observe the already rendered DOM, before filling or firing any dynamic action.
// No new navigation, settle delay, submit, or per-applicant value is introduced.
// Option codes are digested in-process; labels and selected values are not read.
func (s *liveBrowserSession) observeCDCPage(caller, browser context.Context, spec cgp.SubmitSpec) error {
	return s.captureCDCPage(caller, browser, spec, true)
}
func (s *liveBrowserSession) captureCDCPage(caller, browser context.Context, spec cgp.SubmitSpec, beforeWrite bool) error {
	observer := cdcmap.ObserverFrom(caller)
	if observer == nil {
		return nil
	}
	var raw []struct {
		cdcmap.ObservedControl
		Options []string `json:"options"`
	}
	// Match schemaJS's APEX wrapper markers and grouped radio/checkbox names.
	// HTML required alone misses CDC's required markers. Never call schemaJS
	// here: its values and labels must not enter observation evidence.
	js := `(()=>{const out={};for(const e of document.querySelectorAll('input,select,textarea')){
const kind=e.tagName==='SELECT'?'select':e.tagName==='TEXTAREA'?'textarea':(e.type||'text').toLowerCase();
if(['submit','button','reset'].includes(kind))continue;
const group=kind==='radio'||kind==='checkbox';const id=group&&e.name?e.name:e.id;
if(!/^P[0-9]+_[A-Z0-9_]+$/.test(id))continue;
const wrap=e.closest('.t-Form-fieldContainer,.apex-item-wrapper,.t-Form-field')||e.parentElement;
const required=!!e.required||e.getAttribute('aria-required')==='true'||!!(wrap&&(wrap.classList.contains('is-required')||wrap.classList.contains('u-Field--required')||wrap.querySelector('.u-Field--required,.a-Form-requiredIndicator,.t-Form-itemRequired')));
const item={id,kind,required,readonly:!!e.readOnly||!!e.disabled,visible:kind!=='hidden'&&e.offsetParent!==null,options:kind==='select'?Array.from(e.options).map(o=>o.value):group?[e.value]:[]};
if(group&&out[id]){const prev=out[id];prev.required=prev.required||item.required;prev.visible=prev.visible||item.visible;prev.readonly=prev.readonly&&item.readonly;prev.options.push(...item.options);}else out[id]=item;
}return Object.values(out);})()`
	if err := chromedp.Run(browser, chromex.Evaluate(js, &raw)); err != nil {
		return err
	}
	o := cdcmap.Observation{Version: cdcmap.FromContext(caller).Version(), Page: spec.PageID, Complete: true, After: spec.After, AccountType: cdcmap.AccountTypeFrom(caller), Submitted: cdcmap.SubmittedFrom(caller), From: spec.OpenedFrom}
	if beforeWrite {
		o.ExpectedRequest = spec.Request
	}
	_ = chromedp.Run(browser, chromex.Evaluate(`Array.from(document.querySelectorAll('[onclick]')).map(e=>{const x=e.getAttribute('onclick')||'';const m=x.match(/request\s*:\s*['"]([A-Za-z][A-Za-z0-9_]*)['"]/i)||x.match(/apex\.submit\(\s*['"]([A-Za-z][A-Za-z0-9_]*)['"]/i);return m?m[1]:''}).filter(Boolean)`, &o.Buttons))
	if beforeWrite && !containsStr(o.Buttons, spec.Request) {
		// The request we would send is not on any button's onclick (2026-10-29,
		// 55.1: Next_FATCA missing; two Proceed_mobile*_FATCA buttons). Log the
		// page's buttons as structure only (id, visible, short label, request) and
		// whether the request name appears anywhere in the page, e.g. in a
		// Dynamic Action, so a rename can be told from a button the reader misses.
		lvlog("request %s not on a button on page %s: %s", spec.Request, spec.PageID, pageButtons(browser, spec.Request))
	}
	if u, err := url.Parse(spec.URL); err == nil {
		for key, values := range u.Query() {
			if strings.HasSuffix(key, "_current_step") && len(values) > 0 {
				o.Step = spec.PageID + "." + values[0]
			}
		}
	}
	for _, r := range raw {
		if !strings.HasPrefix(r.ID, "P"+spec.PageID+"_") {
			continue
		}
		r.Options = cdcmap.RealOptions(r.Options)
		if len(r.Options) > 0 {
			sort.Strings(r.Options)
			b, _ := json.Marshal(r.Options)
			h := sha256.Sum256(b)
			r.OptionsDigest = hex.EncodeToString(h[:])
		}
		o.Controls = append(o.Controls, r.ObservedControl)
	}
	if u, err := url.Parse(spec.URL); err == nil && strings.HasPrefix(u.Path, "/cdc/cgp/r/centralized-gateway-portal/") {
		o.Path = u.Path
	}
	if o.Step == "" && spec.ObserveStep != "" {
		o.Step = spec.ObserveStep
	}
	// A sub-step CDC does not draw for this account (read 2026-11-06: 50.4 on a
	// Normal account whose liveness is not done has no items at all) is not a
	// reading of that sub-step: every required item would look removed.
	if !beforeWrite && o.Step != "" && len(o.Controls) == 0 {
		lvlog("CDC page %s shows no items for this account; not recorded", o.Step)
		return nil
	}
	if spec.PageID == "56" {
		o.Documents = observedDocuments(browser)
	}
	o.Details = newControlDetails(browser, cdcmap.FromContext(caller), spec.PageID, o.Controls)
	if err := observer.Observe(caller, o); err != nil {
		return err
	}
	if beforeWrite {
		return observer.BeforeWrite(caller, spec.PageID)
	}
	return nil
}

// ObserveAfter renders spec's page again and observes it as a render after a
// refused press (cgp.pressAgain; owner, 2026-10-30: a tick CDC shows only once
// Proceed is pressed). Nothing is filled or pressed. A new tick on it holds the
// page through the observer, and that hold is returned.
func (s *liveBrowserSession) ObserveAfter(caller context.Context, spec cgp.SubmitSpec) error {
	if cdcmap.ObserverFrom(caller) == nil || spec.SkipNavigate {
		return nil
	}
	ctx, done := s.op(caller, opSubmitTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	if err := s.navigate(ctx, spec.URL); err != nil {
		return err
	}
	spec.After = cdcmap.AfterProceed
	return s.captureCDCPage(caller, ctx, spec, true)
}

// observedDocuments is the hub's document list as the detector compares it: page,
// required and CDC's label, masked. File names and statuses are left out.
func observedDocuments(browser context.Context) []cdcmap.ObservedDocument {
	var html string
	if err := chromedp.Run(browser, chromex.Evaluate(`document.documentElement.outerHTML`, &html)); err != nil {
		return nil
	}
	rows := cgp.ParseDocumentRows(html)
	out := make([]cdcmap.ObservedDocument, 0, len(rows))
	for _, r := range rows {
		out = append(out, cdcmap.ObservedDocument{Page: r.PageID, Required: r.Required, Label: cdcmap.MaskText(r.Label)})
	}
	return out
}

// pageButtons describes a rendered page's buttons as structure only: id, shown
// or hidden, the request in its onclick and, for a button that submits or a
// form button outside the header, a short label with digits masked (the header's
// account menu shows the person's name, so header items carry none);
// then every request name the page's own script submits (onclick or Dynamic
// Action), and how often want appears in the page. Added 2026-10-29 for 55.1,
// where Next_FATCA was on no button; never values or applicant data.
func pageButtons(browser context.Context, want string) string {
	var diag string
	_ = chromedp.Run(browser, chromex.Evaluate(`(function(want){var out=[];document.querySelectorAll('button,a.t-Button,input[type=button],input[type=submit]').forEach(function(b){var oc=b.getAttribute('onclick')||'';var m=oc.match(/request\s*:\s*['"]([A-Za-z0-9_]+)['"]/i)||oc.match(/apex\.submit\(\s*['"]([A-Za-z0-9_]+)['"]/i);if(!m&&!b.id)return;var real=b.tagName==='BUTTON'&&!/^L[0-9]/.test(b.id||'')&&!b.closest('.t-NavigationBar,.t-Header');var t=(m||real)?(b.innerText||b.value||'').replace(/\s+/g,' ').replace(/[0-9]/g,'#').trim().slice(0,30):'';out.push((b.id||'-')+'|'+(b.offsetParent!==null?'shown':'hidden')+'|'+t+'|'+(m?m[1]:''))});var html=document.documentElement.innerHTML;var req={};var re=/(?:request\s*[:=]\s*|apex\.submit\(\s*|"attribute0[0-9]"\s*:\s*)['"]([A-Z][A-Za-z0-9]*_[A-Za-z0-9_]+)['"]/g;var x;while((x=re.exec(html)))req[x[1]]=1;var n=want?html.split(want).length-1:0;return 'buttons='+out.join(' ; ')+' || requests in page: '+Object.keys(req).sort().join(',')+(want?' || '+want+' appears '+n+' time(s)':'')})(`+strconv.Quote(want)+`)`, &diag))
	return diag
}

// newControlDetails reads CDC's label and choices for visible controls the map
// does not know (owner, 2026-10-30: the agent decides whether a new question is
// asked, left empty, or answered the same for everyone). CDC's wording only:
// selected values are never read, and digits and emails are masked.
func newControlDetails(browser context.Context, s *cdcmap.Snapshot, pageID string, controls []cdcmap.ObservedControl) []cdcmap.ControlDetail {
	page, _ := s.Page(pageID)
	known := map[string]bool{}
	for _, f := range page.Fields {
		known[f.Name] = true
		for _, a := range f.Aliases {
			known[a] = true
		}
	}
	var ids []string
	for _, c := range controls {
		if !known[c.ID] && c.Visible && c.Kind != "hidden" && len(ids) < 60 {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	arg, _ := json.Marshal(ids)
	js := `((ids)=>ids.map(id=>{
const els=Array.from(document.querySelectorAll('[id="'+id+'"],[name="'+id+'"]'));
const first=els[0];if(!first)return {id};
const wrap=first.closest('.t-Form-fieldContainer,.apex-item-wrapper,.t-Form-field');
const lab=document.querySelector('label[for="'+first.id+'"]')||(wrap&&wrap.querySelector('label,.t-Form-label'));
let options=[];
if(first.tagName==='SELECT'){options=Array.from(first.options).map(o=>({code:o.value,label:(o.textContent||'').trim()}));}
else if(first.type==='radio'||first.type==='checkbox'){options=els.map(e=>{const l=document.querySelector('label[for="'+e.id+'"]');return {code:e.value,label:l?(l.textContent||'').trim():''};});}
return {id,label:lab?(lab.textContent||'').trim():'',options:options.slice(0,300)};
}))(` + string(arg) + `)`
	var raw []cdcmap.ControlDetail
	if chromedp.Run(browser, chromex.Evaluate(js, &raw)) != nil {
		return nil
	}
	out := make([]cdcmap.ControlDetail, 0, len(raw))
	for _, d := range raw {
		d.Label = cdcmap.MaskText(d.Label)
		kept := d.Options[:0]
		for _, opt := range d.Options {
			opt.Label = cdcmap.MaskText(opt.Label)
			if opt.Code == "" || len(opt.Code) > 64 || strings.ContainsAny(opt.Code, "<>\r\n") {
				continue
			}
			kept = append(kept, opt)
		}
		d.Options = kept
		out = append(out, d)
	}
	return out
}
