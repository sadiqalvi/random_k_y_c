package api

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// documentLabel is the name the person sees for a document kind: page 56's label
// in the CDC map (reference.DocumentLabel), else the kind.
func documentLabel(kind string) string {
	if l := reference.DocumentLabel(kind); l != "" {
		return l
	}
	return kind
}

// requiredDocuments is the list of documents this application needs, from its
// saved answers (owner, 2026-10-28: "the list of documents I need depending on
// the form I filled"). CDC's own list wins once it has been read (documents
// list): it can ask for something the answers do not predict.
func (s *Server) requiredDocuments(ctx context.Context, tenant, id, accountType string, draft store.Draft, docs []store.DraftDocument) []map[string]any {
	var out []map[string]any
	for _, row := range s.documentSlots(ctx, tenant, id, accountType, draft, docs) {
		if row["required"] == true {
			out = append(out, row)
		}
	}
	if out == nil {
		out = []map[string]any{}
	}
	// By kind, as Predict listed them, until CDC's hub gives its own order.
	if _, hubRead := s.hubDocuments(ctx, tenant, id); !hubRead {
		sort.SliceStable(out, func(i, k int) bool { return out[i]["kind"].(string) < out[k]["kind"].(string) })
	}
	return out
}

// documentSlots is every document this application may give, required and
// optional (owner, 2026-11-30, Phase A3 and Q5): the forms model's
// document_slots, drawn the same by the hosted page and Elements. Each row has the
// rule as data (always, required_when, optional, required_label), so a page
// decides again while the person types (document_answers are the saved answers the
// rules read); "required" is the server's word with the saved answers.
//
// The rules are page 56's in the CDC map (reference.DocumentRules). Once CDC's
// hub has been read, its list wins: its required rows are required, its other rows
// optional, and a kind it lists that the rules do not know is added with CDC's label.
func (s *Server) documentSlots(ctx context.Context, tenant, id, accountType string, draft store.Draft, docs []store.DraftDocument) []map[string]any {
	answers := reference.DocumentAnswers(draft.Sections)
	rules := reference.DocumentRules(policy.Of(accountType))
	hub, hubRead := s.hubDocuments(ctx, tenant, id)
	saved := map[string]string{}
	for _, d := range docs {
		saved[d.Kind] = d.Filename
	}
	templates := s.formTemplates(ctx)
	row := func(slot reference.DocumentSlot, required bool, label string) map[string]any {
		k := slot.Kind
		// What CDC takes for it, so the file is checked when it is chosen (H50, 2026-11-22).
		r := map[string]any{"kind": k, "label": label, "required": required, "optional": slot.Optional, "always": slot.Always,
			"uploaded": saved[k] != "", "filename": saved[k], "accept": cgp.DocumentAccept(k), "max_bytes": cgp.DocumentMaxBytes(k)}
		if slot.Label != "" {
			r["optional_label"] = slot.Label
		}
		if slot.RequiredLabel != "" {
			r["required_label"] = slot.RequiredLabel
		}
		if len(slot.RequiredWhen) > 0 {
			r["required_when"] = slot.RequiredWhen
		}
		// A blank form to fill in and upload, where CDC has one (owner, 2026-11-07).
		if u := templates[k]; u != "" {
			r["template_url"] = u
		}
		return r
	}
	var out []map[string]any
	if hubRead {
		seen := map[string]bool{}
		for _, slot := range rules {
			h, listed := hub[slot.Kind]
			if !listed && !slot.Optional {
				continue // CDC does not ask for it
			}
			seen[slot.Kind] = true
			// CDC decided: no rule is evaluated again on the page.
			slot.Always, slot.RequiredWhen, slot.Optional = listed && h.Required, nil, !(listed && h.Required)
			label := slot.LabelFor(answers)
			if listed && h.Label != "" {
				label = h.Label
			}
			out = append(out, row(slot, slot.Always, label))
		}
		extra := []string{}
		for kind := range hub {
			if !seen[kind] {
				extra = append(extra, kind)
			}
		}
		sort.Strings(extra)
		for _, kind := range extra {
			h := hub[kind]
			label := h.Label
			if label == "" {
				label = documentLabel(kind)
			}
			out = append(out, row(reference.DocumentSlot{Kind: kind, Always: h.Required, Optional: !h.Required}, h.Required, label))
		}
		return out
	}
	for _, slot := range rules {
		required := slot.RequiredFor(answers)
		if !required && !slot.Optional && len(slot.RequiredWhen) == 0 {
			continue
		}
		out = append(out, row(slot, required, slot.LabelFor(answers)))
	}
	return out
}

// hubDocuments is CDC's own document list, from the newest completed documents
// list job: kind to row. false when none has been read.
func (s *Server) hubDocuments(ctx context.Context, tenant, id string) (map[string]cgp.DocumentRow, bool) {
	jobs, err := s.st.ListJobs(ctx, tenant, id)
	if err != nil {
		return nil, false
	}
	store.NewestJobs(jobs)
	for _, j := range jobs {
		var r struct {
			SubStep   string            `json:"sub_step"`
			Documents []cgp.DocumentRow `json:"documents"`
		}
		if j.Step != "documents" || j.Status != store.JobCompleted || json.Unmarshal([]byte(j.Result), &r) != nil || r.SubStep != "list" || len(r.Documents) == 0 {
			continue
		}
		out := map[string]cgp.DocumentRow{}
		for _, row := range r.Documents {
			if row.Kind != "" {
				out[row.Kind] = row
			}
		}
		return out, true
	}
	return nil, false
}

// documentAnswers are the saved answers the document rules read (the forms
// model's document_answers): the pages lay the typed answers over them.
func documentAnswers(draft store.Draft) map[string]string {
	all := reference.DocumentAnswers(draft.Sections)
	out := map[string]string{}
	for _, k := range reference.DocumentConditionKeys() {
		out[k] = all[k]
	}
	return out
}
