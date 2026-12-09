package repair

import (
	"context"
	"strings"
	"testing"
)

// Owner, 2026-11-23: Gemini reads the whole page and names what pyPSX's reader
// missed (2009's "Your IBAN has been verified successfully"). A finding must
// quote the page; one that does not is the model's words and is dropped.
func TestAuditPagesKeepsOnlyQuotedFindings(t *testing.T) {
	pages := []AuditPage{{
		ID: "a1", Page: "50.4",
		Text:  "Bank Account Verification\nYour IBAN has been verified successfully. Click \"Proceed to Next Step\" to proceed.",
		Items: map[string]string{"P50_RAAST_CHECK": "Y", "P50_RAAST_VERIFIED1": "cgp/r/101/files/static/v692/tick_green.png"},
		PyPSX: map[string]string{"iban": "not_verified"},
	}}
	answer := `{"findings":[` +
		`{"id":"a1","kind":"wrong_reading","field":"iban","page_says":"Your IBAN has been  verified successfully.","pypsx":"not_verified","summary":"The page says the IBAN is verified."},` +
		`{"id":"a1","kind":"missed_signal","field":"iban","page_says":"tick_green.png","pypsx":"not_verified","summary":"The tick image is shown."},` +
		`{"id":"a1","kind":"new_message","field":"iban","page_says":"IBAN title matches the CNIC holder","pypsx":"","summary":"Invented."},` +
		`{"id":"a9","kind":"new_rule","field":"other","page_says":"Bank Account","pypsx":"","summary":"No such page."}]}`
	var seen string
	got, err := cdcClient(t, answer, &seen).AuditPages(context.Background(), pages)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Kind != "wrong_reading" || got[1].PageSays != "tick_green.png" {
		t.Fatalf("kept %+v", got)
	}
	if !strings.Contains(seen, "Your IBAN has been verified successfully") || !strings.Contains(seen, "P50_RAAST_CHECK") {
		t.Fatal("the page's text and items must reach the model")
	}
	if _, err := cdcClient(t, answer, &seen).AuditPages(context.Background(), nil); err == nil {
		t.Fatal("no pages")
	}
}

func TestProposeFixIsAProposalOnly(t *testing.T) {
	answer := `{"where":"internal/cgp/identity.go ParseIdentityState","change":"Read P50_RAAST_CHECK: Y is verified.","code":"if flag == \"Y\" { v := true; vs.IBAN = &v }","test":"TestRAASTCheckDecides","protect":"I6"}`
	var seen string
	p, err := cdcClient(t, answer, &seen).ProposeFix(context.Background(), AuditFinding{ID: "a1", Kind: "missed_signal", Field: "iban", PageSays: "Y"}, map[string]string{"P50_RAAST_CHECK": "Y"}, "ParseIdentityState reads the image")
	if err != nil || p.Protect != "I6" || !strings.Contains(p.Change, "P50_RAAST_CHECK") {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := cdcClient(t, `{"where":"x"}`, &seen).ProposeFix(context.Background(), AuditFinding{Field: "iban"}, nil, ""); err == nil {
		t.Fatal("an incomplete proposal must be refused")
	}
}
