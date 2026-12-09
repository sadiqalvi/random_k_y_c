package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Remark is one remark on a submitted application: CDC's correction note on a
// section, or the remarks on the broker request (page 62).
type Remark struct {
	Source  string `json:"source"` // "cdc" or "broker_request"
	Section string `json:"section,omitempty"`
	Field   string `json:"field,omitempty"`
	Note    string `json:"note"`
	// History: a correction CDC asked for earlier, kept for reading, that CDC no
	// longer asks (its status moved past TBR). Owner D9, 2026-11-29.
	History bool `json:"history,omitempty"`
}

// correctionsOpen: CDC asks for corrections now. Its status says TBR, or it gave
// correction notes and no status after them.
func correctionsOpen(a store.Application) bool {
	if strings.Contains(strings.ToLower(a.CDCStatus), "tbr") {
		return true
	}
	return a.CDCStatus == "" && hasDiscrepancies(a)
}

func hasDiscrepancies(a store.Application) bool {
	d := strings.TrimSpace(string(a.Discrepancies))
	return len(d) > 2 && d != "null" && d != "[]" && d != "{}"
}

// remarksOf lists every remark in one place (owner, 2026-10-30: "show the
// current status of the submission and all remarks, in case there is an issue
// with the application"): CDC's remarks on the application (its home row),
// CDC's correction notes by section (never CDC's resolve link, see
// publicDiscrepancies), then the broker request's remarks.
// mask hides digits and emails, for views that must not carry them.
func remarksOf(a store.Application, mask bool) []Remark {
	var out []Remark
	clean := func(s string) string {
		s = strings.TrimSpace(s)
		if mask {
			// MaskText hides numbers and emails; a lone digit (a CNIC's check
			// digit) is hidden too.
			s = strings.Map(func(r rune) rune {
				if r >= '0' && r <= '9' {
					return '#'
				}
				return r
			}, cdcmap.MaskText(s))
		}
		return s
	}
	if note := clean(a.CDCRemarks); note != "" {
		out = append(out, Remark{Source: "cdc", Section: "Application", Note: note})
	}
	var disc []map[string]any
	if len(a.Discrepancies) > 0 && json.Unmarshal(a.Discrepancies, &disc) == nil {
		for _, d := range disc {
			str := func(k string) string { v, _ := d[k].(string); return v }
			r := Remark{Source: "cdc", Section: clean(str("section")), Field: clean(str("field_name")), Note: clean(str("note")), History: !correctionsOpen(a)}
			if r.Note == "" && r.Section == "" && r.Field == "" {
				continue
			}
			out = append(out, r)
		}
	}
	if note := clean(a.BrokerRequestRemarks); note != "" {
		out = append(out, Remark{Source: "broker_request", Section: "Broker request", Note: note})
	}
	return out
}

// correctionsOpenNow: Evaluate's submit_corrections action is enabled, the one place
// kyc.correct(), the hosted page and the partner's page read it from (D11).
func (s *Server) correctionsOpenNow(ctx context.Context, a store.Application) bool {
	for _, act := range s.evaluateNow(ctx, a).Actions {
		if act.Key == "submit_corrections" {
			return act.Enabled
		}
	}
	return false
}

func refuseCorrections(w http.ResponseWriter) {
	refuse(w, 409, "PYPSX-2425", kycstate.CorrectionsProtected, "Sending CDC's corrections from here is not open yet. Your application and CDC's remarks are kept.")
}
