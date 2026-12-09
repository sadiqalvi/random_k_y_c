package cgp

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func hidden(id, val string) string {
	return `<input type="hidden" id="` + id + `" name="` + id + `" value="` + val + `">`
}

func TestReadItems_AbsentVsEmpty(t *testing.T) {
	html := hidden("P50_EMAIL_ADDRESS", "a@b.com") + hidden("P50_MOBILE_NUMBER", "")
	got := ReadItems(html, []string{"P50_EMAIL_ADDRESS", "P50_MOBILE_NUMBER", "P50_IBAN"})
	if got["P50_EMAIL_ADDRESS"] != "a@b.com" {
		t.Errorf("email = %q", got["P50_EMAIL_ADDRESS"])
	}
	if v, ok := got["P50_MOBILE_NUMBER"]; !ok || v != "" {
		t.Errorf("empty item must be present as \"\", got %q ok=%v", v, ok)
	}
	if _, ok := got["P50_IBAN"]; ok {
		t.Errorf("absent item must NOT appear in the result")
	}
}

func TestReadItems_SelectAndAttrOrder(t *testing.T) {
	// value before id, and a <select> with a selected option.
	html := `<input value="Y" id="P50_EMAIL_VERIFIED" name="P50_EMAIL_VERIFIED">` +
		`<select id="P50_BELONG_TO"><option value="Self">SELF</option><option value="Business" selected>BUSINESS</option></select>`
	got := ReadItems(html, []string{"P50_EMAIL_VERIFIED", "P50_BELONG_TO"})
	if got["P50_EMAIL_VERIFIED"] != "Y" {
		t.Errorf("attr order not handled: %q", got["P50_EMAIL_VERIFIED"])
	}
	if got["P50_BELONG_TO"] != "Business" {
		t.Errorf("selected option = %q, want Business", got["P50_BELONG_TO"])
	}
}

func TestParseIdentityState_FlagsImagesAndProceed(t *testing.T) {
	img := func(id, file string) string {
		return `<input type="hidden" id="` + id + `" value="/cgp/r/101/files/static/v655/` + file + `">`
	}
	html := hidden("P50_NADRA_VERIFIED_1", "Y") +
		hidden("P50_EMAIL_VERIFIED", "Y") +
		// mobile flag absent -> falls back to the status image (not verified)
		img("P50_PMD_VERIFIED1", imageNotVerified) +
		img("P50_RAAST_VERIFIED1", imageNotVerified) +
		hidden("P50_IBAN", "PK36SCBL0000001123456702") +
		hidden("P50_IBAN_STATUS_NON_VER", "IBAN rejected; contact CDCPL at Toll-Free number 0800-23275") +
		`<script>apex.submit({ request: 'Proceed' });</script>`

	st := ParseIdentityState(html)
	if !isTrue(st.Biometric) || !isTrue(st.Email) {
		t.Errorf("bio/email should be verified: %+v", st)
	}
	if st.Mobile == nil || *st.Mobile != false {
		t.Errorf("mobile via image should be false, got %v", st.Mobile)
	}
	if st.IBAN == nil || *st.IBAN != false {
		t.Errorf("iban via image should be false, got %v", st.IBAN)
	}
	if st.IBANValue != "PK36SCBL0000001123456702" {
		t.Errorf("iban value = %q", st.IBANValue)
	}
	if !strings.Contains(st.IBANText, "0800-23275") {
		t.Errorf("iban rejection text not surfaced: %q", st.IBANText)
	}
	if !st.OffersProceed {
		t.Error("Proceed control should be detected")
	}
	// Not complete: mobile+iban are false even though Proceed rendered.
	if st.Complete() {
		t.Error("must not be complete with unverified mobile/iban")
	}
}

