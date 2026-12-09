package cdcmap

import (
	"encoding/json"
	"strings"
	"testing"
)

// normalReading is the map's own Normal shape of a sub-step, as a reading of it.
func normalReading(t *testing.T, page, step string) Observation {
	t.Helper()
	p, ok := Baseline().Page(page)
	if !ok {
		t.Fatalf("page %s missing", page)
	}
	o := Observation{Version: Baseline().Version(), Page: page, Step: step, AccountType: AccountNormal, Complete: true}
	for _, f := range p.Fields {
		if c, ok := f.Variants[VariantKey(AccountNormal, step)]; ok {
			o.Controls = append(o.Controls, ObservedControl{ID: f.Name, Kind: c.Kind, Required: c.Required, Readonly: c.Readonly, Visible: c.Visible, OptionsDigest: c.OptionsDigest})
		}
	}
	return o
}

func hasControl(o Observation, id string) bool {
	for _, c := range o.Controls {
		if c.ID == id {
			return true
		}
	}
	return false
}

// The map holds what 9899 showed as a Normal account on 2026-11-06, and a reading
// of that shape is no change.
func TestNormalShapeIsInTheMap(t *testing.T) {
	for _, tc := range []struct{ page, step, visible string }{
		{"52", "52.1", "P52_PLACE_OF_BIRTH"},
		{"54", "54.1", "P54_PROFESSION_OCCUPATION_INDUSTRY"},
		{"54", "54.1", "P54_INDUSTRY_OTHER"},
	} {
		o := normalReading(t, tc.page, tc.step)
		if !hasControl(o, tc.visible) {
			t.Errorf("%s: %s is not in the Normal shape", tc.step, tc.visible)
		}
		changes, err := Detect(Baseline(), o)
		if err != nil {
			t.Fatal(err)
		}
		if len(changes) != 0 {
			t.Errorf("%s: the Normal shape differs from itself: %v", tc.step, changes)
		}
	}
}

// What only a Normal account has been seen to ask never reaches the Sahulat
// comparison: the same control on a Sahulat reading is a change, and it holds.
func TestNormalShapeDoesNotTouchSahulat(t *testing.T) {
	next, _, err := Apply(Baseline(), Patch{Base: Baseline().Version(), Ops: []Op{{Op: OpAddField, Page: "52", Key: "P52_NORMAL_ONLY", Name: "P52_NORMAL_ONLY", Step: "NOR:52.1", Control: &Control{Kind: "text", Required: true, Visible: true}, Answer: &Answer{Mode: AnswerAsk, Step: "NOR:52.1", Since: "2026-11-07"}}}})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := next.Page("52")
	f := p.Fields["P52_NORMAL_ONLY"]
	if _, ok := f.Variants["52.1"]; ok || !f.NormalOnly {
		t.Fatalf("a Normal-only item has a Sahulat shape: %+v", f)
	}
	o := Observation{Version: next.Version(), Page: "52", Step: "52.1", Controls: []ObservedControl{{ID: "P52_NORMAL_ONLY", Kind: "text", Required: true, Visible: true}}}
	changes, err := Detect(next, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) == 0 || changes[0].Account != "" {
		t.Fatalf("a Sahulat page showing a Normal-only question must be a Sahulat change: %v", changes)
	}
	if !AnyBlocking(changes) {
		t.Fatal("a question CDC adds to a Sahulat page holds that page")
	}
}

