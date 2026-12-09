// Package journey projects observed portal requirements into a user contract.
// It never invents answers, weakens a requirement, or executes model instructions.
package journey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"strings"
	"sync"
)

type Requirement struct {
	MappingKnown bool                   `json:"mapping_known"`
	AnswerSaved  bool                   `json:"answer_saved"`
	ID           string                 `json:"id"`
	Label        string                 `json:"label"`
	Kind         string                 `json:"kind"`
	Required     bool                   `json:"required"`
	Readonly     bool                   `json:"readonly"`
	NeedsInput   bool                   `json:"needs_input"`
	Review       bool                   `json:"review_required"`
	Reason       string                 `json:"reason,omitempty"`
	Options      []cgp.PageSchemaOption `json:"options,omitempty"`
}
type Snapshot struct {
	Source  string        `json:"source"`
	Version string        `json:"version"`
	Items   []Requirement `json:"items"`
}

func snapshot(source string, items []Requirement) Snapshot {
	if items == nil {
		items = []Requirement{}
	}
	raw, _ := json.Marshal(struct {
		Source string
		Items  []Requirement
	}{source, items})
	hash := sha256.Sum256(raw)
	return Snapshot{Source: source, Version: hex.EncodeToString(hash[:]), Items: items}
}
func Fields(source string, fields []cgp.PageSchemaItem, maps ...*cdcmap.Snapshot) Snapshot {
	items := []Requirement{}
	var m *cdcmap.Snapshot
	if len(maps) > 0 {
		m = maps[0]
	}
	for _, f := range fields {
		if !f.Visible {
			continue
		}
		kind := strings.ToLower(f.Kind)
		switch {
		case strings.Contains(strings.ToUpper(f.ID), "OTP"):
			kind = "otp"
		case kind == "password":
			kind = "password"
		}
		r := Requirement{MappingKnown: knownField(f.ID) || source == "registration" || source == "password_reset", ID: f.ID, Label: f.Label, Kind: kind, Required: f.Required, Readonly: f.Readonly, NeedsInput: f.Required && strings.TrimSpace(f.Value) == "", Options: f.Options}
		if r.Label == "" {
			r.Label = "Additional information required by Asaan Connect"
		}
		supported := kind == "text" || kind == "textarea" || kind == "email" || kind == "tel" || kind == "number" || kind == "date" || kind == "select" || kind == "radio" || kind == "checkbox" || kind == "otp" || kind == "password"
		if !supported && f.Required {
			r.Review = true
			r.Reason = "unsupported_control"
		}
		if r.NeedsInput && r.Readonly {
			r.Reason = "required_locked_value_missing"
			// A locked field pyPSX knows (the reference schema) is CDC's to fill
			// from the answers pyPSX sends, so it is not a reason to stop: CDC's own
			// answer to the submit says if it is still missing (2026-10-30: a read of
			// 55.1 before any answer saw P55_TIN locked and empty, which CDC fills
			// once the tax residence is chosen, and the gate held the submit). An
			// unknown locked field still needs review.
			r.Review = !r.MappingKnown
		}
		if r.NeedsInput && (kind == "select" || kind == "radio") && len(r.Options) == 0 {
			r.Review = true
			r.Reason = "choices_unavailable"
		}
		// A question CDC added that the repair agent classified (owner,
		// 2026-10-30): "ask" is asked here and sent by the worker; "empty" and
		// "default" are never asked (the worker sends the default itself).
		if a := mapAnswer(m, f.ID); a != nil && !r.Review {
			r.MappingKnown = true
			if a.Mode != cdcmap.AnswerAsk {
				r.NeedsInput = false
			}
		}
		items = append(items, r)
	}
	items = append(items, lateTicks(source, fields, m)...)
	return snapshot(source, items)
}

