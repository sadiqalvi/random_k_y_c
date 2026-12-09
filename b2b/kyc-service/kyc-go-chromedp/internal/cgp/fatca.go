package cgp

import (
	"context"
	"net/url"
)

// FATCA / Tax Residence — CGP page 55, sub-step 1 (Go port of flow/fatca.py).
//
// Advance: Next_FATCA, and that is ALL this page does. Page 55 has TWO sub-steps:
// FATCA (current_step 1), then an AML/PEP screening page (current_step 2) whose own
// advance is Proceed_mobile — that is a SEPARATE step (flow/sdd.py), not ported
// here. Firing both from here would submit the screening page with its mandatory
// Yes/No answers blank. The caller feeds this response's next-query to the SDD step.

const FatcaPage = "/cdc/cgp/r/centralized-gateway-portal/risk-profiling"

// YesNo maps an optional bool to CGP's "Y"/"N", or "" when the answer is genuinely
// unknown (nil) — port of flow/items.yes_no. "" is then dropped by answeredOnly,
// leaving whatever CGP already holds; "N" is a REAL answer and is kept. A plain
// bool can't say "we never read this", which is how an unread radio defaulting to
// false went on the wire as "N" and overwrote a saved "Y".
func YesNo(v *bool) string {
	if v == nil {
		return ""
	}
	if *v {
		return "Y"
	}
	return "N"
}

// FatcaAnswers is page 55 sub-step 1's answer set. The five USA flags are *bool:
// nil = unknown (NOT the same as No). TIN/tax-residence are NOT defaulted to
// "N/A" — that is a legitimate answer the applicant gives, not ours to substitute
// (defaulting it would overwrite a real TIN on a lossy resume).
type FatcaAnswers struct {
	IsUSAPerson                 *bool
	BornInUSA                   *bool
	USAMailAddress              *bool
	USAPOAOrAuthorisedSignatory *bool
	USATelephone                *bool
	USATIN                      string
	USAPassportNumber           string
	TaxResidenceCountry         string
	TIN                         string
}

// FatcaItems builds page 55 sub-step 1's payload. Every item goes through the
// answered-only rule (an answer we don't have is omitted, never sent blank).
func FatcaItems(a FatcaAnswers) map[string]string {
	items := map[string]string{
		"P55_USA_PERSON":            YesNo(a.IsUSAPerson),
		"P55_USA_BIRTH":             YesNo(a.BornInUSA),
		"P55_USA_MAIL_ADDRESS":      YesNo(a.USAMailAddress),
		"P55_USA_ADDRESS":           YesNo(a.USAPOAOrAuthorisedSignatory),
		"P55_USA_TELEPHONE_NUMBER":  YesNo(a.USATelephone),
		"P55_TAX_RESIDENCE_COUNTRY": a.TaxResidenceCountry,
		"P55_TIN":                   a.TIN,
	}
	// P55_USA_TIN / P55_USA_PASSPORT_NUMBER are revealed by exactly ONE Dynamic
	// Action: P55_USA_PERSON == 'Y'. The other four USA_* flags do not touch them —
	// gating on any of the five would send values into fields CGP has hidden and
	// cleared. `is true` (not truthiness): an unknown (nil) must not reveal a
	// conditional block any more than a No does.
	if a.IsUSAPerson != nil && *a.IsUSAPerson {
		items["P55_USA_TIN"] = a.USATIN
		items["P55_USA_PASSPORT_NUMBER"] = a.USAPassportNumber
	}
	return answeredOnly(items)
}

// FatcaFlow drives CGP page 55 sub-step 1 over a Session.
type FatcaFlow struct{ S Session }

func fatcaURL(cnic, instance, step string) string {
	q := url.Values{}
	q.Set("p55_uin", cnic)
	q.Set("p55_current_step", step)
	q.Set("session", instance)
	return FatcaPage + "?" + q.Encode()
}

// SubmitFatca submits page 55 sub-step 1 with Next_FATCA. It STOPS here — the
// caller feeds the redirect's next-query to the SDD (AML/PEP) step, which owns
// sub-step 2 and its Proceed_mobile.
func (f FatcaFlow) SubmitFatca(ctx context.Context, cnic, instance string, a FatcaAnswers) (SubmitResult, error) {
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: fatcaURL(cnic, instance, "1"), PageID: "55", Request: "Next_FATCA",
		Items: FatcaItems(a), ExpectRedirect: true,
	})
}
