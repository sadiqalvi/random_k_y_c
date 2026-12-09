package cgp

import (
	"context"
	"errors"
	"testing"
)

func TestReviewFlow_RequiresURL(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := ReviewFlow{S: fs}
	_, err := flow.Close(context.Background(), "")
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("want StepError for missing URL, got %v", err)
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit without a portal-supplied URL")
	}
}

func TestReviewFlow_CloseNoOverrides(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := ReviewFlow{S: fs}
	if _, err := flow.Close(context.Background(), "/page90?dialogCs=abc"); err != nil {
		t.Fatal(err)
	}
	sp := fs.submits[0]
	if sp.Request != "close" || sp.PageID != "90" {
		t.Errorf("bad submit: %+v", sp)
	}
	if len(sp.Items) != 0 {
		t.Errorf("review is read-only; no item overrides, got %v", sp.Items)
	}
	if sp.URL != "/page90?dialogCs=abc" {
		t.Errorf("must use the portal's own URL verbatim, got %q", sp.URL)
	}
}