// Religion belongs to zakat not applicable on both account types (read live
// 2026-11-07, correcting the note of 2026-11-06), and page 146 is in the map and
// out of the agents' reach: it is the person's own statement.
func TestZakatReligionAndAffidavit(t *testing.T) {
	p, _ := Baseline().Page("54")
	f := p.Fields["P54_ZAKAT_RELIGION"]
	if f.NormalOnly {
		t.Fatal("religion is not Normal-only")
	}
	for _, key := range []string{"54.4", "NOR:54.4"} {
		if _, ok := f.Variants[key]; !ok {
			t.Errorf("religion has no shape at %s", key)
		}
	}
	// Shown at status 7, absent at status 5 or 6: neither is a change.
	for _, shown := range []bool{true, false} {
		o := Observation{Version: Baseline().Version(), Page: "54", Step: "54.4"}
		if shown {
			o.Controls = []ObservedControl{{ID: "P54_ZAKAT_RELIGION", Kind: "text", Required: true, Visible: true}}
		}
		o.Complete = true
		for _, c := range mustDetect(t, o) {
			if c.Control == "P54_ZAKAT_RELIGION" {
				t.Errorf("religion shown=%v: %+v", shown, c)
			}
		}
	}
	a, ok := Baseline().Page("146")
	if !ok || !strings.HasSuffix(a.Path, "/affidavit-solemn-affirmation-form") || !a.DynamicURL || a.Actions["Submit"].Request != "Submit" {
		t.Fatalf("page 146: %+v", a)
	}
	if !ProtectedPage("146") {
		t.Fatal("the affidavit must be out of the agents' reach")
	}
}

