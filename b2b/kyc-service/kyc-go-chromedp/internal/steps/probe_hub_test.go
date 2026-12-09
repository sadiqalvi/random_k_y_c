package steps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// The hub probe's page scripts (known-issues #453) run on a hub-like page: two
// buttons with one id, as CDC draws them, the forward one raising an alert.
func TestProbeHubScriptsRun(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	srv := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><button id="Button2" onclick="apex.submit('Save_as_Draft')">Save As Draft</button><button id="Button2" class="t-Button">Submit Asset Class</button>
<script>window.apex={submit:function(){},message:{alert:function(){},confirm:function(){},showErrors:function(){}},da:{gEventList:[{name:'go',triggeringElement:'#Button2',triggeringElementType:'BUTTON',bindEventType:'click',actionList:[{action:'NATIVE_JAVASCRIPT_CODE',javascriptFunction:function(){apex.message.alert('Upload all documents 4210112345678')}}]}]}};
document.querySelectorAll('button')[1].addEventListener('click',function(){apex.message.alert('Upload all documents first')});</script>`)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "probe-hub-test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	var before, pressed, after string
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(srv.URL),
		chromex.Evaluate(fmt.Sprintf(probeHubJS, "Submit Asset Class"), &before),
		chromex.Evaluate(fmt.Sprintf(probeHubPressJS, "Submit Asset Class"), &pressed),
		chromex.Evaluate(probeHubAfterJS, &after)); err != nil {
		t.Fatal(err)
	}
	var b struct {
		Button struct {
			ID     string `json:"id"`
			SameID int    `json:"same_id"`
		} `json:"button"`
		DAs []any `json:"dynamic_actions"`
	}
	if json.Unmarshal([]byte(before), &b) != nil || b.Button.ID != "Button2" || b.Button.SameID != 2 || len(b.DAs) != 1 {
		t.Fatalf("hub read: %s", before)
	}
	if pressed != "clicked" || !strings.Contains(after, "apex.alert: Upload all documents first") {
		t.Fatalf("press %q, after %s", pressed, after)
	}
}
