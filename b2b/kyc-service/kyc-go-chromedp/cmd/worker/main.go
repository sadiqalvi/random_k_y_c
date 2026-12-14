// Command worker runs the KYC job worker pool (SOP-12 §6), separate from the API
// (SOP-00 role split). It claims jobs from the store and drives step Handlers.
//
// Real step Handlers (identity, personal, biometric, ...) are registered here as
// they are ported from services/onboarding_worker/flow/*; each drives a chromedp
// session via internal/browser + internal/cgp. Until then the pool runs with an
// empty registry (every step dead-letters as "no handler") so the plumbing —
// claim, retry/backoff, DLQ, reaper — can be exercised end-to-end.
//
// Persistence: DATABASE_URL for Postgres, else in-memory (dev).
package main

import (
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/runlog"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"strconv"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/api"
	"github.com/pypsx/kyc-go-chromedp/internal/automation"
	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/eventmail"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/legal"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/proxy"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	// Where CDC is: DefaultBaseURL unless both KYC_CDC_BASE_URL and
	// KYC_ALLOW_FAKE_CDC=true say otherwise, and only to a local host (ERRATA E20).
	// A wrong combination stops the worker first, before the store or any job.
	endpoints, err := cgp.EndpointsFromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("cdc address: %v", err)
	}
	if endpoints.BaseURL != cgp.DefaultBaseURL {
		log.Printf("cdc address: %s (%s=true): NOT CDC, a rehearsal only", endpoints.BaseURL, cgp.EnvAllowFakeCDC)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var st store.Store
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
		log.Println("store: postgres")
	} else {
		st = store.NewMemory()
		// Nothing is kept: custody rows may use the development key (custody.RowKey fails closed).
		custody.AllowDevRowKey()
		log.Println("store: in-memory (dev)")
	}
	defer st.Close()

	// Bounded browser pool: ONE shared Chrome with an isolated BrowserContext (own
	// cookie jar and network context) per applicant session, like the Python worker.
	// Sized via KYC_MAX_BROWSERS (~90 MB per session); KYC_BROWSER_ISOLATION=process
	// restores a Chrome process per session.
	pool := browser.NewPool(envInt("KYC_MAX_BROWSERS", 4), browser.Config{
		Headless:  os.Getenv("HEADLESS") != "false",
		UserAgent: os.Getenv("CGP_UA"),
	})

	// IP diversity (SOP-12 §8.2): a comma-separated proxy list gives each session a
	// stable egress. Empty => direct egress (single IP / customer-hosted worker).
	if proxies := splitList(os.Getenv("KYC_PROXIES")); len(proxies) > 0 {
		pool = pool.WithProxies(proxy.NewPool(proxies))
		log.Printf("egress: %d proxies (one stable egress per session)", len(proxies))
	} else {
		log.Println("egress: direct (set KYC_PROXIES for IP diversity)")
	}

	// Distributed rate limiter (SOP-12 §8.3): shared Redis budget per CDC access-
	// account, per egress-IP, and a global ceiling. Falls back to a process-local
	// limiter when REDIS_URL is unset (dev only — NOT shared across workers).
	var limiter ratelimit.Limiter
	if url := os.Getenv("REDIS_URL"); url != "" {
		rl, err := ratelimit.NewRedisFromURL(url, "kyc:rl:")
		if err != nil {
			log.Fatalf("redis: %v", err)
		}
		limiter = rl
		log.Println("ratelimit: redis (distributed budget)")
	} else {
		limiter = ratelimit.NewMemory()
		log.Println("ratelimit: in-memory (dev; set REDIS_URL to share across workers)")
	}
	defer limiter.Close()

	// Worker lanes: one per CDC portal page, each with its own goroutines and job
	// timeout (internal/steps/lanes.go). Every lane borrows the applicant's ONE CDC
	// session through an exclusive lease, so pages never collide on a browser and an
	// applicant is never logged in twice. The post-submit status lane re-reads CDC
	// every 30 minutes per SUBMITTED application, weekdays only.
	cfg := worker.DefaultConfig()
	// How often an idle lane looks for a job (default 500 ms, worker.DefaultConfig). The rehearsal
	// sets 100 ms (scripts/rehearse.sh, owner 2026-12-07: a faster gate); production leaves it unset.
	cfg.PollInterval = envDuration("KYC_WORKER_POLL_INTERVAL", cfg.PollInterval)
	cfg.OnDeadLetter = steps.SubmissionDeadLetter(st) // a failed submission is told to the owner (2026-11-23)
	// The silent ops hold (owner, 2026-12-14, D1 to D9; internal/opshold, docs/OPS_HOLD.md): a
	// submission whose stop is pyPSX's to fix is held, not failed; the loop tells the team, trips
	// the submission lane breaker, retries CDC being down, finishes replays and writes the
	// heartbeat kyc-api's watchdog reads. KYC_OPS_HOLD=off puts the old behaviour back (every
	// such stop fails to the person); it is an emergency switch, not a setting.
	opsLoop := &opshold.Loop{Store: st, Build: opshold.Build(), Every: envDuration("KYC_OPS_HOLD_TICK", 30*time.Second)}
	cfg.OpsHold = os.Getenv("KYC_OPS_HOLD") != "off"
	if cfg.OpsHold {
		cfg.Build = opsLoop.Build
		cfg.HoldStaleTries = opshold.UnclassifiedTries
		cfg.OnOpsHold = func(store.Job) { opsLoop.Nudge() }
		cfg.Paused = (&opshold.Pauser{Store: st}).Paused // the submission lane only (guardrail 1)
		log.Printf("ops hold: on (build %s); submissions pyPSX must fix are held and replayed, never failed to the person", opsLoop.Build)
	} else {
		log.Println("ops hold: OFF (KYC_OPS_HOLD=off): a submission pyPSX must fix fails to the person as before")
	}
	rc := steps.RuntimeConfig{
		Store:         st,
		Pool:          pool,
		Endpoints:     endpoints,
		WarmTTL:       envDuration("KYC_IDENTITY_WARM_TTL", 15*time.Minute),
		Worker:        cfg,
		StatusTick:    envDuration("KYC_STATUS_SCAN_TICK", 5*time.Minute),
		StatusCadence: envDuration("KYC_BACKGROUND_RESCAN_INTERVAL", 30*time.Minute),
		AcceptedSteps: api.ValidSteps(),
		// Every render and submit shares one budget per CDC access-account, per
		// egress IP, and globally (Python cgp_limiter: default 20/min).
		Pace: steps.LimiterPacer(limiter, cgpBuckets(
			env("CGP_ACCESS_ACCOUNT", "default"), env("KYC_EGRESS_ID", hostLabel()),
			envInt("CGP_MAX_PER_MINUTE", 20), envInt("CGP_IP_MAX_PER_MINUTE", 20), envInt("CGP_GLOBAL_MAX_PER_MINUTE", 0))),
	}

	// Credential vault (SOP-12 §14.2): inject the CGP password into a job's payload
	// at dispatch (never persisted in the queue). Parked copies carry a TTL (swept
	// in the background). Once the final CDC submit (declaration) succeeds the
	// password is RETAINED per person (CNIC), still encrypted, so post-submit status
	// scans keep working and a later onboarding with another broker can reuse it
	// once linked (vault/retained.go). KYC_RETAIN_CREDENTIALS=false restores
	// purge-on-submit.
	var vlt *vault.Vault
	if v := buildVault(st); v != nil {
		vlt = v
		// The canonical state's kept sign-in, read as kyc-api reads it (F14).
		feed.SetSources(feed.Sources{Credentials: steps.VaultCredentials{V: v}})
		// The owner's CDC test accounts (admin dashboard) are sealed with the
		// same key: the walk and the repair proofs sign in with them, and a
		// status check of a test account's own application may use its password.
		rc.TestAccountSealer = vault.NewBlobSealer(v.KMS)
		rc.Prepare = steps.TestAccountStatusPassword(steps.CredentialPreparer(v, st), st, rc.TestAccountSealer)
		rc.OnSuccess = steps.RetainCredentialOnProof(v, st, "declaration", steps.SubmissionStep)
		go vaultSweeper(ctx, v, envDuration("KYC_VAULT_SWEEP_INTERVAL", 5*time.Minute))
		if n := steps.HeldCount(); n > 0 {
			log.Printf("submit hold: %d test identity(ies) are never submitted: no page 86, no page 62 (KYC_HOLD_SUBMIT_CNICS)", n)
		}
		if n := steps.BrokerHeldCount(); n > 0 {
			log.Printf("broker hold: %d test identity(ies) never send the broker request; in CDC's new order they are not submitted either (KYC_HOLD_BROKER_CNICS)", n)
		}
		// Documents are sealed with the same master key and kept KYC_DOCUMENT_TTL
		// (a week) after upload, then deleted (owner, 2026-10-28).
		if pg, ok := st.(*store.Postgres); ok {
			pg.SetDocumentSealer(vault.NewBlobSealer(v.KMS), envDuration("KYC_DOCUMENT_TTL", store.DefaultDocumentTTL))
			go documentSweeper(ctx, pg, envDuration("KYC_DOCUMENT_SWEEP_INTERVAL", time.Hour))
		}
		if v.Retained != nil {
			log.Println("vault: credential injection + retain-on-submit enabled (envelope encryption; parked copies TTL-bound)")
		} else {
			log.Println("vault: credential injection + purge-on-submit enabled (envelope encryption + TTL)")
		}
	} else {
		log.Println("vault: disabled (set KYC_VAULT_KEY; dev may pass password in step payloads)")
	}

	var agentDone <-chan struct{}
	// Synthetic scheduler is opt-in and independently paused in the shared DB.
	// Require persistence: in-memory API and worker processes cannot share controls.
	if os.Getenv("KYC_AGENT_SCHEDULER_ENABLED") == "true" {
		pg, ok := st.(*store.Postgres)
		if !ok {
			log.Fatal("agent scheduler requires DATABASE_URL")
		}
		provider := env("KYC_AGENT_PROVIDER", "gemini")
		model, key := env("KYC_AGENT_MODEL", "gemini-3.5-flash-lite"), os.Getenv("KYC_GEMINI_API_KEY")
		if provider == "openrouter" {
			key = os.Getenv("KYC_OPENROUTER_API_KEY")
			model = env("KYC_AGENT_MODEL", "openrouter/free")
		}
		scheduler := automation.Scheduler{Store: pg, Client: repair.Client{Provider: provider, Model: model, Key: key, GeminiFreeTierConfirmed: os.Getenv("KYC_GEMINI_FREE_TIER_CONFIRMED") == "true"}}
		if err := scheduler.Validate(); err != nil {
			log.Fatal("agent scheduler: invalid free-only provider configuration")
		}
		done := make(chan struct{})
		agentDone = done
		// The synthetic agent scheduler: runs the scheduled agent runs until shutdown.
		go func() { defer close(done); scheduler.Run(ctx) }()
	}
	// Owner alerts from the walk and the submission when CDC's "Submit Asset
	// Class" stops only opening page 62 (owner, 2026-10-31; steps/hub_forward_walk.go).
	// Same address and sending key as the repair summaries.
	if to := os.Getenv("KYC_REPAIR_OWNER_EMAIL"); to != "" {
		steps.SetOwnerAlert(autorepair.Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM"), To: to}.Notify)
		opsLoop.Send = autorepair.Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM"), To: to}.Notify
	}
	// Emails made in the Email Studio for CDC's readings (owner, 2026-11-08; internal/eventmail). Only with
	// the Studio and KYC's own sending key; the applicant's verified address comes from managed custody.
	if repo, ok := st.(store.ManagedRepository); ok && os.Getenv("EMAIL_STUDIO_URL") != "" && os.Getenv("KYC_VERIFICATION_RESEND_KEY") != "" {
		contacts := &custody.Manager{Repo: repo}
		steps.SetCDCReadingHook(eventmail.Notifier{Store: st, Repo: repo, Contact: contacts.Contact}.CDCReading)
	}
	// The draft probe's restore at start (Phase B2, owner 2026-12-07, ERRATA §4o O10): a
	// sealed copy a stopped run left on test account 2009 is put back now, before the job
	// lanes and the walk start, with KYC_CDC_DRAFT_PROBE on or off (turning the flag off
	// after a mid-draft stop must still give 2009 back). With no copy kept, no CDC contact.
	steps.RestorePendingDraftProbe(ctx, rc, os.Getenv("TEST_IDS_FILE"))
	steps.StartRuntime(ctx, rc)
	if cfg.OpsHold {
		go opsLoop.Run(ctx)
	}
	// Partner webhooks (Stage 3, internal/webhooks): changes of each application of a partner
	// with a webhook, signed with its secret (sealed with the vault key, as kyc-api sealed it),
	// retried for 24 hours. Needs the vault; KYC_WEBHOOKS=off stops it.
	if wh, ok := st.(interface {
		store.Webhooks
		webhooks.Apps
	}); ok && vlt != nil && os.Getenv("KYC_WEBHOOKS") != "off" {
		allow := webhooks.DevAllowPrivate()
		if allow {
			log.Println("[webhooks] dev toggle on: localhost and private addresses allowed (KYC_HOSTED_ORIGIN is local)")
		}
		e := &webhooks.Emitter{Store: wh}
		d := &webhooks.Deliverer{Store: wh, Sealer: vault.NewBlobSealer(vlt.KMS), Client: webhooks.Client(allow), AllowPrivate: allow}
		go webhooks.Run(ctx, e, d, envDuration("KYC_WEBHOOK_SCAN_INTERVAL", 15*time.Second))
	}
	// Applications started without a CNIC (option (a), owner 2026-12-05; store/unbound.go) that
	// waited 24 hours for one are deleted, with the partner's user id that named them. Resolved
	// ones stay: they are the partner's old id for an application.
	if us, ok := st.(store.UnboundStore); ok {
		go sweepUnbound(ctx, us, envDuration("KYC_UNBOUND_SWEEP_INTERVAL", time.Hour))
	}
	// The CDC map shipped with this build becomes active, with the agent's
	// released fixes on top, when CDC's latest readings allow it (2026-11-08: the
	// 2026-11-07 deploy left the old map active and the 04:00 walk held three
	// known pages for the owner). Then the test accounts are walked once at
	// once, read-only, so the new map meets CDC today rather than at 04:00.
	if pg, ok := st.(*store.Postgres); ok {
		owner := os.Getenv("KYC_REPAIR_OWNER_EMAIL")
		mail := autorepair.Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM"), To: owner}
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		done, err := autorepair.ReleaseShipped(rctx, pg, cdcmap.Baseline())
		cancel()
		switch {
		case err != nil:
			log.Printf("CDC map: %v", err)
			if owner != "" {
				_ = mail.Notify(ctx, "pyPSX KYC: the new CDC map was not released", err.Error()+" The service keeps the map it had. The repair agents work on the open changes as usual.")
			}
		case done != "":
			log.Printf("CDC map: %s", done)
			if !releaseWalkOn() {
				log.Printf("CDC map: walk after the release skipped (KYC_RELEASE_WALK=off); the 04:00 walk reads the new map")
			}
			if os.Getenv("KYC_CDC_WALK_ENABLED") == "true" && releaseWalkOn() {
				// One read-only walk of the test accounts right after a map release.
				go func() {
					wctx, wcancel := context.WithTimeout(ctx, steps.WalkBudget)
					defer wcancel()
					if err := steps.ReadOnlyCDCWalk(wctx, rc, os.Getenv("TEST_IDS_FILE")); err != nil {
						log.Printf("CDC map: walk after the release: %v", err)
					} else {
						log.Printf("CDC map: walk after the release done")
					}
				}()
			}
		default:
			log.Printf("CDC map: the shipped map is active")
		}
	}
	// The weekly draft probe on test account 2009 (Phase B2, steps/draft_probe_weekly.go;
	// owner H13, HOSTED_ROADMAP.md Step 5). Off unless KYC_CDC_DRAFT_PROBE=on; the restore
	// of a kept copy ran above, before the lanes. Never 9899, never pages 50, 113, 62 or 86.
	if steps.ProbeEnabled() {
		log.Println("CDC draft probe: weekly on 2009 (KYC_CDC_DRAFT_PROBE_WEEKLY, default Tue@11:00 Asia/Karachi)")
		go steps.RunWeeklyDraftProbe(ctx, rc, os.Getenv("TEST_IDS_FILE"))
	}
	// The owner selected the existing CDC portal and registered test accounts
	// (2026-10-28). This separate read-only lane never invokes a step handler.
	if os.Getenv("KYC_CDC_WALK_ENABLED") == "true" {
		// Test accounts: the admin dashboard's (database, vault key) and/or
		// TEST_IDS_FILE; the walk reports when it has none.
		if os.Getenv("DATABASE_URL") == "" || (os.Getenv("TEST_IDS_FILE") == "" && rc.TestAccountSealer == nil) {
			log.Fatal("CDC walk requires DATABASE_URL and test accounts: KYC_VAULT_KEY (admin dashboard) or TEST_IDS_FILE")
		}
		log.Println("CDC read-only daily walk enabled (04:00 Asia/Karachi)")
		go steps.RunDailyCDCWalk(ctx, rc, os.Getenv("TEST_IDS_FILE"))
	}
	// The owner's email and SMS code runs from the admin page (owner, 2026-11-23;
	// steps/test_code_runs.go): with the database and the vault key.
	if rc.TestAccountSealer != nil && os.Getenv("DATABASE_URL") != "" {
		log.Println("CDC test code runs enabled (admin page)")
		go steps.RunTestCodeRuns(ctx, rc)
	}
	// pyPSX's legal documents, from the owner's GitHub repo, weekly (owner,
	// 2026-11-07). No token: off, and the API serves what it already holds.
	if f, ok := legal.FromEnv(); ok {
		if ls, isLegal := st.(legal.Store); isLegal {
			log.Printf("legal documents: weekly sync from %s", f.Repo)
			go legal.Run(ctx, ls, f, legal.DefaultEvery, log.Printf)
		}
	}
	// Every person's runs (the run log), reviewed by Gemini every
	// KYC_RUN_LOG_REVIEW_HOURS (owner, 2026-11-07). Needs the Gemini key and an owner
	// email; it reads the run log only.
	if every := runlog.Every(); every > 0 && os.Getenv("KYC_REPAIR_OWNER_EMAIL") != "" {
		if model, err := autorepair.ModelFromEnv("gemini"); err == nil {
			if rs, ok := st.(runlog.Store); ok {
				mail := autorepair.Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM"), To: os.Getenv("KYC_REPAIR_OWNER_EMAIL")}
				log.Printf("run log review: every %s with %s", every, model.Model)
				go runlog.Run(ctx, rs, &model, every, 200, mail.Notify, log.Printf)
			}
		} else {
			log.Printf("run log review off: %v", err)
		}
	}
	// Autonomous repair (AUTONOMOUS_REPAIR_PLAN phases 4-7), opt-in. It assesses
	// open CDC changes with one free model, proves map fixes on recorded readings
	// and a read-only sign-in, releases them, watches the first live runs and
	// rolls back. Protected entries and form questions are held for the owner.
	if os.Getenv("KYC_REPAIR_ENABLED") == "true" {
		runner, err := buildRepairRunner(st, rc, vlt)
		if err != nil {
			log.Fatalf("CDC repair: %v", err)
		}
		log.Printf("CDC repair agent enabled (%s %s, %d requests a day)", runner.Model.Provider, runner.Model.Model, runner.DailyRequests)
		go runner.Run(ctx, envDuration("KYC_REPAIR_INTERVAL", 5*time.Minute))
	}
	<-ctx.Done()
	if agentDone != nil {
		// Allow the scheduler's 5s fenced completion write after cancellation, rather
		// than exiting main before its cleanup goroutine can persist the outcome.
		select {
		case <-agentDone:
		case <-time.After(6 * time.Second):
			log.Print("agent scheduler: shutdown cleanup deadline reached")
		}
	}
	log.Println("KYC worker stopped")
}

