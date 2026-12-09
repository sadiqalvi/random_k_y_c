package steps

// The weekly draft probe (Phase B2, 2026-12-07; owner H13, HOSTED_ROADMAP.md Step 5,
// ERRATA M13 and §4o): kyc-worker probes test account 2009 (Sahulat) once a week, in
// the day, and tells the owner when what CDC asks after a draft differs from the map.
//
// Off unless KYC_CDC_DRAFT_PROBE=on (cmd/worker). Guards, on top of the probe's own
// (draft_probe.go: the sealed copy, the restore on a context of its own, the read-back,
// the tab that sends only the listed Save As Draft requests):
//   - 2009 only. 9899 (Normal) is never probed unattended: its occupation drafts close
//     "Submit Asset Class" (ERRATA L15, L16) and break its nightly page 62 check. The
//     account is a constant here and the probe refuses any other (automatedRefusal);
//   - the triggers are fixed (weeklyProbeTriggers): pages 54 and 55 only, never 50,
//     113, 62 or 86, never Submit, Proceed or Submit_Update;
//   - once per Karachi week, inside the slot (KYC_CDC_DRAFT_PROBE_WEEKLY, default
//     Tuesday 11:00 for 4 hours), never while the nightly walk runs or has a retry
//     booked; the walk skips an account the probe holds (probeHolds);
//   - at the worker's start, a sealed copy left by a run that stopped is put back first;
//   - a draft not put back, a closed "Submit Asset Class" or a submitted home pauses
//     the weekly runs until the owner resumes them (`draft-probe -mode weekly-resume`),
//     and the owner is emailed. Drift is emailed and logged; nothing is changed in the
//     map or in kyc_cdc_changes (ERRATA §4o O4).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// weeklyProbeAccount is the only account the weekly run probes (owner, H13 and M13).
const weeklyProbeAccount = "2009"

// weeklyProbeTriggers: the Sahulat set read by hand on 2009 (ERRATA L12): zakat
// non-deductible and not applicable, a US person, a nominee, a business occupation.
var weeklyProbeTriggers = []string{"zakat:6", "zakat:7", "fatca:Y", "nominee:BROTHER", "occupation:P002"}

// weeklyProbePages: the only form pages a weekly trigger may draft on.
var weeklyProbePages = map[string]bool{"54": true, "55": true}

// weeklyProbeBudget bounds one weekly run (the hand CLI's 40 minutes); the walk
// skips the account for that long after the run's claim.
var weeklyProbeBudget = 40 * time.Minute

// weeklyProbeFn is DraftProbe; a test stands in for the CDC visit.
var weeklyProbeFn = DraftProbe

// weeklyIdentityFn finds the account's fingerprint (the admin dashboard's test
// accounts, then TEST_IDS_FILE); a test stands in for it.
var weeklyIdentityFn = func(ctx context.Context, rc RuntimeConfig, path, last4 string) (string, error) {
	id, _, err := probeIdentity(ctx, rc, path, last4)
	if err != nil {
		return "", err
	}
	return store.TestIdentityFingerprint(id.CNIC), nil
}

