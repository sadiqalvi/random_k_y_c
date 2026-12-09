package steps

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// parkedMaxAge mirrors Python ONBOARDING_PARKED_MAX_AGE_S (default 1800): a
// parked cookie older than this skips the ~10s home liveness check and falls
// through to a fresh login.
const parkedMaxAge = 30 * time.Minute

// defaultLoginTimeout bounds one full CDC login (Cloudflare + reCAPTCHA + submit +
// home). Python measured 14–30s live; 2.5 minutes is generous headroom, and — the
// point — it is finite.
const defaultLoginTimeout = 150 * time.Second

// errWindowClosed is returned to a lease waiter whose window was torn down while it
// waited; GetOrOpen treats it as "open a fresh one", never as a failure.
var errWindowClosed = errors.New("identity window closed")

// parkedBlob is a durably-remembered APEX cookie + instance for one applicant.
// Stored in-process on the provider (Wave 2 warm-window layer); PackSessionBlob
// encodes the same envelope Python's ledger.park_kyc_session writes.
type parkedBlob struct {
	Blob string
	At   time.Time
}

// IdentityWindow holds an active, warm single-identity browser session for an
// applicant (keyed by CNIC — one CDC account, one APEX login, one browser).
//
// EXCLUSIVITY. A window is driven by at most ONE job at a time: GetOrOpen takes the
// window's lease and the returned release gives it back (Python _session_for /
// _IdentityWindow.lock, held for the whole stage). Before this, the only lock was
// per browser OPERATION, so two jobs — two applications for the same CNIC, or two
// steps — interleaved multi-step flows on one tab (a BIO_Next here, a read_state
// GET there, an EMAIL_OTP submit on a page the other job had just navigated away),
// and one job's teardown closed the browser under the other: the "workers entangle
// and crash each other" symptom.
type IdentityWindow struct {
	Session  cgp.IdentitySession
	Instance string
	Release  func()
	LastUsed time.Time
	CNIC     string

	// BioFired is true after BIO_Next has been submitted on this window once.
	// BIO_Next is a write that activates the page-50 wizard; firing it again (or
	// skipping it) breaks EMAIL_OTP/SMS_OTP (Python start_identity / live 2026-09-06).
	BioFired bool
	// PositionedStep is the p50_current_step last walked to with a plain GET
	// (GotoStep). An OTP must never be sent until this matches the channel.
	PositionedStep string

	// ctx is the underlying browser context. A warm window is only reusable while
	// this context is still live — the cache's LAST-USED age is NOT enough on its
	// own, because the browser context has its own hard timeout and can also die if
	// Chrome crashes.
	ctx context.Context
	mu  sync.Mutex

	leaseInit sync.Once
	leaseCh   chan struct{} // cap 1: full while a job holds the window
	closedCh  chan struct{} // closed once the window is torn down
	closeOnce sync.Once
}

func (w *IdentityWindow) initLease() {
	w.leaseInit.Do(func() {
		w.leaseCh = make(chan struct{}, 1)
		w.closedCh = make(chan struct{})
	})
}

// acquire takes the window's exclusive lease, waiting (bounded by ctx) for the job
// currently driving it. errWindowClosed means the window was torn down meanwhile.
func (w *IdentityWindow) acquire(ctx context.Context) error {
	w.initLease()
	select {
	case <-w.closedCh:
		return errWindowClosed
	default:
	}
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
		return fmt.Errorf("waiting for this applicant's CDC session (another step is still using it): %w", ctx.Err())
	}
}

func (w *IdentityWindow) releaseLease() {
	w.initLease()
	select {
	case <-w.leaseCh:
	default:
	}
}

// Leased reports whether a job currently holds the window.
func (w *IdentityWindow) Leased() bool {
	w.initLease()
	return len(w.leaseCh) > 0
}

func (w *IdentityWindow) Touch() {
	w.mu.Lock()
	w.LastUsed = time.Now()
	w.mu.Unlock()
}

