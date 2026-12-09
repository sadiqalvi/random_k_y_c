package autorepair

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// ---- fakes ----

type fakeModel struct {
	mu     sync.Mutex
	calls  int
	cases  [][]repair.CDCCase
	decide func([]repair.CDCCase) []repair.CDCDecision
}

type rewrite struct{ base string }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.base)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func (f *fakeModel) client(t *testing.T) repair.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		var in struct {
			Cases []repair.CDCCase `json:"cases"`
		}
		_ = json.Unmarshal([]byte(body.Messages[1].Content), &in)
		// What leaves the process: no applicant values, labels or HTML.
		for _, bad := range []string{"<", "password", "4210"} {
			if strings.Contains(body.Messages[1].Content, bad) {
				t.Errorf("model payload contains %q", bad)
			}
		}
		f.mu.Lock()
		f.calls++
		f.cases = append(f.cases, in.Cases)
		out, _ := json.Marshal(map[string]any{"decisions": f.decide(in.Cases)})
		f.mu.Unlock()
		resp, _ := json.Marshal(map[string]any{"model": "test/free", "choices": []any{map[string]any{"message": map[string]string{"content": string(out)}}}})
		w.Write(resp)
	}))
	t.Cleanup(srv.Close)
	return repair.Client{Provider: "openrouter", Model: "openrouter/free", Key: "test", HTTP: &http.Client{Transport: rewrite{srv.URL}}}
}

type fakeReader struct {
	page func(candidate *cdcmap.Snapshot) cdcmap.Observation
	used []string
}

func (f *fakeReader) ReadPages(_ context.Context, id Identity, candidate *cdcmap.Snapshot, pages []string) ([]cdcmap.Observation, error) {
	f.used = append(f.used, id.Label)
	o := f.page(candidate)
	o.Version = candidate.Version()
	return []cdcmap.Observation{o}, nil
}

type fakePR struct{ opened []PullRequest }

func (f *fakePR) OpenPR(_ context.Context, pr PullRequest) (string, error) {
	f.opened = append(f.opened, pr)
	return fmt.Sprintf("https://github.com/pypsx/pypsx-cleaned/pull/%d", len(f.opened)), nil
}

type fakeNotify struct{ subjects, texts []string }

func (f *fakeNotify) Notify(_ context.Context, subject, text string) error {
	f.subjects, f.texts = append(f.subjects, subject), append(f.texts, text)
	return nil
}

// ---- fixtures ----

// reading is CDC's complete page as the map knows it at step, with renames
// (old -> new, "" drops) and extra controls applied.
func reading(t *testing.T, s *cdcmap.Snapshot, page, step string, rename map[string]string, extra ...cdcmap.ObservedControl) cdcmap.Observation {
	t.Helper()
	p, ok := s.Page(page)
	if !ok {
		t.Fatalf("no page %s", page)
	}
	o := cdcmap.Observation{Version: s.Version(), Page: page, Step: step, Complete: true}
	for _, f := range p.Fields {
		v, ok := f.Variants[step]
		if !ok {
			continue
		}
		name := f.Name
		if n, ok := rename[name]; ok {
			if n == "" {
				continue
			}
			name = n
		}
		o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: name, Kind: v.Kind, Required: v.Required, Readonly: v.Readonly, Visible: v.Visible, OptionsDigest: v.OptionsDigest})
	}
	o.Controls = append(o.Controls, extra...)
	return o
}

func heldJob(t *testing.T, st *store.Memory, page string) store.Job {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, store.Application{Tenant: store.NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: store.NewID()})
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "cdc_test"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := st.ClaimJobFor(ctx, "w1", []string{"cdc_test"})
	if err != nil || claim == nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := st.PinClaimedCDCJob(ctx, j.ID, claim.WorkerID, claim.Attempts); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.HoldClaimedCDCJob(ctx, j.ID, claim.WorkerID, claim.Attempts, page); err != nil || !ok {
		t.Fatalf("hold: %v", err)
	}
	return j
}

