package steps

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Two jobs for the same applicant never drive the browser at once: the second
// GetOrOpen waits until the first releases.
func TestGetOrOpen_LeaseIsExclusive(t *testing.T) {
	var released bool
	p := &BrowserIdentitySessionProvider{WarmTTL: 15 * time.Minute}
	p.windows = map[string]*IdentityWindow{"42101": aliveWindow("42101", &released)}

	_, _, rel1, err := p.GetOrOpen(context.Background(), "42101", "pw")
	if err != nil {
		t.Fatal(err)
	}
	var second int32
	done := make(chan struct{})
	go func() {
		_, _, rel2, err := p.GetOrOpen(context.Background(), "42101", "pw")
		if err == nil {
			atomic.StoreInt32(&second, 1)
			rel2()
		}
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	if atomic.LoadInt32(&second) != 0 {
		t.Fatal("second job got the window while the first still held it")
	}
	rel1()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("second job never got the window after release")
	}
	if atomic.LoadInt32(&second) != 1 {
		t.Fatal("second job should have acquired the window")
	}
	if released {
		t.Fatal("leasing must never tear the browser down")
	}
}

// Waiting for a busy applicant session is bounded by the job's own deadline.
func TestGetOrOpen_WaitIsBounded(t *testing.T) {
	var released bool
	p := &BrowserIdentitySessionProvider{WarmTTL: 15 * time.Minute}
	p.windows = map[string]*IdentityWindow{"42101": aliveWindow("42101", &released)}
	_, _, rel, _ := p.GetOrOpen(context.Background(), "42101", "pw")
	defer rel()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, _, _, err := p.GetOrOpen(ctx, "42101", "pw")
	if err == nil || !strings.Contains(err.Error(), "another step") {
		t.Fatalf("expected a bounded 'busy' error, got %v", err)
	}
}

// The janitor never reaps a window a job is holding, however old.
func TestCloseIdle_SkipsLeasedWindow(t *testing.T) {
	var released bool
	p := &BrowserIdentitySessionProvider{WarmTTL: 15 * time.Minute}
	win := aliveWindow("42101", &released)
	p.windows = map[string]*IdentityWindow{"42101": win}
	_, _, rel, _ := p.GetOrOpen(context.Background(), "42101", "pw")
	win.LastUsed = time.Now().Add(-time.Hour)
	if n := p.CloseIdle(15 * time.Minute); n != 0 || released {
		t.Fatalf("a leased window must not be reaped (n=%d released=%v)", n, released)
	}
	rel()
	win.LastUsed = time.Now().Add(-time.Hour)
	if n := p.CloseIdle(15 * time.Minute); n != 1 || !released {
		t.Fatalf("once released and idle it is reaped (n=%d released=%v)", n, released)
	}
}

// A waiter whose window is torn down re-opens instead of failing.
func TestGetOrOpen_WaiterSurvivesTeardown(t *testing.T) {
	var r1 bool
	p := &BrowserIdentitySessionProvider{WarmTTL: 15 * time.Minute}
	p.windows = map[string]*IdentityWindow{"42101": aliveWindow("42101", &r1)}
	_, _, _, _ = p.GetOrOpen(context.Background(), "42101", "pw") // holder
	got := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, _, rel, err := p.GetOrOpen(ctx, "42101", "pw")
		if err == nil {
			rel()
		}
		got <- err
	}()
	time.Sleep(30 * time.Millisecond)
	// The holder tears the window down (e.g. session expired) and installs a new one
	// the way a re-login would.
	var r2 bool
	p.TearDownWindow("42101")
	p.mu.Lock()
	p.windows["42101"] = aliveWindow("42101", &r2)
	p.mu.Unlock()
	if err := <-got; err != nil {
		t.Fatalf("waiter should move to the new window, got %v", err)
	}
}

// No password + nothing live or parked: never attempt a login.
func TestGetOrOpen_NoCredentialNoLogin(t *testing.T) {
	p := &BrowserIdentitySessionProvider{WarmTTL: 15 * time.Minute} // Pool nil: a login would panic
	_, _, _, err := p.GetOrOpen(context.Background(), "42101", "")
	if !isNoCredential(err) {
		t.Fatalf("expected ErrNoCredential, got %v", err)
	}
}

// BIO_Next is fired from sub-step 1 even when the caller is positioned for email.
func TestEnsureWizardReady_BIONextOnStepOne(t *testing.T) {
	fs := &fakeIDSession{}
	var released bool
	win := aliveWindow("42101", &released)
	win.Session = fs
	p := &BrowserIdentitySessionProvider{windows: map[string]*IdentityWindow{"42101": win}}
	c := cgp.IdentityContext{CNIC: "42101", Instance: "INST", CurrentStep: cgp.StepEmail}
	if _, err := p.EnsureWizardReady(context.Background(), "42101", fs, c, cgp.StepEmail); err != nil {
		t.Fatal(err)
	}
	for _, s := range fs.submits {
		if s.Request == "BIO_Next" && !strings.Contains(s.URL, "p50_current_step=1") {
			t.Fatalf("BIO_Next must render sub-step 1, got %s", s.URL)
		}
	}
}

