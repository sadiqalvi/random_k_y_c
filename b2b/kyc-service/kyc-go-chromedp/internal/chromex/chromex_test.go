package chromex_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

// chromex.Evaluate works on a page whose Content-Security-Policy forbids eval.
// (Plain chromedp.Evaluate, which since the upgrade sends
// allowUnsafeEvalBlockedByCSP=false, happened to work too on Chrome 153; the test
// logs it rather than depending on either behaviour.)
func TestEvaluate_WorksUnderStrictCSP(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") != "" {
		t.Skip("KYC_SKIP_CHROME_TESTS set")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "script-src 'self'")
		_, _ = w.Write([]byte(`<html><body><p id=x>hi</p></body></html>`))
	}))
	defer srv.Close()

	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := pool.Acquire(ctx, "csp", time.Minute)
	if err != nil {
		t.Skipf("no usable Chrome: %v", err)
	}
	defer s.Release()
	run := func(a ...chromedp.Action) error {
		c, cancel := context.WithTimeout(s.Ctx, 20*time.Second)
		defer cancel()
		return chromedp.Run(c, a...)
	}
	if err := run(chromedp.Navigate(srv.URL)); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := run(chromex.Evaluate(`document.getElementById('x').textContent`, &got)); err != nil || got != "hi" {
		t.Fatalf("chromex.Evaluate under CSP: %q, %v", got, err)
	}
	var plain string
	if err := run(chromedp.Evaluate(`document.getElementById('x').textContent`, &plain)); err == nil {
		t.Log("note: plain chromedp.Evaluate also worked here; the wrapper is harmless either way")
	}
}
