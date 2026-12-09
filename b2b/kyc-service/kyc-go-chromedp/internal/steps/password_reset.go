package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// PasswordResetStep is the job step of CDC's "Forgot Password?" (page 94).
const PasswordResetStep = "password_reset"

// resetResendGap is CDC's own wait between two "Generate OTP" presses (the page
// disables the button for 30 seconds after one).
const resetResendGap = 30 * time.Second

// PasswordReset is CDC's "Forgot Password?" (cgp/password_reset.go) as a job, for
// an applicant who has a CDC account but no longer knows the password:
//
//	send_codes   page 94 "Generate OTP" for the application's CNIC: CDC sends one
//	             code to the email and one to the mobile number on the account
//	             (resend: the same, at most once per 30 seconds)
//	reset        both codes + the new password (the API checked it was typed twice
//	             the same and meets CDC's policy) -> "Reset Password"; then signing
//	             in with the new password proves the change, and only then does the
//	             job succeed (the vault hook then replaces the saved password)
//	cancel       close the reset window
//
// It shares nothing with registration (pages 63-66) or the sign-in: its own job
// step, lane and window (keyed "reset|broker|CNIC"), and it never changes the
// application's current_page or status.
func PasswordReset(prov SignupSessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p resetPayload
		_ = json.Unmarshal(job.Payload, &p)
		subStep := strings.ToLower(strings.TrimSpace(p.SubStep))
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("password_reset: application not found")
		}
		cnic := cgp.Digits(app.CNIC)
		key := "reset|" + SessionKey(job.Tenant, cnic)

		switch subStep {
		case "send_codes", "send", "start", "generate_otp", "resend", "resend_codes", "resend_otp":
			if wait := resendWait(ctx, st, job); wait > 0 {
				return worker.Terminal(fmt.Sprintf("password_reset: CDC allows new codes once every 30 seconds; try again in %d seconds", int(wait.Seconds()+0.99)))
			}
			win, err := prov.Begin(ctx, key, "")
			if err != nil {
				return err
			}
			unhold, err := holdReset(ctx, win)
			if err != nil {
				return err
			}
			defer unhold()
			res, err := (cgp.PasswordResetFlow{S: win.Session}).SendCodes(ctx, cnic)
			if err != nil {
				prov.Close(key)
				if cgp.NoCDCAccount(err) {
					return worker.Terminal("password_reset: CDC has no account for this CNIC (CDC: User Does Not Exist). Register instead (POST .../identity)")
				}
				var ve *cgp.ValidationError
				if errors.As(err, &ve) {
					return worker.Terminal("password_reset: CDC did not send the codes: " + cdcWords(ve))
				}
				return classify(err)
			}
			win.Save(cgp.SignupContext{CNIC: cnic})
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{
				"ok": true, "sub_step": "send_codes", "next": "reset",
				"requirements": journey.Codes("password_reset"),
				"detail": "CDC sent a code to the email and a code to the mobile number registered on this CNIC's CDC account. " +
					"Enter both codes and the new password (twice).",
				"cdc_message": res.SuccessMessage,
			}))
			return nil

		case "reset", "complete", "submit", "verify":
			if strings.TrimSpace(p.EmailOTP) == "" || strings.TrimSpace(p.SMSOTP) == "" {
				return worker.Terminal("password_reset: CDC needs both codes — email_otp (the code CDC emailed) and sms_otp (the code it sent by SMS)")
			}
			if p.Password == "" {
				return worker.Terminal("password_reset: the new password did not reach the job; send it again with the codes")
			}
			if err := cgp.ValidatePassword(p.Password); err != nil {
				return worker.Terminal("password_reset: " + err.Error())
			}
			win, onPage := resetWindow(prov, key)
			if win == nil {
				// The window that asked for the codes is gone (idle timeout, restart).
				// CDC checks the codes against the CNIC, so a fresh page 94 may still
				// take them; if not, CDC says the code is incorrect.
				if win, err = prov.Begin(ctx, key, ""); err != nil {
					return err
				}
			}
			unhold, err := holdReset(ctx, win)
			if err != nil {
				return err
			}
			defer unhold()
			if !win.ResetSubmitted() {
				_, err := (cgp.PasswordResetFlow{S: win.Session}).Reset(ctx, cnic, p.EmailOTP, p.SMSOTP, p.Password, p.Password, onPage)
				// A CDC hold happens before the write. It must not mark codes spent
				// or claim the password was submitted (repair plan 3.3).
				var hold *cdcmap.HoldError
				if errors.As(err, &hold) {
					return err
				}
				var ve *cgp.ValidationError
				var pe *cgp.PasswordPolicyError
				switch {
				case errors.As(err, &ve), errors.As(err, &pe):
					// Wrong code / policy: the applicant corrects it; the window stays.
					detail := err.Error()
					if ve != nil {
						detail = "CDC did not accept this: " + cdcWords(ve)
					}
					setJobResult(ctx, st, job.ID, mustJSON(map[string]any{
						"ok": false, "sub_step": "reset", "next": "reset", "detail": detail,
					}))
					return worker.Terminal("password_reset: " + detail)
				case err != nil && !isSessionDead(err):
					// No answer from CDC: whether it changed the password is unknown,
					// and the codes may be spent. Only the sign-in below can tell.
					lvlog("password_reset: Reset Password got no clear answer (%v); checking by signing in", err)
				}
				// A success lands on CDC's sign-in page, which the live session
				// reports as an expired session: the sign-in below decides.
				win.MarkResetSubmitted()
			}
			ok, verr := verifyNewPassword(ctx, prov, key, cnic, p.Password)
			if verr != nil {
				var pending *cgp.LoginRequirementsError
				if errors.As(verr, &pending) {
					setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": false, "next": "login_requirements", "password_change_unconfirmed": true, "requirements": journey.Login(pending.Fields, true), "detail": pending.Error()}))
					return worker.Terminal(pending.Error())
				}
				return verr // transient: retry re-checks sign-in, never resends the reset
			}
			prov.Close(key)
			if !ok {
				setJobResult(ctx, st, job.ID, mustJSON(map[string]any{
					"ok": false, "sub_step": "reset", "next": "send_codes",
					"detail": "CDC did not confirm the new password: signing in with it did not work. Ask for new codes and try again.",
				}))
				return worker.Terminal("password_reset: CDC did not confirm the new password (signing in with it failed); ask for new codes and try again")
			}
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{
				"ok": true, "sub_step": "reset", "next": "sign_in", "verified": true,
				"detail": "Your CDC password has been changed. Sign in with the new password.",
			}))
			return nil

		case "cancel", "close", "release":
			prov.Close(key)
			setJobResult(ctx, st, job.ID, okResult("cancel", "password reset closed"))
			return nil

		default:
			return worker.Terminal("password_reset: unknown sub_step " + p.SubStep + " (send_codes, resend, reset, cancel)")
		}
	}
}

