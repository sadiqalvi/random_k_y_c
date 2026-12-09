package cdcmap

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestApplyRenameFieldIsNewImmutableVersion(t *testing.T) {
	base := Baseline()
	before, _ := base.Page("54")
	f := before.Fields["P54_DEPARTMENT"]
	next, pages, err := Apply(base, Patch{Base: base.Version(), Ops: []Op{{Op: OpRenameField, Page: "54", Key: "P54_DEPARTMENT", Name: "P54_DEPT_NAME"}}})
	if err != nil {
		t.Fatal(err)
	}
	if next.Version() == base.Version() || len(pages) != 1 || pages[0] != "54" {
		t.Fatalf("version/pages: %s %v", next.Version(), pages)
	}
	after, _ := next.Page("54")
	if after.Fields["P54_DEPARTMENT"].Name != "P54_DEPT_NAME" || !reflect.DeepEqual(after.Fields["P54_DEPARTMENT"].Variants["54.1"], f.Variants["54.1"]) {
		t.Fatalf("rename lost structure: %+v", after.Fields["P54_DEPARTMENT"])
	}
	if again, _ := base.Page("54"); again.Fields["P54_DEPARTMENT"].Name != "P54_DEPARTMENT" {
		t.Fatal("base snapshot was modified")
	}
	// The result is a valid artifact: it round-trips with the same hash.
	round, err := DecodeArtifact(next.Encode())
	if err != nil || round.Version() != next.Version() {
		t.Fatalf("artifact round trip: %v", err)
	}
}

func TestApplyRefusesProtectedAndUnknown(t *testing.T) {
	base := Baseline()
	cases := map[string]Op{
		"signup page":        {Op: OpRenameField, Page: "66", Key: "P66_OTP", Name: "P66_EMAIL_CODE"},
		"declaration":        {Op: OpAddAlternative, Page: "86", Key: "Submit", Name: "Submit_Final"},
		"code action on 50":  {Op: OpAddAlternative, Page: "50", Key: "send_email", Name: "EMAIL_CODE"},
		"otp field on 50":    {Op: OpRenameField, Page: "50", Key: "P50_EMAIL_OTP", Name: "P50_EMAIL_CODE"},
		"rename to consent":  {Op: OpRenameField, Page: "54", Key: "P54_DEPARTMENT", Name: "P54_CONSENT_X"},
		"broker submit":      {Op: OpAddAlternative, Page: "62", Key: "Submit", Name: "Submit_Update"},
		"new page":           {Op: OpAddField, Page: "4321", Key: "P4321_X", Name: "P4321_X"},
		"unknown op":         {Op: "set_success", Page: "54", Key: "Next_profession"},
		"wrong page prefix":  {Op: OpRenameField, Page: "54", Key: "P54_DEPARTMENT", Name: "P52_DEPARTMENT"},
		"name in use":        {Op: OpRenameField, Page: "54", Key: "P54_DEPARTMENT", Name: "P54_EMPLOYER_CITY"},
		"bad step":           {Op: OpSetVariant, Page: "54", Key: "P54_DEPARTMENT", Step: "52.1", Control: &Control{Kind: "text"}},
		"bad digest":         {Op: OpSetVariant, Page: "54", Key: "P54_DEPARTMENT", Step: "54.1", Control: &Control{Kind: "select", OptionsDigest: "abc"}},
		"added keyed wrong":  {Op: OpAddField, Page: "54", Key: "x", Name: "P54_NEW"},
		"sahulat only (113)": {Op: OpAddField, Page: "113", Key: "P113_NEW", Name: "P113_NEW"},
	}
	for name, op := range cases {
		if _, _, err := Apply(base, Patch{Base: base.Version(), Ops: []Op{op}}); err == nil {
			t.Errorf("%s: applied", name)
		}
	}
	if _, _, err := Apply(base, Patch{Base: strings.Repeat("0", 64), Ops: []Op{{Op: OpSetNext, Page: "54", Next: []string{"55"}}}}); err == nil {
		t.Error("stale base applied")
	}
}

