package steps

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
)

// provincePage is 52.2 as far as the province goes: a city whose change asks the
// server for the province and writes it into the hidden code item, after delay
// (CDC's round trip). stale is what the code item holds when the page is drawn.
type provincePage struct {
	delay time.Duration
	stale string
}

func (p provincePage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	if strings.HasSuffix(r.URL.Path, "wwv_flow.ajax") {
		time.Sleep(p.delay)
		_, _ = w.Write([]byte("02"))
		return
	}
	fmt.Fprintf(w, `<!doctype html><input id="pFlowStepId" value="52">
<select id="P52_CURRENT_MAILING_CITY" name="P52_CURRENT_MAILING_CITY"><option value=""></option><option value="0332">KARACHI</option></select>
<input type="hidden" id="P52_CURRENT_MAILING_PROVINCE_CODE" name="P52_CURRENT_MAILING_PROVINCE_CODE" value="%s">
<script>window.apex={jQuery:{active:0},item:function(n){var e=document.getElementById(n);if(!e)throw new Error('no item');return {setValue:function(v){e.value=v},getValue:function(){return e.value}}},submit:function(){}};
document.getElementById('P52_CURRENT_MAILING_CITY').addEventListener('change',function(ev){apex.jQuery.active++;fetch('/wwv_flow.ajax',{method:'POST',body:'city='+ev.target.value}).then(function(r){return r.text()}).then(function(t){document.getElementById('P52_CURRENT_MAILING_PROVINCE_CODE').value=t;apex.jQuery.active--})});</script>`, p.stale)
}

// 2026-12-09, application b4931fa1: the province was read 900 ms after the city
// while CDC took longer, came back empty, and CDC refused 52.2. DeriveValues now
// waits for the answer, and never reads the value the page was drawn with.
func TestDeriveValuesWaitsForCDCsProvince(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	for _, tc := range []struct {
		name string
		page provincePage
	}{
		{"slower than the old 900 ms", provincePage{delay: 1500 * time.Millisecond}},
		{"a saved province is not echoed", provincePage{delay: 1200 * time.Millisecond, stale: "07"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := testutil.BrowserServer(t, tc.page)
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			pool := browser.NewPool(1, browser.Config{Headless: true})
			defer pool.Close()
			tab, err := pool.Acquire(ctx, "province", 2*time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			defer tab.Release()
			s := newLiveSession(tab.Ctx, srv.URL)
			got, err := s.DeriveValues(ctx, "/52", map[string]string{"P52_CURRENT_MAILING_CITY": "0332"}, []string{"P52_CURRENT_MAILING_PROVINCE_CODE"})
			if err != nil || got["P52_CURRENT_MAILING_PROVINCE_CODE"] != "02" {
				t.Fatalf("province %q, err %v; want CDC's 02", got["P52_CURRENT_MAILING_PROVINCE_CODE"], err)
			}
		})
	}
}

// A city CDC never answers for: the wait is bounded and nothing is made up.
func TestDeriveValuesIsBounded(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	srv := testutil.BrowserServer(t, provincePage{delay: 5 * time.Second})
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(ctx, "province", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	was := deriveWait
	deriveWait = time.Second
	defer func() { deriveWait = was }()
	s := newLiveSession(tab.Ctx, srv.URL)
	start := time.Now()
	got, err := s.DeriveValues(ctx, "/52", map[string]string{"P52_CURRENT_MAILING_CITY": "0332"}, []string{"P52_CURRENT_MAILING_PROVINCE_CODE"})
	if err != nil || got["P52_CURRENT_MAILING_PROVINCE_CODE"] != "" || time.Since(start) > 4*time.Second {
		t.Fatalf("province %q after %v, err %v; want nothing, soon", got["P52_CURRENT_MAILING_PROVINCE_CODE"], time.Since(start), err)
	}
}
