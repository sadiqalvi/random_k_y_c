package cgp

import (
	"context"
	"testing"
	"time"
)

// Step 1's items as CDC rendered them live on 2026-09-27 for a cleared Normal
// account (values kept, personal data left out).
const liveStep1Normal = `<input type="hidden" id="P50_ACC_TYPE_CODE" name="P50_ACC_TYPE_CODE" value="NOR">` +
	`<input type="hidden" id="P50_NADRA_VERIFIED_1" name="P50_NADRA_VERIFIED_1" value="Y">` +
	`<input type="hidden" id="P50_NADRA_VERIFIED_VAL" name="P50_NADRA_VERIFIED_VAL" value="Biometric Verified Successfully">` +
	`<input type="text" id="P50_UIN_DATE_OF_ISSUE" name="P50_UIN_DATE_OF_ISSUE" class="datepicker apex-item-text apex-item-datepicker" value="10/03/2026" size="30">` +
	`<input type="hidden" id="P50_BIO_CHECK" name="P50_BIO_CHECK" value="disabled">` +
	`<input type="hidden" id="P50_BIO_CHECK_NADRA_TABLE" name="P50_BIO_CHECK_NADRA_TABLE" value="disabled">`

func TestParseIdentityState_Step1Items(t *testing.T) {
	vs := ParseIdentityState(liveStep1Normal)
	if !vs.IsNormal() || vs.IsSahulat() || vs.AccountType != "NOR" {
		t.Fatalf("account type: %q", vs.AccountType)
	}
	if !vs.IssueDateRendered || vs.IssueDate != "10/03/2026" || !vs.IssueDateLocked || !vs.IssueDateVerified() || vs.IssueDateNeeded() {
		t.Fatalf("date: %+v", vs)
	}
	if !vs.Step1Done() {
		t.Fatal("liveness verified: step 1 done")
	}
}

func TestStep1Done_ByAccountType(t *testing.T) {
	n := "N"
	fresh := `<input type="hidden" id="P50_NADRA_VERIFIED_1" value="` + n + `">` +
		`<input type="text" id="P50_UIN_DATE_OF_ISSUE" value="">`
	for _, tc := range []struct {
		name, page string
		done, need bool
	}{
		{"asn fresh", `<input type="hidden" id="P50_ACC_TYPE_CODE" value="ASN">` + fresh, false, true},
		{"nor fresh", `<input type="hidden" id="P50_ACC_TYPE_CODE" value="NOR">` + fresh, false, true},
		{"asn date locked", `<input type="hidden" id="P50_ACC_TYPE_CODE" value="ASN"><input type="hidden" id="P50_NADRA_VERIFIED_1" value="N">` +
			`<input type="text" id="P50_UIN_DATE_OF_ISSUE" value="10/03/2020"><input type="hidden" id="P50_BIO_CHECK_NADRA_TABLE" value="disabled">`, true, false},
		{"nor date locked, no liveness", `<input type="hidden" id="P50_ACC_TYPE_CODE" value="NOR"><input type="hidden" id="P50_NADRA_VERIFIED_1" value="N">` +
			`<input type="text" id="P50_UIN_DATE_OF_ISSUE" value="10/03/2020"><input type="hidden" id="P50_BIO_CHECK_NADRA_TABLE" value="disabled">`, false, false},
	} {
		vs := ParseIdentityState(tc.page)
		if vs.Step1Done() != tc.done || vs.IssueDateNeeded() != tc.need {
			t.Errorf("%s: done=%v need=%v", tc.name, vs.Step1Done(), vs.IssueDateNeeded())
		}
	}
}

func TestMergeStates_KeepsStep1FromSubStep1(t *testing.T) {
	step1 := ParseIdentityState(liveStep1Normal)
	step2 := ParseIdentityState(`<input type="hidden" id="P50_EMAIL_VERIFIED" value="Y">`)
	m := MergeStates([]VerificationState{step2, step1})
	if m.IssueDate != "10/03/2026" || !m.IssueDateLocked || m.AccountType != "NOR" {
		t.Fatalf("merged: %+v", m)
	}
}

// BIO_Next's redirect: the August capture of a cleared account used APEX's f?p form.
func TestRedirectStep(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"https://cgp.cdcaccess.com.pk/cdc/f?p=101:50:1234567890123::NO::p50_uin,p50_current_step:4210100000011,2", "2"},
		{"https://www.asaanconnect.com/cdc/f?p=101%3A50%3A123%3A%3ANO%3A%3AP50_UIN%2CP50_CURRENT_STEP%3A42101%2C1", "1"},
		{"/cdc/cgp/r/centralized-gateway-portal/profile-validation?p50_uin=42101&p50_current_step=3&session=1", "3"},
		{"/cdc/cgp/r/centralized-gateway-portal/home?session=1", ""},
		{"", ""},
	} {
		if got := RedirectStep(SubmitResult{Redirect: tc.url}); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.url, got, tc.want)
		}
	}
	if cleared, known := Step1Cleared(SubmitResult{NextQuery: map[string]string{"p50_current_step": "2"}}); !cleared || !known {
		t.Error("step 2 in the query clears step 1")
	}
	if cleared, known := Step1Cleared(SubmitResult{Redirect: "/cdc/cgp/r/centralized-gateway-portal/home"}); cleared || known {
		t.Error("no step named: unknown, not cleared")
	}
}

