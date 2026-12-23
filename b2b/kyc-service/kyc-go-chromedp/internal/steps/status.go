package steps

// CDC portal: HOME, read after submission — the post-submit STATUS lane.
//
// Once an application is SUBMITTED the applicant has left; nobody is watching a
// screen. This lane re-reads CDC's own status for them on a slow, fixed cadence
// (every 30 minutes per application, weekdays only — CDC's back office does not
// move applications at weekends, so weekend scans only spend Cloudflare budget),
// and advances the ledger on a clear signal: approved → COMPLETED, rejected →
// REJECTED; a discrepancy / "to be rectified" is surfaced as action_required.
// Port of Python onboarding_submission_runner.process_due_rescans +
// _interpret_live_status (the Python poller did not skip weekends; that is this
// product's rule).

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// StatusScanStep is the job step the status scheduler enqueues.
const StatusScanStep = "status_scan"

// StatusLane is the post-submit status lane (also runs the legacy refresh_hub read).
func StatusLane(d Deps) worker.Lane {
	return worker.Lane{
		Name: "post-submit-status", Page: "home (application status after submit)",
		Handlers: map[string]worker.Handler{
			StatusScanStep: StatusScan(d.Identity, d.Store),
			"refresh_hub":  RefreshHub(&LeasedHubClient{Prov: d.Identity}, d.Store),
		},
		// Two since 2026-12-13 (owner): a read a person asks for by opening their status
		// (api/status_check.go) shares this lane with the 30-minute scans, which queue every
		// due application at once, oldest first. With one worker it waited for each of them
		// (about a minute a read, up to 4 minutes when CDC is slow); with two, at most for
		// one. Each holds one browser of KYC_MAX_BROWSERS for its read, and jobs of one
		// person never run together (store.ClaimJobFor), so two scans are two people.
		Workers:    2,
		JobTimeout: 4 * time.Minute,
	}
}

// StatusScan reads home and interprets CDC's application status. It needs no
// password when the applicant's session is still live or parked (Python _read_home:
// parked session first); otherwise it uses the credential the vault injected into
// the payload. It never holds a browser after it is done unless one was already
// open for the applicant (someone may be using it).
func StatusScan(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p payload
		_ = json.Unmarshal(job.Payload, &p)
		var mode struct {
			SubStep string `json:"sub_step"`
		}
		_ = json.Unmarshal(job.Payload, &mode)
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("status_scan: application not found")
		}
		hadWindow := false
		if ip, ok := prov.(*BrowserIdentitySessionProvider); ok {
			hadWindow = ip.HasWindow(SessionKey(job.Tenant, app.CNIC))
		}
		sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			return sessionOpenError("status_scan", err)
		}
		defer func() {
			if wp, ok := prov.(WarmSessionProvider); ok && !hadWindow {
				wp.CloseWindow(SessionKey(job.Tenant, app.CNIC)) // background read: free the browser slot
			}
			release()
		}()

		read := func() (cgp.ResumeState, error) {
			html, err := cgp.MapGet(ctx, sess, homeURLFor(instance))
			if err != nil {
				return cgp.ResumeState{}, err
			}
			return cgp.ParseHome(html, instance)
		}
		state, err := read()
		if err != nil {
			return classify(err)
		}
		if emptyHome(app, state) {
			cgp.SleepCtx(ctx, emptyHomeRetry)
			if state, err = read(); err != nil {
				return classify(err)
			}
		}
		if mode.SubStep == opshold.ReplayCheckSubStep {
			return replayCheck(ctx, st, job, app, state)
		}
		if emptyHome(app, state) {
			// Nothing is stored: what CDC last said stands, with the time it was read.
			log.Printf("[status] application %s: CDC's home showed nothing twice; the last status is kept", job.ApplicationID)
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "sub_step": StatusScanStep, "empty_home": true}))
			return nil
		}
		profiles := []string{} // CDC's profile card(s): "Discrepant" asks for corrections (cgp.NotesOpen)
		for _, d := range state.ProfileDrafts {
			profiles = append(profiles, d.Status)
		}
		listed := len(state.Discrepancies)
		state = brokerHome(state, app)
		verdict, tranID, note := InterpretHomeStatus(state)
		if verdict != "" && ledger.Status(app.Status) != verdict {
			if ok, _ := st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, verdict); ok {
				log.Printf("[status] application %s -> %s (tran_id=%s)", job.ApplicationID, verdict, tranID)
			}
		}
		result := map[string]any{
			"ok": true, "sub_step": StatusScanStep,
			"status":          string(verdict),
			"tran_id":         tranID,
			"detail":          note,
			"has_discrepancy": state.HasDiscrepancy(),
			"discrepancies":   state.Discrepancies,
			"applications":    state.Applications,
			"profiles":        profiles,
			"notes_listed":    listed, // what home lists, open or kept after the correction
		}
		setJobResult(ctx, st, job.ID, mustJSON(result))
		recordCDC(ctx, st, job.Tenant, job.ApplicationID, state)
		recordBrokerRequest(ctx, st, sess, instance, job, app, state)
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "status:"+strings.ToLower(firstNonEmpty(string(verdict), "under_review")))
	}
}

