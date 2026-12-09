package journey

import (
	"sort"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// AgentQuestions are the personal questions on pages the repair agent mapped
// (cdcmap.Page.Agent, Answer "ask"), one snapshot per page with source
// "agent:<page>". Owner, 2026-11-08: a generic question is answered by pyPSX;
// "if it is a personal question, like mother name, or brother name etc. than we
// simply bring that question to the front end. via the api." They are asked
// with the other questions (GET .../journey, the hosted page's "Other
// questions"); the answer is saved as observed:agent:<page> and sent by the
// worker when CDC shows the page (cgp.addMapKnowledge).
func AgentQuestions(m *cdcmap.Snapshot) []Snapshot {
	if m == nil {
		return nil
	}
	var out []Snapshot
	for _, id := range m.PageIDs() {
		p, _ := m.Page(id)
		if p.Agent == nil {
			continue
		}
		names := make([]string, 0, len(p.Fields))
		for key := range p.Fields {
			names = append(names, key)
		}
		sort.Strings(names)
		var items []Requirement
		for _, key := range names {
			f := p.Fields[key]
			a := f.Answer
			if a == nil || a.Mode != cdcmap.AnswerAsk {
				continue
			}
			kind := a.Kind
			if kind == "" {
				kind = "text"
			}
			item := Requirement{ID: f.Name, Label: a.Label, Kind: kind, Required: true, NeedsInput: true, MappingKnown: true, Reason: "CDC asks this on a page added on " + p.Agent.Since}
			if item.Label == "" {
				item.Label = f.Name
			}
			for _, c := range a.Choices {
				item.Options = append(item.Options, cgp.PageSchemaOption{Code: c.Code, Label: c.Label})
			}
			items = append(items, item)
		}
		if len(items) > 0 {
			out = append(out, snapshot("agent:"+id, items))
		}
	}
	return out
}
