package steps

import "testing"

// The same agreement read right after a resend and later must hash the same.
func TestConsentTextIgnoresCodeSentBanner(t *testing.T) {
	after := "Skip to Main Content breadcrumb OTPs have been sent to your registered Email and Mobile number Main New User Sign Up I have read, understood and agreed to the CDC Centralized Gateway Portal Terms and Conditions Register"
	later := "Skip to Main Content breadcrumb Main New User Sign Up I have read, understood and agreed to the CDC Centralized Gateway Portal Terms and Conditions Register"
	if consentText(after) != consentText(later) {
		t.Fatalf("%q\n!=\n%q", consentText(after), consentText(later))
	}
}

func TestConsentTextKeepsAgreement(t *testing.T) {
	in := "OTP has been sent to your registered email. I have read, understood and agreed to the CDC Terms and Conditions"
	if got := consentText(in); got != "I have read, understood and agreed to the CDC Terms and Conditions" {
		t.Fatalf("got %q", got)
	}
}

func TestConsentTextCDCTypo(t *testing.T) {
	if got := consentText("OTP has been sent to your registered Email and M obile number I agree"); got != "I agree" {
		t.Fatalf("got %q", got)
	}
}

// Page 66's version is its agreement sentence: the header CDC adds for a
// signed-in session (the applicant's digits, Change Password) must not change it.
func TestRegistrationAgreementIgnoresPageHeader(t *testing.T) {
	plain := "Skip to Main Content Main New User Sign Up Email OTP Resend OTP I have read, understood and agreed to the CDC Centralized Gateway Portal Terms and Conditions Register Cancel Glossary"
	header := "Skip to Main Content Main New User Sign Up 4210100000011 Email OTP Resend OTP I have read, understood and agreed to the CDC Centralized Gateway Portal Terms and Conditions Register Cancel Glossary ---Change PasswordSign Out"
	want := "I have read, understood and agreed to the CDC Centralized Gateway Portal Terms and Conditions"
	if a, b := pageConsentText("66", plain), pageConsentText("66", header); a != want || b != want {
		t.Fatalf("%q / %q", a, b)
	}
	if got := pageConsentText("86", "Declaration text 1234"); got != "Declaration text 1234" {
		t.Fatalf("other pages keep their full text: %q", got)
	}
}
