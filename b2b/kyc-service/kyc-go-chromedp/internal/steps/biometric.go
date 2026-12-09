package steps

// CDC portal: the STEP-1 GATE (home + page 50 sub-step 1).
//
// After registration and the account-type choice, page 50's step 1 wants the
// CNIC's date of issuance and, on a Normal account, the liveness check (formerly
// "the biometric") in the CDC Access mobile app. The liveness check can take a
// while, so no browser is held for it: when the applicant comes back ("Proceed"),
// this lane opens (or restores) their CDC session, checks whether CDC has cleared
// step 1, and releases it again.

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// BiometricLane is the biometric gate's own worker lane.
func BiometricLane(d Deps) worker.Lane {
	return worker.Lane{
		Name: "biometric-gate", Page: "home + page 50.1 (date of issuance / CDC Access liveness check)",
		Handlers:   map[string]worker.Handler{"biometric": BiometricCheck(d.Identity, d.Store, ledger.MaxScansPerDay)},
		Workers:    1,
		JobTimeout: 4 * time.Minute,
	}
}

// BiometricCheck is the "Proceed" after the applicant says they finished the
// biometric in CDC's app — port of Python runtime.biometric_scan's decision, sharing
// the sign-in check (signInGate) with the identity lane:
//
//  1. home: no CDC profile yet → created from the account type on record
//     (biometric_scan's self-heal), or "choose the account type"; a Profile ID /
//     Saved-As-Draft card or a submitted application proves the gate cleared;
//  2. otherwise the authority — page 50's P50_NADRA_VERIFIED_1 (and its wording,
//     "Biometric Verified Successfully"), because a missing Profile ID proves
//     nothing (reported live 2026-08-22 by a user whose biometric WAS done).
//
// Cleared → IN_PROGRESS, page 50's wizard activated (BIO_Next) on the same warm
// window, which stays open for the identity screen. Not cleared → the application
// is parked at the biometric with CGP's own sentence, and the window is closed.
// The job succeeds either way: the answer is result.cleared / result.next.
//
// An application parked at the biometric spends one of the day's scans BEFORE any
// browser work (increment-before-boot, so a crash still spends it). One that is
// not parked (signed in from outside, or registered before the park existed) is
// checked without the scan guard — the answer parks it if CDC says so.
func BiometricCheck(prov IdentitySessionProvider, st store.Store, maxScans int) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("biometric: application not found")
		}
		remaining := -1
		if app.Status == string(ledger.BiometricPending) {
			dec, err := st.ConsumeScan(ctx, job.Tenant, job.ApplicationID, time.Now().UTC(), maxScans)
			if err != nil {
				return err
			}
			if !dec.Allowed {
				return classify(&cgp.ScanThrottled{Reason: dec.Reason, Remaining: dec.RemainingToday})
			}
			remaining = dec.RemainingToday
		}
		var p payload
		_ = json.Unmarshal(job.Payload, &p)
		key := SessionKey(job.Tenant, app.CNIC)
		sess, instance, release, err := openWarm(ctx, prov, key, p.Password)
		if err != nil {
			return sessionOpenError("biometric", err)
		}
		defer release()

		g, err := signInGate(ctx, app, cgp.IdentityFlow{S: sess}, instance)
		if err != nil {
			if wp, ok := prov.(WarmSessionProvider); ok && shouldTearDownWindow(err) {
				wp.CloseWindow(key)
			}
			return classify(err)
		}
		recordGate(ctx, st, job, g.Next, g.State)
		instance = preferInstance(g.Home.Instance, instance)
		switch {
		case g.Next == nextIdentity:
			// Activate page 50's wizard now so the first email / SMS send does not
			// pay for it. Not fatal: the first identity write retries it.
			if iww, ok := prov.(IdentityWarmWindow); ok {
				if g.BioFired {
					iww.MarkBioFired(key) // the check itself asked CDC's Next and moved on
				} else if _, err := iww.EnsureWizardReady(ctx, key, sess, identityContextFromHome(app.CNIC, g.Home, instance), cgp.StepBiometric); err != nil {
					lvlog("biometric: BIO_Next after the check failed (%v); the first identity write will retry it", err)
				}
			}
		case g.Next == nextIssueDate:
			// The date is typed in seconds: keep the session warm for it.
		default:
			if wp, ok := prov.(WarmSessionProvider); ok {
				wp.CloseWindow(key) // nothing to drive now: park the cookie, free the browser
			}
		}

		cleared := g.Next == nextIdentity || g.Next == nextForm || g.Next == nextSubmitted
		phase := map[string]string{
			nextAccountType: "awaiting_account_type",
			nextIssueDate:   "awaiting_issue_date",
			nextBiometric:   "awaiting_biometric",
			nextIdentity:    "biometric_done_ready_for_kyc",
			nextForm:        "biometric_done_ready_for_kyc",
			nextSubmitted:   "submitted",
		}[g.Next]
		extra := map[string]any{
			"sub_step": "biometric", "cleared": cleared, "phase": phase,
			"current_page": g.Home.FurthestOpenPage(), "warm": g.Next == nextIdentity || g.Next == nextIssueDate,
			"profile_created": g.Healed, "account_type_choices": g.Home.AccountTypeChoices,
		}
		if remaining >= 0 {
			extra["scans_remaining_today"] = remaining
		}
		setJobResult(ctx, st, job.ID, gateResultJSONPending("biometric", g.Next, g.State, g.Pending, instance, extra))
		return nil
	}
}

