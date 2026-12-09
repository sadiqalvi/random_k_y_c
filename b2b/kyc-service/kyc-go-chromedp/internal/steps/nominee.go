package steps

import (
	"context"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Nominee is the CGP page-54 sub-step-3 (nominee) job handler, advanced by
// Next_nominee. It STOPS at Next_nominee — the Zakat step (sub-step 4) owns page
// 54's Proceed_mobile. Nominating is optional: a nil `answers` means the applicant
// opted out, and the sub-step is still entered and advanced past with nothing to
// submit besides the advance itself.
type nomineePayload struct {
	Password string              `json:"password"`
	SubStep  string              `json:"sub_step"` // "submit" (default)
	Instance string              `json:"instance"`
	Answers  *cgp.NomineeAnswers `json:"answers,omitempty"` // nil = opted out
}

// Nominee returns the page-54.3 handler.
func Nominee(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p nomineePayload
		_ = unmarshalAnswers(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("nominee: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		sub := p.SubStep
		if sub == "" {
			sub = "submit"
		}
		if sub != "submit" {
			return worker.Terminal("nominee: unknown sub_step " + sub)
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("nominee: application not found")
		}

		// The applicant's ONE leased warm session — never a second login (a second
		// browser + Cloudflare/reCAPTCHA pass racing the warm window for the same CNIC).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("nominee: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		p.Instance = preferInstance(liveInstance, p.Instance)

		flow := cgp.NomineeFlow{S: sess}
		if _, err := flow.SubmitNominee(ctx, app.CNIC, p.Instance, p.Answers); err != nil {
			return classify(err)
		}
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "nominee:complete")
	}
}

// NomineeLane is page 54.3's lane.
func NomineeLane(d Deps) worker.Lane {
	return formLane("page-54-3-nominee", "page 54.3 (nominee)", "nominee", Nominee(d.Identity, d.Store))
}
