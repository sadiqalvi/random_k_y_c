package cgp

import (
	"context"
	"net/url"
)

// Nominee — CGP page 54, sub-step 3 (Go port of flow/nominee.py).
//
// Advance: Next_nominee, and that is ALL. Page 54 has a FOURTH sub-step after the
// nominee — Zakat (flow/zakat.py, current_step 4) — and Proceed_mobile is ITS
// advance, not the nominee's. Firing Proceed_mobile from here posts the Zakat page
// with its mandatory fields empty. This step stops at Next_nominee and feeds the
// redirect's next-query to the Zakat step.
//
// Nominating is optional: NomineeAnswers == nil means the applicant opted out
// (frontend add_nominee === 'No'). The sub-step must still be entered and advanced
// past — just with nothing to submit besides the advance itself.

// NomineePage is page 54 (the other-details page, shared with profession/zakat).
const NomineePage = ProfessionPage

// NomineeAnswers is page 54 sub-step 3's answer set. A nil *NomineeAnswers means
// the applicant declined to nominate.
type NomineeAnswers struct {
	Relation       string
	Name           string
	CNICOrPassport string
	DocType        string // "CNIC" | "PASSPORT"
	IssueDate      string // YYYY-MM-DD or DD/MM/YYYY; normalised on submit
	Lifetime       *bool  // nil = unknown; see YesNo
	PlaceOfIssue   string
	ContactNo      string
	ExpiryDate     string // required unless lifetime
}

// NomineeItems builds page 54 sub-step 3's payload. nil answers => the applicant
// opted out, which submits (and drafts) as no nominee fields at all.
func NomineeItems(a *NomineeAnswers) map[string]string {
	if a == nil {
		return map[string]string{}
	}
	items := map[string]string{
		"P54_NOMINEE":         a.Relation,
		"P54_NOMINEE_NAME":    a.Name,
		"P54_NOMINEE_NIC":     a.CNICOrPassport,
		"P54_NOM_DOC_TYPE":    a.DocType,
		"P54_NOM_ISSUE_DATE":  ToCGPDate(a.IssueDate),
		"P54_NOM_LIFETIME":    YesNo(a.Lifetime),
		"P54_NOM_PLACE_ISSUE": a.PlaceOfIssue, // read-only in CGP; kept so a supplied value is not silently dropped
		"P54_NOM_CONTACT_NO":  a.ContactNo,
	}
	// An unknown lifetime flag must not decide that an expiry date is wanted.
	// When it is nil, neither item is sent and CGP keeps both — the two halves of
	// one answer. Only a definite "not lifetime" (false) sends the expiry.
	if a.Lifetime != nil && !*a.Lifetime {
		items["P54_NOM_EXPIRY_DATE"] = ToCGPDate(a.ExpiryDate)
	}
	return answeredOnly(items)
}

// NomineeFlow drives CGP page 54 sub-step 3 over a Session.
type NomineeFlow struct{ S Session }

func nomineeURL(cnic, instance, step string) string {
	q := url.Values{}
	q.Set("p54_uin", cnic)
	q.Set("p54_current_step", step)
	q.Set("session", instance)
	return NomineePage + "?" + q.Encode()
}

// SubmitNominee submits page 54 sub-step 3 with Next_nominee. It STOPS here — the
// ZakatFlow consumes this response's next-query and owns page 54's Proceed_mobile.
func (f NomineeFlow) SubmitNominee(ctx context.Context, cnic, instance string, a *NomineeAnswers) (SubmitResult, error) {
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: nomineeURL(cnic, instance, "3"), PageID: "54", Request: "Next_nominee",
		Items: NomineeItems(a), ExpectRedirect: true,
	})
}