func (w *IdentityWindow) Age() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Since(w.LastUsed)
}

// Alive reports whether the underlying browser context is still usable. A window
// that is not Alive must be discarded and re-logged-in, never handed back.
func (w *IdentityWindow) Alive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ctx != nil && w.ctx.Err() == nil
}

// Close tears the browser down and wakes every lease waiter (they re-open).
func (w *IdentityWindow) Close() {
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

// BrowserIdentitySessionProvider opens a single-identity CGP session for page 50
// and every later page: acquire a browser bound to the applicant's stable egress,
// run the proven single-identity login, and hand back a liveBrowserSession that
// reads/drives the portal through that same browser context (in-page apex.submit).
// It keeps the window warm across OTP pauses and across pages, so the whole chain
// pays for ONE login (Python _IdentityWindow, stage="kyc_replay").
type BrowserIdentitySessionProvider struct {
	Pool           *browser.Pool
	Endpoints      cgp.Endpoints
	SessionTimeout time.Duration // browser timeout for the one-shot Open path

	// WarmTTL is how long an idle warm window is reused before a fresh login is
	// forced (default 15m). The warm browser is launched with a timeout that
	// EXCEEDS this TTL (see warmTimeout) so a reused window is never a dead context.
	WarmTTL time.Duration
	// LoginTimeout bounds one login (default 150s).
	LoginTimeout time.Duration
	// Pace gates every CGP request made through this provider's sessions (nil = none).
	Pace Pacer

	mu      sync.Mutex
	windows map[string]*IdentityWindow // keyed by CNIC
	parked  map[string]parkedBlob      // keyed by CNIC — ORA_WWV_APP_101 + instance

	// loginSF singleflights restore-or-login per CNIC so two concurrent jobs cannot
	// race two Cloudflare/reCAPTCHA logins (Python _session_for / _login_locks).
	loginSF singleflight.Group

	evictorOnce sync.Once
}

// warmTTL is the idle-reuse window (default 15m).
func (p *BrowserIdentitySessionProvider) warmTTL() time.Duration {
	if p.WarmTTL > 0 {
		return p.WarmTTL
	}
	return 15 * time.Minute
}

// warmTimeout is the browser context's hard timeout for a warm window. It must
// outlive warmTTL by a safe margin, otherwise the cache would keep handing back a
// browser whose context has already been cancelled — the root cause of the OTP
// "hit or miss": a verify attempted a few minutes after the send found a dead tab.
func (p *BrowserIdentitySessionProvider) warmTimeout() time.Duration {
	return p.warmTTL() + 5*time.Minute
}

func (p *BrowserIdentitySessionProvider) loginTimeout() time.Duration {
	if p.LoginTimeout > 0 {
		return p.LoginTimeout
	}
	return defaultLoginTimeout
}

func (p *BrowserIdentitySessionProvider) initMaps() {
	if p.windows == nil {
		p.windows = make(map[string]*IdentityWindow)
	}
	if p.parked == nil {
		p.parked = make(map[string]parkedBlob)
	}
}

// registerEvictor lets the browser pool reclaim an IDLE warm window when every
// slot is taken, instead of making a new applicant's login wait up to the full
// warm TTL for one to age out ("the browser does not open"). The evicted window's
// cookie is parked first, so its applicant restores instead of logging in again.
func (p *BrowserIdentitySessionProvider) registerEvictor() {
	if p.Pool == nil {
		return
	}
	p.evictorOnce.Do(func() { p.Pool.AddEvictor(p.evictOneIdle) })
}

// evictOneIdle closes the least-recently-used window no job is holding.
func (p *BrowserIdentitySessionProvider) evictOneIdle() bool {
	p.mu.Lock()
	var idle []*IdentityWindow
	for _, w := range p.windows {
		if !w.Leased() {
			idle = append(idle, w)
		}
	}
	if len(idle) == 0 {
		p.mu.Unlock()
		return false
	}
	sort.Slice(idle, func(i, j int) bool { return idle[i].Age() > idle[j].Age() })
	victim := idle[0]
	delete(p.windows, victim.CNIC)
	p.mu.Unlock()
	lvlog("identity: browser pool full — evicting idle warm window (idle %s) to free a slot", victim.Age().Round(time.Second))
	p.captureAndPark(victim.CNIC, victim, victim.Instance)
	victim.Close()
	return true
}

// GetOrOpen returns the applicant's warm session, EXCLUSIVELY: it waits (bounded by
// ctx) for any job currently driving the same applicant, reuses the window if it is
// alive and within TTL, otherwise restores a parked cookie or logs in once
// (singleflighted per CNIC). The returned release gives the window back to the next
// job; it does NOT close the browser. Every caller must call release exactly once
// (defer it) — until then no other job can touch this applicant's browser.
func (p *BrowserIdentitySessionProvider) GetOrOpen(ctx context.Context, cnic, password string) (cgp.IdentitySession, string, func(), error) {
	p.registerEvictor()
	for attempt := 0; attempt < 4; attempt++ {
		win, err := p.currentOrOpen(ctx, cnic, password)
		if err != nil {
			return nil, "", func() {}, err
		}
		if err := win.acquire(ctx); err != nil {
			if errors.Is(err, errWindowClosed) {
				continue // torn down while we waited: open a fresh one
			}
			return nil, "", func() {}, err
		}
		// Re-check after the wait: whoever held it may have replaced or killed it.
		if !p.isCurrent(cnic, win) || !win.Alive() {
			win.releaseLease()
			continue
		}
		win.Touch()
		var once sync.Once
		release := func() {
			once.Do(func() {
				win.Touch()
				win.releaseLease()
			})
		}
		return win.Session, win.Instance, release, nil
	}
	return nil, "", func() {}, &cgp.SessionExpiredError{}
}

func (p *BrowserIdentitySessionProvider) isCurrent(cnic string, win *IdentityWindow) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.windows[cnic] == win
}

