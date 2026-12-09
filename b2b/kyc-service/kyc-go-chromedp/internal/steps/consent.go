package steps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

type consentReader interface {
	ReadConsentText(context.Context, string, string) (string, error)
}

func consentResult(ctx context.Context, st store.Store, job store.Job, reader consentReader, url, page string) error {
	text, e := reader.ReadConsentText(ctx, url, "P"+page+"_")
	if e != nil {
		return e
	}
	text = pageConsentText(page, text)
	if len(text) < 30 || len(text) > 64000 {
		return worker.Terminal("CDC consent text is unavailable; review required")
	}
	hash := sha256.Sum256([]byte(page + ":" + text))
	noteConsent(ctx, st, job, page, text, hex.EncodeToString(hash[:]))
	setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "consent": map[string]string{"page": page, "text": text, "version": hex.EncodeToString(hash[:])}}))
	return nil
}

// noteConsent offers text read for this application as the page's reference
// copy for the combined sign-up tick (store.NoteConsentText decides).
func noteConsent(ctx context.Context, st store.Store, job store.Job, page, text, version string) {
	// 86 too (2026-10-29): once two applications read the same declaration, it is
	// shown before the answers reach CDC, so the person submits in one press; the
	// worker re-reads CDC's text before the declaration write (verifyConsentVersion).
	if repo, ok := st.(store.ManagedRepository); ok && (page == "66" || page == "62" || page == "86") {
		store.NoteConsentText(ctx, repo, page, job.ApplicationID, text, version)
	}
}

// heldRegistrationConsent reads page 66's agreement from the window already on
// it (no navigation: that could send new codes). Best effort, added 2026-10-27
// so the agreement is known without a separate load: nil when it cannot be read.
func heldRegistrationConsent(ctx context.Context, st store.Store, job store.Job, sess any) map[string]string {
	reader, ok := sess.(consentReader)
	if !ok {
		return nil
	}
	text, e := reader.ReadConsentText(ctx, "", "P66_")
	text = pageConsentText("66", text)
	if e != nil || len(text) < 30 || len(text) > 64000 {
		return nil
	}
	hash := sha256.Sum256([]byte("66:" + text))
	version := hex.EncodeToString(hash[:])
	noteConsent(ctx, st, job, "66", text, version)
	return map[string]string{"page": "66", "text": text, "version": version}
}

// withConsent adds a read agreement to a job result, so the hosted model offers it.
func withConsent(result string, consent map[string]string) string {
	if consent == nil {
		return result
	}
	var m map[string]any
	if json.Unmarshal([]byte(result), &m) != nil {
		return result
	}
	m["consent"] = consent
	return mustJSON(m)
}
func readConsent(ctx context.Context, prov IdentitySessionProvider, st store.Store, job store.Job, page, password string) error {
	if page != "86" && page != "62" {
		return worker.Terminal("unsupported consent page")
	}
	a, e := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
	if e != nil {
		return e
	}
	sess, instance, release, e := openWarm(ctx, prov, SessionKey(job.Tenant, a.CNIC), password)
	if e != nil {
		return e
	}
	defer release()
	reader, ok := sess.(consentReader)
	if !ok {
		return worker.Terminal("CDC consent reader unavailable")
	}
	var url string
	if page == "86" {
		html, e := cgp.MapGet(ctx, sess, cgp.HubPath+"?session="+instance)
		if e != nil {
			return e
		}
		url = cgp.ParseHub(html).Get("86")
	} else {
		home, e := readHome(ctx, sess, instance)
		if e != nil {
			return e
		}
		url = home.Links["62"]
	}
	if url == "" {
		return worker.Terminal("CDC has not offered the consent page; broker review required")
	}
	return consentResult(ctx, st, job, reader, url, page)
}

// A queued job must still match the text accepted by the applicant. This prevents
// a later portal render from silently replacing the agreement before the write.
func verifyConsentVersion(ctx context.Context, sess any, url, page, version string) error {
	if version == "" {
		return nil
	} // legacy API contract; hosted jobs always supply one
	reader, ok := sess.(consentReader)
	if !ok {
		return worker.Terminal("CDC consent reader unavailable")
	}
	text, e := reader.ReadConsentText(ctx, url, "P"+page+"_")
	if e != nil {
		return e
	}
	text = pageConsentText(page, text)
	hash := sha256.Sum256([]byte(page + ":" + text))
	if len(text) < 30 || len(text) > 64000 || hex.EncodeToString(hash[:]) != version {
		return worker.Terminal("CDC agreement changed. Reload and review it before submitting.")
	}
	return nil
}

// liveConsentVersion reads CDC's current text for page and records it as a
// reference candidate (noteConsent). Used for page 86, where a change is
// recorded, not blocking (submission.go).
func liveConsentVersion(ctx context.Context, st store.Store, job store.Job, sess any, url, page string) (string, error) {
	reader, ok := sess.(consentReader)
	if !ok {
		return "", worker.Terminal("CDC consent reader unavailable")
	}
	text, e := reader.ReadConsentText(ctx, url, "P"+page+"_")
	if e != nil {
		return "", e
	}
	text = pageConsentText(page, text)
	if len(text) < 30 || len(text) > 64000 {
		return "", errors.New("CDC consent text unavailable")
	}
	hash := sha256.Sum256([]byte(page + ":" + text)) // consentResult's rule
	version := hex.EncodeToString(hash[:])
	noteConsent(ctx, st, job, page, text, version)
	return version, nil
}

// consentText / pageConsentText: cgp.ConsentText (shared with the API).
func consentText(text string) string           { return cgp.ConsentText("", text) }
func pageConsentText(page, text string) string { return cgp.ConsentText(page, text) }
