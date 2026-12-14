package opshold

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type mailbox struct {
	mu   sync.Mutex
	sent []string // subject + "\n" + text
	fail bool
}

func (m *mailbox) send(_ context.Context, subject, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("resend down")
	}
	m.sent = append(m.sent, subject+"\n"+text)
	return nil
}

func (m *mailbox) subjects() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, s := range m.sent {
		out = append(out, strings.SplitN(s, "\n", 2)[0])
	}
	return out
}

type rig struct {
	t    *testing.T
	st   *store.Memory
	c    *clock
	mail *mailbox
	loop *Loop
	ctx  context.Context
	n    int
}

func newRig(t *testing.T) *rig {
	c := &clock{t: time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)}
	st := store.NewMemory()
	st.SetClock(c.now)
	mb := &mailbox{}
	r := &rig{t: t, st: st, c: c, mail: mb, ctx: context.Background()}
	r.loop = &Loop{Store: st, Send: mb.send, Now: c.now, Build: "build-a", Logf: func(string, ...any) {}}
	_ = update(r.ctx, st, keyWorker, func(w *WorkerState) error { w.Build = "build-b"; return nil }) // a later deploy runs
	return r
}

// hold makes one held submission with spec (claimed, then held as the worker does).
func (r *rig) hold(spec store.OpsHoldSpec) store.Job {
	r.t.Helper()
	r.n++
	a, err := r.st.CreateApplication(r.ctx, store.Application{Tenant: "PARTNER", CNIC: "42101000000" + string(rune('0'+r.n/10)) + string(rune('0'+r.n%10)), BrokerCode: "00208"})
	if err != nil {
		r.t.Fatal(err)
	}
	j, _ := r.st.EnqueueJob(r.ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: SubmissionStep, Payload: []byte(`{"declaration_accepted":true}`)})
	_ = r.st.SetJobResult(r.ctx, j.ID, `{"ok":false,"sub_step":"submission","phase":"personal","completed":["status_check"],"held_for_ops":true,"fault":"x","section":"personal","problems":[{"section":"personal","message":"cgp validation 52/Proceed_mobile: Mailing Address Province must be filled"}]}`)
	c, _ := r.st.ClaimJobFor(r.ctx, "w", []string{SubmissionStep})
	if c == nil || c.ID != j.ID {
		r.t.Fatal("claim")
	}
	if spec.Build == "" {
		spec.Build = "build-a"
	}
	if ok, err := r.st.HoldClaimedOpsJob(r.ctx, j.ID, "w", c.Attempts, spec); err != nil || !ok {
		r.t.Fatal("hold", err)
	}
	return j
}

func province() store.OpsHoldSpec {
	return spec(FaultPyPSXField, "52", "mailing_province", "submission: action required in personal: cgp validation 52/Proceed_mobile: Mailing Address Province must be filled (CNIC 4210100000011, a@b.com)")
}

func TestClassify(t *testing.T) {
	sub := store.Job{Step: SubmissionStep}
	refusal := func(label string) error {
		return errors.New("submission: action required in personal: " + cgp.NewValidationError("52", "Proceed_mobile", []string{label}).Error())
	}
	for _, tc := range []struct {
		name    string
		job     store.Job
		attempt int
		err     error
		fault   string // "" = not held
		retry   bool
	}{
		{"a stop the submission names", sub, 1, &HoldError{Fault: FaultInternal, Section: "asset_class", Reason: "x"}, FaultInternal, false},
		{"pyPSX's question refused", sub, 1, refusal("Mailing Address Province must be filled"), FaultPyPSXField, false},
		{"the person's question refused", sub, 1, refusal("Mailing Address City must be filled"), "", false},
		{"a panic", sub, 1, errors.New("worker panic: assignment to entry in nil map"), FaultPanic, false},
		{"unclassified, second try", sub, 2, errors.New("boom"), "", false},
		{"unclassified, third try", sub, 3, errors.New("boom"), FaultUnclassified, false},
		{"CDC down, not the last try", sub, 7, &cgp.UnavailableError{}, "", false},
		{"CDC down, the last try", sub, 8, &cgp.UnavailableError{}, FaultCDCDown, true},
		{"a person's document", sub, 1, errors.New("submission: action required in documents: CDC requires CNIC Back"), "", false},
		{"another step", store.Job{Step: "personal"}, 8, errors.New("worker panic: x"), "", false},
	} {
		got, ok := Classify(tc.job, tc.attempt, 8, tc.err)
		if (tc.fault != "") != ok || got.Fault != tc.fault || got.AutoRetry != tc.retry {
			t.Errorf("%s: held=%v %+v", tc.name, ok, got)
		}
	}
	if got, _ := Classify(sub, 1, 8, refusal("Mailing Address Province must be filled")); got.Signature != "pypsx_filled_field|52|mailing_province" {
		t.Errorf("signature %q", got.Signature)
	}
	if !QuietInPartnerLog(SubmissionStep, errlog.PyPSXFault) || QuietInPartnerLog("personal", errlog.PyPSXFault) || QuietInPartnerLog(SubmissionStep, errlog.CDCDown) {
		t.Error("QuietInPartnerLog")
	}
}

