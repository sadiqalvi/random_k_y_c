package steps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// Known-issues #453 (2026-11-22, 10bcfca1): CDC drew the hub's "Submit Asset Class"
// disabled; each press waited 30 s for an answer and the job tried eight times. A
// press of a disabled button is now a step error at once.
func TestPressingADisabledButtonSaysSo(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	srv := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><button id="Button2">Save As Draft</button><button id="Button2" disabled>Submit Asset Class</button>`)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "disabled-button", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	s := newLiveSession(tab.Ctx, srv.URL)
	started := time.Now()
	_, err = s.Submit(ctx, cgp.SubmitSpec{URL: "/hub", PageID: "56", ClickLabel: cgp.HubForwardLabel, ExpectRedirect: true})
	var se *cgp.StepError
	if !errors.As(err, &se) || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("press of a disabled button: %v, want a step error saying disabled", err)
	}
	// The page-ready wait is 15 s on a page with no APEX; before, the answer wait added 30 s more (47 s here).
	if time.Since(started) > 25*time.Second {
		t.Fatalf("it took %s; want at once (not the 30 s answer wait)", time.Since(started))
	}
}
