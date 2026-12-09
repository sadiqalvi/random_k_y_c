package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"time"
)

func (s *Server) acceptHostedConsent(ctx context.Context, v custody.Session, page, version string, accepted bool) error {
	if !accepted {
		return errors.New("Explicit acceptance is required after reviewing the agreement.")
	}
	if version == "" {
		return errors.New("Load and review the current CDC agreement before accepting it.")
	}
	if e := s.checkConsentVersion(ctx, v, page, version); e != nil {
		return e
	}
	receipt, _ := json.Marshal(map[string]any{"page": page, "version": version, "accepted_at": time.Now().UTC()})
	return s.st.SaveDraftSection(ctx, v.Tenant, v.AppID, "consent:"+page, receipt)
}

// Read-only validation is shared by preview and acceptance. Merely displaying
// text must never write an acceptance receipt.
func (s *Server) checkConsentVersion(ctx context.Context, v custody.Session, page, version string) error {
	// CDC's declaration as two applications read it (store reference): accepted
	// before this application's answers reach CDC. The worker compares CDC's live
	// text with this version right before the declaration write.
	if page == store.DeclarationReferencePage && version == s.declarationShown(ctx)["version"] {
		return nil
	}
	jobs, e := s.st.ListJobs(ctx, v.Tenant, v.AppID)
	if e != nil {
		return e
	}
	store.NewestJobs(jobs)
	for _, j := range jobs {
		if j.Status != store.JobCompleted {
			continue
		}
		var r struct {
			Consent map[string]string `json:"consent"`
		}
		if json.Unmarshal([]byte(j.Result), &r) != nil || r.Consent["page"] != page {
			continue
		}
		if r.Consent["version"] != version || time.Since(j.UpdatedAt) > time.Hour {
			return errors.New("The agreement changed or expired. Reload it before accepting.")
		}
		return nil
	}
	return errors.New("CDC agreement has not been read for this application.")
}

func rawAccepted(b map[string]json.RawMessage, key string) bool {
	var yes bool
	json.Unmarshal(b[key], &yes)
	return yes
}

// bundledTermsVersion is the sign-up tick "I agree to the pyPSX and CDC Terms and
// Conditions" (owner, 2026-10-29; the 2026-10-27 wording listed each text). It
// covers CDC registration (66), the mobile and income declarations and broker
// terms (62), so those pages show no box. Page 86, the final declaration, keeps
// its own box. Bump it when the covered texts or the sign-up wording change.
const bundledTermsVersion = "pypsx-cdc-terms-2026-10-29"

// coveredTermsVersions: earlier wordings of the same tick, covering the same
// texts, still count for applications that accepted them.
var coveredTermsVersions = map[string]bool{bundledTermsVersion: true, "pypsx-cdc-terms-2026-10-27": true}

// bundledReferences are the CDC texts linked from the sign-up page right now,
// recorded with the tick so the person's acceptance names exact versions.
func (s *Server) bundledReferences(ctx context.Context) map[string]string {
	repo, ok := s.st.(store.ManagedRepository)
	out := map[string]string{}
	if !ok {
		return out
	}
	for _, page := range store.ReferencePages {
		if ref, ok := store.GetConsentReference(ctx, repo, page); ok {
			out[page] = ref.Version
		}
	}
	// pyPSX's own documents as they stand now (owner, 2026-11-07: they change in the
	// repo with no code change, so the acceptance names the version it accepted).
	for id, version := range s.legalVersions(ctx) {
		out["legal:"+id] = version
	}
	return out
}

func (m uiMeta) bundled() bool {
	return m.TermsAcceptedAt != nil && coveredTermsVersions[m.TermsVersion]
}

// bundledDeclarations reports whether the sign-up tick covers pyPSX's generated
// mobile and income declarations for this application.
func (s *Server) bundledDeclarations(ctx context.Context, v custody.Session) bool {
	m, e := s.uiMetadata(ctx, v.Tenant, v.AppID, nil)
	return e == nil && m.bundled()
}

