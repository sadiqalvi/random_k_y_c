package api

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/branding"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// PR 2 (owner, 2026-12-08): the light palette asked for, as allowlisted tokens only.
const specTheme = `{"preset":"light","font":"inter","page_background":"#f9fafb","card_surface":"#ffffff","card_border":"#e5e7eb",` +
	`"card_frame":"line","card_radius":16,"button_fill":"#facc15","button_hover":"#fde047","button_text":"#111827","button_weight":600,` +
	`"secondary_fill":"#ffffff","secondary_border":"#d1d5db","secondary_text":"#1f2937","text_color":"#111827","muted_text":"#6b7280",` +
	`"input_surface":"#ffffff","input_border":"#d1d5db","input_focus":"#facc15","input_placeholder":"#9ca3af","input_radius":8,` +
	`"error_text":"#991b1b","error_background":"#fef2f2","error_border":"#fecaca","selected_border":"#facc15","selected_background":"#fefce8"}`

func chromeTab(t *testing.T, name string) (context.Context, func()) {
	t.Helper()
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	pool := browser.NewPool(1, browser.Config{Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	tab, e := pool.Acquire(ctx, name, 2*time.Minute)
	if e != nil {
		cancel()
		pool.Close()
		t.Fatal(e)
	}
	return tab.Ctx, func() { tab.Release(); cancel(); pool.Close() }
}

// The themed page: every PR 2 token reaches the page through theme.css; the chosen account
// type is marked by a class (it fell back to the unchosen look where CSS :has() is missing)
// and takes the partner's selected colours; no field is type=number.
func TestThemedTokensAndChosenOptionInBrowser(t *testing.T) {
	branding.InstalledFonts["inter-latin-var.woff2"] = true
	_, h, _ := studioServer(t)
	tid := publish(t, h, "P1", specTheme)
	server := testutil.BrowserServer(t, h)
	defer server.Close()
	tab, done := chromeTab(t, "pr2-theme")
	defer done()
	if e := chromedp.Run(tab, chromedp.EmulateViewport(1280, 900), chromedp.Navigate(server.URL+"/kyc/hosted/?t="+tid)); e != nil {
		t.Fatal(e)
	}
	pctx, stop := context.WithTimeout(tab, 20*time.Second)
	defer stop()
	if e := chromedp.Run(pctx, chromedp.Poll(`typeof $==='function'&&getComputedStyle(document.body).backgroundColor==='rgb(249, 250, 251)'`, nil)); e != nil {
		t.Fatalf("the theme did not reach the page: %v", e)
	}
	// The first card is in the page; open it without a link to read its look.
	var got string
	expr := `(()=>{$('entry').hidden=false;$('typeChoice').hidden=false;const cs=(e,p)=>getComputedStyle(e)[p];const out={};` +
		`const cards=[...document.querySelectorAll('.choice')];const card=(v)=>cards.find(l=>l.querySelector('input').value===v);` +
		`out.start=cards.map(l=>l.classList.contains('on')).join(',');` +
		`card('NOR').querySelector('input').click();` +
		`out.nor=cards.map(l=>l.classList.contains('on')).join(',')+'|'+cs(card('NOR'),'borderTopColor')+'|'+cs(card('NOR'),'backgroundColor')+'|'+cs(card('ASN'),'backgroundColor');` +
		`card('ASN').querySelector('input').click();out.asn=cards.map(l=>l.classList.contains('on')).join(',');` +
		`const m=$('message');m.className='error';m.textContent='One answer is missing.';` +
		`out.err=[cs(m,'color'),cs(m,'backgroundColor'),cs(m,'borderTopColor'),cs(m,'borderTopWidth'),cs(m,'paddingTop')].join('|');` +
		`const b2=document.querySelector('button[type=button]');out.btn2=[cs(b2,'backgroundColor'),cs(b2,'borderTopColor'),cs(b2,'color')].join('|');` +
		`const b1=document.querySelector('#entry button:not([type=button])');out.btn1=[cs(b1,'backgroundColor'),cs(b1,'color'),cs(b1,'fontWeight')].join('|');` +
		// Chrome does not compute ::placeholder styles: the token's value, and the rule that uses it.
		`const i=$('email');const ph=[...document.styleSheets].flatMap(s=>{try{return [...s.cssRules]}catch(e){return []}}).find(r=>r.selectorText==='input::placeholder');` +
		`out.input=[cs(i,'borderTopLeftRadius'),cs(i,'borderTopColor'),getComputedStyle(document.documentElement).getPropertyValue('--input-placeholder').trim(),ph?ph.style.color:'no rule'].join('|');` +
		`out.font=cs(document.body,'fontFamily');out.numbers=document.querySelectorAll('input[type=number]').length;` +
		`return JSON.stringify(out)})()`
	if e := chromedp.Run(tab, chromedp.Evaluate(expr, &got)); e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{
		`"start":"true,false"`, // Sahulat is chosen by default
		`"nor":"false,true|rgb(250, 204, 21)|rgb(254, 252, 232)|rgba(0, 0, 0, 0)"`, // the other card stays unchosen
		`"asn":"true,false"`,
		`"err":"rgb(153, 27, 27)|rgb(254, 242, 242)|rgb(254, 202, 202)|1px|10px"`,
		`"btn2":"rgb(255, 255, 255)|rgb(209, 213, 219)|rgb(31, 41, 55)"`,
		`"btn1":"rgb(250, 204, 21)|rgb(17, 24, 39)|600"`,
		`"input":"8px|rgb(209, 213, 219)|#9ca3af|var(--input-placeholder, var(--text-3))"`,
		`"numbers":0`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("themed page lacks %s\n%s", want, got)
		}
	}
	if !strings.Contains(got, `"font":"Inter`) {
		t.Errorf("the font: %s", got)
	}
}

// The code boxes in the Verify panel: one title for the account step (the drawer repeated it
// above the step's own heading), and six boxes in one row on a 320 px phone.
func TestCodeBoxesAndVerifyPanelInBrowser(t *testing.T) {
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
	ctx := context.Background()
	hand, e := m.Handoff(ctx, app)
	if e != nil {
		t.Fatal(e)
	}
	tab, done := chromeTab(t, "pr2-codes")
	defer done()
	poll := func(what, expr string) {
		t.Helper()
		pctx, stop := context.WithTimeout(tab, 30*time.Second)
		defer stop()
		if e := chromedp.Run(pctx, chromedp.Poll(expr, nil)); e != nil {
			t.Fatalf("%s: %v", what, e)
		}
	}
	eval := func(expr string, out any) {
		t.Helper()
		if e := chromedp.Run(tab, chromedp.Evaluate(expr, out)); e != nil {
			t.Fatalf("%s: %v", expr, e)
		}
	}
	if e := chromedp.Run(tab, chromedp.EmulateViewport(320, 720), chromedp.Navigate(server.URL+"/kyc/hosted/#"+hand)); e != nil {
		t.Fatal(e)
	}
	poll("the first card", `typeof call==='function'&&!location.hash&&!$('entry').hidden`)
	eval(`(()=>{$('cnic').value='`+app.CNIC+`';$('path').value='new';$('email').value='owner@example.test';$('mobile').value='03000000000';$('intakeIssueDate').value='01/01/2015';$('intakeIBAN').value='PK36SCBL0000001123456702';$('consent').checked=true;$('entry').requestSubmit();return 1})()`, nil)
	poll("the code card", `!busy&&!$('verification').hidden`)
	var row string
	box := `(sel)=>{const w=document.querySelector(sel);const r=w.getBoundingClientRect();const b=[...w.querySelectorAll('input')].map(i=>i.getBoundingClientRect());` +
		`return b.length+' '+(b.every(x=>Math.round(x.top)===Math.round(b[0].top))?'one-row':'wrapped')+' '+(b[b.length-1].right<=document.documentElement.clientWidth?'fits':'overflows')+' '+Math.round(Math.min(...b.map(x=>x.width)))}`
	eval(`(`+box+`)('#verification .otp')`, &row)
	if !strings.HasPrefix(row, "6 one-row fits") {
		t.Fatalf("the email code boxes at 320 px: %s", row)
	}
	eval(`(()=>{$('code').value='`+mail.code+`';$('verification').requestSubmit();return 1})()`, nil)
	poll("the work screen", `!busy&&!$('work').hidden`)
	finishFixtureWarm(t, st, app)
	_ = st.UpdateProgress(ctx, app.Tenant, app.ID, "signup:awaiting_otp")
	eval(`(()=>{if(!$('verifyPanel').open)$('verifyPanel').showModal();return 1})()`, nil)
	poll("CDC's code boxes", `[...$('codes').querySelectorAll('.otp input')].some(i=>i.offsetParent!==null)`)
	var titles string
	eval(`(()=>{const t=$('accountTitle').textContent;const dup=[...$('drawer').querySelectorAll('p')].filter(p=>p.offsetParent!==null&&p.textContent===t).length;return t+'|'+dup})()`, &titles)
	if !strings.HasSuffix(titles, "|0") {
		t.Fatalf("the account step's title is shown twice: %s", titles)
	}
	eval(`(`+box+`)('#codes .otp')`, &row)
	if !strings.HasPrefix(row, "6 one-row fits") {
		t.Fatalf("CDC's code boxes at 320 px: %s", row)
	}
	var numbers int
	eval(`document.querySelectorAll('input[type=number]').length`, &numbers)
	if numbers != 0 {
		t.Fatalf("%d number inputs on the hosted page", numbers)
	}
}

// No number input anywhere on the hosted page or the Branding Studio's preview, and digit
// fields keep a digit keypad (PR 2: a wheel or an arrow key changed a type=number value).
func TestNoNumberInputsInHostedFiles(t *testing.T) {
	num := regexp.MustCompile(`type=["']?number|\.type\s*=\s*['"]number`)
	for _, f := range []string{"hosted.html", "hosted/hosted.js", "hosted/preview.html", "hosted/preview.js", "hosted/pypsx-embed.js"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if num.Match(b) {
			t.Errorf("%s has a number input", f)
		}
	}
	js, _ := os.ReadFile(filepath.Join("hosted", "hosted.js"))
	for _, key := range []string{"nominee.answers.ContactNo", "fatca.answers.USATelephone"} {
		if !strings.Contains(string(js), "'"+key+"'") {
			t.Errorf("%s lost its phone keypad", key)
		}
	}
}

// The token lists agree: every colour the server accepts (branding.Theme) is applied by the
// Branding Studio's preview and offered by the dashboard's editor.
func TestThemeTokensSameEverywhere(t *testing.T) {
	names := map[string]bool{}
	for _, f := range []string{"page_background", "card_surface", "card_border", "text_color", "muted_text", "button_fill", "button_text",
		"button_hover", "input_surface", "input_border", "input_focus", "error_accent", "success_accent", "secondary_fill", "secondary_border",
		"secondary_text", "input_placeholder", "error_text", "error_background", "error_border", "selected_border", "selected_background",
		"secondary_hover"} {
		names[f] = true
		if _, err := branding.Decode([]byte(`{"` + f + `":"#000000"}`)); err != nil {
			t.Errorf("the server refuses %s: %v", f, err)
		}
	}
	preview, _ := os.ReadFile(filepath.Join("hosted", "preview.js"))
	dash, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "broker-api", "internal", "webui", "assets", "dashboard.html"))
	if err != nil {
		t.Skip("the Broker API's dashboard is not in this checkout")
	}
	for f := range names {
		if !strings.Contains(string(preview), "    "+f+": ['--") {
			t.Errorf("preview.js does not apply %s", f)
		}
		if !strings.Contains(string(dash), "['"+f+"','") {
			t.Errorf("the dashboard's editor does not offer %s", f)
		}
	}
	for _, f := range []string{"button_weight", "input_radius"} {
		if !strings.Contains(string(preview), "theme."+f) || !strings.Contains(string(dash), "'"+f+"'") {
			t.Errorf("%s is not in the preview or the editor", f)
		}
	}
}

