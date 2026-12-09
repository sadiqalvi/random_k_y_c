package cgp

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestToCGPDate(t *testing.T) {
	cases := map[string]string{
		"2001-10-05": "05/10/2001", // ISO -> CGP
		"05/10/2001": "05/10/2001", // already CGP: idempotent
		"":           "",
		"garbage":    "garbage", // unrecognised passes through
	}
	for in, want := range cases {
		if got := ToCGPDate(in); got != want {
			t.Errorf("ToCGPDate(%q) = %q, want %q", in, got, want)
		}
	}
	if got := FromCGPDate("05/10/2001"); got != "2001-10-05" {
		t.Errorf("FromCGPDate = %q", got)
	}
}

func TestPersonalItems_AnsweredOnlyAndDates(t *testing.T) {
	a := PersonalDetailsAnswers{
		FullName:      "Ada Lovelace",
		Gender:        "F",
		CNICIssueDate: "2020-03-10", // ISO -> converted
		CNICLifetime:  boolPtr(true),
		// CNICExpiryDate deliberately set but must be dropped for a lifetime CNIC
		CNICExpiryDate: "2030-03-10",
		// Salutation blank -> must NOT be sent (keep NADRA prefill)
	}
	items := PersonalItems(a)
	if items["P52_FULL_NAME"] != "Ada Lovelace" || items["P52_GENDER"] != "F" {
		t.Errorf("basic items wrong: %v", items)
	}
	if items["P52_UIN_DATE_OF_ISSUANCE"] != "10/03/2020" {
		t.Errorf("issue date not converted: %q", items["P52_UIN_DATE_OF_ISSUANCE"])
	}
	if items["P52_UIN_LIFETIME"] != "Y" {
		t.Error("lifetime should be Y")
	}
	if _, ok := items["P52_UIN_DATE_OF_EXPIRY"]; ok {
		t.Error("a lifetime CNIC must not send an expiry")
	}
	if _, ok := items["P52_SALUTATION"]; ok {
		t.Error("blank salutation must be dropped (keeps NADRA prefill)")
	}
}

func TestPersonalItems_ExpiryWhenNotLifetime(t *testing.T) {
	no := false
	items := PersonalItems(PersonalDetailsAnswers{CNICLifetime: &no, CNICExpiryDate: "2030-03-10"})
	if items["P52_UIN_DATE_OF_EXPIRY"] != "10/03/2030" {
		t.Errorf("expiry should be sent+converted when not lifetime: %v", items)
	}
	if _, ok := items["P52_UIN_LIFETIME"]; ok {
		t.Error("non-lifetime must not send the lifetime flag")
	}
}

func TestPersonalItems_UnknownLifetimeStillSendsExpiry(t *testing.T) {
	// personal.py::personal_items — `cnic_lifetime is not True` (not `is False`):
	// an unknown flag still carries a supplied expiry; only a definite lifetime
	// drops it. (Nominee is stricter: unknown drops both halves.)
	items := PersonalItems(PersonalDetailsAnswers{CNICExpiryDate: "2030-03-10"})
	if items["P52_UIN_DATE_OF_EXPIRY"] != "10/03/2030" {
		t.Errorf("unknown lifetime with expiry should still send expiry: %v", items)
	}
	if _, ok := items["P52_UIN_LIFETIME"]; ok {
		t.Error("unknown lifetime must not send P52_UIN_LIFETIME")
	}
}

func TestPersonalItems_CountryOfBirthHasNoDefault(t *testing.T) {
	// personal.py::PersonalDetailsAnswers — country_of_birth is NOT defaulted to
	// "PAK"; a blank is omitted so CGP keeps its value (live 2026-09-02: default
	// "PAK" overwrote a real "NP").
	blank := PersonalItems(PersonalDetailsAnswers{FullName: "X"})
	if _, ok := blank["P52_COUNTRY_OF_BIRTH"]; ok {
		t.Error("blank country_of_birth must be omitted, never defaulted to PAK")
	}
	np := PersonalItems(PersonalDetailsAnswers{FullName: "X", CountryOfBirth: "NP"})
	if np["P52_COUNTRY_OF_BIRTH"] != "NP" {
		t.Errorf("explicit non-PAK country must travel: %v", np)
	}
}

