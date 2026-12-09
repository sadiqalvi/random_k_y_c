package cgp

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Page 50, sub-step 1 ("Identity Verification (Step 1)") after CDC's change of
// September 2026. The applicant confirms the date of issuance printed on the CNIC
// (P50_UIN_DATE_OF_ISSUE; CDC checks it with NADRA) and presses Next (BIO_Next):
//
//   - an Asaan / Sahulat account (ASN) then goes straight on to email verification;
//   - a Normal account (NOR) also needs the liveness check in the CDC Access app
//     (the old "biometric": P50_NADRA_VERIFIED_1 = Y, "Biometric Verified
//     Successfully").
//
// Captured live 2026-09-27 on two cleared test accounts (one ASN, one NOR): the
// date field, P50_BIO_CHECK_NADRA_TABLE (the page script locks the date once it is
// "disabled") and a Dynamic Action on the date are new since the August capture,
// where step 1 had no date field. The not-yet-cleared behaviour is as an applicant
// reported it from CDC's own site.
//
// CDC's answer to Next is the authority. It redirects to p50_current_step=2 once
// step 1 is cleared (August capture: f?p=101:50:…::p50_uin,p50_current_step:<cnic>,2)
// and back to step 1 when it is not; it does not return an error for a missing
// liveness check, so "no error" alone proves nothing (live 2026-09-26).

// IsNormal / IsSahulat read CDC's account type as page 50 shows it.
func (v VerificationState) IsNormal() bool  { return strings.EqualFold(v.AccountType, AccountNormal) }
func (v VerificationState) IsSahulat() bool { return strings.EqualFold(v.AccountType, AccountAsaan) }

// IssueDateGiven: step 1 rendered the date field with a value in it.
func (v VerificationState) IssueDateGiven() bool {
	return v.IssueDateRendered && strings.TrimSpace(v.IssueDate) != ""
}

// IssueDateVerified: CDC holds the date and has locked the field (the page's own
// script disables the date picker only when P50_BIO_CHECK_NADRA_TABLE is
// "disabled", i.e. once CDC has checked it).
func (v VerificationState) IssueDateVerified() bool {
	return v.IssueDateGiven() && v.IssueDateLocked
}

// IssueDateNeeded: step 1 shows an empty, editable date field.
func (v VerificationState) IssueDateNeeded() bool {
	return v.IssueDateRendered && strings.TrimSpace(v.IssueDate) == "" && !v.IssueDateLocked
}

// ProceedStep1 fires step 1's Next (BIO_Next). With issueDate it first types the
// date into P50_UIN_DATE_OF_ISSUE and lets CDC's Dynamic Action on it run, as a
// person picking the date does; without it CDC gets the date already on the page.
// The result's redirect says where CDC sent the applicant (Step1Cleared).
func (f IdentityFlow) ProceedStep1(ctx context.Context, c IdentityContext, issueDate string) (SubmitResult, error) {
	items := map[string]string{identityField("uin"): c.CNIC}
	var fire []string
	if d := strings.TrimSpace(issueDate); d != "" {
		items[identityField("uin_date_of_issue")] = ToCGPDate(d)
		fire = []string{identityField("uin_date_of_issue")}
	}
	return f.submit(ctx, SubmitSpec{
		URL: c.WithStep(StepBiometric).URL(), PageID: identityPageMap.ID, Request: identityAction("next").Request, RequestAlternatives: identityAction("next").Alternatives,
		Items: items, FireChangeFor: fire, ExpectRedirect: true, AwaitChangeRequests: len(fire) > 0,
	})
}

// Step1Cleared reports whether CDC's answer to BIO_Next moved the applicant past
// step 1. known=false when the redirect does not name a sub-step at all.
func Step1Cleared(res SubmitResult) (cleared, known bool) {
	step := RedirectStep(res)
	if step == "" {
		return false, false
	}
	return step != StepBiometric, true
}

// RedirectStep is the p50_current_step a submit's redirect names, in either of
// the shapes CDC uses: a query parameter, or APEX's f?p=app:page:session:request:
// debug:clear:names:values form.
func RedirectStep(res SubmitResult) string {
	if v := strings.TrimSpace(res.NextQuery["p50_current_step"]); v != "" {
		return v
	}
	return redirectItem(res.Redirect, "p50_current_step")
}

