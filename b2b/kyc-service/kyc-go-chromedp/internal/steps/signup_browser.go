package steps

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// SignupWindow holds a warm, UN-AUTHENTICATED browser driving CGP account
// registration (pages 63->65->66) across the OTP pause between page 65 (which
// dispatches the code) and page 66 (Register). Unlike the identity window there is
// no login — signup is what creates the account the identity flow later logs into.
// It also remembers the post-page-65 SignupContext so Register/Resend can address
// page 66 without the client carrying that internal query state.
//
// Like IdentityWindow it has an exclusive lease: one job drives it at a time
// (a Resend and a Register must never interleave on the page-66 render).
type SignupWindow struct {
	Session cgp.Session
	Release func()
	CNIC    string

	ctx      context.Context
	mu       sync.Mutex
	lastUsed time.Time
	sc       cgp.SignupContext
	haveSC   bool
	// resetSubmitted: page 94's Reset Password went out on this window (a retry
	// must not send the same codes again; it only re-checks the new password).
	resetSubmitted bool

	leaseInit sync.Once
	leaseCh   chan struct{}
	closedCh  chan struct{}
	closeOnce sync.Once
}

func (w *SignupWindow) initLease() {
	w.leaseInit.Do(func() {
		w.leaseCh = make(chan struct{}, 1)
		w.closedCh = make(chan struct{})
	})
}

// Acquire takes the window's exclusive lease, bounded by ctx.
func (w *SignupWindow) Acquire(ctx context.Context) error {
	w.initLease()
	select {
	case w.leaseCh <- struct{}{}:
		select {
		case <-w.closedCh:
			<-w.leaseCh
			return errWindowClosed
		default:
			return nil
		}
	case <-w.closedCh:
		return errWindowClosed
	case <-ctx.Done():
		return fmt.Errorf("waiting for the registration browser (another step is using it): %w", ctx.Err())
	}
}

// ReleaseLease gives the window back. Safe to call on a closed window.
func (w *SignupWindow) ReleaseLease() {
	w.initLease()
	select {
	case <-w.leaseCh:
	default:
	}
}

// Leased reports whether a job currently holds the window.
func (w *SignupWindow) Leased() bool {
	w.initLease()
	return len(w.leaseCh) > 0
}

func (w *SignupWindow) Touch() {
	w.mu.Lock()
	w.lastUsed = time.Now()
	w.mu.Unlock()
}

func (w *SignupWindow) Age() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Since(w.lastUsed)
}

// Alive reports whether the underlying browser context is still usable.
func (w *SignupWindow) Alive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ctx != nil && w.ctx.Err() == nil
}

// Save records the post-page context (after page 63/65) so a later Register on the
// same window can build page 66's URL.
func (w *SignupWindow) Save(sc cgp.SignupContext) {
	w.mu.Lock()
	w.sc = sc
	w.haveSC = true
	w.lastUsed = time.Now()
	w.mu.Unlock()
}

// MarkResetSubmitted records that page 94's Reset Password went out on this window.
func (w *SignupWindow) MarkResetSubmitted() {
	w.mu.Lock()
	w.resetSubmitted = true
	w.mu.Unlock()
}

// ResetSubmitted reports whether Reset Password already went out on this window.
func (w *SignupWindow) ResetSubmitted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.resetSubmitted
}

// Context returns the last-saved SignupContext (ok=false before page 63 ran).
func (w *SignupWindow) Context() (cgp.SignupContext, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sc, w.haveSC
}

func (w *SignupWindow) Close() {
	w.initLease()
	w.closeOnce.Do(func() { close(w.closedCh) })
	w.mu.Lock()
	rel := w.Release
	w.Release = nil
	w.mu.Unlock()
	if rel != nil {
		rel()
	}
}

// SignupSessionProvider begins and holds a signup browser window keyed by CNIC.
type SignupSessionProvider interface {
	// Begin opens a FRESH signup browser (navigates signup-1 to pre-clear Cloudflare
	// and land on page 63), replacing any prior window for this CNIC. Returns the
	// window to drive the three pages on.
	Begin(ctx context.Context, cnic, intermediary string) (*SignupWindow, error)
	// Current returns the held signup window (ok=false if none — expired or never
	// begun), so Register/Resend never silently open a fresh page-63 window.
	Current(cnic string) (*SignupWindow, bool)
	// Close disposes the signup window (after Register, or on abandonment).
	Close(cnic string)
}

// BrowserSignupSessionProvider is the production SignupSessionProvider: a browser
// from the shared pool, wired for live mutating submits (liveBrowserSession), held
// warm across the OTP pause. It reuses the identity provider's warm-TTL discipline
// (a browser launched to OUTLIVE the reuse window) so a Register arriving minutes
// after the send never lands on a dead tab.
type BrowserSignupSessionProvider struct {
	Pool      *browser.Pool
	Endpoints cgp.Endpoints
	WarmTTL   time.Duration
	Pace      Pacer // shared CGP request budget (nil = none)
	// StartPath is the page a new window opens on (default: registration's page
	// 63). The Forgot Password windows open page 94 instead (cgp.ResetPasswordURL).
	StartPath func(intermediary string) string

	mu      sync.Mutex
	windows map[string]*SignupWindow
}

func (p *BrowserSignupSessionProvider) warmTTL() time.Duration {
	if p.WarmTTL > 0 {
		return p.WarmTTL
	}
	return 15 * time.Minute
}

