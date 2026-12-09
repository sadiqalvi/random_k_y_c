// Package proofrepair proves a person whose new CDC account #518 left unproven (owner,
// 2026-12-03; docs/kyc-overhaul/HOSTED_ROADMAP.md §6.3). It acts only on the applications
// named, previews unless told to write, uses the Go custody and vault code (never SQL),
// and never contacts CDC. Reports are yes or no per condition, never a value.
package proofrepair

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// Report is one application's conditions. Repaired only after a write.
type Report struct {
	Application    string `json:"application"`
	Found          bool   `json:"found"`
	SignupComplete bool   `json:"signup_complete"` // the application stands right after registration
	RegisterDone   bool   `json:"register_done"`   // a COMPLETED signup/register job: CDC took both codes
	Linked         bool   `json:"credential_linked"`
	PasswordKept   bool   `json:"password_kept"` // the kept password opens and was made by this application
	custody.ProofCheck
	Eligible bool   `json:"eligible"`
	Repaired bool   `json:"repaired"`
	Error    string `json:"error,omitempty"`
}

// Run checks each named application of tenant and, with write, repairs the eligible ones. One
// application's fault never stops the next.
func Run(ctx context.Context, st store.Store, m *custody.Manager, v *vault.Vault, tenant string, ids []string, write bool) ([]Report, error) {
	if v == nil || v.Retained == nil {
		return nil, errors.New("proofrepair: no retained-credential vault")
	}
	out := make([]Report, 0, len(ids))
	for _, id := range ids {
		out = append(out, one(ctx, st, m, v, tenant, id, write))
	}
	return out, nil
}

func one(ctx context.Context, st store.Store, m *custody.Manager, v *vault.Vault, tenant, id string, write bool) Report {
	r := Report{Application: id}
	fail := func(what string) Report { r.Error = what; return r } // fixed words: an error's text may carry a value
	app, err := st.GetApplication(ctx, tenant, id)
	if errors.Is(err, store.ErrNotFound) {
		return r
	}
	if err != nil {
		return fail("application unreadable")
	}
	r.Found = true
	r.SignupComplete, r.Linked = app.CurrentPage == "signup:complete", app.CredentialLinkedAt != nil
	jobs, err := st.ListJobs(ctx, app.Tenant, app.ID)
	if err != nil {
		return fail("jobs unreadable")
	}
	for _, j := range jobs {
		var p struct {
			SubStep string `json:"sub_step"`
		}
		_ = json.Unmarshal(j.Payload, &p)
		if j.Step == "signup" && p.SubStep == "register" && j.Status == store.JobCompleted {
			r.RegisterDone = true
		}
	}
	rec, err := v.Retained.GetRetained(ctx, vault.NormalizeCNIC(app.CNIC))
	if err == nil && rec.OriginTenant == app.Tenant && rec.OriginApplicationID == app.ID {
		s, e := v.GetRetained(ctx, app.CNIC)
		if e != nil {
			return fail("kept password does not open with this key")
		}
		r.PasswordKept = s.Password != ""
	} else if err != nil && !errors.Is(err, vault.ErrNotFound) {
		return fail("kept password unreadable")
	}
	if r.ProofCheck, err = m.PreviewProof(ctx, app); err != nil {
		return fail("custody unreadable")
	}
	r.Eligible = r.SignupComplete && r.RegisterDone && r.Linked && r.PasswordKept && r.ProofCheck.OK()
	if !write || !r.Eligible {
		return r
	}
	if r.ProofCheck, r.Repaired, err = m.RepairProof(ctx, app); err != nil {
		return fail("repair not written")
	}
	return r
}
