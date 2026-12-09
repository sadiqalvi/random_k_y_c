package autorepair

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type Store interface {
	store.CDCRepairStore
	store.CDCMaps
	store.RepairUsageStore
}

// Notifier tells the owner (plan 3.7: a summary each time, no approval step).
type Notifier interface {
	Notify(ctx context.Context, subject, text string) error
}

// PullRequest is one agent fix saved on GitHub (decision 4, plan 3.8).
type PullRequest struct {
	Branch, Title, Body, CommitMessage string
	Draft                              bool
	Files                              map[string][]byte
	// Append adds lines at the end of a file on the base branch (never edits).
	Append map[string][]byte
}
type PRWriter interface {
	OpenPR(context.Context, PullRequest) (string, error)
}

type Runner struct {
	Store         Store
	Model         repair.Client
	DailyRequests int // per provider per Karachi day; the synthetic drill keeps its own 5
	Reader        LiveReader
	Writer        WriteProver
	Identities    []Identity
	// IdentitySource, when set, is read again at every tick so an account the
	// owner adds on the admin dashboard is used the same night (2026-10-31).
	// The fixed Identities (file, vault) come first.
	IdentitySource  func(context.Context) ([]Identity, error)
	fixedIdentities []Identity
	fixedSet        bool
	PR              PRWriter
	Notify          Notifier
	Now             func() time.Time
	MaxAttempts     int
	MonitorRuns     int
	Logf            func(string, ...any)
	// Escalation is the paid agent (DeepSeek), asked only when Model (Gemini)
	// cannot settle a case. DeepSeekDailyUSD caps its estimated spend per
	// Karachi day; DeepSeekPeak is "blocking" (peak hours only when applicants
	// are held), "never" or "always".
	Escalation *repair.Client
	// MajorFirst sends major changes to Escalation first (MajorCases), with
	// MajorThinking as DeepSeek's thinking level for them.
	MajorFirst       bool
	MajorThinking    string
	DeepSeekDailyUSD float64
	DeepSeekPeak     string
	// F29 caps (budget.go): model requests per repair per day (6), DeepSeek per
	// repair per day (2) and for all repairs per day (10). Zero takes the default.
	RepairDailyRequests   int
	DeepSeekPerRepair     int
	DeepSeekDailyRequests int
}

// State is kept on the repair row (decisions column). Names and words only.
type State struct {
	Cases        []repair.CDCCase     `json:"cases,omitempty"`
	Decisions    []repair.CDCDecision `json:"decisions,omitempty"`
	Dispositions []Disposition        `json:"dispositions,omitempty"`
	Rejected     []string             `json:"rejected,omitempty"`
	Provider     string               `json:"provider,omitempty"`
	Model        string               `json:"model,omitempty"`
	Requests     int                  `json:"requests,omitempty"`
	NeededStages []string             `json:"needed_stages,omitempty"`
	Blocking     bool                 `json:"blocking"`
	Escalated    string               `json:"escalated,omitempty"`
	SeenOn       string               `json:"seen_on,omitempty"`
	Note         string               `json:"note,omitempty"`
	// Signature names the change itself: page, kind and control, whatever map
	// it was seen on and whichever account showed it (changeSignature).
	Signature string `json:"signature,omitempty"`
	// Gates are the four gates' verdicts for the candidate (gates.go), in order.
	Gates []GateResult `json:"gates,omitempty"`
	// Budget: what was assessed and what this repair asked today (F29, budget.go).
	Budget Budget `json:"budget,omitempty"`
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}
func (r *Runner) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
		return
	}
	log.Printf("cdc repair: "+format, args...)
}
func (r *Runner) maxAttempts() int {
	if r.MaxAttempts > 0 {
		return r.MaxAttempts
	}
	return 3
}
func (r *Runner) monitorRuns() int {
	if r.MonitorRuns > 0 {
		return r.MonitorRuns
	}
	return 3
}

type group struct {
	key      string
	page     string
	blocking bool
	// submitted: every change in it was seen only on a submitted application.
	submitted bool
	events    []store.CDCChangeEvent
	ids       []string
}