func TestPersonalItems_EmptyEmitsNoBlanks(t *testing.T) {
	// test_kyc_pages.test_no_builder_anywhere_emits_a_blank_value
	for k, v := range PersonalItems(PersonalDetailsAnswers{}) {
		if strings.TrimSpace(v) == "" {
			t.Errorf("personal builder must not emit blank %s=%q", k, v)
		}
	}
}

func TestPersonalItems_AccountTypeSwitchOmitsLockedKeepsHeld(t *testing.T) {
	// test_kyc_pages.test_a_switch_hides_what_the_new_type_locks_and_keeps_our_own_copy
	held := PersonalDetailsAnswers{
		FullName: "AHMAR HABIB KHAN", MaritalStatus: "SINGLE",
		PlaceOfBirth: "KARACHI", Gender: "M", CountryOfBirth: "NP",
	}
	asaan := held
	asaan.AccountType = AccountAsaan
	onASN := PersonalItems(asaan)
	if _, ok := onASN["P52_MARITAL_STATUS"]; ok {
		t.Error("ASN must omit marital status")
	}
	if _, ok := onASN["P52_PLACE_OF_BIRTH"]; ok {
		t.Error("ASN must omit place of birth")
	}
	if onASN["P52_FULL_NAME"] != "AHMAR HABIB KHAN" || onASN["P52_COUNTRY_OF_BIRTH"] != "NP" {
		t.Errorf("ASN must still send held non-locked answers: %v", onASN)
	}
	nor := held
	nor.AccountType = AccountNormal
	onNOR := PersonalItems(nor)
	if onNOR["P52_MARITAL_STATUS"] != "SINGLE" || onNOR["P52_PLACE_OF_BIRTH"] != "KARACHI" {
		t.Errorf("NOR must restore locked fields from our copy: %v", onNOR)
	}
}

func TestPersonalItems_AsaanDropsLockedFields(t *testing.T) {
	a := PersonalDetailsAnswers{
		FullName:      "X",
		MaritalStatus: "MARRIED",
		PlaceOfBirth:  "Karachi",
		AccountType:   AccountAsaan,
	}
	items := PersonalItems(a)
	if _, ok := items["P52_MARITAL_STATUS"]; ok {
		t.Error("Asaan must drop marital status")
	}
	if _, ok := items["P52_PLACE_OF_BIRTH"]; ok {
		t.Error("Asaan must drop place of birth")
	}
	// Normal keeps them.
	a.AccountType = AccountNormal
	items = PersonalItems(a)
	if items["P52_MARITAL_STATUS"] != "MARRIED" || items["P52_PLACE_OF_BIRTH"] != "Karachi" {
		t.Errorf("Normal must keep marital/place: %v", items)
	}
}

func TestAddressItems_MailingModes(t *testing.T) {
	base := AddressAnswers{PermanentAddress: "1 Main St", PermanentCity: "0332", PermanentProvince: "02"}

	// Unknown (nil): copy nothing to mailing.
	u := AddressItems(base)
	if _, ok := u["P52_CURRENT_MAILING_ADDRESS"]; ok {
		t.Error("unknown mailing must copy nothing")
	}
	// Single-option defaults still present.
	if u["P52_PERMANENT_COUNTRY"] != "PAK" || u["P52_RESIDENT_STATUS"] != "7" {
		t.Errorf("defaults missing: %v", u)
	}
	// mailing province code falls back to permanent province.
	if u["P52_CURRENT_MAILING_PROVINCE_CODE"] != "02" {
		t.Errorf("mailing province should default to permanent: %v", u)
	}

	// Same-as-permanent (false): copy permanent into mailing.
	no := false
	same := base
	same.MailingDiffers = &no
	s := AddressItems(same)
	if s["P52_CURRENT_MAILING_ADDRESS"] != "1 Main St" || s["P52_CURRENT_MAILING_CITY"] != "0332" {
		t.Errorf("same-as-permanent should copy: %v", s)
	}

	// Distinct (true): use the mailing block.
	yes := true
	diff := base
	diff.MailingDiffers = &yes
	diff.MailingAddress, diff.MailingCity, diff.MailingProvince = "9 Other Rd", "0133", "04"
	d := AddressItems(diff)
	if d["P52_CURRENT_MAILING_ADDRESS"] != "9 Other Rd" || d["P52_CURRENT_MAILING_PROVINCE_CODE"] != "04" {
		t.Errorf("distinct mailing wrong: %v", d)
	}
}