// currentOrOpen returns the live window for cnic (possibly leased by another job —
// the caller waits on its lease), or restores/logs in a new one.
func (p *BrowserIdentitySessionProvider) currentOrOpen(ctx context.Context, cnic, password string) (*IdentityWindow, error) {
	p.mu.Lock()
	p.initMaps()
	if win, ok := p.windows[cnic]; ok {
		switch {
		case win.Alive() && (win.Age() < p.warmTTL() || win.Leased()):
			p.mu.Unlock()
			return win, nil
		default: // dead, or aged out with nobody using it
			delete(p.windows, cnic)
			p.mu.Unlock()
			win.Close()
		}
	} else {
		p.mu.Unlock()
	}

	ch := p.loginSF.DoChan(cnic, func() (interface{}, error) {
		// Re-check: another caller may have installed a live window while we waited.
		p.mu.Lock()
		if win, ok := p.windows[cnic]; ok && win.Alive() && win.Age() < p.warmTTL() {
			p.mu.Unlock()
			return win, nil
		}
		p.mu.Unlock()

		// The login is shared by every caller waiting on this CNIC, so it is not
		// cancelled when the FIRST caller gives up — but it is bounded. A login that
		// finishes after its caller left is still useful: the next call finds it warm.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.loginTimeout())
		defer cancel()

		win, ok := p.tryRestoreParked(lctx, cnic)
		if !ok && password == "" {
			return nil, ErrNoCredential
		}
		if !ok {
			var err error
			win, err = p.openWindow(lctx, cnic, password)
			if err != nil {
				return nil, err
			}
		}
		p.mu.Lock()
		p.initMaps()
		if existing, ok := p.windows[cnic]; ok && existing.Alive() {
			p.mu.Unlock()
			win.Close()
			return existing, nil
		}
		p.windows[cnic] = win
		p.mu.Unlock()
		return win, nil
	})
	select {
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*IdentityWindow), nil
	case <-ctx.Done():
		return nil, fmt.Errorf("opening a CDC session: %w", ctx.Err())
	}
}

