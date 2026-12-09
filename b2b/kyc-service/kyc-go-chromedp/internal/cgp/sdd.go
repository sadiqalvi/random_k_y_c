package cgp

import (
	"context"
	"strings"
)

// AML / due-diligence screening — CGP page 55, sub-step 2 (Go port of flow/sdd.py).
//
// The second sub-step of page 55, advanced by Proceed_mobile — the same page as
// FATCA (sub-step 1) but a distinct screening form with five mandatory Yes/No
// answers. `flow/fatca.py` deliberately STOPS at Next_FATCA and hands the
// next-query here; this step owns Proceed_mobile and advances off page 55.
//
// Each of the first four answers has a free-text "..._REASON" companion sent only
// when the answer is Yes; the dual-nationality answer pairs with a country picker.
// No pre-flight refusal (a "Yes" with no reason, or a dual national with no
// country, are legitimate mid-draft states CGP itself accepts — visible but not
// required; we follow CGP, never re-derive its rules).

const SddPage = FatcaPage // both sub-steps are /risk-profiling

// sddReasonItem maps a question item to its "if yes, details" companion.
var sddReasonItem = map[string]string{
	"P55_PEP":                         "P55_PEP_YES_REASON",
	"P55_ACCOUNT_OPEN_REFUSED":        "P55_ACCOUNT_OPEN_REFUSED_REASON",
	"P55_LINK_OFFSHORE_TAX_COUNTRIES": "P55_LINK_OFFSHORE_TAX_REASON",
	"P55_DEAL_PRECIOUS_ITEMS":         "P55_DEAL_PRECIOUS_ITEMS_REASON",
}

// SddReasonMaxLen caps a reason field (CGP's own max).
const SddReasonMaxLen = 250

// SddAnswers is page 55 sub-step 2's answer set. CGP marks all five mandatory, but
// nil = "we do not know" (omitted, keeping CGP's value) — making the applicant
// answer a mandatory question is the field-rules layer's job, not this builder's.
type SddAnswers struct {
	IsPEP                    *bool
	PEPReason                string
	AccountOpenRefused       *bool
	AccountOpenRefusedReason string
	OffshoreTaxLinks         *bool
	OffshoreTaxReason        string
	DealsPreciousItems       *bool
	PreciousItemsReason      string
	IsDualNational           *bool
	SecondNationality        string // country code, required-by-CGP-UI when dual
}

type sddPair struct {
	item   string
	yes    *bool
	reason string
}

func (a SddAnswers) pairs() []sddPair {
	return []sddPair{
		{"P55_PEP", a.IsPEP, a.PEPReason},
		{"P55_ACCOUNT_OPEN_REFUSED", a.AccountOpenRefused, a.AccountOpenRefusedReason},
		{"P55_LINK_OFFSHORE_TAX_COUNTRIES", a.OffshoreTaxLinks, a.OffshoreTaxReason},
		{"P55_DEAL_PRECIOUS_ITEMS", a.DealsPreciousItems, a.PreciousItemsReason},
	}
}

// SddItems builds page 55 sub-step 2's payload. A reason is sent only when its
// answer is Yes (a reason against a No/unknown would contradict the answer); the
// second nationality only when dual. Everything goes through the answered-only
// rule so a nil answer never overwrites CGP's saved one.
func SddItems(a SddAnswers) map[string]string {
	items := map[string]string{"P55_DUAL_NATIONAL": YesNo(a.IsDualNational)}
	for _, p := range a.pairs() {
		items[p.item] = YesNo(p.yes)
		// `is true`, not truthiness: an UNKNOWN answer must not carry a reason any
		// more than a No does.
		if p.yes != nil && *p.yes && strings.TrimSpace(p.reason) != "" {
			r := strings.TrimSpace(p.reason)
			if len(r) > SddReasonMaxLen {
				r = r[:SddReasonMaxLen]
			}
			items[sddReasonItem[p.item]] = r
		}
	}
	if a.IsDualNational != nil && *a.IsDualNational && strings.TrimSpace(a.SecondNationality) != "" {
		items["P55_COUNTRY_NATIONALITY2"] = strings.TrimSpace(a.SecondNationality)
	}
	return answeredOnly(items)
}

// SddFlow drives CGP page 55 sub-step 2 over a Session.
type SddFlow struct{ S Session }

// Submit answers the screening page and advances off page 55 with Proceed_mobile.
// url may come from the FATCA step's redirect, honoured only when it names
// sub-step 2 (CGP's intra-page redirects carry no sub-step; following one blindly
// lands on the FATCA sub-step). P55_CURRENT_STEP=2 is sent like the real browser.
func (f SddFlow) Submit(ctx context.Context, cnic, instance, url string, a SddAnswers) (SubmitResult, error) {
	target := AdvanceURL(url, SddPage, "p55", cnic, instance, "2")
	items := SddItems(a)
	items["P55_CURRENT_STEP"] = "2"
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: target, PageID: "55", Request: "Proceed_mobile",
		Items: items, ExpectRedirect: true,
	})
}
