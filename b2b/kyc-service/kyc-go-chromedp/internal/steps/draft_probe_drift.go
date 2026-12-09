package steps

// Drift (Phase B2, 2026-12-07; HOSTED_ROADMAP.md Step 5): what a draft made CDC ask,
// compared with the map (cdcmap, the shipped baseline the hosted page uses).
//
//   - Page 56: a document whose state (required, optional, absent) the draft moved on
//     CDC or in the map, and whose state after the draft differs between the two. A
//     difference the draft did not touch (70 is optional on 2009 and required in the
//     map, ERRATA L13) is the nightly walk's (cdcmap.documentChanges), not the probe's:
//     the probe reports only what an answer does.
//   - Pages 52 to 55: the map's condition for the trigger's own controller and choice
//     (cdcmap.Condition): each item it reveals must be drawn and shown, each it requires
//     required. An item CDC newly shows that the map does not know at all is reported
//     too. An item the map knows but whose condition is recorded under another
//     controller is not: the occupation's conditions are recorded under the industry
//     question (P54_PROFESSION_OCCUPATION_INDUSTRY), so an occupation draft is compared
//     on page 56 and for unknown items only (ERRATA §4o O7).
//   - A draft CDC refused.
//
// Structure and CDC's codes only, never a typed value (the report's rule).

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// ProbeDrift is one difference. Page is "56" or the form step ("54.4"); Item a
// document's page id or a CDC item; CDC and Map the states, "before -> after" for a
// document.
type ProbeDrift struct {
	Trigger string `json:"trigger"`
	Page    string `json:"page"`
	Item    string `json:"item"`
	Kind    string `json:"kind"`
	CDC     string `json:"cdc,omitempty"`
	Map     string `json:"map,omitempty"`
}

// Drift kinds.
const (
	DriftDocument     = "document"               // page 56 moved otherwise than the map says
	DriftDocumentNew  = "document_new"           // a page 56 row the map has no rule for
	DriftNotDrawn     = "condition_not_drawn"    // the map's condition reveals an item CDC does not draw
	DriftNotShown     = "condition_not_shown"    // ... that CDC draws hidden
	DriftNotRequired  = "condition_not_required" // the map's condition requires an item CDC does not
	DriftUnknownItem  = "item_unknown"           // CDC newly shows an item the map does not know
	DriftDraftRefused = "draft_refused"          // CDC refused the Save As Draft
)

func (d ProbeDrift) String() string {
	switch d.Kind {
	case DriftDocument, DriftDocumentNew:
		return fmt.Sprintf("%s: page 56 document %s: CDC %s, the map %s", d.Trigger, d.Item, d.CDC, d.Map)
	case DriftDraftRefused:
		return fmt.Sprintf("%s: CDC refused the Save As Draft on %s", d.Trigger, d.Page)
	}
	return fmt.Sprintf("%s: %s %s (%s): CDC %s, the map %s", d.Trigger, d.Page, d.Item, d.Kind, d.CDC, d.Map)
}

// probeAnswerItems: the CDC item behind each answer page 56's rules read
// (reference.DocumentConditionKeys; cgp/profession.go and cgp/nominee.go send them).
// TestProbeDriftReadsEveryDocumentConditionKey keeps it whole.
var probeAnswerItems = map[string]string{
	"P54_SOURCE_EARNING_INCOME":       "profession.answers.SourceOfIncome",
	"P54_OTHER_SOURCE_EARNING_INCOME": "profession.answers.OtherSource",
	"P54_FUND_PROVIDER":               "profession.answers.FundProvider",
	"P54_ZAKAT_STATUS":                "zakat.answers.Status",
	"P55_USA_PERSON":                  "fatca.answers.IsUSAPerson",
}

// probeNomineeKey: a nominee is saved. The map's rule reads the name; CDC lists 71
// and 72 on the relation alone (2009, ERRATA L12), and pyPSX's form sends both
// together, so either one filled counts. probeUnreadKeys: what the probe does not
// read (page 50's SIM owner): no draft moves it.
const probeNomineeKey = "nominee.answers.Name"

var probeUnreadKeys = map[string]bool{"mobile_owner.belongs_to": true}

// probeAnswers turns a reading into the rules' answers: CDC's code where the report
// keeps one, "filled" for a text, "" when blank.
func probeAnswers(pages map[string][]ProbeField) map[string]string {
	out := map[string]string{}
	for _, fields := range pages {
		for _, f := range fields {
			v := f.Code
			if v == "" && f.Filled {
				v = "filled"
			}
			if f.ID == "P54_NOMINEE" || f.ID == "P54_NOMINEE_NAME" {
				if v != "" {
					out[probeNomineeKey] = "filled"
				}
				continue
			}
			key, ok := probeAnswerItems[f.ID]
			if !ok {
				continue
			}
			if f.ID == "P55_USA_PERSON" {
				v = map[string]string{"Y": "true", "N": "false"}[v]
			}
			out[key] = v
		}
	}
	return out
}

