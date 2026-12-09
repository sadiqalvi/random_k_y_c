// Package devengine starts the KYC HTTP API and its worker lanes in one process on
// a shared in-memory store. Used by cmd/devservice and the local demo UI.
package devengine

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/api"
	"github.com/pypsx/kyc-go-chromedp/internal/auth"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Handler starts the in-process worker lanes and returns the KYC HTTP mux
// (/healthz, /readyz, /v1/...). Cancel ctx to stop the workers and close browsers.
func Handler(ctx context.Context) http.Handler {
	st := store.NewMemory()
	// Two brokers, so "the same person onboards with another broker" can be tried:
	// KYC_DEV (tenant DEV) and KYC_DEV2 (tenant DEV2), both with secret dev-secret.
	seedDevKey(ctx, st, env("KYC_DEV_KEY_ID", "KYC_DEV"), "DEV")
	seedDevKey(ctx, st, env("KYC_DEV2_KEY_ID", "KYC_DEV2"), "DEV2")

	// Credential vault, in memory (a restart forgets it): parked passwords with a
	// TTL, and the retained per-person password kept after a declaration.
	v := devVault()

	// Up to 6 applicant sessions (each a BrowserContext of ONE shared Chrome, ~90 MB
	// apiece): warm CDC sessions + registration windows. Idle warm sessions are
	// evicted (cookie parked) when the pool is full.
	pool := browser.NewPool(envInt("KYC_MAX_BROWSERS", 6), browser.Config{
		Headless:  os.Getenv("HEADLESS") != "false",
		UserAgent: os.Getenv("CGP_UA"),
	})
	log.Println("devengine: live Chrome worker ON (test CNICs only)")

	cfg := worker.DefaultConfig()
	cfg.PollInterval = 200 * time.Millisecond
	cfg.ReaperInterval = 2 * time.Second
	cfg.StaleAfter = 15 * time.Second // claims are renewed every 5s while a job runs

	steps.StartRuntime(ctx, steps.RuntimeConfig{
		Store:         st,
		Pool:          pool,
		Endpoints:     cgp.DefaultEndpoints(),
		WarmTTL:       15 * time.Minute,
		Worker:        cfg,
		AcceptedSteps: api.ValidSteps(),
		Prepare:       steps.CredentialPreparer(v, st),
		OnSuccess:     steps.RetainCredentialOnProof(v, st, "declaration", steps.SubmissionStep),
	})
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = v.PurgeExpired(ctx)
			}
		}
	}()

	authn := auth.New(st)
	mux := http.NewServeMux()
	srv := api.New(st, authn).WithCredentialVault(steps.VaultCredentials{V: v})
	if e := srv.ConfigureManagedFromEnv(); e != nil {
		log.Fatal(e)
	}
	mux.Handle("/", srv.Router())
	mux.HandleFunc("POST /v1/dev/kyc/applications/{id}/retain-credential", retainNowHandler(authn, v, st))
	return mux
}

// devVault is an in-memory vault with retention on (KYC_VAULT_KEY overrides the
// dev-only master key).
func devVault() *vault.Vault {
	kms, err := vault.NewLocalKMS(env("KYC_VAULT_KEY", "devengine-local-only-master-key"))
	if err != nil {
		log.Fatalf("devengine vault: %v", err)
	}
	ms := vault.NewMemoryStore()
	v := vault.New(kms, ms, 30*time.Minute)
	v.Retained = ms
	log.Println("devengine: credential vault ON (in memory; password retained per person after declaration)")
	return v
}

// retainNowHandler is a DEV-ONLY shortcut: it does what a successful declaration
// does to the credential (retain it for the person, link the application) using
// the password parked with PUT .../credentials, so linking with a second broker
// can be tried without a real final submit to CDC.
func retainNowHandler(authn api.Authenticator, v *vault.Vault, st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p, err := authn.Authenticate(r.Header.Get("PYPSX-ORG-API-KEY-ID"), r.Header.Get("PYPSX-ORG-API-SECRET-KEY"))
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"PYPSX-2006","detail":"invalid API credentials"}`))
			return
		}
		id := r.PathValue("id")
		if _, err := st.GetApplication(r.Context(), p.Tenant, id); err != nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"PYPSX-2201","detail":"application not found"}`))
			return
		}
		if err := steps.RetainNow(r.Context(), v, st, p.Tenant, id); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"DEV-RETAIN","detail":"nothing to retain: park the password first (PUT .../credentials)"}`))
			return
		}
		_ = v.Purge(r.Context(), p.Tenant, id)
		_, _ = w.Write([]byte(`{"retained":true,"linked":true}`))
	}
}

func seedDevKey(ctx context.Context, st store.Store, keyID, partner string) {
	prefix := strings.ToUpper(strings.TrimSpace(keyID))
	secret := env("KYC_DEV_SECRET", "dev-secret")
	hash, err := auth.HashSecret(secret)
	if err != nil {
		log.Fatalf("dev-key hash: %v", err)
	}
	_, err = st.CreateAPIKey(ctx, store.APIKey{
		Prefix:      prefix,
		PartnerID:   partner,
		KeyHash:     hash,
		Label:       "devengine",
		Scopes:      []string{"kyc:read", "kyc:write", "kyc:admin"},
		Environment: "sandbox",
		IsActive:    true,
	})
	if err != nil && !errors.Is(err, store.ErrConflict) {
		log.Fatalf("dev-key seed: %v", err)
	}
	log.Printf("devengine: seeded org key %s (tenant %s)", prefix, partner)
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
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