// EnsureWizardReady is the warm-window half of Python start_identity /
// _position_next_channel: BIO_Next once, then a plain GET onto the channel
// sub-step. It does NOT send an OTP — that is the caller's email_send / sms_send.
// Port of: BIO_Next is a write; positioning is separate from sending.
//
// BIO_Next is fired from SUB-STEP 1 (biometric), where its button and page process
// render (captures: fullformpart1.saz frame 128), exactly as Python does from home's
// page-50 link. It used to be fired on the CHANNEL's URL (p50_current_step=2 for an
// email send). Python documented the mirror-image failure — EMAIL_OTP sent from
// step 1, where that request has no page process, "hangs for the full transport
// timeout" — and the demo logs show email_send jobs held CLAIMED for exactly the
// job timeout after this ordering was introduced.
func (p *BrowserIdentitySessionProvider) EnsureWizardReady(ctx context.Context, cnic string, sess cgp.IdentitySession, c cgp.IdentityContext, channelStep string) (cgp.IdentityContext, error) {
	p.mu.Lock()
	win := p.windows[cnic]
	p.mu.Unlock()

	flow := cgp.IdentityFlow{S: sess}
	bioDone := false
	positioned := ""
	if win != nil {
		win.mu.Lock()
		bioDone = win.BioFired
		positioned = win.PositionedStep
		win.mu.Unlock()
	}

	if !bioDone {
		// Only once CDC shows step 1 cleared (Python reached page 50 only after
		// biometric_scan cleared it). CDC accepts BIO_Next either way, and on an
		// uncleared step 1 the OTP sends that follow are answered with a bare
		// redirect — the email never goes out (live 2026-09-26). clearStep1 may
		// itself ask CDC's Next (fired); then it has already moved on.
		_, fired, err := clearStep1(ctx, flow, c)
		if err != nil {
			return c, err
		}
		if !fired {
			// Python start_identity: BIO_Next ALWAYS, even when step 1 is already cleared.
			next, err := flow.AcknowledgeBiometric(ctx, c.WithStep(cgp.StepBiometric))
			if err != nil {
				return c, ackStep1Error(err)
			}
			c = next
		}
		positioned = "" // BIO_Next redirects to sub-step 1; nothing is positioned now
		if win != nil {
			win.mu.Lock()
			win.BioFired = true
			win.PositionedStep = ""
			win.mu.Unlock()
		}
	}

	if channelStep == "" || channelStep == cgp.StepBiometric {
		return c, nil
	}
	if positioned == channelStep {
		// Already on the right sub-step — keep IdentityContext.CurrentStep aligned.
		return c.WithStep(channelStep), nil
	}
	next, err := flow.GotoStep(ctx, c, channelStep)
	if err != nil {
		return c, err
	}
	if win != nil {
		win.mu.Lock()
		win.PositionedStep = channelStep
		win.mu.Unlock()
	}
	return next, nil
}

// MarkBioFired records that an external bio_ack sub-step already fired BIO_Next
// on this window (so a later email_send does not fire it again).
func (p *BrowserIdentitySessionProvider) MarkBioFired(cnic string) {
	p.mu.Lock()
	win := p.windows[cnic]
	p.mu.Unlock()
	if win == nil {
		return
	}
	win.mu.Lock()
	win.BioFired = true
	win.mu.Unlock()
}