func registered() []Identity {
	return []Identity{{Label: "test-id-1", Stage: store.StageRegistered, CNIC: "0000000000001", Password: "x", Fingerprint: store.TestIdentityFingerprint("0000000000001")}}
}

func renamePairs(cases []repair.CDCCase, oldName, newName string) []repair.CDCDecision {
	var out []repair.CDCDecision
	for _, c := range cases {
		d := repair.CDCDecision{ID: c.ID, Class: "rule_change"}
		switch {
		case c.Change == "field_removed" && c.Control == oldName && contains(c.Unknown, newName) && !contains(c.Rejected, newName):
			d = repair.CDCDecision{ID: c.ID, Class: "renamed", Replacement: newName}
		case c.Change == "field_added" && c.Control == newName && contains(c.Missing, oldName) && !contains(c.Rejected, newName):
			d = repair.CDCDecision{ID: c.ID, Class: "renamed", Replacement: oldName}
		case c.Change == "field_removed":
			d.Class = "removed"
		case c.Change == "field_added":
			d.Class = "new_field"
		case c.Change == "button_changed" && len(c.Buttons) > 0:
			d = repair.CDCDecision{ID: c.ID, Class: "renamed", Replacement: c.Buttons[0]}
		case c.Change == "new_page":
			d.Class = "new_step"
		}
		out = append(out, d)
	}
	return out
}

