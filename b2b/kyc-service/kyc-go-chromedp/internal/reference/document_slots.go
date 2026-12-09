package reference

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// DocumentSlot is one document a person of an account type may give, with the
// rule that makes it required (owner, 2026-11-30, Phase A3: one rule source for
// Predict, Evaluate, the forms model, the hosted page and Elements). It is read
// from page 56's documents in the CDC map (cdcmap.DocumentRule), never kept here.
//
// Required: Always, or when any group of RequiredWhen holds (every condition in
// the group). Optional: shown as optional when not required. A slot that is
// neither is not shown. The clients evaluate the same JSON over the answers being
// typed, so the list changes with no reload; the server decides with the saved ones.
type DocumentSlot struct {
	Kind          string                `json:"kind"`
	Page          string                `json:"page"`
	Label         string                `json:"label"`
	RequiredLabel string                `json:"required_label,omitempty"`
	Always        bool                  `json:"always,omitempty"`
	RequiredWhen  [][]cdcmap.AnswerCond `json:"required_when,omitempty"`
	Optional      bool                  `json:"optional,omitempty"`
}

// DocumentRules are the document slots of an account type ("NOR" Normal, anything
// else Sahulat), in CDC's page order, from the baseline map.
func DocumentRules(accountType string) []DocumentSlot {
	p, ok := cdcmap.Baseline().Page("56")
	if !ok {
		return nil
	}
	return documentRulesFrom(p.Documents, accountType)
}

// DocumentRulesOf: the same slots from a given page 56 (the weekly draft probe compares
// CDC with the map it is handed, steps/draft_probe_drift.go).
func DocumentRulesOf(p56 cdcmap.Page, accountType string) []DocumentSlot {
	return documentRulesFrom(p56.Documents, accountType)
}

func documentRulesFrom(docs map[string]cdcmap.DocumentRule, accountType string) []DocumentSlot {
	normal := strings.EqualFold(strings.TrimSpace(accountType), "NOR")
	account := "ASN"
	if normal {
		account = cdcmap.AccountNormal
	}
	var out []DocumentSlot
	for page, r := range docs {
		word := r.ForAccount(account)
		if r.Ask == cdcmap.DocumentRequired {
			word = cdcmap.DocumentRequired
		}
		s := DocumentSlot{Kind: r.Kind, Page: page, Label: r.Label}
		switch word {
		case cdcmap.DocumentRequired:
			if len(r.RequiredWhen) == 0 {
				s.Always = true
			} else {
				s.RequiredWhen = r.RequiredWhen
			}
		case cdcmap.DocumentOptional:
			s.Optional = true
			if normal && len(r.NormalRequiredWhen) > 0 {
				s.RequiredWhen, s.RequiredLabel = r.NormalRequiredWhen, r.RequiredLabel
			}
		default:
			continue // absent on this type, or no rule yet
		}
		if s.Kind == "" {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, k int) bool {
		a, _ := strconv.Atoi(out[i].Page)
		b, _ := strconv.Atoi(out[k].Page)
		return a < b
	})
	return out
}

// RequiredFor: the slot is required with these answers (DocumentAnswers keys).
func (s DocumentSlot) RequiredFor(answers map[string]string) bool {
	if s.Always {
		return true
	}
	for _, group := range s.RequiredWhen {
		if groupHolds(group, answers) {
			return true
		}
	}
	return false
}

// Shown: required, or offered as optional.
func (s DocumentSlot) Shown(answers map[string]string) bool {
	return s.Optional || s.RequiredFor(answers)
}

// LabelFor is the name the person sees: the named document's when it is required.
func (s DocumentSlot) LabelFor(answers map[string]string) string {
	if s.RequiredLabel != "" && s.RequiredFor(answers) {
		return s.RequiredLabel
	}
	if s.Label != "" {
		return s.Label
	}
	return s.Kind
}

func groupHolds(group []cdcmap.AnswerCond, answers map[string]string) bool {
	for _, c := range group {
		v := strings.TrimSpace(answers[c.Key])
		if c.In != nil && !docContains(c.In, v) {
			return false
		}
		if c.NotIn != nil && docContains(c.NotIn, v) {
			return false
		}
	}
	return true
}

func docContains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// RequiredDocumentKinds: the kinds required with these answers, sorted.
func RequiredDocumentKinds(accountType string, answers map[string]string) []string {
	var out []string
	for _, s := range DocumentRules(accountType) {
		if s.RequiredFor(answers) {
			out = append(out, s.Kind)
		}
	}
	sort.Strings(out)
	return out
}

// DocumentLabel is a kind's name on pyPSX's pages ("" when the map has none).
func DocumentLabel(kind string) string {
	p, ok := cdcmap.Baseline().Page("56")
	if !ok {
		return ""
	}
	for _, r := range p.Documents {
		if r.Kind == kind {
			return r.Label
		}
	}
	return ""
}

// DocumentConditionKeys are the answer keys the document rules read, so a page
// sends or watches only those.
func DocumentConditionKeys() []string {
	seen := map[string]bool{}
	p, _ := cdcmap.Baseline().Page("56")
	for _, r := range p.Documents {
		for _, groups := range [][][]cdcmap.AnswerCond{r.RequiredWhen, r.NormalRequiredWhen} {
			for _, g := range groups {
				for _, c := range g {
					seen[c.Key] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// DocumentAnswers flattens a draft's saved sections into the rules' keys:
// section.group.key for the form ({"answers":{...}} saves), and
// mobile_owner.belongs_to from the identity details. Values as text: true or
// false for yes-no, "" for no answer.
func DocumentAnswers(draft map[string]json.RawMessage) map[string]string {
	out := map[string]string{}
	for section, raw := range draft {
		var groups map[string]json.RawMessage
		if json.Unmarshal(raw, &groups) != nil {
			continue
		}
		if section == "identity_details" {
			var flat map[string]any
			_ = json.Unmarshal(raw, &flat)
			out["mobile_owner.belongs_to"] = answerText(flat["belongs_to"])
			continue
		}
		for group, g := range groups {
			var fields map[string]any
			if json.Unmarshal(g, &fields) != nil {
				continue
			}
			for k, v := range fields {
				out[section+"."+group+"."+k] = answerText(v)
			}
		}
	}
	return out
}

func answerText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
