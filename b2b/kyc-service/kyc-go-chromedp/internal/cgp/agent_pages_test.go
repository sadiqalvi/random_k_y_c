package cgp

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// agentCDC refuses page 54's Proceed until the agent dialog was submitted, serves
// page 54 with the dialog's link, and records every press.
type agentCDC struct {
	specs     []SubmitSpec
	gets      []string
	submitted bool
	redirect  string
}

func (f *agentCDC) Submit(_ context.Context, spec SubmitSpec) (SubmitResult, error) {
	f.specs = append(f.specs, spec)
	switch {
	case spec.PageID == "147":
		f.submitted = true
		return SubmitResult{OK: true, Redirect: "https://example.test/cdc/cgp/r/centralized-gateway-portal/other-details"}, nil
	case spec.PageID == "54" && spec.SkipValidate:
		return SubmitResult{OK: true}, nil // the draft save
	case spec.PageID == "54" && !f.submitted:
		return SubmitResult{}, &ValidationError{StepError: StepError{Page: "54", Request: spec.Request}, PortalErrors: []string{"Source of funds confirmation must be submitted to proceed"}}
	case spec.PageID == "148":
		return SubmitResult{OK: true, Redirect: "https://example.test/cdc/cgp/r/centralized-gateway-portal/investor-documents"}, nil
	}
	return SubmitResult{OK: true, Redirect: f.redirect}, nil
}

func (f *agentCDC) Get(_ context.Context, u string) (string, error) {
	f.gets = append(f.gets, u)
	return `<a href="javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/source-of-funds-confirmation?session=1&cs=SIGNED',{title:'x'})">clicking here</a>`, nil
}

func agentMap(t *testing.T) *cdcmap.Snapshot {
	t.Helper()
	base := cdcmap.Baseline()
	s, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{
		{Op: cdcmap.OpAddPage, Page: "147", Path: "/cdc/cgp/r/centralized-gateway-portal/source-of-funds-confirmation", Forward: "Submit", Agent: &cdcmap.AgentPage{Kind: cdcmap.AgentDialog, Parent: "54", Since: "2026-11-08"}},
		{Op: cdcmap.OpAddField, Page: "147", Key: "P147_CONFIRM", Name: "P147_CONFIRM", Answer: &cdcmap.Answer{Mode: cdcmap.AnswerDefault, Value: "Y", Tick: "Y", Since: "2026-11-08"}},
		{Op: cdcmap.OpAddPage, Page: "148", Path: "/cdc/cgp/r/centralized-gateway-portal/extra-step", Forward: "Proceed_next", Agent: &cdcmap.AgentPage{Kind: cdcmap.AgentStep, Parent: "55", Since: "2026-11-08"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const zakatURL = "https://example.test/cdc/cgp/r/centralized-gateway-portal/other-details?p54_current_step=4"

// Owner, 2026-11-08: a page DeepSeek mapped runs from the map. CDC refuses page
// 54 until the new dialog is submitted: pyPSX saves 54 as a draft, opens the
// dialog from 54's signed link, ticks the confirmation and presses Submit, then
// presses 54 again, once.
func TestAgentDialogOpenedAfterRefusal(t *testing.T) {
	ctx := cdcmap.WithObserver(cdcmap.WithSnapshot(context.Background(), agentMap(t)), quietObserver{})
	f := &agentCDC{}
	if _, err := mappedSubmit(ctx, f, SubmitSpec{PageID: "54", URL: zakatURL, Request: "Proceed_mobile", ExpectRedirect: true, Items: map[string]string{"P54_ZAKAT_STATUS": "5"}}); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range f.specs {
		order = append(order, s.PageID+":"+s.Request)
	}
	if strings.Join(order, " ") != "54:Proceed_mobile 54:Save_as_Draft_zakat 147:Submit 54:Proceed_mobile" {
		t.Fatalf("presses: %v", order)
	}
	dialog := f.specs[2]
	if !strings.Contains(dialog.URL, "cs=SIGNED") || dialog.Items["P147_CONFIRM"] != "Y" {
		t.Fatalf("dialog press: %+v", dialog)
	}
	if !f.specs[3].AgentPass {
		t.Fatal("the press again could start another round")
	}
	// Refused again after the dialog: the error comes back, no third press of 54.
	f = &agentCDC{}
	f.submitted = false
	stubborn := &refuseAlways{agentCDC: f}
	if _, err := mappedSubmit(ctx, stubborn, SubmitSpec{PageID: "54", URL: zakatURL, Request: "Proceed_mobile", ExpectRedirect: true}); err == nil {
		t.Fatal("a refusal was swallowed")
	}
	n := 0
	for _, s := range stubborn.specs {
		if s.PageID == "54" && !s.SkipValidate {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("page 54 pressed %d times", n)
	}
}

type refuseAlways struct{ *agentCDC }

func (r *refuseAlways) Submit(ctx context.Context, spec SubmitSpec) (SubmitResult, error) {
	res, err := r.agentCDC.Submit(ctx, spec)
	if spec.PageID == "54" && !spec.SkipValidate {
		return SubmitResult{}, &ValidationError{StepError: StepError{Page: "54"}, PortalErrors: []string{"still refused"}}
	}
	return res, err
}

// A step CDC now sends page 55's press to is passed with its forward action and
// the flow follows on to where CDC sends it next.
func TestAgentStepFollowed(t *testing.T) {
	ctx := cdcmap.WithObserver(cdcmap.WithSnapshot(context.Background(), agentMap(t)), quietObserver{})
	f := &agentCDC{redirect: "https://example.test/cdc/cgp/r/centralized-gateway-portal/extra-step?session=1"}
	res, err := mappedSubmit(ctx, f, SubmitSpec{PageID: "55", URL: riskURL, Request: "Next_FATCA", ExpectRedirect: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.specs) != 2 || f.specs[1].PageID != "148" || f.specs[1].Request != "Proceed_next" || !strings.Contains(res.Redirect, "investor-documents") {
		t.Fatalf("presses %+v, redirect %q", f.specs, res.Redirect)
	}
	// A page with no agent dialog keeps CDC's refusal as it was.
	plain := cdcmap.WithObserver(cdcmap.WithSnapshot(context.Background(), cdcmap.Baseline()), quietObserver{})
	g := &agentCDC{}
	if _, err := mappedSubmit(plain, g, SubmitSpec{PageID: "54", URL: zakatURL, Request: "Proceed_mobile", ExpectRedirect: true}); err == nil || len(g.specs) != 1 {
		t.Fatalf("no agent page, yet %d presses (%v)", len(g.specs), err)
	}
}

func TestDialogLinks(t *testing.T) {
	html := `apex.navigation.dialog('f?p=1:146:2&cs=A',{}) x apex.navigation.dialog('/cdc/x/new-form?cs=B',{})`
	if got := DialogLinks(html); len(got) != 2 || got[0] != "f?p=1:146:2&cs=A" {
		t.Fatalf("%q", got)
	}
	if DialogLink(html, "new-form") != "/cdc/x/new-form?cs=B" || DialogLink(html, "other") != "" {
		t.Fatal("dialog link by route")
	}
}
