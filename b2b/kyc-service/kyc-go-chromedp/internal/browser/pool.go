package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/proxy"
)

// Isolation modes for Pool sessions.
const (
	// IsolationContext (default) runs ONE shared Chrome process and gives every
	// session its own BrowserContext — a separate cookie jar, cache, storage and
	// network context, like an incognito profile — inside it. This is the Python
	// worker's model (browser.py: one shared browser, browser.new_context() per
	// applicant): about half the memory of a process per applicant and a session
	// opens in well under a second, because Chrome is already running.
	IsolationContext = "context"
	// IsolationProcess launches a fresh Chrome process per session (the original
	// Go model). Kept as a fallback: KYC_BROWSER_ISOLATION=process.
	IsolationProcess = "process"
)

// startTimeout bounds launching the shared Chrome and opening a session's tab.
// Neither may wait forever: a wedged Chrome must surface as an error the job can
// retry, never as a worker lane that silently stops.
const startTimeout = 45 * time.Second

// Pool bounds how many applicant sessions run at once and hands each one its own
// isolated browser identity. Because CGP binds a session to one cookie jar per
// applicant, sessions never share cookies: in the default IsolationContext mode
// each session is a separate BrowserContext of one shared Chrome; in
// IsolationProcess mode each is its own Chrome process. Release tears the
// session's context (or process) down.
type Pool struct {
	sem       chan struct{}
	cfg       Config
	isolation string
	proxies   *proxy.Pool // optional egress-IP diversity (nil/empty => direct)

	mu       sync.Mutex
	evictors []Evictor

	// The shared Chrome (IsolationContext only). Launched lazily, relaunched if it
	// dies; every session's context is a child of root.
	bmu        sync.Mutex
	root       context.Context
	rootCancel context.CancelFunc
	lost       <-chan struct{}
	launches   int
	closed     bool
}

// Evictor frees one IDLE, re-creatable browser (e.g. a warm identity window no job
// is using — its cookie is parked, so it restores cheaply) and reports whether it
// did. Acquire calls evictors when every slot is taken, BEFORE it starts waiting.
type Evictor func() bool

// AddEvictor registers an Evictor. Only register holders whose browsers can be
// recreated: a signup window mid-OTP cannot (page 66 must be the same render).
func (p *Pool) AddEvictor(e Evictor) {
	p.mu.Lock()
	p.evictors = append(p.evictors, e)
	p.mu.Unlock()
}

func (p *Pool) evictOne() bool {
	p.mu.Lock()
	evs := append([]Evictor(nil), p.evictors...)
	p.mu.Unlock()
	for _, e := range evs {
		if e() {
			return true
		}
	}
	return false
}

// NewPool creates a pool allowing at most n concurrent sessions (n<=0 => 1).
// The isolation mode is cfg.Isolation, else KYC_BROWSER_ISOLATION, else
// IsolationContext.
func NewPool(n int, cfg Config) *Pool {
	if n <= 0 {
		n = 1
	}
	iso := strings.ToLower(strings.TrimSpace(cfg.Isolation))
	if iso == "" {
		iso = strings.ToLower(strings.TrimSpace(os.Getenv("KYC_BROWSER_ISOLATION")))
	}
	if iso != IsolationProcess {
		iso = IsolationContext
	}
	return &Pool{sem: make(chan struct{}, n), cfg: cfg, isolation: iso}
}

// WithProxies attaches an egress-proxy pool so each session gets a stable egress
// IP (SOP-12 §8.2). Pass nil/empty to keep direct egress.
func (p *Pool) WithProxies(pp *proxy.Pool) *Pool { p.proxies = pp; return p }

// Capacity is the maximum number of concurrent sessions.
func (p *Pool) Capacity() int { return cap(p.sem) }

// InUse is how many session slots are currently held.
func (p *Pool) InUse() int { return len(p.sem) }

// Isolation reports the pool's mode (IsolationContext or IsolationProcess).
func (p *Pool) Isolation() string { return p.isolation }

// ChromeLaunches is how many times the shared Chrome has been started (1 in a
// healthy run; more means it died and was relaunched). Always 0 in process mode.
func (p *Pool) ChromeLaunches() int {
	p.bmu.Lock()
	defer p.bmu.Unlock()
	return p.launches
}