func envDuration(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// buildVault mirrors cmd/server: Postgres-backed secret store when available
// (shared with the server), in-process otherwise (dev). nil = feature disabled.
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
		log.Println("vault: in-memory secret store (dev; NOT shared with the server process — set DATABASE_URL)")
	}
	v := vault.New(kms, ss, envDuration("KYC_CRED_TTL", 30*time.Minute))
	if rs, ok := ss.(vault.RetainedStore); ok && os.Getenv("KYC_RETAIN_CREDENTIALS") != "false" {
		v.Retained = rs
	}
	return v
}

// documentSweeper deletes uploaded documents past their keep date.
func documentSweeper(ctx context.Context, pg *store.Postgres, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := pg.PurgeExpiredDocuments(ctx); err != nil {
			log.Printf("documents: sweep error: %v", err)
		} else if n > 0 {
			log.Printf("documents: deleted %d expired document(s)", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// vaultSweeper periodically erases credentials past their TTL (defence-in-depth
// beside the vault's per-read expiry check).
func vaultSweeper(ctx context.Context, v *vault.Vault, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := v.PurgeExpired(ctx); err != nil {
				log.Printf("vault: sweep error: %v", err)
			} else if n > 0 {
				log.Printf("vault: swept %d expired credential(s)", n)
			}
		}
	}
}

// cgpBuckets builds the per-account / per-IP / global buckets (non-positive rates
// and empty keys are omitted).
func cgpBuckets(account, egress string, perAccount, perIP, global int) []ratelimit.Bucket {
	var bs []ratelimit.Bucket
	if account != "" && perAccount > 0 {
		bs = append(bs, ratelimit.Bucket{Key: "acct:" + account, RatePerMin: perAccount, Burst: perAccount})
	}
	if egress != "" && perIP > 0 {
		bs = append(bs, ratelimit.Bucket{Key: "ip:" + egress, RatePerMin: perIP, Burst: perIP})
	}
	if global > 0 {
		bs = append(bs, ratelimit.Bucket{Key: "global", RatePerMin: global, Burst: global})
	}
	return bs
}

// splitList parses a comma-separated env value, trimming blanks.
func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// hostLabel is a best-effort egress identity when KYC_EGRESS_ID is unset.
func hostLabel() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "worker"
}

// releaseWalkOn: the read-only walk right after a map release ("Map yes, walk no",
// owner 2026-12-01). A deploy in the day passes -e KYC_RELEASE_WALK=off to the
// worker's docker run (DEPLOY_SINGAPORE.md step 7, AGENT_RULES.md): the shipped map is
// still released at start, but no test account signs in to CDC at midday; the 04:00
// walk reads the new map. Only that one container start: the next one without the
// flag walks again.
func releaseWalkOn() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_RELEASE_WALK")), "off")
}

// sweepUnbound deletes applications that waited past their 24 hours for a CNIC, once at
// start and then every interval; an error is logged and the next tick tries again.
func sweepUnbound(ctx context.Context, us store.UnboundStore, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := us.DeleteExpiredUnbound(ctx, time.Now().UTC()); err != nil {
			log.Printf("[unbound] sweep: %v", err)
		} else if n > 0 {
			log.Printf("[unbound] removed %d application(s) that waited 24 hours for a CNIC", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
