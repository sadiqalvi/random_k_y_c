// Package worker is the KYC job worker pool (SOP-12 §6): N goroutines claim jobs
// from the durable store (FOR UPDATE SKIP LOCKED, so concurrency is bounded by N
// and no job is double-processed), dispatch each to a step Handler, and mark it
// COMPLETED / RETRY (with backoff) / FAILED (terminal → DLQ). A reaper re-queues
// jobs orphaned by a crashed worker. The actual per-step browser logic lives in
// Handlers registered on the pool; the pool itself is transport-agnostic and
// unit-testable without a browser.
//
// A Pool can be scoped to a LANE (Config.Steps): the service runs one lane per
// CDC portal page (see lane.go and internal/steps/lanes.go), each with its own
// goroutines and its own job timeout, so a slow or hung page can never occupy
// another page's workers.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Handler drives one onboarding step for a claimed job. Returning nil => COMPLETED.
// Returning a *TerminalError => FAILED (no retry). Any other error => RETRY with
// backoff, until MaxAttempts, after which it is FAILED (DLQ).
//
// ctx ends when the job times out, when its claim is lost (reaped and re-claimed
// elsewhere) or when the worker shuts down. Handlers MUST pass it to every browser
// call — that is what makes the timeout real.
type Handler func(ctx context.Context, job store.Job) error

// TerminalError signals a permanent failure that must not be retried (e.g. a CGP
// rejection, an unknown step). Mirrors the broker OMS's TejoreeRejectedError.
type TerminalError struct {
	Reason string
	Kind   string // internal/errlog's kind, when the step knows it (TerminalKind)
}

func (e *TerminalError) Error() string { return e.Reason }

// ErrorKind is the kind the step named, for internal/errlog.ForJob ("" = not named).
func (e *TerminalError) ErrorKind() string { return e.Kind }

// Terminal lets internal/errlog (which worker imports) tell a final refusal from a
// fault without importing worker.
func (e *TerminalError) Terminal() bool { return true }

// Terminal wraps a reason as a TerminalError.
func Terminal(reason string) error { return &TerminalError{Reason: reason} }

// TerminalKind is Terminal with the error log's kind named by the step (partner
// report H53, 2026-11-23: a submission CDC would not take read as "refused").
func TerminalKind(kind, reason string) error { return &TerminalError{Reason: reason, Kind: kind} }

// IsTerminal reports whether err is a TerminalError.
func IsTerminal(err error) bool {
	var te *TerminalError
	if errors.As(err, &te) {
		return true
	}
	// A step's own final error of another type (opshold.HoldError, 2026-12-14): final too, so
	// with the ops hold off (KYC_OPS_HOLD=off) it fails at once, as the stop it replaced did.
	var final interface{ Terminal() bool }
	if errors.As(err, &final) && final.Terminal() {
		return true
	}
	// Retrying a human verification challenge can dispatch fresh OTPs and spend
	// one-time session state. Domain errors may explicitly require user action;
	// ordinary transport/session errors retain their existing retry policy.
	var action interface{ RequiresUserAction() bool }
	return errors.As(err, &action) && action.RequiresUserAction()
}

// errClaimLost is the cancellation cause when a running job's claim is fenced off.
var errClaimLost = errors.New("job claim lost (reaped and re-claimed elsewhere)")

// Registry maps step name -> Handler.
type Registry struct{ handlers map[string]Handler }

func NewRegistry() *Registry { return &Registry{handlers: map[string]Handler{}} }

func (r *Registry) Register(step string, h Handler) { r.handlers[step] = h }

