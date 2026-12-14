// Command server is the lean KYC HTTP service (SOP-12 §5).
//
// Persistence: the KYC service runs its OWN Postgres (set DATABASE_URL). Without
// it, an in-memory store is used (dev only — data is lost on restart).
//
// Auth: the service owns its keys (kyc_api_keys) and validates PYPSX-ORG-API-*
// against them (internal/auth). Partners generate a KYC key in the dashboard just
// like a sandbox/live trading key; the dashboard mints it via the internal
// key-provisioning route (enabled with KYC_INTERNAL_TOKEN). For local dev, a
// fixed dev key (KYC_DEV_KEY_ID / KYC_DEV_SECRET) is seeded into the in-memory
// store (or into Postgres when KYC_SEED_DEV_KEY=true).
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/api"
	"github.com/pypsx/kyc-go-chromedp/internal/auth"
	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envDuration(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// buildVault constructs the transient credential vault from env, or returns nil
// (feature disabled) when KYC_VAULT_KEY is unset. It uses the Postgres-backed
// secret store when available (shared across the server + worker processes) and an
// in-process store otherwise (dev only — not shared between processes).
func buildVault(st store.Store) *vault.Vault {
	key := os.Getenv("KYC_VAULT_KEY")
	if key == "" {
		return nil
	}
	kms, err := vault.NewLocalKMS(key)
	if err != nil {
		log.Fatalf("vault: %v", err)
	}
	var ss vault.SecretStore
	if pg, ok := st.(*store.Postgres); ok {
		ss = pg.VaultStore()
	} else {
		ss = vault.NewMemoryStore()
		log.Println("vault: in-memory secret store (dev; NOT shared with the worker process — set DATABASE_URL)")
	}
	v := vault.New(kms, ss, envDuration("KYC_CRED_TTL", 30*time.Minute))
	if rs, ok := ss.(vault.RetainedStore); ok && os.Getenv("KYC_RETAIN_CREDENTIALS") != "false" {
		v.Retained = rs
	}
	return v
}

func main() {
	ctx := context.Background()

	var st store.Store
	inMemory := false
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		pg, err := store.NewPostgres(ctx, dsn)
		if err != nil {
			log.Fatalf("postgres: %v", err)
		}
		st = pg
		// Custody row names are keyed with KYC_VAULT_KEY (custody.RowKey): without it they would
		// use the development key, and kyc-api and kyc-worker could name different rows.
		if !custody.RowKeyConfigured() {
			log.Fatal("custody: KYC_VAULT_KEY is required with DATABASE_URL (custody row names are keyed with it)")
		}
		// The old single custody row, moved into the per-person rows once, now (custody.DrainLegacy).
		if err := custody.DrainLegacy(ctx, pg); err != nil {
			log.Fatalf("custody: moving the old row: %v", err)
		}
		log.Println("store: postgres (kyc-owned db)")
	} else {
		st = store.NewMemory()
		inMemory = true
		// Nothing is kept: custody rows may use the development key (custody.RowKey fails closed).
		custody.AllowDevRowKey()
		log.Println("store: in-memory (dev; set DATABASE_URL for Postgres)")
	}
	defer st.Close()
	if repo, ok := st.(store.ManagedRepository); ok {
		custody.InstallBrokerSource(repo)
	}

	// Dev convenience: seed a fixed key so local calls work without provisioning.
	if inMemory || os.Getenv("KYC_SEED_DEV_KEY") == "true" {
		seedDevKey(ctx, st)
	}

	// Real auth: validate org keys against the KYC service's own key store.
	authr := auth.New(st)
	srv := api.New(st, authr)

	// Internal key provisioning (dashboard "Generate KYC key") when configured.
	if tok := os.Getenv("KYC_INTERNAL_TOKEN"); tok != "" {
		srv = srv.WithKeyMinting(tok, minter{st})
		log.Println("auth: org keys (kyc_api_keys) + internal key minting enabled")
	} else {
		log.Println("auth: org keys (kyc_api_keys); set KYC_INTERNAL_TOKEN to enable key minting")
	}

	// Credential vault (SOP-12 §14.2): park the CGP credential for async submission.
	if v := buildVault(st); v != nil {
		srv = srv.WithCredentialVault(steps.VaultCredentials{V: v})
		log.Println("vault: credential stashing enabled (envelope encryption + TTL)")
		// The owner's CDC test accounts (admin dashboard): sealed with the same key.
		srv = srv.WithTestAccountSealer(vault.NewBlobSealer(v.KMS))
		// Uploaded documents: sealed with the same master key, kept a week (0018).
		if pg, ok := st.(*store.Postgres); ok {
			pg.SetDocumentSealer(vault.NewBlobSealer(v.KMS), envDuration("KYC_DOCUMENT_TTL", store.DefaultDocumentTTL))
			log.Println("documents: stored encrypted, kept", envDuration("KYC_DOCUMENT_TTL", store.DefaultDocumentTTL))
		}
	} else {
		log.Println("vault: disabled (set KYC_VAULT_KEY to park credentials; dev may pass password in step payloads)")
	}

	// KYC is not public yet (owner, 2026-10-31): only these partners' keys work.
	if open := os.Getenv("KYC_OPEN_PARTNERS"); open != "" {
		srv = srv.WithOpenPartners(strings.Split(open, ","))
		log.Printf("KYC open to %d partner(s) only (KYC_OPEN_PARTNERS)", len(strings.Split(open, ",")))
	} else {
		log.Println("KYC open to every partner with a key (set KYC_OPEN_PARTNERS to limit it)")
	}
	if n := steps.HeldCount(); n > 0 {
		log.Printf("submit hold: %d test identity(ies) are never submitted: no page 86, no page 62 (KYC_HOLD_SUBMIT_CNICS)", n)
	}
	if n := steps.BrokerHeldCount(); n > 0 {
		log.Printf("broker hold: %d test identity(ies) never send the broker request; in CDC's new order they are not submitted either (KYC_HOLD_BROKER_CNICS)", n)
	}
	if err := srv.ConfigureManagedFromEnv(); err != nil {
		log.Fatal(err)
	}
	// The ops hold's watchdog (owner, 2026-12-14; internal/opshold): kyc-api tells the team when a
	// submission has waited 15 minutes with no live worker, once per outage, because a dead worker
	// cannot tell it. Needs the shared database (the worker's heartbeat is there).
	if _, ok := st.(*store.Postgres); ok && os.Getenv("KYC_OPS_HOLD") != "off" {
		wd := &opshold.Watchdog{Store: st, Every: envDuration("KYC_OPS_WATCHDOG_TICK", time.Minute)}
		if to := os.Getenv("KYC_REPAIR_OWNER_EMAIL"); to != "" {
			wd.Send = autorepair.Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM"), To: to}.Notify
		}
		go wd.Run(ctx)
		log.Println("ops hold: watchdog on (a submission waiting 15 minutes with no live worker is told once)")
	}
	addr := env("KYC_ADDR", ":8088")
	h := &http.Server{Addr: addr, Handler: srv.Router(), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("KYC service listening on %s", addr)
	log.Fatal(h.ListenAndServe())
}

// minter implements api.KeyMinter: generate a prefix+secret, store the bcrypt
// hash, return the plaintext once.
type minter struct{ st store.Store }

func (m minter) MintKey(ctx context.Context, partnerID, environment, label string, scopes []string) (string, string, error) {
	prefix, secret, err := auth.GenerateKey()
	if err != nil {
		return "", "", err
	}
	hash, err := auth.HashSecret(secret)
	if err != nil {
		return "", "", err
	}
	_, err = m.st.CreateAPIKey(ctx, store.APIKey{
		Prefix:      prefix,
		PartnerID:   strings.ToUpper(strings.TrimSpace(partnerID)),
		KeyHash:     hash,
		Label:       label,
		Scopes:      scopes,
		Environment: environment,
		IsActive:    true,
	})
	if err != nil {
		return "", "", err
	}
	return prefix, secret, nil
}

// MintBoundKey is MintKey for a KYC key tied to one trading key and broker
// (api.BoundKeyMinter, migration 0014).
func (m minter) MintBoundKey(ctx context.Context, partnerID, environment, label string, scopes []string, b api.KeyBinding) (string, string, error) {
	prefix, secret, err := auth.GenerateKey()
	if err != nil {
		return "", "", err
	}
	hash, err := auth.HashSecret(secret)
	if err != nil {
		return "", "", err
	}
	_, err = m.st.CreateAPIKey(ctx, store.APIKey{
		Prefix: prefix, PartnerID: strings.ToUpper(strings.TrimSpace(partnerID)), KeyHash: hash, Label: label,
		Scopes: scopes, Environment: environment, IsActive: true,
		TradingKeyID: b.TradingKeyID, TradingKeyLabel: b.TradingKeyLabel, BrokerCode: b.BrokerCode, PartnerUI: b.PartnerUI,
	})
	if err != nil {
		return "", "", err
	}
	return prefix, secret, nil
}

// seedDevKey inserts a fixed dev key (idempotent — ignores a duplicate).
func seedDevKey(ctx context.Context, st store.Store) {
	prefix := strings.ToUpper(strings.TrimSpace(env("KYC_DEV_KEY_ID", "KYC_DEV")))
	secret := env("KYC_DEV_SECRET", "dev-secret")
	hash, err := auth.HashSecret(secret)
	if err != nil {
		log.Printf("dev-key seed: hash failed: %v", err)
		return
	}
	_, err = st.CreateAPIKey(ctx, store.APIKey{
		Prefix:      prefix,
		PartnerID:   "DEV",
		KeyHash:     hash,
		Label:       "dev seed",
		Scopes:      []string{"kyc:read", "kyc:write", "kyc:admin"},
		Environment: "sandbox",
		IsActive:    true,
	})
	if err != nil && !errors.Is(err, store.ErrConflict) {
		log.Printf("dev-key seed: %v", err)
		return
	}
	log.Printf("auth: dev key seeded (id=%s, tenant=DEV) — not for production", prefix)
}
