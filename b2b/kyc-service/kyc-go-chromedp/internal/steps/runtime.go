package steps

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// RuntimeConfig is everything the worker side of the service needs. cmd/worker
// and pkg/devengine (the demo's embedded engine) both start through StartRuntime,
// so dev and production run the SAME lanes, leases and timeouts.
type RuntimeConfig struct {
	Store     store.Store
	Pool      *browser.Pool
	Endpoints cgp.Endpoints

	// WarmTTL is how long an idle applicant session stays warm (default 15m).
	WarmTTL time.Duration
	// Worker is the base config shared by every lane (poll/backoff/reaper).
	Worker worker.Config
	// StatusTick / StatusCadence drive the post-submit status scheduler
	// (defaults 5m / 30m). StatusDisabled turns it off.
	StatusTick     time.Duration
	StatusCadence  time.Duration
	StatusDisabled bool

	// Optional credential-vault hooks applied to every lane.
	Prepare   func(ctx context.Context, job store.Job) (store.Job, error)
	OnSuccess func(ctx context.Context, job store.Job)
	// AcceptedSteps (api.ValidSteps) is checked against lane coverage at startup.
	AcceptedSteps []string
	// Pace is the shared CGP request budget applied to every live session.
	Pace Pacer
	// TestAccountSealer opens the owner's CDC test accounts kept in the database
	// (admin dashboard; vault key). Nil: the walk uses TEST_IDS_FILE only.
	TestAccountSealer store.DocumentSealer
}

// Runtime is the running worker side.
type Runtime struct {
	Identity *BrowserIdentitySessionProvider
	Signup   *BrowserSignupSessionProvider
	Reset    *BrowserSignupSessionProvider
	Pools    []*worker.Pool
}

// StartRuntime builds the session providers and one worker lane per CDC page,
// then runs them (plus the idle-session janitor and the status scheduler) until
// ctx ends. It returns immediately.
func StartRuntime(ctx context.Context, rc RuntimeConfig) *Runtime {
	if repo, ok := rc.Store.(store.ManagedRepository); ok {
		custody.InstallBrokerSource(repo)
	}
	warmTTL := rc.WarmTTL
	if warmTTL <= 0 {
		warmTTL = 15 * time.Minute
	}
	identity := &BrowserIdentitySessionProvider{
		Pool:           rc.Pool,
		Endpoints:      rc.Endpoints,
		SessionTimeout: warmTTL + 5*time.Minute, // one-shot OpenLive (disposable panel)
		WarmTTL:        warmTTL,
		Pace:           rc.Pace,
	}
	identity.registerEvictor()
	signup := &BrowserSignupSessionProvider{Pool: rc.Pool, Endpoints: rc.Endpoints, WarmTTL: warmTTL, Pace: rc.Pace}
	reset := &BrowserSignupSessionProvider{Pool: rc.Pool, Endpoints: rc.Endpoints, WarmTTL: warmTTL, Pace: rc.Pace,
		StartPath: func(string) string { return cgp.ResetPasswordURL() }}

	deps := Deps{
		Store: rc.Store, Identity: identity, Signup: signup, Reset: reset,
		Provinces: cgp.NewProvinceCache(), Intermediary: rc.Endpoints.Intermediary,
	}
	var versionMu sync.Mutex
	seenVersion := map[string]int{}
	lanes := Lanes(deps)
	for i := range lanes {
		for name, h := range lanes[i].Handlers {
			handler := h
			lanes[i].Handlers[name] = func(ctx context.Context, job store.Job) error {
				if repo, ok := rc.Store.(store.ManagedRepository); ok {
					a, ae := rc.Store.GetApplication(ctx, job.Tenant, job.ApplicationID)
					if ae != nil {
						return ae
					}
					p, pe := (&custody.Manager{Repo: repo}).Person(ctx, a.CNIC)
					if pe != nil {
						return pe
					}
					key := SessionKey(job.Tenant, a.CNIC)
					versionMu.Lock()
					old, seen := seenVersion[key]
					seenVersion[key] = p.Version
					versionMu.Unlock()
					if seen && old != p.Version {
						identity.TearDownWindow(key)
					}
				}
				e := handler(ctx, job)
				var rejected *cgp.CredentialRejectedError
				if errors.As(e, &rejected) {
					if repo, ok := rc.Store.(store.ManagedRepository); ok {
						if app, ae := rc.Store.GetApplication(ctx, job.Tenant, job.ApplicationID); ae == nil {
							var meta struct {
								Fresh bool `json:"force_fresh"`
							}
							json.Unmarshal(job.Payload, &meta)
							if !meta.Fresh && app.CredentialLinkedAt != nil {
								if se := (&custody.Manager{Repo: repo}).Stale(ctx, app.CNIC); se != nil {
									return se
								}
							}
							identity.TearDownWindow(SessionKey(job.Tenant, app.CNIC))
							setJobResult(ctx, rc.Store, job.ID, mustJSON(map[string]any{"next": "reconnect", "detail": rejected.Error()}))
						}
					}
				}
				return e
			}
		}
	}
	pools := worker.BuildLanePools(rc.Store, lanes, rc.Worker, nil)
	for _, p := range pools {
		p.Prepare = policyPreparer(rc.Store, rc.Prepare)
		p.OnSuccess = rc.OnSuccess
	}
	checkCoverage(rc.AcceptedSteps, pools)
	log.Printf("kyc: %d worker lanes (one per CDC page):%s", len(pools), worker.Describe(pools))
	if rc.Pool != nil {
		log.Printf("kyc: browser isolation=%s, up to %d applicant sessions (KYC_MAX_BROWSERS)", rc.Pool.Isolation(), rc.Pool.Capacity())
		go func() {
			// Start Chrome now so the first applicant doesn't pay for the launch.
			wctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			if err := rc.Pool.Warm(wctx); err != nil {
				log.Printf("kyc: browser warm-up failed (the first session will retry): %v", err)
			}
		}()
		go func() {
			<-ctx.Done()
			rc.Pool.Close() // stop the shared Chrome with the runtime
		}()
	}

	// Janitor: reap sessions abandoned mid-identity or mid-signup (never one a job
	// is holding) so they don't pin a Chrome process + a pool slot.
	go func() {
		t := time.NewTicker(warmTTL / 3)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				identity.CloseAll()
				signup.CloseAll()
				reset.CloseAll()
				return
			case <-t.C:
				if n := identity.CloseIdle(warmTTL); n > 0 {
					log.Printf("identity: reaped %d idle warm session(s)", n)
				}
				if n := signup.CloseIdle(warmTTL); n > 0 {
					log.Printf("signup: reaped %d idle warm session(s)", n)
				}
				if n := reset.CloseIdle(warmTTL); n > 0 {
					log.Printf("password reset: reaped %d idle window(s)", n)
				}
			}
		}
	}()

	if !rc.StatusDisabled {
		go StatusScheduler(ctx, rc.Store, rc.StatusTick, rc.StatusCadence, nil)
	}
	go worker.RunLanes(ctx, pools)
	return &Runtime{Identity: identity, Signup: signup, Reset: reset, Pools: pools}
}

// checkCoverage warns about any API-accepted step no lane claims: such a job would
// sit PENDING forever ("the endpoint accepted it but nothing happens").
func checkCoverage(accepted []string, pools []*worker.Pool) {
	covered := map[string]bool{}
	for _, s := range worker.CoveredSteps(pools) {
		covered[s] = true
	}
	for _, s := range accepted {
		if !covered[s] {
			log.Printf("kyc: WARNING step %q is accepted by the API but no worker lane claims it", s)
		}
	}
}
