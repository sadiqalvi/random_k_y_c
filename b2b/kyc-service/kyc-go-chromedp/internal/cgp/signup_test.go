package cgp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		pass  string
		valid bool
		desc  string
	}{
		{"TestPass@CDC12", true, "valid compliant password"},
		{"Strong#123", true, "valid 10 chars with 3 digits and special"},
		{"Short1!", false, "too short (< 8 chars)"},
		{"ToolongPassword123456789!@", false, "too long (> 16 chars)"},
		{"nouppercase12!", false, "missing uppercase"},
		{"NOLOWERCASE12!", false, "missing lowercase"},
		{"NoDigitsHere!@", false, "missing digits"},
		{"OnlyOneDigit1!", false, "only 1 digit (needs >= 2)"},
		{"NoSpecialChar12", false, "missing special character"},
	}

	for _, tc := range cases {
		err := ValidatePassword(tc.pass)
		if tc.valid && err != nil {
			t.Errorf("%s (%q): expected valid, got error: %v", tc.desc, tc.pass, err)
		} else if !tc.valid && err == nil {
			t.Errorf("%s (%q): expected error, got nil", tc.desc, tc.pass)
		}
	}
}

func TestSignupContext_URLs(t *testing.T) {
	sc := SignupContext{
		CNIC:             "4210100000011",
		Email:            "applicant@example.com",
		Mobile:           "03001234567",
		IntermediaryCode: "A5YQC6H0LH1IW",
		Instance:         "987654",
		PXID:             "px123",
	}

	first := sc.firstURL()
	for _, want := range []string{"p63_code=A5YQC6H0LH1IW", "63pxid=px123", "session=987654", Signup1} {
		if !strings.Contains(first, want) {
			t.Errorf("firstURL %q missing %q", first, want)
		}
	}

	p65URL := sc.pageURL(Signup2, "p65")
	for _, want := range []string{"p65_user=4210100000011", "p65_email=applicant%40example.com", "p65_mobile=03001234567", "65pxid=px123", Signup2} {
		if !strings.Contains(p65URL, want) {
			t.Errorf("pageURL(p65) %q missing %q", p65URL, want)
		}
	}

	// Query decoding into context
	q := map[string]string{
		"p65_user":   "4210100000011",
		"p65_email":  "test%2Balias%40example.com",
		"p65_mobile": "03009999999",
		"p65_code":   "CODE123",
		"session":    "SESS99",
		"65pxid":     "PX65",
	}
	next := SignupContextFromQuery(q, "p65", sc)
	if next.Email != "test+alias@example.com" {
		t.Errorf("email not unescaped properly: %q", next.Email)
	}
	if next.Instance != "SESS99" || next.PXID != "PX65" || next.Mobile != "03009999999" {
		t.Errorf("SignupContextFromQuery mismatch: %+v", next)
	}
}

func TestSignupFlow_SubmitIdentity_UserAlreadyExist(t *testing.T) {
	// Rejection from CDC page 63 when user already exists
	fs := &fakeSession{
		result: SubmitResult{
			OK:       true,
			Redirect: "/cdc/cgp/r/centralized-gateway-portal/signup-1?notification_msg=User%20Already%20Exist",
			NextQuery: map[string]string{
				"notification_msg": "User Already Exist",
			},
		},
	}
	flow := SignupFlow{S: fs}
	sc := SignupContext{
		CNIC:             "4210100000011",
		Email:            "test@example.com",
		Mobile:           "03001234567",
		IntermediaryCode: "A5YQC6H0LH1IW",
	}

	_, err := flow.SubmitIdentity(context.Background(), sc)
	if err == nil {
		t.Fatal("expected error on duplicate CNIC, got nil")
	}

	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected *ValidationError, got %T: %v", err, err)
	}
	if !strings.Contains(ve.Message, "User Already Exist") {
		t.Errorf("expected 'User Already Exist' in error, got: %q", ve.Message)
	}
}

