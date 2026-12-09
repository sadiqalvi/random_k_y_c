package steps

import (
	"context"
	"encoding/json"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Review is the CGP page-90 (review modal) job handler. The dialog is read-only:
// closing it (request "close") is the only action. R3: page 90's URL carries a
// dialogCs token only the portal mints, so it is carried in the payload
// (`dialog_url`, resolved from a live hub read) — never constructed here.
type reviewPayload struct {
	Password  string `json:"password"`
	SubStep   string `json:"sub_step"` // "close" (default)
	DialogURL string `json:"dialog_url"`
}

// Review returns the page-90 handler.
func Review(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p reviewPayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("review: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		sub := p.SubStep
		if sub == "" {
			sub = "close"
		}
		if sub != "close" {
			return worker.Terminal("review: unknown sub_step " + sub)
		}
		if p.DialogURL == "" {
			return worker.Terminal("review: missing dialog_url (must be sourced from the hub)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("review: application not found")
		}

		// The applicant's ONE leased warm session — never a second login (a second
		// browser + Cloudflare/reCAPTCHA pass racing the warm window for the same CNIC).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("review: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		_ = liveInstance // dialog URL comes from the hub (R3)

		flow := cgp.ReviewFlow{S: sess}
		if _, err := flow.Close(ctx, p.DialogURL); err != nil {
			return classify(err)
		}
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "review:complete")
	}
}

// ReviewLane is page 90's lane (review modal).
func ReviewLane(d Deps) worker.Lane {
	return formLane("page-90-review", "page 90 (review)", "review", Review(d.Identity, d.Store))
}
