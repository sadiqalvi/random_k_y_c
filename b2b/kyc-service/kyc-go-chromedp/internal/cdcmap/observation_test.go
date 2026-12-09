package cdcmap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func observationFixture(t *testing.T) (*Snapshot, Observation) {
	t.Helper()
	p := Page{ID: "52", Path: "/cdc/cgp/r/centralized-gateway-portal/personal-info", Fields: map[string]Field{"name": {Name: "P52_NAME", Kind: "input", Variants: map[string]Control{"52.1": {Kind: "text", Required: true, Visible: true}}}}, Actions: map[string]Action{}}
	b, _ := json.Marshal(p)
	s, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return s, Observation{Version: s.Version(), Page: "52", Step: "52.1", Complete: true, Controls: []ObservedControl{{ID: "P52_NAME", Kind: "text", Required: true, Visible: true}}}
}
func TestDetectStructuralDriftWithoutValues(t *testing.T) {
	s, baseline := observationFixture(t)
	for _, tc := range []struct {
		name, kind string
		mutate     func(*Observation)
	}{
		{"unchanged", "", func(o *Observation) {}},
		{"added", "field_added", func(o *Observation) {
			o.Controls = append(o.Controls, ObservedControl{ID: "P52_NEW_QUESTION", Kind: "text", Visible: true})
		}},
		{"removed", "field_removed", func(o *Observation) { o.Controls = nil }},
		{"partial has no removal", "", func(o *Observation) { o.Controls = nil; o.Complete = false }},
		{"required", "required_changed", func(o *Observation) { o.Controls[0].Required = false }},
		{"kind", "kind_changed", func(o *Observation) { o.Controls[0].Kind = "select" }},
		{"unrelated step", "", func(o *Observation) { o.Step = "52.2"; o.Controls = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := baseline
			o.Controls = append([]ObservedControl(nil), baseline.Controls...)
			tc.mutate(&o)
			changes, err := Detect(s, o)
			if err != nil {
				t.Fatal(err)
			}
			if tc.kind == "" && len(changes) != 0 {
				t.Fatalf("unexpected change: %v", changes)
			}
			if tc.kind != "" && (len(changes) == 0 || changes[0].Kind != tc.kind) {
				t.Fatalf("changes: %v", changes)
			}
		})
	}
	bad := baseline
	bad.Version = strings.Repeat("0", 64)
	if _, err := Detect(s, bad); err == nil {
		t.Fatal("unrelated version accepted")
	}
	bad = baseline
	bad.Flags = map[string]string{"email": "person@example.test"}
	if err := bad.Validate(); err == nil {
		t.Fatal("personal flag value accepted")
	}
	bad = baseline
	bad.Controls = []ObservedControl{{ID: "person@example.test", Kind: "text"}}
	if err := bad.Validate(); err == nil {
		t.Fatal("personal identifier accepted")
	}
}

type walkFixture struct {
	calls int
	s     *Snapshot
	fail  bool
}

func (r *walkFixture) ObservePage(ctx context.Context, page string) (Observation, error) {
	r.calls++
	if r.fail {
		return Observation{}, errors.New("unreachable")
	}
	return Observation{Version: r.s.Version(), Page: page}, nil
}

type walkObserver struct{ observed int }

func (o *walkObserver) Observe(context.Context, Observation) error { o.observed++; return nil }
func (o *walkObserver) BeforeWrite(context.Context, string) error {
	return errors.New("walk must not write")
}
func TestReadOnlyWalkStopsOnFirstFailure(t *testing.T) {
	s, _ := observationFixture(t)
	r := &walkFixture{s: s}
	o := &walkObserver{}
	if err := Walk(context.Background(), r, o, []string{"52", "54"}); err != nil {
		t.Fatal(err)
	}
	if r.calls != 2 || o.observed != 2 {
		t.Fatal("walk did not read pages")
	}
	r.fail = true
	if err := Walk(context.Background(), r, o, []string{"52", "54"}); err == nil || r.calls != 3 {
		t.Fatal("walk continued after failure")
	}
}

// Gaps in CDC's numbering are not evidence that pages exist. Treat an unknown
// page as new instead of silently recognizing an invented empty placeholder.
func TestUnobservedPageNumbersRemainNew(t *testing.T) {
	// 71 and 72 left this list on 2026-11-06: CDC showed them on 2026-11-03, once
	// a test account had a nominee (the nominee's CNIC, front and back).
	for _, id := range []string{"68", "77", "78"} {
		if _, ok := Baseline().Page(id); ok {
			t.Fatal("unobserved page entered baseline")
		}
		changes, err := Detect(Baseline(), Observation{Version: Baseline().Version(), Page: id})
		if err != nil || len(changes) != 1 || changes[0].Kind != "new_page" {
			t.Fatal("new page was not detected")
		}
	}
}