func TestStatusSchedule_WeekdaysOnly(t *testing.T) {
	loc := pakistanTime()
	sat := time.Date(2026, 9, 26, 12, 0, 0, 0, loc) // Saturday
	mon := time.Date(2026, 9, 28, 12, 0, 0, 0, loc) // Monday
	if IsScanDay(sat, loc) || IsScanDay(sat.AddDate(0, 0, 1), loc) {
		t.Fatal("weekend must not scan")
	}
	if !IsScanDay(mon, loc) {
		t.Fatal("Monday must scan")
	}

	ctx := context.Background()
	m := store.NewMemory()
	// The store decides "due" with its own clock; keep it on the tick's time, as production does
	// (time.Now() on both sides). Without this the test failed on every day after 2026-09-28
	// (known-issues #190).
	var clock time.Time
	m.SetClock(func() time.Time { return clock })
	tick := func(now time.Time) int {
		clock = now
		return EnqueueDueStatusScans(ctx, m, 30*time.Minute, now, loc)
	}
	a, _ := m.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", Status: string(ledger.Submitted)})
	if n := tick(sat); n != 0 {
		t.Fatalf("weekend tick enqueued %d", n)
	}
	if n := tick(mon); n != 1 {
		t.Fatalf("weekday tick should enqueue 1, got %d", n)
	}
	// Stamped at enqueue: the next tick inside the cadence enqueues nothing.
	if n := tick(mon.Add(time.Minute)); n != 0 {
		t.Fatalf("cadence not honoured, enqueued %d", n)
	}
	jobs, _ := m.ListJobs(ctx, "t1", a.ID)
	if len(jobs) != 1 || jobs[0].Step != StatusScanStep {
		t.Fatalf("expected one status_scan job, got %+v", jobs)
	}
	// Once the cadence has passed it is due again.
	if n := tick(mon.Add(31 * time.Minute)); n != 1 {
		t.Fatalf("after the cadence the application is due again, enqueued %d", n)
	}
}

func TestInterpretHomeStatus(t *testing.T) {
	approved := cgp.ResumeState{Applications: []cgp.ApplicationRow{{TranID: "T1", Status: "Account Opened"}}}
	if s, id, _ := InterpretHomeStatus(approved); s != ledger.Completed || id != "T1" {
		t.Fatalf("approved -> COMPLETED, got %s %s", s, id)
	}
	rejected := cgp.ResumeState{Applications: []cgp.ApplicationRow{{TranID: "T2", Status: "Rejected"}}}
	if s, _, _ := InterpretHomeStatus(rejected); s != ledger.Rejected {
		t.Fatalf("rejected -> REJECTED, got %s", s)
	}
	review := cgp.ResumeState{Applications: []cgp.ApplicationRow{{TranID: "T3", Status: "Pending Approval"}}}
	if s, _, _ := InterpretHomeStatus(review); s != "" {
		t.Fatalf("under review must not force a terminal state, got %s", s)
	}
}

func TestReadsAsVerified(t *testing.T) {
	for text, want := range map[string]bool{
		"Biometric Verified Successfully": true,
		"Biometric Not Verified":          false,
		"Verification Pending":            false,
		"":                                false,
	} {
		if got := readsAsVerified(text); got != want {
			t.Fatalf("readsAsVerified(%q) = %v", text, got)
		}
	}
}

func TestLanes_OnePerPageNoOverlap(t *testing.T) {
	lanes := Lanes(Deps{Store: store.NewMemory(), Identity: &BrowserIdentitySessionProvider{}, Signup: &BrowserSignupSessionProvider{}})
	seen := map[string]string{}
	for _, l := range lanes {
		if len(l.Handlers) == 0 {
			t.Fatalf("lane %s has no handlers", l.Name)
		}
		for step := range l.Handlers {
			if prev, dup := seen[step]; dup {
				t.Fatalf("step %s is in lanes %s and %s", step, prev, l.Name)
			}
			seen[step] = l.Name
		}
	}
	for _, step := range []string{"signup", "identity", "personal", "profession", "nominee", "zakat", "fatca", "sdd", "documents", "review", "declaration", "resume", "schema", "account_type", "broker_tag", "biometric", "refresh_hub", StatusScanStep} {
		if _, ok := seen[step]; !ok {
			t.Fatalf("no lane claims step %s", step)
		}
	}
}

// A live window belongs to the broker whose applicant opened it: another broker
// asking for the same CNIC without a password gets no session (it must supply,
// and for the retained credential prove, the password), never a ride on it.
func TestGetOrOpen_WindowNotSharedAcrossBrokers(t *testing.T) {
	var released bool
	broker1 := SessionKey("DEV", "4210100000011")
	p := &BrowserIdentitySessionProvider{
		WarmTTL: 15 * time.Minute,
		windows: map[string]*IdentityWindow{broker1: aliveWindow(broker1, &released)},
	}
	_, _, _, err := p.GetOrOpen(context.Background(), SessionKey("DEV2", "4210100000011"), "")
	if !isNoCredential(err) {
		t.Fatalf("broker 2 must not reuse broker 1's live session, got %v", err)
	}
	_, _, rel, err := p.GetOrOpen(context.Background(), broker1, "")
	if err != nil {
		t.Fatalf("broker 1 keeps its own session: %v", err)
	}
	rel()
	if LoginCNIC(broker1) != "4210100000011" || LoginCNIC("4210100000011") != "4210100000011" {
		t.Fatal("LoginCNIC must recover the bare CNIC")
	}
}