func TestParseIssueDate(t *testing.T) {
	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{"2020-03-10": "10/03/2020", " 10/03/2020 ": "10/03/2020", "27/09/2026": "27/09/2026"} {
		if got, err := ParseIssueDate(in, now); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "31/02/2020", "2026-12-01", "10-03-2020", "March 2020"} {
		if _, err := ParseIssueDate(bad, now); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestMessageKinds(t *testing.T) {
	if !IssueDateMentioned("Date of Issuance does not match") || !IssueDateMentioned("Invalid issue date") {
		t.Error("date messages")
	}
	if IssueDateMentioned("Please update your liveness from CDC Access app") {
		t.Error("'update' is not about the date")
	}
	if !LivenessMentioned("Please update your liveness from CDC Access app") {
		t.Error("liveness message")
	}
}

// CDC's answer to the date (CDC_PROTECTED I1): "CNIC Verified Successfully" is the
// date accepted; "Not Verified" never is (live 2026-11-13).
func TestCNICVerified(t *testing.T) {
	for _, m := range []string{"CNIC Verified Successfully", "cnic verified successfully."} {
		if !CNICVerified(m) {
			t.Errorf("%q should read as verified", m)
		}
	}
	for _, m := range []string{"", "Not Verified", "CNIC Not Verified", "Email Verified Successfully", "OTP has been sent to your registered Email and M obile number"} {
		if CNICVerified(m) {
			t.Errorf("%q must not read as CNIC verified", m)
		}
	}
}

// Step 1's forward button, under either of the map's names (CDC_PROTECTED I1, I11).
func TestNoStep1Next(t *testing.T) {
	date := `<input type="text" id="P50_UIN_DATE_OF_ISSUE" value="10/03/2020">`
	for _, tc := range []struct {
		page string
		want bool
	}{
		{date, true},
		{date + `<button onclick="apex.submit({request:'Proceed_Biometric'});">`, false},
		{date + `<button onclick="apex.submit({request:&#x27;BIO_Next&#x27;});">`, false},
		{`<input type="hidden" id="P50_NADRA_VERIFIED_1" value="N">`, false}, // not a step-1 render
	} {
		if got := ParseIdentityState(tc.page).NoStep1Next; got != tc.want {
			t.Errorf("%q: NoStep1Next=%v, want %v", tc.page, got, tc.want)
		}
	}
}

// Live 2026-11-13 (cdc-walk -probe-change): CDC's handler on the mobile number
// checks it and submits the page; "Generate OTP" appears only after. The number is
// submitted on its own (ChangeOnly, no request); the send and the code verify then
// change nothing on the number.
func TestMobileStepOrder(t *testing.T) {
	ctx := context.Background()
	c := IdentityContext{CNIC: "4210100000011", Instance: "1", CurrentStep: StepMobile}
	s := &fakeSession{}
	_, _ = (IdentityFlow{S: s}).SubmitMobileNumber(ctx, c, "03001234567")
	if len(s.submits) != 1 || !s.submits[0].ChangeOnly || s.submits[0].Request != "" || len(s.submits[0].FireChangeFor) != 1 || s.submits[0].FireChangeFor[0] != "P50_MOBILE_NUMBER" {
		t.Fatalf("number submit: %+v", s.submits)
	}
	for name, call := range map[string]func(IdentityFlow){
		"send":   func(f IdentityFlow) { _, _ = f.SendSMSOTP(ctx, c, "03001234567", OwnerSelf, "", "", false) },
		"verify": func(f IdentityFlow) { _, _ = f.VerifySMSOTP(ctx, c, "03001234567", "222222", "", "", "", false) },
	} {
		s := &fakeSession{}
		call(IdentityFlow{S: s})
		// Neither changes the number again. The verify chooses the owner with its
		// change event: CDC draws Belongs To beside the code box (2026-11-18).
		want := 0
		if name == "verify" {
			want = 1
		}
		if len(s.submits) != 1 || len(s.submits[0].FireChangeFor) != want || s.submits[0].ChangeOnly || (want == 1 && s.submits[0].FireChangeFor[0] != "P50_BELONG_TO") {
			t.Errorf("%s: %+v", name, s.submits)
		}
	}
}