func TestParsePersonalPrefill_ValuesOptionsReadonlyAccountType(t *testing.T) {
	html := `
	<input type="hidden" id="P52_ACCOUNT_TYPE" value="ASN">
	<input id="P52_FULL_NAME" value="Ada Lovelace">
	<input id="P52_UIN" value="4210100000011" readonly>
	<select id="P52_GENDER"><option value="M">Male</option><option value="F" selected>Female</option></select>
	<input id="P52_MARITAL_STATUS" value="MARRIED" disabled>
	<input id="P52_AKSA_FULLNAME" value="ADA LOVELACE">`
	pf := ParsePersonalPrefill(html)
	if pf.AccountType != "ASN" {
		t.Errorf("account type = %q", pf.AccountType)
	}
	if pf.Values["P52_FULL_NAME"] != "Ada Lovelace" || pf.Values["P52_GENDER"] != "F" {
		t.Errorf("values wrong: %v", pf.Values)
	}
	if len(pf.Options["P52_GENDER"]) != 2 {
		t.Errorf("gender options not captured: %v", pf.Options["P52_GENDER"])
	}
	// readonly: P52_UIN (marked) + P52_MOTHER_NAME (floor) + P52_MARITAL_STATUS (disabled).
	want := []string{"P52_MARITAL_STATUS", "P52_MOTHER_NAME", "P52_UIN"}
	got := append([]string(nil), pf.Readonly...)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("readonly = %v, want %v", got, want)
	}
	if pf.Aksa.FullName != "ADA LOVELACE" {
		t.Errorf("aksa full name = %q", pf.Aksa.FullName)
	}
}

func TestParseAksa_PrefersAksaThenFallback(t *testing.T) {
	// AKSA item present -> preferred; fallback fills a field AKSA lacks.
	html := `<input id="P52_AKSA_FULLNAME" value="ADA">` +
		`<input id="P52_PERMANENT_ADDRESS" value="1 Main St">`
	a := ParseAksa(html)
	if a.FullName != "ADA" {
		t.Errorf("full name from AKSA: %q", a.FullName)
	}
	if a.PermanentAddress != "1 Main St" {
		t.Errorf("permanent address from fallback: %q", a.PermanentAddress)
	}
}

