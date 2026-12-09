package steps

import (
	"context"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestConsentReaderRendersTargetAndExcludesInputSecrets(t *testing.T) {
	if !haveChrome() {
		t.Skip("Chrome disabled")
	}
	server := testutil.BrowserServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><html><body><p>Reviewed CDC terms for ` + r.URL.Path + `.</p><input id="P86_ACCEPTANCE" value="input-secret"><textarea>textarea-secret</textarea><script>window.apex={item:function(){return{}},submit:function(){}};var hiddenSecret='script-secret';</script></body></html>`))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	b, e := pool.Acquire(ctx, "consent-test", time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Release()
	s := newLiveSession(b.Ctx, server.URL)
	if e = chromedp.Run(b.Ctx, chromedp.Navigate(server.URL+"/old")); e != nil {
		t.Fatal(e)
	}
	text, e := s.ReadConsentText(ctx, "/actual", "P86_")
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(text, "/actual") || strings.Contains(text, "secret") {
		t.Fatal("read wrong page or exposed an input value")
	}
	text, e = s.ReadConsentText(ctx, "", "P66_")
	if e != nil || text != "" {
		t.Fatal("wrong page prefix accepted")
	}
}