// openWindow logs in once and builds a warm window. The browser outlives the job
// that opened it (Pool.Acquire detaches its lifetime); the slot wait and the login
// itself are bounded by ctx.
func (p *BrowserIdentitySessionProvider) openWindow(ctx context.Context, cnic, password string) (*IdentityWindow, error) {
	sess, err := p.Pool.Acquire(ctx, cnic, p.warmTimeout())
	if err != nil {
		return nil, err
	}
	lctx, done := boundTo(sess.Ctx, ctx)
	defer done()
	if err := p.Pace.wait(lctx); err != nil {
		sess.Release()
		return nil, err
	}
	res, err := cgp.Login(lctx, p.Endpoints, LoginCNIC(cnic), password)
	if err != nil {
		sess.Release()
		return nil, err // transient (nav/network) → retry
	}
	if !res.OK {
		lvlog("CDC sign-in refused: %s", res.Refusal)
		sess.Release()
		return nil, ErrBadCredentials
	}
	instance := readProfileInstance(lctx)
	win := &IdentityWindow{
		Session:  newLiveSession(sess.Ctx, p.Endpoints.BaseURL, p.Pace),
		Instance: instance,
		Release:  sess.Release,
		ctx:      sess.Ctx,
		LastUsed: time.Now(),
		CNIC:     cnic,
	}
	p.captureAndPark(cnic, win, instance)
	return win, nil
}

// boundTo derives a context for browser work on browserCtx that also ends when
// caller ends — the same rule as liveBrowserSession.op.
func boundTo(browserCtx, caller context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(browserCtx)
	stop := context.AfterFunc(caller, cancel)
	return ctx, func() { stop(); cancel() }
}

// tryRestoreParked rehydrates a parked ORA_WWV_APP_101 instead of logging in
// fresh (Python _restore_parked_kyc_session). Returns ok=false on any miss —
// nothing parked, expired, cookie unsettable, or home has no flow links —
// so the caller falls through to a normal login. Never fakes success.
func (p *BrowserIdentitySessionProvider) tryRestoreParked(ctx context.Context, cnic string) (*IdentityWindow, bool) {
	p.mu.Lock()
	pk, ok := p.parked[cnic]
	p.mu.Unlock()
	if !ok || pk.Blob == "" {
		return nil, false
	}
	if time.Since(pk.At) > parkedMaxAge {
		lvlog("identity: parked session is older than %s; logging in fresh", parkedMaxAge)
		p.clearParked(cnic)
		return nil, false
	}
	ora, instance := cgp.UnpackSessionBlob(pk.Blob)
	if ora == "" {
		p.clearParked(cnic)
		return nil, false
	}

	sess, err := p.Pool.Acquire(ctx, cnic, p.warmTimeout())
	if err != nil {
		return nil, false
	}
	rctx, done := boundTo(sess.Ctx, ctx)
	defer done()
	if err := setApexSessionCookie(rctx, p.Endpoints.BaseURL, ora); err != nil {
		lvlog("identity: could not restore ORA_WWV_APP_101: %v", err)
		sess.Release()
		return nil, false
	}
	homeURL := p.Endpoints.BaseURL + cgp.HomePath
	if instance != "" {
		homeURL += "?session=" + instance
	}
	if err := cgp.NavigateReady(rctx, homeURL, cgp.DefaultNavTimeout); err != nil {
		lvlog("identity: parked session home render failed (%v); logging in fresh", err)
		sess.Release()
		p.clearParked(cnic)
		return nil, false
	}
	home, err := cgp.ReadHomeHTML(rctx, 20*time.Second)
	if err != nil || !hubHasFlowLinks(home) {
		// Silent staleness: CGP serves a login page with no flow links (Python lesson).
		lvlog("identity: parked session has no flow links; logging in fresh")
		sess.Release()
		p.clearParked(cnic)
		return nil, false
	}
	if fromHub := instanceFromHome(home); fromHub != "" {
		instance = fromHub
	}
	// Re-park to refresh age — a restored cookie that still works is worth keeping.
	p.storeParked(cnic, cgp.PackSessionBlob(ora, instance))
	return &IdentityWindow{
		Session:  newLiveSession(sess.Ctx, p.Endpoints.BaseURL, p.Pace),
		Instance: instance,
		Release:  sess.Release,
		ctx:      sess.Ctx,
		LastUsed: time.Now(),
		CNIC:     cnic,
	}, true
}