func TestParseAksa_RealCaptureExcerpt(t *testing.T) {
	// test_aksa.test_real_captured_markup_parses_correctly — verbatim excerpt
	// from onboarding pt1.saz raw/0268_s.txt; data-for checksum siblings must
	// not be mistaken for the value (id= anchor, not data-for).
	html := `<input type="hidden" id="P52_ACCOUNT_TYPE" name="P52_ACCOUNT_TYPE" value="ASN">` +
		`<input type="hidden" data-for="P52_ACCOUNT_TYPE" value="HaXML3HdW9BuNkaxX1XmjFpX4dnQVUZp9Y_GezB4V0S3FhL95BpwPA3NZ8r-dr-7FJjk9RC7VCV5nX9AcgYOlw">` +
		`<input type="hidden" id="P52_AKSA_FULLNAME" name="P52_AKSA_FULLNAME" value="TEST APPLICANT">` +
		`<input type="hidden" data-for="P52_AKSA_FULLNAME" value="9MkCCSFpxx5qVvjbLEyu4IByjquRkFgx6wqbS3AUZ1OYCcULLZMdBIGNdkL6GGN7WKvK8wflfORt3RESy7z7aA">` +
		`<input type="hidden" id="P52_AKSA_FATHER_HUSBAND_NAME" name="P52_AKSA_FATHER_HUSBAND_NAME" value="TEST FATHER">` +
		`<input type="hidden" data-for="P52_AKSA_FATHER_HUSBAND_NAME" value="7uqspOufEXJ1yPfZF2Jt0U3ZmA0WWtfUrJ1KC2LGlfjwk8FVF6Y5Z6hbEk-hFu5Z9g8hKUaZY0Ozck8F1sVjDw">` +
		`<input type="hidden" id="P52_AKSA_CURRENT_ADDR" name="P52_AKSA_CURRENT_ADDR" value="HOUSE NUMBER F 79 MOHALA NORTH NAZIM ABAD BLOCK B KARACHI WASTI">` +
		`<input type="hidden" data-for="P52_AKSA_CURRENT_ADDR" value="IgDduLYqJchuIrf5J-X60FKxy_DCwmhBrLlSLUSR4GgsnMAevZ_KZZXfvj7TuNUEwjylB2TxG7Jm4BA1SOPPNQ">` +
		`<input type="hidden" id="P52_AKSA_PERM_ADDR" name="P52_AKSA_PERM_ADDR" value="HOUSE NUMBER F 79 MOHALA NORTH NAZIM ABAD BLOCK B KARACHI WASTI">` +
		`<input type="hidden" data-for="P52_AKSA_PERM_ADDR" value="Wd9C4XZ7nTyD5oHQDr3YKbde4AK_reh_Yx-b3EW1a1fo4Np4vFgesDRDXuyvVyCLdzyFYFemoPJjUSAc6IG5gg">` +
		`<input type="hidden" id="P52_AKSA_BIRTHPLACE" name="P52_AKSA_BIRTHPLACE" value="KARACHI WASTI KARACHI WASTI">` +
		`<input type="hidden" data-for="P52_AKSA_BIRTHPLACE" value="ZvdM85BDNr89BVaq1Shm0wacNIKnl7Q3QMZ3DQaXILFsHgEeQEykhXAujpSv9YE2aKW54Q3mhXXX62Y3Cjdovw">`
	a := ParseAksa(html)
	if a.FullName != "TEST APPLICANT" {
		t.Errorf("full name = %q", a.FullName)
	}
	if a.FatherHusbandName != "TEST FATHER" {
		t.Errorf("father/husband = %q", a.FatherHusbandName)
	}
	if !strings.Contains(a.CurrentAddress, "NAZIM ABAD") {
		t.Errorf("current address = %q", a.CurrentAddress)
	}
	if a.CurrentAddress != a.PermanentAddress {
		t.Errorf("current/permanent mismatch: %q vs %q", a.CurrentAddress, a.PermanentAddress)
	}
	if !strings.Contains(a.Birthplace, "KARACHI") {
		t.Errorf("birthplace = %q", a.Birthplace)
	}
	if len(a.FullName) >= 40 || strings.ContainsAny(a.FullName, "-_") {
		t.Errorf("checksum token mistaken for name: %q", a.FullName)
	}
}

func TestParseAksa_MissingAndEmptyAreBlank(t *testing.T) {
	// test_aksa — missing/empty read as unknown ("" in Go, None in Python).
	if a := ParseAksa("<html><body>no aksa</body></html>"); a.FullName != "" || a.CurrentAddress != "" {
		t.Errorf("missing fields must be blank, got %+v", a)
	}
	if a := ParseAksa(`<input type="hidden" id="P52_AKSA_FULLNAME" value="">`); a.FullName != "" {
		t.Errorf("empty value must be blank, got %q", a.FullName)
	}
}

