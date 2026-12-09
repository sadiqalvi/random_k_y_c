package cdcmap

import (
	"strings"
	"testing"
)

// reading builds an observation from "NAME:kind[:v][:r][:ro]" words: the shape
// CDC drew, as kyc_cdc_observations keeps it (no value).
func reading(s *Snapshot, page, step, controls string) Observation {
	o := Observation{Version: s.Version(), Page: page, Step: step, AccountType: "ASN", Complete: true}
	for _, word := range strings.Fields(controls) {
		parts := strings.Split(word, ":")
		c := ObservedControl{ID: parts[0], Kind: parts[1]}
		for _, f := range parts[2:] {
			switch f {
			case "v":
				c.Visible = true
			case "r":
				c.Required = true
			case "ro":
				c.Readonly = true
			}
		}
		o.Controls = append(o.Controls, c)
	}
	return o
}

// editableReading is the step as the map records it: what CDC draws before the
// application is submitted.
func editableReading(t *testing.T, s *Snapshot, page, step string) Observation {
	t.Helper()
	p, ok := s.Page(page)
	if !ok {
		t.Fatalf("page %s is not in the map", page)
	}
	o := Observation{Version: s.Version(), Page: page, Step: step, AccountType: "ASN", Complete: true}
	for _, f := range p.Fields {
		if v, ok := f.Variants[step]; ok {
			o.Controls = append(o.Controls, ObservedControl{ID: f.Name, Kind: v.Kind, Required: v.Required, Readonly: v.Readonly, Visible: v.Visible, OptionsDigest: v.OptionsDigest})
		}
	}
	if len(o.Controls) == 0 {
		t.Fatalf("step %s is not in the map", step)
	}
	return o
}

// submitted552 is page 55.2 of test account phone-6301, read by the walk of
// 2026-11-24 04:14:43 PKT, the first after its submission. Before 2026-11-24 the
// map knew this drawing on 55.1 only, so it held every page-55 job (#465).
const submitted552 = `P55_ACCOUNT_OPEN_REFUSED_0:radio:v:r:ro P55_ACCOUNT_OPEN_REFUSED_1:radio:v:r:ro P55_ACCOUNT_OPEN_REFUSED_HIDDENVALUE:hidden:r
 P55_ACCOUNT_OPEN_REFUSED_REASON:hidden:ro P55_ACCOUNT_TYPE:hidden P55_AGREE_PMD:hidden P55_CDS_ACCOUNT_TYPE:hidden P55_CLIENT_CODE:hidden P55_COLOR:hidden
 P55_COUNTRY_NATIONALITY2:hidden:ro P55_CURRENT_STEP:hidden P55_DEAL_PRECIOUS_ITEMS_0:radio:v:r:ro P55_DEAL_PRECIOUS_ITEMS_1:radio:v:r:ro
 P55_DEAL_PRECIOUS_ITEMS_HIDDENVALUE:hidden:r P55_DEAL_PRECIOUS_ITEMS_REASON:hidden:ro P55_DISABLE:hidden P55_DUAL_NATIONAL_0:radio:v:r:ro
 P55_DUAL_NATIONAL_1:radio:v:r:ro P55_DUAL_NATIONAL_HIDDENVALUE:hidden:r P55_LINK_OFFSHORE_TAX_COUNTRIES_0:radio:v:r:ro
 P55_LINK_OFFSHORE_TAX_COUNTRIES_1:radio:v:r:ro P55_LINK_OFFSHORE_TAX_COUNTRIES_HIDDENVALUE:hidden:r P55_LINK_OFFSHORE_TAX_REASON:hidden:ro
 P55_PEP_0:radio:v:r:ro P55_PEP_1:radio:v:r:ro P55_PEP_HIDDENVALUE:hidden:r P55_PEP_YES_REASON:hidden:ro P55_READONLY:hidden P55_REMARKS:hidden
 P55_STATUS:hidden P55_TRANSACTION_ID:hidden P55_TRAN_ID:hidden P55_UIN:hidden P55_VALUE:hidden`

