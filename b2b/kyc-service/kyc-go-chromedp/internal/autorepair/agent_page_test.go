package autorepair

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// pageModel answers both requests: the classification (every case a new_step)
// and the page plan, which it takes from plan.
type pageModel struct {
	mu    sync.Mutex
	plans int
	plan  func(repair.CDCPageCase) repair.CDCPagePlan
}

func (f *pageModel) client(t *testing.T, provider string) repair.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		var out []byte
		if strings.Contains(body.Messages[0].Content, "You map one new page") {
			var pc repair.CDCPageCase
			_ = json.Unmarshal([]byte(body.Messages[1].Content), &pc)
			f.mu.Lock()
			f.plans++
			f.mu.Unlock()
			out, _ = json.Marshal(f.plan(pc))
		} else {
			var in struct {
				Cases []repair.CDCCase `json:"cases"`
			}
			_ = json.Unmarshal([]byte(body.Messages[1].Content), &in)
			var ds []repair.CDCDecision
			for _, c := range in.Cases {
				ds = append(ds, repair.CDCDecision{ID: c.ID, Class: "new_step"})
			}
			out, _ = json.Marshal(map[string]any{"decisions": ds})
		}
		resp, _ := json.Marshal(map[string]any{"model": "test", "choices": []any{map[string]any{"message": map[string]string{"content": string(out)}}}})
		w.Write(resp)
	}))
	t.Cleanup(srv.Close)
	if provider == "deepseek" {
		return repair.Client{Provider: "deepseek", Model: "deepseek-flash", Key: "k", DeepSeekPaidApproved: true, HTTP: &http.Client{Transport: rewrite{srv.URL}}}
	}
	return repair.Client{Provider: "openrouter", Model: "openrouter/free", Key: "test", HTTP: &http.Client{Transport: rewrite{srv.URL}}}
}

const newDialog = "/cdc/cgp/r/centralized-gateway-portal/source-of-funds-confirmation"

// newDialogReading is a dialog CDC added behind a link on page 54: a tick that
// confirms, a read-only name CDC fills, and Submit / Cancel.
func newDialogReading(base *cdcmap.Snapshot, ask bool) cdcmap.Observation {
	o := cdcmap.Observation{Version: base.Version(), Page: "147", Path: newDialog, From: "54", Complete: true, Buttons: []string{"Submit", "Cancel"},
		Controls: []cdcmap.ObservedControl{
			{ID: "P147_CONFIRM", Kind: "checkbox", Visible: true, Required: true},
			{ID: "P147_NAME", Kind: "text", Visible: true, Readonly: true},
		},
		Details: []cdcmap.ControlDetail{
			{ID: "P147_CONFIRM", Label: "I confirm the source of funds declared above", Options: []cdcmap.OptionDetail{{Code: "Y"}}},
			{ID: "P147_NAME", Label: "Name"},
		}}
	if ask {
		o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: "P147_EMPLOYER", Kind: "text", Visible: true, Required: true})
		o.Details = append(o.Details, cdcmap.ControlDetail{ID: "P147_EMPLOYER", Label: "Employer name"})
	}
	return o
}

func dialogPlan(pc repair.CDCPageCase) repair.CDCPagePlan {
	p := repair.CDCPagePlan{Kind: "dialog", Parent: "54", Forward: "Submit"}
	for _, c := range pc.Controls {
		a := repair.CDCPageAnswer{ID: c.ID, Answer: "empty"}
		if c.ID == "P147_CONFIRM" {
			a.Answer, a.Value = "default", "Y"
		}
		if c.ID == "P147_EMPLOYER" {
			a.Answer = "ask"
		}
		p.Answers = append(p.Answers, a)
	}
	return p
}

