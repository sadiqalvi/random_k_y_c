package cgp

import (
	"context"
	"net/url"
	"regexp"
)

// Account type dialog (page 113, cgp-account-type) — port of flow/account_type.py.
//
// A one-item modal opened from the "Account Type" button on KYC pages 50/52/54/55.
// dialogCs is a per-render, single-use token: never construct the dialog URL by
// hand — scrape apex.navigation.dialog(...) whose URL contains cgp-account-type
// off a fresh GET of the back page (same R3 discipline as hub / profile_start).

const AccountTypePage = "/cdc/cgp/r/centralized-gateway-portal/cgp-account-type"

// AccountTypeSlug is the dialog's route, without the portal's path.
const AccountTypeSlug = "cgp-account-type"

// ACCOUNT_TYPE labels (flow/account_type.ACCOUNT_TYPE).
var AccountTypeLabels = map[string]string{
	AccountAsaan:  "ASAAN/SAHULAT",
	AccountNormal: "NORMAL",
}

// Where the Account Type button lives (flow/account_type._BACK_PAGE_PATH).
var accountTypeBackPagePath = map[string]string{
	"50": IdentityPage,
	"52": PersonalPage,
	"54": ProfessionPage,
	"55": FatcaPage,
}

// Scoped to a URL containing cgp-account-type — the back page has other dialog launches.
var reAccountTypeDialog = regexp.MustCompile(`apex\.navigation\.dialog\('([^']*cgp-account-type[^']*)'`)

// AccountTypeAnswers is page 113's single select (flow/account_type.AccountTypeAnswers).
type AccountTypeAnswers struct {
	AccountType string // ASN | NOR
}

// AccountTypeFlow drives page 113 (flow/account_type.AccountTypeFlow).
type AccountTypeFlow struct{ S Session }

func (f AccountTypeFlow) backPageURL(cnic, instance, backPage string) (string, error) {
	path, ok := accountTypeBackPagePath[backPage]
	if !ok {
		return "", &StepError{Page: "113", Request: "Save",
			Message: "unknown back_page " + backPage + " for the account-type dialog"}
	}
	v := url.Values{}
	v.Set("p"+backPage+"_uin", cnic)
	v.Set("p"+backPage+"_current_step", "1")
	v.Set("session", instance)
	return path + "?" + v.Encode(), nil
}

// dialogURL scrapes the Account Type button's freshly-minted dialog URL
// (flow/account_type.AccountTypeFlow._dialog_url).
func (f AccountTypeFlow) dialogURL(ctx context.Context, cnic, instance, backPage string) (string, error) {
	backURL, err := f.backPageURL(cnic, instance, backPage)
	if err != nil {
		return "", err
	}
	html, err := mappedGet(ctx, f.S, backURL)
	if err != nil {
		return "", err
	}
	u := AccountTypeDialogURL(html)
	if u == "" {
		return "", &StepError{Page: backPage, Request: "Save",
			Message: "CGP did not render the Account Type button on this page"}
	}
	return u, nil
}

// AccountTypeDialogURL is the Account Type button's dialog address on a page
// already read (50/52/54/55), "" when CDC did not render the button. The daily
// walk opens it read-only (steps/cdc_walk.go).
func AccountTypeDialogURL(html string) string {
	m := reAccountTypeDialog.FindStringSubmatch(unescapeAPEX(html))
	if m == nil {
		return ""
	}
	return unescapeAPEX(m[1])
}

// Submit saves P113_ACCOUNT_TYPE (flow/account_type.AccountTypeFlow.submit).
func (f AccountTypeFlow) Submit(ctx context.Context, cnic, instance string, a AccountTypeAnswers, backPage, dialogURL string) (SubmitResult, error) {
	if _, ok := AccountTypeLabels[a.AccountType]; !ok {
		return SubmitResult{}, &StepError{Page: "113", Request: "Save",
			Message: "unknown account type " + a.AccountType + "; expected ASN or NOR"}
	}
	if backPage == "" {
		backPage = "50"
	}
	u := dialogURL
	if u == "" {
		var err error
		u, err = f.dialogURL(ctx, cnic, instance, backPage)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: u, PageID: "113", Request: "Save",
		Items:          map[string]string{"P113_ACCOUNT_TYPE": a.AccountType},
		ExpectRedirect: true,
	})
}