func TestSubmitted552IsNotAChange(t *testing.T) {
	s := Baseline()
	submitted := reading(s, "55", "55.2", submitted552)
	if got, err := Detect(s, submitted); err != nil || len(got) != 0 {
		t.Fatalf("55.2 of a submitted application read as changes: %v %v", got, err)
	}
	// A control the view does not draw today is still a change.
	submitted.Controls = append(submitted.Controls, ObservedControl{ID: "P55_SOMETHING_NEW", Kind: "text", Visible: true})
	if got, _ := Detect(s, submitted); len(got) != 1 || got[0] != (Change{Kind: "field_added", Control: "P55_SOMETHING_NEW"}) {
		t.Fatalf("a new control on 55.2's read-only view was missed: %v", got)
	}
}

// The editable 55.2 is compared exactly as before: whole, no change; any of its
// five questions gone, or no longer required, is one.
func TestEditable552IsStillCompared(t *testing.T) {
	s := Baseline()
	whole := editableReading(t, s, "55", "55.2")
	if got, err := Detect(s, whole); err != nil || len(got) != 0 {
		t.Fatalf("editable 55.2 read as changes: %v %v", got, err)
	}
	for _, name := range []string{"P55_ACCOUNT_OPEN_REFUSED", "P55_DEAL_PRECIOUS_ITEMS", "P55_DUAL_NATIONAL", "P55_LINK_OFFSHORE_TAX_COUNTRIES", "P55_PEP"} {
		gone, optional := whole, whole
		gone.Controls, optional.Controls = nil, nil
		for _, c := range whole.Controls {
			if c.ID != name {
				gone.Controls = append(gone.Controls, c)
			} else {
				c.Required = false
			}
			optional.Controls = append(optional.Controls, c)
		}
		if got, _ := Detect(s, gone); len(got) != 1 || got[0] != (Change{Kind: "field_removed", Control: name}) || !AnyBlocking(got) {
			t.Errorf("%s gone from the editable page: %v", name, got)
		}
		if got, _ := Detect(s, optional); len(got) != 1 || got[0] != (Change{Kind: "required_changed", Control: name}) || !AnyBlocking(got) {
			t.Errorf("%s no longer required on the editable page: %v", name, got)
		}
	}
}

// submitted522 is page 52.2 of the same account in the same walk (04:14:22): the
// mailing country and province are drawn as NAME_1, hidden. Read as two removed
// questions, it held every page-52 job (#465).
const submitted522 = `P52_ACCOUNT_TYPE:hidden P52_CURRENT_MAILING_ADDRESS:hidden:r P52_CURRENT_MAILING_CITY:hidden:r P52_CURRENT_MAILING_COUNTRY_1:hidden:r
 P52_CURRENT_MAILING_PROVINCE_1:hidden:r P52_CURRENT_MAILING_PROVINCE_CODE:hidden P52_CURRENT_STEP:hidden P52_EMAIL:hidden P52_MOBILE_NUMBER:hidden
 P52_PERMANENT_PROVINCE_1:hidden:r P52_PERMANENT_PROVINCE_CODE:hidden P52_READONLY:hidden P52_REMARKS:hidden P52_RESIDENT_STATUS:hidden:r P52_STATUS:hidden
 P52_TRANSACTION_ID:hidden P52_VALUE:hidden`

func TestSubmitted522IsNotAChange(t *testing.T) {
	s := Baseline()
	if got, err := Detect(s, reading(s, "52", "52.2", submitted522)); err != nil || len(got) != 0 {
		t.Fatalf("52.2 of a submitted application read as changes: %v %v", got, err)
	}
}

// The editable 52.2 is compared exactly as before.
func TestEditable522IsStillCompared(t *testing.T) {
	s := Baseline()
	whole := editableReading(t, s, "52", "52.2")
	if got, err := Detect(s, whole); err != nil || len(got) != 0 {
		t.Fatalf("editable 52.2 read as changes: %v %v", got, err)
	}
	for _, name := range []string{"P52_CURRENT_MAILING_COUNTRY", "P52_CURRENT_MAILING_PROVINCE"} {
		gone := whole
		gone.Controls = nil
		for _, c := range whole.Controls {
			if c.ID != name {
				gone.Controls = append(gone.Controls, c)
			}
		}
		if got, _ := Detect(s, gone); len(got) != 1 || got[0] != (Change{Kind: "field_removed", Control: name}) || !AnyBlocking(got) {
			t.Errorf("%s gone from the editable page: %v", name, got)
		}
	}
}
