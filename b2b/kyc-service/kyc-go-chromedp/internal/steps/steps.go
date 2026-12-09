// Package steps holds the KYC job Handlers that drive CGP through a pooled
// browser. Handlers depend on the CGPClient interface (not chromedp directly) so
// they are unit-testable with a fake; the production BrowserClient wires the
// browser pool + internal/cgp. Registered on the worker pool in cmd/worker.
//
// SECURITY: the applicant's CGP password arrives in the job payload here for the
// skeleton. In production it must be encrypted at rest / vaulted (mirror the
// Python crypto.py), decrypted only in this worker, and never logged.
package steps

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// HubResult is the outcome of a login + hub read.
type HubResult struct {
	OK       bool // content-verified authenticated home
	Sections []cgp.HubSection
}

// CGPClient logs in and reads the hub. One method today; grows as steps are added.
type CGPClient interface {
	LoginAndReadHub(ctx context.Context, cnic, password string) (HubResult, error)
}

// RateLimitError signals the shared throttle refused this attempt; the worker
// should retry after the given delay rather than dead-lettering (it's not a
// permanent failure). worker treats a non-Terminal error as retryable.
type RateLimitError struct {
	Scope      string
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited on %s; retry after %s", e.Scope, e.RetryAfter)
}

// BrowserClient is the production CGPClient: check the shared rate limiter, acquire
// a browser (bound to the session's stable egress), run the single-identity login,
// read the hub, release the browser.
type BrowserClient struct {
	Pool           *browser.Pool
	Endpoints      cgp.Endpoints
	SessionTimeout time.Duration
	HubTimeout     time.Duration

	// Rate limiting (SOP-12 §8.3). Optional: nil Limiter skips the throttle.
	Limiter ratelimit.Limiter
	// AccessAccount is the CDC access-account this worker uses; the per-account
	// bucket is keyed on it. EgressIP identifies this worker's egress for the
	// per-IP bucket (a proxy label or resolved IP). Both feed the shared budget.
	AccessAccount    string
	EgressIP         string
	PerAccountPerMin int
	PerIPPerMin      int
	GlobalPerMin     int
}

func (c *BrowserClient) LoginAndReadHub(ctx context.Context, cnic, password string) (HubResult, error) {
	// Shared throttle FIRST — before spending a browser slot or an IP's budget.
	if c.Limiter != nil {
		buckets := c.buckets()
		if len(buckets) > 0 {
			dec, err := c.Limiter.Acquire(ctx, buckets...)
			if err != nil {
				return HubResult{}, err // limiter infra error → retryable
			}
			if !dec.Allowed {
				return HubResult{}, &RateLimitError{Scope: dec.Scope, RetryAfter: dec.RetryAfter}
			}
		}
	}

	sess, err := c.Pool.Acquire(ctx, cnic, c.SessionTimeout)
	if err != nil {
		return HubResult{}, err
	}
	defer sess.Release()

	res, err := cgp.Login(sess.Ctx, c.Endpoints, LoginCNIC(cnic), password)
	if err != nil {
		return HubResult{}, err // transient (network/nav) → let the worker retry
	}
	if !res.OK {
		return HubResult{OK: false}, nil // authentication did not reach home
	}
	sections, err := cgp.ReadHubSections(sess.Ctx, c.HubTimeout)
	if err != nil {
		return HubResult{OK: true}, err
	}
	return HubResult{OK: true, Sections: sections}, nil
}

// buckets builds the per-account / per-IP / global buckets for one attempt.
// Buckets with a non-positive rate or empty key are omitted.
func (c *BrowserClient) buckets() []ratelimit.Bucket {
	var bs []ratelimit.Bucket
	if c.AccessAccount != "" && c.PerAccountPerMin > 0 {
		bs = append(bs, ratelimit.Bucket{Key: "acct:" + c.AccessAccount, RatePerMin: c.PerAccountPerMin, Burst: c.PerAccountPerMin})
	}
	if c.EgressIP != "" && c.PerIPPerMin > 0 {
		bs = append(bs, ratelimit.Bucket{Key: "ip:" + c.EgressIP, RatePerMin: c.PerIPPerMin, Burst: c.PerIPPerMin})
	}
	if c.GlobalPerMin > 0 {
		bs = append(bs, ratelimit.Bucket{Key: "global", RatePerMin: c.GlobalPerMin, Burst: c.GlobalPerMin})
	}
	return bs
}

type payload struct {
	Password string `json:"password"`
}

// RefreshHub logs into CGP and records the applicant's current onboarding position
// (the first actionable/enabled section) — a safe, read-only step that exercises
// the whole API→queue→worker→browser→store loop. Bad credentials are terminal; a
// transient browser/network error is retried by the worker.
func RefreshHub(client CGPClient, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p payload
		_ = json.Unmarshal(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("refresh_hub: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("refresh_hub: application not found")
		}
		res, err := client.LoginAndReadHub(ctx, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			return err // retryable
		}
		if !res.OK {
			return worker.Terminal("refresh_hub: CGP login failed (bad credentials?)")
		}
		current := ""
		for _, s := range res.Sections {
			if !s.Disabled { // the first enabled section is the actionable one
				current = s.Route
				break
			}
		}
		if current != "" {
			return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, current)
		}
		return nil
	}
}

// Biometric demonstrates the increment-before-boot throttle: it consumes a scan
// slot (atomic, so a crash still spends the attempt) BEFORE any browser work. If
// the throttle refuses (not BIOMETRIC_PENDING, or the daily cap is hit) the job is
// terminal via ScanThrottled (Wave 5). On an allowed slot it drives the same
// login+hub read as a stand-in for the real NADRA biometric poll.
func Biometric(client CGPClient, st store.Store, maxScans int) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		dec, err := st.ConsumeScan(ctx, job.Tenant, job.ApplicationID, time.Now().UTC(), maxScans)
		if err != nil {
			return err
		}
		if !dec.Allowed {
			return classify(&cgp.ScanThrottled{Reason: dec.Reason, Remaining: dec.RemainingToday})
		}
		var p payload
		_ = json.Unmarshal(job.Payload, &p)
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("biometric: application not found")
		}
		res, err := client.LoginAndReadHub(ctx, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			return err
		}
		if !res.OK {
			return worker.Terminal("biometric: CGP login failed")
		}
		// TODO(port): inspect the hub / NADRA result to decide whether the biometric
		// cleared, then TransitionStatus(BIOMETRIC_PENDING -> SUBMITTED) as warranted.
		return nil
	}
}
