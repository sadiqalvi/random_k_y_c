// Command canary-read performs one login and home read per local test identity.
// It never submits onboarding data, sends OTPs, or invokes a model. Output is
// limited to ordinal, boolean checks and timing; never applicant data or URLs.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"io"
	"log"
	"os"
	"time"
)

type identity struct {
	CNIC     string `json:"cnic"`
	Password string `json:"password"`
}
type result struct {
	Index      int    `json:"index"`
	Login      bool   `json:"login_ok"`
	Home       bool   `json:"home_read_ok"`
	Sections   int    `json:"section_count"`
	Code       string `json:"error_code"`
	DurationMS int64  `json:"duration_ms"`
}

func main() {
	path := flag.String("ids", os.Getenv("TEST_IDS_FILE"), "local test identity JSON file (credentials never printed)")
	flag.Parse()
	log.SetOutput(io.Discard)
	raw, err := os.ReadFile(*path)
	if err != nil {
		fail("test identity file unavailable")
	}
	var fixture struct {
		IDs []identity `json:"test_ids"`
	}
	if json.Unmarshal(raw, &fixture) != nil || len(fixture.IDs) != 2 {
		fail("expected exactly two test identities")
	}
	for _, id := range fixture.IDs {
		if len(cgp.Digits(id.CNIC)) != 13 || id.Password == "" {
			fail("invalid test identity fixture")
		}
	}
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	results := []result{}
	for i, id := range fixture.IDs {
		results = append(results, check(pool, id, i+1))
	}
	json.NewEncoder(os.Stdout).Encode(results)
}
func fail(message string) { os.Stderr.WriteString(message + "\n"); os.Exit(1) }
func check(pool *browser.Pool, id identity, index int) (r result) {
	r.Index = index
	start := time.Now()
	defer func() { r.DurationMS = time.Since(start).Milliseconds() }()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	sess, err := pool.Acquire(ctx, "canary-test", 3*time.Minute)
	if err != nil {
		r.Code = "browser"
		return
	}
	defer sess.Release()
	// One attempt only: a changed login/challenge is evidence to inspect, not a
	// reason to repeatedly authenticate a test account or weaken portal guards.
	login, err := cgp.Login(sess.Ctx, cgp.DefaultEndpoints(), cgp.Digits(id.CNIC), id.Password)
	if err != nil || !login.OK {
		r.Code = "login_unavailable"
		return
	}
	r.Login = true
	home, err := cgp.ReadHomeHTML(sess.Ctx, 20*time.Second)
	if err != nil {
		r.Code = "home_unavailable"
		return
	}
	r.Sections = len(cgp.ParseHubSections(home))
	r.Home = r.Sections > 0
	if !r.Home {
		r.Code = "home_structure_changed"
	}
	return
}