// Guardrail 1 of D6: the breaker pauses the submission lane only.
func TestPauserPausesOnlyTheSubmissionLane(t *testing.T) {
	r := newRig(t)
	_ = update(r.ctx, r.st, keyBreaker, func(b *BreakerState) error { b.Tripped = true; return nil })
	p := &Pauser{Store: r.st}
	if !p.Paused(r.ctx, []string{SubmissionStep}) {
		t.Fatal("the submission lane runs while tripped")
	}
	for _, steps := range [][]string{{StatusScanStep}, {"identity"}, {"signup"}, {"schema"}, {"personal"}, nil, {SubmissionStep, "x"}} {
		if p.Paused(r.ctx, steps) {
			t.Fatalf("lane %v paused", steps)
		}
	}
}

func TestLoopTellsEachHoldOnce(t *testing.T) {
	r := newRig(t)
	j := r.hold(province())
	r.loop.Tick(r.ctx)
	r.loop.Tick(r.ctx)
	got := r.mail.subjects()
	if len(got) != 1 || !strings.Contains(got[0], "submission held for pyPSX") {
		t.Fatalf("emails %v", got)
	}
	body := r.mail.sent[0]
	if strings.Contains(body, "4210100000011") || strings.Contains(body, "a@b.com") || strings.Contains(body, "Mailing Address Province") && !strings.Contains(body, "cgp validation") {
		t.Fatalf("email carries personal data: %s", body)
	}
	for _, want := range []string{j.ID, "replay " + j.ID, "--by", "submitting"} {
		if !strings.Contains(body, want) {
			t.Fatalf("email lacks %q: %s", want, body)
		}
	}
	audit, _ := r.st.ListOpsAudit(r.ctx, j.ID, 10)
	if len(audit) != 1 || audit[0].Action != "held" {
		t.Fatalf("audit %+v", audit)
	}
}

// An email that could not go is told again on the next tick.
func TestLoopRetriesAnUnsentAlert(t *testing.T) {
	r := newRig(t)
	r.hold(province())
	r.mail.fail = true
	r.loop.Tick(r.ctx)
	r.mail.fail = false
	r.loop.Tick(r.ctx)
	if got := r.mail.subjects(); len(got) != 1 {
		t.Fatalf("emails %v", got)
	}
}

