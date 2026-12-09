package steps

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Declaration is the CGP page-86 (declaration modal) job handler — the FINAL KYC
// submit to CDC compliance. Both the documents confirmation and the declaration
// checkbox are required, and a success is only reported when CGP lands on the
// congratulation page. R3: page 86's URL is minted per-render on the hub and
// carried in the payload (`dialog_url`) — never constructed here.
type declarationPayload struct {
	Password  string `json:"password"`
	SubStep   string `json:"sub_step"` // "submit" (default)
	DialogURL string `json:"dialog_url"`

	ApplicantName       string `json:"applicant_name"`
	DocumentsConfirmed  bool   `json:"documents_confirmed"`
	DeclarationAccepted bool   `json:"declaration_accepted"`
}

// Declaration returns the page-86 (final submit) handler.
func Declaration(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p declarationPayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("declaration: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		sub := p.SubStep
		if sub == "" {
			sub = "submit"
		}
		if sub != "submit" {
			return worker.Terminal("declaration: unknown sub_step " + sub)
		}
		if p.DialogURL == "" {
			return worker.Terminal("declaration: missing dialog_url (must be sourced from the hub)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("declaration: application not found")
		}
		if Held(app.CNIC) { // a held test identity is never submitted (hold.go)
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": false, "sub_step": "declaration", "held": true, "detail": heldDetail}))
			return worker.Terminal("declaration: " + heldDetail)
		}

		// The applicant's ONE leased warm session — never a second login (a second
		// browser + Cloudflare/reCAPTCHA pass racing the warm window for the same CNIC).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("declaration: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		_ = liveInstance // dialog URL comes from the hub (R3)

		flow := cgp.DeclarationFlow{S: sess}
		if _, err := flow.Submit(ctx, p.DialogURL, cgp.DeclarationAnswers{
			ApplicantName:       p.ApplicantName,
			DocumentsConfirmed:  p.DocumentsConfirmed,
			DeclarationAccepted: p.DeclarationAccepted,
		}); err != nil {
			return classify(err)
		}
		noteDeclared(ctx, st, job.Tenant, job.ApplicationID) // CDC opened page 87 (cgp.DeclarationFlow.Submit)
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "declaration:complete")
	}
}

// DeclarationLane is page 86's lane — the final KYC submission.
func DeclarationLane(d Deps) worker.Lane {
	l := formLane("page-86-declaration", "page 86 (declaration / final submit)", "declaration", Declaration(d.Identity, d.Store))
	l.JobTimeout = 5 * time.Minute
	return l
}