func repairs(t *testing.T, st store.CDCRepairStore) []store.CDCRepair {
	t.Helper()
	list, err := st.ListCDCRepairs(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// ---- tests ----

// A renamed field on page 50 (not protected, not a form page) is assessed,
// proven on the recorded reading and a read-only sign-in, saved on GitHub,
// released to every job at once, confirmed by the first live run.
func TestRenameIsProvenReleasedAndConfirmed(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	job := heldJob(t, st, "50")
	drift := reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})
	if err := st.RecordCDCWalkObservation(ctx, drift); err != nil {
		t.Fatal(err)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "50"); !blocked {
		t.Fatal("drift should block page 50")
	}
	model := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision { return renamePairs(c, "P50_IBAN", "P50_IBAN_NO") }}
	reader := &fakeReader{page: func(c *cdcmap.Snapshot) cdcmap.Observation {
		return reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})
	}}
	pr, note := &fakePR{}, &fakeNotify{}
	r := &Runner{Store: st, Model: model.client(t), Reader: reader, Identities: registered(), PR: pr, Notify: note}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	list := repairs(t, st)
	if len(list) != 1 || list[0].Status != store.RepairReleased {
		t.Fatalf("repairs: %+v", list)
	}
	rep := list[0]
	active, previous, _ := st.ActiveCDCRelease(ctx)
	if active != rep.CandidateVersion || previous != base.Version() {
		t.Fatalf("release: active %.12s candidate %.12s", active, rep.CandidateVersion)
	}
	candidate, _ := st.LoadCDCMap(ctx, active)
	p, _ := candidate.Page("50")
	if p.Fields["iban"].Name != "P50_IBAN_NO" {
		t.Fatalf("rename not in the released map: %+v", p.Fields["iban"])
	}
	if model.calls != 1 || len(reader.used) != 1 || reader.used[0] != "test-id-1" {
		t.Fatalf("model calls %d, reads %v", model.calls, reader.used)
	}
	if len(pr.opened) != 1 || pr.opened[0].Draft || pr.opened[0].Branch != "kyc/agent-"+rep.ID || !strings.Contains(string(pr.opened[0].Files[kycRoot+"internal/cdcmap/pages/50.json"]), `"P50_IBAN_NO"`) || rep.PRURL == "" {
		t.Fatalf("pull request: %+v", pr.opened)
	}
	// Owner, 2026-10-31: a detailed description, the same record in the code,
	// and a row in the index the agent reads back later (pr_record.go).
	if opened := pr.opened[0]; !strings.Contains(opened.Body, "## What CDC changed") || !strings.Contains(opened.Body, "## How to undo") ||
		!strings.Contains(opened.Body, base.Version()[:12]) || !strings.Contains(string(opened.Files[kycRoot+"docs/cdc-repairs/"+rep.ID+".md"]), "## Earlier repairs of this page") ||
		!strings.Contains(string(opened.Append[indexPath]), rep.ID) {
		t.Fatalf("pull request record: %s", opened.Body)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "50"); blocked {
		t.Fatal("page 50 still blocked after the release")
	}
	// The held job continues on the proven map; its own pin is unchanged.
	jobs, _ := st.ListJobs(ctx, job.Tenant, job.ApplicationID)
	var successor *store.Job
	for i := range jobs {
		if jobs[i].CDCContinuationOf == job.ID {
			successor = &jobs[i]
		}
	}
	if successor == nil || successor.Status != store.JobPending || successor.CDCMapVersion != active {
		t.Fatalf("held job did not continue: %+v", jobs)
	}
	if len(note.subjects) != 1 || !strings.Contains(note.texts[0], "stage 2 passed (test-id-1)") || !strings.Contains(note.texts[0], "Pull request:") {
		t.Fatalf("owner summary: %q", note.texts)
	}
	ids, _ := st.CDCTestIdentities(ctx)
	_ = ids // ledger use recorded only for synced identities (worker syncs on start)

	// The first live run of page 50 on the new map is accepted: confirmed.
	claim, _ := st.ClaimJobFor(ctx, "w2", []string{"cdc_test"})
	if claim == nil || claim.ID != successor.ID {
		t.Fatalf("claim successor: %+v", claim)
	}
	if err := st.RecordCDCObservation(ctx, claim.ID, claim.WorkerID, claim.Attempts, cdcmap.Observation{Version: active, Page: "50", Outcome: "success"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := repairs(t, st)[0]; got.Status != store.RepairConfirmed {
		t.Fatalf("not confirmed: %s %s", got.Status, got.Summary)
	}
	if model.calls != 1 {
		t.Fatalf("monitoring must not call the model: %d", model.calls)
	}
}

// If CDC's page still differs after the release, the service goes back to the
// previous map, the page waits again and the agent tries again with the failed
// name excluded; with no other fix possible it is held for the owner.
func TestReleaseThatStillDiffersIsRolledBack(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})); err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision { return renamePairs(c, "P50_IBAN", "P50_IBAN_NO") }}
	reader := &fakeReader{page: func(*cdcmap.Snapshot) cdcmap.Observation {
		return reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})
	}}
	r := &Runner{Store: st, Model: model.client(t), Reader: reader, Identities: registered()}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	active, _, _ := st.ActiveCDCRelease(ctx)
	if active == base.Version() {
		t.Fatal("not released")
	}
	// A live job on the released map sees CDC's page differ again.
	candidate, _ := st.LoadCDCMap(ctx, active)
	j := heldJobOn(t, st)
	again := reading(t, candidate, "50", "50.4", map[string]string{"P50_IBAN_NO": "P50_IBAN_NUMBER"})
	if err := st.RecordCDCObservation(ctx, j.ID, j.WorkerID, j.Attempts, again); err != nil {
		t.Fatal(err)
	}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	now, _, _ := st.ActiveCDCRelease(ctx)
	if now != base.Version() {
		t.Fatalf("not rolled back: %.12s", now)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "50"); !blocked {
		t.Fatal("page 50 should wait again after the rollback")
	}
	// The retry excludes the name that failed. The fake model then has no
	// rename; the guard keeps both fields (asked / may be absent), and the
	// replay refuses that candidate because CDC's newer reading differs again:
	// the page keeps waiting and nothing more is released.
	found := false
	for _, rep := range repairs(t, st) {
		if (rep.Status == store.RepairProofFailed || rep.Status == store.RepairHeldForOwner) && strings.Contains(rep.Summary, "stage 1 failed") {
			found = true
		}
	}
	last := model.cases[len(model.cases)-1]
	if !found || len(last) == 0 || !contains(last[0].Rejected, "P50_IBAN_NO") {
		t.Fatalf("after rollback: %+v; last cases %+v", repairs(t, st), last)
	}
}

