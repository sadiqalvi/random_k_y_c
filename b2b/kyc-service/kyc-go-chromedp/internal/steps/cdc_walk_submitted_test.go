package steps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// The walk marks every reading with what home said of the account: its type and
// whether an application is submitted (owner, 2026-11-24; known-issues #465).
func TestWalkReadingsSayWhetherTheAccountIsSubmitted(t *testing.T) {
	ctx := context.Background()
	for _, res := range []walkResult{{AccountType: "ASN"}, {AccountType: "ASN", SubmittedBefore: true}, {AccountType: "NOR", SubmittedBefore: true}} {
		got := walkPageContext(ctx, res)
		if cdcmap.SubmittedFrom(got) != res.SubmittedBefore || cdcmap.AccountTypeFrom(got) != res.AccountType {
			t.Fatalf("%+v: submitted %v, type %q", res, cdcmap.SubmittedFrom(got), cdcmap.AccountTypeFrom(got))
		}
	}
	if cdcmap.SubmittedFrom(ctx) {
		t.Fatal("a live job's reading is not marked submitted unless something says so")
	}
	if !haveChrome() {
		t.Skip("Chrome unavailable")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><input id="P52_FULL_NAME"></body></html>`))
	}))
	defer srv.Close()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	tab, err := pool.Acquire(ctx, "cdc-submitted", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s := newLiveSession(tab.Ctx, srv.URL)
	if _, err = s.Get(ctx, "/personal-info"); err != nil {
		t.Fatal(err)
	}
	for _, submitted := range []bool{false, true} {
		o := &fixtureCDCObserver{}
		if err := s.captureCDCPage(cdcmap.WithObserver(walkPageContext(ctx, walkResult{AccountType: "ASN", SubmittedBefore: submitted}), o), tab.Ctx, cgp.SubmitSpec{PageID: "52"}, false); err != nil {
			t.Fatal(err)
		}
		if len(o.evidence) != 1 || o.evidence[0].Submitted != submitted {
			t.Fatalf("submitted %v: %+v", submitted, o.evidence)
		}
	}
}
