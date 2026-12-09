package steps

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// Known-issues #519 in a real Chrome, on a page built as CDC's 54.4 is: the religion reaches
// the affidavit by the link's click only, and opening it by its address leaves it blank.
func TestOpenAffidavitInChrome(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	var srv *httptest.Server
	kept := newAffidavitServer()
	srv = testutil.BrowserServer(t, kept)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "affidavit", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	s := newLiveSession(tab.Ctx, srv.URL)
	if err := s.navigate(tab.Ctx, "/54"); err != nil {
		t.Fatal(err)
	}
	// Typed, not clicked: nothing reaches CDC (the fault).
	_ = chromedp.Run(tab.Ctx, chromex.Evaluate(fillJS(fillLiveFn, [][2]string{{"P54_ZAKAT_RELIGION", "Christianity"}}), nil))
	if html, err := s.Get(ctx, "/affidavit-solemn-affirmation-form?cs=x"); err != nil || cgp.AffidavitShows(html, "Christianity") {
		t.Fatalf("the affidavit shows a religion nobody sent: %v", err)
	}
	u, html, err := s.OpenAffidavit(ctx, "/54", "Christianity")
	if err != nil || !strings.Contains(u, cgp.AffidavitSlug) || !cgp.AffidavitShows(html, "Christianity") {
		t.Fatalf("opened %q, shows %v, err %v", u, cgp.AffidavitShows(html, "Christianity"), err)
	}
	if n := kept.accepts.Load(); n != 0 {
		t.Fatalf("%d page submits went out", n)
	}
	// CDC draws another link: nothing is clicked.
	if _, _, err := s.OpenAffidavit(ctx, "/54-other", "Christianity"); err == nil {
		t.Fatal("an unknown link was taken")
	}
	// The read-only walk never clicks it.
	if err := s.enableReadOnly(tab.Ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.OpenAffidavit(ctx, "/54", "Christianity"); err == nil {
		t.Fatal("a read-only tab clicked the link")
	}
}