func TestParseIdentityState_AbsentFlagIsNilNotFalse(t *testing.T) {
	st := ParseIdentityState(hidden("P50_EMAIL_ADDRESS", "x@y.com"))
	if st.Email != nil {
		t.Errorf("absent email flag must be nil (unknown), got %v", *st.Email)
	}
	if st.NextStep() != StepEmail {
		t.Errorf("next step with unknown email should be email, got %s", st.NextStep())
	}
}

func TestComplete_RequiresFlagsAndProceed(t *testing.T) {
	yes := boolPtr(true)
	if (VerificationState{Biometric: yes, Email: yes, Mobile: yes}).Complete() {
		t.Error("flags without Proceed must not be complete")
	}
	if !(VerificationState{Biometric: yes, Email: yes, Mobile: yes, OffersProceed: true}).Complete() {
		t.Error("flags + Proceed should be complete")
	}
}

func TestMobileItems_OwnershipRules(t *testing.T) {
	// Self: only number + belong_to.
	self, err := MobileItems("03001234567", OwnerSelf, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := self["P50_RELATIVE_CNIC"]; ok {
		t.Error("Self must not carry a relative CNIC")
	}
	if _, ok := self["P50_RELATIVE_NAME_COMPANY_NAME"]; ok {
		t.Error("Self must not carry a relative name")
	}
	if _, ok := self["P50_DECLARATION"]; ok {
		t.Error("Self must not carry a declaration")
	}

	// Family without declaration -> error before any submit.
	if _, err := MobileItems("0300", "Father", "4210111111111", "Jane", false); err == nil {
		t.Error("family without declaration must error")
	}

	// Family with declaration -> CNIC + name + declaration.
	fam, err := MobileItems("0300", "Father", "4210111111111", "Jane", true)
	if err != nil {
		t.Fatal(err)
	}
	if fam["P50_RELATIVE_CNIC"] != "4210111111111" || fam["P50_RELATIVE_NAME_COMPANY_NAME"] != "Jane" || fam["P50_DECLARATION"] != "Y" {
		t.Errorf("family items wrong: %v", fam)
	}

	// Business (empty relative fields, as the demo UI collects): mobile + belong_to only.
	// CNIC must never appear; blank name/declaration are dropped by answeredOnly.
	biz, err := MobileItems("0300", OwnerBusiness, "4210111111111", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := biz["P50_RELATIVE_CNIC"]; ok {
		t.Error("Business must not carry a relative CNIC")
	}
	if _, ok := biz["P50_RELATIVE_NAME_COMPANY_NAME"]; ok {
		t.Error("Business must not carry a relative/company name when none was given")
	}
	if _, ok := biz["P50_DECLARATION"]; ok {
		t.Error("Business must not set the declaration")
	}
	if biz["P50_BELONG_TO"] != OwnerBusiness || biz["P50_MOBILE_NUMBER"] != "0300" {
		t.Errorf("business core items wrong: %v", biz)
	}
}

func TestMergeStates_FirstNonNilAndProceedOR(t *testing.T) {
	parts := []VerificationState{
		{Email: boolPtr(true), EmailText: "Email Verified"},
		{Mobile: boolPtr(true), IBAN: boolPtr(false), IBANText: "rejected", OffersProceed: true},
	}
	m := MergeStates(parts)
	if !isTrue(m.Email) || !isTrue(m.Mobile) {
		t.Errorf("email+mobile should merge: %+v", m)
	}
	if m.IBAN == nil || *m.IBAN != false || m.IBANText != "rejected" {
		t.Errorf("iban from second part: %+v", m)
	}
	if !m.OffersProceed {
		t.Error("OffersProceed should OR across parts")
	}
}

func TestIdentityContext_URLAndFromQuery(t *testing.T) {
	c := IdentityContext{CNIC: "4210100000011", Instance: "S1", CurrentStep: "1"}
	u := c.URL()
	for _, want := range []string{"p50_uin=4210100000011", "p50_current_step=1", "session=S1", IdentityPage} {
		if !strings.Contains(u, want) {
			t.Errorf("url %q missing %q", u, want)
		}
	}
	// FromQuery advances the step and falls back to previous for absent keys.
	next := IdentityContextFromQuery(map[string]string{"p50_current_step": "3"}, c)
	if next.CurrentStep != "3" || next.CNIC != c.CNIC || next.Instance != c.Instance {
		t.Errorf("fromQuery = %+v", next)
	}
}

// --- flow driver over a fake session ---------------------------------------

type fakeSession struct {
	pages    map[string]string // url -> html for Get
	submits  []SubmitSpec
	result   SubmitResult
	getCalls []string
}

func (f *fakeSession) Get(_ context.Context, url string) (string, error) {
	f.getCalls = append(f.getCalls, url)
	return f.pages[url], nil
}
func (f *fakeSession) Submit(_ context.Context, spec SubmitSpec) (SubmitResult, error) {
	f.submits = append(f.submits, spec)
	return f.result, nil
}
func (f *fakeSession) ReadLiveValue(_ context.Context, _ string, _ map[string]string, _ string) (string, error) {
	return "MEEZAN BANK LIMITED", nil
}
func (f *fakeSession) DeriveValues(context.Context, string, map[string]string, []string) (map[string]string, error) {
	return nil, nil
}
func (f *fakeSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (f *fakeSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (f *fakeSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestIdentityFlow_SendSMS_FamilyWithoutDeclaration_NoSubmit(t *testing.T) {
	fs := &fakeSession{}
	flow := IdentityFlow{S: fs}
	c := IdentityContext{CNIC: "4210100000011", Instance: "S1", CurrentStep: StepMobile}
	_, err := flow.SendSMSOTP(context.Background(), c, "0300", "Spouse", "421", "Jane", false)
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("want StepError, got %v", err)
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit when the declaration guard fails")
	}
}

func TestIdentityFlow_EmailOTP_FiresChangeAndAdvances(t *testing.T) {
	fs := &fakeSession{result: SubmitResult{OK: true, NextQuery: map[string]string{"p50_current_step": "3"}}}
	flow := IdentityFlow{S: fs}
	c := IdentityContext{CNIC: "42101", Instance: "S1", CurrentStep: StepEmail}
	next, err := flow.SendEmailOTP(context.Background(), c, "new@x.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.submits) != 1 {
		t.Fatalf("want 1 submit, got %d", len(fs.submits))
	}
	sp := fs.submits[0]
	if sp.Request != "EMAIL_OTP" || sp.Items["P50_EMAIL_ADDRESS"] != "new@x.com" {
		t.Errorf("bad submit: %+v", sp)
	}
	if !reflect.DeepEqual(sp.FireChangeFor, []string{"P50_EMAIL_ADDRESS"}) {
		t.Errorf("email change cascade must fire: %v", sp.FireChangeFor)
	}
	if next.CurrentStep != "3" {
		t.Errorf("context should advance from redirect query, got step %s", next.CurrentStep)
	}
}

func TestIdentityFlow_ReadStateAcrossSubSteps_Merges(t *testing.T) {
	c := IdentityContext{CNIC: "42101", Instance: "S1", CurrentStep: "1"}
	img := `<input type="hidden" id="P50_RAAST_VERIFIED1" value="/v655/` + imageNotVerified + `">`
	fs := &fakeSession{pages: map[string]string{
		c.WithStep(StepEmail).URL():  hidden("P50_EMAIL_VERIFIED", "Y"),
		c.WithStep(StepMobile).URL(): hidden("P50_PMD_VERIFIED", "Y"),
		c.WithStep(StepIBAN).URL():   img,
	}}
	flow := IdentityFlow{S: fs}
	st := flow.ReadStateAcrossSubSteps(context.Background(), c)
	if !isTrue(st.Email) || !isTrue(st.Mobile) {
		t.Errorf("merged flags wrong: %+v", st)
	}
	if st.IBAN == nil || *st.IBAN != false {
		t.Errorf("iban image should merge as false: %v", st.IBAN)
	}
}