// emptyHomeRetry is the wait before CDC's home is read again after an empty one.
var emptyHomeRetry = 5 * time.Second

// emptyHome reports that CDC's home opened with nothing of a submitted person on it: no
// application, no profile card and no note, for an application whose status CDC has
// already given. CDC does this now and then (12 of about 590 reads, 2026-12-14 to 12-22,
// on two applications; the next read has everything again). Stored as it was, it cleared
// CDC's status and notes, so the partner was told "submitted" and, half an hour later,
// "needs_correction" again (11 false pairs, known-issues #557). An application CDC really
// closed keeps its row on home (approved, rejected), so an empty home is never news.
func emptyHome(app store.Application, home cgp.ResumeState) bool {
	return app.Status == string(ledger.Submitted) && app.CDCStatus != "" &&
		len(home.Applications) == 0 && len(home.ProfileDrafts) == 0 && !home.HasDiscrepancy()
}

// replayCheck is the read of CDC's home a replay of a held submission needs first (owner,
// 2026-12-14, D9; internal/opshold). It records what home shows (the canonical truth), and
// when home already shows the application sent to its broker (submitted, the broker request
// on it), marks it submitted as the submission runner would have; result "submitted" tells
// opshold.Loop to close the hold instead of sending again. Nothing else: no status move to
// under review, no broker-request read, no progress change for an application not sent.
func replayCheck(ctx context.Context, st store.Store, job store.Job, app store.Application, home cgp.ResumeState) error {
	recordCDC(ctx, st, job.Tenant, job.ApplicationID, home)
	mine := brokerHome(home, app)
	sent := mine.HasSubmittedApplication() && brokerTagged(mine)
	if sent {
		if moved, err := st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.Submitted); err == nil && moved {
			log.Printf("[status] application %s -> SUBMITTED (CDC's home read before a replay)", job.ApplicationID)
		}
		_ = st.SetLastError(ctx, job.Tenant, job.ApplicationID, "")
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "submitted")
	}
	setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "sub_step": opshold.ReplayCheckSubStep, "submitted": sent}))
	return nil
}