// Owner, 2026-11-08: "use deepseek for new pages, so that the map stays
// unaffected ... after the new map is added it must run the id's again". A new
// dialog is planned by DeepSeek, checked against CDC's reading, walked on a test
// account with the candidate and released; the confirming tick is automatic.
func TestNewDialogIsMappedByDeepSeekAndReleased(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	o := newDialogReading(base, false)
	if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
		t.Fatal(err)
	}
	m := &pageModel{plan: dialogPlan}
	ds := m.client(t, "deepseek")
	reader := &fakeReader{page: func(c *cdcmap.Snapshot) cdcmap.Observation { return newDialogReading(c, false) }}
	r := &Runner{Store: st, Model: m.client(t, "gemini"), Escalation: &ds, MajorFirst: true, DeepSeekPeak: "always", DeepSeekDailyUSD: 1, Reader: reader, Identities: registered(), PR: &fakePR{}, Notify: &fakeNotify{}}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	list := repairs(t, st)
	if len(list) != 1 || list[0].Status != store.RepairReleased {
		t.Fatalf("repairs: %+v", list)
	}
	if m.plans != 1 || len(reader.used) != 1 {
		t.Fatalf("plans %d, test-account walks %v", m.plans, reader.used)
	}
	active, _, _ := st.ActiveCDCRelease(ctx)
	got, err := st.LoadCDCMap(ctx, active)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := got.Page("147")
	if !ok || p.Agent == nil || p.Agent.Kind != cdcmap.AgentDialog || p.Agent.Parent != "54" || p.Actions[cdcmap.AgentForward].Request != "Submit" || !p.DynamicURL {
		t.Fatalf("page 147: %+v", p)
	}
	if a := p.Fields["P147_CONFIRM"].Answer; a == nil || a.Mode != cdcmap.AnswerDefault || a.Tick != "Y" {
		t.Fatalf("the confirming tick is not automatic: %+v", a)
	}
	if a := p.Fields["P147_NAME"].Answer; a == nil || a.Mode != cdcmap.AnswerEmpty {
		t.Fatalf("CDC's read-only name is sent: %+v", a)
	}
	var stages []StageResult
	_ = json.Unmarshal(list[0].Proof, &stages)
	if len(stages) < 2 || !stages[1].Passed || !strings.Contains(stages[1].Detail, "whole walk") {
		t.Fatalf("the test account was not walked with the candidate: %+v", stages)
	}
}

// Owner, 2026-11-08: a required question on a new page is looked at first. A
// generic one (what kind of investment) is answered with CDC's own code for
// everyone; a personal one (an employer's or a relative's name) is asked of the
// applicant through the API. Either way the page is mapped and released.
func TestNewPageGenericAnsweredPersonalAsked(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	read := func(c *cdcmap.Snapshot) cdcmap.Observation {
		o := newDialogReading(c, true)
		o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: "P147_INVEST_TYPE", Kind: "select", Visible: true, Required: true},
			cdcmap.ObservedControl{ID: "P147_MOTHER", Kind: "select", Visible: true, Required: true})
		o.Details = append(o.Details, cdcmap.ControlDetail{ID: "P147_INVEST_TYPE", Label: "What type of investment are you planning?", Options: []cdcmap.OptionDetail{{Code: "EQ", Label: "Equities"}, {Code: "MF", Label: "Mutual funds"}}},
			cdcmap.ControlDetail{ID: "P147_MOTHER", Label: "Mother's maiden name", Options: []cdcmap.OptionDetail{{Code: "A", Label: "A"}}})
		return o
	}
	if err := st.RecordCDCWalkObservation(ctx, read(base)); err != nil {
		t.Fatal(err)
	}
	plan := func(pc repair.CDCPageCase) repair.CDCPagePlan {
		p := dialogPlan(pc)
		for i := range p.Answers {
			switch p.Answers[i].ID {
			case "P147_INVEST_TYPE":
				p.Answers[i].Answer, p.Answers[i].Value = "default", "EQ"
			case "P147_MOTHER": // the model gets it wrong; the label says it is personal
				p.Answers[i].Answer, p.Answers[i].Value = "default", "A"
			}
		}
		return p
	}
	m := &pageModel{plan: plan}
	r := &Runner{Store: st, Model: m.client(t, "gemini"), Reader: &fakeReader{page: read}, Identities: registered(), PR: &fakePR{}, Notify: &fakeNotify{}}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	list := repairs(t, st)
	if len(list) != 1 || list[0].Status != store.RepairReleased || !strings.Contains(list[0].Summary, "P147_EMPLOYER") {
		t.Fatalf("repairs: %+v", list)
	}
	active, _, _ := st.ActiveCDCRelease(ctx)
	got, _ := st.LoadCDCMap(ctx, active)
	p, _ := got.Page("147")
	if a := p.Fields["P147_INVEST_TYPE"].Answer; a == nil || a.Mode != cdcmap.AnswerDefault || a.Value != "EQ" {
		t.Fatalf("the generic question is not answered for everyone: %+v", a)
	}
	for _, name := range []string{"P147_EMPLOYER", "P147_MOTHER"} {
		if a := p.Fields[name].Answer; a == nil || a.Mode != cdcmap.AnswerAsk || a.Label == "" {
			t.Fatalf("%s is not asked: %+v", name, a)
		}
	}
	if a := p.Fields["P147_MOTHER"].Answer; a.Kind != "select" || len(a.Choices) != 1 || a.Choices[0].Code != "A" {
		t.Fatalf("CDC's choices are not kept for the form: %+v", a)
	}
}

