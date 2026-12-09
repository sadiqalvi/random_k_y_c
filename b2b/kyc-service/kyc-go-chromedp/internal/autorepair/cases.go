// Package autorepair runs AUTONOMOUS_REPAIR_PLAN phases 4-7: it turns open CDC
// change events into agent-assessed map patches, proves them, releases them to
// every job at once, watches the first live runs and rolls back on failure.
//
// What leaves the process for a model is identifiers and booleans only
// (repair.CDCCase). Model answers are proposals: Guard decides what is applied,
// and it can only make a decision stricter. Protected CDC behaviour, the Sahulat
// form's questions and new pages are never changed here; they are held for the
// owner with a pull request (plan 3.5, 3.8, 3.10; SAHULAT_FORM.md; CDC_PROTECTED.md).
package autorepair

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Evidence ties one detected change to the CDC reading that showed it.
type Evidence struct {
	Event  store.CDCChangeEvent
	Change cdcmap.Change
	// Reading is CDC's structure, re-targeted to the base version.
	Reading cdcmap.Observation
	Found   bool
}

// retarget points a stored reading at another map version. Readings hold no
// version-specific data except the expected request, which is translated from
// the reading's map to the target by action key.
func retarget(o cdcmap.Observation, from, to *cdcmap.Snapshot) cdcmap.Observation {
	o.Version = to.Version()
	if o.ExpectedRequest == "" || from == nil {
		return o
	}
	before, ok := from.Page(o.Page)
	after, ok2 := to.Page(o.Page)
	if !ok || !ok2 {
		return o
	}
	for key, a := range before.Actions {
		if a.Request == o.ExpectedRequest || contains(a.Alternatives, o.ExpectedRequest) {
			if b, ok := after.Actions[key]; ok {
				o.ExpectedRequest = b.Request
			}
		}
	}
	return o
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// FindEvidence returns, for each change of the events, the newest reading of the
// page that reproduces it against base. A change no reading reproduces stays
// without evidence and cannot be fixed automatically.
func FindEvidence(base *cdcmap.Snapshot, events []store.CDCChangeEvent, readings []cdcmap.Observation, mapFor func(string) *cdcmap.Snapshot) []Evidence {
	var out []Evidence
	for _, e := range events {
		for _, c := range e.Changes {
			ev := Evidence{Event: e, Change: c}
			if c.Kind == "flag_changed" {
				// Its evidence is the ledger's walk-to-walk comparison of one test
				// identity (store.RecordCDCWalkFlags), not a page reading.
				ev.Reading, ev.Found = cdcmap.Observation{Version: base.Version(), Page: e.Page}, true
				out = append(out, ev)
				continue
			}
			for _, r := range readings {
				o := retarget(r, mapFor(r.Version), base)
				got, err := cdcmap.Detect(base, o)
				if err != nil {
					continue
				}
				for _, g := range got {
					if g == c {
						ev.Reading, ev.Found = o, true
						break
					}
				}
				if ev.Found {
					break
				}
			}
			out = append(out, ev)
		}
	}
	return out
}

func shapeOfVariant(v cdcmap.Control) *repair.CDCShape {
	return &repair.CDCShape{Kind: v.Kind, Required: v.Required, Readonly: v.Readonly, Visible: v.Visible, HasOptions: v.OptionsDigest != ""}
}
func shapeOfObserved(c cdcmap.ObservedControl) *repair.CDCShape {
	return &repair.CDCShape{Kind: c.Kind, Required: c.Required, Readonly: c.Readonly, Visible: c.Visible, HasOptions: c.OptionsDigest != ""}
}

// knownNames maps every CDC name on the page to its logical key.
func knownNames(p cdcmap.Page) map[string]string {
	out := map[string]string{}
	for key, f := range p.Fields {
		out[f.Name] = key
	}
	return out
}

func knownButtons(s *cdcmap.Snapshot) map[string]bool {
	out := map[string]bool{}
	for _, id := range s.PageIDs() {
		p, _ := s.Page(id)
		for _, a := range p.Actions {
			out[a.Request] = true
			for _, alt := range a.Alternatives {
				out[alt] = true
			}
		}
	}
	return out
}

// BuildCases turns evidence into model cases. Only identifiers and booleans.
func BuildCases(base *cdcmap.Snapshot, evidence []Evidence, rejected []string) []repair.CDCCase {
	var out []repair.CDCCase
	buttons := knownButtons(base)
	for i, ev := range evidence {
		page, _ := base.Page(ev.Event.Page)
		// A Normal account's reading is compared with, and fixed on, its own
		// shape: every op below that takes the step writes the Normal key.
		step := cdcmap.VariantKey(ev.Change.Account, ev.Reading.Step)
		c := repair.CDCCase{ID: fmt.Sprintf("c%d", i+1), Page: ev.Event.Page, Step: step, AccountType: ev.Change.Account, Change: ev.Change.Kind, Control: ev.Change.Control, FormPage: cdcmap.FormPages[ev.Event.Page], Protected: protected(page, ev.Change), Rejected: rejected}
		// Where docs/CDC_FORM_LIST.md puts the control (identifiers only).
		where := ev.Event.Page
		if ev.Reading.Step != "" {
			where = ev.Reading.Step
		}
		if it, ok := cdcmap.FormPlace(where, ev.Change.Control); ok {
			c.Place = &repair.CDCPlace{Step: it.Step, Position: it.Position, Type: it.Type, Role: it.PyPSX}
		}
		// CDC's own wording for a control the map does not know (masked).
		for _, d := range ev.Reading.Details {
			if d.ID == ev.Change.Control {
				c.Label = d.Label
				for _, o := range d.Options {
					if len(c.Options) < 300 {
						c.Options = append(c.Options, repair.CDCOption{Code: o.Code, Label: o.Label})
					}
				}
			}
		}
		if ev.Change.Kind == "new_page" && ev.Reading.Path != "" {
			c.Address = ev.Reading.Path[strings.LastIndex(ev.Reading.Path, "/")+1:]
		}
		if strings.HasPrefix(ev.Change.Kind, "document_") {
			for _, d := range ev.Reading.Documents {
				if d.Page == ev.Change.Control {
					c.Label = d.Label
				}
			}
		}
		if f, ok := page.Fields[knownNames(page)[ev.Change.Control]]; ok {
			if v, ok := f.Variants[step]; ok {
				c.Before = shapeOfVariant(v)
			}
		}
		seen := map[string]bool{}
		names := knownNames(page)
		for _, oc := range ev.Reading.Controls {
			seen[oc.ID] = true
			if oc.ID == ev.Change.Control {
				c.After = shapeOfObserved(oc)
			}
			if _, known := names[oc.ID]; !known && oc.Visible && oc.Kind != "hidden" {
				c.Unknown = append(c.Unknown, oc.ID)
			}
			if oc.Visible && oc.Kind != "hidden" && len(c.Order) < 120 {
				c.Order = append(c.Order, oc.ID)
			}
		}
		if ev.Reading.Complete {
			for _, f := range page.Fields {
				if v, ok := f.Variants[step]; ok && v.Visible && !seen[f.Name] {
					c.Missing = append(c.Missing, f.Name)
				}
			}
		}
		if ev.Change.Kind == "button_changed" {
			for _, b := range ev.Reading.Buttons {
				if !buttons[b] {
					c.Buttons = append(c.Buttons, b)
				}
			}
		}
		sort.Strings(c.Unknown)
		sort.Strings(c.Missing)
		sort.Strings(c.Buttons)
		if len(c.Unknown) > 60 {
			c.Unknown = c.Unknown[:60]
		}
		if len(c.Missing) > 60 {
			c.Missing = c.Missing[:60]
		}
		c.Category = Category(c)
		out = append(out, c)
	}
	return out
}

func protected(p cdcmap.Page, c cdcmap.Change) bool {
	if cdcmap.ProtectedPage(p.ID) {
		return true
	}
	if c.Kind == "button_changed" {
		for key, a := range p.Actions {
			if a.Request == c.Control && cdcmap.ProtectedAction(p.ID, key, a) {
				return true
			}
		}
		return cdcmap.ProtectedName(c.Control)
	}
	if c.Kind == "flag_changed" || c.Kind == "redirect_changed" || c.Kind == "new_page" || c.Kind == "new_message" || c.Kind == "address_changed" {
		return false
	}
	return cdcmap.ProtectedName(c.Control)
}

// The model's class must be one the detector's kind allows; otherwise the case
// goes to the owner ("model and detector disagree").
var allowedClasses = map[string][]string{
	"field_added":      {"renamed", "cosmetic", "new_field", "agreement_text"},
	"field_moved":      {"rule_change", "cosmetic", "new_field", "renamed"},
	"address_changed":  {"rule_change", "cosmetic"},
	"field_removed":    {"renamed", "removed"},
	"required_changed": {"rule_change", "cosmetic"},
	"kind_changed":     {"rule_change", "cosmetic"},
	"options_changed":  {"rule_change", "cosmetic", "new_field"},
	"button_changed":   {"renamed"},
	"new_message":      {"rule_change", "agreement_text", "cosmetic"},
	"new_page":         {"new_step"},
	"document_added":   {"new_step", "rule_change", "cosmetic"},
	// A page read for the first time: its items are recorded by a person.
	"first_reading": {"new_field", "cosmetic", "new_step"},
	// CDC requires a document it did not, or stopped requiring one.
	"document_rule_changed": {"rule_change", "cosmetic", "new_step"},
	"flag_changed":     {"rule_change"},
	"redirect_changed": {"rule_change", "new_step"},
	// A tick CDC shows only after refusing Proceed (owner, 2026-10-30).
	"tick_after_proceed":       {"new_field", "agreement_text", "rule_change"},
	"known_tick_after_proceed": {"rule_change", "cosmetic", "agreement_text"},
}

func sameShape(before, after *repair.CDCShape) bool {
	if before == nil || after == nil {
		return false
	}
	kind := func(k string) string {
		k = strings.ToLower(k)
		if k == "select-one" {
			return "select"
		}
		return k
	}
	return kind(before.Kind) == kind(after.Kind) && before.Required == after.Required && before.HasOptions == after.HasOptions
}