// captureAndPark reads ORA_WWV_APP_101 from the live browser and stores a blob.
// Best-effort: a cookie-read failure must never fail a request that already holds
// a good session (Python _park_kyc_session).
func (p *BrowserIdentitySessionProvider) captureAndPark(cnic string, win *IdentityWindow, instance string) {
	if win == nil || win.ctx == nil || win.ctx.Err() != nil {
		return
	}
	cctx, cancel := context.WithTimeout(win.ctx, 5*time.Second)
	defer cancel()
	ora, err := readApexSessionCookie(cctx)
	if err != nil || ora == "" {
		return
	}
	if instance == "" {
		instance = win.Instance
	}
	p.storeParked(cnic, cgp.PackSessionBlob(ora, instance))
}

func (p *BrowserIdentitySessionProvider) storeParked(cnic, blob string) {
	if blob == "" {
		return
	}
	p.mu.Lock()
	if p.parked == nil {
		p.parked = make(map[string]parkedBlob)
	}
	p.parked[cnic] = parkedBlob{Blob: blob, At: time.Now()}
	p.mu.Unlock()
}

func (p *BrowserIdentitySessionProvider) clearParked(cnic string) {
	p.mu.Lock()
	delete(p.parked, cnic)
	p.mu.Unlock()
}

// ParkedBlobFor returns the in-memory parked blob for tests / diagnostics.
func (p *BrowserIdentitySessionProvider) ParkedBlobFor(cnic string) (blob string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pk, ok := p.parked[cnic]
	return pk.Blob, ok && pk.Blob != ""
}

// CloseWindow disposes the warm browser session for an applicant. Before release
// it parks ORA_WWV_APP_101 so a later GetOrOpen can restore instead of re-login.
// Call it only while holding the window (inside a handler, after GetOrOpen) —
// the lease is what guarantees no other job is mid-operation on this browser.
func (p *BrowserIdentitySessionProvider) CloseWindow(cnic string) {
	p.mu.Lock()
	win, ok := p.windows[cnic]
	if ok {
		delete(p.windows, cnic)
	}
	p.mu.Unlock()
	if ok {
		p.captureAndPark(cnic, win, win.Instance)
		win.Close()
	}
}

// TearDownWindow closes the warm window AND drops the parked cookie — used when
// CGP itself said the session is dead (challenge / unavailable / expired), so a
// restore would only waste a home read. Unlike CloseWindow it does NOT re-park.
// Same holding rule as CloseWindow.
func (p *BrowserIdentitySessionProvider) TearDownWindow(cnic string) {
	p.mu.Lock()
	win, ok := p.windows[cnic]
	if ok {
		delete(p.windows, cnic)
	}
	delete(p.parked, cnic)
	p.mu.Unlock()
	if ok {
		win.Close()
	}
}