// WeeklyProbeSlot reads KYC_CDC_DRAFT_PROBE_WEEKLY: "Tue@11:00" (Karachi), the
// default (owner, 2026-12-07, ERRATA §4o O3); a 4-hour window. "Tue 11:00" is read the
// same, but the env file carries the form with no space, so `source ~/kyc.env` in bash
// never runs "11:00" as a command (O11). It starts between 08:00 and 13:59, so the
// window ends by 18:00: drafts are sent in the day, never at night (#462).
func WeeklyProbeSlot(getenv func(string) string) (store.DraftProbeSlot, error) {
	raw := strings.TrimSpace(getenv("KYC_CDC_DRAFT_PROBE_WEEKLY"))
	if raw == "" {
		raw = "Tue@11:00"
	}
	day, at, ok := strings.Cut(raw, "@")
	if !ok {
		day, at, ok = strings.Cut(raw, " ")
	}
	days := map[string]time.Weekday{"mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday, "sun": time.Sunday}
	wd, known := days[strings.ToLower(strings.TrimSpace(day))]
	h, m, okTime := strings.Cut(strings.TrimSpace(at), ":")
	hour, e1 := strconv.Atoi(h)
	minute, e2 := strconv.Atoi(m)
	if !ok || !known || !okTime || e1 != nil || e2 != nil || hour < 8 || hour > 13 || minute < 0 || minute > 59 {
		return store.DraftProbeSlot{}, errors.New(`KYC_CDC_DRAFT_PROBE_WEEKLY is "<Mon..Sun>@<08..13>:<mm>"`)
	}
	return store.DraftProbeSlot{Day: wd, Minute: hour*60 + minute, Window: 4 * time.Hour}, nil
}

// weeklyTriggers parses the fixed list and refuses a page outside 54 and 55.
func weeklyTriggers() ([]ProbeTrigger, error) {
	var out []ProbeTrigger
	for _, raw := range weeklyProbeTriggers {
		t, err := ParseProbeTrigger(raw)
		if err != nil {
			return nil, err
		}
		if !weeklyProbePages[t.Page] {
			return nil, errors.New("a weekly trigger is on page " + t.Page)
		}
		out = append(out, t)
	}
	return out, nil
}

// startupRestoreBudget bounds the restore at kyc-worker's start, which holds the start:
// the job lanes and the walk wait for it (O10). One step put back and every form step
// read again, at the shared 20-a-minute CDC pace, with room; a deploy that meets a kept
// copy waits at most this long. A restore cut short keeps the copy and pauses the runs.
var startupRestoreBudget = 15 * time.Minute

// RestorePendingDraftProbe is kyc-worker's first act on CDC (owner, 2026-12-07, ERRATA
// §4o O10), before the job lanes and the walk start, with KYC_CDC_DRAFT_PROBE on or off:
// a run the worker stopped is marked, and a sealed copy it left on 2009 is put back
// before anything else signs in to the account. The flag turned off after a run that
// stopped mid-draft so still gets 2009 back; nothing else of the probe runs with it off.
func RestorePendingDraftProbe(ctx context.Context, rc RuntimeConfig, path string) {
	repo, ok := rc.Store.(store.ManagedRepository)
	if !ok || rc.TestAccountSealer == nil {
		return // no database or no vault key: no sealed copy can be kept or opened
	}
	weeklyProbeStart(ctx, rc, repo, path, time.Now())
}

// RunWeeklyDraftProbe is kyc-worker's weekly run, only with KYC_CDC_DRAFT_PROBE=on: a
// check every minute. The start's restore ran before it (RestorePendingDraftProbe).
func RunWeeklyDraftProbe(ctx context.Context, rc RuntimeConfig, path string) {
	repo, ok := rc.Store.(store.ManagedRepository)
	if !ok || rc.TestAccountSealer == nil {
		lvlog("draft probe: the weekly run needs the database and the vault key; off")
		return
	}
	slot, err := WeeklyProbeSlot(os.Getenv)
	if err != nil {
		lvlog("draft probe: %v; the weekly run is off", err)
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			weeklyProbeTick(ctx, rc, repo, path, slot, time.Now())
		}
	}
}

