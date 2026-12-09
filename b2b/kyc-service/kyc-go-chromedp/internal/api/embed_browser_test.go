package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type embedStatus struct {
	http.ResponseWriter
	code int
}

func (s *embedStatus) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }

// The no-redirect mode in Chromium (owner, 2026-12-04, Stage 2): a partner's page on
// another origin loads pypsx-embed.js and PyPSXKyc.open() shows the hosted page in a
// modal. The page opens its link inside the frame (the session by header: a frame
// cannot rely on third-party cookies), tells the partner 'ready' and the step, carries
// no personal data in its events, ignores a message that is not from its own frame, and
// closes. A partner origin that is not registered gets no page in its frame.
func TestEmbedModalInChromium(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	var mu sync.Mutex
	statuses := map[string][]int{}
	var h http.Handler
	kyc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &embedStatus{ResponseWriter: w, code: 200}
		h.ServeHTTP(rec, r)
		mu.Lock()
		statuses[r.Method+" "+r.URL.Path] = append(statuses[r.Method+" "+r.URL.Path], rec.code)
		mu.Unlock()
	}))
	defer kyc.Close()
	pages := map[string]string{}
	partner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, pages[r.URL.Path])
	}))
	defer partner.Close()
	// The partner's page is on localhost, kyc-api on 127.0.0.1: two origins.
	partnerOrigin := strings.Replace(partner.URL, "127.0.0.1", "localhost", 1)
	t.Setenv("KYC_PARTNER_EMBED_ORIGINS", `{"t1":["`+partnerOrigin+`"]}`)

	_, st, v := newRetainingServer(t)
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: &verificationMail{}}
	srv := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, kyc.URL)
	h = srv.Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1"
	ctx := context.Background()
	page := func(handoff string) string {
		return `<!doctype html><title>Partner</title><p>The partner's app</p>
<script src="` + kyc.URL + hostedAssetPrefix + embedLoaderName + `"></script>
<script>window.events=[];window.k=PyPSXKyc.open({handoffUrl:'` + handoff + `',onEvent:e=>events.push(JSON.stringify(e))});</script>`
	}
	token, err := m.Handoff(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	pages["/app"] = page(srv.embedURL("t1", token))
	token2, _ := m.Handoff(ctx, app)
	pages["/stranger"] = page(srv.embedURL("t1", token2))

	cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(cctx, "embed-modal", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	poll := func(what, expr string, wait time.Duration) string {
		t.Helper()
		var out string
		for end := time.Now().Add(wait); ; time.Sleep(200 * time.Millisecond) {
			var ok bool
			if err := chromedp.Run(tab.Ctx, chromedp.Evaluate(`!!(`+expr+`)`, &ok)); err == nil && ok {
				return out
			}
			if time.Now().After(end) {
				var state string
				_ = chromedp.Run(tab.Ctx, chromedp.Evaluate(`JSON.stringify({events:window.events,frames:document.querySelectorAll('iframe').length})`, &state))
				mu.Lock()
				defer mu.Unlock()
				t.Fatalf("%s: %s (requests %v)", what, state, statuses)
			}
		}
	}
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(partnerOrigin+"/app")); err != nil {
		t.Fatal(err)
	}
	poll("the hosted page says ready", `window.events.includes('{"type":"ready"}')`, time.Minute)
	var state string
	if err := chromedp.Run(tab.Ctx, chromedp.Evaluate(`JSON.stringify({events:window.events,src:document.querySelector('iframe').src,sandbox:document.querySelector('iframe').getAttribute('sandbox'),
		dialog:!!document.querySelector('[role=dialog][aria-modal=true]'),overflow:document.documentElement.style.overflow})`, &state)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(state, `parent=`+strings.ReplaceAll(strings.ReplaceAll(partnerOrigin, ":", "%3A"), "/", "%2F")) || !strings.Contains(state, `"dialog":true`) || !strings.Contains(state, `"overflow":"hidden"`) {
		t.Fatalf("the modal: %s", state)
	}
	if strings.Contains(state, app.CNIC) || strings.Contains(state, "@") {
		t.Fatalf("an event carries personal data: %s", state)
	}
	mu.Lock()
	exchanged := statuses["POST /kyc/hosted/exchange"]
	mu.Unlock()
	if len(exchanged) != 1 || exchanged[0] != 200 {
		t.Fatalf("the frame's exchange: %v", exchanged)
	}
	// A message that is not from the frame the loader made is ignored.
	if err := chromedp.Run(tab.Ctx, chromedp.Evaluate(`window.postMessage({source:'pypsx-kyc',type:'close',result:'submitted'},'*');1`, nil)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	poll("a forged close is ignored", `document.querySelectorAll('iframe').length===1&&!window.events.some(e=>e.includes('close'))`, 5*time.Second)
	// The × closes it and gives the page its scroll back.
	if err := chromedp.Run(tab.Ctx, chromedp.Evaluate(`document.querySelector('[aria-label=Close]').click();1`, nil)); err != nil {
		t.Fatal(err)
	}
	poll("closed", `document.querySelectorAll('iframe').length===0&&document.documentElement.style.overflow===''`, 5*time.Second)

	// Not registered: the frame is refused (frame-ancestors 'none'), so no event comes.
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(partner.URL+"/stranger")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second)
	var stranger string
	if err := chromedp.Run(tab.Ctx, chromedp.Evaluate(`JSON.stringify(window.events)`, &stranger)); err != nil {
		t.Fatal(err)
	}
	if stranger != "[]" {
		t.Fatalf("an unregistered origin framed the page: %s", stranger)
	}
	mu.Lock()
	defer mu.Unlock()
	if n := len(statuses["POST /kyc/hosted/exchange"]); n != 1 {
		t.Fatalf("the refused frame still ran the page: %d exchanges", n)
	}
}
