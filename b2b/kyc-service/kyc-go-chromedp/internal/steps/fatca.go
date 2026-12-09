package steps

import (
	"context"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Fatca is the CGP page-55 sub-step-1 (FATCA / Tax Residence) job handler — a
// Stage-2 form step advanced by Next_FATCA. It STOPS at sub-step 1; page 55's
// sub-step 2 (AML/PEP screening, Proceed_mobile) is the separate Sdd step.
// Answering YES to any US-person question is what adds the FATCA W-9 document
// row on the hub (page 76) — see steps.Documents.
type fatcaPayload struct {
	Password string            `json:"password"`
	SubStep  string            `json:"sub_step"` // "submit" (default)
	Instance string            `json:"instance"`
	Answers  *cgp.FatcaAnswers `json:"answers,omitempty"`
}

// Fatca returns the page-55.1 handler.
func Fatca(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p fatcaPayload
		_ = unmarshalAnswers(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("fatca: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		sub := p.SubStep
		if sub == "" {
			sub = "submit"
		}
		if sub != "submit" {
			return worker.Terminal("fatca: unknown sub_step " + sub)
		}
		if p.Answers == nil {
			return worker.Terminal("fatca: missing answers in payload")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("fatca: application not found")
		}

		// The applicant's ONE leased warm session — never a second login (a second
		// browser + Cloudflare/reCAPTCHA pass racing the warm window for the same CNIC).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("fatca: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		p.Instance = preferInstance(liveInstance, p.Instance)

		flow := cgp.FatcaFlow{S: sess}
		if _, err := flow.SubmitFatca(ctx, app.CNIC, p.Instance, *p.Answers); err != nil {
			return classify(err)
		}
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "fatca:complete")
	}
}

// FatcaLane is page 55.1's lane.
func FatcaLane(d Deps) worker.Lane {
	return formLane("page-55-1-fatca", "page 55.1 (FATCA)", "fatca", Fatca(d.Identity, d.Store))
}