// weeklyProbeStart: a run the worker stopped is marked, and a sealed copy it left is
// put back before anything else signs in to the account (HOSTED_ROADMAP Step 5.1).
func weeklyProbeStart(ctx context.Context, rc RuntimeConfig, repo store.ManagedRepository, path string, now time.Time) {
	if was, err := store.RecoverCDCDraftProbe(ctx, repo, now); err != nil {
		lvlog("draft probe: the weekly record is unreadable")
	} else if was {
		lvlog("draft probe: the last weekly run was stopped by the worker; its restore runs now if one is pending")
	}
	fp, err := weeklyIdentityFn(ctx, rc, path, weeklyProbeAccount)
	if err != nil {
		if ProbeEnabled() { // with the flag off, a worker with no test account 2009 says nothing
			lvlog("draft probe: test account %s not found: %v", weeklyProbeAccount, err)
		}
		return
	}
	if !probeSealedKept(ctx, rc.Store, fp) {
		return
	}
	lvlog("draft probe: %s has a sealed copy not put back; restoring it before anything else (KYC_CDC_DRAFT_PROBE on: %v)", weeklyProbeAccount, ProbeEnabled())
	rctx, cancel := context.WithTimeout(withStartupRestore(withAutomatedProbe(ctx)), startupRestoreBudget)
	rep, err := weeklyProbeFn(rctx, rc, path, weeklyProbeAccount, "restore", nil)
	cancel()
	if err == nil && rep != nil && (rep.Restored == "equal" || rep.Restored == "nothing pending") {
		lvlog("draft probe: %s restored at the worker's start and read equal", weeklyProbeAccount)
		return
	}
	why := "the restore at the worker's start did not read equal"
	if err != nil {
		why += ": " + err.Error()
	}
	_ = store.PauseCDCDraftProbe(context.WithoutCancel(ctx), repo, now, why)
	subject, text := weeklyPausedAlert(why, restoredWord(rep))
	alertOwner(ctx, subject, text)
}

func restoredWord(rep *ProbeReport) string {
	if rep == nil || rep.Restored == "" {
		return "not run"
	}
	return rep.Restored
}

// weeklyProbeTick starts this week's run when it may.
func weeklyProbeTick(ctx context.Context, rc RuntimeConfig, repo store.ManagedRepository, path string, slot store.DraftProbeSlot, now time.Time) {
	if !slot.Open(now) {
		return
	}
	st, err := store.LoadCDCDraftProbe(ctx, repo)
	if err != nil || st.Paused != "" || st.Week >= store.KarachiWeek(now) {
		return
	}
	if busy := walkBusy(ctx, repo, now); busy != "" {
		if now.Minute()%30 == 0 {
			lvlog("draft probe: waiting: %s", busy)
		}
		return
	}
	fp, err := weeklyIdentityFn(ctx, rc, path, weeklyProbeAccount)
	if err != nil {
		lvlog("draft probe: test account %s not found: %v", weeklyProbeAccount, err)
		return
	}
	if probeSealedKept(ctx, rc.Store, fp) {
		return // the start's restore owns it, and paused the runs if it failed
	}
	claimed, err := store.ClaimCDCDraftProbe(ctx, repo, now, slot, fp)
	if err != nil || !claimed {
		return
	}
	runWeeklyProbe(ctx, rc, repo, path, weeklyProbeAccount, fp, now)
}

// walkBusy: the nightly walk runs, or has a retry booked today (store.CDCWalkState).
// Two sign-ins on one CDC account at once, or a walk reading the probe's draft, are
// what this avoids.
func walkBusy(ctx context.Context, repo store.ManagedRepository, now time.Time) string {
	w, err := store.LoadCDCWalkState(ctx, repo)
	if err != nil {
		return "the nightly walk's record is unreadable"
	}
	local := now.In(pakistanTime())
	if w.Day == local.Format("2006-01-02") {
		// RUNNING since 04:00 or since its portal-down retry, for at most its budget: a
		// walk the worker stopped stays RUNNING all day and must not hold the week.
		start := time.Date(local.Year(), local.Month(), local.Day(), 4, 0, 0, 0, local.Location())
		if w.RetryAt.After(start) {
			start = w.RetryAt
		}
		switch {
		case w.Status == "RUNNING" && now.Before(start.Add(WalkBudget)):
			return "the nightly walk is running"
		case w.Status == "RETRY" && w.RetryAt.Before(now.Add(weeklyProbeBudget+time.Hour)):
			return "the nightly walk has a retry booked"
		}
	}
	for _, at := range w.Skipped {
		if at.After(now.Add(-time.Hour)) && at.Before(now.Add(weeklyProbeBudget+time.Hour)) {
			return "a test account's walk is booked again around now"
		}
	}
	return ""
}