func heldJobOn(t *testing.T, st *store.Memory) *store.Job {
	t.Helper()
	ctx := context.Background()
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: store.NewID(), CNIC: fmt.Sprintf("%013d", rand.Uint64N(10000000000000)), BrokerCode: store.NewID()})
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "cdc_live"})
	claim, err := st.ClaimJobFor(ctx, "w9", []string{"cdc_live"})
	if err != nil || claim == nil || claim.ID != j.ID {
		t.Fatalf("claim: %v", err)
	}
	if _, err := st.PinClaimedCDCJob(ctx, claim.ID, claim.WorkerID, claim.Attempts); err != nil {
		t.Fatal(err)
	}
	return claim
}

// A changed list on the Sahulat form, a protected page and a new page are
// held for the owner with a draft PR; nothing is released and they keep waiting.
func TestFormProtectedAndNewPageAreHeldForTheOwner(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	gender := reading(t, base, "52", "52.1", nil)
	for i := range gender.Controls {
		if gender.Controls[i].ID == "P52_GENDER" {
			gender.Controls[i].OptionsDigest = strings.Repeat("a", 64)
		}
	}
	for _, o := range []cdcmap.Observation{
		gender,
		{Version: base.Version(), Page: "66", Controls: []cdcmap.ObservedControl{{ID: "P66_CAPTCHA", Kind: "text", Visible: true, Required: true}}},
		{Version: base.Version(), Page: "4321", Controls: []cdcmap.ObservedControl{{ID: "P4321_NEW", Kind: "text", Visible: true}}},
	} {
		if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	model := &fakeModel{decide: func(cases []repair.CDCCase) []repair.CDCDecision {
		var out []repair.CDCDecision
		for _, c := range cases {
			class := map[string]string{"options_changed": "cosmetic", "field_added": "cosmetic", "new_page": "new_step"}[c.Change]
			out = append(out, repair.CDCDecision{ID: c.ID, Class: class})
		}
		return out
	}}
	pr, note := &fakePR{}, &fakeNotify{}
	r := &Runner{Store: st, Model: model.client(t), Reader: &fakeReader{}, Identities: registered(), PR: pr, Notify: note}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	list := repairs(t, st)
	if len(list) != 3 {
		t.Fatalf("repairs: %+v", list)
	}
	// Owner, 2026-10-30: a changed list is no longer held. Both lists are kept
	// and it waits only for a read-only proof (the fake reader shows nothing).
	// The protected page and the new page are still held.
	reasons := map[string]string{"66": "protected", "4321": "a page the map does not know"}
	for _, rep := range list {
		switch rep.Page {
		case "52":
			if rep.Status == store.RepairHeldForOwner || !strings.Contains(rep.Summary, "list changed P52_GENDER") || !strings.Contains(rep.Summary, "both lists kept") {
				t.Errorf("page 52: %s %q", rep.Status, rep.Summary)
			}
		default:
			if rep.Status != store.RepairHeldForOwner || !strings.Contains(rep.Summary, reasons[rep.Page]) {
				t.Errorf("page %s: %s %q", rep.Page, rep.Status, rep.Summary)
			}
		}
	}
	if active, _, _ := st.ActiveCDCRelease(ctx); active != base.Version() {
		t.Fatal("a held change was released")
	}
	for _, page := range []string{"52", "66", "4321"} {
		if blocked, _ := st.CDCPageBlocked(ctx, page); !blocked {
			t.Errorf("page %s no longer waits", page)
		}
	}
	if len(pr.opened) != 2 || !pr.opened[0].Draft {
		t.Fatalf("PRs %d (draft %v)", len(pr.opened), len(pr.opened) > 0 && pr.opened[0].Draft)
	}
	// The change log has one dated line per held change.
	log, _ := st.CDCChangeLog(ctx, 10)
	if len(log) != 2 || log[0].Decision != "held for the owner" || log[0].SeenOn == "" {
		t.Fatalf("change log: %+v", log)
	}
	// Held is final for the runner: only page 52 is retried on the next pass, and
	// since F29 (2026-11-29, owner-approved) its retry reuses the saved assessment:
	// the change is the same, so no model is asked (it was one call a tick).
	calls := model.calls
	if err := r.Tick(ctx); err != nil || model.calls != calls {
		t.Fatalf("second tick: %v, calls %d", err, model.calls)
	}
}

// The model is not trusted: a "cosmetic" new required question is still a new
// question, and a name the reading does not show is refused.
func TestGuardIsStricterThanTheModel(t *testing.T) {
	base := cdcmap.Baseline()
	o := reading(t, base, "50", "50.4", nil, cdcmap.ObservedControl{ID: "P50_NEW_REQUIRED", Kind: "text", Visible: true, Required: true})
	events := []store.CDCChangeEvent{{ID: "e1", Page: "50", Changes: []cdcmap.Change{{Kind: "field_added", Control: "P50_NEW_REQUIRED"}}, Blocking: true}}
	ev := FindEvidence(base, events, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
	cases := BuildCases(base, ev, nil)
	// A required new question is asked on our form whatever the model said.
	ds := Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "cosmetic", Answer: "empty"}})
	if len(ds) != 1 || ds[0].Action != ActApply || ds[0].Ops[0].Answer == nil || ds[0].Ops[0].Answer.Mode != cdcmap.AnswerAsk || ds[0].Category != "question_added_required" {
		t.Fatalf("required field: %+v", ds)
	}
	ds = Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "renamed", Replacement: "P50_UIN"}})
	if ds[0].Action != ActOwner {
		t.Fatalf("rename to a name that is not missing: %+v", ds)
	}
	ds = Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "new_step"}})
	if ds[0].Action != ActOwner || !strings.Contains(ds[0].Reason, "does not fit") {
		t.Fatalf("class that does not fit the detector: %+v", ds)
	}
	// An optional new control off the form pages is recorded and released.
	opt := reading(t, base, "50", "50.4", nil, cdcmap.ObservedControl{ID: "P50_NOTE", Kind: "text", Visible: true})
	events = []store.CDCChangeEvent{{ID: "e2", Page: "50", Changes: []cdcmap.Change{{Kind: "field_added", Control: "P50_NOTE"}}, Blocking: true}}
	ev = FindEvidence(base, events, []cdcmap.Observation{opt}, func(string) *cdcmap.Snapshot { return base })
	cases = BuildCases(base, ev, nil)
	ds = Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "cosmetic"}})
	if ds[0].Action != ActApply || ds[0].Ops[0].Op != cdcmap.OpAddField || ds[0].Ops[0].Answer.Mode != cdcmap.AnswerEmpty || ds[0].Decision != "left empty (optional)" {
		t.Fatalf("optional field: %+v", ds)
	}
	// The owner's example: an optional generic question gets one answer for all.
	gen := reading(t, base, "50", "50.4", nil, cdcmap.ObservedControl{ID: "P50_OPERATION", Kind: "select", Visible: true})
	gen.Details = []cdcmap.ControlDetail{{ID: "P50_OPERATION", Label: "Operation of account", Options: []cdcmap.OptionDetail{{Code: "S", Label: "Self"}, {Code: "J", Label: "Joint"}}}}
	events = []store.CDCChangeEvent{{ID: "e3", Page: "50", Changes: []cdcmap.Change{{Kind: "field_added", Control: "P50_OPERATION"}}, Blocking: true}}
	ev = FindEvidence(base, events, []cdcmap.Observation{gen}, func(string) *cdcmap.Snapshot { return base })
	cases = BuildCases(base, ev, nil)
	if cases[0].Label != "Operation of account" || len(cases[0].Options) != 2 {
		t.Fatalf("the agent must see CDC's label and choices: %+v", cases[0])
	}
	ds = Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "cosmetic", Answer: "default", Value: "S"}})
	if a := ds[0].Ops[0].Answer; a == nil || a.Mode != cdcmap.AnswerDefault || a.Value != "S" || !strings.Contains(ds[0].Decision, "Self") {
		t.Fatalf("generic question: %+v", ds)
	}
	// A removed question stays in the map, sent only when CDC shows it.
	gone := reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": ""})
	events = []store.CDCChangeEvent{{ID: "e4", Page: "50", Changes: []cdcmap.Change{{Kind: "field_removed", Control: "P50_IBAN"}}, Blocking: true}}
	ev = FindEvidence(base, events, []cdcmap.Observation{gone}, func(string) *cdcmap.Snapshot { return base })
	cases = BuildCases(base, ev, nil)
	ds = Guard(base, cases, ev, []repair.CDCDecision{{ID: cases[0].ID, Class: "removed"}})
	if ds[0].Action != ActApply || ds[0].Ops[0].Op != cdcmap.OpMayBeAbsent {
		t.Fatalf("removed question: %+v", ds)
	}
	candidate, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: ds[0].Ops})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := candidate.Page("50")
	if _, kept := p.Fields["iban"]; !kept || !p.MayBeAbsentNames()["P50_IBAN"] {
		t.Fatal("the removed field was deleted from the map")
	}
	gone.Version = candidate.Version()
	if changes, _ := cdcmap.Detect(candidate, gone); len(changes) != 0 {
		t.Fatalf("the candidate still reports the removal: %+v", changes)
	}
}