func redirectItem(rawURL, item string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	q := u.Query()
	for k, vs := range q {
		if strings.EqualFold(k, item) && len(vs) > 0 {
			return vs[0]
		}
	}
	parts := strings.Split(q.Get("p"), ":")
	if len(parts) < 8 {
		return ""
	}
	names, values := strings.Split(parts[6], ","), strings.Split(parts[7], ",")
	for i, n := range names {
		if strings.EqualFold(strings.TrimSpace(n), item) && i < len(values) {
			return strings.TrimSpace(values[i])
		}
	}
	return ""
}

var (
	reIssueDateWords = regexp.MustCompile(`(?i)\bissu|\bdate\b|\bdoi\b`)
	reLivenessWords  = regexp.MustCompile(`(?i)liveness|biometric|cdc access|access app`)
)

// IssueDateMentioned reports whether CDC's message is about the date of issuance
// (so the applicant is asked for the date again, not sent to the app).
func IssueDateMentioned(msg string) bool { return reIssueDateWords.MatchString(msg) }

// LivenessMentioned reports whether CDC's message is about the liveness check.
func LivenessMentioned(msg string) bool { return reLivenessWords.MatchString(msg) }

// CNICNotVerifiedMentioned reports CDC's step-1 answer that it could not verify
// the CNIC itself: "citizen number is not verified" (read 2026-11-18; the same
// date got it three times, a different date "incorrect issue date").
func CNICNotVerifiedMentioned(msg string) bool { return reCitizenNotVerified.MatchString(msg) }

var reCitizenNotVerified = regexp.MustCompile(`(?i)\b(citizen\s+number|cnic)\b.*\bnot\s+verified\b`)

// CNICVerified reports CDC's answer to Proceed_Biometric accepting the date of
// issuance: "CNIC Verified Successfully" (CDC_PROTECTED I1, I8). On a Normal
// account CDC then keeps the applicant on step 1 with no forward button at all
// until the liveness check is done in CDC Access (read live 2026-11-13: the
// buttons were Home, Save As Draft, Help, Cancel, Change Account Type). That is
// the liveness wait, never a refused date.
func CNICVerified(msg string) bool {
	return reCNICVerified.MatchString(msg) && !reNotVerified.MatchString(msg)
}

var (
	reCNICVerified = regexp.MustCompile(`(?i)\bcnic\b.*\bverified\b`)
	reNotVerified  = regexp.MustCompile(`(?i)\bnot\s+verified\b`)
)

// ParseIssueDate accepts DD/MM/YYYY, YYYY-MM-DD and typedDate's forms, and returns CDC's DD/MM/YYYY.
// The date must be a real calendar date and not in the future (CDC's picker stops
// at today).
func ParseIssueDate(s string, now time.Time) (string, error) {
	d := ToCGPDate(typedDate(strings.TrimSpace(s), now))
	t, err := time.Parse("02/01/2006", d)
	if err != nil {
		return "", fmt.Errorf("issue_date must be the date printed on the CNIC, as DD/MM/YYYY or YYYY-MM-DD")
	}
	if t.After(now) {
		return "", fmt.Errorf("issue_date cannot be in the future")
	}
	return d, nil
}

// typedDate also accepts DDMMYYYY / YYYYMMDD (2026-10-27: "23102020" was typed
// because the field showed no format) and DD.MM.YYYY, as printed on the CNIC.
// Dashes stay refused (TestParseIssueDate pins it; no recorded reason, kept to
// avoid guessing day/month order). CGP's field takes DD/MM/YYYY.
func typedDate(s string, now time.Time) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
	year := func(v string) bool { y, e := strconv.Atoi(v); return e == nil && y >= 1900 && y <= now.Year() }
	if len(digits) == 8 && len(digits) == len(s) {
		if year(digits[4:]) {
			return digits[:2] + "/" + digits[2:4] + "/" + digits[4:]
		}
		if year(digits[:4]) {
			return digits[6:] + "/" + digits[4:6] + "/" + digits[:4]
		}
	}
	if m := typedSeparated.FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("%02s/%02s/%s", m[1], m[2], m[3])
	}
	return s
}

var typedSeparated = regexp.MustCompile(`^(\d{1,2})\.(\d{1,2})\.(\d{4})$`)
