package journey

import (
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"strings"
	"testing"
)

func TestEmptyFieldsAreNotInvented(t *testing.T) {
	for _, tc := range []struct {
		name             string
		required, locked bool
		value            string
		needs, review    bool
	}{
		{"optional empty by design", false, false, "", false, false},
		{"new required blank", true, false, "", true, false},
		{"locked required blank", true, true, "", true, true},
		{"prefilled locked", true, true, "PRIVATE_VALUE", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Fields("schema:52:1", []cgp.PageSchemaItem{{ID: "P52_QUESTION", Label: "Additional question", Kind: "text", Visible: true, Required: tc.required, Readonly: tc.locked, Value: tc.value}})
			r := s.Items[0]
			if r.NeedsInput != tc.needs || r.Review != tc.review {
				t.Fatal(r)
			}
			raw, _ := json.Marshal(s)
			if strings.Contains(string(raw), "PRIVATE_VALUE") {
				t.Fatal("answer leaked into requirements")
			}
		})
	}
}
func TestChangedAndRemovedDocuments(t *testing.T) {
	before := Documents([]cgp.DocumentRow{{PageID: "67", Kind: "cnic_front", Label: "CNIC front", Required: true}, {PageID: "777", Label: "New evidence", Required: true}})
	if !before.Items[1].Review || !before.Items[1].NeedsInput {
		t.Fatal(before)
	}
	after := Documents([]cgp.DocumentRow{{PageID: "67", Kind: "cnic_front", Label: "CNIC front", Required: true, Uploaded: true}})
	if len(after.Items) != 1 || after.Items[0].NeedsInput || before.Version == after.Version {
		t.Fatal(after)
	}
	if !Documents(nil).Items[0].Review {
		t.Fatal("empty unrecognized hub treated as no requirements")
	}
}
func TestDualCodesAndHiddenFields(t *testing.T) {
	if len(Codes("registration").Items) != 2 {
		t.Fatal("missing second code")
	}
	s := Fields("schema:52:1", []cgp.PageSchemaItem{{ID: "P52_HIDDEN", Kind: "text", Required: true, Visible: false}, {ID: "P52_SELECT", Kind: "select", Required: true, Visible: true}})
	if len(s.Items) != 1 || !s.Items[0].Review {
		t.Fatal(s)
	}
}

func TestOptionalUnknownDocumentDoesNotBecomeMandatory(t *testing.T) {
	snapshot := Documents([]cgp.DocumentRow{{PageID: "777", Label: "Optional additional evidence"}})
	if snapshot.Items[0].Review || snapshot.Items[0].NeedsInput {
		t.Fatal("optional document blocked flow")
	}
}

// 2026-10-30: P55_TIN read locked and empty before any answer (CDC fills it
// from the tax residence). A known locked field does not hold the gate; an
// unknown one still does.
func TestLockedEmptyKnownFieldIsNotReview(t *testing.T) {
	s := Fields("schema:55:1", []cgp.PageSchemaItem{
		{ID: "P55_TIN", Kind: "text", Visible: true, Required: true, Readonly: true},
		{ID: "P55_SOMETHING_NEW", Kind: "text", Visible: true, Required: true, Readonly: true},
	})
	for _, it := range s.Items {
		switch it.ID {
		case "P55_TIN":
			if it.Review || it.Reason != "required_locked_value_missing" {
				t.Fatalf("known locked field: %+v", it)
			}
		case "P55_SOMETHING_NEW":
			if !it.Review {
				t.Fatalf("unknown locked field no longer reviewed: %+v", it)
			}
		}
	}
}