// Budget, missing identity and the agent's refused answers each leave the page
// waiting with the reason in the owner's summary.
func TestBudgetIdentityAndRefusedAnswers(t *testing.T) {
	ctx := context.Background()
	base := cdcmap.Baseline()
	drift := func(st *store.Memory) {
		if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})); err != nil {
			t.Fatal(err)
		}
	}
	rename := func(c []repair.CDCCase) []repair.CDCDecision { return renamePairs(c, "P50_IBAN", "P50_IBAN_NO") }

	// No live reader: the fix waits for a test identity at stage registered.
	st := store.NewMemory()
	drift(st)
	model := &fakeModel{decide: rename}
	r := &Runner{Store: st, Model: model.client(t)}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	rep := repairs(t, st)[0]
	if rep.Status != store.RepairWaitingIdentity || !strings.Contains(rep.Summary, "stage registered") {
		t.Fatalf("no reader: %s %q", rep.Status, rep.Summary)
	}
	// Only an identity past page 50 is listed: page 50's buttons are gone for
	// it (CDC_PROTECTED I10), so it is not used.
	r.Reader = &fakeReader{page: func(*cdcmap.Snapshot) cdcmap.Observation { return cdcmap.Observation{} }}
	r.Identities = []Identity{{Label: "done", Stage: store.StageBrokerDone, CNIC: "0000000000002", Password: "x"}}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if rep = repairs(t, st)[0]; rep.Status != store.RepairWaitingIdentity {
		t.Fatalf("wrong-stage identity used: %s", rep.Status)
	}

	// Budget: one request a day; the second page waits for tomorrow.
	st = store.NewMemory()
	drift(st)
	if err := st.RecordCDCWalkObservation(ctx, reading(t, base, "54", "54.4", map[string]string{"P54_ZAKAT_STATUS": "P54_ZAKAT"})); err != nil {
		t.Fatal(err)
	}
	r = &Runner{Store: st, Model: (&fakeModel{decide: rename}).client(t), DailyRequests: 1}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, rep := range repairs(t, st) {
		statuses[rep.Page] = rep.Status
	}
	if statuses["54"] != store.RepairWaitingBudget {
		t.Fatalf("budget: %+v", statuses)
	}

	// A name outside the case is refused by the client; three refusals hold it.
	st = store.NewMemory()
	drift(st)
	bad := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision {
		out := renamePairs(c, "P50_IBAN", "P50_IBAN_NO")
		out[0] = repair.CDCDecision{ID: out[0].ID, Class: "renamed", Replacement: "P50_INVENTED"}
		return out
	}}
	r = &Runner{Store: st, Model: bad.client(t)}
	for i := 0; i < 3; i++ {
		if err := r.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if rep = repairs(t, st)[0]; rep.Status != store.RepairHeldForOwner || rep.Attempts != 3 {
		t.Fatalf("refused answers: %s %d", rep.Status, rep.Attempts)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "50"); !blocked {
		t.Fatal("page 50 released without a proven fix")
	}
}