// InterpretHomeStatus maps home's applications table to a terminal ledger status
// on a CLEAR signal only (Python _interpret_live_status: an ambiguous reading
// never forces a terminal state). Returns ("", tranID, note) while under review.
func InterpretHomeStatus(state cgp.ResumeState) (ledger.Status, string, string) {
	tranID := ""
	for _, a := range state.Applications {
		if tranID == "" {
			tranID = a.TranID
		}
		s := strings.ToLower(a.Status)
		switch {
		case a.IsApproved() || strings.Contains(s, "completed") || strings.Contains(s, "activated"):
			return ledger.Completed, a.TranID, "CDC approved the account (" + a.Status + ")."
		case strings.Contains(s, "rejected") || strings.Contains(s, "declined"):
			return ledger.Rejected, a.TranID, "CDC rejected the application (" + a.Status + ")."
		}
	}
	if state.HasDiscrepancy() {
		return "", tranID, "CDC flagged a discrepancy — the applicant must correct it and resubmit."
	}
	for _, a := range state.Applications {
		if a.IsTBR() {
			return "", a.TranID, "CDC returned the application for rectification (" + a.Status + ")."
		}
	}
	return "", tranID, "Under review at CDC."
}

// StatusScheduler enqueues status_scan jobs for SUBMITTED applications whose last
// scan is older than cadence, on weekdays only (Mon–Fri in loc). It stamps
// last_status_scan_at when it enqueues, so the cadence holds whether the scan then
// succeeds, fails, or cannot run (no credential) — a broken row is not retried
// every tick. It runs until ctx ends.
func StatusScheduler(ctx context.Context, st store.Store, tick, cadence time.Duration, loc *time.Location) {
	if tick <= 0 {
		tick = 5 * time.Minute
	}
	if cadence <= 0 {
		cadence = 30 * time.Minute
	}
	if loc == nil {
		loc = pakistanTime()
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		EnqueueDueStatusScans(ctx, st, cadence, time.Now(), loc)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// EnqueueDueStatusScans is one scheduler tick (exported for tests). Returns how
// many scans it enqueued.
func EnqueueDueStatusScans(ctx context.Context, st store.Store, cadence time.Duration, now time.Time, loc *time.Location) int {
	if !IsScanDay(now, loc) {
		return 0
	}
	due, err := st.ListApplicationsDueForStatusScan(ctx, []string{string(ledger.Submitted)}, cadence, 100)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[status] listing due applications: %v", err)
		}
		return 0
	}
	// A test account the owner paused is left alone here too (2026-12-23, known-issues #558:
	// CNIC ...7009's CDC password expired and could not be reset; each scan failed at sign-in
	// and was mailed as urgent). Not stamped: it is due as soon as it is active again.
	// Unreadable accounts skip nobody: a real person's status is never missed for this.
	paused, err := store.PausedTestAccounts(ctx, st)
	if err != nil && ctx.Err() == nil {
		log.Printf("[status] paused test accounts not read: %v", err)
	}
	n := 0
	for _, app := range due {
		if _, ok := paused[store.TestIdentityFingerprint(app.CNIC)]; ok {
			continue
		}
		if err := st.MarkStatusScanned(ctx, app.ID, now); err != nil {
			continue
		}
		if _, err := st.EnqueueJob(ctx, store.Job{
			ApplicationID: app.ID, Tenant: app.Tenant, Step: StatusScanStep, Payload: []byte(`{}`),
		}); err == nil {
			n++
		}
	}
	if n > 0 {
		log.Printf("[status] enqueued %d post-submit status scan(s)", n)
	}
	return n
}

// IsScanDay reports whether now is a weekday (Mon–Fri) in loc.
func IsScanDay(now time.Time, loc *time.Location) bool {
	if loc == nil {
		loc = pakistanTime()
	}
	wd := now.In(loc).Weekday()
	return wd != time.Saturday && wd != time.Sunday
}

// pakistanTime is Asia/Karachi (UTC+5, no DST), with a fixed-zone fallback for
// hosts without a tz database (e.g. a bare Windows install).
func pakistanTime() *time.Location {
	if loc, err := time.LoadLocation("Asia/Karachi"); err == nil {
		return loc
	}
	return time.FixedZone("PKT", 5*60*60)
}

// HasWindow reports whether a live warm window exists for cnic.
func (p *BrowserIdentitySessionProvider) HasWindow(cnic string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	w, ok := p.windows[cnic]
	return ok && w.Alive()
}