// D6 + guardrail 3: three holds of one signature in an hour trip the breaker with one email;
// holds while it stays tripped are folded into it.
func TestLoopBreakerTripsAtThreeAndCoalesces(t *testing.T) {
	r := newRig(t)
	r.hold(province())
	r.hold(province())
	r.loop.Tick(r.ctx) // two holds: two emails, no breaker
	if got := r.mail.subjects(); len(got) != 2 {
		t.Fatalf("emails %v", got)
	}
	r.c.add(10 * time.Minute)
	r.hold(province())
	r.loop.Tick(r.ctx)
	got := r.mail.subjects()
	if len(got) != 3 || !strings.Contains(got[2], "submissions paused") {
		t.Fatalf("emails %v", got)
	}
	if !strings.Contains(r.mail.sent[2], "breaker-clear --by") {
		t.Fatalf("the breaker email does not say how to clear it: %s", r.mail.sent[2])
	}
	b, _ := Breaker(r.ctx, r.st)
	if !b.Tripped || b.Signature != "pypsx_filled_field|52|mailing_province" || len(b.Jobs) != 3 {
		t.Fatalf("breaker %+v", b)
	}
	r.hold(spec(FaultPanic, "", "", "worker panic: x")) // another cause, while tripped
	r.hold(province())
	r.loop.Tick(r.ctx)
	if got := r.mail.subjects(); len(got) != 3 {
		t.Fatalf("a burst while tripped was emailed: %v", got)
	}
	if b, _ := Breaker(r.ctx, r.st); b.Suppressed != 2 {
		t.Fatalf("suppressed %d", b.Suppressed)
	}
	list, _ := Service{Store: r.st, Now: r.c.now}.List(r.ctx)
	if len(list) != 5 || !list[4].Coalesced || list[0].Coalesced {
		t.Fatalf("list %+v", list)
	}
}

// Three of one signature in one tick: one breaker email, none one by one.
func TestLoopBurstInOneTickIsOneEmail(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 4; i++ {
		r.hold(province())
	}
	r.loop.Tick(r.ctx)
	if got := r.mail.subjects(); len(got) != 1 || !strings.Contains(got[0], "submissions paused") {
		t.Fatalf("emails %v", got)
	}
}

// Holds counted before a clear never trip the breaker again; the clear needs a name and why.
func TestClearBreaker(t *testing.T) {
	r := newRig(t)
	svc := Service{Store: r.st, Now: r.c.now}
	for i := 0; i < 3; i++ {
		r.hold(province())
	}
	r.loop.Tick(r.ctx)
	if _, err := svc.ClearBreaker(r.ctx, "", ""); !errors.Is(err, ErrWho) {
		t.Fatalf("cleared with no name: %v", err)
	}
	r.c.add(time.Minute)
	b, err := svc.ClearBreaker(r.ctx, "sadiq", "province wait fixed in abc123")
	if err != nil || b.Tripped || b.ClearedBy != "sadiq" {
		t.Fatalf("clear %+v %v", b, err)
	}
	if _, err := svc.ClearBreaker(r.ctx, "sadiq", "again"); err == nil {
		t.Fatal("cleared twice")
	}
	r.c.add(time.Minute)
	r.hold(province()) // one more after the clear: one, not four
	r.loop.Tick(r.ctx)
	if b, _ := Breaker(r.ctx, r.st); b.Tripped {
		t.Fatal("old holds tripped it again")
	}
	if p := (&Pauser{Store: r.st}); p.Paused(r.ctx, []string{SubmissionStep}) {
		t.Fatal("the lane stays paused after the clear")
	}
	audit, _ := r.st.ListOpsAudit(r.ctx, "", 50)
	found := false
	for _, a := range audit {
		found = found || (a.Action == "breaker_cleared" && a.Operator == "sadiq")
	}
	if !found {
		t.Fatalf("audit %+v", audit)
	}
}

