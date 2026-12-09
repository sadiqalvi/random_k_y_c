package cgp

import (
	"context"
	"strings"
)

// CDC's "Forgot Password?" — page 94 (cgp-reset-password), linked from the
// sign-in page. One page, two buttons (captured live 2026-09-27 with a CNIC that
// has no CDC account, so no code went to anyone and no password changed):
//
//	P94_USER (CNIC) + "Generate OTP"   request GenerateOTP: CDC sends one code to
//	                                   the email and one to the mobile number
//	                                   registered on the account
//	    unknown CNIC:   "User Does Not Exist" (pageItem P94_USER)
//	    not 13 digits:  "The CNIC/NICOP must be of 13 digits"
//	    (a second button, shown only at phone width, fires GenerateOTP_1; at the
//	    desktop width we render CDC answers it "Invalid Request")
//
//	P94_EMAIL_OTP + P94_SMS_OTP + P94_PWD + P94_PWD_2 + "Reset Password"
//	                                   request Submit
//	    wrong code:        "Entered OTP is incorrect. Kindly Provide Valid OTP"
//	                       (on P94_EMAIL_OTP and/or P94_SMS_OTP)
//	    passwords differ:  "Confirmation password does not match with the password."
//
// Both codes are checked against the CNIC, so the page must still hold it; Reset
// runs on the render Generate OTP left in the tab (the page URL carries clear=94,
// so rendering it again would wipe what CDC filled in). Read live 2026-11-13 (the
// owner's test account, through the hosted page): Generate OTP answers "OTP has
// been sent to your registered Email and M obile number" and stays on page 94;
// Reset Password answers "Password has been Reset Successfully." and moves to
// the sign-in page, which the live session reports as an ended session. A reset
// still counts as done only once signing in with the new password works (the
// caller checks that, in a tab of its own: known-issues #369).
const ResetPasswordPage = "/cdc/cgp/r/centralized-gateway-portal/cgp-reset-password"

// ResetPasswordURL is page 94's bare GET (what "Forgot Password?" opens; CDC
// starts a session for it). No personal data.
func ResetPasswordURL() string { return ResetPasswordPage + "?clear=94" }

// PasswordResetFlow drives page 94 over an un-authenticated Session (the
// browser's own context, like registration).
type PasswordResetFlow struct{ S Session }

// SendCodes presses "Generate OTP" for cnic: CDC sends a code to the account's
// email and one to its mobile. A CNIC without a CDC account is CDC's
// ValidationError "User Does Not Exist".
func (f PasswordResetFlow) SendCodes(ctx context.Context, cnic string) (SubmitResult, error) {
	cnic = Digits(cnic)
	if len(cnic) != 13 {
		return SubmitResult{}, NewValidationError("94", "GenerateOTP", []string{"The CNIC/NICOP must be of 13 digits"})
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: ResetPasswordURL(), PageID: "94", Request: "GenerateOTP",
		Items: map[string]string{"P94_USER": cnic}, ExpectRedirect: true,
	})
}

// Reset presses "Reset Password" with both codes and the new password (typed
// twice, as the page asks). onPage: submit on the render Generate OTP left in the
// tab (the normal case); false renders page 94 afresh (the window was lost) and
// lets CDC check the codes against the CNIC again. The password must already meet
// CDC's policy (ValidatePassword); it is never logged.
func (f PasswordResetFlow) Reset(ctx context.Context, cnic, emailOTP, smsOTP, password, confirm string, onPage bool) (SubmitResult, error) {
	emailCode, smsCode := strings.TrimSpace(emailOTP), strings.TrimSpace(smsOTP)
	if emailCode == "" || smsCode == "" {
		return SubmitResult{}, NewValidationError("94", "Submit",
			[]string{"enter both codes: the one CDC emailed and the one it sent by SMS"})
	}
	if password != confirm {
		return SubmitResult{}, NewValidationError("94", "Submit",
			[]string{"Confirmation password does not match with the password."})
	}
	if err := ValidatePassword(password); err != nil {
		return SubmitResult{}, err
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: ResetPasswordURL(), PageID: "94", Request: "Submit",
		Items: map[string]string{
			"P94_USER":      Digits(cnic),
			"P94_EMAIL_OTP": emailCode,
			"P94_SMS_OTP":   smsCode,
			"P94_PWD":       password,
			"P94_PWD_2":     confirm,
		},
		ExpectRedirect: true,
		SkipNavigate:   onPage,
		RequireItem:    "P94_EMAIL_OTP",
	})
}

// NoCDCAccount reports CDC's answer for a CNIC without a CDC account.
func NoCDCAccount(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "does not exist")
}
