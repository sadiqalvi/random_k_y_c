package steps

import (
	"context"
	"encoding/json"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Personal is the CGP page-52 (Personal Information & Address) job handler — the
// Stage-2 form step after identity. Sub-steps (payload.sub_step):
//
//	prefill   read the NADRA-prefilled identity sub-step (read-only; caches what
//	          CDC already knows so the user confirms rather than retypes)
//	details   submit identity sub-step 1 (Next_Personal)
//	address   submit contact & address sub-step 2 (Proceed_mobile), resolving
//	          province codes from the city via CGP's own Dynamic Action
//
// Reuses the identity session provider (same single-identity login + page driver).
// A shared ProvinceCache avoids re-deriving an immutable city->province mapping.
type personalPayload struct {
	Password string `json:"password"`
	SubStep  string `json:"sub_step"`
	Instance string `json:"instance"`

	// details (sub-step 1)
	Details  *cgp.PersonalDetailsAnswers `json:"details,omitempty"`
	Personal *cgp.PersonalDetailsAnswers `json:"personal,omitempty"`
	// address (sub-step 2)
	Address *cgp.AddressAnswers `json:"address,omitempty"`
}

// Personal returns the page-52 handler. provinceCache may be shared across
// invocations (pass one from cmd/worker); nil disables caching.
func Personal(prov IdentitySessionProvider, st store.Store, provinceCache *cgp.ProvinceCache) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p personalPayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.Details == nil && p.Personal != nil {
			p.Details = p.Personal
		}
		if p.SubStep == "" {
			if p.Details != nil && p.Address != nil {
				p.SubStep = "all"
			} else if p.Details != nil {
				p.SubStep = "details"
			} else if p.Address != nil {
				p.SubStep = "address"
			} else {
				return worker.Terminal("personal: missing sub_step in payload")
			}
		}
		if p.Password == "" {
			return worker.Terminal("personal: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("personal: application not found")
		}

		// Reuse the warm identity session when one is available (a first-time
		// applicant's NADRA prefill fires right after the Identity warm-up, so it
		// rides the same logged-in browser instead of paying a second ~15s login).
		sess, liveInstance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("personal: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		p.Instance = preferInstance(liveInstance, p.Instance)

		flow := cgp.PersonalFlow{S: sess, ProvinceCache: provinceCache}

		switch p.SubStep {
		case "prefill":
			pf, err := flow.FetchPersonalPrefill(ctx, app.CNIC, p.Instance)
			if err != nil {
				return classify(err)
			}
			setJobResult(ctx, st, job.ID, okResult("personal_prefill", "prefill retrieved"))
			return updatePrefillProgress(ctx, st, job.Tenant, job.ApplicationID, pf)

		case "details":
			if p.Details == nil {
				return worker.Terminal("personal/details: missing details in payload")
			}
			if _, err := flow.SubmitPersonalDetails(ctx, app.CNIC, p.Instance, *p.Details); err != nil {
				return classify(err)
			}
			setJobResult(ctx, st, job.ID, okResult("personal_details", "personal information saved"))
			return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "personal:address")

		case "address":
			if p.Address == nil {
				return worker.Terminal("personal/address: missing address in payload")
			}
			if _, err := flow.SubmitAddress(ctx, app.CNIC, p.Instance, *p.Address); err != nil {
				return classify(err)
			}
			setJobResult(ctx, st, job.ID, okResult("personal_address", "address information saved"))
			return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "personal:complete")

		case "all", "save", "submit":
			if p.Details != nil {
				if _, err := flow.SubmitPersonalDetails(ctx, app.CNIC, p.Instance, *p.Details); err != nil {
					return classify(err)
				}
				_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "personal:address")
			}
			if p.Address != nil {
				if _, err := flow.SubmitAddress(ctx, app.CNIC, p.Instance, *p.Address); err != nil {
					return classify(err)
				}
				_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "personal:complete")
			}
			setJobResult(ctx, st, job.ID, okResult("personal", "personal details and address saved"))
			return nil

		default:
			return worker.Terminal("personal: unknown sub_step " + p.SubStep)
		}
	}
}

// updatePrefillProgress records the NADRA read, unless the application is already
// past identity. "personal:prefilled" does not count as identity done (the read can
// come earlier, store.IdentityDone), and the read queued right after the IBAN
// overwrote "identity:complete" with it: the journey then said sign_in for a person
// who had passed every page-50 check (partner report H42, 2026-11-21, application
// 10bcfca1). Nothing reads the type in the value; the place it holds is kept.
func updatePrefillProgress(ctx context.Context, st store.Store, tenant, appID string, pf cgp.PersonalPrefill) error {
	if a, err := st.GetApplication(ctx, tenant, appID); err == nil && a.IdentityDone() {
		return nil
	}
	return st.UpdateProgress(ctx, tenant, appID, personalPrefillProgress(pf))
}

// personalPrefillProgress records whether the account type was read (Normal keeps
// marital/place-of-birth; Asaan locks them), so the UI can gate fields.
func personalPrefillProgress(pf cgp.PersonalPrefill) string {
	if pf.AccountType != "" {
		return "personal:prefilled:" + pf.AccountType
	}
	return "personal:prefilled"
}

// PersonalLane is page 52's lane (52.1 personal details, 52.2 contact & address).
func PersonalLane(d Deps) worker.Lane {
	l := formLane("page-52-personal", "page 52 (personal info & address)", "personal", Personal(d.Identity, d.Store, d.Provinces))
	l.Workers = 2
	return l
}
