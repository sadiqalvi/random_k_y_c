package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Forgot Password — CDC page 94 (steps.PasswordReset), for an applicant whose
// CDC account exists but who no longer knows its password:
//
//	POST .../forgot-password          CDC sends a code to the account's email and
//	                                  one to its mobile ("Generate OTP")
//	POST .../forgot-password/resend   new codes (CDC allows one request per 30 s)
//	POST .../forgot-password/reset    {"email_otp","sms_otp","new_password",
//	                                   "confirm_password"} -> "Reset Password",
//	                                  then a sign-in with the new password proves it
//	POST .../forgot-password/cancel   close the reset page
//
// Each answers 202 {"job_id"}; the job's result says what comes next ("reset",
// then "sign_in": sign in with the new password, POST .../credentials/link).
// Registration and sign-in are untouched: this is its own job step and window.
const forgotPasswordStep = "password_reset"

func (s *Server) enqueueForgotPassword(w http.ResponseWriter, r *http.Request) {
	s.enqueueNamedStep(w, r, forgotPasswordStep, []byte(`{"sub_step":"send_codes"}`))
}

func (s *Server) enqueueForgotPasswordResend(w http.ResponseWriter, r *http.Request) {
	s.enqueueNamedStep(w, r, forgotPasswordStep, []byte(`{"sub_step":"resend"}`))
}

func (s *Server) enqueueForgotPasswordCancel(w http.ResponseWriter, r *http.Request) {
	s.enqueueNamedStep(w, r, forgotPasswordStep, []byte(`{"sub_step":"cancel"}`))
}

type forgotPasswordResetReq struct {
	EmailOTP        string `json:"email_otp"`
	SMSOTP          string `json:"sms_otp"`
	NewPassword     string `json:"new_password"`
	Password        string `json:"password"` // alias of new_password
	ConfirmPassword string `json:"confirm_password"`
}

// enqueueForgotPasswordReset checks what can be checked here — both codes, the
// new password typed twice the same, CDC's password policy — so a mistake is a 422
// at once instead of a failed job. The new password is parked in the vault like
// every other password (never stored in the job); confirm_password is not kept.
func (s *Server) enqueueForgotPasswordReset(w http.ResponseWriter, r *http.Request) {
	raw, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	var req forgotPasswordResetReq
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "PYPSX-2401", "invalid body")
		return
	}
	pw := req.NewPassword
	if pw == "" {
		pw = req.Password
	}
	switch {
	case strings.TrimSpace(req.EmailOTP) == "" || strings.TrimSpace(req.SMSOTP) == "":
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413",
			"email_otp and sms_otp are required: the code CDC emailed and the code it sent by SMS")
		return
	case pw == "":
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "new_password required")
		return
	case req.ConfirmPassword == "":
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "confirm_password required (the new password typed a second time)")
		return
	case pw != req.ConfirmPassword:
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2421", "the two passwords do not match")
		return
	}
	if err := cgp.ValidatePassword(pw); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2420", err.Error()+
			" (CDC policy: 8-16 characters, at least 1 uppercase and 1 lowercase letter, 2 digits and 1 special character)")
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"sub_step": "reset", "email_otp": strings.TrimSpace(req.EmailOTP),
		"sms_otp": strings.TrimSpace(req.SMSOTP), "password": pw,
	})
	s.enqueueNamedStep(w, r, forgotPasswordStep, payload)
}