// D1: CDC not answering is tried every 30 minutes for 24 hours from the first hold, then
// stays held; D7: escalated at 24 hours. Never while the breaker is tripped.
func TestLoopAutomaticRetries(t *testing.T) {
	r := newRig(t)
	s := spec(FaultCDCDown, "", "", "CDC did not answer")
	s.AutoRetry, s.RetryEvery, s.RetryFor = true, AutoRetryEvery, AutoRetryFor
	j := r.hold(s)
	r.loop.Tick(r.ctx)
	r.c.add(29 * time.Minute)
	r.loop.Tick(r.ctx)
	if h, _ := r.st.GetOpsHold(r.ctx, j.ID); h.Status != store.JobWaitingPyPSX {
		t.Fatal("retried early")
	}
	r.c.add(time.Minute)
	r.loop.Tick(r.ctx)
	if h, _ := r.st.GetOpsHold(r.ctx, j.ID); h.Status != store.JobRetry {
		t.Fatalf("not retried at 30 minutes: %s", h.Status)
	}
	// The retry fails again, 23 hours 40 minutes after the first hold: one more try planned.
	r.c.add(23*time.Hour + 10*time.Minute)
	c, _ := r.st.ClaimJobFor(r.ctx, "w", []string{SubmissionStep})
	_, _ = r.st.HoldClaimedOpsJob(r.ctx, j.ID, "w", c.Attempts, s)
	if h, _ := r.st.GetOpsHold(r.ctx, j.ID); h.RetryAt == nil {
		t.Fatal("no retry planned inside the 24 hours")
	}
	// Past 24 hours: held for the team, no more tries, escalated.
	r.c.add(31 * time.Minute)
	r.loop.Tick(r.ctx)
	c, _ = r.st.ClaimJobFor(r.ctx, "w", []string{SubmissionStep})
	_, _ = r.st.HoldClaimedOpsJob(r.ctx, j.ID, "w", c.Attempts, s)
	h, _ := r.st.GetOpsHold(r.ctx, j.ID)
	if h.RetryAt != nil || h.Status != store.JobWaitingPyPSX {
		t.Fatalf("still retrying after 24 hours: %+v", h)
	}
	if !h.HeldAt.Equal(time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("the first hold's time moved: %s", h.HeldAt)
	}
	r.c.add(time.Minute)
	r.loop.Tick(r.ctx)
	got := strings.Join(r.mail.subjects(), " | ")
	if !strings.Contains(got, "ESCALATION") {
		t.Fatalf("not escalated: %s", got)
	}
	audit, _ := r.st.ListOpsAudit(r.ctx, j.ID, 50)
	retries := 0
	for _, a := range audit {
		if a.Action == "auto_retry" {
			retries++
		}
	}
	if retries < 2 {
		t.Fatalf("automatic retries in the audit: %d", retries)
	}
}

func TestLoopNoRetryWhileBreakerTripped(t *testing.T) {
	r := newRig(t)
	s := spec(FaultCDCDown, "", "", "CDC did not answer")
	s.AutoRetry, s.RetryEvery, s.RetryFor = true, AutoRetryEvery, AutoRetryFor
	j := r.hold(s)
	_ = update(r.ctx, r.st, keyBreaker, func(b *BreakerState) error { b.Tripped = true; return nil })
	r.c.add(time.Hour)
	r.loop.Tick(r.ctx)
	if h, _ := r.st.GetOpsHold(r.ctx, j.ID); h.Status != store.JobWaitingPyPSX {
		t.Fatal("retried while the breaker was tripped")
	}
}

// D7: a reminder at 4 hours, an escalation at 24 hours and every 24 hours after; one digest
// each time, never a hand-back to the person.
func TestLoopRemindsAndEscalates(t *testing.T) {
	r := newRig(t)
	j := r.hold(province())
	r.loop.Tick(r.ctx)
	r.c.add(3*time.Hour + 59*time.Minute)
	r.loop.Tick(r.ctx)
	if n := len(r.mail.sent); n != 1 {
		t.Fatalf("reminded early: %v", r.mail.subjects())
	}
	r.c.add(time.Minute)
	r.loop.Tick(r.ctx)
	r.loop.Tick(r.ctx)
	if got := r.mail.subjects(); len(got) != 2 || !strings.Contains(got[1], "over 4 hours") {
		t.Fatalf("emails %v", got)
	}
	r.c.add(20 * time.Hour)
	r.loop.Tick(r.ctx)
	r.c.add(23 * time.Hour)
	r.loop.Tick(r.ctx)
	r.c.add(time.Hour)
	r.loop.Tick(r.ctx)
	got := r.mail.subjects()
	if len(got) != 4 || !strings.Contains(got[2], "ESCALATION") || !strings.Contains(got[3], "ESCALATION") {
		t.Fatalf("emails %v", got)
	}
	if h, _ := r.st.GetOpsHold(r.ctx, j.ID); h.Status != store.JobWaitingPyPSX {
		t.Fatalf("handed back by itself: %s", h.Status)
	}
}

