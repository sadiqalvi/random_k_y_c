package api

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The status check on view (owner, 2026-12-13): "instead of refreshing manually, when a
// person attempts to check their application status we fetch the latest update at that
// moment", beside the 30-minute weekday scans (steps.StatusScheduler). Until then a
// submitted application was read on CDC only by those scans, so on a weekend nothing
// moved, and test3's Refresh read pyPSX's stored copy again (the old b2c page's "Check
// live status" read CGP on the spot; the hosted page never had one).
//
// Whenever a submitted application is read (the hosted page's state, a partner's GET
// of the application or its journey, the masked reads of an application started in the
// secure fields), kyc-api queues the same read the scans make (status_scan: sign in, read
// CDC's home and the broker request) when:
//   - the application is SUBMITTED (approved, rejected and unsent ones are never read);
//   - no job of the application is queued or running (a correction being sent, a scan);
//   - the last read is older than statusCheckEvery: the last scan queued (scheduled or
//     on view: last_status_scan_at) and the last CDC reading stored (cdc_checked_at).
// The claim is atomic (store.ClaimStatusCheck), so the application and its journey read
// at the same moment queue one read, and it stamps last_status_scan_at, so the next
// 30-minute scan counts from it. A read CDC refuses is not tried again for the same time.
// Weekends too: someone is looking. The answer carries status_check: checking while
// the read is queued or running, and when CDC was last read.

// statusCheckDefault: each read signs in to CDC (about a minute; CDC refused some scan
// sign-ins on 2026-12-08 and 12-09), so a partner that polls every few seconds is held to
// one read per application in this time.
const statusCheckDefault = 10 * time.Minute

// statusCheckEvery is KYC_STATUS_CHECK_EVERY (a Go duration, at least a minute), "off"
// to stop the reads on view (the 30-minute scans go on), or the default.
func statusCheckEvery() time.Duration {
	v := strings.TrimSpace(os.Getenv("KYC_STATUS_CHECK_EVERY"))
	if strings.EqualFold(v, "off") {
		return 0
	}
	if d, err := time.ParseDuration(v); err == nil && d >= time.Minute {
		return d
	}
	return statusCheckDefault
}

// StatusCheck is what an answer says of the status read: checking while pyPSX is reading
// CDC's status for the application (queued or running), and when it last stored one.
type StatusCheck struct {
	Checking  bool       `json:"checking"`
	CheckedAt *time.Time `json:"checked_at"`
}

// statusCheck queues the read when one is due and says where it stands. nil for an
// application that is not SUBMITTED.
func (s *Server) statusCheck(ctx context.Context, a store.Application) *StatusCheck {
	if a.Status != string(ledger.Submitted) {
		return nil
	}
	jobs, err := s.st.ListJobs(ctx, a.Tenant, a.ID)
	if err != nil {
		return nil
	}
	out := &StatusCheck{CheckedAt: a.CDCCheckedAt}
	busy := false
	for _, j := range jobs {
		if !activeJob(j.Status) && !store.JobHeld(j.Status) {
			continue
		}
		busy = true
		if j.Step == steps.StatusScanStep || j.Step == "refresh_hub" {
			out.Checking = true
		}
	}
	every := statusCheckEvery()
	if busy || every <= 0 {
		return out
	}
	// A paused test account is not signed in to CDC, on view either (known-issues #558).
	if paused, err := store.PausedTestAccounts(ctx, s.st); err == nil {
		if _, ok := paused[store.TestIdentityFingerprint(a.CNIC)]; ok {
			return out
		}
	}
	claimed, err := s.st.ClaimStatusCheck(ctx, a.ID, time.Now(), every)
	if err != nil || !claimed {
		return out
	}
	if _, err := s.st.EnqueueJob(ctx, store.Job{ApplicationID: a.ID, Tenant: a.Tenant, Step: steps.StatusScanStep, Payload: []byte(`{"source":"view"}`)}); err != nil {
		log.Printf("[status] application %s: the read on view was not queued: %v", a.ID, err)
		return out
	}
	log.Printf("[status] application %s: CDC's status read queued on view", a.ID)
	out.Checking = true
	return out
}

// withStatusCheck adds status_check to a JSON object answer (a submitted application).
func (s *Server) withStatusCheck(ctx context.Context, a store.Application, m map[string]any) {
	if c := s.statusCheck(ctx, a); c != nil {
		m["status_check"] = c
	}
}