func TestParsePersonalPrefill_LockedSelectAndEditableFloor(t *testing.T) {
	// test_personal_prefill_states — disabled select is readonly; name stays editable;
	// hardcoded UIN/mother floor remains even when markup stops marking them.
	page := `
	<form id="wwvFlowForm">
	  <input id="P52_AKSA_FULLNAME" type="text" value="TEST APPLICANT" readonly>
	  <input id="P52_FULL_NAME" name="P52_FULL_NAME" type="text" value="TEST APPLICANT" required>
	  <input id="P52_FATHER_HUSBAND_NAME" name="P52_FATHER_HUSBAND_NAME" type="text" value="TEST FATHER" required>
	  <input id="P52_MOTHER_NAME" name="P52_MOTHER_NAME" type="text" value="MARIA AHMED AZEEM" readonly>
	  <input id="P52_UIN" name="P52_UIN" type="text" value="4210161547625" disabled>
	  <input id="P52_PLACE_OF_BIRTH" name="P52_PLACE_OF_BIRTH" type="text" value="KARACHI WASTI">
	  <select id="P52_MARITAL_STATUS" name="P52_MARITAL_STATUS" disabled>
	    <option value="SINGLE" selected>SINGLE</option>
	    <option value="MARRIED">MARRIED</option>
	  </select>
	  <select id="P52_GENDER" name="P52_GENDER" required>
	    <option value="M" selected>MALE</option>
	    <option value="F">FEMALE</option>
	  </select>
	</form>`
	pf := ParsePersonalPrefill(page)
	for _, locked := range []string{"P52_MARITAL_STATUS", "P52_UIN", "P52_MOTHER_NAME"} {
		found := false
		for _, r := range pf.Readonly {
			if r == locked {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s should be readonly, got %v", locked, pf.Readonly)
		}
	}
	for _, editable := range []string{"P52_FULL_NAME", "P52_FATHER_HUSBAND_NAME", "P52_GENDER"} {
		for _, r := range pf.Readonly {
			if r == editable {
				t.Errorf("%s must stay editable", editable)
			}
		}
	}
	req := map[string]bool{}
	for _, k := range pf.Required {
		req[k] = true
	}
	if !req["P52_FULL_NAME"] || !req["P52_GENDER"] {
		t.Errorf("required wrong: %v", pf.Required)
	}
	if req["P52_PLACE_OF_BIRTH"] {
		t.Error("place of birth must not be invented as required")
	}
	if pf.Values["P52_FULL_NAME"] != "TEST APPLICANT" || pf.Values["P52_MARITAL_STATUS"] != "SINGLE" {
		t.Errorf("values wrong: %v", pf.Values)
	}
	if pf.Aksa.FullName != "TEST APPLICANT" {
		t.Errorf("aksa = %q", pf.Aksa.FullName)
	}

	floor := ParsePersonalPrefill(
		`<form id="wwvFlowForm"><input id="P52_MOTHER_NAME" name="P52_MOTHER_NAME" value="X">` +
			`<input id="P52_UIN" name="P52_UIN" value="Y"></form>`)
	for _, k := range []string{"P52_MOTHER_NAME", "P52_UIN"} {
		found := false
		for _, r := range floor.Readonly {
			if r == k {
				found = true
			}
		}
		if !found {
			t.Errorf("floor readonly missing %s: %v", k, floor.Readonly)
		}
	}
	empty := ParsePersonalPrefill(`<form id="wwvFlowForm"></form>`)
	if _, ok := empty.Values["P52_MARITAL_STATUS"]; ok {
		t.Error("unrendered field must be absent, not blank")
	}
	if len(empty.Required) != 0 {
		t.Errorf("empty page required = %v", empty.Required)
	}
}

func TestAddressItems_EmptyEmitsNoBlanks(t *testing.T) {
	// test_kyc_pages.test_no_builder_anywhere_emits_a_blank_value
	for k, v := range AddressItems(AddressAnswers{MailingDiffers: nil}) {
		if strings.TrimSpace(v) == "" {
			t.Errorf("address builder must not emit blank %s=%q", k, v)
		}
	}
}

func TestAddressItems_UnknownMailingDoesNotCopyAddressOrCity(t *testing.T) {
	// test_kyc_pages.test_an_unknown_mailing_differs_does_not_copy_the_permanent_address
	// (province fallback when mailing is unknown still mirrors personal.py::address_items
	// `mailing_province or answers.permanent_province` — keep that source rule).
	unknown := AddressItems(AddressAnswers{
		PermanentAddress: "House 1", PermanentCity: "0179", PermanentProvince: "02",
	})
	if unknown["P52_PERMANENT_ADDRESS"] != "House 1" {
		t.Errorf("permanent should travel: %v", unknown)
	}
	for _, mailing := range []string{"P52_CURRENT_MAILING_ADDRESS", "P52_CURRENT_MAILING_CITY"} {
		if _, ok := unknown[mailing]; ok {
			t.Errorf("%s must not be copied when mailing_differs is unknown", mailing)
		}
	}
}

func TestAdvanceURL_HonoursCallerOnlyWhenStepMatches(t *testing.T) {
	// Caller URL names step 2 -> honoured verbatim.
	u := "/x?p52_uin=42&p52_current_step=2&session=S"
	if got := AdvanceURL(u, PersonalPage, "p52", "42", "S", "2"); got != u {
		t.Errorf("matching step should be honoured: %q", got)
	}
	// Caller URL names step 1 (or none) while we want 2 -> rebuild explicit.
	got := AdvanceURL("/x?p52_current_step=1", PersonalPage, "p52", "42", "S", "2")
	if got == "/x?p52_current_step=1" {
		t.Fatal("mismatched step must be rebuilt, not followed")
	}
	for _, want := range []string{"p52_current_step=2", "p52_uin=42", "session=S", PersonalPage} {
		if !containsStr(got, want) {
			t.Errorf("rebuilt url %q missing %q", got, want)
		}
	}
	// Case-insensitive param name (CGP uses both cases).
	uc := "/x?P52_CURRENT_STEP=2&p52_uin=42&session=S"
	if got := AdvanceURL(uc, PersonalPage, "p52", "42", "S", "2"); got != uc {
		t.Errorf("uppercase param should still be honoured: %q", got)
	}
}

func containsStr(hay, needle string) bool {
	return len(hay) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(hay); i++ {
			if hay[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}

// --- flow driver -----------------------------------------------------------

type fakePersonalSession struct {
	submits     []SubmitSpec
	deriveSet   map[string]string
	deriveRead  []string
	deriveOut   map[string]string
	deriveErr   error
	deriveCalls int
}

func (f *fakePersonalSession) Get(context.Context, string) (string, error) { return "", nil }
func (f *fakePersonalSession) Submit(_ context.Context, s SubmitSpec) (SubmitResult, error) {
	f.submits = append(f.submits, s)
	return SubmitResult{OK: true}, nil
}
func (f *fakePersonalSession) ReadLiveValue(context.Context, string, map[string]string, string) (string, error) {
	return "", nil
}
func (f *fakePersonalSession) DeriveValues(_ context.Context, _ string, set map[string]string, read []string) (map[string]string, error) {
	f.deriveCalls++
	f.deriveSet, f.deriveRead = set, read
	return f.deriveOut, f.deriveErr
}
func (f *fakePersonalSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]PageSchemaItem, error) {
	return nil, nil
}
func (f *fakePersonalSession) ReadPagePrompts(context.Context, string, []string, map[string]string) (map[string]*PagePrompt, error) {
	return nil, nil
}
func (f *fakePersonalSession) ReadDomDiagnostics(context.Context, string, []string, map[string]string) (map[string]DomDiagnostic, error) {
	return nil, nil
}

func TestPersonalFlow_SubmitAddress_ResolvesProvinceAndSendsStep(t *testing.T) {
	fs := &fakePersonalSession{deriveOut: map[string]string{"P52_PERMANENT_PROVINCE_CODE": "02"}}
	flow := PersonalFlow{S: fs, ProvinceCache: NewProvinceCache()}
	yes := true
	_, err := flow.SubmitAddress(context.Background(), "42101", "S1", AddressAnswers{
		PermanentAddress: "1 Main St", PermanentCity: "0332", MailingDiffers: &yes,
		MailingAddress: "9 Rd", MailingCity: "0133", MailingProvince: "04",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.submits) != 1 {
		t.Fatalf("want 1 submit, got %d", len(fs.submits))
	}
	sp := fs.submits[0]
	if sp.Request != "Proceed_mobile" || sp.Items["P52_CURRENT_STEP"] != "2" {
		t.Errorf("bad submit: %+v", sp)
	}
	if sp.Items["P52_PERMANENT_PROVINCE_CODE"] != "02" {
		t.Errorf("derived permanent province not applied: %v", sp.Items)
	}
	// Second call for the same city must hit the cache (no second derive).
	flow.SubmitAddress(context.Background(), "42101", "S1", AddressAnswers{PermanentAddress: "1 Main St", PermanentCity: "0332"})
	if fs.deriveCalls != 1 {
		t.Errorf("province cache should prevent a second derive, got %d calls", fs.deriveCalls)
	}
}

// 2026-12-09, application b4931fa1: the province read came back empty and the city
// went quietly, so no province reached CDC. A city with no province now goes with
// its change, and the submit waits for CDC's action; a known province goes as before.
func TestPersonalFlow_SubmitAddress_CityWithoutProvinceFiresItsChange(t *testing.T) {
	yes := true
	answers := AddressAnswers{MailingDiffers: &yes, MailingAddress: "9 Rd", MailingCity: "0332"}

	fs := &fakePersonalSession{} // CDC gave nothing
	if _, err := (PersonalFlow{S: fs}).SubmitAddress(context.Background(), "42101", "S1", answers); err != nil {
		t.Fatal(err)
	}
	sp := fs.submits[0]
	if !reflect.DeepEqual(sp.FireChangeFor, []string{"P52_CURRENT_STEP", "P52_CURRENT_MAILING_CITY"}) || !sp.AwaitChangeRequests {
		t.Fatalf("fire %v, await %v", sp.FireChangeFor, sp.AwaitChangeRequests)
	}
	if _, sent := sp.Items["P52_CURRENT_MAILING_PROVINCE_CODE"]; sent {
		t.Fatalf("a province nobody gave was sent: %v", sp.Items)
	}

	fs = &fakePersonalSession{deriveOut: map[string]string{"P52_CURRENT_MAILING_PROVINCE_CODE": "02"}}
	if _, err := (PersonalFlow{S: fs}).SubmitAddress(context.Background(), "42101", "S1", answers); err != nil {
		t.Fatal(err)
	}
	sp = fs.submits[0]
	if sp.Items["P52_CURRENT_MAILING_PROVINCE_CODE"] != "02" || !reflect.DeepEqual(sp.FireChangeFor, []string{"P52_CURRENT_STEP"}) || sp.AwaitChangeRequests {
		t.Fatalf("items %v, fire %v, await %v", sp.Items, sp.FireChangeFor, sp.AwaitChangeRequests)
	}
}

func TestPersonalFlow_SubmitPersonalDetails(t *testing.T) {
	fs := &fakePersonalSession{}
	flow := PersonalFlow{S: fs}
	_, err := flow.SubmitPersonalDetails(context.Background(), "42101", "S1", PersonalDetailsAnswers{FullName: "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	if fs.submits[0].Request != "Next_Personal" || fs.submits[0].Items["P52_FULL_NAME"] != "Ada" {
		t.Errorf("bad personal submit: %+v", fs.submits[0])
	}
}
