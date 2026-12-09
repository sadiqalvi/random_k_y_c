package cgp

import (
	"context"
	"net/url"
	"regexp"
	"strings"
)

// Profile creation (page 1 -> 139 -> 50) — port of flow/profile_start.py.
//
// A brand-new CGP account has no profile: home shows two "Create Profile" cards.
// Page 50 (biometric) is unreachable until one is clicked. Sahulat's page-139
// dialog has never been captured; callers that need ASN create as NOR then switch
// via page 113 (see runtime._ensure_profile / steps.AccountType).

// ACCOUNT_TYPE_REQUEST: account type code -> page-1 create-profile request
// (flow/profile_start.ACCOUNT_TYPE_REQUEST).
var AccountTypeRequest = map[string]string{
	AccountAsaan:  "Sahulat",
	AccountNormal: "Normal",
}

var requestAccountType = map[string]string{
	"Sahulat": AccountAsaan,
	"Normal":  AccountNormal,
}

var (
	reHomeRequest  = regexp.MustCompile(`apex\.submit\(\{\s*request\s*:\s*'(Sahulat|Normal)(?:_1)?'`)
	reStartRequest = regexp.MustCompile(`apex\.submit\(\{\s*request\s*:\s*'(Start_\w+)'`)
	reAccTypeHome  = regexp.MustCompile(`(?i)Acc/Type:\s*\(?\s*([A-Za-z/ ]+?)\s*\)?\s*<`)
)

// ReadAccountTypeChoices returns which account types home is offering to create
// (flow/profile_start.read_choices). Empty means a profile already exists.
func ReadAccountTypeChoices(homeHTML string) []string {
	text := unescapeAPEX(homeHTML)
	seen := map[string]bool{}
	var out []string
	for _, m := range reHomeRequest.FindAllStringSubmatch(text, -1) {
		code := requestAccountType[m[1]]
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	return out
}

// AccountTypeFromHome reads Acc/Type from home's My Profile card
// (flow/profile_start.account_type_from_home). Returns "" when absent/unrecognised.
func AccountTypeFromHome(homeHTML string) string {
	m := reAccTypeHome.FindStringSubmatch(unescapeAPEX(homeHTML))
	if m == nil {
		return ""
	}
	label := strings.ToUpper(strings.TrimSpace(m[1]))
	if strings.Contains(label, "NORMAL") {
		return AccountNormal
	}
	if strings.Contains(label, "SAHULAT") || strings.Contains(label, "ASAAN") || strings.Contains(label, "ASN") {
		return AccountAsaan
	}
	return ""
}

// HomeURL builds home?session=… (flow/profile_start.home_url).
func HomeURL(instance string) string {
	return HomePath + "?" + url.Values{"session": {instance}}.Encode()
}

func dialogURLFromRedirect(redirectURL, page, request string) (string, error) {
	text := unescapeAPEX(redirectURL)
	m := reDialogNav.FindStringSubmatch(text)
	if m == nil {
		return "", &StepError{Page: page, Request: request,
			Message: "CGP did not open the account-type dialog it normally opens here"}
	}
	return m[1], nil
}

func closedToURL(redirectURL, page, request string) (string, error) {
	u := DialogCloseURL(redirectURL)
	if u == "" {
		return "", &StepError{Page: page, Request: request,
			Message: "CGP did not hand back a page to continue to after creating the profile"}
	}
	return u, nil
}

// startRequest scrapes page 139's Start button name, preferring …Web
// (flow/profile_start._start_request).
func startRequest(dialogHTML string) (string, error) {
	found := reStartRequest.FindAllStringSubmatch(unescapeAPEX(dialogHTML), -1)
	if len(found) == 0 {
		return "", &StepError{Page: "139", Request: "Start",
			Message: "the account-type dialog offered no Start button"}
	}
	for _, m := range found {
		if strings.HasSuffix(strings.ToLower(m[1]), "web") {
			return m[1], nil
		}
	}
	return found[0][1], nil
}

// ProfileStartFlow creates a CGP profile (flow/profile_start.ProfileStartFlow).
type ProfileStartFlow struct{ S Session }

// ReadHomeChoices GETs home and returns offered account-type codes
// (flow/profile_start.ProfileStartFlow.read_home_choices).
func (f ProfileStartFlow) ReadHomeChoices(ctx context.Context, instance string) ([]string, error) {
	html, err := mappedGet(ctx, f.S, HomeURL(instance))
	if err != nil {
		return nil, err
	}
	return ReadAccountTypeChoices(html), nil
}

// StartProfile clicks Create Profile for accountType and returns the page-50 URL
// (flow/profile_start.ProfileStartFlow.start_profile).
func (f ProfileStartFlow) StartProfile(ctx context.Context, instance, accountType string) (string, error) {
	request, ok := AccountTypeRequest[accountType]
	if !ok {
		return "", &StepError{Page: "1", Request: "",
			Message: "unknown account type " + accountType + "; expected ASN or NOR"}
	}
	opened, err := mappedSubmit(ctx, f.S, SubmitSpec{
		URL: HomeURL(instance), PageID: "1", Request: request,
		Items: map[string]string{}, ExpectRedirect: true,
	})
	if err != nil {
		return "", err
	}
	dialogURL, err := dialogURLFromRedirect(opened.Redirect, "1", request)
	if err != nil {
		return "", err
	}
	// dialogCs is single-use — this GET must consume it (never a cached copy).
	dialogHTML, err := mappedGet(ctx, f.S, dialogURL)
	if err != nil {
		return "", err
	}
	start, err := startRequest(dialogHTML)
	if err != nil {
		return "", err
	}
	created, err := mappedSubmit(ctx, f.S, SubmitSpec{
		URL: dialogURL, PageID: "139", Request: start,
		Items: map[string]string{}, ExpectRedirect: true,
	})
	if err != nil {
		return "", err
	}
	return closedToURL(created.Redirect, "139", start)
}
