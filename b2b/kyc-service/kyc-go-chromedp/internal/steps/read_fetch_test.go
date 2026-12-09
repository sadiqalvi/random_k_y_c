package steps

import (
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
)

func haveChrome() bool {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") != "" {
		return false
	}
	for _, name := range []string{"google-chrome", "chrome", "chromium", "chromium-browser"} {
		if _, err := exec.LookPath(name); err == nil {
			return true
		}
	}
	for _, p := range []string{`C:\Program Files\Google\Chrome\Application\chrome.exe`, `C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// Get reads with an in-page fetch() once the tab is on the portal: the server's
// own HTML comes back, no subresource is loaded, and the tab does not move. On a
// fresh tab, or when a Cloudflare challenge answers, it renders instead.
func TestLiveSession_GetFetchesAndFallsBack(t *testing.T) {
	if !haveChrome() {
		t.Skip("no Chrome installed")
	}
	var pages, statics int32
	srv := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/static/"):
			atomic.AddInt32(&statics, 1)
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`window.apex={item:function(){return{getValue:function(){return ''}}},submit:function(){}};`))
		case r.URL.Path == "/challenge":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body>cf</body></html>`))
		default:
			atomic.AddInt32(&pages, 1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><script src="/static/apex.js"></script></head>
<body><p id="server">` + r.URL.Path + `</p><script>document.body.insertAdjacentHTML('beforeend','<p id=js>built</p>')</script></body></html>`))
		}
	}))
	defer srv.Close()

	pool := browser.NewPool(1, browser.Config{Headless: true, Isolation: browser.IsolationContext})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	sess, err := pool.Acquire(ctx, "cnic", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Release()
	s := newLiveSession(sess.Ctx, srv.URL)

	// Fresh tab (about:blank): cannot fetch same-origin, so it renders.
	html, err := s.Get(ctx, "/home")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `id="js"`) {
		t.Fatalf("first read should be a render (script-built DOM present): %.200s", html)
	}
	staticsAfterRender := atomic.LoadInt32(&statics)
	if staticsAfterRender == 0 {
		t.Fatal("a render should have loaded the page's script")
	}

	// On the portal origin now: the next read is a fetch — raw server HTML, no
	// script executed or even requested, and the tab stays on /home.
	html, err = s.Get(ctx, "/profile-validation")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `<p id="server">/profile-validation</p>`) {
		t.Fatalf("fetch read should return the server's HTML: %.300s", html)
	}
	if strings.Contains(html, `<p id="js">built</p>`) {
		t.Fatal("fetch read must not run page scripts")
	}
	if got := atomic.LoadInt32(&statics); got != staticsAfterRender {
		t.Fatalf("fetch read loaded subresources (%d -> %d)", staticsAfterRender, got)
	}
	var where string
	if err := runEval(sess.Ctx, `location.pathname`, &where); err != nil || where != "/home" {
		t.Fatalf("fetch read moved the tab: %q %v", where, err)
	}

	// A Cloudflare interstitial answers the fetch: fall back to a render.
	if _, err := s.Get(ctx, "/challenge"); err != nil {
		t.Fatal(err)
	}
	if err := runEval(sess.Ctx, `location.pathname`, &where); err != nil || where != "/challenge" {
		t.Fatalf("challenge should have been rendered in the tab, tab is on %q (%v)", where, err)
	}
	if atomic.LoadInt32(&pages) == 0 {
		t.Fatal("no page was served")
	}
}

func runEval(ctx context.Context, expr string, out any) error {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return chromedp.Run(c, chromex.Evaluate(expr, out))
}
