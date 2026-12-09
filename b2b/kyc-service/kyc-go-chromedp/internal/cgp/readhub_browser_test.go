package cgp

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// A home with no CDC profile yet offers the account-type choice and never draws the
// section links: the read ends at once instead of after the whole timeout (owner,
// 2026-12-06: "why was there a 22 second delay"). A home whose links come after the
// shell is still waited for.
func TestReadHomeHTMLEndsOnTheAccountTypeChoice(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	pages := map[string]string{
		"/choice": `<!doctype html><html><body><button onclick="apex.submit({request:'Sahulat'})">Sahulat</button><button onclick="apex.submit({request:'Normal'})">Normal</button></body></html>`,
		"/late":   `<!doctype html><html><body><script>setTimeout(()=>{document.body.innerHTML='<a href="/cdc/cgp/r/centralized-gateway-portal/profile-validation?session=1">Identity Verification</a>'},1500)</script></body></html>`,
	}
	server := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(pages[r.URL.Path]))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	sess, e := pool.Acquire(ctx, "read-home", time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	defer sess.Release()

	if e := chromedp.Run(sess.Ctx, chromedp.Navigate(server.URL+"/choice")); e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	html, e := ReadHomeHTML(sess.Ctx, 20*time.Second)
	if e != nil || len(ReadAccountTypeChoices(html)) != 2 {
		t.Fatalf("choice home: %v %d", e, len(ReadAccountTypeChoices(html)))
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("a home with no profile waited %s for links it never draws", took)
	}

	if e := chromedp.Run(sess.Ctx, chromedp.Navigate(server.URL+"/late")); e != nil {
		t.Fatal(e)
	}
	html, e = ReadHomeHTML(sess.Ctx, 20*time.Second)
	if e != nil || !strings.Contains(html, "profile-validation") {
		t.Fatalf("the links drawn after the shell were not waited for: %v", e)
	}
}
