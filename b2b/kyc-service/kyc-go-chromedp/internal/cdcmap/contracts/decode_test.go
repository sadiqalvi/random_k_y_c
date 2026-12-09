package contracts

import (
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// A small valid file: page 63's Next, as the map holds it.
const page63 = `{
  "page": "63", "reviewed": "2026-11-26",
  "actions": {
    "Next": {
      "request": "Next", "source": "map", "method": "POST", "account_types": ["ASN", "NOR"],
      "proof": {
        "ASN": {"all_of": [{"name": "signup_2", "mode": "page_opened", "page": "65"}]},
        "NOR": {"all_of": [{"name": "signup_2", "mode": "page_opened", "page": "65"}]}
      },
      "why": "test"
    }
  }
}`

func TestDecodeContractFile(t *testing.T) {
	s, err := Decode([]byte(page63))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Version()) != 64 {
		t.Fatalf("version %q", s.Version())
	}
	a, ok := s.Action("63", "Next")
	if !ok || a.Request != "Next" || a.Proof[Sahulat].AllOf[0].Mode != ModePageOpened {
		t.Fatalf("action %+v", a)
	}
	// The version is of the content, not of the file's spacing.
	again, err := Decode([]byte(strings.ReplaceAll(page63, "\n", " ")))
	if err != nil || again.Version() != s.Version() {
		t.Fatalf("version depends on whitespace: %v", err)
	}
	if err := s.CheckAgainst(cdcmap.Baseline()); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeRefusesBadContracts(t *testing.T) {
	cases := map[string]string{
		"unknown key":                 `"why": "test", "surprise": 1`,
		"redirect-only (no proof)":    `"proof": {}, "why": "test"`,
		"proof for one type of two":   `"proof": {"ASN": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}}, "why": "test"`,
		"unknown mode":                `"proof": {"ASN": {"all_of": [{"name": "a", "mode": "redirect"}]}, "NOR": {"all_of": [{"name": "a", "mode": "redirect"}]}}, "why": "test"`,
		"item_value without values":   `"proof": {"ASN": {"all_of": [{"name": "a", "mode": "item_value", "read_page": "63", "item": "P63_USER"}]}, "NOR": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}}, "why": "test"`,
		"step of another page":        `"proof": {"ASN": {"all_of": [{"name": "a", "mode": "step_advanced", "read_page": "63", "from_step": "50.1"}]}, "NOR": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}}, "why": "test"`,
		"async on a page check":       `"proof": {"ASN": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}], "async_policy": {"check": "a", "pending_when": "N", "pending_state": "WAIT", "blocks_submit": false}}, "NOR": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}}, "why": "test"`,
		"no why":                      `"proof": {"ASN": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}, "NOR": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}}, "why": ""`,
		"bad precondition":            `"preconditions": [{"type": "state_eq", "key": "signed_in"}], "proof": {"ASN": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}, "NOR": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}}, "why": "test"`,
		"pending value also expected": `"proof": {"ASN": {"all_of": [{"name": "a", "mode": "item_value", "read_page": "63", "item": "P63_USER", "expected_values": ["N"]}], "async_policy": {"check": "a", "pending_when": "N", "pending_state": "WAIT", "blocks_submit": false}}, "NOR": {"all_of": [{"name": "a", "mode": "page_opened", "page": "65"}]}}, "why": "test"`,
	}
	for name, tail := range cases {
		raw := `{"page": "63", "reviewed": "2026-11-26", "actions": {"Next": {"request": "Next", "source": "map", "method": "POST", "account_types": ["ASN", "NOR"], ` + tail + `}}}`
		if _, err := Decode([]byte(raw)); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
	if _, err := Decode([]byte(page63), []byte(page63)); err == nil {
		t.Error("a page twice decoded")
	}
}

// A contract that names an item the map does not have, a request that differs from
// the map's, or a shape the map never recorded fails the cross-check.
func TestCheckAgainstTheMap(t *testing.T) {
	bad := map[string]string{
		"request differs":   strings.Replace(page63, `"request": "Next"`, `"request": "Next2"`, 1),
		"unknown item":      strings.Replace(page63, `{"name": "signup_2", "mode": "page_opened", "page": "65"}]},`, `{"name": "u", "mode": "item_value", "read_page": "63", "item": "P63_NOPE", "expected_values": ["Y"]}]},`, 1),
		"not a map action":  strings.Replace(page63, `"Next": {`, `"Back": {`, 1),
		"go source, mapped": strings.Replace(page63, `"source": "map"`, `"source": "go", "go_ref": "x"`, 1),
	}
	for name, raw := range bad {
		s, err := Decode([]byte(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := s.CheckAgainst(cdcmap.Baseline()); err == nil {
			t.Errorf("%s: passed the cross-check", name)
		}
	}
	// A shape: P50_UIN_DATE_OF_ISSUE is recorded on 50.1, never on 50.4.
	shape := `{"page": "50", "reviewed": "2026-11-26", "actions": {"verify_iban": {"request": "Proceed_RAAST_Verification", "source": "map", "method": "POST", "account_types": ["ASN"],
	  "proof": {"ASN": {"all_of": [{"name": "x", "mode": "item_value", "read_page": "50", "read_step": "50.4", "item": "P50_UIN_DATE_OF_ISSUE", "expected_values": ["Y"]}]}}, "why": "test"}}}`
	s, err := Decode([]byte(shape))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckAgainst(cdcmap.Baseline()); err == nil || !strings.Contains(err.Error(), "no recorded shape on 50.4") {
		t.Fatalf("got %v", err)
	}
}