// The parent comes from CDC (the page the walk opened the dialog from), not
// from the model.
func TestNewPageParentMustBeWhereCDCOpenedIt(t *testing.T) {
	base := cdcmap.Baseline()
	o := newDialogReading(base, false)
	c := repair.CDCCase{ID: "c1", Page: "147", Change: "new_page", Address: "source-of-funds-confirmation"}
	plan := dialogPlan(repair.CDCPageCase{Controls: []repair.CDCPageControl{{ID: "P147_CONFIRM"}, {ID: "P147_NAME"}}})
	plan.Parent = "55"
	if _, why := agentPageOps(base, c, Evidence{Reading: o, Found: true}, &plan, "2026-11-08"); !strings.Contains(why, "opened it from (54)") {
		t.Fatalf("parent not checked: %q", why)
	}
	plan.Parent, plan.Forward = "54", "Delete"
	if _, why := agentPageOps(base, c, Evidence{Reading: o, Found: true}, &plan, "2026-11-08"); !strings.Contains(why, "not on the page") {
		t.Fatalf("forward not checked: %q", why)
	}
	plan.Forward = "Cancel" // on the page, but it throws the page away
	if _, why := agentPageOps(base, c, Evidence{Reading: o, Found: true}, &plan, "2026-11-08"); !strings.Contains(why, "goes back, closes or deletes") {
		t.Fatalf("a cancel button was taken as forward: %q", why)
	}
	c.Page = "146"
	plan.Forward = "Submit"
	if _, why := agentPageOps(base, c, Evidence{Reading: o, Found: true}, &plan, "2026-11-08"); !strings.Contains(why, "protected") {
		t.Fatalf("protected id not refused: %q", why)
	}
}

// A step page never presses a Submit: it could be the application's final submit.
func TestAgentStepNeverPressesSubmit(t *testing.T) {
	base := cdcmap.Baseline()
	op := cdcmap.Op{Op: cdcmap.OpAddPage, Page: "148", Path: "/cdc/cgp/r/centralized-gateway-portal/extra-step", Forward: "Submit", Agent: &cdcmap.AgentPage{Kind: cdcmap.AgentStep, Parent: "55", Since: "2026-11-08"}}
	if _, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{op}}); err == nil {
		t.Fatal("a step page may press Submit")
	}
	op.Forward = "Proceed_next"
	if _, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{op}}); err != nil {
		t.Fatal(err)
	}
}