type resetPayload struct {
	SubStep  string `json:"sub_step"`
	EmailOTP string `json:"email_otp,omitempty"`
	SMSOTP   string `json:"sms_otp,omitempty"`
	Password string `json:"password,omitempty"` // the NEW password (from the vault, parked by the API)
}

// loginVerifier signs in on a reset window with the new password (production:
// BrowserSignupSessionProvider.VerifyLogin).
type loginVerifier interface {
	VerifyLogin(ctx context.Context, key, cnic, password string) (bool, error)
}

func verifyNewPassword(ctx context.Context, prov SignupSessionProvider, key, cnic, password string) (bool, error) {
	v, ok := prov.(loginVerifier)
	if !ok {
		return false, worker.Terminal("password_reset: this worker cannot check a new password")
	}
	ok, err := v.VerifyLogin(ctx, key, cnic, password)
	if errors.Is(err, errWindowClosed) {
		return false, worker.Terminal("password_reset: the reset page closed before the new password could be checked; sign in with the new password, or ask for new codes")
	}
	return ok, err
}

// resetWindow is the live window that asked for the codes (onPage: Reset runs on
// the render Generate OTP left in its tab).
func resetWindow(prov SignupSessionProvider, key string) (*SignupWindow, bool) {
	win, ok := prov.Current(key)
	if !ok || !win.Alive() {
		return nil, false
	}
	if _, sent := win.Context(); !sent {
		return win, false
	}
	return win, true
}

// holdReset takes the reset window's lease for the rest of the job.
func holdReset(ctx context.Context, win *SignupWindow) (func(), error) {
	if err := win.Acquire(ctx); err != nil {
		if errors.Is(err, errWindowClosed) {
			return func() {}, worker.Terminal("password_reset: the reset page closed — ask for new codes")
		}
		return func() {}, err
	}
	return win.ReleaseLease, nil
}

// resendWait is how long until CDC takes another "Generate OTP" for this
// application (0: now).
func resendWait(ctx context.Context, st store.Store, job store.Job) time.Duration {
	jobs, err := st.ListJobs(ctx, job.Tenant, job.ApplicationID)
	if err != nil {
		return 0
	}
	others := jobs[:0:0]
	for _, j := range jobs {
		if j.ID != job.ID {
			others = append(others, j)
		}
	}
	return ResetResendWait(others, time.Now())
}

// ResetCodesSentAt is when CDC last sent the two recovery codes (zero: never).
func ResetCodesSentAt(jobs []store.Job) time.Time {
	var last time.Time
	for _, j := range jobs {
		if j.Step != PasswordResetStep || j.Status != store.JobCompleted {
			continue
		}
		var p resetPayload
		_ = json.Unmarshal(j.Payload, &p)
		switch strings.ToLower(p.SubStep) {
		case "send_codes", "send", "start", "generate_otp", "resend", "resend_codes", "resend_otp":
			if j.UpdatedAt.After(last) {
				last = j.UpdatedAt
			}
		}
	}
	return last
}

// ResetResendWait is CDC's own 30 seconds between two sends, from the first one on.
func ResetResendWait(jobs []store.Job, now time.Time) time.Duration {
	last := ResetCodesSentAt(jobs)
	if last.IsZero() {
		return 0
	}
	return max(0, resetResendGap-now.Sub(last))
}

// PasswordResetLane is Forgot Password's own lane (page 94). One worker: resets
// are rare, and one applicant's steps stay serial anyway.
func PasswordResetLane(d Deps) worker.Lane {
	return worker.Lane{
		Name: "page-94-password-reset", Page: "page 94 (forgot password)",
		Handlers:   map[string]worker.Handler{PasswordResetStep: PasswordReset(d.Reset, d.Store)},
		Workers:    1,
		JobTimeout: 3 * time.Minute,
	}
}
