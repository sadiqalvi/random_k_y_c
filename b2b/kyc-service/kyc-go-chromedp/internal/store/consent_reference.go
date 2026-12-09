package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// ConsentReference is the CDC agreement text (66 registration, 62 broker terms)
// that the sign-up page links, so one tick can cover it (owner, 2026-10-27). The
// worker still compares CDC's live text with the accepted Version right before
// each write (steps.verifyConsentVersion); a change asks the person again.
type ConsentReference struct {
	Page    string    `json:"page"`
	Text    string    `json:"text"`
	Version string    `json:"version"`
	ReadAt  time.Time `json:"read_at"`
}

type consentReferenceDoc struct {
	Current ConsentReference `json:"current"`
	// Seen counts the applications that read each version. The text is shown to
	// other applicants, so it becomes Current only once two different applications
	// read exactly the same text: text naming one applicant can never qualify.
	Seen map[string][]string `json:"seen,omitempty"`
}

// ReferencePages are the CDC pages the combined sign-up tick covers by reference.
var ReferencePages = []string{"66", "62"}

// DeclarationReferencePage is CDC's final declaration (86). Its reference copy is
// not covered by the sign-up tick: it is shown at review and ticked there, before
// the answers are sent, when one is known (owner, 2026-10-29).
const DeclarationReferencePage = "86"

// A second guard for text that carries a CNIC, email or mobile number.
var personalData = regexp.MustCompile(`\d{5}-?\d{7}-?\d|[^\s@]+@[^\s@]+\.[^\s@]+|(\+92|\b0)3\d{2}[\s-]?\d{7}`)

func consentReferenceKey(page string) string { return "consent-reference:" + page }

// NoteConsentText records that an application read this text for page. Text
// with personal data is ignored. It returns true when the text is (now) the
// page's reference.
func NoteConsentText(ctx context.Context, repo ManagedRepository, page, appID, text, version string) bool {
	text = strings.TrimSpace(text)
	if text == "" || version == "" || appID == "" || personalData.MatchString(text) {
		return false
	}
	h := sha256.Sum256([]byte("consent-reference:" + appID))
	app := hex.EncodeToString(h[:8])
	current := false
	_ = repo.ManagedUpdate(ctx, consentReferenceKey(page), func(raw *json.RawMessage) error {
		var d consentReferenceDoc
		_ = json.Unmarshal(*raw, &d)
		if d.Seen == nil {
			d.Seen = map[string][]string{}
		}
		seen := d.Seen[version]
		known := false
		for _, a := range seen {
			known = known || a == app
		}
		if !known && len(seen) < 2 {
			d.Seen[version] = append(seen, app)
		}
		if len(d.Seen[version]) >= 2 && d.Current.Version != version {
			d.Current = ConsentReference{Page: page, Text: text, Version: version, ReadAt: time.Now().UTC()}
		}
		if len(d.Seen) > 20 { // bounded: keep only the current version's count
			d.Seen = map[string][]string{d.Current.Version: d.Seen[d.Current.Version], version: d.Seen[version]}
		}
		current = d.Current.Version == version
		b, e := json.Marshal(d)
		*raw = b
		return e
	})
	return current
}

// GetConsentReference returns the page's reference copy, if there is one.
func GetConsentReference(ctx context.Context, repo ManagedRepository, page string) (ConsentReference, bool) {
	var d consentReferenceDoc
	e := repo.ManagedUpdate(ctx, consentReferenceKey(page), func(raw *json.RawMessage) error {
		_ = json.Unmarshal(*raw, &d)
		return nil
	})
	return d.Current, e == nil && d.Current.Version != "" && d.Current.Text != ""
}
