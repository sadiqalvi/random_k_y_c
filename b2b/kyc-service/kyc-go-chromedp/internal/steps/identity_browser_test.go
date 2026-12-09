package steps

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// The browser context must OUTLIVE the cache TTL, otherwise a reused warm window
// is a corpse (the "hit or miss" root cause). This guards that invariant.
func TestWarmTimeoutExceedsTTL(t *testing.T) {
	cases := []time.Duration{0 /* default */, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	for _, ttl := range cases {
		p := &BrowserIdentitySessionProvider{WarmTTL: ttl}
		if p.warmTimeout() <= p.warmTTL() {
			t.Fatalf("warmTimeout(%v)=%v must exceed warmTTL()=%v", ttl, p.warmTimeout(), p.warmTTL())
		}
	}
	// Default TTL is 15m.
	if (&BrowserIdentitySessionProvider{}).warmTTL() != 15*time.Minute {
		t.Fatalf("default warmTTL should be 15m")
	}
}

func aliveWindow(cnic string, released *bool) *IdentityWindow {
	return &IdentityWindow{
		Session:  &fakeIDSession{},
		Instance: "INST",
		Release:  func() { *released = true },
		ctx:      context.Background(), // never Done => Alive
		LastUsed: time.Now(),
		CNIC:     cnic,
	}
}

func deadWindow(cnic string, released *bool) *IdentityWindow {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // ctx.Err() != nil => not Alive
	return &IdentityWindow{
		Session:  &fakeIDSession{},
		Release:  func() { *released = true },
		ctx:      ctx,
		LastUsed: time.Now(),
		CNIC:     cnic,
	}
}

// A live, in-TTL window is reused with NO browser work. Pool is nil, so if the
// provider tried to open a browser it would panic — reaching a clean return proves
// the warm path short-circuited.
func TestGetOrOpen_ReusesAliveWindowWithoutBrowser(t *testing.T) {
	var released bool
	p := &BrowserIdentitySessionProvider{Pool: nil, WarmTTL: 15 * time.Minute}
	p.windows = map[string]*IdentityWindow{"42101": aliveWindow("42101", &released)}

	sess, inst, rel, err := p.GetOrOpen(context.Background(), "42101", "pw")
	if err != nil {
		t.Fatalf("reuse should not error: %v", err)
	}
	if sess == nil || inst != "INST" {
		t.Fatalf("expected the cached session + instance, got sess=%v inst=%q", sess, inst)
	}
	rel() // must be a no-op (window stays cached)
	if released {
		t.Fatal("reusing a warm window must NOT release it")
	}
}

func TestAlive(t *testing.T) {
	var r bool
	if !aliveWindow("x", &r).Alive() {
		t.Fatal("background-ctx window should be Alive")
	}
	if deadWindow("x", &r).Alive() {
		t.Fatal("cancelled-ctx window must NOT be Alive")
	}
	if (&IdentityWindow{}).Alive() {
		t.Fatal("nil-ctx window must not be Alive")
	}
}

// CloseIdle reaps both aged-out and dead windows and frees them.
func TestCloseIdle_ReapsDeadAndIdle(t *testing.T) {
	var relDead, relIdle, relFresh bool
	p := &BrowserIdentitySessionProvider{WarmTTL: 15 * time.Minute}

	idle := aliveWindow("idle", &relIdle)
	idle.LastUsed = time.Now().Add(-30 * time.Minute) // aged out
	fresh := aliveWindow("fresh", &relFresh)          // recent + alive => kept

	p.windows = map[string]*IdentityWindow{
		"dead":  deadWindow("dead", &relDead),
		"idle":  idle,
		"fresh": fresh,
	}

	n := p.CloseIdle(15 * time.Minute)
	if n != 2 {
		t.Fatalf("expected 2 reaped (dead + idle), got %d", n)
	}
	if !relDead || !relIdle {
		t.Fatalf("dead/idle windows must be released: dead=%v idle=%v", relDead, relIdle)
	}
	if relFresh {
		t.Fatal("a fresh, alive window must be kept")
	}
	if _, ok := p.windows["fresh"]; !ok || len(p.windows) != 1 {
		t.Fatalf("only the fresh window should remain: %v", p.windows)
	}
}

func TestCloseWindowAndCloseAll(t *testing.T) {
	var r1, r2 bool
	p := &BrowserIdentitySessionProvider{}
	p.windows = map[string]*IdentityWindow{
		"a": aliveWindow("a", &r1),
		"b": aliveWindow("b", &r2),
	}
	p.CloseWindow("a")
	if !r1 || len(p.windows) != 1 {
		t.Fatalf("CloseWindow(a) must release+remove a: released=%v remaining=%d", r1, len(p.windows))
	}
	p.CloseAll()
	if !r2 || len(p.windows) != 0 {
		t.Fatalf("CloseAll must release everything: released=%v remaining=%d", r2, len(p.windows))
	}
}

func TestParkedBlobStoredOnProvider(t *testing.T) {
	// Parked ORA_WWV_APP_101 + instance live on BrowserIdentitySessionProvider.parked
	// (keyed by CNIC), encoded with PackSessionBlob — Python _park_kyc_session.
	p := &BrowserIdentitySessionProvider{}
	p.storeParked("42101", cgp.PackSessionBlob("ORA-GOOD", "I42"))
	blob, ok := p.ParkedBlobFor("42101")
	if !ok || blob == "" {
		t.Fatal("parked blob must be retrievable by CNIC")
	}
	ora, inst := cgp.UnpackSessionBlob(blob)
	if ora != "ORA-GOOD" || inst != "I42" {
		t.Fatalf("unpack got (%q,%q)", ora, inst)
	}
	p.TearDownWindow("42101")
	if _, ok := p.ParkedBlobFor("42101"); ok {
		t.Fatal("TearDownWindow must drop the parked cookie")
	}
}

func TestEnsureWizardReady_OnProviderWindow(t *testing.T) {
	fs := &fakeIDSession{}
	var released bool
	win := aliveWindow("42101", &released)
	win.Session = fs
	p := &BrowserIdentitySessionProvider{
		windows: map[string]*IdentityWindow{"42101": win},
	}
	c := cgp.IdentityContext{CNIC: "42101", Instance: "INST", CurrentStep: cgp.StepBiometric}
	next, err := p.EnsureWizardReady(context.Background(), "42101", fs, c, cgp.StepEmail)
	if err != nil {
		t.Fatal(err)
	}
	if !win.BioFired || win.PositionedStep != cgp.StepEmail {
		t.Fatalf("window bookkeeping: bio=%v positioned=%q", win.BioFired, win.PositionedStep)
	}
	if next.CurrentStep != cgp.StepEmail {
		t.Fatalf("context step=%q", next.CurrentStep)
	}
	_, err = p.EnsureWizardReady(context.Background(), "42101", fs, next, cgp.StepEmail)
	if err != nil {
		t.Fatal(err)
	}
	bio := 0
	for _, s := range fs.submits {
		if s.Request == "Proceed_Biometric" {
			bio++
		}
	}
	if bio != 1 {
		t.Fatalf("Proceed_Biometric once, got %d", bio)
	}
}
