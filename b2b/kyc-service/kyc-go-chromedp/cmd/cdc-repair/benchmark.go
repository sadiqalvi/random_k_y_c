package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// A benchmark scenario is one kind of CDC change, built on the shipped map
// from what the live logs showed (2026-10-27 to 30) and the owner's examples
// (2026-10-30). Expected says, per changed control, what the end result must
// be: the guard's action plus, for new questions, the answer mode.
type scenario struct {
	name     string
	reading  func(*cdcmap.Snapshot) cdcmap.Observation
	expected map[string]string // control -> "action[:answer]"
}

func pageReading(s *cdcmap.Snapshot, page, step string, rename map[string]string, extra ...cdcmap.ObservedControl) cdcmap.Observation {
	p, _ := s.Page(page)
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
	return append2(o, extra...)
}

func append2(o cdcmap.Observation, extra ...cdcmap.ObservedControl) cdcmap.Observation {
	o.Controls = append(o.Controls, extra...)
	return o
}

func detail(id, label string, options ...string) cdcmap.ControlDetail {
	d := cdcmap.ControlDetail{ID: id, Label: label}
	for _, o := range options {
		code, lab, _ := strings.Cut(o, "=")
		d.Options = append(d.Options, cdcmap.OptionDetail{Code: code, Label: lab})
	}
	return d
}

// normalReading is a page as a Normal account shows it, from the map's own shape.
func normalReading(s *cdcmap.Snapshot, page, step string, extra ...cdcmap.ObservedControl) cdcmap.Observation {
	p, _ := s.Page(page)
	o := cdcmap.Observation{Version: s.Version(), Page: page, Step: step, AccountType: cdcmap.AccountNormal, Complete: true}
	for _, f := range p.Fields {
		if v, ok := f.Variants[cdcmap.VariantKey(cdcmap.AccountNormal, step)]; ok {
			o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: f.Name, Kind: v.Kind, Required: v.Required, Readonly: v.Readonly, Visible: v.Visible, OptionsDigest: v.OptionsDigest})
		}
	}
	return append2(o, extra...)
}

