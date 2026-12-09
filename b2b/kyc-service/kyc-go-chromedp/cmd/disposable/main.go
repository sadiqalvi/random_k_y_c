// Command disposable is a local REFERENCE + HEALTH-CHECK app for the KYC service.
// It is NOT part of the production service and never submits to CDC.
//
// Two jobs, both for the team's own eyes:
//
//  1. Field reference — renders the captured CGP form schema (internal/reference)
//     so anyone can see, per page, which fields are DROPDOWNS (and their options),
//     which are AUTO-FILLED and LOCKED (NADRA-owned, read-only), which are
//     REQUIRED, and which are REVEALED only by another answer (the conditionals).
//     Offline, instant, no portal contact.
//
//  2. Live self-test — with a throwaway test ID it drives ONE real login and
//     reads the post-login hub + page-50 verification state, TIMING each stage, so
//     you can confirm: am I being logged in? can I read my verification state? how
//     fast? Read-only — it never writes KYC data.
//
// Test IDs come from a local fixtures file (testdata/test_ids.json), never
// compiled in; passwords stay in this process and only reach the CGP login form.
//
// Run:  go run ./cmd/disposable        (then open http://localhost:8099)
// Env:  DISPOSABLE_ADDR, HEADLESS=false to watch the browser, CGP_UA,
//       TEST_IDS_FILE, KYC_MAX_BROWSERS.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

type server struct {
	pool      *browser.Pool
	endpoints cgp.Endpoints
	testIDs   []TestID
	sessTO    time.Duration
	hubTO     time.Duration
	live      bool
}

func main() {
	addr := env("DISPOSABLE_ADDR", ":8099")
	idsPath := env("TEST_IDS_FILE", "testdata/test_ids.json")

	ids, err := loadTestIDs(idsPath)
	if err != nil {
		log.Printf("disposable: %v (self-test disabled; reference still works)", err)
	} else {
		log.Printf("disposable: loaded %d test id(s) from %s", len(ids), idsPath)
	}

	pool := browser.NewPool(envInt("KYC_MAX_BROWSERS", 2), browser.Config{
		Headless:  os.Getenv("HEADLESS") != "false",
		UserAgent: os.Getenv("CGP_UA"),
	})

	liveFlag := false
	for _, arg := range os.Args[1:] {
		if arg == "-live" || arg == "--live" {
			liveFlag = true
		}
	}
	live := liveFlag || os.Getenv("LIVE_SUBMIT") == "true"
	s := &server{
		pool:      pool,
		endpoints: cgp.DefaultEndpoints(),
		testIDs:   ids,
		sessTO:    3 * time.Minute,
		hubTO:     20 * time.Second,
		live:      live,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/reference", s.handleReference)
	mux.HandleFunc("/api/test-ids", s.handleTestIDs)
	mux.HandleFunc("/api/selftest", s.handleSelfTest)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })

	// Live identity-verify panel — WRITES to CDC; mounted only with LIVE_SUBMIT=true or -live flag.
	if live {
		log.Println("⚠ LIVE_SUBMIT=true — the live verify panel WILL write to CDC (OTP/IBAN). Test IDs only, allowed IP only.")
		// A held session must survive the OTP relay (send → read the code → verify),
		// so give it a generous per-session lifetime; the panel's idle sweeper
		// (15 min) is what actually reclaims it.
		prov := &steps.BrowserIdentitySessionProvider{
			Pool: pool, Endpoints: cgp.DefaultEndpoints(), SessionTimeout: 20 * time.Minute,
		}
		panel := newLivePanel(prov)
		mux.HandleFunc("/api/live/open", panel.handleOpen(ids))
		mux.HandleFunc("/api/live/verify", panel.handleVerify)
		mux.HandleFunc("/api/live/status", panel.handleStatus)
		mux.HandleFunc("/api/live/prefill", panel.handlePrefill)
		mux.HandleFunc("/api/live/step", panel.handleStep)
		mux.HandleFunc("/api/live/raw", panel.handleRaw)
		mux.HandleFunc("/api/live/probe", panel.handleProbe)
		mux.HandleFunc("/api/live/close", panel.handleClose)
	} else {
		log.Println("live verify panel: OFF (read-only). Set LIVE_SUBMIT=true or run with -live to enable OTP/IBAN writes.")
	}

	log.Printf("disposable reference app on http://localhost%s  (headless=%v)", addr, os.Getenv("HEADLESS") != "false")
	h := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(h.ListenAndServe())
}

// GET /api/reference?account=ASN|NOR — the full field schema as JSON.
func (s *server) handleReference(w http.ResponseWriter, r *http.Request) {
	at := r.URL.Query().Get("account")
	if at == "" {
		at = reference.AccountASN
	}
	schema, err := reference.Load(at)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, schema)
}

// GET /api/test-ids — labels + masked CNICs (never the password).
func (s *server) handleTestIDs(w http.ResponseWriter, _ *http.Request) {
	out := make([]map[string]string, 0, len(s.testIDs))
	for _, id := range s.testIDs {
		out = append(out, id.safe())
	}
	writeJSON(w, http.StatusOK, map[string]any{"test_ids": out})
}

// POST /api/selftest {"cnic":"..."} — drive one live login + reads, timed.
func (s *server) handleSelfTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		CNIC string `json:"cnic"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	id, ok := find(s.testIDs, req.CNIC)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such test id (add it to testdata/test_ids.json)"})
		return
	}
	// A generous ceiling so a slow Cloudflare clear is timed, not cut off.
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	log.Printf("self-test: login attempt for %s (%s)", maskCNIC(id.CNIC), id.Label)
	result := runSelfTest(ctx, s.pool, s.endpoints, id, s.sessTO, s.hubTO)
	log.Printf("self-test: %s login_ok=%v total=%dms err=%q", maskCNIC(id.CNIC), result.LoginOK, result.TotalMS, result.Error)
	writeJSON(w, http.StatusOK, result)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