// One change seen on two accounts and carried over a map release is one repair,
// one pull request and one email (2026-11-08: pages 71, 72 and 146 made 3-4 each).
func TestOneRecordPerChange(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	sahulat := newDialogReading(base, true)
	normal := sahulat
	normal.AccountType = cdcmap.AccountNormal
	for _, o := range []cdcmap.Observation{sahulat, normal} {
		if err := st.RecordCDCWalkObservation(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	// A plan the guard refuses (Cancel is not a forward button): held, recorded once.
	m := &pageModel{plan: func(pc repair.CDCPageCase) repair.CDCPagePlan { p := dialogPlan(pc); p.Forward = "Cancel"; return p }}
	pr, note := &fakePR{}, &fakeNotify{}
	r := &Runner{Store: st, Model: m.client(t, "gemini"), PR: pr, Notify: note}
	for i := 0; i < 2; i++ {
		if err := r.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if list := repairs(t, st); len(list) != 1 {
		t.Fatalf("repairs: %d", len(list))
	}
	if len(pr.opened) != 1 {
		t.Fatalf("pull requests: %d", len(pr.opened))
	}
}

// The shipped map is released at start with the agent's released fixes on top,
// and only when CDC's latest readings allow it.
func TestReleaseShippedKeepsAgentFixes(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	if msg, err := ReleaseShipped(ctx, st, base); err != nil || msg != "" {
		t.Fatalf("the active map is the shipped one: %q %v", msg, err)
	}
	// The agent released a fix: an optional question on 52.1.
	fix := cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{{Op: cdcmap.OpAddField, Page: "52", Key: "P52_NICKNAME", Name: "P52_NICKNAME", Step: "52.1", Control: &cdcmap.Control{Kind: "text", Visible: true}, Answer: &cdcmap.Answer{Mode: cdcmap.AnswerEmpty, Since: "2026-11-08"}}}}
	fixed, _, err := cdcmap.Apply(base, fix)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProvenCDCMap(ctx, fixed, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseCDCRepair(ctx, base.Version(), fixed, nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(fix)
	if err := st.SaveCDCRepair(ctx, store.CDCRepair{ID: "r1", BaseVersion: base.Version(), Page: "52", Status: store.RepairReleased, Patch: raw, CandidateVersion: fixed.Version()}); err != nil {
		t.Fatal(err)
	}
	// A new build ships a map with one more page (an agent dialog, for the test).
	shipped, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{{Op: cdcmap.OpAddPage, Page: "147", Path: newDialog, Forward: "Submit", Agent: &cdcmap.AgentPage{Kind: cdcmap.AgentDialog, Parent: "54", Since: "2026-11-08"}}}})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := ReleaseShipped(ctx, st, shipped)
	if err != nil || !strings.Contains(msg, "1 agent fix op") {
		t.Fatalf("%q %v", msg, err)
	}
	active, _, _ := st.ActiveCDCRelease(ctx)
	got, _ := st.LoadCDCMap(ctx, active)
	p52, _ := got.Page("52")
	if _, ok := got.Page("147"); !ok || p52.Fields["P52_NICKNAME"].Name == "" {
		t.Fatal("the shipped page or the agent's fix is missing from the released map")
	}
	// Running again changes nothing.
	if msg, err := ReleaseShipped(ctx, st, shipped); err != nil || msg != "" {
		t.Fatalf("second start: %q %v", msg, err)
	}
}

// 2026-11-08 live: the walk opened "change password" (107, password fields) and a
// document viewer (134, only Back_1) from page 62. Such a page is recorded as off
// the account-opening path and released, not held, and costs no model request.
func TestPageOffThePathIsRecordedNotHeld(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	read := func(c *cdcmap.Snapshot) cdcmap.Observation {
		return cdcmap.Observation{Version: c.Version(), Page: "1107", Path: "/cdc/cgp/r/centralized-gateway-portal/change-password-3", From: "62", Complete: true, Buttons: []string{"Back", "Submit"},
			Controls: []cdcmap.ObservedControl{{ID: "P1107_PWD", Kind: "password", Visible: true, Required: true}}}
	}
	if err := st.RecordCDCWalkObservation(ctx, read(base)); err != nil {
		t.Fatal(err)
	}
	m := &pageModel{plan: dialogPlan}
	r := &Runner{Store: st, Model: m.client(t, "gemini"), Reader: &fakeReader{page: read}, Identities: registered(), PR: &fakePR{}, Notify: &fakeNotify{}}
	if err := r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	list := repairs(t, st)
	if len(list) != 1 || list[0].Status != store.RepairReleased || m.plans != 0 {
		t.Fatalf("repairs %+v, plans %d", list, m.plans)
	}
	active, _, _ := st.ActiveCDCRelease(ctx)
	got, _ := st.LoadCDCMap(ctx, active)
	if p, ok := got.Page("1107"); !ok || !p.Outside || len(p.Fields) != 0 || len(p.Actions) != 0 {
		t.Fatalf("page: %+v", p)
	}
	if ch, _ := cdcmap.Detect(got, read(got)); len(ch) != 0 {
		t.Fatalf("an outside page reads as changed: %+v", ch)
	}
	if !OutsidePath(cdcmap.Observation{Buttons: []string{"Back_1"}}) || OutsidePath(cdcmap.Observation{Buttons: []string{"Back", "Proceed"}}) {
		t.Fatal("OutsidePath")
	}
}
