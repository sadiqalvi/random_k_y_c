package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Sizes of the embedded page (owner, 2026-12-05): "make it part of the actual application" and
// "can the partner control how big the popup is". PyPSXKyc.mount with height 'auto' (the
// default) grows the frame with the page, so the partner's page scrolls and the frame never
// does; after the partner's page is scrolled, a dialog in the frame opens in the part the
// person can see. PyPSXKyc.open takes the partner's width and height; a size that is not one
// CSS length is refused.
func TestEmbedFrameFollowsThePageInChromium(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	var h http.Handler
	kyc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	defer kyc.Close()
	pages := map[string]string{}
	partner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, pages[r.URL.Path])
	}))
	defer partner.Close()
	partnerOrigin := strings.Replace(partner.URL, "127.0.0.1", "localhost", 1)
	t.Setenv("KYC_PARTNER_EMBED_ORIGINS", `{"t1":["`+partnerOrigin+`"]}`)

	_, st, v := newRetainingServer(t)
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: &verificationMail{}}
	h = New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, kyc.URL).Router()

	embedURL := func() string {
		rec := do(t, h, "POST", "/v1/kyc/applications", `{}`, "good", "s3cret")
		var app map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &app)
		id, _ := app["id"].(string)
		rec = do(t, h, "POST", "/v1/kyc/applications/"+id+"/handoff", `{}`, "good", "s3cret")
		var ho map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &ho)
		u, _ := ho["embed_url"].(string)
		if rec.Code != 201 || u == "" {
			t.Fatalf("handoff: %d %s", rec.Code, rec.Body)
		}
		return u
	}
	loader := `<script src="` + kyc.URL + hostedAssetPrefix + embedLoaderName + `"></script>`
	pages["/inline"] = `<!doctype html><title>Partner</title><body style="margin:0">
<div style="height:300px">The partner's own header</div><div id="kyc"></div><div style="height:200px">footer</div>` + loader + `
<script>window.events=[];PyPSXKyc.mount('#kyc',{handoffUrl:'` + embedURL() + `',onEvent:e=>events.push(e.type)});</script>`
	pages["/popup"] = `<!doctype html><title>Partner</title><body>` + loader + `
<script>window.refused='';try{PyPSXKyc.open({handoffUrl:'` + embedURL() + `',width:'500px;color:red'})}catch(e){refused=e.message}
window.events=[];PyPSXKyc.open({handoffUrl:'` + embedURL() + `',width:'500px',height:300,onEvent:e=>events.push(e.type)});</script>`

	cctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(cctx, "embed-size", 3*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	eval := func(c context.Context, expr string, out any) {
		t.Helper()
		if err := chromedp.Run(c, chromedp.Evaluate(expr, out)); err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
	}
	poll := func(c context.Context, what, expr string) {
		t.Helper()
		for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			var ok bool
			if err := chromedp.Run(c, chromedp.Evaluate(`!!(`+expr+`)`, &ok)); err == nil && ok {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: never true: %s", what, expr)
			}
		}
	}
	frame := func() context.Context {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			infos, err := chromedp.Targets(tab.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, in := range infos {
				if in.Type == "iframe" && strings.Contains(in.URL, "/kyc/hosted/") {
					fctx, _ := chromedp.NewContext(tab.Ctx, chromedp.WithTargetID(target.ID(in.TargetID)))
					return fctx
				}
			}
		}
		t.Fatal("no hosted frame")
		return nil
	}

	// Inline: the frame is as tall as the page in it, and the page in it does not scroll.
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(partnerOrigin+"/inline")); err != nil {
		t.Fatal(err)
	}
	poll(tab.Ctx, "ready", `window.events.includes('ready')`)
	fctx := frame()
	poll(fctx, "the first screen", `!document.getElementById('entry').hidden`)
	poll(tab.Ctx, "the frame grew past its least height", `document.querySelector('#kyc iframe').getBoundingClientRect().height > 600`)
	var inner struct{ Scroll, View float64 }
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		eval(fctx, `({Scroll:document.documentElement.scrollHeight,View:innerHeight})`, &inner)
		if inner.Scroll <= inner.View+2 || time.Now().After(end) {
			break
		}
	}
	if inner.Scroll > inner.View+2 {
		t.Fatalf("the page scrolls inside the frame: %v of %v", inner.Scroll, inner.View)
	}
	var partnerScrolls bool
	eval(tab.Ctx, `document.documentElement.scrollHeight > innerHeight`, &partnerScrolls)
	if !partnerScrolls {
		t.Fatal("the partner's page should be the one that scrolls")
	}

	// The work screen, as long as a real form; scrolled down the partner's page, a dialog in the
	// frame opens where the person looks (centred in the frame, it would be far above).
	eval(fctx, `document.getElementById('work').hidden = false, document.querySelector('main').appendChild(document.createElement('div')).style.setProperty('height', '3000px'), 1`, nil)
	poll(tab.Ctx, "the frame followed the longer page", `document.querySelector('#kyc iframe').getBoundingClientRect().height > 3500`)
	eval(tab.Ctx, `window.scrollTo(0, 3000), 1`, nil)
	poll(fctx, "the loader said what is seen", `document.documentElement.classList.contains('embed-sized') && parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--embed-view-top')) > 2500`)
	var seenTop float64
	eval(tab.Ctx, `-document.querySelector('#kyc iframe').getBoundingClientRect().top`, &seenTop)
	eval(fctx, `document.getElementById('typeConfirm').showModal(), 1`, nil)
	var dialogTop float64
	poll(fctx, "the dialog laid out", `document.getElementById("typeConfirm").getBoundingClientRect().height > 0`)
	eval(fctx, `document.getElementById("typeConfirm").getBoundingClientRect().top`, &dialogTop)
	var partnerView float64
	eval(tab.Ctx, `innerHeight`, &partnerView)
	if dialogTop < seenTop || dialogTop > seenTop+partnerView-40 {
		t.Fatalf("the dialog opened at %v in the frame; the person sees %v to %v", dialogTop, seenTop, seenTop+partnerView)
	}
	eval(fctx, `document.getElementById('typeConfirm').close(), 1`, nil)

	// Owner, 2026-12-06: the page inside never stays scrolled (a screen showed from its middle),
	// and a new form page (toTop, the frame's Next) brings the frame's top into view below the
	// partner's fixed header (scroll-margin-top).
	var tall string
	eval(tab.Ctx, `(f => { const h = f.style.height; f.style.height = '400px'; return h })(document.querySelector('#kyc iframe'))`, &tall)
	poll(fctx, "the frame shorter than its page", `document.documentElement.scrollHeight > innerHeight + 100`)
	eval(fctx, `window.scrollTo(0, 400), 1`, nil)
	poll(fctx, "the page inside back at its top", `window.scrollY === 0`)
	eval(tab.Ctx, `document.querySelector('#kyc iframe').style.height = '`+tall+`', 1`, nil)
	eval(tab.Ctx, `document.querySelector('#kyc iframe').style.scrollMarginTop = '60px', window.scrollTo(0, 2000), 1`, nil)
	eval(fctx, `toTop(), 1`, nil)
	poll(tab.Ctx, "a new page's top in view", `Math.abs(document.querySelector('#kyc iframe').getBoundingClientRect().top - 60) < 3`)

	// Popup: the partner's width and height; a size that is not one CSS length is refused.
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(partnerOrigin+"/popup")); err != nil {
		t.Fatal(err)
	}
	poll(tab.Ctx, "the popup's frame", `document.querySelector('[role=dialog] iframe')`)
	var refused string
	eval(tab.Ctx, `window.refused`, &refused)
	if !strings.Contains(refused, "width must be") {
		t.Fatalf("an unsafe width was taken: %q", refused)
	}
	var box struct{ W, H float64 }
	eval(tab.Ctx, `(()=>{const r=document.querySelector('[role=dialog] iframe').parentNode.getBoundingClientRect();return {W:r.width,H:r.height}})()`, &box)
	if box.W != 500 || box.H != 300 {
		t.Fatalf("the popup is %vx%v, the partner asked 500x300", box.W, box.H)
	}
}
