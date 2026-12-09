package api

import (
	"context"
	"encoding/json"
	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/testutil"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJourneyChangesReachActualUserScreens(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	st := store.NewMemory()
	api := New(st, stubAuth{}).Router()
	app := createApp(t, api, "good")
	fields := []cgp.PageSchemaItem{{ID: "P52_NEW_QUESTION", Kind: "text", Label: "Additional source question", Visible: true, Required: true}, {ID: "P52_OPTIONAL", Kind: "text", Label: "Optional blank note", Visible: true}}
	observeFields(t, api, st, app, fields)
	dir := filepath.Clean("../../../demo-kyc")
	html, err := os.ReadFile(filepath.Join(dir, "onboarding.html"))
	if err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(map[string]any{"applicationID": app.ID, "headers": map[string]string{"PYPSX-ORG-API-KEY-ID": "good", "PYPSX-ORG-API-SECRET-KEY": "s3cret"}})
	html = []byte(strings.Replace(string(html), "<head>", "<head><script>window.kycJourneyConfig="+string(config)+";</script>", 1))
	mux := http.NewServeMux()
	mux.Handle("/v1/", api)
	mux.HandleFunc("/onboarding.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write(html)
	})
	mux.Handle("/", http.FileServer(http.Dir(dir)))
	server := testutil.BrowserServer(t, mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	session, e := pool.Acquire(ctx, "journey-ui-test", time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	defer session.Release()
	var text string
	if e = chromedp.Run(session.Ctx, chromedp.Navigate(server.URL+"/onboarding.html"), chromedp.WaitVisible(`[data-requirement-id="P52_NEW_QUESTION"]`), chromedp.Text("body", &text)); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(text, "Additional source question") || !strings.Contains(text, "Information needed") {
		t.Fatal("new question missing from end-user screen")
	}
	if !strings.Contains(text, "Optional blank note") {
		t.Fatal("optional empty field disappeared")
	}
	// Deliberately remove a question and make another required but locked/empty.
	fields = []cgp.PageSchemaItem{{ID: "P52_OPTIONAL", Kind: "text", Label: "Now locked required note", Visible: true, Required: true, Readonly: true}}
	observeFields(t, api, st, app, fields)
	if e = chromedp.Run(session.Ctx, chromedp.Click(".integration summary"), chromedp.WaitVisible("#resume"), chromedp.Poll(`!document.querySelector("#resume").disabled`, nil), chromedp.Click("#resume", chromedp.ByID), chromedp.WaitVisible(`[data-requirement-id="P52_OPTIONAL"]`), chromedp.WaitNotPresent(`[data-requirement-id="P52_NEW_QUESTION"]`), chromedp.Text("body", &text)); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(text, "Additional source question") || !strings.Contains(text, "Now locked required note") || !strings.Contains(text, "Support review needed") {
		t.Fatal("changed/removed requirements not reflected in user screen:", text)
	}
	if out := os.Getenv("KYC_JOURNEY_SCREENSHOT_DIR"); out != "" {
		for _, screen := range []string{"new", "existing"} {
			var png []byte
			if e = chromedp.Run(session.Ctx, chromedp.Click("#choose-"+screen, chromedp.ByID), chromedp.FullScreenshot(&png, 90)); e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(filepath.Join(out, "kyc-"+screen+".png"), png, 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
}
