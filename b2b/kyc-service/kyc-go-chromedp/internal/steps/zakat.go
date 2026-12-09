package steps

import (
	"context"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Zakat is the CGP page-54 sub-step-4 (Zakat declaration) job handler, advanced by
// Proceed_mobile — the button the nominee step deliberately leaves alone. It
// follows the Nominee step: the optional `advance_url` (the nominee redirect) is
// honoured only if it names sub-step 4. An unknown status is refused before any
// submit (StepError → terminal).
type zakatPayload struct {
	Password   string            `json:"password"`
	SubStep    string            `json:"sub_step"` // "submit" (default)
	Instance   string            `json:"instance"`
	AdvanceURL string            `json:"advance_url,omitempty"` // nominee redirect, optional
	Answers    *cgp.ZakatAnswers `json:"answers,omitempty"`
}

// Zakat returns the page-54.4 handler.
func Zakat(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p zakatPayload
		_ = unmarshalAnswers(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("zakat: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		sub := p.SubStep
		if sub == "" {
			sub = "submit"
		}
		if sub != "submit" {
			return worker.Terminal("zakat: unknown sub_step " + sub)
		}
		if p.Answers == nil {
			return worker.Terminal("zakat: missing answers in payload")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("zakat: application not found")
		}

		// The applicant's ONE leased warm session — never a second login (a second
		// browser + Cloudflare/reCAPTCHA pass racing the warm window for the same CNIC).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("zakat: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		p.Instance = preferInstance(liveInstance, p.Instance)

		flow := cgp.ZakatFlow{S: sess}
		if _, err := flow.Submit(ctx, app.CNIC, p.Instance, p.AdvanceURL, *p.Answers); err != nil {
			return classify(err)
		}
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "zakat:complete")
	}
}

// ZakatLane is page 54.4's lane.
func ZakatLane(d Deps) worker.Lane {
	return formLane("page-54-4-zakat", "page 54.4 (zakat)", "zakat", Zakat(d.Identity, d.Store))
}
