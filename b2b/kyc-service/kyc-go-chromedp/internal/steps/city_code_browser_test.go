package steps

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// known-issues #556: whichever way CDC writes a city's code today, pyPSX sends that one,
// on the province lookup (with CDC's change action) and on the save (quiet).
func TestCityCodeFollowsCDCsList(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	page := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><select id="P52_CURRENT_MAILING_CITY"></select><select id="P54_ZAKAT_STATUS"><option value="05">x</option></select>
<script>window.apex={item:function(n){var e=document.getElementById(n);return {setValue:function(v){e.value=v},getValue:function(){return e.value}}}};
function list(codes){document.getElementById('P52_CURRENT_MAILING_CITY').innerHTML='<option value=""></option>'+codes.map(function(c){return '<option value="'+c+'">'+(c==='0332'?'KARACHI':'TANDLIANWALA')+'</option>'}).join('')}</script>`))
	})
	srv := testutil.BrowserServer(t, page)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "city", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate(srv.URL)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ list, send, want string }{
		{`['0332','401']`, "401", "401"},
		{`['0332','0401']`, "401", "0401"},
		{`['0332','401']`, "0401", "401"},
		{`['0332','0401','401']`, "0401", "0401"},
		{`['0332','0401']`, "0332", "0332"},
		{`['0332','401','0401']`, "401", "401"},
	} {
		for name, fn := range map[string]string{"change": fillLiveFn, "quiet": fillQuietFn} {
			var got string
			if err := chromedp.Run(tab.Ctx, chromex.Evaluate(`list(`+tc.list+`)`, nil),
				chromex.Evaluate(fillJS(fn, [][2]string{{"P52_CURRENT_MAILING_CITY", tc.send}}), nil),
				chromex.Evaluate(`document.getElementById('P52_CURRENT_MAILING_CITY').value`, &got)); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("%s, list %s: %s sent as %q, want %q", name, tc.list, tc.send, got, tc.want)
			}
		}
	}
	// Only a city's code: another list's value is never rewritten.
	var got string
	if err := chromedp.Run(tab.Ctx, chromex.Evaluate(fillJS(fillLiveFn, [][2]string{{"P54_ZAKAT_STATUS", "5"}}), nil),
		chromex.Evaluate(`document.getElementById('P54_ZAKAT_STATUS').value`, &got)); err != nil {
		t.Fatal(err)
	}
	if got == "05" {
		t.Error("a zakat code was rewritten to match the list")
	}
}