// Warm starts the shared Chrome now instead of on the first applicant's session
// (Python: warm_shared_browser at service startup) — launching it is the slowest
// part of opening a session. A no-op in process mode or when already running.
func (p *Pool) Warm(ctx context.Context) error {
	if p.isolation == IsolationProcess {
		return nil
	}
	_, err := p.sharedRoot(ctx)
	return err
}

// Close shuts the shared Chrome down (every open session with it). Sessions
// acquired afterwards fail with ErrPoolClosed.
func (p *Pool) Close() {
	p.bmu.Lock()
	defer p.bmu.Unlock()
	p.closed = true
	if p.rootCancel != nil {
		p.rootCancel()
		p.root, p.rootCancel, p.lost = nil, nil, nil
	}
}

// Session is an acquired browser identity: a chromedp context whose lifetime is
// the session's own (see Acquire), never the job that opened it.
type Session struct {
	Ctx context.Context

	once    sync.Once
	release func()
}

// Release tears the session down (its BrowserContext or its Chrome process) and
// frees the pool slot. Safe to call more than once and from several goroutines.
func (s *Session) Release() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		if s.release != nil {
			s.release()
		}
	})
}

// ErrNoBrowserSlot is wrapped when a caller gave up waiting for a free slot.
var ErrNoBrowserSlot = errors.New("no free browser slot")

// ErrPoolClosed is returned by Acquire after Close.
var ErrPoolClosed = errors.New("browser pool closed")

// Acquire waits (bounded by ctx) for a free slot and returns a Session whose
// browser identity lives for `lifetime` or until Release, bound to the session's
// stable egress proxy if a proxy pool is attached.
//
// Two lifetimes are deliberately separated here, and mixing them was the root of
// two production bugs:
//
//   - The WAIT for a slot is bounded by the caller's ctx. The identity provider used
//     to wait on context.WithoutCancel(ctx), so with every slot held by warm windows
//     a job blocked FOREVER — "the browser does not open" and the worker lane froze.
//   - The SESSION itself is rooted outside the caller (the shared Chrome, or its own
//     context.Background() process), so it outlives the job that opened it. The
//     signup provider used to launch on the job context, so Chrome was killed the
//     moment its first job returned and the next sub-step found a dead window.
//
// The session's tab is created here, on the session's own context: chromedp ties a
// process/target to whichever context the FIRST Run used, so allocating here is
// what makes every later per-operation deadline safe (a timed-out op only cancels
// that op, never the browser).
//
// sessionKey (the applicant/CNIC) fixes the egress for the whole flow — it must
// not change mid-flow (see internal/proxy). Use "" for an unkeyed/dev session.
func (p *Pool) Acquire(ctx context.Context, sessionKey string, lifetime time.Duration) (*Session, error) {
	select {
	case p.sem <- struct{}{}:
	default:
		// Full. Reclaim an idle warm window first rather than make a new applicant
		// wait up to a whole warm TTL for one to age out.
		p.evictOne()
		select {
		case p.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (%d/%d in use): %v", ErrNoBrowserSlot, len(p.sem), cap(p.sem), ctx.Err())
		}
	}
	egress := ""
	if p.proxies != nil && sessionKey != "" {
		egress = p.proxies.For(sessionKey)
	}
	if lifetime <= 0 {
		lifetime = 2 * time.Minute
	}
	var (
		s   *Session
		err error
	)
	if p.isolation == IsolationProcess {
		s, err = p.acquireProcess(ctx, egress, lifetime)
	} else {
		s, err = p.acquireContext(ctx, egress, lifetime)
	}
	if err != nil {
		<-p.sem
		return nil, err
	}
	inner := s.release
	s.release = func() { inner(); <-p.sem }
	return s, nil
}

// acquireProcess launches a dedicated Chrome for the session (IsolationProcess).
func (p *Pool) acquireProcess(ctx context.Context, egress string, lifetime time.Duration) (*Session, error) {
	cfg := p.cfg
	if egress != "" {
		cfg.ProxyServer = egress
	}
	base, cancelBase := context.WithTimeout(context.Background(), lifetime)
	bctx, cancelBrowser, err := Launch(base, cfg)
	if err != nil {
		cancelBase()
		return nil, err
	}
	release := func() { cancelBrowser(); cancelBase() }
	if err := startBounded(ctx, release, func() error { return prepareTab(bctx) }); err != nil {
		return nil, fmt.Errorf("start browser: %w", err)
	}
	return &Session{Ctx: bctx, release: release}, nil
}