// readsAsVerified — port of Python runtime._reads_as_verified: CGP's wording
// counts only if it says "verif…" and is not negated.
func readsAsVerified(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" || !strings.Contains(t, "verif") {
		return false
	}
	for _, neg := range []string{"not ", "un", "fail", "pending", "incomplete"} {
		if strings.Contains(t, neg) {
			return false
		}
	}
	return true
}

// LeasedHubClient is a CGPClient that reads the hub through the applicant's leased
// warm session instead of opening a SECOND browser and logging in again (what
// BrowserClient does — fine for a one-off probe, wrong while the applicant's own
// session is live: two logins for one CDC account).
type LeasedHubClient struct {
	Prov IdentitySessionProvider
}

func (c *LeasedHubClient) LoginAndReadHub(ctx context.Context, cnic, password string) (HubResult, error) {
	sess, instance, release, err := openWarm(ctx, c.Prov, cnic, password)
	if err != nil {
		if isBadCredentials(err) {
			return HubResult{OK: false}, nil
		}
		return HubResult{}, err
	}
	defer release()
	var html string
	if hr, ok := sess.(homeRenderer); ok {
		html, err = hr.RenderHome(ctx, homeURLFor(instance))
	} else {
		html, err = cgp.MapGet(ctx, sess, homeURLFor(instance))
	}
	if err != nil {
		return HubResult{OK: true}, err
	}
	return HubResult{OK: true, Sections: cgp.ParseHubSections(html)}, nil
}

// homeRenderer is implemented by liveBrowserSession: render home and wait for the
// hub's asynchronously-built section links before reading the DOM.
type homeRenderer interface {
	RenderHome(ctx context.Context, url string) (string, error)
}

// RenderHome renders home and returns its DOM once the hub region is populated.
func (s *liveBrowserSession) RenderHome(caller context.Context, rawURL string) (string, error) {
	ctx, done := s.op(caller, opGetTimeout)
	defer done()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	if err := s.navigate(ctx, rawURL); err != nil {
		return "", err
	}
	return cgp.ReadHomeHTML(ctx, 20*time.Second)
}

func homeURLFor(instance string) string {
	if instance == "" {
		return cgp.HomePath
	}
	return cgp.HomeURL(instance)
}

// firstValues is the first value per key of an href's query string.
func firstValues(href string) map[string]string {
	out := map[string]string{}
	i := strings.IndexByte(href, '?')
	if i < 0 {
		return out
	}
	q, _ := url.ParseQuery(strings.ReplaceAll(href[i+1:], "&amp;", "&"))
	for k, v := range q {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out
}

// sessionOpenError maps a failure to obtain the applicant's session to a worker
// outcome: bad credentials / no credential are terminal (retrying cannot help);
// everything else (slot wait, login transport, lease wait) is retryable.
func sessionOpenError(step string, err error) error {
	switch {
	case isBadCredentials(err):
		return worker.Terminal(step + ": CGP login failed (bad credentials?)")
	case isNoCredential(err):
		return worker.Terminal(step + ": no CGP credential available and no live or parked CDC session to reuse")
	default:
		return err
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
