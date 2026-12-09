package steps

import (
	"context"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Sdd is the CGP page-55 sub-step-2 (AML/PEP screening) job handler — the second
// half of page 55, advanced by Proceed_mobile. It follows the Fatca step (which
// stops at Next_FATCA): the client carries page-55 query state via `instance` and
// the optional `advance_url` (the FATCA redirect), honoured only if it names
// sub-step 2. Five mandatory Yes/No answers, each with an optional reason.
type sddPayload struct {
	Password   string          `json:"password"`
	SubStep    string          `json:"sub_step"` // "submit" (default)
	Instance   string          `json:"instance"`
	AdvanceURL string          `json:"advance_url,omitempty"` // FATCA redirect, optional
	Answers    *cgp.SddAnswers `json:"answers,omitempty"`
}

// Sdd returns the page-55.2 handler.
func Sdd(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p sddPayload
		_ = unmarshalAnswers(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("sdd: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		sub := p.SubStep
		if sub == "" {
			sub = "submit"
		}
		if sub != "submit" {
			return worker.Terminal("sdd: unknown sub_step " + sub)
		}
		if p.Answers == nil {
			return worker.Terminal("sdd: missing answers in payload")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("sdd: application not found")
		}

		// The applicant's ONE leased warm session — never a second login (a second
		// browser + Cloudflare/reCAPTCHA pass racing the warm window for the same CNIC).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("sdd: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		p.Instance = preferInstance(liveInstance, p.Instance)

		flow := cgp.SddFlow{S: sess}
		if _, err := flow.Submit(ctx, app.CNIC, p.Instance, p.AdvanceURL, *p.Answers); err != nil {
			return classify(err)
		}
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "sdd:complete")
	}
}

// SddLane is page 55.2's lane (AML / PEP screening).
func SddLane(d Deps) worker.Lane {
	return formLane("page-55-2-sdd", "page 55.2 (AML / PEP)", "sdd", Sdd(d.Identity, d.Store))
}
