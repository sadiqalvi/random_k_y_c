package steps

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// hubPage is page 56 as CDC draws it for a profile it asks to correct (read on 7009,
// 2026-12-10): "Submit Update" sends nothing and opens the declaration in an iframe.
type hubPage struct {
	label   string
	accepts atomic.Int32
}

func (h *hubPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	if strings.HasSuffix(r.URL.Path, "wwv_flow.accept") {
		h.accepts.Add(1)
		return
	}
	if strings.Contains(r.URL.Path, "centralized-gateway-portal/info") {
		fmt.Fprint(w, `<!doctype html><input id="pFlowStepId" value="86"><p>CGP Profile Submission</p>`)
		return
	}
	fmt.Fprintf(w, `<!doctype html><input id="pFlowStepId" value="56">
<button type="button" id="Button2">Save As Draft</button>
<button type="button" id="Button2b">%s</button>
<script>window.apex={jQuery:{active:0},item:function(){return {getValue:function(){return ''},setValue:function(){}}},submit:function(){}};
document.getElementById('Button2b').addEventListener('click',function(){var f=document.createElement('iframe');f.src='/cdc/cgp/r/centralized-gateway-portal/info?session=1&dialogCs=x';document.body.appendChild(f)});</script>`, h.label)
}

// OpenHubUpdate presses "Submit Update" and returns the declaration's address; a hub
// without the button gives "" and nothing is pressed (known-issues #531).
func TestOpenHubUpdate(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	for _, c := range []struct {
		label, want string
	}{
		{"Submit Update", "/cdc/cgp/r/centralized-gateway-portal/info?session=1&dialogCs=x"},
		{"Submit Asset Class", ""},
	} {
		page := &hubPage{label: c.label}
		srv := testutil.BrowserServer(t, page)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		pool := browser.NewPool(1, browser.Config{Headless: true})
		tab, err := pool.Acquire(ctx, "hub-update", 2*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		s := newLiveSession(tab.Ctx, srv.URL)
		got, err := s.OpenHubUpdate(ctx, "/cdc/cgp/r/centralized-gateway-portal/investor-documents?session=1")
		if err != nil || got != c.want {
			t.Errorf("hub with %q: %q %v, want %q", c.label, got, err, c.want)
		}
		if n := page.accepts.Load(); n != 0 {
			t.Errorf("hub with %q: %d page submits went out", c.label, n)
		}
		tab.Release()
		pool.Close()
		cancel()
		srv.Close()
	}
}
