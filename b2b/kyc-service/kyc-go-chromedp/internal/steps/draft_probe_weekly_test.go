package steps

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Phase B2 guard (owner H13, ERRATA M13; 2026-12-07): the weekly run never probes 9899
// (Normal): its occupation drafts close "Submit Asset Class" and break its nightly page
// 62 check. Refused before any CDC visit, by the runner and by the probe itself, with
// KYC_CDC_DRAFT_PROBE_RUN unset: the weekly run is automated by its context alone.
func TestWeeklyProbeNeverRuns9899(t *testing.T) {
	t.Setenv("KYC_CDC_DRAFT_PROBE", "on")
	t.Setenv("KYC_CDC_DRAFT_PROBE_RUN", "")
	ctx := context.Background()
	if weeklyProbeAccount != "2009" {
		t.Fatalf("the weekly account is %s", weeklyProbeAccount)
	}
	st := store.NewMemory()
	var repo store.ManagedRepository = st
	h := newWeeklyHarness(t, newFakeProbe(), "fp9899")
	if ok, err := store.ClaimCDCDraftProbe(ctx, repo, tuesday11, mustSlot(t), "fp9899"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	runWeeklyProbe(ctx, RuntimeConfig{Store: st, TestAccountSealer: probeSealer(t)}, repo, "", "9899", "fp9899", tuesday11)
	rec, _ := store.LoadCDCDraftProbe(ctx, repo)
	if h.calls != 0 || rec.Status != store.DraftProbeFailed || !strings.Contains(rec.Note, "2009 only") {
		t.Fatalf("9899 reached the probe: %d calls, %+v", h.calls, rec)
	}
	for _, mode := range []string{"probe", "restore", "read", "snapshot"} {
		if _, err := DraftProbe(withAutomatedProbe(ctx), RuntimeConfig{}, "", "9899", mode, nil); err == nil || !strings.Contains(err.Error(), "by hand") {
			t.Fatalf("weekly %s on 9899: %v", mode, err)
		}
	}
	// Unattended, never past a closed "Submit Asset Class", even with the hand run's
	// KYC_CDC_DRAFT_PROBE_CLOSED=continue in the environment.
	t.Setenv("KYC_CDC_DRAFT_PROBE_CLOSED", "continue")
	f := newFakeProbe()
	f.closesHub = true
	err := runProbe(withAutomatedProbe(ctx), store.NewMemory(), probeSealer(t), f, "2009", "fp", []ProbeTrigger{trig(t, "occupation:P013"), trig(t, "fatca:Y")}, &ProbeReport{})
	if !errors.Is(err, errProbeHubClosed) || strings.Contains(strings.Join(f.drafts, " "), "P55_USA_PERSON") {
		t.Fatalf("an unattended run went past the closed button: %v %v", err, f.drafts)
	}
}

// The weekly triggers draft on pages 54 and 55 only; the tab's guard refuses pages 50,
// 113, 62 and 86 whatever the request, and Submit, Proceed and Submit_Update anywhere.
func TestWeeklyProbeNeverTouchesProtectedPages(t *testing.T) {
	triggers, err := weeklyTriggers()
	if err != nil || len(triggers) != len(weeklyProbeTriggers) {
		t.Fatal(triggers, err)
	}
	for _, tr := range triggers {
		if !weeklyProbePages[tr.Page] || !draftGuard.allows(tr.Page, draftRequestFor(tr.Page)) {
			t.Errorf("trigger %+v", tr)
		}
	}
	for _, p := range probeItems {
		if !weeklyProbePages[p.Page] {
			t.Errorf("a trigger name drafts on page %s", p.Page)
		}
	}
	for _, page := range []string{"50", "113", "62", "86"} {
		if _, listed := draftGuard[page]; listed {
			t.Errorf("the guard lists page %s", page)
		}
	}
	for _, page := range []string{"50", "52", "54", "55", "56", "62", "86", "113"} {
		for _, req := range []string{"Submit", "Proceed", "Submit_Update", "Update", "Save", "Draft", "Proceed_mobile", "Next_profession", "Next_FATCA", "Save_as_Draft"} {
			if draftGuard.allows(page, req) {
				t.Errorf("the guard allows %s on %s", req, page)
			}
		}
	}
}

// draftRequestFor: one Save As Draft the guard lists for the page.
func draftRequestFor(page string) string {
	for r := range draftGuard[page] {
		return r
	}
	return ""
}

// HOSTED_ROADMAP Step 5.1: a draft not put back pauses the weekly runs and emails the
// owner; the walk skips the account; the worker's next start puts it back first; the
// runs stay paused until the owner resumes them.
func TestWeeklyProbeNotRestoredPausesUntilTheOwnerResumes(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	var repo store.ManagedRepository = st
	f := newFakeProbe()
	f.failRestore = true
	h := newWeeklyHarness(t, f, "fp2009")
	rc := RuntimeConfig{Store: st, TestAccountSealer: probeSealer(t)}

	weeklyProbeTick(ctx, rc, repo, "", mustSlot(t), tuesday11)
	rec, _ := store.LoadCDCDraftProbe(ctx, repo)
	if rec.Status != store.DraftProbeNotRestored || rec.Paused == "" || rec.Restored != "failed" {
		t.Fatalf("record %+v", rec)
	}
	if len(h.subjects) != 1 || !strings.Contains(h.subjects[0], "is paused") || !strings.Contains(h.texts[0], "weekly-resume") {
		t.Fatalf("the owner's email: %v", h.subjects)
	}
	if !probeSealedKept(ctx, st, "fp2009") || probeHolds(ctx, st, "fp2009", tuesday11.Add(24*time.Hour)) == "" {
		t.Fatal("the account is not held")
	}
	// Paused: next week's slot starts nothing.
	nextWeek := tuesday11.Add(7 * 24 * time.Hour)
	weeklyProbeTick(ctx, rc, repo, "", mustSlot(t), nextWeek)
	if h.calls != 1 {
		t.Fatal("a paused probe ran")
	}
	// The owner cannot resume while a draft may be left.
	if _, err := ResumeWeeklyProbe(ctx, rc, ""); err == nil {
		t.Fatal("resumed with a sealed copy kept")
	}
	// A restart: the sealed copy is put back before anything else.
	f.failRestore = false
	weeklyProbeStart(ctx, rc, repo, "", nextWeek)
	if probeSealedKept(ctx, st, "fp2009") || f.saved["54.4"]["P54_ZAKAT_STATUS"] != "7" {
		t.Fatalf("not put back at the start: %v", f.saved["54.4"])
	}
	weeklyProbeTick(ctx, rc, repo, "", mustSlot(t), nextWeek.Add(time.Minute))
	if h.calls != 2 { // the start's restore, and still paused
		t.Fatalf("%d calls", h.calls)
	}
	if rec, err := ResumeWeeklyProbe(ctx, rc, ""); err != nil || rec.Paused != "" {
		t.Fatal(rec, err)
	}
	weeklyProbeTick(ctx, rc, repo, "", mustSlot(t), nextWeek.Add(2*time.Minute))
	if rec, _ := store.LoadCDCDraftProbe(ctx, repo); h.calls != 3 || rec.Week != "2026-W51" || rec.Restored != "equal" {
		t.Fatalf("after the resume: %d calls, %+v", h.calls, rec)
	}
}

// A run the worker stopped in the middle is marked at the next start, and its sealed
// copy put back; a failed restore there pauses and emails.
func TestWeeklyProbeStartRecoversAStoppedRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	var repo store.ManagedRepository = st
	f := newFakeProbe()
	h := newWeeklyHarness(t, f, "fp2009")
	rc := RuntimeConfig{Store: st, TestAccountSealer: probeSealer(t)}
	base, _, err := probeReadAll(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := store.ClaimCDCDraftProbe(ctx, repo, tuesday11, mustSlot(t), "fp2009"); !ok {
		t.Fatal("no claim")
	}
	if err := savePending(ctx, st, rc.TestAccountSealer, "fp2009", base, []string{"54.4"}); err != nil {
		t.Fatal(err)
	}
	f.saved["54.4"]["P54_ZAKAT_STATUS"] = "6" // the draft the stopped run left
	f.failRestore, f.drafts = true, []string{"x"}
	weeklyProbeStart(ctx, rc, repo, "", tuesday11.Add(time.Hour))
	rec, _ := store.LoadCDCDraftProbe(ctx, repo)
	if rec.Status != store.DraftProbeFailed || !strings.Contains(rec.Note, "stopped") || rec.Paused == "" || len(h.subjects) != 1 {
		t.Fatalf("record %+v, emails %v", rec, h.subjects)
	}
	f.failRestore = false
	weeklyProbeStart(ctx, rc, repo, "", tuesday11.Add(2*time.Hour))
	if f.saved["54.4"]["P54_ZAKAT_STATUS"] != "7" || probeSealedKept(ctx, st, "fp2009") {
		t.Fatalf("not put back: %v", f.saved["54.4"])
	}
}

// The nightly walk skips an account the probe holds: its pages show the probe's
// draft, which the walk would record as CDC's change.
func TestWalkSkipsAnAccountTheDraftProbeHolds(t *testing.T) {
	ctx := context.Background()
	n := newWalkNight(t, nil)
	fpB := store.TestIdentityFingerprint("0000000000002")
	if err := savePending(ctx, n.rc.Store, probeSealer(t), fpB, probeBaseline{"54.4": {}}, []string{"54.4"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := walkAccounts(ctx, n.rc, n.file, n.all()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(n.walked, []string{"a", "c"}) {
		t.Fatalf("walked %v with b's draft kept", n.walked)
	}
	_ = clearPending(ctx, n.rc.Store, fpB)
	// Inside a weekly run's budget, the account it holds is skipped too.
	repo := n.rc.Store.(store.ManagedRepository)
	now := time.Now()
	slot := store.DraftProbeSlot{Day: now.In(pakistanTime()).Weekday(), Minute: 0, Window: 24 * time.Hour}
	if ok, err := store.ClaimCDCDraftProbe(ctx, repo, now, slot, store.TestIdentityFingerprint("0000000000003")); err != nil || !ok {
		t.Fatal(ok, err)
	}
	n.walked = nil
	if _, _, err := walkAccounts(ctx, n.rc, n.file, n.all()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(n.walked, []string{"a", "b"}) {
		t.Fatalf("walked %v during c's weekly run", n.walked)
	}
}

// The weekly run waits for the nightly walk: running (inside its budget), a retry
// booked, or an account's own try booked around now. A walk the worker stopped
// (RUNNING all day) does not hold the week.
func TestWeeklyProbeWaitsForTheWalk(t *testing.T) {
	ctx := context.Background()
	at := func(h, m int) time.Time {
		return time.Date(2026, 12, 8, h, m, 0, 0, pakistanTime())
	}
	for _, c := range []struct {
		name  string
		state store.CDCWalkState
		now   time.Time
		busy  bool
	}{
		{"nothing today", store.CDCWalkState{Day: "2026-12-07", Status: "COMPLETED"}, at(11, 5), false},
		{"running at 05:00", store.CDCWalkState{Day: "2026-12-08", Status: "RUNNING"}, at(5, 0), true},
		{"left running by a stop", store.CDCWalkState{Day: "2026-12-08", Status: "RUNNING"}, at(11, 5), false},
		{"its retry running", store.CDCWalkState{Day: "2026-12-08", Status: "RUNNING", RetryAt: at(10, 30)}, at(11, 5), true},
		{"a retry booked soon", store.CDCWalkState{Day: "2026-12-08", Status: "RETRY", RetryAt: at(11, 40)}, at(11, 5), true},
		{"a retry booked late", store.CDCWalkState{Day: "2026-12-08", Status: "RETRY", RetryAt: at(16, 0)}, at(11, 5), false},
		{"an account's try around now", store.CDCWalkState{Day: "2026-12-08", Status: "COMPLETED", Skipped: map[string]time.Time{"x": at(11, 20)}}, at(11, 5), true},
		{"an account's try this evening", store.CDCWalkState{Day: "2026-12-08", Status: "COMPLETED", Skipped: map[string]time.Time{"x": at(17, 0)}}, at(11, 5), false},
	} {
		st := store.NewMemory()
		raw, _ := json.Marshal(c.state)
		_ = st.ManagedUpdate(ctx, "cdc:readonly-walk", func(r *json.RawMessage) error { *r = raw; return nil })
		if got := walkBusy(ctx, st, c.now) != ""; got != c.busy {
			t.Errorf("%s: busy %v", c.name, got)
		}
	}
}

// KYC_CDC_DRAFT_PROBE_WEEKLY: a weekday and a day-time start; the window ends by 18:00.
func TestWeeklyProbeSlot(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	s, err := WeeklyProbeSlot(env(""))
	if err != nil || s.Day != time.Tuesday || s.Minute != 11*60 || s.Window != 4*time.Hour {
		t.Fatal(s, err)
	}
	if s, err := WeeklyProbeSlot(env("wed 09:30")); err != nil || s.Day != time.Wednesday || s.Minute != 9*60+30 {
		t.Fatal(s, err)
	}
	// O11 (owner, 2026-12-07): "Tue@11:00", with no space, is the env file's form; the
	// spaced form is read the same.
	for _, same := range []string{"Tue@11:00", "tue@11:00", "Tue 11:00"} {
		if got, err := WeeklyProbeSlot(env(same)); err != nil || got != s {
			t.Errorf("%q: %+v %v", same, got, err)
		}
	}
	if s, err := WeeklyProbeSlot(env("wed@09:30")); err != nil || s.Day != time.Wednesday || s.Minute != 9*60+30 {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"Tue 22:00", "Tue 03:00", "Tue 14:00", "Tuesday 11:00", "Tue 11", "11:00", "Tue 11:61", "every day",
		"Tue@22:00", "Tue@@11:00", "@11:00", "Tue@", "Tue@11"} {
		if _, err := WeeklyProbeSlot(env(bad)); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	// The env file's own value: no space (bash `source ~/kyc.env` would run "11:00"), and
	// it is the default.
	raw, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	value, found := "", false
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "KYC_CDC_DRAFT_PROBE_WEEKLY="); ok {
			value, found = v, true
		}
	}
	if got, err := WeeklyProbeSlot(env(value)); !found || strings.ContainsAny(value, " \t") || err != nil || got != s0(t) {
		t.Fatalf(".env.example has KYC_CDC_DRAFT_PROBE_WEEKLY=%q (%v)", value, err)
	}
}

// s0 is the default slot.
func s0(t *testing.T) store.DraftProbeSlot { return mustSlot(t) }

// O10 (owner, 2026-12-07): a sealed copy a stopped run left on 2009 is put back at
// kyc-worker's start with KYC_CDC_DRAFT_PROBE off, so turning the flag off after a
// mid-draft stop still gives the account back. Only the restore: with the flag off the
// probe refuses every other mode, and a run marked as the start's is still 2009 only.
func TestStartupRestoreRunsWithTheFlagOff(t *testing.T) {
	t.Setenv("KYC_CDC_DRAFT_PROBE", "")
	t.Setenv("KYC_CDC_DRAFT_PROBE_RUN", "")
	if ProbeEnabled() {
		t.Fatal("on")
	}
	ctx := context.Background()
	st := store.NewMemory()
	var repo store.ManagedRepository = st
	f := newFakeProbe()
	h := newWeeklyHarness(t, f, "fp2009")
	inner := weeklyProbeFn
	weeklyProbeFn = func(ctx context.Context, rc RuntimeConfig, path, last4, mode string, tr []ProbeTrigger) (*ProbeReport, error) {
		if !startupRestore(ctx) || !probeAutomatedRun(ctx) || mode != "restore" || last4 != "2009" {
			t.Errorf("not the start's restore: %s %s", last4, mode)
		}
		return inner(ctx, rc, path, last4, mode, tr)
	}
	rc := RuntimeConfig{Store: st, TestAccountSealer: probeSealer(t)}
	// Nothing kept: no CDC contact.
	RestorePendingDraftProbe(ctx, rc, "")
	if h.calls != 0 {
		t.Fatal("contacted CDC with nothing kept")
	}
	base, _, err := probeReadAll(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if err := savePending(ctx, st, rc.TestAccountSealer, "fp2009", base, []string{"54.4"}); err != nil {
		t.Fatal(err)
	}
	f.saved["54.4"]["P54_ZAKAT_STATUS"] = "6" // the draft the stopped run left
	// No vault key: nothing can be opened, nothing is tried.
	RestorePendingDraftProbe(ctx, RuntimeConfig{Store: st}, "")
	if h.calls != 0 {
		t.Fatal("tried without the vault key")
	}
	RestorePendingDraftProbe(ctx, rc, "")
	rec, _ := store.LoadCDCDraftProbe(ctx, repo)
	if h.calls != 1 || f.saved["54.4"]["P54_ZAKAT_STATUS"] != "7" || probeSealedKept(ctx, st, "fp2009") || rec.Paused != "" || len(h.subjects) != 0 {
		t.Fatalf("not restored with the flag off: %d calls, %v, %+v, %v", h.calls, f.saved["54.4"], rec, h.subjects)
	}
	// The probe itself, with the flag off: the start's restore passes the gate (it
	// fails later, at the account lookup, with no store here); nothing else does.
	start := withStartupRestore(withAutomatedProbe(ctx))
	if _, err := DraftProbe(start, RuntimeConfig{}, "", "2009", "restore", nil); err == nil || strings.Contains(err.Error(), "off:") {
		t.Fatalf("the start's restore was stopped by the flag: %v", err)
	}
	for _, c := range []struct {
		ctx         context.Context
		last4, mode string
		want        string
	}{
		{start, "2009", "probe", "off:"}, {start, "2009", "read", "off:"}, {withAutomatedProbe(ctx), "2009", "restore", "off:"},
		{ctx, "2009", "restore", "off:"}, {start, "9899", "restore", "by hand"},
	} {
		if _, err := DraftProbe(c.ctx, RuntimeConfig{}, "", c.last4, c.mode, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v, want %q", c.last4, c.mode, err, c.want)
		}
	}
}

// The weekly runner is off without the database and the vault key, and the worker
// starts it only with KYC_CDC_DRAFT_PROBE=on.
func TestWeeklyProbeNeedsTheFlagTheDatabaseAndTheKey(t *testing.T) {
	t.Setenv("KYC_CDC_DRAFT_PROBE", "")
	if ProbeEnabled() {
		t.Fatal("on by default")
	}
	h := newWeeklyHarness(t, newFakeProbe(), "fp2009")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	RunWeeklyDraftProbe(ctx, RuntimeConfig{Store: store.NewMemory()}, "") // no key: returns at once
	if h.calls != 0 {
		t.Fatal("ran without the vault key")
	}
	// The goroutine no longer restores: the start did, before it (O10).
	st := store.NewMemory()
	if err := savePending(context.Background(), st, probeSealer(t), "fp2009", probeBaseline{"54.4": {}}, []string{"54.4"}); err != nil {
		t.Fatal(err)
	}
	RunWeeklyDraftProbe(ctx, RuntimeConfig{Store: st, TestAccountSealer: probeSealer(t)}, "")
	if h.calls != 0 {
		t.Fatal("the weekly goroutine restored: that is the start's, before the lanes")
	}
	raw, err := os.ReadFile("../../cmd/worker/main.go")
	src := string(raw)
	gate, start := strings.Index(src, "if steps.ProbeEnabled() {"), strings.Index(src, "go steps.RunWeeklyDraftProbe(")
	if err != nil || gate < 0 || start < gate || strings.Count(src, "RunWeeklyDraftProbe(") != 1 {
		t.Fatal("kyc-worker does not start the weekly run behind KYC_CDC_DRAFT_PROBE")
	}
	// The restore at start: once, synchronous (no go), outside the flag's gate, before
	// the job lanes (StartRuntime) and before the walk.
	restore := strings.Index(src, "\tsteps.RestorePendingDraftProbe(")
	lanes, walk := strings.Index(src, "steps.StartRuntime("), strings.Index(src, "go steps.RunDailyCDCWalk(")
	if restore < 0 || strings.Count(src, "RestorePendingDraftProbe(") != 1 || strings.Contains(src, "go steps.RestorePendingDraftProbe(") ||
		restore > lanes || restore > walk || restore > gate {
		t.Fatal("kyc-worker does not restore a kept copy before its lanes, whatever the flag")
	}
}
