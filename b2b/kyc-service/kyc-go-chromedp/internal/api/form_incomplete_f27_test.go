package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// F27 (Gate 6c): Evaluate's can_submit and the hosted page's submit check read
// one rule (kycstate.SectionRequired). For every set of saved form groups, with
// identity verified and the documents in, can_submit is true exactly when the
// hosted page lists nothing incomplete. Before the fix, a never-saved nominee
// gave can_submit true and "Nominee: not saved yet" on the hosted submit.
func TestCanSubmitAgreesWithHostedSubmitCheck(t *testing.T) {
	var groups []formSpec
	for _, spec := range hostedForms {
		if spec.Section != "broker" { // page 62's questions: nothing asked, skipped by both
			groups = append(groups, spec)
		}
	}
	truth := kycstate.CDCTruth{AuthReady: true, ProfileStatus: kycstate.ProfileDraft, AccountType: kycstate.Sahulat,
		Page50: kycstate.Page50{Step1: kycstate.GateVerified, Email: kycstate.GateVerified, Mobile: kycstate.GateVerified, IBAN: kycstate.GateVerified, IBANFlag: "Y"}}
	var proofs []kycstate.DocumentProof
	for _, k := range []string{"cnic_front", "cnic_back", "signature"} {
		proofs = append(proofs, kycstate.DocumentProof{Kind: k, SHA256: "d", SlotStatus: "not_sent"})
	}
	for mask := 0; mask < 1<<len(groups); mask++ {
		saved := map[string]map[string]any{}
		var forms []hostedForm
		for i, spec := range groups {
			// One asked, optional question: only whether the group was saved counts.
			forms = append(forms, hostedForm{Section: spec.Section, Group: spec.Group, Page: spec.Page, Fields: []hostedField{{Key: "Q", Label: "Q"}}})
			if mask&(1<<i) != 0 {
				if saved[spec.Section] == nil {
					saved[spec.Section] = map[string]any{}
				}
				saved[spec.Section][spec.Group] = map[string]any{"Q": "x"}
			}
		}
		draft := store.Draft{Sections: map[string]json.RawMessage{}}
		evalDraft := map[string]json.RawMessage{}
		for section, g := range saved {
			raw, _ := json.Marshal(g)
			draft.Sections[section], evalDraft[section] = raw, raw
		}
		// Evaluate counts personal saved once either group is; the hosted page
		// asks for both. Compare like with like: personal is whole or absent.
		if p := saved["personal"]; p != nil && len(p) != 2 {
			continue
		}
		// CDC's form read is a separate submit prerequisite since Phase B1 (nadra_not_read;
		// the hosted model lists it beside these, TestHostedListsTheNADRARead): read here.
		j := kycstate.Evaluate(kycstate.Input{Truth: truth, Draft: evalDraft, Documents: proofs, Signals: kycstate.Signals{NadraRead: true}})
		incomplete := formIncomplete(forms, draft)
		if j.CanSubmit != (len(incomplete) == 0) {
			t.Fatalf("saved %v: can_submit %v (blockers %v) but hosted incomplete %v", keys(saved), j.CanSubmit, j.SubmitBlockers, incomplete)
		}
		if _, nominee := saved["nominee"]; !nominee {
			for _, it := range incomplete {
				if strings.HasPrefix(it["form"].(string), "nominee.") {
					t.Fatalf("saved %v: hosted page asks for the opted-out nominee: %v", keys(saved), it)
				}
			}
		}
	}
}

// The nominee form as the hosted page really draws it: never saved, its tick
// hides every question, and it is not listed as incomplete.
func TestHostedNeverSavedNomineeIsOptedOut(t *testing.T) {
	for _, spec := range hostedForms {
		if spec.Section != "nominee" {
			continue
		}
		fields := formFieldsFor(spec, kycstate.Sahulat, nil, nil)
		finishFields(spec, kycstate.Sahulat, fields)
		if got := formIncomplete([]hostedForm{{Section: spec.Section, Group: spec.Group, Page: spec.Page, Fields: fields}}, store.Draft{}); len(got) != 0 {
			t.Fatalf("never-saved nominee listed incomplete: %v", got)
		}
		if kycstate.SectionRequired("nominee") {
			t.Fatal("nominee must stay optional (D4)")
		}
		return
	}
	t.Fatal("no nominee form in hostedForms")
}

func keys(m map[string]map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
