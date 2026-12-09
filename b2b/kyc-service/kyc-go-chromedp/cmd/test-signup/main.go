package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func main() {
	cnic := env("TEST_CNIC", env("CGP_USER", "4210100000011"))
	email := env("TEST_EMAIL", env("CGP_EMAIL", "applicant@example.com"))
	mobile := env("TEST_MOBILE", env("CGP_MOBILE", "03001234567"))
	pass := env("TEST_PASSWORD", env("CGP_PASS", "TestPass@CDC12"))
	headless := env("HEADLESS", "true") != "false"

	log.Printf("[test-signup] ===================================================")
	log.Printf("[test-signup] Testing Signup with existing account ID:")
	log.Printf("[test-signup] CNIC:     %s", cgp.Digits(cnic))
	log.Printf("[test-signup] Email:    %s", email)
	log.Printf("[test-signup] Mobile:   %s", mobile)
	log.Printf("[test-signup] Headless: %v", headless)
	log.Printf("[test-signup] Expectation: CDC will reject signup because account exists")
	log.Printf("[test-signup] ===================================================")

	pool := browser.NewPool(2, browser.Config{
		Headless: headless,
	})

	endpoints := cgp.DefaultEndpoints()
	if v := env("CGP_BASE_URL", ""); v != "" {
		endpoints.BaseURL = v
	}
	if v := env("CGP_INTERMEDIARY_CODE", ""); v != "" {
		endpoints.Intermediary = v
	}

	prov := &steps.BrowserSignupSessionProvider{
		Pool:      pool,
		Endpoints: endpoints,
		WarmTTL:   15 * time.Minute,
	}
	defer prov.CloseAll()

	st := store.NewMemory()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	app, err := st.CreateApplication(ctx, store.Application{
		Tenant: "TEST",
		CNIC:   cgp.Digits(cnic),
	})
	if err != nil {
		log.Fatalf("create application in store: %v", err)
	}

	payload := fmt.Sprintf(`{"sub_step":"start","email":%q,"mobile":%q,"password":%q}`, email, mobile, pass)
	job, err := st.EnqueueJob(ctx, store.Job{
		Tenant:        "TEST",
		ApplicationID: app.ID,
		Step:          "signup",
		Payload:       []byte(payload),
	})
	if err != nil {
		log.Fatalf("enqueue job: %v", err)
	}

	log.Printf("[test-signup] Driving Signup sub_step=start against CDC...")
	handler := steps.Signup(prov, st, endpoints.Intermediary)

	stepErr := handler(ctx, job)
	if stepErr == nil {
		log.Fatalf("[test-signup] UNEXPECTED: Signup succeeded for an existing account! Expected error.")
	}

	log.Printf("[test-signup] Handler returned error as expected:")
	log.Printf("[test-signup]   Error: %v", stepErr)

	if worker.IsTerminal(stepErr) {
		log.Printf("[test-signup]   Error is classified as TERMINAL (permanent failure, will not retry)")
	} else {
		log.Printf("[test-signup]   WARNING: Error was not classified as terminal (%T)", stepErr)
	}

	if strings.Contains(stepErr.Error(), "User Already Exist") || strings.Contains(stepErr.Error(), "Already Exist") {
		log.Printf("[test-signup] SUCCESS: Error message correctly identifies that user already exists:")
		log.Printf("[test-signup]   -> %s", stepErr.Error())
	} else {
		log.Printf("[test-signup] Portal error captured: %s", stepErr.Error())
	}

	// Verify session cleanup
	if _, active := prov.Current(cgp.Digits(cnic)); active {
		log.Printf("[test-signup] WARNING: session was not closed after rejection")
	} else {
		log.Printf("[test-signup] Verified: signup browser window was cleanly closed after rejection.")
	}
	log.Printf("[test-signup] Test PASSED!")
}