// Owner, 2026-12-09: a light theme seen on a device in dark mode. The chosen card (no fill of
// its own) and a second button under the mouse were pyPSX's near-black grey behind the
// theme's dark text. Now the greys come from the theme, and the hover has its own colour.
func TestLightThemeOnADarkDeviceInBrowser(t *testing.T) {
	branding.InstalledFonts["inter-latin-var.woff2"] = true
	_, h, _ := studioServer(t)
	theme := strings.Replace(specTheme, `,"selected_background":"#fefce8"}`, `,"secondary_hover":"#fde047"}`, 1)
	if theme == specTheme {
		t.Fatal("the theme was not changed")
	}
	tid := publish(t, h, "P1", theme)
	server := testutil.BrowserServer(t, h)
	defer server.Close()
	tab, done := chromeTab(t, "pr2-dark-device")
	defer done()
	dark := emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "dark"}})
	if e := chromedp.Run(tab, dark, chromedp.EmulateViewport(1280, 900), chromedp.Navigate(server.URL+"/kyc/hosted/?t="+tid)); e != nil {
		t.Fatal(e)
	}
	pctx, stop := context.WithTimeout(tab, 20*time.Second)
	defer stop()
	if e := chromedp.Run(pctx, chromedp.Poll(`typeof $==='function'&&matchMedia('(prefers-color-scheme: dark)').matches&&getComputedStyle(document.body).backgroundColor==='rgb(249, 250, 251)'`, nil)); e != nil {
		t.Fatalf("the themed page on a dark device: %v", e)
	}
	var got string
	if e := chromedp.Run(tab, chromedp.Evaluate(`(()=>{$('entry').hidden=false;$('typeChoice').hidden=false;`+
		`const b=document.createElement('button');b.type='button';b.id='zzBack';b.textContent='Back';$('entry').append(b);`+
		`const cards=[...document.querySelectorAll('.choice')];const card=(v)=>cards.find(l=>l.querySelector('input').value===v);`+
		`card('NOR').querySelector('input').click();const cs=(e,p)=>getComputedStyle(e)[p];`+
		`return [getComputedStyle(document.documentElement).getPropertyValue('--inset').trim(),cs(card('NOR'),'backgroundColor'),cs(card('ASN'),'borderTopColor'),cs(b,'backgroundColor')].join('|')})()`, &got)); e != nil {
		t.Fatal(e)
	}
	// The theme's greys on a dark device: the chosen card's fill and the other card's border.
	if want := "#f1f1f2|rgb(241, 241, 242)|rgb(212, 213, 216)|rgb(255, 255, 255)"; got != want {
		t.Fatalf("on a dark device: %s, want %s", got, want)
	}
	// A real mouse over the second button.
	var box []float64
	if e := chromedp.Run(tab, chromedp.Evaluate(`(()=>{$('zzBack').scrollIntoView({block:'center'});const r=$('zzBack').getBoundingClientRect();return [r.left+r.width/2,r.top+r.height/2]})()`, &box)); e != nil || len(box) != 2 {
		t.Fatalf("the button's place: %v %v", box, e)
	}
	var hover string
	if e := chromedp.Run(tab, input.DispatchMouseEvent(input.MouseMoved, box[0], box[1]), chromedp.Sleep(200*time.Millisecond),
		chromedp.Evaluate(`getComputedStyle($('zzBack')).backgroundColor+'|'+getComputedStyle($('zzBack')).color`, &hover)); e != nil {
		t.Fatal(e)
	}
	if hover != "rgb(253, 224, 71)|rgb(31, 41, 55)" {
		t.Fatalf("the second button under the mouse: %s", hover)
	}
}