// warmTimeout is the browser's hard timeout; it outlives the reuse TTL by a margin
// so a warm window is never handed back on an already-cancelled context.
func (p *BrowserSignupSessionProvider) warmTimeout() time.Duration {
	return p.warmTTL() + 5*time.Minute
}

// Begin opens a fresh registration browser. The browser's lifetime is its own
// (Pool.Acquire detaches it): it used to be launched on the JOB context, so Chrome
// was killed the moment the `warm`/`submit_identity` job returned and the very next
// sub-step (`submit_password`, `register`) found a dead window — "no active signup
// session". Waiting for a free slot and the warm-up render are bounded by ctx.
func (p *BrowserSignupSessionProvider) Begin(ctx context.Context, cnic, intermediary string) (*SignupWindow, error) {
	if intermediary == "" {
		intermediary = p.Endpoints.Intermediary
	}
	// A restart of registration replaces any half-finished window — but never out
	// from under a job that is still driving it.
	p.mu.Lock()
	old := p.windows[cnic]
	p.mu.Unlock()
	if old != nil {
		if err := old.Acquire(ctx); err == nil {
			p.mu.Lock()
			if p.windows[cnic] == old {
				delete(p.windows, cnic)
			}
			p.mu.Unlock()
			old.Close()
		} else if err != errWindowClosed {
			return nil, err
		}
	}

	sess, err := p.Pool.Acquire(ctx, "signup:"+cnic, p.warmTimeout())
	if err != nil {
		return nil, err
	}
	// Pre-clear Cloudflare and land on page 63 (bare GET with just the intermediary
	// code). SubmitIdentity re-navigates here anyway; this only warms the context.
	start := cgp.SignupWarmURL(intermediary)
	if p.StartPath != nil {
		start = p.StartPath(intermediary)
	}
	wctx, done := boundTo(sess.Ctx, ctx)
	_ = cgp.NavigateReady(wctx, p.Endpoints.BaseURL+start, cgp.DefaultNavTimeout)
	done()

	var session cgp.Session = newLiveSession(sess.Ctx, p.Endpoints.BaseURL, p.Pace)
	win := &SignupWindow{
		Session:  session,
		Release:  sess.Release,
		CNIC:     cnic,
		ctx:      sess.Ctx,
		lastUsed: time.Now(),
	}

	p.mu.Lock()
	if p.windows == nil {
		p.windows = make(map[string]*SignupWindow)
	}
	if prev, ok := p.windows[cnic]; ok && prev != win {
		// Lost a race with another Begin for the same CNIC: keep the newest.
		defer prev.Close()
	}
	p.windows[cnic] = win
	p.mu.Unlock()
	return win, nil
}

func (p *BrowserSignupSessionProvider) Current(cnic string) (*SignupWindow, bool) {
	p.mu.Lock()
	win, ok := p.windows[cnic]
	p.mu.Unlock()
	if !ok {
		return nil, false
	}
	if !win.Alive() || (win.Age() >= p.warmTTL() && !win.Leased()) {
		p.Close(cnic)
		return nil, false
	}
	win.Touch()
	return win, true
}

func (p *BrowserSignupSessionProvider) Close(cnic string) {
	p.mu.Lock()
	win, ok := p.windows[cnic]
	if ok {
		delete(p.windows, cnic)
	}
	p.mu.Unlock()
	if ok {
		win.Close()
	}
}

// VerifyLogin signs in to CDC with cnic + password on the window's own browser
// (the tab leaves page 94 for the sign-in page): the proof a password reset took.
// ok=false means CDC did not accept the password; err is a transport failure.
func (p *BrowserSignupSessionProvider) VerifyLogin(ctx context.Context, key, cnic, password string) (bool, error) {
	// A tab of its own, like the identity sign-in (openWindow). The reset window's
	// tab carries the live session's submit guard, which aborts every form post it
	// did not arm, CDC's sign-in included: on 2026-11-13 at 10:01 and 10:02 PKT CDC
	// answered "Password has been Reset Successfully." and the check's sign-in died
	// in the browser ("fetch: aborting unarmed submit on wwv_flow.accept"), so a
	// reset that worked was reported as failed (known-issues #369).
	sess, err := p.Pool.Acquire(ctx, "verify:"+key, p.warmTimeout())
	if err != nil {
		return false, err
	}
	defer sess.Release()
	lctx, done := boundTo(sess.Ctx, ctx)
	defer done()
	if err := p.Pace.wait(lctx); err != nil {
		return false, err
	}
	res, err := cgp.Login(lctx, p.Endpoints, cnic, password)
	if err != nil {
		return false, err
	}
	if !res.OK {
		lvlog("CDC sign-in with the new password refused: %s", res.Refusal)
	}
	return res.OK, nil
}

// CloseIdle reaps windows idle for at least maxAge (or already dead), never one a
// job is holding. Returns how many were closed — the janitor logs it.
func (p *BrowserSignupSessionProvider) CloseIdle(maxAge time.Duration) int {
	p.mu.Lock()
	var stale []*SignupWindow
	for cnic, win := range p.windows {
		if !win.Alive() || (win.Age() >= maxAge && !win.Leased()) {
			stale = append(stale, win)
			delete(p.windows, cnic)
		}
	}
	p.mu.Unlock()
	for _, w := range stale {
		w.Close()
	}
	return len(stale)
}

// CloseAll releases every signup window (graceful shutdown).
func (p *BrowserSignupSessionProvider) CloseAll() {
	p.mu.Lock()
	all := p.windows
	p.windows = make(map[string]*SignupWindow)
	p.mu.Unlock()
	for _, w := range all {
		w.Close()
	}
}