// D9: a replay reads CDC's home first. Not sent there: the submission runs again as a
// continuation (the old job id leads to it), pinned to no map, so it runs on today's.
func TestReplayReadsHomeFirstThenContinues(t *testing.T) {
	r := newRig(t)
	svc := Service{Store: r.st, Now: r.c.now}
	j := r.hold(province())
	res, err := svc.Replay(r.ctx, j.ID, "sadiq", "province wait fixed", false)
	if err != nil {
		t.Fatal(err)
	}
	check, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, res.CheckJobID)
	if check.Step != StatusScanStep || !strings.Contains(string(check.Payload), ReplayCheckSubStep) {
		t.Fatalf("check job %+v", check)
	}
	if _, err := svc.Replay(r.ctx, j.ID, "sadiq", "again", false); !errors.Is(err, ErrReplayPending) {
		t.Fatalf("second replay: %v", err)
	}
	r.loop.Tick(r.ctx) // the read is not done: nothing moves
	if h, _ := r.st.GetOpsHold(r.ctx, j.ID); h.Status != store.JobWaitingPyPSX {
		t.Fatal("moved before CDC was read")
	}
	completeCheck(t, r, check, false)
	r.loop.Tick(r.ctx)
	old, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, j.ID)
	var next struct {
		Next string `json:"next"`
		Job  string `json:"continuation_job_id"`
	}
	_ = json.Unmarshal([]byte(old.Result), &next)
	if old.Status != store.JobSuperseded || next.Next != "continuing" || next.Job == "" {
		t.Fatalf("old job %+v", old)
	}
	cont, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, next.Job)
	if cont.Status != store.JobPending || cont.CDCContinuationOf != j.ID || cont.CDCMapVersion != "" || string(cont.Payload) != `{"declaration_accepted":true}` {
		t.Fatalf("continuation %+v", cont)
	}
	audit, _ := r.st.ListOpsAudit(r.ctx, j.ID, 10)
	if len(audit) < 2 || audit[0].Action != "replay_continued" || audit[0].ContinuationJobID != cont.ID || audit[0].Operator != "sadiq" {
		t.Fatalf("audit %+v", audit)
	}
}

// CDC's home already shows it sent: the hold is closed and nothing is sent again.
func TestReplayFindsItSent(t *testing.T) {
	r := newRig(t)
	svc := Service{Store: r.st, Now: r.c.now}
	j := r.hold(province())
	res, _ := svc.Replay(r.ctx, j.ID, "sadiq", "fixed", false)
	check, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, res.CheckJobID)
	completeCheck(t, r, check, true)
	r.loop.Tick(r.ctx)
	jobs, _ := r.st.ListJobs(r.ctx, j.Tenant, j.ApplicationID)
	for _, x := range jobs {
		if x.Step == SubmissionStep && x.ID != j.ID {
			t.Fatal("a continuation was made for an application CDC already had")
		}
	}
	if got, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, j.ID); got.Status != store.JobCompleted {
		t.Fatalf("status %s", got.Status)
	}
}

// The read of CDC fails: the replay is forgotten, the job stays held, the team is told.
func TestReplayCheckFailedKeepsTheHold(t *testing.T) {
	r := newRig(t)
	svc := Service{Store: r.st, Now: r.c.now}
	j := r.hold(province())
	r.loop.Tick(r.ctx)
	res, _ := svc.Replay(r.ctx, j.ID, "sadiq", "fixed", false)
	c, _ := r.st.ClaimJobFor(r.ctx, "w", []string{StatusScanStep})
	if c == nil || c.ID != res.CheckJobID {
		t.Fatal("claim the check")
	}
	_, _ = r.st.FailClaimedJob(r.ctx, c.ID, "w", c.Attempts, "status_scan: CGP login failed", true, 0)
	r.loop.Tick(r.ctx)
	h, _ := r.st.GetOpsHold(r.ctx, j.ID)
	if h.Status != store.JobWaitingPyPSX || h.ReplayRequestedAt != nil {
		t.Fatalf("hold %+v", h)
	}
	if got := r.mail.subjects(); len(got) != 2 || !strings.Contains(got[1], "CDC's home not read") {
		t.Fatalf("emails %v", got)
	}
}