// Steps lists the registered step names (sorted).
func (r *Registry) Steps() []string {
	out := make([]string, 0, len(r.handlers))
	for s := range r.handlers {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// execute dispatches a job to its handler, or a TerminalError if the step is unknown.
func (r *Registry) execute(ctx context.Context, job store.Job) error {
	h, ok := r.handlers[job.Step]
	if !ok {
		return Terminal("no handler registered for step " + job.Step)
	}
	return h(ctx, job)
}

// Heartbeater lets the pool publish liveness (e.g. to Redis). Optional; nil skips.
type Heartbeater interface {
	Beat(ctx context.Context, workerID string) error
}

// Config tunes the pool.
type Config struct {
	// Name labels this pool (its lane) in logs and in the claimed jobs' worker id.
	Name string
	// Steps restricts the pool to these job steps (its lane). Empty = claim any
	// step (a single catch-all pool — the pre-lane behaviour, still used in tests).
	Steps []string

	Concurrency       int           // number of worker goroutines (bound on in-flight jobs)
	PollInterval      time.Duration // idle poll cadence when no job is available
	MaxAttempts       int           // retries before a job is dead-lettered
	BaseBackoff       time.Duration // first retry delay; doubles per attempt (capped)
	MaxBackoff        time.Duration
	StaleAfter        time.Duration // a CLAIMED job with no touch older than this is reaped
	ReaperInterval    time.Duration
	DisableReaper     bool          // lanes after the first leave reaping to one pool
	HeartbeatInterval time.Duration // optional Redis/process liveness (Heartbeater)
	ClaimHeartbeat    time.Duration // renew the job's claim while its handler runs
	JobTimeout        time.Duration // cancel a hung handler so the claim is released
	Logger            *log.Logger
	// OnDeadLetter, when set, is told of every job that failed for good (its last
	// try or a final error), after it is stored (owner, 2026-11-23: a failed
	// submission is told to the owner; steps.SubmissionDeadLetter). It runs in its
	// own goroutine, so a slow mail never holds the lane.
	OnDeadLetter func(job store.Job, reason string)

	// The silent ops hold (internal/opshold; owner 2026-12-14, D1 to D9). OpsHold on: a
	// submission whose stop is pyPSX's to fix is held (WAITING_PYPSX) instead of failing,
	// and its pyPSX faults never reach the partners' error log (D8). Build names this
	// worker's binary on the hold (opshold.Build). HoldStaleTries > 0: a submission the
	// worker stopped during that many times is held by the reaper instead of re-queued.
	OpsHold        bool
	Build          string
	HoldStaleTries int
	// OnOpsHold, when set, is told of every hold (it nudges opshold.Loop, which emails the
	// team). It must not block.
	OnOpsHold func(job store.Job)
	// Paused, when set, is asked before every claim with the lane's steps; true: claim
	// nothing now (the submission lane breaker, D6: opshold.Pauser answers true only for the
	// submission lane).
	Paused func(ctx context.Context, steps []string) bool
}

// DefaultConfig returns sane defaults.
//
// StaleAfter is intentionally shorter than a typical client poll timeout (90s):
// a crashed/hung worker must not leave every later job for that application
// stuck in PENDING behind the serial-per-app claim lock. Active handlers keep
// the claim fresh via ClaimHeartbeat so a legitimate cold CDC login is not
// reaped mid-flight.
func DefaultConfig() Config {
	return Config{
		Concurrency:       2,
		PollInterval:      500 * time.Millisecond,
		MaxAttempts:       8,
		BaseBackoff:       2 * time.Second,
		MaxBackoff:        5 * time.Minute,
		StaleAfter:        25 * time.Second,
		ReaperInterval:    5 * time.Second,
		HeartbeatInterval: 5 * time.Second,
		ClaimHeartbeat:    5 * time.Second,
		JobTimeout:        3 * time.Minute,
		Logger:            log.Default(),
		OpsHold:           true,
	}
}

// Pool is the running worker pool.
type Pool struct {
	st       store.Store
	reg      *Registry
	cfg      Config
	hb       Heartbeater // optional
	workerID string

	// Prepare, when set, decorates a claimed job just before dispatch (e.g. the
	// credential-vault preparer that injects the parked password into the payload).
	// A returned error is classified like a handler error.
	Prepare func(ctx context.Context, job store.Job) (store.Job, error)
	// OnSuccess, when set, runs after a job COMPLETEs (e.g. purge the vault after
	// the final CDC submit). Errors are the hook's own to log; they never un-complete
	// the job.
	OnSuccess func(ctx context.Context, job store.Job)

	activeMu sync.Mutex
	active   map[string]int // job id -> claimed attempt, for jobs this pool is running
}

// New builds a pool. hb may be nil.
func New(st store.Store, reg *Registry, cfg Config, hb Heartbeater) *Pool {
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	if cfg.Logger == nil {
		cfg.Logger = log.Default()
	}
	host, _ := os.Hostname()
	id := fmt.Sprintf("kyc-worker:%s:%d", host, os.Getpid())
	if cfg.Name != "" {
		id += ":" + cfg.Name
	}
	return &Pool{
		st: st, reg: reg, cfg: cfg, hb: hb,
		workerID: id,
		active:   make(map[string]int),
	}
}

// WorkerID is this pool's identity (stamped on claimed jobs).
func (p *Pool) WorkerID() string { return p.workerID }

// Name is the pool's lane name ("" for a catch-all pool).
func (p *Pool) Name() string { return p.cfg.Name }

// Steps is the pool's lane filter (nil = any step).
func (p *Pool) Steps() []string { return p.cfg.Steps }

// Concurrency is the number of worker goroutines.
func (p *Pool) Concurrency() int { return p.cfg.Concurrency }

// Run starts the pool and blocks until ctx is cancelled. On startup it reaps any
// jobs left CLAIMED by a previous (crashed) run.
func (p *Pool) Run(ctx context.Context) {
	if !p.cfg.DisableReaper {
		if n, err := p.st.RecoverStaleJobs(ctx, p.cfg.StaleAfter); err != nil {
			p.cfg.Logger.Printf("[kyc-worker] startup reaper error: %v", err)
		} else if n > 0 {
			p.cfg.Logger.Printf("[kyc-worker] startup reaper recovered %d job(s)", n)
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < p.cfg.Concurrency; i++ {
		wg.Add(1)
		go func(id int) { defer wg.Done(); p.loop(ctx, id) }(i)
	}
	wg.Add(1)
	go func() { defer wg.Done(); p.reaperLoop(ctx) }()
	if p.hb != nil {
		wg.Add(1)
		go func() { defer wg.Done(); p.heartbeatLoop(ctx) }()
	}
	wg.Wait()
}

func (p *Pool) loop(ctx context.Context, id int) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if p.cfg.Paused != nil && p.cfg.Paused(ctx, p.cfg.Steps) {
			if sleepCtx(ctx, p.cfg.PollInterval) {
				return
			}
			continue
		}
		job, err := p.st.ClaimJobFor(ctx, p.workerID, p.cfg.Steps)
		if err != nil {
			if ctx.Err() == nil {
				p.cfg.Logger.Printf("[kyc-worker %s/%d] claim error: %v", p.cfg.Name, id, err)
			}
			if sleepCtx(ctx, p.cfg.PollInterval) {
				return
			}
			continue
		}
		if job == nil {
			if sleepCtx(ctx, p.cfg.PollInterval) {
				return
			}
			continue
		}
		p.handle(ctx, *job)
	}
}

// storeCtx is for the job's own bookkeeping writes: they must still land when the
// worker is shutting down (a cancelled ctx would leave the job CLAIMED until the
// next start's reaper), but never hang.
func storeCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

func (p *Pool) handle(ctx context.Context, job store.Job) {
	attempt := job.Attempts
	p.markActive(job.ID, attempt)
	defer p.unmarkActive(job.ID)

	jobCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if p.cfg.JobTimeout > 0 {
		var cancelT context.CancelFunc
		jobCtx, cancelT = context.WithTimeout(jobCtx, p.cfg.JobTimeout)
		defer cancelT()
	}

	// Renew the claim immediately (so a reaper tick in the first few seconds cannot
	// steal it) and then for as long as the HANDLER runs — not merely until jobCtx
	// ends: a handler still unwinding after a timeout must not be reaped and re-run
	// in parallel. A renewal that finds the claim gone cancels the job.
	stopRenew := p.renewLoop(ctx, job.ID, attempt, cancel)
	defer stopRenew()

	defer func() {
		if r := recover(); r != nil {
			p.cfg.Logger.Printf("[kyc-worker %s] PANIC in job %s step=%s: %v", p.cfg.Name, job.ID, job.Step, r)
			p.fail(ctx, job, attempt, fmt.Errorf("worker panic: %v", r))
		}
	}()

	// Persist the pin before credentials or a portal operation can run. Retries
	// reuse it, including after a release or restart (repair plan phase 1).
	if maps, ok := p.st.(store.CDCMaps); ok {
		version, err := maps.PinClaimedCDCJob(jobCtx, job.ID, p.workerID, attempt)
		if err != nil {
			p.fail(ctx, job, attempt, err)
			return
		}
		snapshot, err := maps.LoadCDCMap(jobCtx, version)
		if err != nil {
			p.fail(ctx, job, attempt, err)
			return
		}
		job.CDCMapVersion = version
		jobCtx = cdcmap.WithSnapshot(jobCtx, snapshot)
		if watcher, ok := p.st.(store.CDCWatch); ok {
			jobCtx = cdcmap.WithObserver(jobCtx, store.NewCDCObserver(watcher, job))
		}
		// Answers to questions CDC added, for fields the map marks "ask"
		// (owner, 2026-10-30). Read only; a missing draft is no answers.
		jobCtx = cdcmap.WithAnswers(jobCtx, observedAnswers(jobCtx, p.st, job))
	}

	// Prepare, when set, decorates the claimed job before dispatch — the KYC
	// credential vault uses it to inject the parked CGP password into the payload
	// at execution time, so a plaintext secret never lives in kyc_jobs.payload. A
	// prepare failure flows through the same terminal/retry classification (a
	// missing/expired credential is terminal; a transient store error retries).
	if p.Prepare != nil {
		prepared, err := p.Prepare(jobCtx, job)
		if err != nil {
			p.fail(ctx, job, attempt, err)
			return
		}
		job = prepared
	}

	started := time.Now()
	err := p.reg.execute(jobCtx, job)
	if errors.Is(context.Cause(jobCtx), errClaimLost) {
		p.cfg.Logger.Printf("[kyc-worker %s] job %s step=%s: claim lost while running — outcome discarded", p.cfg.Name, job.ID, job.Step)
		return
	}
	if err == nil {
		sctx, scancel := storeCtx(ctx)
		ok, e := p.st.CompleteClaimedJob(sctx, job.ID, p.workerID, attempt)
		scancel()
		switch {
		case e != nil:
			p.cfg.Logger.Printf("[kyc-worker %s] complete %s failed: %v", p.cfg.Name, job.ID, e)
		case !ok:
			p.cfg.Logger.Printf("[kyc-worker %s] complete %s ignored: claim no longer ours", p.cfg.Name, job.ID)
			return
		}
		p.recordTry(ctx, job, attempt, started, store.OutcomeCompleted, "", "")
		// OnSuccess, when set, runs the post-completion lifecycle — the vault uses
		// it to PURGE the parked credential once the final CDC submit succeeds.
		if p.OnSuccess != nil {
			p.OnSuccess(ctx, job)
		}
		return
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(jobCtx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("job timed out after %s: %w", p.cfg.JobTimeout, err)
	}
	p.failSince(ctx, job, attempt, err, started)
}

// recordTry writes one try to the run log (store.RunLog; owner, 2026-11-07: every
// person's runs are kept to find errors later). A store without one, or a write that
// fails, never changes the job's outcome.
func (p *Pool) recordTry(ctx context.Context, job store.Job, attempt int, started time.Time, outcome, waitPage, errText string) {
	rl, ok := p.st.(store.RunLog)
	if !ok {
		return
	}
	sctx, cancel := storeCtx(ctx)
	defer cancel()
	seconds := 0.0
	if !started.IsZero() {
		seconds = time.Since(started).Seconds()
	}
	if e := rl.RecordJobEvent(sctx, store.JobEvent{At: time.Now().UTC(), JobID: job.ID, ApplicationID: job.ApplicationID, Tenant: job.Tenant, Step: job.Step, Outcome: outcome, Attempt: attempt, Seconds: seconds, WaitPage: waitPage, MapVersion: job.CDCMapVersion, Error: errText}); e != nil {
		p.cfg.Logger.Printf("[kyc-worker %s] run log: %s not recorded", p.cfg.Name, job.ID)
	}
}

// renewLoop keeps the job's claim fresh until stop is called. If the store reports
// the claim is no longer ours, it cancels the job with errClaimLost.
func (p *Pool) renewLoop(ctx context.Context, jobID string, attempt int, cancel context.CancelCauseFunc) (stop func()) {
	renew := func() bool {
		sctx, scancel := storeCtx(ctx)
		defer scancel()
		ok, err := p.st.RenewJobLease(sctx, jobID, p.workerID, attempt)
		if err != nil {
			p.cfg.Logger.Printf("[kyc-worker %s] renew claim %s: %v", p.cfg.Name, jobID, err)
			return true // transient store error: keep going
		}
		if !ok {
			p.cfg.Logger.Printf("[kyc-worker %s] job %s: claim lost — cancelling it", p.cfg.Name, jobID)
			cancel(errClaimLost)
			return false
		}
		return true
	}
	if !renew() {
		return func() {}
	}
	interval := p.cfg.ClaimHeartbeat
	if interval <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if !renew() {
					return
				}
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

// fail classifies err and either dead-letters (terminal or attempts exhausted) or
// requeues the job with backoff. Fenced: a claim that is no longer ours is left
// alone (whoever holds it now records the outcome).
func (p *Pool) fail(ctx context.Context, job store.Job, attempt int, err error) {
	p.failSince(ctx, job, attempt, err, time.Time{})
}

// failSince is fail for a try that ran from started (zero: it did not get to run).
func (p *Pool) failSince(ctx context.Context, job store.Job, attempt int, err error, started time.Time) {
	var hold *cdcmap.HoldError
	if errors.As(err, &hold) {
		if watcher, ok := p.st.(store.CDCWatch); ok {
			sctx, cancel := storeCtx(ctx)
			defer cancel()
			if _, e := watcher.HoldClaimedCDCJob(sctx, job.ID, p.workerID, attempt, hold.Page); e != nil {
				p.cfg.Logger.Printf("[kyc-worker] could not hold CDC job %s: %v", job.ID, e)
			}
			p.recordTry(ctx, job, attempt, started, store.OutcomeHeld, hold.Page, err.Error())
			p.recordError(ctx, job, store.OutcomeHeld, err)
			return
		}
	}
	if p.holdForOps(ctx, job, attempt, err, started) {
		return
	}
	terminal := IsTerminal(err) || attempt >= p.cfg.MaxAttempts
	sctx, scancel := storeCtx(ctx)
	defer scancel()
	if terminal {
		reason := err.Error()
		if attempt >= p.cfg.MaxAttempts && !IsTerminal(err) {
			reason = fmt.Sprintf("max attempts (%d) reached: %s", p.cfg.MaxAttempts, reason)
		}
		if ok, e := p.st.FailClaimedJob(sctx, job.ID, p.workerID, attempt, reason, true, 0); e != nil {
			p.cfg.Logger.Printf("[kyc-worker %s] dead-letter %s failed: %v", p.cfg.Name, job.ID, e)
		} else if !ok {
			p.cfg.Logger.Printf("[kyc-worker %s] dead-letter %s ignored: claim no longer ours", p.cfg.Name, job.ID)
			return
		}
		p.cfg.Logger.Printf("[kyc-worker %s] job %s step=%s DEAD-LETTERED: %s", p.cfg.Name, job.ID, job.Step, reason)
		p.recordTry(ctx, job, attempt, started, store.OutcomeFailed, "", reason)
		p.recordError(ctx, job, store.OutcomeFailed, err)
		if p.cfg.OnDeadLetter != nil {
			go p.cfg.OnDeadLetter(job, reason)
		}
		return
	}
	delay := p.backoff(attempt)
	if ok, e := p.st.FailClaimedJob(sctx, job.ID, p.workerID, attempt, err.Error(), false, delay); e != nil {
		p.cfg.Logger.Printf("[kyc-worker %s] requeue %s failed: %v", p.cfg.Name, job.ID, e)
	} else if !ok {
		p.cfg.Logger.Printf("[kyc-worker %s] requeue %s ignored: claim no longer ours", p.cfg.Name, job.ID)
		return
	}
	p.recordTry(ctx, job, attempt, started, store.OutcomeRetry, "", err.Error())
	p.recordError(ctx, job, store.OutcomeRetry, err)
}

// holdForOps holds a submission whose stop is pyPSX's to fix (opshold.Classify), and
// reports whether it did. Held: the person and the partner read it as being sent, nothing
// goes to the partners' error log (D8), and the team is told (OnOpsHold). A hold that cannot
// be written leaves the try to the usual retry or dead letter.
func (p *Pool) holdForOps(ctx context.Context, job store.Job, attempt int, err error, started time.Time) bool {
	if !p.cfg.OpsHold {
		return false
	}
	hs, ok := p.st.(store.OpsHolds)
	if !ok {
		return false
	}
	spec, hold := opshold.Classify(job, attempt, p.cfg.MaxAttempts, err)
	if !hold {
		return false
	}
	spec.Build = p.cfg.Build
	sctx, cancel := storeCtx(ctx)
	defer cancel()
	held, e := hs.HoldClaimedOpsJob(sctx, job.ID, p.workerID, attempt, spec)
	if e != nil {
		p.cfg.Logger.Printf("[kyc-worker %s] could not hold job %s for pyPSX (%v): handled as before", p.cfg.Name, job.ID, e)
		return false
	}
	if !held {
		p.cfg.Logger.Printf("[kyc-worker %s] hold %s ignored: claim no longer ours", p.cfg.Name, job.ID)
		return true
	}
	p.cfg.Logger.Printf("[kyc-worker %s] job %s step=%s HELD for pyPSX: fault=%s signature=%s", p.cfg.Name, job.ID, job.Step, spec.Fault, spec.Signature)
	p.recordTry(ctx, job, attempt, started, store.OutcomeHeld, spec.Page, err.Error())
	if p.cfg.OnOpsHold != nil {
		p.cfg.OnOpsHold(job)
	}
	return true
}

// recordError writes a failed, retried or held try to the partners' error log
// (store.ErrorLog; owner, 2026-11-21: partners see every error their applicants
// meet). Only the kind and category (internal/errlog): never the error's text,
// which can carry CDC's words and the person's details. Only the payload's
// sub_step is read. A store without the log, or a write that fails, never
// changes the job's outcome.
func (p *Pool) recordError(ctx context.Context, job store.Job, outcome string, err error) {
	el, ok := p.st.(store.ErrorLog)
	if !ok || job.Tenant == "" {
		return
	}
	var payload struct {
		SubStep string `json:"sub_step"`
	}
	_ = json.Unmarshal(job.Payload, &payload)
	sctx, cancel := storeCtx(ctx)
	defer cancel()
	e := store.ErrorEntry{At: time.Now().UTC(), Tenant: job.Tenant, ApplicationID: job.ApplicationID, Source: errlog.SourceStep,
		Kind: errlog.ForJob(err), Category: errlog.StepCategory(job.Step, payload.SubStep), Step: job.Step, JobID: job.ID, Outcome: outcome}
	// CDC's validation names its question: the entry does too, by pyPSX's key
	// (2026-12-09, b4931fa1: "CDC refused this answer" with no question). A question
	// the person never answers (pyPSX or CDC fills it) is pyPSX's fault, not theirs.
	if e.Kind == errlog.CDCRefused {
		if r, ok := errlog.RefusedField(err); ok {
			e.Category, e.Field = r.Category, r.Field
			if r.PyPSXFills {
				e.Kind = errlog.PyPSXFault
			}
		}
	}
	// A submission's own faults are pyPSX's team's, never the partner's (D8, 2026-12-14):
	// retried, then held and replayed (opshold). The run log keeps every try.
	if p.cfg.OpsHold && opshold.QuietInPartnerLog(job.Step, e.Kind) {
		return
	}
	if e2 := el.RecordErrors(sctx, []store.ErrorEntry{e}); e2 != nil {
		p.cfg.Logger.Printf("[kyc-worker %s] error log: %s not recorded", p.cfg.Name, job.ID)
	}
}

// backoff = BaseBackoff * 2^(attempts-1), capped at MaxBackoff.
func (p *Pool) backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := p.cfg.BaseBackoff
	for i := 1; i < attempts; i++ {
		d *= 2
		if d >= p.cfg.MaxBackoff {
			return p.cfg.MaxBackoff
		}
	}
	if d > p.cfg.MaxBackoff {
		d = p.cfg.MaxBackoff
	}
	return d
}

func (p *Pool) reaperLoop(ctx context.Context) {
	t := time.NewTicker(p.cfg.ReaperInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.touchActive(ctx)
			if p.cfg.DisableReaper {
				continue
			}
			p.holdStale(ctx)
			if n, err := p.st.RecoverStaleJobs(ctx, p.cfg.StaleAfter); err != nil {
				if ctx.Err() == nil {
					p.cfg.Logger.Printf("[kyc-worker] reaper error: %v", err)
				}
			} else if n > 0 {
				p.cfg.Logger.Printf("[kyc-worker] reaper recovered %d job(s)", n)
			}
		}
	}
}

// holdStale holds, before the reaper re-queues them, the stale submissions the worker
// stopped during HoldStaleTries times: a worker that dies on one each time would otherwise
// run it for ever, since a re-queued job never meets the attempt limit.
func (p *Pool) holdStale(ctx context.Context) {
	if !p.cfg.OpsHold || p.cfg.HoldStaleTries <= 0 {
		return
	}
	hs, ok := p.st.(store.OpsHolds)
	if !ok {
		return
	}
	held, err := hs.HoldStaleSubmissions(ctx, p.cfg.StaleAfter, p.cfg.HoldStaleTries, opshold.InterruptedSpec(p.cfg.Build))
	if err != nil {
		if ctx.Err() == nil {
			p.cfg.Logger.Printf("[kyc-worker] reaper: stale submissions not held: %v", err)
		}
		return
	}
	for _, h := range held {
		p.cfg.Logger.Printf("[kyc-worker] reaper: job %s step=submission HELD for pyPSX: the worker stopped during it %d times", h.JobID, h.Attempts)
		if p.cfg.OnOpsHold != nil {
			p.cfg.OnOpsHold(store.Job{ID: h.JobID, ApplicationID: h.ApplicationID, Tenant: h.Tenant, Step: h.Step})
		}
	}
}

func (p *Pool) markActive(id string, attempt int) {
	p.activeMu.Lock()
	p.active[id] = attempt
	p.activeMu.Unlock()
}

func (p *Pool) unmarkActive(id string) {
	p.activeMu.Lock()
	delete(p.active, id)
	p.activeMu.Unlock()
}

// touchActive renews every job this pool is running (belt and braces beside each
// job's own renew loop, so a reaper tick never races a slow store write).
func (p *Pool) touchActive(ctx context.Context) {
	p.activeMu.Lock()
	ids := make(map[string]int, len(p.active))
	for id, a := range p.active {
		ids[id] = a
	}
	p.activeMu.Unlock()
	for id, attempt := range ids {
		sctx, cancel := storeCtx(ctx)
		_, _ = p.st.RenewJobLease(sctx, id, p.workerID, attempt)
		cancel()
	}
}

func (p *Pool) heartbeatLoop(ctx context.Context) {
	t := time.NewTicker(p.cfg.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := p.hb.Beat(ctx, p.workerID); err != nil {
				p.cfg.Logger.Printf("[kyc-worker] heartbeat error: %v", err)
			}
		}
	}
}

// sleepCtx sleeps for d or until ctx is done; returns true if ctx is done.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-t.C:
		return false
	}
}

// observedAnswers reads the person's answers to CDC questions pyPSX did not
// know (draft sections "observed:<source>", saved by the extra questions path),
// keyed by CDC name. Values only travel to the submit; nothing is logged.
func observedAnswers(ctx context.Context, st store.Store, job store.Job) map[string]string {
	drafts, ok := st.(interface {
		GetDraft(context.Context, string, string) (store.Draft, error)
	})
	if !ok {
		return nil
	}
	draft, err := drafts.GetDraft(ctx, job.Tenant, job.ApplicationID)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for name, raw := range draft.Sections {
		if !strings.HasPrefix(name, "observed:") {
			continue
		}
		var saved struct {
			Answers map[string]any `json:"answers"`
		}
		if json.Unmarshal(raw, &saved) != nil {
			continue
		}
		for id, v := range saved.Answers {
			if !strings.HasPrefix(id, "P") {
				continue
			}
			switch x := v.(type) {
			case string:
				out[id] = x
			case bool:
				if x {
					out[id] = "Y"
				}
			case float64:
				out[id] = strconv.FormatFloat(x, 'f', -1, 64)
			}
		}
	}
	return out
}
