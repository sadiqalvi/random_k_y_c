package cgp

import (
	"context"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// fakeCDC refuses the first press with CDC's tick message (54.1, 2026-10-29)
// and records every submit and re-render.
type fakeCDC struct {
	specs    []SubmitSpec
	observed []SubmitSpec
	refuse   int
	hold     error
}

func (f *fakeCDC) Submit(_ context.Context, spec SubmitSpec) (SubmitResult, error) {
	f.specs = append(f.specs, spec)
	if len(f.specs) <= f.refuse {
		return SubmitResult{}, &StepError{Page: spec.PageID, Request: spec.Request, Message: "Undertaking and Declaration/ Disclaimer/ Terms & Conditions must be checked"}
	}
	return SubmitResult{OK: true}, nil
}
func (f *fakeCDC) ObserveAfter(_ context.Context, spec SubmitSpec) error {
	f.observed = append(f.observed, spec)
	return f.hold
}

type quietObserver struct{}

func (quietObserver) Observe(context.Context, cdcmap.Observation) error { return nil }
func (quietObserver) BeforeWrite(context.Context, string) error         { return nil }

const riskURL = "https://example.test/cdc/cgp/r/centralized-gateway-portal/risk-profiling?p55_current_step=1"

// Owner, 2026-10-30: a page shows no tick until Proceed is pressed; then CDC
// shows the box and refuses until it is ticked. A tick the map knows is sent
// with the person's answer on one more press; never a third.
func TestLateTickPressedAgainOnce(t *testing.T) {
	base := cdcmap.Baseline()
	s, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{
		{Op: cdcmap.OpAddField, Page: "55", Key: "P55_UNDERTAKING", Name: "P55_UNDERTAKING", After: cdcmap.AfterProceed,
			Answer: &cdcmap.Answer{Mode: cdcmap.AnswerAsk, Tick: "Y", Label: "I confirm the information above", Step: "55.1", Since: "2026-10-30"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := cdcmap.WithObserver(cdcmap.WithAnswers(cdcmap.WithSnapshot(context.Background(), s), map[string]string{"P55_UNDERTAKING": "Y"}), quietObserver{})
	f := &fakeCDC{refuse: 1}
	if _, err := mappedSubmit(ctx, f, SubmitSpec{PageID: "55", URL: riskURL, Request: "Next_FATCA", ExpectRedirect: true, Items: map[string]string{"P55_TIN": "1"}}); err != nil {
		t.Fatalf("second press: %v", err)
	}
	if len(f.specs) != 2 || f.specs[0].After != "" || f.specs[1].After != cdcmap.AfterProceed {
		t.Fatalf("presses: %+v", f.specs)
	}
	for i, spec := range f.specs {
		optional := false
		for _, n := range spec.OptionalItems {
			optional = optional || n == "P55_UNDERTAKING"
		}
		if spec.Items["P55_UNDERTAKING"] != "Y" || !optional {
			t.Fatalf("press %d: tick %q optional %v", i+1, spec.Items["P55_UNDERTAKING"], optional)
		}
	}
	// CDC's tick message second in its list still counts.
	if !tickRefused(&ValidationError{StepError: StepError{Page: "55"}, PortalErrors: []string{"Tax residence is required", "Terms & Conditions must be checked"}}) || tickRefused(&ValidationError{PortalErrors: []string{"Tax residence is required"}}) {
		t.Fatal("tick refusal not read from every CDC message")
	}
	// Refused twice: the error comes back, no third press.
	f = &fakeCDC{refuse: 5}
	if _, err := mappedSubmit(ctx, f, SubmitSpec{PageID: "55", URL: riskURL, Request: "Next_FATCA", ExpectRedirect: true}); err == nil || len(f.specs) != 2 {
		t.Fatalf("third press or lost error: %d %v", len(f.specs), err)
	}
	// The person did not tick it on our form: nothing is ticked for them, and
	// the map's tick is not sent.
	none := cdcmap.WithObserver(cdcmap.WithAnswers(cdcmap.WithSnapshot(context.Background(), s), map[string]string{"P55_UNDERTAKING": "false"}), quietObserver{})
	f = &fakeCDC{refuse: 1}
	_, _ = mappedSubmit(none, f, SubmitSpec{PageID: "55", URL: riskURL, Request: "Next_FATCA", ExpectRedirect: true})
	if f.specs[0].Items["P55_UNDERTAKING"] != "" {
		t.Fatal("ticked without the person's answer")
	}
}

// A tick the submit already sends that the map knows without the mark is its
// own code's business (54.1's ProfessionFlow saves a draft and presses again):
// no extra press and no re-render. A new tick is only looked at: the page is
// rendered again, nothing is pressed, and the observer's hold comes back.
func TestUnknownTickIsObservedNeverPressed(t *testing.T) {
	ctx := cdcmap.WithObserver(context.Background(), quietObserver{})
	f := &fakeCDC{refuse: 5}
	_, err := mappedSubmit(ctx, f, SubmitSpec{PageID: "54", URL: "https://example.test/x?p54_current_step=1", Request: "Next_profession", ExpectRedirect: true, Items: map[string]string{"P54_ACCEPTANCE": "Y"}})
	if err == nil || len(f.specs) != 1 || len(f.observed) != 0 {
		t.Fatalf("known tick: %d presses, %d renders, %v", len(f.specs), len(f.observed), err)
	}

	hold := &cdcmap.HoldError{Page: "55"}
	f = &fakeCDC{refuse: 5, hold: hold}
	_, err = mappedSubmit(ctx, f, SubmitSpec{PageID: "55", URL: riskURL, Request: "Next_FATCA", ExpectRedirect: true, Items: map[string]string{"P55_TIN": "1"}})
	var got *cdcmap.HoldError
	if !errors.As(err, &got) || len(f.specs) != 1 || len(f.observed) != 1 {
		t.Fatalf("new tick: %d presses, %d renders, %v", len(f.specs), len(f.observed), err)
	}
	// No observer (nothing to learn): CDC's refusal comes back as it was.
	f = &fakeCDC{refuse: 5}
	if _, err := mappedSubmit(context.Background(), f, SubmitSpec{PageID: "55", URL: riskURL, Request: "Next_FATCA", ExpectRedirect: true}); err == nil || len(f.specs) != 1 || len(f.observed) != 0 {
		t.Fatalf("without observer: %d presses, %d renders", len(f.specs), len(f.observed))
	}
}

// Owner, 2026-10-30: "make all cdc ticks automatic". A tick the map answers
// for everyone is sent without any answer from the person, on the second press
// when CDC shows it only after Proceed.
func TestAutomaticTickNeedsNoAnswer(t *testing.T) {
	base := cdcmap.Baseline()
	s, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{
		{Op: cdcmap.OpAddField, Page: "55", Key: "P55_NEW_ACCEPTANCE", Name: "P55_NEW_ACCEPTANCE", After: cdcmap.AfterProceed,
			Answer: &cdcmap.Answer{Mode: cdcmap.AnswerDefault, Value: "Y", Tick: "Y", Step: "55.1", Since: "2026-10-30"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := cdcmap.WithObserver(cdcmap.WithSnapshot(context.Background(), s), quietObserver{})
	f := &fakeCDC{refuse: 1}
	if _, err := mappedSubmit(ctx, f, SubmitSpec{PageID: "55", URL: riskURL, Request: "Next_FATCA", ExpectRedirect: true}); err != nil {
		t.Fatal(err)
	}
	if len(f.specs) != 2 || f.specs[1].Items["P55_NEW_ACCEPTANCE"] != "Y" || f.specs[1].After != cdcmap.AfterProceed {
		t.Fatalf("automatic tick: %+v", f.specs)
	}
}
