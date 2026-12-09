// Command spike is the SOP-12 §7 make-or-break test, now built on the shared
// internal/browser + internal/cgp packages (Phase G groundwork): login with a
// single network identity, then read the post-login hub sections.
//
// Run it against a TEST application, from an allowed IP, paced conservatively.
// Config comes from env / .env.local (see README):
//
//	CGP_USER   test CNIC        CGP_PASS   test password (never logged)
//	HEADLESS   "false" to watch  CAPTURE_HOME=1  dump + parse the hub
//	CGP_BASE_URL / CGP_INTERMEDIARY_CODE / CGP_UA  optional overrides
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	user := os.Getenv("CGP_USER")
	pass := os.Getenv("CGP_PASS")
	if user == "" || pass == "" {
		log.Fatal("set CGP_USER (CNIC) and CGP_PASS — put them in .env.local (see README)")
	}

	e := cgp.DefaultEndpoints()
	if v := env("CGP_BASE_URL", ""); v != "" {
		e.BaseURL = v
	}
	if v := env("CGP_INTERMEDIARY_CODE", ""); v != "" {
		e.Intermediary = v
	}
	log.Printf("spike start: url=%s user=%s pass=%s", e.LoginURL(), cgp.Digits(user), cgp.RedactValue(pass))

	ctx, cancel, err := browser.Launch(context.Background(), browser.Config{
		Headless:   env("HEADLESS", "true") == "true",
		UserAgent:  env("CGP_UA", ""),
		ChromePath: env("CHROME_PATH", ""),
	})
	if err != nil {
		log.Fatalf("browser launch: %v", err)
	}
	defer cancel()
	ctx, cancelT := context.WithTimeout(ctx, 120*time.Second)
	defer cancelT()

	res, err := cgp.Login(ctx, e, user, pass)
	if err != nil {
		fmt.Printf("SPIKE: FAIL — %v\n", err)
		os.Exit(1)
	}
	log.Printf("token=%d accept_status=%d accept_url=%s final=%s detail=%s",
		res.TokenLen, res.AcceptStatus, res.AcceptURL, res.FinalURL, res.Detail)

	if !res.OK {
		fmt.Println("SPIKE: FAIL — did not reach a content-verified home.")
		fmt.Println("Next: CDP Fetch interception, then in-page fetch(); else playwright-go (SOP-12 fallback).")
		os.Exit(1)
	}

	if os.Getenv("CAPTURE_HOME") == "1" {
		captureHome(ctx)
	}
	fmt.Println("SPIKE: PASS — reached home via single-identity submit (content-verified)")
}

// captureHome waits for the async hub region, writes the DOM to a gitignored file
// for parser dev, and prints ONLY the parsed section labels (no PII).
func captureHome(ctx context.Context) {
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var present bool
		_ = chromedp.Run(ctx, chromex.Evaluate(
			`!!document.querySelector('a[href*="centralized-gateway-portal/profile-validation"], a.a-TreeView-label')`, &present))
		if present {
			break
		}
		time.Sleep(1 * time.Second)
	}
	var html string
	if err := chromedp.Run(ctx, chromedp.OuterHTML("html", &html)); err != nil {
		log.Printf("capture: OuterHTML failed: %v", err)
		return
	}
	_ = os.MkdirAll("tmp", 0o755)
	if err := os.WriteFile("tmp/home_capture.html", []byte(html), 0o600); err != nil {
		log.Printf("capture: write failed: %v", err)
		return
	}
	sections := cgp.ParseHubSections(html)
	log.Printf("capture: wrote tmp/home_capture.html (%d bytes); parsed %d hub section(s):", len(html), len(sections))
	for _, s := range sections {
		log.Printf("  - %-24s route=%-20s step=%s disabled=%v", s.Label, s.Route, s.CurrentStep, s.Disabled)
	}
}