func TestApplyAlternativeKeepsOldNameValid(t *testing.T) {
	base := Baseline()
	next, _, err := Apply(base, Patch{Base: base.Version(), Ops: []Op{{Op: OpAddAlternative, Page: "54", Key: "Next_profession", Name: "Next_Occupation"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, button := range []string{"Next_profession", "Next_Occupation"} {
		o := Observation{Version: next.Version(), Page: "54", Step: "54.1", ExpectedRequest: "Next_profession", Buttons: []string{button}, Complete: false}
		changes, err := Detect(next, o)
		if err != nil || len(changes) != 0 {
			t.Fatalf("%s: %v %+v", button, err, changes)
		}
	}
}

func TestApplyAddFieldStopsFieldAdded(t *testing.T) {
	base := Baseline()
	o := Observation{Version: base.Version(), Page: "56", Controls: []ObservedControl{{ID: "P56_NEW_NOTE", Kind: "text", Visible: true}}}
	if changes, _ := Detect(base, o); len(changes) != 1 || changes[0].Kind != "field_added" {
		t.Fatalf("baseline should report the new control: %+v", changes)
	}
	next, _, err := Apply(base, Patch{Base: base.Version(), Ops: []Op{{Op: OpAddField, Page: "56", Key: "P56_NEW_NOTE", Name: "P56_NEW_NOTE"}}})
	if err != nil {
		t.Fatal(err)
	}
	o.Version = next.Version()
	if changes, _ := Detect(next, o); len(changes) != 0 {
		t.Fatalf("candidate still differs: %+v", changes)
	}
}

func TestRedirectChangedOnlyWhereRecordedAndNotBlocking(t *testing.T) {
	base := Baseline()
	o := Observation{Version: base.Version(), Page: "54", Outcome: "success", RedirectPage: "56"}
	if changes, _ := Detect(base, o); len(changes) != 0 {
		t.Fatalf("no Next recorded must mean no page-order check: %+v", changes)
	}
	next, _, err := Apply(base, Patch{Base: base.Version(), Ops: []Op{{Op: OpSetNext, Page: "54", Next: []string{"55"}}}})
	if err != nil {
		t.Fatal(err)
	}
	o.Version = next.Version()
	changes, _ := Detect(next, o)
	if len(changes) != 1 || changes[0].Kind != "redirect_changed" || AnyBlocking(changes) {
		t.Fatalf("redirect: %+v", changes)
	}
	o.RedirectPage = "54" // its own next sub-step
	if changes, _ := Detect(next, o); len(changes) != 0 {
		t.Fatalf("same page is a sub-step: %+v", changes)
	}
}

func TestCompareFlagsReportsCDCRuleChanges(t *testing.T) {
	changes := CompareFlags(map[string]string{"email": "needed", "mobile": "verified", "iban": "verified"}, map[string]string{"email": "verified", "mobile": "needed"})
	if len(changes) != 2 || changes[0].Control != "email" || changes[1].Control != "mobile" || AnyBlocking(changes) {
		t.Fatalf("flags: %+v", changes)
	}
	if Blocking("flag_changed") || !Blocking("field_added") || !Blocking("new_page") {
		t.Fatal("blocking kinds")
	}
}

func TestPageJSONMatchesShippedFiles(t *testing.T) {
	s := Baseline()
	for _, id := range s.PageIDs() {
		got, _ := s.PageJSON(id)
		want, err := pages.ReadFile("pages/" + id + ".json")
		if err != nil {
			t.Fatal(err)
		}
		// The agent's PR rewrites page files; untouched pages must not churn.
		if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), got) {
			t.Errorf("page %s: PageJSON differs from the shipped file", id)
		}
	}
}

func TestProtectedListCoversPlanSection310(t *testing.T) {
	for _, page := range []string{"63", "65", "66", "86", "94", "113", "139", "9999"} {
		if !ProtectedPage(page) {
			t.Errorf("page %s not protected", page)
		}
	}
	for _, name := range []string{"P50_EMAIL_OTP", "P50_SMS_OTP", "P65_PWD", "P62_CONSENT", "P54_ACCEPTANCE", "P62_ACCOUNT_TYPE"} {
		if !ProtectedName(name) {
			t.Errorf("%s not protected", name)
		}
	}
	if ProtectedName("P54_DEPARTMENT") || ProtectedName("P52_GENDER") {
		t.Fatal("ordinary question protected")
	}
}