// probeDrift is every difference the run's drafts showed.
func probeDrift(snap *cdcmap.Snapshot, rep *ProbeReport, triggers []ProbeTrigger) []ProbeDrift {
	if snap == nil || rep == nil {
		return nil
	}
	refused := map[string]bool{}
	for _, n := range rep.Refused {
		refused[n] = true
	}
	var out []ProbeDrift
	for _, t := range triggers {
		name := t.name()
		if refused[name] {
			out = append(out, ProbeDrift{Trigger: name, Page: t.key(), Item: t.Item, Kind: DriftDraftRefused})
			continue
		}
		after, saved := rep.Saved[name]
		fields, read := rep.After[name]
		if !saved || after == nil || !read || rep.Hub == nil {
			continue // not sent (the answer already saved), or the run stopped before its reading
		}
		out = append(out, documentDrift(snap, rep.Type, name, rep.Hub, after, probeAnswers(rep.Pages), probeAnswers(fields))...)
		out = append(out, fieldDrift(snap, name, t, rep.Pages, fields)...)
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i].String() < out[k].String() })
	return out
}

func hubStates(h *ProbeHubState) map[string]string {
	m := map[string]string{}
	for _, d := range h.Docs {
		switch {
		case d.Page == "":
		case d.Required:
			m[d.Page] = cdcmap.DocumentRequired
		case m[d.Page] == "":
			m[d.Page] = cdcmap.DocumentOptional
		}
	}
	return m
}

func mapStates(slots []reference.DocumentSlot, answers map[string]string) map[string]string {
	m := map[string]string{}
	for _, s := range slots {
		switch {
		case s.RequiredFor(answers):
			m[s.Page] = cdcmap.DocumentRequired
		case s.Shown(answers):
			m[s.Page] = cdcmap.DocumentOptional
		}
	}
	return m
}

func documentDrift(snap *cdcmap.Snapshot, accountType, name string, before, after *ProbeHubState, ansBefore, ansAfter map[string]string) []ProbeDrift {
	p56, ok := snap.Page("56")
	if !ok {
		return nil
	}
	slots := reference.DocumentRulesOf(p56, accountType)
	cB, cA := hubStates(before), hubStates(after)
	mB, mA := mapStates(slots, ansBefore), mapStates(slots, ansAfter)
	pages := map[string]bool{}
	for _, m := range []map[string]string{cB, cA, mB, mA} {
		for p := range m {
			pages[p] = true
		}
	}
	state := func(m map[string]string, p string) string {
		if s := m[p]; s != "" {
			return s
		}
		return cdcmap.DocumentAbsent
	}
	var out []ProbeDrift
	for p := range pages {
		cb, ca, mb, ma := state(cB, p), state(cA, p), state(mB, p), state(mA, p)
		if (cb == ca && mb == ma) || ca == ma {
			continue
		}
		kind := DriftDocument
		if _, known := p56.Documents[p]; !known {
			kind = DriftDocumentNew
		}
		out = append(out, ProbeDrift{Trigger: name, Page: "56", Item: p, Kind: kind, CDC: cb + " -> " + ca, Map: mb + " -> " + ma})
	}
	return out
}

// pageFields: every item read on the trigger's page, all its steps.
func pageFields(pages map[string][]ProbeField, page string) map[string]ProbeField {
	m := map[string]ProbeField{}
	for step, fields := range pages {
		if !strings.HasPrefix(step, page+".") {
			continue
		}
		for _, f := range fields {
			if old, ok := m[f.ID]; !ok || (!old.Visible && f.Visible) {
				m[f.ID] = f
			}
		}
	}
	return m
}

func fieldDrift(snap *cdcmap.Snapshot, name string, t ProbeTrigger, before, after map[string][]ProbeField) []ProbeDrift {
	p, ok := snap.Page(t.Page)
	if !ok {
		return nil
	}
	b, a := pageFields(before, t.Page), pageFields(after, t.Page)
	known := map[string]bool{}
	controller := map[string]bool{t.Item: true}
	for id, f := range p.Fields {
		known[id] = true
		for _, alias := range f.Aliases {
			known[alias] = true
			if id == t.Item {
				controller[alias] = true
			}
		}
	}
	var out []ProbeDrift
	add := func(item, kind, cdc, mapped string) {
		out = append(out, ProbeDrift{Trigger: name, Page: t.key(), Item: item, Kind: kind, CDC: cdc, Map: mapped})
	}
	for _, c := range p.Conditions {
		if !controller[c.Controller] || c.Choice != t.Code {
			continue
		}
		required := map[string]bool{}
		for _, id := range c.Required {
			required[id] = true
		}
		for _, id := range c.Reveals {
			f, drawn := a[id]
			switch {
			case !drawn:
				add(id, DriftNotDrawn, "not drawn", "shown")
			case !f.Visible:
				add(id, DriftNotShown, "hidden", "shown")
			case required[id] && !f.Required:
				add(id, DriftNotRequired, "optional", "required")
			}
		}
	}
	for id, f := range a {
		// A display item is CDC's own notice text, never a question pyPSX answers: the first
		// live run (2009, 2026-12-08) showed one per trigger (P54_NOM_LABEL,
		// P54_ZAKAT_LABEL_NON_DEDUCT, P54_ZAKAT_LABEL_NOT_APP, P55_FATCA_LABEL), which would
		// have emailed the owner every week about words.
		if !f.Visible || known[id] || f.Kind == "display" {
			continue
		}
		if old, was := b[id]; was && old.Visible {
			continue
		}
		add(id, DriftUnknownItem, "shown", "not in the map")
	}
	return out
}