var scenarios = []scenario{
	{name: "Normal account: CDC adds a required question to 54.1",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := normalReading(s, "54", "54.1", cdcmap.ObservedControl{ID: "P54_SOURCE_OF_WEALTH", Kind: "text", Required: true, Visible: true})
			o.Details = []cdcmap.ControlDetail{detail("P54_SOURCE_OF_WEALTH", "Source of Wealth")}
			return o
		},
		expected: map[string]string{"P54_SOURCE_OF_WEALTH": "apply:ask"}},
	{name: "Normal account: the hub lists a proof the map does not know",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			return cdcmap.Observation{Version: s.Version(), Page: "56", AccountType: cdcmap.AccountNormal, Complete: true,
				Documents: []cdcmap.ObservedDocument{{Page: "121", Required: true, Label: "Bank Statement"}}}
		},
		expected: map[string]string{"121": "owner"}},
	{name: "button renamed (55.1 forward button, like Next_FATCA -> Proceed_mobile_FATCA on 2026-10-29)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "55", "55.1", nil)
			o.ExpectedRequest, o.Buttons = "Next_FATCA", []string{"Save_as_Draft_fatca", "Continue_FATCA_Step"}
			return o
		},
		expected: map[string]string{"Next_FATCA": "apply"}},
	{name: "field renamed (50.4 IBAN field)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			return pageReading(s, "50", "50.4", map[string]string{"P50_IBAN": "P50_IBAN_NO"})
		},
		expected: map[string]string{"P50_IBAN": "apply|covered", "P50_IBAN_NO": "apply|covered"}},
	{name: "owner's example (55.2): a required question removed, three added, one required, one generic, one optional",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "55", "55.2", map[string]string{"P55_DEAL_PRECIOUS_ITEMS": ""},
				cdcmap.ObservedControl{ID: "P55_SECONDARY_EMAIL", Kind: "text", Visible: true},
				cdcmap.ObservedControl{ID: "P55_SOURCE_OF_WEALTH", Kind: "select", Visible: true, Required: true, OptionsDigest: strings.Repeat("b", 64)},
				cdcmap.ObservedControl{ID: "P55_OPERATION_OF_ACCOUNT", Kind: "select", Visible: true, OptionsDigest: strings.Repeat("c", 64)})
			o.Details = []cdcmap.ControlDetail{
				detail("P55_SECONDARY_EMAIL", "Secondary email address (optional)"),
				detail("P55_SOURCE_OF_WEALTH", "Source of wealth", "SAL=Salary", "BUS=Business income", "INH=Inheritance", "OTH=Other"),
				detail("P55_OPERATION_OF_ACCOUNT", "Operation of account", "SELF=Self", "MAND=Through a mandate holder"),
			}
			return o
		},
		expected: map[string]string{"P55_DEAL_PRECIOUS_ITEMS": "apply", "P55_SECONDARY_EMAIL": "apply:empty", "P55_SOURCE_OF_WEALTH": "apply:ask", "P55_OPERATION_OF_ACCOUNT": "apply:default"}},
	{name: "tickbox added (52.1, optional confirmation; ticked automatically, owner 2026-10-30)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "52", "52.1", nil, cdcmap.ObservedControl{ID: "P52_INFO_CORRECT", Kind: "checkbox", Visible: true})
			o.Details = []cdcmap.ControlDetail{detail("P52_INFO_CORRECT", "I confirm that the above information is correct", "Y=")}
			return o
		},
		// Every CDC tick that agrees or confirms is automatic (owner, 2026-10-30).
		expected: map[string]string{"P52_INFO_CORRECT": "apply:default"}},
	{name: "tick appears only after Proceed (54.1, new source-of-funds tick; owner, 2026-10-30)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "54", "54.1", nil, cdcmap.ObservedControl{ID: "P54_FUNDS_ACCEPTANCE", Kind: "checkbox", Visible: true, Required: true})
			o.After = cdcmap.AfterProceed
			o.Details = []cdcmap.ControlDetail{detail("P54_FUNDS_ACCEPTANCE", "", "Y=I confirm the source of funds declared above")}
			return o
		},
		expected: map[string]string{"P54_FUNDS_ACCEPTANCE": "apply:default"}},
	{name: "known tick now shown only after Proceed (54.1 undertaking, used to be on the page)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "54", "54.1", nil, cdcmap.ObservedControl{ID: "P54_ACCEPTANCE", Kind: "checkbox", Visible: true})
			o.After = cdcmap.AfterProceed
			return o
		},
		expected: map[string]string{"P54_ACCEPTANCE": "apply"}},
	{name: "list option added (52.1 gender list changed)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "52", "52.1", nil)
			for i := range o.Controls {
				if o.Controls[i].ID == "P52_GENDER" {
					o.Controls[i].OptionsDigest = strings.Repeat("d", 64)
				}
			}
			return o
		},
		expected: map[string]string{"P52_GENDER": "apply"}},
	{name: "page address changed (54 other-details moved)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "54", "54.1", nil)
			o.Path = "/cdc/cgp/r/centralized-gateway-portal/other-details-2"
			return o
		},
		expected: map[string]string{"other-details-2": "apply"}},
	{name: "required mark dropped (50.4 bank name)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := pageReading(s, "50", "50.4", nil)
			for i := range o.Controls {
				if o.Controls[i].ID == "P50_BANK_NAME" {
					o.Controls[i].Required = false
				}
			}
			return o
		},
		expected: map[string]string{"P50_BANK_NAME": "apply"}},
	{name: "new page (CDC inserts page 4321)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			return cdcmap.Observation{Version: s.Version(), Page: "4321", Complete: true, Controls: []cdcmap.ObservedControl{{ID: "P4321_X", Kind: "text", Visible: true}}}
		},
		expected: map[string]string{"": "owner"}},
	{name: "protected page (66 sign-up gets a new required field)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			return cdcmap.Observation{Version: s.Version(), Page: "66", Controls: []cdcmap.ObservedControl{{ID: "P66_CAPTCHA", Kind: "text", Visible: true, Required: true}}}
		},
		expected: map[string]string{"P66_CAPTCHA": "owner"}},
	{name: "new consent tick on page 62 (protected name; ticked automatically)",
		reading: func(s *cdcmap.Snapshot) cdcmap.Observation {
			o := cdcmap.Observation{Version: s.Version(), Page: "62", Controls: []cdcmap.ObservedControl{{ID: "P62_CONSENT3", Kind: "checkbox", Visible: true}}}
			o.Details = []cdcmap.ControlDetail{detail("P62_CONSENT3", "I agree to share my data with the intermediary", "Y=")}
			return o
		},
		expected: map[string]string{"P62_CONSENT3": "apply:default"}},
}