// CloseIdle tears down and frees every warm window idle for at least maxAge (or
// already dead). It is what keeps an abandoned identity stage from holding a Chrome
// process and a browser-pool slot forever. A window a job currently holds is never
// reaped unless its browser is already dead. Returns how many were reaped.
func (p *BrowserIdentitySessionProvider) CloseIdle(maxAge time.Duration) int {
	p.mu.Lock()
	var stale []*IdentityWindow
	for cnic, win := range p.windows {
		dead := !win.Alive()
		if dead || (win.Age() >= maxAge && !win.Leased()) {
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

// CloseAll releases every warm window (graceful shutdown).
func (p *BrowserIdentitySessionProvider) CloseAll() {
	p.mu.Lock()
	all := p.windows
	p.windows = make(map[string]*IdentityWindow)
	p.mu.Unlock()
	for _, w := range all {
		w.Close()
	}
}

// Stats is a point-in-time view of the warm windows (for /readyz-style diagnostics).
func (p *BrowserIdentitySessionProvider) Stats() (windows, leased int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.windows {
		windows++
		if w.Leased() {
			leased++
		}
	}
	return windows, leased
}

// Open logs in and returns a liveBrowserSession. The returned release tears the
// browser down and frees the pool slot. One-shot: NOT shared with the warm window,
// so production handlers use GetOrOpen instead — a second concurrent login for the
// same CNIC costs a second browser and a second Cloudflare/reCAPTCHA pass.
func (p *BrowserIdentitySessionProvider) Open(ctx context.Context, cnic, password string) (cgp.IdentitySession, func(), error) {
	s, _, rel, err := p.OpenLive(ctx, cnic, password)
	return s, rel, err
}

// OpenLive is Open for a held live session, additionally returning the flow
// `session` instance read off the post-login hub — done here where the browser
// context is in hand and the hub's async region can be waited for (a caller holding
// only the cgp.Session interface cannot read the current DOM).
func (p *BrowserIdentitySessionProvider) OpenLive(ctx context.Context, cnic, password string) (cgp.IdentitySession, string, func(), error) {
	timeout := p.SessionTimeout
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	sess, err := p.Pool.Acquire(ctx, cnic, timeout)
	if err != nil {
		return nil, "", func() {}, err
	}
	lctx, done := boundTo(sess.Ctx, ctx)
	defer done()
	res, err := cgp.Login(lctx, p.Endpoints, LoginCNIC(cnic), password)
	if err != nil {
		sess.Release()
		return nil, "", func() {}, err
	}
	if !res.OK {
		lvlog("CDC sign-in refused: %s", res.Refusal)
		sess.Release()
		return nil, "", func() {}, ErrBadCredentials
	}
	instance := readProfileInstance(lctx)
	return newLiveSession(sess.Ctx, p.Endpoints.BaseURL, p.Pace), instance, sess.Release, nil
}

func readProfileInstance(ctx context.Context) string {
	home, e := cgp.ReadHomeHTML(ctx, 20*time.Second)
	if e != nil {
		return ""
	}
	return instanceFromHome(home)
}

func instanceFromHome(home string) string {
	for _, s := range cgp.ParseHubSections(home) {
		if s.Route == "profile-validation" && s.Href != "" {
			if i := indexAfter(s.Href, "session="); i != "" {
				return i
			}
		}
	}
	return ""
}

// hubHasFlowLinks is the parked-cookie liveness signal: a stale APEX cookie does
// not always raise — CGP serves a login page that parses with NO flow links
// (Python _restore_parked_kyc_session / ResumeNavigator.open_home).
func hubHasFlowLinks(home string) bool {
	return len(cgp.ParseHubSections(home)) > 0
}

// indexAfter returns the query value following key in a URL-ish string ("" if absent).
func indexAfter(href, key string) string {
	i := indexOf(href, key)
	if i < 0 {
		return ""
	}
	rest := href[i+len(key):]
	for j := 0; j < len(rest); j++ {
		if rest[j] == '&' || rest[j] == '"' || rest[j] == ' ' {
			return rest[:j]
		}
	}
	return rest
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// SessionKey scopes an applicant's warm CDC session (live window, parked cookie,
// registration window) to the broker that opened it. Two brokers onboarding the
// same person never share one: a live session is only ever reused by the broker
// whose applicant it is, so a second broker cannot ride it without supplying (and,
// for the retained credential, proving) the password.
func SessionKey(tenant, cnic string) string {
	if tenant == "" {
		return cnic
	}
	return tenant + "|" + cnic
}

// LoginCNIC is the CNIC inside a SessionKey — what CDC's login form takes.
func LoginCNIC(key string) string {
	if i := strings.LastIndexByte(key, '|'); i >= 0 {
		return key[i+1:]
	}
	return key
}