func mustDetect(t *testing.T, o Observation) []Change {
	t.Helper()
	changes, err := Detect(Baseline(), o)
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

// A change only a Normal account shows is recorded and holds nobody: pyPSX opens
// Sahulat accounts only, so no job is on that path.
func TestNormalChangeHoldsNobody(t *testing.T) {
	o := normalReading(t, "52", "52.1")
	o.Controls = append(o.Controls, ObservedControl{ID: "P52_BRAND_NEW", Kind: "text", Required: true, Visible: true})
	changes, err := Detect(Baseline(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Kind != "field_added" || changes[0].Account != AccountNormal {
		t.Fatalf("changes %v", changes)
	}
	if AnyBlocking(changes) {
		t.Fatal("a Normal-only change held the page")
	}
	// The same control on a Sahulat reading holds, as it always did.
	o.AccountType = ""
	sahulat, err := Detect(Baseline(), o)
	if err != nil {
		t.Fatal(err)
	}
	if !AnyBlocking(sahulat) {
		t.Fatalf("a Sahulat change must hold: %v", sahulat)
	}
}

// A repair of a Normal account's page writes the Normal key and leaves the Sahulat
// variant as it was.
func TestNormalRepairWritesOnlyTheNormalKey(t *testing.T) {
	before, _ := Baseline().Page("52")
	var key string
	var sahulat Control
	for k, f := range before.Fields {
		if c, ok := f.Variants["52.1"]; ok && c.Visible {
			if _, ok := f.Variants["NOR:52.1"]; ok {
				key, sahulat = k, c
				break
			}
		}
	}
	if key == "" {
		t.Fatal("no field with both shapes")
	}
	next, _, err := Apply(Baseline(), Patch{Base: Baseline().Version(), Ops: []Op{{Op: OpSetVariant, Page: "52", Key: key, Step: "NOR:52.1", Control: &Control{Kind: sahulat.Kind, Required: !sahulat.Required, Visible: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := next.Page("52")
	if after.Fields[key].Variants["52.1"].Required != sahulat.Required {
		t.Fatal("a Normal repair changed the Sahulat shape")
	}
	if after.Fields[key].Variants["NOR:52.1"].Required == sahulat.Required {
		t.Fatal("the Normal shape did not change")
	}
}

// CDC's document list: the proofs a Normal account adds are compared by type.
func TestDocumentRules(t *testing.T) {
	hub := func(account string, rows ...ObservedDocument) []Change {
		t.Helper()
		changes, err := Detect(Baseline(), Observation{Version: Baseline().Version(), Page: "56", AccountType: account, Documents: rows, Complete: true})
		if err != nil {
			t.Fatal(err)
		}
		return changes
	}
	base := []ObservedDocument{{Page: "67", Required: true}, {Page: "69", Required: true}, {Page: "70", Required: true}, {Page: "79"}, {Page: "80"}, {Page: "116"}, {Page: "117"}, {Page: "118"}, {Page: "119"}, {Page: "120"}}
	if got := hub("ASN", base...); len(got) != 0 {
		t.Errorf("Sahulat base list: %v", got)
	}
	if got := hub(AccountNormal, append(base, ObservedDocument{Page: "73", Required: true})...); len(got) != 0 {
		t.Errorf("Normal with page 73: %v", got)
	}
	if got := hub("ASN", append(base, ObservedDocument{Page: "73", Required: true})...); len(got) != 1 || got[0].Kind != "document_rule_changed" || got[0].Control != "73" {
		t.Errorf("page 73 on Sahulat must be reported: %v", got)
	}
	if got := hub(AccountNormal, append(base, ObservedDocument{Page: "999", Required: true, Label: "New proof"})...); len(got) != 1 || got[0].Kind != "document_added" || got[0].Account != AccountNormal {
		t.Errorf("a new row must be reported: %v", got)
	}
	if got := hub("ASN", base[1:]...); len(got) != 1 || got[0].Control != "67" {
		t.Errorf("a missing always-required row must be reported: %v", got)
	}
	// None of these holds a job: journey.Documents already sends an unmapped row to review.
	if AnyBlocking(hub("ASN", append(base, ObservedDocument{Page: "999", Required: true})...)) {
		t.Error("a document row held the hub")
	}
}

// Pages 71 and 72 (the nominee's CNIC) are in the map, with their routes.
func TestNomineeDocumentPages(t *testing.T) {
	for id, slug := range map[string]string{"71": "upload-nom-cnic-front", "72": "upload-nom-cnic-back"} {
		p, ok := Baseline().Page(id)
		if !ok || !strings.HasSuffix(p.Path, "/"+slug) || !p.DynamicURL {
			t.Errorf("page %s: %+v", id, p)
		}
		changes, err := Detect(Baseline(), Observation{Version: Baseline().Version(), Page: id, Path: p.Path, Complete: true})
		if err != nil || len(changes) != 0 {
			t.Errorf("page %s: %v %v", id, changes, err)
		}
	}
}

func TestVariantKeys(t *testing.T) {
	for _, tc := range []struct{ account, step, want string }{
		{"NOR", "52.1", "NOR:52.1"}, {"nor", "52.1", "NOR:52.1"}, {"ASN", "52.1", "52.1"}, {"", "52.1", "52.1"}, {"NOR", "", ""},
	} {
		if got := VariantKey(tc.account, tc.step); got != tc.want {
			t.Errorf("%q %q: %q", tc.account, tc.step, got)
		}
	}
	if PlainStep("NOR:52.1") != "52.1" || !IsNormalStep("NOR:52.1") || IsNormalStep("52.1") {
		t.Error("plain step")
	}
	// A map whose variant is under any other prefix does not load.
	raw, _ := json.Marshal(Page{ID: "52", Path: "/cdc/cgp/r/centralized-gateway-portal/personal-info", Fields: map[string]Field{"a": {Name: "P52_A", Kind: "input", Variants: map[string]Control{"XYZ:52.1": {Kind: "text"}}}}, Actions: map[string]Action{}})
	if _, err := Decode(raw); err == nil {
		t.Error("an unknown account prefix loaded")
	}
}

// Page 139 has never been read (only a finished sign-up reaches it). The first
// beta tester to get there is recorded, not held (2026-11-07).
func TestFirstReadingHoldsNobody(t *testing.T) {
	p, _ := Baseline().Page("139")
	if len(p.Fields) != 0 {
		t.Skip("page 139 is mapped now")
	}
	changes := mustDetect(t, Observation{Version: Baseline().Version(), Page: "139", Complete: true, Controls: []ObservedControl{{ID: "P139_ACCOUNT_TYPE", Kind: "select", Required: true, Visible: true}}})
	if len(changes) != 1 || changes[0].Kind != "first_reading" || AnyBlocking(changes) {
		t.Fatalf("%v", changes)
	}
	// A mapped page still holds for the same thing.
	if !AnyBlocking(mustDetect(t, Observation{Version: Baseline().Version(), Page: "63", Complete: true, Controls: []ObservedControl{{ID: "P63_NEW", Kind: "text", Required: true, Visible: true}}})) {
		t.Fatal("a new question on a mapped page must hold")
	}
}