// acquireContext opens a new BrowserContext + tab in the shared Chrome
// (IsolationContext). If Chrome turns out to be dead it is relaunched once.
func (p *Pool) acquireContext(ctx context.Context, egress string, lifetime time.Duration) (*Session, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		root, err := p.sharedRoot(ctx)
		if err != nil {
			return nil, err
		}
		// NewIsolatedTab, not chromedp.WithNewBrowserContext: the latter asks for the
		// tab with newWindow=false, which Chrome refuses in a fresh context (see
		// internal/chromex).
		var (
			sctx     context.Context
			teardown func()
		)
		open := func() error {
			var err error
			sctx, teardown, err = chromex.NewIsolatedTab(ctx, root, egress)
			if err != nil {
				return err
			}
			return prepareTab(sctx)
		}
		var once sync.Once
		release := func() {
			once.Do(func() {
				if teardown != nil {
					teardown()
				}
			})
		}
		err = startBounded(ctx, release, open)
		if err == nil {
			timer := time.AfterFunc(lifetime, release)
			return &Session{Ctx: sctx, release: func() { timer.Stop(); release() }}, nil
		}
		lastErr = err
		if ctx.Err() != nil || !p.rootDead(root) {
			break
		}
	}
	return nil, fmt.Errorf("open browser context: %w", lastErr)
}

// sharedRoot returns the running shared Chrome, launching (or relaunching after a
// crash) it when needed. Launch is serialized; concurrent callers share it.
func (p *Pool) sharedRoot(ctx context.Context) (context.Context, error) {
	p.bmu.Lock()
	defer p.bmu.Unlock()
	if p.closed {
		return nil, ErrPoolClosed
	}
	if p.root != nil && !p.rootDeadLocked(p.root) {
		return p.root, nil
	}
	if p.rootCancel != nil {
		p.rootCancel() // reap a dead or disconnected Chrome before replacing it
	}
	cfg := p.cfg
	cfg.ProxyServer = "" // egress is per BrowserContext in this mode
	base, cancelBase := context.WithCancel(context.Background())
	root, cancelRoot, err := Launch(base, cfg)
	if err != nil {
		cancelBase()
		return nil, err
	}
	cancel := func() { cancelRoot(); cancelBase() }
	// The first Run allocates Chrome; it runs on root (never on a deadline ctx, which
	// would kill Chrome when it expired) and is bounded from the outside instead.
	if err := startBounded(ctx, cancel, func() error { return chromedp.Run(root) }); err != nil {
		return nil, fmt.Errorf("start shared chrome: %w", err)
	}
	p.root, p.rootCancel = root, cancel
	p.lost = nil
	if c := chromedp.FromContext(root); c != nil && c.Browser != nil {
		p.lost = c.Browser.LostConnection
	}
	p.launches++
	return root, nil
}

func (p *Pool) rootDead(root context.Context) bool {
	p.bmu.Lock()
	defer p.bmu.Unlock()
	return p.root != root || p.rootDeadLocked(root)
}

func (p *Pool) rootDeadLocked(root context.Context) bool {
	if root.Err() != nil {
		return true
	}
	if p.lost != nil {
		select {
		case <-p.lost:
			return true
		default:
		}
	}
	return false
}

// startBounded runs start (a first chromedp.Run) without putting a deadline on the
// context it runs on, but gives up after startTimeout or when ctx ends — in which
// case teardown is called, which also unblocks start.
func startBounded(ctx context.Context, teardown func(), start func() error) error {
	done := make(chan error, 1)
	go func() { done <- start() }()
	t := time.NewTimer(startTimeout)
	defer t.Stop()
	select {
	case err := <-done:
		if err != nil {
			teardown()
		}
		return err
	case <-t.C:
		teardown()
		return fmt.Errorf("browser did not start within %s", startTimeout)
	case <-ctx.Done():
		teardown()
		return ctx.Err()
	}
}