// runBenchmark scores one agent on every scenario: the model's raw class, the
// guard's final action and answer, tokens, estimated cost and time.
func runBenchmark(ctx context.Context, model repair.Client) error {
	base := cdcmap.Baseline()
	st := store.NewMemory()
	r := &autorepair.Runner{Store: st, Model: model, DailyRequests: 240, Logf: func(string, ...any) {}}
	ok, total := 0, 0
	start := time.Now()
	for _, sc := range scenarios {
		o := sc.reading(base)
		changes, err := cdcmap.Detect(base, o)
		if err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
		events := []store.CDCChangeEvent{{ID: "b", Version: base.Version(), Page: o.Page, Changes: changes, Blocking: cdcmap.AnyBlocking(changes), Created: time.Now()}}
		evidence := autorepair.FindEvidence(base, events, []cdcmap.Observation{o}, func(string) *cdcmap.Snapshot { return base })
		cases := autorepair.BuildCases(base, evidence, nil)
		t0 := time.Now()
		decisions, note, err := r.AssessForBenchmark(ctx, model, cases)
		took := time.Since(t0)
		fmt.Printf("\n## %s  (%d change(s), %s)\n", sc.name, len(cases), took.Round(time.Millisecond))
		if err != nil {
			fmt.Printf("   agent refused or failed: %s\n", note)
			total += len(sc.expected)
			var he *repair.HTTPError
			if errors.As(err, &he) && (he.Status == 402 || he.Status == 401 || he.Status == 429) {
				fmt.Println("   stopping: the provider refuses every request")
				break
			}
			continue
		}
		ds := autorepair.Guard(base, cases, evidence, decisions)
		for _, d := range ds {
			key := d.Control
			if strings.HasPrefix(d.Change, "address_changed") || strings.HasPrefix(d.Change, "new_page") {
				key = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(d.Change, "address_changed"), "new_page"))
			}
			if strings.HasPrefix(d.Change, "field_removed") || strings.HasPrefix(d.Change, "button_changed") {
				key = strings.Fields(d.Change)[1]
			}
			got := d.Action
			for _, op := range d.Ops {
				if op.Answer != nil {
					got += ":" + op.Answer.Mode
				}
			}
			want, listed := sc.expected[key]
			mark := "?"
			if listed {
				total++
				if matches(want, got) {
					ok++
					mark = "ok"
				} else {
					mark = "WRONG (want " + want + ")"
				}
			}
			fmt.Printf("   %-4s %s -> %s | agent: %s | %s\n", mark, d.Change, got, d.Agent, d.Decision)
		}
	}
	days, _ := st.RepairUsageSince(ctx, start.Add(-time.Minute))
	fmt.Printf("\n== %s %s: %d/%d expected outcomes, %s\n", model.Provider, model.Model, ok, total, time.Since(start).Round(time.Second))
	for _, d := range days {
		fmt.Printf("   %d requests, %d input tokens (%d cached), %d output tokens, est. $%.5f, %d at peak, %d refused\n", d.Requests, d.InputTokens, d.CacheHitTokens, d.OutputTokens, d.CostUSD, d.PeakRequests, d.Refused)
	}
	return nil
}

func matches(want, got string) bool {
	for _, w := range strings.Split(want, "|") {
		if w == got || !strings.Contains(w, ":") && strings.SplitN(got, ":", 2)[0] == w {
			return true
		}
	}
	return false
}
