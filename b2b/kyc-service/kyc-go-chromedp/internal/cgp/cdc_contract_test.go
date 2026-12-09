package cgp

import (
	"context"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// CDC contract tests (docs/CDC_PROTECTED.md). Each pins how pyPSX talks to CDC's
// portal: the page, the button (APEX request), the fields it fills and the CDC
// message it expects. These were read live from CDC; change them only when CDC
// changes its portal, and update docs/CDC_PROTECTED.md with the date it was read.
// No test here contacts CDC: a recording session captures what would be sent.

type contractCase struct {
	name    string
	run     func(*fakeSession)
	page    string
	request string
	items   []string // field names, sorted
	expect  string   // success text CDC shows ("" when a redirect is expected)
	path    string   // CDC address the request is made on
}

func contractCases() []contractCase {
	ctx := context.Background()
	sc := SignupContext{CNIC: "4210100000011", Email: "person@example.test", Mobile: "03001234567", IntermediaryCode: "00208", PXID: "px"}
	id := IdentityContext{CNIC: "4210100000011", Instance: "1", CurrentStep: StepEmail}
	return []contractCase{
		{"P1 sign-up page 63: CNIC, email, mobile", func(s *fakeSession) { _, _ = (SignupFlow{S: s}).SubmitIdentity(ctx, sc) },
			"63", "Next", []string{"P63_EMAIL", "P63_MOBILE", "P63_USER"}, "", Signup1},
		{"P2 sign-up page 65: password; Next makes CDC send both codes", func(s *fakeSession) { _, _ = (SignupFlow{S: s}).SubmitPassword(ctx, sc, "Aa12!aaaaa") },
			"65", "Next", []string{"P65_PWD", "P65_PWD_2"}, "been sent", Signup2},
		{"P3 sign-up page 66: email code in P66_OTP, SMS code in P66_OTP_SMS, agreement", func(s *fakeSession) { _, _ = (SignupFlow{S: s}).Register(ctx, sc, "111111", "222222", true) },
			"66", "Register", []string{"P66_AGREEMENT", "P66_AGREEMENT_HIDDENVALUE", "P66_OTP", "P66_OTP_SMS"}, "", Signup3},
		{"P4 sign-up page 66: Resend OTP sends new codes", func(s *fakeSession) { _, _ = (SignupFlow{S: s}).ResendOTP(ctx, sc) },
			"66", "OTP", []string{}, "been sent", Signup3},
		{"P5 page 50 step 1: CNIC issue date, Proceed_Biometric", func(s *fakeSession) { _, _ = (IdentityFlow{S: s}).ProceedStep1(ctx, id, "23/10/2020") },
			// CDC renamed step 1's button BIO_Next -> Proceed_Biometric (page 50.1 showed
			// Save_as_Draft and Proceed_Biometric, live 2026-10-28 11:17 Karachi).
			"50", "Proceed_Biometric", []string{"P50_UIN", "P50_UIN_DATE_OF_ISSUE"}, "", IdentityPage},
		{"P6 page 50: send email code", func(s *fakeSession) { _, _ = (IdentityFlow{S: s}).SendEmailOTP(ctx, id, "person@example.test") },
			"50", "EMAIL_OTP", []string{"P50_EMAIL_ADDRESS"}, "OTP has been sent", IdentityPage},
		{"P7 page 50: verify email code", func(s *fakeSession) { _, _ = (IdentityFlow{S: s}).VerifyEmailOTP(ctx, id, "111111") },
			"50", "Proceed_Email_Verification", []string{"P50_EMAIL_OTP"}, "Email Address Verified Successfully", IdentityPage},
		{"P8 page 50: send SMS code for the person's own number", func(s *fakeSession) {
			_, _ = (IdentityFlow{S: s}).SendSMSOTP(ctx, id.WithStep(StepMobile), "03001234567", "Self", "", "", false)
		}, "50", "SMS_OTP", nil, "OTP has been sent", IdentityPage},
		{"P10 page 50: Verify Mobile Number with the number, its owner and no code (50.3 without SMS_OTP; owner required, live 2026-11-13 20:35)", func(s *fakeSession) {
			_, _ = (IdentityFlow{S: s}).VerifyMobileByPMD(ctx, id.WithStep(StepMobile), "03001234567", "Self", "", "", false)
		}, "50", "Proceed_Mobile_Verification", []string{"P50_BELONG_TO", "P50_MOBILE_NUMBER"}, "", IdentityPage},
		{"P11 page 50: verify the SMS code with the number and its owner, Self too (CDC: \"Mobile Number Belongs To must be selected\", live 2026-11-13 20:53)", func(s *fakeSession) {
			_, _ = (IdentityFlow{S: s}).VerifySMSOTP(ctx, id.WithStep(StepMobile), "03001234567", "222222", "", "", "", false)
		}, "50", "Proceed_Mobile_Verification", []string{"P50_BELONG_TO", "P50_MOBILE_NUMBER", "P50_SMS_OTP"}, "Mobile Number Verified Successfully", IdentityPage},
		{"P9 page 50: IBAN", func(s *fakeSession) { _, _ = (IdentityFlow{S: s}).VerifyIBAN(ctx, id.WithStep(StepIBAN), "PK36SCBL0000001123456702", "") },
			"50", "Proceed_RAAST_Verification", []string{"P50_IBAN"}, "", IdentityPage},
	}
}

func TestCDCContractRequests(t *testing.T) {
	for _, c := range contractCases() {
		s := &fakeSession{result: SubmitResult{Redirect: "/cdc/cgp/r/centralized-gateway-portal/signup-2?p65_user=4210100000011&65pxid=px"}}
		c.run(s)
		if len(s.submits) == 0 {
			t.Errorf("%s: nothing was submitted", c.name)
			continue
		}
		got := s.submits[0]
		if got.PageID != c.page || got.Request != c.request {
			t.Errorf("%s: page %s request %s; CDC contract says page %s request %s", c.name, got.PageID, got.Request, c.page, c.request)
		}
		if c.items != nil {
			keys := make([]string, 0, len(got.Items))
			for k := range got.Items {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if !reflect.DeepEqual(keys, c.items) && !(len(keys) == 0 && len(c.items) == 0) {
				t.Errorf("%s: fields %v; CDC contract says %v", c.name, keys, c.items)
			}
		}
		if got.Expect != c.expect {
			t.Errorf("%s: expects %q; CDC contract says %q", c.name, got.Expect, c.expect)
		}
		if u, err := url.Parse(got.URL); err == nil && got.URL != "" && u.Path != c.path {
			t.Errorf("%s: address %s; CDC contract says %s", c.name, u.Path, c.path)
		}
	}
}

// P3: the email code goes in P66_OTP and the SMS code in P66_OTP_SMS, never swapped.
func TestCDCContractRegistrationCodes(t *testing.T) {
	s := &fakeSession{}
	_, _ = (SignupFlow{S: s}).Register(context.Background(), SignupContext{CNIC: "4210100000011"}, "111111", "222222", true)
	if len(s.submits) != 1 {
		t.Fatalf("submits = %d", len(s.submits))
	}
	it := s.submits[0].Items
	if it["P66_OTP"] != "111111" || it["P66_OTP_SMS"] != "222222" || it["P66_AGREEMENT"] != "Y" {
		t.Fatalf("page 66 items = %v", it)
	}
	if s.submits[0].RequireItem != "P66_OTP" {
		t.Fatal("Register must check it is still on page 66 (RequireItem P66_OTP)")
	}
}

// P10: Register on the held window must not navigate (that could send new codes
// and strand the ones the person has); a reopened window navigates to page 66.
func TestCDCContractRegisterNavigation(t *testing.T) {
	for _, reopened := range []bool{false, true} {
		s := &fakeSession{}
		_, _ = (SignupFlow{S: s}).Register(context.Background(), SignupContext{CNIC: "4210100000011", Reopened: reopened}, "1", "2", true)
		if s.submits[0].SkipNavigate == reopened {
			t.Fatalf("reopened=%v: SkipNavigate=%v", reopened, s.submits[0].SkipNavigate)
		}
	}
}

// F1-F3: formats CDC accepts.
func TestCDCContractFormats(t *testing.T) {
	now := time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)
	if got, err := ParseIssueDate("23102020", now); err != nil || got != "23/10/2020" {
		t.Fatalf("issue date goes to CDC as DD/MM/YYYY, got %q %v", got, err)
	}
	if got := NormalizeIBAN(" pk36 scbl 0000 0011 2345 6702 "); got != "PK36SCBL0000001123456702" {
		t.Fatalf("IBAN goes to CDC without spaces, upper case: %q", got)
	}
	if got := Digits("42101-0000001-1"); got != "4210100000011" || len(got) != 13 {
		t.Fatalf("CNIC goes to CDC as 13 digits: %q", got)
	}
	// F4: CDC's password policy: 8-16 characters, upper, lower, 2 digits, a symbol.
	for pw, ok := range map[string]bool{"Aa12!aaaaa": true, "Aa1!aaaaaa": false, "Aa12aaaaaa": false, "aa12!aaaaa": false, "Aa12!": false, "Aa12!aaaaaaaaaaaa": false} {
		if (ValidatePassword(pw) == nil) != ok {
			t.Fatalf("password policy changed for %q", pw)
		}
	}
	if !strings.Contains(registrationAgreement.String(), "I have read, understood and agreed to") {
		t.Fatal("page 66 agreement sentence changed")
	}
}

// F5: the IBAN goes to CDC upper case without spaces, and only a Pakistani IBAN.
func TestCDCContractPakistanIBAN(t *testing.T) {
	if got, err := CheckPakistanIBAN(" pk36 scbl 0000 0011 2345 6702 "); err != nil || got != "PK36SCBL0000001123456702" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{"PK36SCBL000000112345670", "GB82WEST12345698765432", "PK3612340000001123456702", ""} {
		if _, err := CheckPakistanIBAN(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// CDC_PROTECTED D10 and T22 (known-issues #363): page 62's request view is CDC's own link
// on a home application row's button. Built from the row when home draws it
// without the button, it must equal CDC's link byte for byte (read live,
// integrations/live-broker/captures/cgp-portal-page, session number replaced).
func TestCDCContractRequestViewLink(t *testing.T) {
	const cdc = "/cdc/cgp/r/centralized-gateway-portal/cgp-asset-class?p62_transaction_id=127953&p62_transaction_year=2026&p62_is_edit=TBR&p62_asset_class=SM&p62_intermediary_name=00208&p62_status=Approval%20Pending%20at%20Intermediary&p62_transaction_id_2=127953&p62_transaction_year_2=2026&session=1234"
	row := ApplicationRow{TranID: "2026-127953", ElementID: "00208", ElementName: "ALPHA CAPITAL (PRIVATE)  LIMITED", Status: "Approval Pending at Intermediary"}
	got, ok := RequestViewURL(row, "1234")
	if !ok || got != cdc {
		t.Fatalf("request view link\n got %s\nwant %s", got, cdc)
	}
	if ResolvePageFromURL("https://www.asaanconnect.com"+got) != "62" {
		t.Fatal("the link must open page 62")
	}
	// No link from a row that does not name its reference, broker code or status,
	// or without the session: nothing is guessed.
	for _, bad := range []ApplicationRow{
		{TranID: "127953", ElementID: "00208", Status: row.Status},
		{TranID: row.TranID, ElementID: "ALPHA CAPITAL (PRIVATE) LIMITED", Status: row.Status},
		{TranID: row.TranID, ElementID: "00208"},
	} {
		if u, ok := RequestViewURL(bad, "1234"); ok {
			t.Fatalf("built %s from %+v", u, bad)
		}
	}
	if _, ok := RequestViewURL(row, ""); ok {
		t.Fatal("no link without the session")
	}
}
