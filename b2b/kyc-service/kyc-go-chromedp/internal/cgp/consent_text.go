package cgp

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// CDC's code-sent banner appears after a send and not later. It is not part of
// any agreement, and keeping it changed the version between the read and the
// write (2026-10-27). CDC spells it "M obile" after page 65 (live log, 2026-10-27).
// ReadConsentText also drops APEX's message containers.
var codeSentBanner = regexp.MustCompile(`(?i)OTPs? (?:has|have) been sent to your (?:registered )?(?:email(?: address)?|m ?obile(?: number)?)(?: and (?:email(?: address)?|m ?obile(?: number)?))?\.?`)

func plainConsentText(text string) string {
	return strings.Join(strings.Fields(codeSentBanner.ReplaceAllString(text, " ")), " ")
}

// registrationAgreement is page 66's agreement: the sentence beside
// P66_AGREEMENT, not the whole page. 2026-10-27 live: after a second resend the
// page also carried the applicant's digits and "Change Password / Sign Out" in
// its header, so a whole-page hash changed with the session, not the agreement.
var registrationAgreement = regexp.MustCompile(`(?i)I have read, understood and agreed to [^.]{0,300}?Terms and Conditions`)

// ConsentText is the text whose hash is a page's agreement version
// (ConsentVersion). The worker and the API both use it, so a version read by one
// is checked the same way by the other.
func ConsentText(page, text string) string {
	text = plainConsentText(text)
	if page == "66" {
		if m := registrationAgreement.FindString(text); m != "" {
			return m
		}
	}
	return text
}

// ConsentVersion is a page's agreement version for text as read from CDC.
func ConsentVersion(page, text string) string {
	h := sha256.Sum256([]byte(page + ":" + ConsentText(page, text)))
	return hex.EncodeToString(h[:])
}