// runWeeklyProbe runs the claimed week and records it.
func runWeeklyProbe(ctx context.Context, rc RuntimeConfig, repo store.ManagedRepository, path, last4, fp string, now time.Time) {
	end := store.CDCDraftProbeState{}
	defer func() {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), walkFinishTimeout)
		defer cancel()
		if err := store.FinishCDCDraftProbe(fctx, repo, time.Now(), fp, end); err != nil {
			lvlog("draft probe: the weekly record was not written")
		}
	}()
	// Never another account, whatever called this (B2 guard, M13).
	if err := automatedRefusal(last4, "probe"); err != nil {
		end.Status, end.Note = store.DraftProbeFailed, err.Error()
		lvlog("draft probe: refused: %v", err)
		return
	}
	triggers, err := weeklyTriggers()
	if err != nil {
		end.Status, end.Note = store.DraftProbeFailed, err.Error()
		return
	}
	lvlog("draft probe: weekly run on %s, %d triggers", last4, len(triggers))
	rctx, cancel := context.WithTimeout(withAutomatedProbe(ctx), weeklyProbeBudget)
	rep, err := weeklyProbeFn(rctx, rc, path, last4, "probe", triggers)
	cancel()
	res := weeklyOutcome(rep, err)
	end = store.CDCDraftProbeState{Status: res.Status, Restored: restoredWord(rep), Drift: res.Drift, Note: res.Note, Paused: res.Pause}
	for _, d := range res.Drift {
		lvlog("draft probe drift: %s", d)
	}
	lvlog("draft probe: weekly run on %s ended %s (restored: %s, %d drift)", last4, res.Status, end.Restored, len(res.Drift))
	if res.Subject != "" {
		alertOwner(ctx, res.Subject, res.Text)
	}
}

// weeklyResult is what a run's end means: the record's status, a pause, the email.
type weeklyResult struct {
	Status, Note, Pause, Subject, Text string
	Drift                              []string
}

// weeklyOutcome reads a run's report and error. Nothing in it names a CNIC or a
// typed value: the probe's errors and drift carry page and item ids only.
func weeklyOutcome(rep *ProbeReport, err error) weeklyResult {
	var drift []string
	if rep != nil {
		for _, d := range rep.Drift {
			drift = append(drift, d.String())
		}
	}
	restored := restoredWord(rep)
	why := ""
	if err != nil {
		why = err.Error()
	}
	r := weeklyResult{Drift: drift, Note: why}
	switch {
	case errors.Is(err, errProbeNotRestored) || errors.Is(err, errProbeNotChecked) || restored == "failed" || restored == "differs" || restored == "not checked":
		r.Status, r.Pause = store.DraftProbeNotRestored, "a draft on "+weeklyProbeAccount+" was not put back ("+restored+")"
	case errors.Is(err, errProbeSubmitted):
		r.Status, r.Pause = store.DraftProbeFailed, "CDC's home shows a submitted application on "+weeklyProbeAccount
	case errors.Is(err, errProbeHubClosed):
		r.Status, r.Pause = store.DraftProbeFailed, "\"Submit Asset Class\" on "+weeklyProbeAccount+" closed after a draft and its restore"
	case errors.Is(err, errProbePending):
		r.Status, r.Pause = store.DraftProbeFailed, "a sealed copy on "+weeklyProbeAccount+" is not put back"
	case err != nil:
		r.Status = store.DraftProbeFailed
		r.Subject = "pyPSX KYC: the weekly draft probe on " + weeklyProbeAccount + " did not run to the end"
		r.Text = fmt.Sprintf("The weekly draft probe on test account %s stopped: %s.\n\nRestored: %s. Nothing is paused; it runs again next week.%s", weeklyProbeAccount, why, restored, driftText(drift))
		return r
	case len(drift) > 0:
		r.Status = store.DraftProbeDrift
		r.Subject = fmt.Sprintf("pyPSX KYC: CDC's draft rules differ from the map (%s, %d)", weeklyProbeAccount, len(drift))
		r.Text = fmt.Sprintf("The weekly draft probe saved up to %d answers as drafts on test account %s, read what CDC then asked, and put each draft back (restored: %s).\n\nWhat CDC asked differs from pyPSX's CDC map:\n%s\n\nNothing was changed in the map. A person reads each line, checks it on CDC, and changes the map (internal/cdcmap/pages) in a reviewed pull request; the hosted page asks what the map says until then.", len(weeklyProbeTriggers), weeklyProbeAccount, restored, "- "+strings.Join(drift, "\n- "))
		return r
	default:
		r.Status = store.DraftProbeCompleted
		return r
	}
	r.Subject, r.Text = weeklyPausedAlert(r.Pause+": "+why, restored)
	r.Text += driftText(drift)
	return r
}

