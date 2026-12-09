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

// Option (a) in Chromium (owner, 2026-12-05): the partner's "Open account" asks nothing; its
// server makes an application without a CNIC and the handoff, and PyPSXKyc.open() shows the
// page at once. The person types the CNIC once, in the frame; the partner's page is told the
// application's id (event "application", no personal data). Then the same for a person the
// partner already had: the event names the earlier application.
func TestUnboundEmbedTypesTheCNICOnceInChromium(t *testing.T) {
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
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	h = New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, kyc.URL).Router()
	ctx := context.Background()

	// What the partner's server does on "Open account": no CNIC, then the handoff.
	openAccount := func(path string) string {
		rec := do(t, h, "POST", "/v1/kyc/applications", `{}`, "good", "s3cret")
		var app map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &app)
		id, _ := app["id"].(string)
		if rec.Code != 201 || app["status"] != unboundStatus {
			t.Fatalf("open account: %d %s", rec.Code, rec.Body)
		}
		rec = do(t, h, "POST", "/v1/kyc/applications/"+id+"/handoff", `{}`, "good", "s3cret")
		var ho map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &ho)
		embed, _ := ho["embed_url"].(string)
		if rec.Code != 201 || embed == "" {
			t.Fatalf("handoff: %d %s", rec.Code, rec.Body)
		}
		pages[path] = `<!doctype html><title>Partner</title><button>Open account</button>
<script src="` + kyc.URL + hostedAssetPrefix + embedLoaderName + `"></script>
<script>window.events=[];PyPSXKyc.open({handoffUrl:'` + embed + `',onEvent:e=>events.push(JSON.stringify(e))});</script>`
		return id
	}

	cctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(cctx, "unbound-embed", 3*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	poll := func(c context.Context, what, expr string) {
		t.Helper()
		for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			var ok bool
			if err := chromedp.Run(c, chromedp.Evaluate(`!!(`+expr+`)`, &ok)); err == nil && ok {
				return
			}
			if time.Now().After(end) {
				var state string
				_ = chromedp.Run(tab.Ctx, chromedp.Evaluate(`JSON.stringify(window.events||null)`, &state))
				t.Fatalf("%s (partner events %s)", what, state)
			}
		}
	}
	// frame is the hosted page's own target (another origin: an out-of-process frame).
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
	typeOnce := func(fctx context.Context, cnic, email string) {
		t.Helper()
		poll(fctx, "the first screen", `!document.getElementById('entry').hidden`)
		js := `(()=>{const set=(id,v)=>{const e=document.getElementById(id);e.value=v;e.dispatchEvent(new Event('input'))};
set('cnic','` + cnic + `');document.getElementById('path').value='new';document.getElementById('path').dispatchEvent(new Event('change'));
set('email','` + email + `');set('mobile','03000000000');set('intakeIssueDate','01012020');set('intakeIBAN','PK36SCBL0000001123456702');
document.getElementById('consent').checked=true;document.getElementById('entry').requestSubmit();return 1})()`
		if err := chromedp.Run(fctx, chromedp.Evaluate(js, nil)); err != nil {
			t.Fatal(err)
		}
	}

	// A new person.
	id := openAccount("/new")
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(partnerOrigin+"/new")); err != nil {
		t.Fatal(err)
	}
	poll(tab.Ctx, "ready", `window.events.includes('{"type":"ready"}')`)
	var partnerCNICBoxes int
	_ = chromedp.Run(tab.Ctx, chromedp.Evaluate(`document.querySelectorAll('input').length`, &partnerCNICBoxes))
	if partnerCNICBoxes != 0 {
		t.Fatalf("the partner's page asked for something: %d inputs", partnerCNICBoxes)
	}
	fctx := frame()
	typeOnce(fctx, "42101-0000007-1", "once@example.test")
	poll(tab.Ctx, "the application event", `window.events.includes('{"type":"application","application_id":"`+id+`"}')`)
	poll(fctx, "the code screen", `!document.getElementById('verification').hidden`)
	if a, err := st.GetApplication(ctx, "t1", id); err != nil || a.CNIC != "4210100000071" {
		t.Fatalf("the application: %+v %v", a, err)
	}
	if mail.code == "" || mail.to != "once@example.test" {
		t.Fatalf("the code was not sent: %+v", mail)
	}
	var events string
	_ = chromedp.Run(tab.Ctx, chromedp.Evaluate(`JSON.stringify(window.events)`, &events))
	if strings.Contains(events, "4210100000071") || strings.Contains(events, "@") {
		t.Fatalf("an event carries personal data: %s", events)
	}

	// A person this partner already has: the event names the earlier application.
	earlier := createApp(t, h, "good") // 42101-0000001-1
	second := openAccount("/again")
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(partnerOrigin+"/again")); err != nil {
		t.Fatal(err)
	}
	poll(tab.Ctx, "ready again", `window.events.includes('{"type":"ready"}')`)
	typeOnce(frame(), "4210100000011", "again@example.test")
	poll(tab.Ctx, "the earlier application", `window.events.includes('{"type":"application","application_id":"`+earlier.ID+`"}')`)
	if rec := do(t, h, "GET", "/v1/kyc/applications/"+second, "", "good", "s3cret"); !strings.Contains(rec.Body.String(), `"resolved_application_id":"`+earlier.ID+`"`) {
		t.Fatalf("polling the id the partner made: %s", rec.Body)
	}
}