// lateTicks asks the person, before CDC shows it, a tick the pinned map says
// CDC renders only after Proceed (owner, 2026-10-30: "when you press proceed
// the tick box appears ... we need to tick that box"). The page read for this
// form does not have the box yet, so the map's copy of CDC's own words is used.
// The worker ticks it on CDC only with this answer (cgp.mappedSubmit).
func lateTicks(source string, fields []cgp.PageSchemaItem, m *cdcmap.Snapshot) []Requirement {
	parts := strings.Split(source, ":")
	if m == nil || len(parts) != 3 || parts[0] != "schema" {
		return nil
	}
	page, ok := m.Page(parts[1])
	if !ok {
		return nil
	}
	step := parts[1] + "." + parts[2]
	shown := map[string]bool{}
	for _, f := range fields {
		shown[f.ID] = true
	}
	var out []Requirement
	for _, f := range page.Fields {
		a := f.Answer
		if f.AppearsAfter == "" || a == nil || a.Mode != cdcmap.AnswerAsk || a.Tick == "" || shown[f.Name] || a.Step != "" && a.Step != step {
			continue
		}
		label := a.Label
		if label == "" {
			label = "Additional confirmation required by Asaan Connect"
		}
		out = append(out, Requirement{MappingKnown: true, ID: f.Name, Label: label, Kind: "checkbox", Required: true, NeedsInput: true, Options: []cgp.PageSchemaOption{{Code: a.Tick, Label: label}}})
	}
	// Map order is random; the form's is not.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].ID < out[j-1].ID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
func Documents(rows []cgp.DocumentRow) Snapshot {
	items := []Requirement{}
	for _, d := range rows {
		r := Requirement{MappingKnown: d.Kind != "", ID: "document:" + d.PageID, Label: d.Label, Kind: "document", Required: d.Required, NeedsInput: d.Required && !d.Uploaded}
		if d.Kind == "" && d.Required && !d.Uploaded {
			r.Review = true
			r.Reason = "new_document_upload_mapping_required"
		} else {
			r.ID = "document:" + d.Kind
		}
		items = append(items, r)
	}
	if len(rows) == 0 {
		items = append(items, Requirement{ID: "documents-unavailable", Label: "Document requirements could not be confirmed. Please try again or contact support.", Kind: "notice", Review: true, Reason: "portal_structure_unavailable"})
	}
	return snapshot("documents", items)
}
func Codes(source string) Snapshot {
	return Fields(source, []cgp.PageSchemaItem{
		{ID: "email_otp", Label: "Email verification code", Kind: "otp", Visible: true, Required: true},
		{ID: "sms_otp", Label: "SMS verification code", Kind: "otp", Visible: true, Required: true},
	})
}

var fieldOnce sync.Once
var knownFields map[string]bool

func knownField(id string) bool {
	fieldOnce.Do(func() {
		knownFields = map[string]bool{}
		// These bindings are implemented by cgp.BrokerTagItems; unknown additions
		// still need mapping approval and are never answered by a model.
		for _, id := range cgp.RiskItems {
			knownFields[id] = true
		}
		for _, id := range []string{"P62_ASSET_CLASS", "P62_INTERMEDIARY_CATEGORY", "P62_INTERMEDIARY_NAME", "P62_PROFILE", "P62_ACCOUNT_TYPE", "P62_CONSENT", "P62_ACCEPTANCE", "P62_ACCEPTANCE_IPS", "P62_INTDOC", "P62_ASSET_ELEMENTID"} {
			knownFields[id] = true
		}
		if schema, e := reference.Load("ASN"); e == nil {
			for _, items := range schema.Pages {
				for key := range items {
					knownFields[key] = true
				}
			}
			for _, items := range schema.LifetimeConditional {
				for key := range items {
					knownFields[key] = true
				}
			}
		}
	})
	return knownFields[id]
}

func Login(fields []cgp.PageSchemaItem, changed bool) Snapshot {
	out := Fields("login", fields)
	if changed {
		for i := range out.Items {
			out.Items[i].Review = true
			out.Items[i].Reason = "login_form_mapping_changed"
		}
	}
	return snapshot(out.Source, out.Items)
}

// mapAnswer finds the pinned map's answer for a CDC field name ("P54_X").
func mapAnswer(m *cdcmap.Snapshot, id string) *cdcmap.Answer {
	if m == nil || !strings.HasPrefix(id, "P") {
		return nil
	}
	page := strings.SplitN(strings.TrimPrefix(id, "P"), "_", 2)[0]
	p, ok := m.Page(page)
	if !ok {
		return nil
	}
	for _, f := range p.Fields {
		if f.Name == id && f.Answer != nil {
			return f.Answer
		}
	}
	return nil
}