func driftText(drift []string) string {
	if len(drift) == 0 {
		return ""
	}
	return "\n\nWhat the drafts before the stop showed against the map:\n- " + strings.Join(drift, "\n- ")
}

// weeklyPausedAlert: the weekly runs are paused for the owner.
func weeklyPausedAlert(why, restored string) (subject, text string) {
	subject = "pyPSX KYC: the weekly draft probe on " + weeklyProbeAccount + " is paused"
	text = fmt.Sprintf("The weekly draft probe on test account %s stopped and paused itself: %s.\n\nRestored: %s. If a sealed copy of the old answers is kept, kyc-worker puts it back at its next start, before anything else signs in to the account, and the nightly walk skips the account until then.\n\nPlease check %s on CDC by hand (Save As Draft only). The weekly runs stay paused until you resume them: `draft-probe -mode weekly-resume` in kyc-worker's container.", weeklyProbeAccount, why, restored, weeklyProbeAccount)
	return subject, text
}

// probeSealedKept: a sealed copy is kept for the account (draft_probe.go's record).
func probeSealedKept(ctx context.Context, st store.Store, fp string) bool {
	r, ok := st.(store.ManagedReader)
	if !ok {
		return false
	}
	raw, err := r.ManagedGet(ctx, probeKey(fp))
	if err != nil {
		return true // unreadable: treat it as held
	}
	var p probePending
	return json.Unmarshal(raw, &p) == nil && p.Sealed != ""
}

// probeHolds: why the nightly walk must not read this account now, "" when it may. A
// sealed copy kept means a draft may be on CDC; a weekly run inside its budget is
// signed in to it. A reading of either is the probe's, not CDC's change.
func probeHolds(ctx context.Context, st store.Store, fp string, now time.Time) string {
	if probeSealedKept(ctx, st, fp) {
		return "a draft probe's sealed copy is not put back yet"
	}
	repo, ok := st.(store.ManagedRepository)
	if !ok {
		return ""
	}
	w, err := store.LoadCDCDraftProbe(ctx, repo)
	if err == nil && w.Holds(fp, now, weeklyProbeBudget) {
		return "the weekly draft probe is on it"
	}
	return ""
}

// ResumeWeeklyProbe is the owner's: it clears the pause, only when no sealed copy is
// kept for 2009 (cmd/draft-probe -mode weekly-resume). No CDC contact.
func ResumeWeeklyProbe(ctx context.Context, rc RuntimeConfig, path string) (store.CDCDraftProbeState, error) {
	repo, ok := rc.Store.(store.ManagedRepository)
	if !ok {
		return store.CDCDraftProbeState{}, errors.New("the database is needed")
	}
	fp, err := weeklyIdentityFn(ctx, rc, path, weeklyProbeAccount)
	if err != nil {
		return store.CDCDraftProbeState{}, err
	}
	if probeSealedKept(ctx, rc.Store, fp) {
		return store.CDCDraftProbeState{}, errors.New("a sealed copy on " + weeklyProbeAccount + " is not put back: run -mode restore first")
	}
	if err := store.ResumeCDCDraftProbe(ctx, repo); err != nil {
		return store.CDCDraftProbeState{}, err
	}
	return store.LoadCDCDraftProbe(ctx, repo)
}

// WeeklyProbeStatus reads the record (cmd/draft-probe -mode weekly-status).
func WeeklyProbeStatus(ctx context.Context, rc RuntimeConfig) (store.CDCDraftProbeState, error) {
	repo, ok := rc.Store.(store.ManagedRepository)
	if !ok {
		return store.CDCDraftProbeState{}, errors.New("the database is needed")
	}
	return store.LoadCDCDraftProbe(ctx, repo)
}