// A test identity's flag that moves between read-only walks is a CDC rule
// change: recorded, assessed, resolved, never holding anyone.
func TestWalkFlagChangeIsARuleChangeThatHoldsNobody(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	fp := store.TestIdentityFingerprint("0000000000001")
	if err := st.SyncCDCTestIdentities(ctx, []store.CDCTestIdentity{{Fingerprint: fp, Label: "test-id-1", Stage: store.StageRegistered}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordCDCWalkFlags(ctx, fp, base.Version(), "50", map[string]string{"email": "verified", "mobile": "needed"}); err != nil {
		t.Fatal(err)
	}
	changes, err := st.RecordCDCWalkFlags(ctx, fp, base.Version(), "50", map[string]string{"email": "verified", "mobile": "verified"})
	if err != nil || len(changes) != 1 || changes[0].Control != "mobile" {
		t.Fatalf("flags: %v %+v", err, changes)
	}
	if blocked, _ := st.CDCPageBlocked(ctx, "50"); blocked {
		t.Fatal("a rule change must not hold page 50")
	}
	model := &fakeModel{decide: func(c []repair.CDCCase) []repair.CDCDecision {
		return []repair.CDCDecision{{ID: c[0].ID, Class: "rule_change"}}
	}}
	r := &Runner{Store: st, Model: model.client(t)}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	rep := repairs(t, st)[0]
	if rep.Status != store.RepairResolved || !strings.Contains(rep.Summary, "nobody is held") {
		t.Fatalf("flag repair: %s %q", rep.Status, rep.Summary)
	}
	if open, _ := st.OpenCDCChanges(ctx); len(open) != 0 {
		t.Fatalf("still open: %+v", open)
	}
}

// 2026-10-29 live: the model called one side of a rename "renamed" and the
// other "removed". The structure-checked rename explains the removal; without
// a valid rename, a removal still needs a live write proof.
func TestRenamePairCoversTheOtherSide(t *testing.T) {
	base := cdcmap.Baseline()
	o := reading(t, base, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})
	events := []store.CDCChangeEvent{{ID: "e1", Page: "50", Changes: []cdcmap.Change{{Kind: "field_added", Control: "P50_IBAN_NO"}, {Kind: "field_removed", Control: "P50_IBAN"}}, Blocking: true}}
	ev := FindEvidence(base, events, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
	cases := BuildCases(base, ev, nil)
	ds := Guard(base, cases, ev, []repair.CDCDecision{{ID: "c1", Class: "renamed", Replacement: "P50_IBAN"}, {ID: "c2", Class: "removed"}})
	plan := Summarize(ds)
	if ds[0].Action != ActApply || ds[1].Action != ActCovered || plan.WriteProof || plan.Owner || len(plan.Ops) != 1 {
		t.Fatalf("pair: %+v", ds)
	}
	// Without a rename both are kept: the new one asked, the old one may be absent.
	ds = Guard(base, cases, ev, []repair.CDCDecision{{ID: "c1", Class: "new_field"}, {ID: "c2", Class: "removed"}})
	if plan := Summarize(ds); plan.Owner || len(plan.Ops) != 2 || plan.Ops[0].Answer == nil || plan.Ops[1].Op != cdcmap.OpMayBeAbsent {
		t.Fatalf("no rename: %+v", ds)
	}
}