func TestReplayRefusals(t *testing.T) {
	r := newRig(t)
	svc := Service{Store: r.st, Now: r.c.now}
	j := r.hold(province())
	if _, err := svc.Replay(r.ctx, j.ID, "", "", false); !errors.Is(err, ErrWho) {
		t.Fatalf("no name: %v", err)
	}
	_ = update(r.ctx, r.st, keyWorker, func(w *WorkerState) error { w.Build = "build-a"; return nil }) // nothing deployed since
	if _, err := svc.Replay(r.ctx, j.ID, "sadiq", "fixed", false); !errors.Is(err, ErrSameBuild) {
		t.Fatalf("same build: %v", err)
	}
	_ = update(r.ctx, r.st, keyBreaker, func(b *BreakerState) error { b.Tripped = true; return nil })
	if _, err := svc.Replay(r.ctx, j.ID, "sadiq", "fixed", true); !errors.Is(err, ErrBreakerTripped) {
		t.Fatalf("breaker: %v", err)
	}
	_ = update(r.ctx, r.st, keyBreaker, func(b *BreakerState) error { b.Tripped = false; return nil })
	if _, err := svc.Replay(r.ctx, j.ID, "sadiq", "a CDC map row was wrong; the map is fixed in the database", true); err != nil {
		t.Fatalf("same build with a reason: %v", err)
	}
	audit, _ := r.st.ListOpsAudit(r.ctx, j.ID, 10)
	if len(audit) == 0 || !strings.HasPrefix(audit[0].Note, "same build build-a:") {
		t.Fatalf("audit %+v", audit)
	}
	if _, err := svc.Replay(r.ctx, "nope", "sadiq", "x", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown job: %v", err)
	}
}

// A newer submission of the application wins over a replay.
func TestReplayLosesToANewerSubmission(t *testing.T) {
	r := newRig(t)
	svc := Service{Store: r.st, Now: r.c.now}
	j := r.hold(province())
	res, _ := svc.Replay(r.ctx, j.ID, "sadiq", "fixed", false)
	newer, _ := r.st.EnqueueJob(r.ctx, store.Job{Tenant: j.Tenant, ApplicationID: j.ApplicationID, Step: SubmissionStep, Payload: []byte(`{}`)})
	check, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, res.CheckJobID)
	completeCheck(t, r, check, false)
	r.loop.Tick(r.ctx)
	old, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, j.ID)
	if old.Status != store.JobSuperseded {
		t.Fatalf("old %s", old.Status)
	}
	jobs, _ := r.st.ListJobs(r.ctx, j.Tenant, j.ApplicationID)
	n := 0
	for _, x := range jobs {
		if x.Step == SubmissionStep && x.Status == store.JobPending {
			n++
			if x.ID != newer.ID {
				t.Fatal("a continuation ran beside the newer submission")
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d pending submissions", n)
	}
}

// Release hands it back to the person as the failure it would have been: the normal path.
func TestReleaseToThePerson(t *testing.T) {
	r := newRig(t)
	svc := Service{Store: r.st, Now: r.c.now}
	j := r.hold(province())
	if err := svc.Release(r.ctx, j.ID, "", ""); !errors.Is(err, ErrWho) {
		t.Fatal(err)
	}
	if err := svc.Release(r.ctx, j.ID, "sadiq", "the person's own answer after all"); err != nil {
		t.Fatal(err)
	}
	got, _ := r.st.GetJob(r.ctx, j.Tenant, j.ApplicationID, j.ID)
	if got.Status != store.JobFailed || !strings.Contains(got.Result, `"action_required":true`) || strings.Contains(got.Result, "held_for_ops") {
		t.Fatalf("job %+v", got)
	}
	app, _ := r.st.GetApplication(r.ctx, j.Tenant, j.ApplicationID)
	if app.CurrentPage != "submission:action_required:personal" {
		t.Fatalf("page %q", app.CurrentPage)
	}
	if log, _ := r.st.ErrorsFor(r.ctx, j.Tenant, j.ApplicationID, time.Time{}, 0); len(log) != 1 || log[0].Outcome != store.OutcomeFailed {
		t.Fatalf("partner log %+v", log)
	}
	if err := svc.Release(r.ctx, j.ID, "sadiq", "twice"); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("released twice: %v", err)
	}
}