// Tick does one pass. It is safe to call repeatedly: a repair is keyed by its
// base version, page and open change ids, and every step saves its state.
func (r *Runner) Tick(ctx context.Context) error {
	if r.Store == nil {
		return errors.New("repair store required")
	}
	r.refreshIdentities(ctx)
	active, _, err := r.Store.ActiveCDCRelease(ctx)
	if err != nil {
		return err
	}
	repairs, err := r.Store.ListCDCRepairs(ctx, 500)
	if err != nil {
		return err
	}
	cache := map[string]*cdcmap.Snapshot{}
	mapFor := func(version string) *cdcmap.Snapshot {
		if s, ok := cache[version]; ok {
			return s
		}
		s, err := r.Store.LoadCDCMap(ctx, version)
		if err != nil {
			s = nil
		}
		cache[version] = s
		return s
	}
	monitored := false
	for _, rep := range repairs {
		if rep.Status == store.RepairReleased {
			r.monitor(ctx, rep, active, mapFor)
			monitored = true
		}
	}
	if monitored {
		// A rollback changes the active map and reopens changes: read both again.
		if active, _, err = r.Store.ActiveCDCRelease(ctx); err != nil {
			return err
		}
		if repairs, err = r.Store.ListCDCRepairs(ctx, 500); err != nil {
			return err
		}
	}
	byID := map[string]store.CDCRepair{}
	for _, rep := range repairs {
		byID[rep.ID] = rep
	}
	base := mapFor(active)
	if base == nil {
		return errors.New("active CDC map unavailable")
	}
	events, err := r.Store.OpenCDCChanges(ctx)
	if err != nil {
		return err
	}
	groups := map[string]*group{}
	// One repair per page (2026-11-08: a Sahulat and a Normal reading of the
	// same new page made two repairs, two pull requests and two emails). It
	// holds applicants when any of its changes does.
	for _, e := range events {
		// A change only a submitted application showed is kept apart (owner,
		// 2026-11-24): it is held for a person, and in one repair with a real
		// change of the page it would hold that one's fix too.
		key, submitted := e.Page, submittedEvent(e)
		if submitted {
			key += "/submitted"
		}
		g := groups[key]
		if g == nil {
			g = &group{key: key, page: e.Page, submitted: submitted}
			groups[key] = g
		}
		g.blocking = g.blocking || e.Blocking
		g.events = append(g.events, e)
		g.ids = append(g.ids, e.ID)
	}
	live := map[string]bool{}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		g := groups[k]
		id := store.RepairID(active, g.key, g.ids)
		live[id] = true
		rep, ok := byID[id]
		if ok && !store.RepairOpen(rep.Status) {
			continue
		}
		if !ok {
			rep = store.CDCRepair{ID: id, BaseVersion: active, Page: g.page, ChangeIDs: g.ids, Status: store.RepairAssessing}
		}
		if err := r.work(ctx, rep, g, base, mapFor); err != nil {
			r.logf("repair %s: %v", id, err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	// A repair whose changes are no longer open on the active map was overtaken
	// (another release carried them to a new version, or CDC changed back).
	// A hold for the owner too (2026-11-12): pages 71, 72, 146, 107 and 134 stayed
	// "held for the owner" for days after the shipped map knew them and the walk on
	// it read them unchanged. A hold whose change is still open on the active map
	// is live and stays.
	for _, rep := range repairs {
		if live[rep.ID] || rep.Status == store.RepairReleased || (!store.RepairOpen(rep.Status) && rep.Status != store.RepairHeldForOwner) {
			continue
		}
		rep.Status = store.RepairSuperseded
		rep.Summary = strings.TrimSpace(rep.Summary + "\n\nSuperseded: its CDC changes are no longer open on the active map.")
		r.save(ctx, &rep)
	}
	return nil
}

// submittedEvent: every change in e was seen only on a submitted application.
func submittedEvent(e store.CDCChangeEvent) bool {
	for _, c := range e.Changes {
		if !c.Submitted {
			return false
		}
	}
	return len(e.Changes) > 0
}

// Run ticks until ctx ends. A failed tick is logged and retried on the next
// interval; there is no immediate retry (model quota, CDC pacing).
func (r *Runner) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			r.logf("tick failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func decodeState(rep store.CDCRepair) State {
	var s State
	_ = json.Unmarshal(rep.Decisions, &s)
	return s
}

func (r *Runner) saveState(ctx context.Context, rep *store.CDCRepair, s State) {
	rep.Decisions, _ = json.Marshal(s)
	switch rep.Status {
	case store.RepairReleased, store.RepairResolved, store.RepairHeldForOwner:
		r.logChanges(ctx, *rep, s)
	}
	r.save(ctx, rep)
}

var karachi = time.FixedZone("Asia/Karachi", 5*3600)

// logChanges writes the dated change log (owner, 2026-10-30): what CDC changed,
// its class, and what pyPSX does now. One line per change per repair.
func (r *Runner) logChanges(ctx context.Context, rep store.CDCRepair, st State) {
	var entries []store.ChangeLogEntry
	for _, d := range st.Dispositions {
		if d.Action == ActCovered {
			continue
		}
		decision := d.Decision
		if d.Action == ActOwner {
			decision = "held for the owner"
		}
		entries = append(entries, store.ChangeLogEntry{SeenOn: st.SeenOn, Page: rep.Page, Step: d.Step, Category: d.Category, Control: d.Control, Required: d.Required, Label: d.Label, Decision: decision, Detail: d.Reason, RepairID: rep.ID})
	}
	if len(entries) > 0 {
		if err := r.Store.AppendCDCChangeLog(ctx, entries); err != nil {
			r.logf("repair %s: change log not written: %v", rep.ID, err)
		}
	}
}

// ChangeLine is one change in the owner's words: what CDC did, to which
// control (and CDC's label), whether CDC requires it, and what pyPSX does now.
func ChangeLine(d Disposition) string {
	line := strings.ReplaceAll(d.Category, "_", " ")
	if d.Control != "" {
		line += " " + d.Control
	}
	if d.Label != "" {
		line += " (" + strconv.Quote(d.Label) + ")"
	}
	if d.Step != "" {
		line += " on " + d.Step
	}
	if d.Required && !strings.Contains(d.Category, "required") {
		line += ", required by CDC"
	}
	line += ": " + d.Decision
	if d.Action == ActOwner {
		line += " (" + d.Reason + ")"
	}
	if d.Agent != "" {
		line += " [agent: " + d.Agent + "]"
	}
	return line
}

// save stores the repair and tells the owner once per status.
func (r *Runner) save(ctx context.Context, rep *store.CDCRepair) {
	if r.Notify != nil && rep.Status != rep.NotifiedStatus && rep.Status != store.RepairAssessing {
		// The owner was already told this status for the same change.
		if prior, ok := r.sameChange(ctx, *rep, decodeState(*rep).Signature); ok && prior.NotifiedStatus == rep.Status {
			rep.NotifiedStatus = rep.Status
		}
	}
	if r.Notify != nil && rep.Status != rep.NotifiedStatus && rep.Status != store.RepairAssessing {
		subject := fmt.Sprintf("pyPSX KYC: CDC page %s change %s", rep.Page, strings.ToLower(strings.ReplaceAll(rep.Status, "_", " ")))
		if err := r.Notify.Notify(ctx, subject, rep.Summary); err != nil {
			r.logf("repair %s: owner summary not sent", rep.ID)
		} else {
			rep.NotifiedStatus = rep.Status
		}
	}
	if err := r.Store.SaveCDCRepair(ctx, *rep); err != nil {
		r.logf("repair %s: save failed: %v", rep.ID, err)
	}
}

func (r *Runner) work(ctx context.Context, rep store.CDCRepair, g *group, base *cdcmap.Snapshot, mapFor func(string) *cdcmap.Snapshot) error {
	st := decodeState(rep)
	st.Blocking = g.blocking
	st.Signature = changeSignature(g.page, g.events)
	if st.SeenOn == "" {
		first := r.now()
		for _, e := range g.events {
			if !e.Created.IsZero() && e.Created.Before(first) {
				first = e.Created
			}
		}
		st.SeenOn = first.In(karachi).Format("2006-01-02")
	}
	readings, err := r.Store.LatestCDCObservations(ctx, g.page, 50)
	if err != nil {
		return err
	}
	evidence := FindEvidence(base, g.events, readings, mapFor)
	cases := BuildCases(base, evidence, st.Rejected)
	if g.submitted {
		// No model is asked: the answer is the same whatever it says (Guard).
		st.Cases, st.Dispositions = cases, Guard(base, cases, evidence, nil)
		rep.Status = store.RepairHeldForOwner
		rep.Summary = Summary(rep, st, nil)
		r.openPR(ctx, &rep, st, nil, true)
		rep.Summary = Summary(rep, st, nil)
		r.saveState(ctx, &rep, st)
		return nil
	}

	// F29: the saved assessment is reused while the change, the base map and the
	// cases are the same: a waiting repair (identity, gates) asks no model again.
	key := assessmentKey(st.Signature, base.Version(), cases)
	var decisions []repair.CDCDecision
	var note string
	reused := st.Budget.AssessedKey == key && len(st.Decisions) > 0
	if reused {
		decisions = st.Decisions
	} else if why := r.modelHold(&st.Budget); why != "" {
		if rep.Status == "" {
			rep.Status = store.RepairAssessing
		}
		st.Note = why
		rep.Summary = Summary(rep, st, nil)
		r.saveState(ctx, &rep, st)
		return nil
	} else if done, err := r.assessNow(ctx, &rep, &st, g, base, evidence, cases, key); done || err != nil {
		return err
	} else {
		decisions = st.Decisions
	}
	if !reused {
		if note := r.planPages(ctx, rep.ID, base, cases, evidence, decisions, g.blocking, &st.Budget); note != "" {
			st.Note = note
		}
	}
	_ = note
	return r.afterAssessment(ctx, rep, st, g, base, evidence, readings, cases, decisions, mapFor)
}

// assessNow asks the models (Phase 4) and, on an answer, leaves it in st.Decisions.
// done is true when the repair was saved without an answer (budget or refusal).
func (r *Runner) assessNow(ctx context.Context, rep *store.CDCRepair, st *State, g *group, base *cdcmap.Snapshot, evidence []Evidence, cases []repair.CDCCase, key string) (bool, error) {
	// Phase 4: Gemini (free) takes the minor changes and DeepSeek (paid) the major
	// ones (owner, 2026-11-06; MajorCases). Whichever goes first, the other is
	// asked only when it fails, is out of quota, or gives an answer the guard
	// cannot use (owner, 2026-10-30: "we need to be very efficient with its
	// usage"). DeepSeek's cost rules apply whichever turn it has.
	first, second, purpose := r.Model, r.Escalation, "assess"
	if r.Escalation != nil && r.MajorFirst && MajorCases(cases) && r.paidHold(&st.Budget) == "" {
		if ok, _ := r.escalationAllowed(ctx, g.blocking); ok {
			gemini := r.Model
			first, second, purpose = *r.Escalation, &gemini, "major"
			// A big question gets DeepSeek's thinking (owner, 2026-11-07, "known to
			// spend some time thinking"). Timed 2026-11-07, deepseek-flash: 18/18 at
			// every level; the slowest request 1.6 s off, 4.0 s low, 3.7 s high, and
			// about USD 0.003 for all 14 requests at high. MajorThinking "off" keeps
			// it off. 180 s per request leaves room for a busy server.
			if r.MajorThinking != "" {
				first.DeepSeekThinking = r.MajorThinking
			}
		}
	}
	decisions, note, err := r.assess(ctx, rep.ID, first, purpose, cases, g.blocking)
	st.Budget.spent(first.Provider, requestsFor(cases))
	if err == nil {
		st.Requests += (len(cases) + 9) / 10
		st.Provider, st.Model = first.Provider, first.Model
	}
	needEscalation := err != nil
	if err == nil {
		if why := weakAnswer(Guard(base, cases, evidence, decisions)); why != "" {
			needEscalation, note = true, why
		}
	}
	// F29: Gemini out of budget is no reason to pay DeepSeek for a repair that was
	// assessed before; it waits for tomorrow's free requests.
	if errors.Is(err, errNoBudget) && first.Provider != "deepseek" && len(st.Decisions) > 0 {
		needEscalation = false
	}
	if needEscalation && second != nil {
		ok, wait := true, ""
		if second.Provider == "deepseek" {
			ok, wait = r.escalationAllowed(ctx, g.blocking)
			if why := r.paidHold(&st.Budget); ok && why != "" {
				ok, wait = false, why
			}
		}
		if ok {
			reason := escalationReason(err, note)
			ds, enote, eerr := r.assess(ctx, rep.ID, *second, "escalate", cases, g.blocking)
			st.Budget.spent(second.Provider, requestsFor(cases))
			if eerr == nil {
				decisions, err, note = ds, nil, ""
				st.Requests += (len(cases) + 9) / 10
				st.Provider, st.Model = second.Provider, second.Model
				st.Escalated = second.Provider + " was asked because " + reason
			} else if err != nil {
				note = enote
			}
		} else if err != nil && wait != "" {
			note = note + "; " + wait
		}
	}
	if err != nil {
		var he *repair.HTTPError
		switch {
		case errors.Is(err, errNoBudget) || errors.As(err, &he) && (he.Status == 429 || he.Status == 402):
			rep.Status = store.RepairWaitingBudget
			st.Budget.backoff(r.now()) // F29: not again on the next tick
			st.Note = "no model request left today (" + note + "); jobs on this page keep waiting and the agent continues tomorrow"
		default:
			rep.Attempts++
			rep.Status = store.RepairAssessing
			st.Note = "the agent's answer was refused: " + note
			if rep.Attempts >= r.maxAttempts() {
				rep.Status = store.RepairHeldForOwner
			}
		}
		rep.Summary = Summary(*rep, *st, nil)
		r.saveState(ctx, rep, *st)
		return true, nil
	}
	st.Cases, st.Decisions = cases, decisions
	st.Budget.settled(key)
	return false, nil
}

// afterAssessment is everything after the models answered (or a saved answer was
// reused): the guard, the patch, the four gates, the release.
func (r *Runner) afterAssessment(ctx context.Context, rep store.CDCRepair, st State, g *group, base *cdcmap.Snapshot, evidence []Evidence, readings []cdcmap.Observation, cases []repair.CDCCase, decisions []repair.CDCDecision, mapFor func(string) *cdcmap.Snapshot) error {
	st.Cases, st.Decisions = cases, decisions
	st.Dispositions = Guard(base, cases, evidence, decisions)
	plan := Summarize(st.Dispositions)
	if !plan.Owner {
		st.Note = ""
	}

	if plan.Resolve {
		if err := r.Store.ResolveCDCChanges(ctx, g.ids); err != nil {
			return err
		}
		rep.Status = store.RepairResolved
		rep.Summary = Summary(rep, st, nil)
		r.saveState(ctx, &rep, st)
		return nil
	}

	var candidate *cdcmap.Snapshot
	var patch cdcmap.Patch
	if len(plan.Ops) > 0 {
		patch = cdcmap.Patch{Base: base.Version(), Ops: plan.Ops}
		rep.Patch, _ = json.Marshal(patch)
		var applyErr error
		candidate, _, applyErr = cdcmap.Apply(base, patch)
		if applyErr != nil && !plan.Owner {
			plan.Owner = true
			st.Note = "the map refused the patch: " + applyErr.Error()
		}
	}
	if plan.Owner {
		rep.Status = store.RepairHeldForOwner
		if candidate != nil {
			rep.CandidateVersion = candidate.Version()
			// Held anyway; the offline gates still run first, so the owner's draft
			// says what they found (5.2: no pull request before the gates).
			st.Gates = r.offlineGates(ctx, base, candidate, g.page, evidence, readings, mapFor)
		}
		rep.Summary = Summary(rep, st, nil)
		r.openPR(ctx, &rep, st, candidate, true)
		rep.Summary = Summary(rep, st, nil)
		r.saveState(ctx, &rep, st)
		return nil
	}
	if candidate == nil {
		rep.Status = store.RepairHeldForOwner
		st.Note = "nothing to apply"
		rep.Summary = Summary(rep, st, nil)
		r.saveState(ctx, &rep, st)
		return nil
	}
	rep.CandidateVersion = candidate.Version()

	// The four gates (gates.go, owner 2026-11-27): schema and guard, offline replay,
	// fake-cdc behaviour, live read-only confirmation. A gate that holds sends the
	// repair to the owner with a draft; a gate that fails is a failed proof.
	var stages []StageResult
	hold := func(note string) error {
		rep.Status = store.RepairHeldForOwner
		st.Note = note
		if len(stages) > 0 {
			rep.Proof, _ = json.Marshal(stages)
		}
		rep.Summary = Summary(rep, st, stages)
		r.openPR(ctx, &rep, st, candidate, true)
		rep.Summary = Summary(rep, st, stages)
		r.saveState(ctx, &rep, st)
		return nil
	}
	g1 := SchemaGuardGate(base, candidate)
	st.Gates = []GateResult{g1}
	if !g1.Passed {
		return hold("gate 1: " + g1.Detail)
	}

	// Phase 5/6: prove, stopping at the first stage that fails.
	stages = []StageResult{Replay(base, candidate, g.page, evidence, readings, mapFor)}
	st.Gates = append(st.Gates, GateResult{Gate: 2, Name: gateReplay, Passed: stages[0].Passed, Detail: stages[0].Detail})
	fail := func(detail string) error {
		rep.Attempts++
		st.Rejected = appendUnique(st.Rejected, renamesOf(st.Dispositions)...)
		rep.Status = store.RepairProofFailed
		if rep.Attempts >= r.maxAttempts() {
			rep.Status = store.RepairHeldForOwner
			st.Note = "the proof failed " + fmt.Sprint(rep.Attempts) + " times: " + detail
		}
		rep.Proof, _ = json.Marshal(stages)
		rep.Summary = Summary(rep, st, stages)
		if rep.Status == store.RepairHeldForOwner {
			r.openPR(ctx, &rep, st, candidate, true)
			rep.Summary = Summary(rep, st, stages)
		}
		r.saveState(ctx, &rep, st)
		return nil
	}
	if !stages[0].Passed {
		return fail(stages[0].Detail)
	}
	g3 := BehaviourGate(ctx, base, candidate, g.page, proofAccount(evidence))
	st.Gates = append(st.Gates, g3)
	switch {
	case g3.Held:
		return hold("gate 3: " + g3.Detail)
	case !g3.Passed:
		return fail("gate 3 (fake-cdc behaviour): " + g3.Detail)
	}
	// Stage 2 walks a test account with the candidate (owner, 2026-11-08: "after
	// the new map is added it must run the id's again"), for every fix. Rule-only
	// (non-blocking) changes hold nobody: without a reader or an account at the
	// right stage, stage 1 stays their proof, as before.
	if r.Reader == nil && g.blocking {
		stages = append(stages, StageResult{Stage: 2, Skipped: true, Detail: "the live read-only proof is not configured (TEST_IDS_FILE and a browser)"})
		return r.waitIdentity(ctx, &rep, &st, stages, g.page)
	}
	if r.Reader != nil {
		s2, id, err := LiveRead(ctx, r.Reader, r.Identities, base, candidate, g.page, evidence)
		stages = append(stages, s2)
		if errors.Is(err, errNoIdentity) && !g.blocking {
			stages[len(stages)-1] = StageResult{Stage: 2, Skipped: true, Detail: "no test account can show page " + g.page + "; nobody is held by this change"}
			err = nil
			s2.Passed = true
		} else if errors.Is(err, errNoIdentity) {
			return r.waitIdentity(ctx, &rep, &st, stages, g.page)
		}
		if err != nil {
			return err
		}
		if id != nil {
			_ = r.Store.RecordCDCTestIdentityUse(ctx, id.Fingerprint, store.CDCIdentityUse{Repair: rep.ID, Page: g.page, Proof: "read", At: r.now().UTC()}, false)
		}
		g4 := GateResult{Gate: 4, Name: gateLive, Passed: s2.Passed, Skipped: stages[len(stages)-1].Skipped, Detail: stages[len(stages)-1].Detail}
		st.Gates = append(st.Gates, g4)
		if !s2.Passed {
			return fail(s2.Detail)
		}
	} else {
		// No reader, and nobody is held by this change: the live gate does not apply.
		st.Gates = append(st.Gates, GateResult{Gate: 4, Name: gateLive, Skipped: true, Detail: "no live reader is configured and the change holds nobody; gates 1 to 3 are its proof"})
	}
	if plan.WriteProof {
		if r.Writer == nil {
			stages = append(stages, StageResult{Stage: 3, Skipped: true, Detail: "this change needs a live save on a test identity; write proofs are off (KYC_REPAIR_WRITE_PROOF)"})
			rep.Status = store.RepairHeldForOwner
			rep.Proof, _ = json.Marshal(stages)
			st.NeededStages = StagesFor(g.page)
			rep.Summary = Summary(rep, st, stages)
			r.openPR(ctx, &rep, st, candidate, true)
			rep.Summary = Summary(rep, st, stages)
			r.saveState(ctx, &rep, st)
			return nil
		}
		ids := pickIdentities(r.Identities, g.page, true)
		if len(ids) == 0 {
			return r.waitIdentity(ctx, &rep, &st, stages, g.page)
		}
		id := ids[0]
		err := r.Writer.ProveWrite(ctx, id, candidate, g.page)
		signup := g.page == "63" || g.page == "65" || g.page == "66"
		_ = r.Store.RecordCDCTestIdentityUse(ctx, id.Fingerprint, store.CDCIdentityUse{Repair: rep.ID, Page: g.page, Proof: "write", At: r.now().UTC()}, signup)
		s3 := StageResult{Stage: 3, Passed: err == nil, Identity: id.Label, Detail: "CDC accepted the changed step on a test identity"}
		if err != nil {
			s3.Detail = "CDC did not accept the changed step: " + err.Error()
		}
		stages = append(stages, s3)
		if !s3.Passed {
			return fail(s3.Detail)
		}
	}
	rep.Proof, _ = json.Marshal(stages)

	// Phase 7: save as proven (the replay is re-run as the independent check),
	// keep the record on GitHub, then release to everyone at once.
	verify := func(ctx context.Context, s *cdcmap.Snapshot) error {
		if res := Replay(base, s, g.page, evidence, readings, mapFor); !res.Passed {
			return errors.New(res.Detail)
		}
		return nil
	}
	// Nothing is released, and no ready pull request opened, without the four gates.
	if why := gatesBlock(st.Gates); why != "" {
		return hold(why)
	}
	if err := r.Store.SaveProvenCDCMap(ctx, candidate, verify); err != nil {
		return fail("saving the proven map: " + err.Error())
	}
	rep.Status = store.RepairReleased
	rep.Summary = Summary(rep, st, stages)
	// The record is saved after the release, so it never shows a fix that did
	// not go live (2026-10-30: with KYC_REPAIR_RECORDS_DIR the record is the
	// code on the server, not a pull request someone can leave unmerged).
	if err := r.Store.ReleaseCDCRepair(ctx, base.Version(), candidate, []string{g.page}); err != nil {
		if errors.Is(err, store.ErrConflict) {
			rep.Status = store.RepairSuperseded
			st.Note = "another release changed the active map first; the agent reassesses on the new map"
			rep.Summary = Summary(rep, st, stages)
			r.saveState(ctx, &rep, st)
			return nil
		}
		return err
	}
	now := r.now().UTC()
	rep.ReleasedAt = &now
	rep.Summary = Summary(rep, st, stages)
	r.openPR(ctx, &rep, st, candidate, false)
	rep.Summary = Summary(rep, st, stages)
	r.saveState(ctx, &rep, st)
	r.logf("released map %.12s for page %s (repair %s)", candidate.Version(), g.page, rep.ID)
	return nil
}

func (r *Runner) dailyRequests() int {
	if r.DailyRequests > 0 {
		return r.DailyRequests
	}
	return 200
}

func (r *Runner) waitIdentity(ctx context.Context, rep *store.CDCRepair, st *State, stages []StageResult, page string) error {
	rep.Status = store.RepairWaitingIdentity
	st.NeededStages = StagesFor(page)
	st.Note = "no test identity at stage " + strings.Join(st.NeededStages, " or ") + " can show page " + page + "; jobs on this page keep waiting"
	rep.Proof, _ = json.Marshal(stages)
	rep.Summary = Summary(*rep, *st, stages)
	r.saveState(ctx, rep, *st)
	return nil
}

func renamesOf(ds []Disposition) []string {
	var out []string
	for _, d := range ds {
		for _, op := range d.Ops {
			if op.Op == cdcmap.OpRenameField || op.Op == cdcmap.OpAddAlternative {
				out = append(out, op.Name)
			}
		}
	}
	return out
}

func appendUnique(list []string, more ...string) []string {
	for _, m := range more {
		if !contains(list, m) {
			list = append(list, m)
		}
	}
	return list
}

// monitor watches the first live runs of a released page (plan 3.7).
func (r *Runner) monitor(ctx context.Context, rep store.CDCRepair, active string, mapFor func(string) *cdcmap.Snapshot) {
	st := decodeState(rep)
	if rep.PRURL == "" && r.PR != nil {
		r.openPR(ctx, &rep, st, mapFor(rep.CandidateVersion), false)
	}
	if active != rep.CandidateVersion {
		rep.Status = store.RepairSuperseded
		st.Note = "a later release replaced this map before its first live runs were seen"
		rep.Summary = Summary(rep, st, decodeStages(rep))
		r.saveState(ctx, &rep, st)
		return
	}
	events, err := r.Store.OpenCDCChanges(ctx)
	if err != nil {
		return
	}
	reason := ""
	for _, e := range events {
		if e.Page == rep.Page && e.Blocking {
			reason = "CDC's page still differs after the release: " + describe(e.Changes)
		}
	}
	since := rep.UpdatedAt
	if rep.ReleasedAt != nil {
		since = *rep.ReleasedAt
	}
	if reason == "" {
		outcomes, err := r.Store.CDCOutcomesSince(ctx, rep.CandidateVersion, []string{rep.Page}, since)
		if err != nil {
			return
		}
		success, failed := 0, 0
		for _, o := range outcomes {
			switch o.Outcome {
			case "success":
				success++
			case "validation", "unknown":
				failed++
			}
		}
		if success > 0 {
			rep.Status = store.RepairConfirmed
			st.Note = fmt.Sprintf("confirmed by live runs: %d accepted by CDC after the release", success)
			rep.Summary = Summary(rep, st, decodeStages(rep))
			r.saveState(ctx, &rep, st)
			return
		}
		if failed < r.monitorRuns() {
			return
		}
		reason = fmt.Sprintf("the first %d live runs after the release were all refused by CDC", failed)
	}
	if err := r.Store.RollbackCDCRepair(ctx, rep.CandidateVersion, rep.BaseVersion, []string{rep.Page}); err != nil {
		r.logf("repair %s: rollback failed: %v", rep.ID, err)
		return
	}
	// Records kept in the server's code: put the page back as well.
	if restorer, ok := r.PR.(PageRestorer); ok {
		if prev := mapFor(rep.BaseVersion); prev != nil {
			if page, ok := prev.PageJSON(rep.Page); ok {
				if err := restorer.RestorePage(ctx, rep.Page, page); err != nil {
					r.logf("repair %s: page file not restored: %v", rep.ID, err)
				}
			}
		}
	}
	rep.Attempts++
	st.Rejected = appendUnique(st.Rejected, renamesOf(st.Dispositions)...)
	rep.Status = store.RepairRolledBack
	st.Note = "rolled back to the previous map: " + reason + "; jobs on this page wait again and the agent tries again"
	if rep.Attempts >= r.maxAttempts() {
		rep.Status = store.RepairHeldForOwner
		st.Note = "rolled back to the previous map: " + reason + "; held for the owner after " + fmt.Sprint(rep.Attempts) + " attempts"
	}
	rep.Summary = Summary(rep, st, decodeStages(rep))
	r.saveState(ctx, &rep, st)
}

func decodeStages(rep store.CDCRepair) []StageResult {
	var s []StageResult
	_ = json.Unmarshal(rep.Proof, &s)
	return s
}

// Summary is the owner's text: what changed, the evidence, the agent's
// reading, the proof and the PR. Names, page numbers and status words only.
func Summary(rep store.CDCRepair, st State, stages []StageResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CDC page %s changed. Status: %s.\n", rep.Page, strings.ToLower(strings.ReplaceAll(rep.Status, "_", " ")))
	fmt.Fprintf(&b, "Repair %s on map %.12s", rep.ID, rep.BaseVersion)
	if rep.CandidateVersion != "" {
		fmt.Fprintf(&b, ", candidate map %.12s", rep.CandidateVersion)
	}
	b.WriteString(".\n")
	if st.Blocking {
		b.WriteString("Jobs that would write this page wait until it is fixed; other pages keep running.\n")
	} else {
		b.WriteString("This is a rule or page-order change; nobody is held by it.\n")
	}
	if st.Note != "" {
		b.WriteString("\n" + st.Note + "\n")
	}
	if len(st.Dispositions) > 0 {
		fmt.Fprintf(&b, "\nOn %s, CDC page %s:\n", firstNonEmpty(st.SeenOn, "(date not recorded)"), rep.Page)
		for _, d := range st.Dispositions {
			if d.Action == ActCovered {
				continue
			}
			b.WriteString("- " + ChangeLine(d) + "\n")
		}
	} else if len(st.Cases) > 0 {
		b.WriteString("\nChanges:\n")
		for _, c := range st.Cases {
			fmt.Fprintf(&b, "- %s %s\n", c.Change, c.Control)
		}
	}
	if st.Provider != "" {
		fmt.Fprintf(&b, "\nAssessed by %s %s (%d request(s)).\n", st.Provider, st.Model, st.Requests)
	}
	if st.Escalated != "" {
		b.WriteString(st.Escalated + ".\n")
	}
	if len(stages) > 0 {
		b.WriteString("\nProof:\n")
		for _, s := range stages {
			state := "failed"
			if s.Passed {
				state = "passed"
			} else if s.Skipped {
				state = "not run"
			}
			who := ""
			if s.Identity != "" {
				who = " (" + s.Identity + ")"
			}
			fmt.Fprintf(&b, "- stage %d %s%s: %s\n", s.Stage, state, who, s.Detail)
		}
	}
	if len(st.Gates) > 0 {
		b.WriteString("\nGates (all four before a release or a ready pull request):\n")
		for _, g := range st.Gates {
			state := "failed"
			switch {
			case g.Passed:
				state = "passed"
			case g.Held:
				state = "held for the owner"
			case g.Skipped:
				state = "not applicable"
			}
			fmt.Fprintf(&b, "- gate %d (%s) %s: %s\n", g.Gate, g.Name, state, g.Detail)
		}
	}
	if len(st.NeededStages) > 0 {
		fmt.Fprintf(&b, "\nNeeded: a test identity at stage %s in TEST_IDS_FILE.\n", strings.Join(st.NeededStages, " or "))
	}
	switch {
	case strings.HasPrefix(rep.PRURL, "server:"):
		fmt.Fprintf(&b, "\nRecord in the server's code: %s\n", strings.TrimPrefix(rep.PRURL, "server:"))
	case rep.PRURL != "":
		fmt.Fprintf(&b, "\nPull request: %s\n", rep.PRURL)
	}
	return b.String()
}

const kycRoot = "b2b/kyc-service/kyc-go-chromedp/"

func (r *Runner) openPR(ctx context.Context, rep *store.CDCRepair, st State, candidate *cdcmap.Snapshot, draft bool) {
	if r.PR == nil || rep.PRURL != "" {
		return
	}
	// The same change already has a record: keep it (2026-11-08: each map
	// release turned the same open change into a new repair and a new PR).
	if prior, ok := r.sameChange(ctx, *rep, st.Signature); ok && prior.PRURL != "" {
		rep.PRURL = prior.PRURL
		return
	}
	// Dated rows for the append-only records: the change log always, the
	// Sahulat form (the holy grail) when the change is on a form page.
	var rows strings.Builder
	for _, d := range st.Dispositions {
		if d.Action == ActCovered {
			continue
		}
		required := "no"
		if d.Required {
			required = "yes"
		}
		where := rep.Page
		if d.Step != "" {
			where = d.Step
		}
		label := strings.ReplaceAll(d.Label, "|", "/")
		decision := d.Decision
		if d.Action == ActOwner {
			decision = "held for the owner: " + d.Reason
		}
		rows.WriteString("| " + st.SeenOn + " | " + where + " | " + strings.ReplaceAll(d.Category, "_", " ") + " | `" + d.Control + "` " + label + " | " + required + " | " + strings.ReplaceAll(decision, "|", "/") + " | repair `" + rep.ID + "` |" + string(rune(10)))
	}
	appendRows := map[string][]byte{}
	if rows.Len() > 0 {
		appendRows[kycRoot+"docs/CDC_CHANGE_LOG.md"] = []byte(rows.String())
		if cdcmap.FormPages[rep.Page] {
			appendRows[kycRoot+"docs/SAHULAT_FORM.md"] = []byte(rows.String())
		}
	}
	// The detailed record (pr_record.go): the PR description, the record file
	// and the index row say the same, with the page's earlier repairs.
	var history []store.CDCRepair
	if all, err := r.Store.ListCDCRepairs(ctx, 500); err == nil {
		history = pageHistory(all, rep.Page, rep.ID)
	}
	branch := "kyc/agent-" + rep.ID
	detail := PRDescription(*rep, st, decodeStages(*rep), history, draft)
	appendRows[indexPath] = []byte(IndexRow(*rep, st, branch, draft))
	files := map[string][]byte{kycRoot + "docs/cdc-repairs/" + rep.ID + ".md": []byte("# CDC repair " + rep.ID + "\n\n" + rep.Summary + "\n\n" + detail)}
	if candidate != nil {
		if page, ok := candidate.PageJSON(rep.Page); ok {
			files[kycRoot+"internal/cdcmap/pages/"+rep.Page+".json"] = page
		}
	}
	title := "kyc: CDC map fix for page " + rep.Page
	if draft {
		title = "kyc: CDC page " + rep.Page + " changed, held for the owner"
	}
	body := detail + "\n---\n\n" + rep.Summary + "\n\nOpened by the KYC service's repair agent (AUTONOMOUS_REPAIR_PLAN 3.8). Map fixes are live from the proven version in the service; this PR is the saved record. Held changes are not live. A person reviews and merges it.\n"
	url, err := r.PR.OpenPR(ctx, PullRequest{Branch: branch, Title: title, Body: body, Draft: draft, Files: files, Append: appendRows,
		CommitMessage: title + "\n\n" + rep.Summary + "\nDocs-Checked: agent record in docs/cdc-repairs; the map page file is the change.\n"})
	if err != nil {
		r.logf("repair %s: pull request not opened: %v", rep.ID, err)
		return
	}
	rep.PRURL = url
}

// changeSignature names what CDC changed on a page: each change's kind and
// control, sorted, without the map version or the account that showed it.
func changeSignature(page string, events []store.CDCChangeEvent) string {
	set := map[string]bool{}
	for _, e := range events {
		for _, c := range e.Changes {
			set[c.Kind+" "+c.Control] = true
		}
	}
	parts := make([]string, 0, len(set))
	for k := range set {
		parts = append(parts, k)
	}
	sort.Strings(parts)
	return page + ": " + strings.Join(parts, "; ")
}

// sameChange finds an earlier repair of the same change that was not released,
// the most recent first.
func (r *Runner) sameChange(ctx context.Context, rep store.CDCRepair, signature string) (store.CDCRepair, bool) {
	if signature == "" {
		return store.CDCRepair{}, false
	}
	all, err := r.Store.ListCDCRepairs(ctx, 500)
	if err != nil {
		return store.CDCRepair{}, false
	}
	for _, other := range all {
		if other.ID == rep.ID || other.Page != rep.Page || other.Status == store.RepairReleased {
			continue
		}
		if decodeState(other).Signature == signature {
			return other, true
		}
	}
	return store.CDCRepair{}, false
}
