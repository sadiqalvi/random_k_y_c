package steps

import (
	"context"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Profession is the CGP page-54 (Profession & Source of Income) job handler — a
// Stage-2 form step. One sub-step today (submit), because page 54.1 is a single
// occupation-driven form. The occupation code selects which fields CGP wants
// (fund-provider vs employer/business), all encoded in cgp.ProfessionItems; the
// either/or precondition and the unknown-industry guard are terminal (retrying
// won't help), and the deferred live submit is terminal until a disposable app.
type professionPayload struct {
	Password string                 `json:"password"`
	SubStep  string                 `json:"sub_step"` // "submit" (default)
	Instance string                 `json:"instance"`
	Answers  *cgp.ProfessionAnswers `json:"answers,omitempty"`
}

// Profession returns the page-54 handler.
func Profession(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p professionPayload
		_ = unmarshalAnswers(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("profession: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		sub := p.SubStep
		if sub == "" {
			sub = "submit"
		}
		if sub != "submit" {
			return worker.Terminal("profession: unknown sub_step " + sub)
		}
		if p.Answers == nil {
			return worker.Terminal("profession: missing answers in payload")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("profession: application not found")
		}

		// The applicant's ONE leased warm session — never a second login (a second
		// browser + Cloudflare/reCAPTCHA pass racing the warm window for the same CNIC).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("profession: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		p.Instance = preferInstance(liveInstance, p.Instance)

		flow := cgp.ProfessionFlow{S: sess}
		if _, err := flow.SubmitProfession(ctx, app.CNIC, p.Instance, *p.Answers); err != nil {
			return classify(err)
		}
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "profession:complete")
	}
}

// ProfessionLane is page 54.1's lane.
func ProfessionLane(d Deps) worker.Lane {
	return formLane("page-54-1-profession", "page 54.1 (profession & income)", "profession", Profession(d.Identity, d.Store))
}