func TestSignupFlow_SubmitIdentity_Success(t *testing.T) {
	fs := &fakeSession{
		result: SubmitResult{
			OK:       true,
			Redirect: "/cdc/cgp/r/centralized-gateway-portal/signup-2?p65_user=4210100000011&p65_code=A5YQC6H0LH1IW",
			NextQuery: map[string]string{
				"p65_user": "4210100000011",
				"p65_code": "A5YQC6H0LH1IW",
				"session":  "SESS42",
				"65pxid":   "PXID65",
			},
		},
	}
	flow := SignupFlow{S: fs}
	sc := SignupContext{
		CNIC:             "4210100000011",
		Email:            "test@example.com",
		Mobile:           "03001234567",
		IntermediaryCode: "A5YQC6H0LH1IW",
	}

	nextSC, err := flow.SubmitIdentity(context.Background(), sc)
	if err != nil {
		t.Fatalf("SubmitIdentity failed: %v", err)
	}
	if nextSC.Instance != "SESS42" || nextSC.PXID != "PXID65" {
		t.Errorf("unexpected next context: %+v", nextSC)
	}
	if len(fs.submits) != 1 {
		t.Fatalf("expected 1 submit, got %d", len(fs.submits))
	}
	sub := fs.submits[0]
	if sub.PageID != "63" || sub.Request != "Next" || sub.Items["P63_USER"] != "4210100000011" {
		t.Errorf("unexpected submit spec: %+v", sub)
	}
}

func TestSignupFlow_SubmitPassword_Success(t *testing.T) {
	fs := &fakeSession{
		result: SubmitResult{
			OK:             true,
			Redirect:       "/cdc/cgp/r/centralized-gateway-portal/signup-3?p66_user=4210100000011",
			SuccessMessage: "OTP has been sent to your registered Email and Mobile number",
			NextQuery: map[string]string{
				"p66_user": "4210100000011",
				"session":  "SESS42",
				"66pxid":   "PXID66",
			},
		},
	}
	flow := SignupFlow{S: fs}
	sc := SignupContext{
		CNIC:             "4210100000011",
		Email:            "test@example.com",
		Mobile:           "03001234567",
		IntermediaryCode: "A5YQC6H0LH1IW",
		Instance:         "SESS42",
	}

	nextSC, err := flow.SubmitPassword(context.Background(), sc, "Valid@Pass123")
	if err != nil {
		t.Fatalf("SubmitPassword failed: %v", err)
	}
	if nextSC.PXID != "PXID66" {
		t.Errorf("unexpected next context: %+v", nextSC)
	}
	sub := fs.submits[0]
	if sub.PageID != "65" || sub.Request != "Next" || sub.Items["P65_PWD"] != "Valid@Pass123" {
		t.Errorf("unexpected submit spec: %+v", sub)
	}
}

func TestSignupFlow_Register_GuardsAndSkipNavigate(t *testing.T) {
	fs := &fakeSession{
		result: SubmitResult{
			OK:       true,
			Redirect: "/cdc/cgp/r/centralized-gateway-portal/login",
		},
	}
	flow := SignupFlow{S: fs}
	sc := SignupContext{CNIC: "4210100000011"}

	// 1. Not agreed -> rejected locally
	_, err := flow.Register(context.Background(), sc, "123456", "654321", false)
	if err == nil {
		t.Fatal("expected error when agreed=false, got nil")
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit when agreement not accepted")
	}

	// 2. Either code missing -> rejected locally (CDC checks both)
	for _, c := range [][2]string{{"  ", "654321"}, {"123456", ""}} {
		_, err = flow.Register(context.Background(), sc, c[0], c[1], true)
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("expected a ValidationError for codes %q, got %v", c, err)
		}
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit unless both codes are given")
	}

	// 3. Valid Register -> submits with SkipNavigate and RequireItem
	res, err := flow.Register(context.Background(), sc, "111111", "654321", true)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if !res.OK {
		t.Errorf("expected OK result, got %+v", res)
	}
	if len(fs.submits) != 1 {
		t.Fatalf("expected 1 submit, got %d", len(fs.submits))
	}
	sub := fs.submits[0]
	if !sub.SkipNavigate || sub.RequireItem != "P66_OTP" {
		t.Errorf("expected SkipNavigate and RequireItem=P66_OTP, got %+v", sub)
	}
	if sub.Items["P66_OTP"] != "111111" || sub.Items["P66_OTP_SMS"] != "654321" || sub.Items["P66_AGREEMENT"] != "Y" {
		t.Errorf("unexpected items in Register: %+v", sub.Items)
	}
}
