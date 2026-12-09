package kycstate

import (
	"encoding/json"
	"regexp"
	"testing"
)

// internalRef is what never reaches a person (partner report #9, owner 2026-11-30):
// an issue number, the errata, a CDC page number or a CDC item id.
var internalRef = regexp.MustCompile(`#\d+|ERRATA|(?i:\bpage \d+)|\bP\d+_`)

// shownKeys are the JSON keys whose strings a page shows to people.
var shownKeys = map[string]bool{"reason": true, "message": true, "detail": true, "label": true, "note": true, "text": true, "hint": true,
	"status_message": true, "instructions": true, "required_label": true, "optional_label": true, "title": true, "heading": true,
	"paragraphs": true, "checkbox_label": true, "confirm": true, "words": true}

// PlainWordsLeaks lists every shown string in v that names an internal reference.
func plainWordsLeaks(v any) []string {
	raw, _ := json.Marshal(v)
	var doc any
	_ = json.Unmarshal(raw, &doc)
	var out []string
	var walk func(x any, shown bool, path string)
	walk = func(x any, shown bool, path string) {
		switch t := x.(type) {
		case map[string]any:
			for k, v := range t {
				walk(v, shown || shownKeys[k], path+"."+k)
			}
		case []any:
			for _, v := range t {
				walk(v, shown, path+"[]")
			}
		case string:
			if shown && internalRef.MatchString(t) {
				out = append(out, path+": "+t)
			}
		}
	}
	walk(doc, false, "")
	return out
}

// Every journey Evaluate gives, over the stages, both types and the signals, says
// nothing a person cannot read.
func TestUserFacingWordsArePlain(t *testing.T) {
	statuses := []string{ProfileUnknown, ProfileNone, ProfileDraft, ProfileSubmitted, ProfileTBR, ProfileApproved, ProfileOpened, ProfileRejected}
	gates := []GateStatus{GateUnknown, GateNotStarted, GateInProgress, GatePending, GateVerified, GateFailed}
	n := 0
	for _, acct := range []string{Sahulat, Normal} {
		for _, req := range []string{"", Sahulat, Normal} {
			for _, ps := range statuses {
				for _, g := range gates {
					for _, auth := range []bool{false, true} {
						for _, sig := range []Signals{{}, {EmailProved: true, CheckingCDC: true}, {EmailProved: true, Path: "existing", CDCAccountExists: true}, {SubmissionFailed: true}, {WaitingForCDCUpdate: true}} {
							truth := CDCTruth{AuthReady: auth, ProfileStatus: ps, AccountType: acct, Page50: Page50{Step1: g, Email: g, Mobile: g, IBAN: g, Liveness: g},
								Submission: Submission{Remarks: []Remark{{Section: "Documents", Field: "CNIC Back", Note: "blurry"}}}}
							j := Evaluate(Input{RequestedType: req, Truth: truth, Signals: sig})
							if leaks := plainWordsLeaks(j); len(leaks) > 0 {
								t.Fatalf("%s/%s %s gate=%s auth=%v %+v: %v", acct, req, ps, g, auth, sig, leaks)
							}
							n++
						}
					}
				}
			}
		}
	}
	t.Logf("%d journeys read", n)
	// The check itself finds what it is for.
	if len(plainWordsLeaks(map[string]any{"reason": "waits for #312 (ERRATA E17) on page 113"})) != 1 || len(plainWordsLeaks(map[string]any{"contract": "113/Save", "item": "P50_X"})) != 0 {
		t.Fatal("plainWordsLeaks does not tell shown words from ids")
	}
}