// Guardrail 1 of 2026-12-14: kyc-api's watchdog tells an outage once, and its end once.
func TestWatchdogOncePerOutage(t *testing.T) {
	r := newRig(t)
	mb := &mailbox{}
	d := &Watchdog{Store: r.st, Send: mb.send, Now: r.c.now, Logf: func(string, ...any) {}}
	a, _ := r.st.CreateApplication(r.ctx, store.Application{Tenant: "PARTNER", CNIC: "4210100000099"})
	_, _ = r.st.EnqueueJob(r.ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: SubmissionStep})
	_ = update(r.ctx, r.st, keyWorker, func(w *WorkerState) error { w.BeatAt = r.c.now(); return nil })
	r.c.add(14 * time.Minute)
	if d.Tick(r.ctx) {
		t.Fatal("an outage before 15 minutes")
	}
	r.c.add(2 * time.Minute)
	for i := 0; i < 5; i++ { // the worker's heartbeat is 16 minutes old: an outage, told once
		if !d.Tick(r.ctx) {
			t.Fatal("no outage")
		}
		r.c.add(time.Minute)
	}
	if got := mb.subjects(); len(got) != 1 || !strings.Contains(got[0], "no live worker") {
		t.Fatalf("emails %v", got)
	}
	_ = update(r.ctx, r.st, keyWorker, func(w *WorkerState) error { w.BeatAt = r.c.now(); return nil }) // the worker is back
	d.Tick(r.ctx)
	d.Tick(r.ctx)
	if got := mb.subjects(); len(got) != 2 || !strings.Contains(got[1], "moving again") {
		t.Fatalf("emails %v", got)
	}
}

// A live worker, or a breaker pausing the lane on purpose, is no outage.
func TestWatchdogQuietWithLiveWorkerOrBreaker(t *testing.T) {
	r := newRig(t)
	mb := &mailbox{}
	d := &Watchdog{Store: r.st, Send: mb.send, Now: r.c.now, Logf: func(string, ...any) {}}
	a, _ := r.st.CreateApplication(r.ctx, store.Application{Tenant: "PARTNER", CNIC: "4210100000098"})
	_, _ = r.st.EnqueueJob(r.ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: SubmissionStep})
	r.c.add(20 * time.Minute)
	_ = update(r.ctx, r.st, keyWorker, func(w *WorkerState) error { w.BeatAt = r.c.now(); return nil })
	d.Tick(r.ctx)
	_ = update(r.ctx, r.st, keyWorker, func(w *WorkerState) error { w.BeatAt = time.Time{}; return nil })
	_ = update(r.ctx, r.st, keyBreaker, func(b *BreakerState) error { b.Tripped = true; return nil })
	d.Tick(r.ctx)
	if got := mb.subjects(); len(got) != 0 {
		t.Fatalf("emails %v", got)
	}
}

func TestMask(t *testing.T) {
	got := Mask("CNIC 4210100000011 mobile 03001234567 a.b@example.com page 52")
	if strings.Contains(got, "4210") || strings.Contains(got, "0300") || strings.Contains(got, "example.com") || !strings.Contains(got, "page 52") {
		t.Fatalf("%q", got)
	}
}

// completeCheck finishes the replay's read of CDC as kyc-worker's status lane would.
func completeCheck(t *testing.T, r *rig, check store.Job, sent bool) {
	t.Helper()
	c, _ := r.st.ClaimJobFor(r.ctx, "w", []string{StatusScanStep})
	if c == nil || c.ID != check.ID {
		t.Fatal("claim the check")
	}
	res, _ := json.Marshal(map[string]any{"ok": true, "sub_step": ReplayCheckSubStep, "submitted": sent})
	_ = r.st.SetJobResult(r.ctx, c.ID, string(res))
	if ok, _ := r.st.CompleteClaimedJob(r.ctx, c.ID, "w", c.Attempts); !ok {
		t.Fatal("complete the check")
	}
}