// bundledConsent reports whether the sign-up tick covers a CDC page, and the
// version to record: the text read from CDC for this application within the
// hour, else the copy linked at sign-up (owner, 2026-10-27: the sign-up tick is the only box
// before the final declaration, so pages 66/62 never ask on their own). The
// worker still compares CDC's live text with a non-empty version right before
// Register / broker_tag, so the receipt names the text that was accepted.
func (s *Server) bundledConsent(ctx context.Context, v custody.Session, page string) (string, bool) {
	m, e := s.uiMetadata(ctx, v.Tenant, v.AppID, nil)
	if e != nil || !m.bundled() {
		return "", false
	}
	// The text read for this application wins: it is what the worker compares
	// before the write. The linked copy is the fallback (and goes in the receipt).
	if version := s.readConsentVersion(ctx, v, page); version != "" {
		return version, true
	}
	return m.CDCConsents[page], true
}

// readConsentVersion is the newest version of page's text read for this
// application within the hour (checkConsentVersion's freshness), or "".
func (s *Server) readConsentVersion(ctx context.Context, v custody.Session, page string) string {
	jobs, e := s.st.ListJobs(ctx, v.Tenant, v.AppID)
	if e != nil {
		return ""
	}
	store.NewestJobs(jobs)
	for _, j := range jobs {
		if j.Status != store.JobCompleted {
			continue
		}
		var r struct {
			Consent map[string]string `json:"consent"`
		}
		if json.Unmarshal([]byte(j.Result), &r) == nil && r.Consent["page"] == page && r.Consent["text"] != "" {
			if time.Since(j.UpdatedAt) > time.Hour {
				return ""
			}
			// Recomputed with the worker's rule (cgp.ConsentVersion): a read stored
			// by an older build hashed the whole page (2026-10-27).
			return cgp.ConsentVersion(page, r.Consent["text"])
		}
	}
	return ""
}

// acceptBundledConsent writes the same receipt as acceptHostedConsent, marked as
// given through the sign-up tick.
func (s *Server) acceptBundledConsent(ctx context.Context, v custody.Session, page, version string) error {
	m, e := s.uiMetadata(ctx, v.Tenant, v.AppID, nil)
	if e != nil || !m.bundled() {
		return errors.New("Accept the pyPSX and CDC terms on the details page first.")
	}
	// linked_version is what the sign-up page linked ("" when no copy was stored
	// yet); version is the text this write is checked against.
	receipt, _ := json.Marshal(map[string]any{"page": page, "version": version, "linked_version": m.CDCConsents[page], "accepted_at": m.TermsAcceptedAt, "via": bundledTermsVersion})
	return s.st.SaveDraftSection(ctx, v.Tenant, v.AppID, "consent:"+page, receipt)
}

// declarationShown is the page 86 declaration offered before anything reaches
// CDC: the stored reference (the agreements service's copy, or two applications'
// identical reads), else store.PlaceholderDeclaration. The worker records CDC's
// live text at submit and does not stop on a difference (owner, 2026-10-29).
func (s *Server) declarationShown(ctx context.Context) map[string]string {
	if ref, ok := s.declarationReference(ctx); ok {
		return map[string]string{"page": ref.Page, "text": ref.Text, "version": ref.Version, "source": "reference"}
	}
	return map[string]string{"page": store.DeclarationReferencePage, "text": store.PlaceholderDeclarationText, "version": store.PlaceholderDeclarationVersion, "source": "placeholder"}
}

// declarationReference is CDC's page 86 declaration as at least two applications
// read it identically (store.NoteConsentText), if known.
func (s *Server) declarationReference(ctx context.Context) (store.ConsentReference, bool) {
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		return store.ConsentReference{}, false
	}
	ref, found := store.GetConsentReference(ctx, repo, store.DeclarationReferencePage)
	if !found || ref.Version == "" || ref.Text == "" {
		return store.ConsentReference{}, false
	}
	return ref, true
}
