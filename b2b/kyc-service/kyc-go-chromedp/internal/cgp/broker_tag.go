package cgp

import (
	"context"
	"net/url"
	"regexp"
	"strings"
)

// Broker tagging / risk profiling (page 62, cgp-asset-class) — port of flow/broker_tag.py.
//
// Ties the finished profile to the intermediary and records risk answers.
// The broker goes in P62_INTERMEDIARY_NAME (not P62_STOCK_BROKER_LIST, which the
// real submit leaves empty). P62_ACCEPTANCE_IPS defaults to N — do not assert a
// consent that was never obtained.

const BrokerTagPage = "/cdc/cgp/r/centralized-gateway-portal/cgp-asset-class"

// AlphaBrokerCode is Alpha Capital's intermediary code (flow/broker_tag.ALPHA_BROKER_CODE).
const AlphaBrokerCode = "00208"

var (
	AssetClassLabels = map[string]string{
		"I": "INSURANCE", "MF": "MUTUAL FUNDS", "SM": "STOCK MARKET",
	}
	IntermediaryCategoryLabels = map[string]string{
		"CS": "Both Conventional & Shariah Compliant",
		"S":  "Only Shariah Compliant",
	}
)

// RiskItems are the eight risk-profiling P62_* ids (flow/broker_tag.RISK_ITEMS).
var RiskItems = []string{
	"P62_AGE_BRACKET",
	"P62_TIME_HORIZON_INVESTMENT",
	"P62_RISK_APPETITE",
	"P62_PRIMARY_OBJECTIVE_INVESTMENT",
	"P62_MONTHLY_INCOME_PROPORTION",
	"P62_EXPERIENCE_MATTERS_INVESTMENT",
	"P62_INVESTMENT_AMOUNT",
	"P62_YOUR_INVESTMENT_BASED_ON",
}

// BrokerTagAnswers is page 62's answer set (flow/broker_tag.BrokerTagAnswers).
type BrokerTagAnswers struct {
	AssetClass               string            `json:"asset_class"`
	IntermediaryCategory     string            `json:"intermediary_category"`
	BrokerCode               string            `json:"broker_code"`
	IntermediaryCode         string            `json:"intermediary_code"` // P62_ASSET_ELEMENTID
	AccountType              string            `json:"account_type"`
	Profile                  string            `json:"profile"`
	ConsentShareProfile      bool              `json:"consent_share_profile"`
	TermsAccepted            bool              `json:"terms_accepted"`
	AcceptIPS                bool              `json:"accept_ips"` // P62_ACCEPTANCE_IPS; default false
	IntermediaryDocsAccepted bool              `json:"intermediary_docs_accepted"`
	RiskAnswers              map[string]string `json:"risk_answers"`
	// CategoryItem is the page's own name for the intermediary category; empty
	// means P62_INTERMEDIARY_CATEGORY. 2026-10-30 read live: page 62 opened from
	// the hub ("Submit Asset Class", before approval) has
	// P62_INTERMEDIARY_CATEGORY_STP in that place and no P62_INTERMEDIARY_CATEGORY,
	// which the page opened after approval had. The caller picks it from a read
	// of the page (steps.categoryItem), never by guessing.
	CategoryItem string `json:"-"`
}

// Page 62's intermediary category, by the page it is on (see CategoryItem).
const (
	CategoryItemApproved = "P62_INTERMEDIARY_CATEGORY"
	CategoryItemHub      = "P62_INTERMEDIARY_CATEGORY_STP"
)

// BrokerTagItems builds the page-62 submit map (flow/broker_tag.BrokerTagFlow.submit items).
func BrokerTagItems(a BrokerTagAnswers) (map[string]string, error) {
	if !(a.ConsentShareProfile && a.TermsAccepted) {
		return nil, &StepError{Page: "62", Request: "Submit",
			Message: "consent and terms acceptance are required before broker tagging"}
	}
	if _, ok := AssetClassLabels[a.AssetClass]; !ok {
		return nil, &StepError{Page: "62", Request: "Submit",
			Message: "unknown asset class " + a.AssetClass}
	}
	if _, ok := IntermediaryCategoryLabels[a.IntermediaryCategory]; !ok {
		return nil, &StepError{Page: "62", Request: "Submit",
			Message: "unknown intermediary category " + a.IntermediaryCategory + "; expected CS or S"}
	}
	broker := a.BrokerCode
	if broker == "" {
		broker = AlphaBrokerCode
	}
	acct := a.AccountType
	if acct == "" {
		acct = AccountAsaan
	}
	profile := a.Profile
	if profile == "" {
		profile = "MASTER PROFILE"
	}
	ips := "N"
	if a.AcceptIPS {
		ips = "Y"
	}
	intdoc := "N"
	if a.IntermediaryDocsAccepted {
		intdoc = "Y"
	}
	items := map[string]string{
		"P62_ASSET_CLASS":           a.AssetClass,
		"P62_INTERMEDIARY_CATEGORY": a.IntermediaryCategory,
		// Broker lives here. P62_STOCK_BROKER_LIST is deliberately not sent.
		"P62_INTERMEDIARY_NAME": broker,
		"P62_PROFILE":           profile,
		"P62_ACCOUNT_TYPE":      acct,
		"P62_CONSENT":           "Y",
		"P62_ACCEPTANCE":        "Y",
		"P62_ACCEPTANCE_IPS":    ips,
		"P62_INTDOC":            intdoc,
	}
	if a.CategoryItem != "" && a.CategoryItem != CategoryItemApproved {
		delete(items, CategoryItemApproved)
		items[a.CategoryItem] = a.IntermediaryCategory
	}
	if a.IntermediaryCode != "" {
		items["P62_ASSET_ELEMENTID"] = a.IntermediaryCode
	}
	for k, v := range a.RiskAnswers {
		if strings.TrimSpace(v) != "" {
			items[k] = v
		}
	}
	return items, nil
}

// BrokerTagFlow drives page 62 (flow/broker_tag.BrokerTagFlow).
type BrokerTagFlow struct{ S Session }

// brokerTagURL is the PRE-DRAFT entry point (flow/broker_tag.BrokerTagFlow._url).
func brokerTagURL(instance string) string {
	v := url.Values{"p62_is_edit": {"PRE-DRAFT"}, "session": {instance}}
	return BrokerTagPage + "?" + v.Encode()
}

// Submit posts page 62 (flow/broker_tag.BrokerTagFlow.submit).
func (f BrokerTagFlow) Submit(ctx context.Context, cnic, instance string, a BrokerTagAnswers) (SubmitResult, error) {
	_ = cnic // page 62 opens via p62_is_edit=PRE-DRAFT, not p62_uin
	items, err := BrokerTagItems(a)
	if err != nil {
		return SubmitResult{}, err
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: brokerTagURL(instance), PageID: "62", Request: "Submit",
		Items: items, ExpectRedirect: true,
	})
}

// CDC's order since 2026-10-30 (known-issues #252, read live): with the whole
// form saved, the document hub no longer offers the declaration (page 86). Its
// forward button "Submit Asset Class" sends no request and opens page 62, whose
// "Submit Profile" (request Submit) sends the profile with the asset class, the
// broker, the risk answers and the consents in one submit.
const HubForwardLabel = "Submit Asset Class"

// HubUpdateLabel is the hub's button on a submitted profile CDC asks to correct
// ("Discrepant"), in place of "Submit Asset Class". Read live 2026-12-10 on test account
// request-sent-needs-fix (CNIC ...7009), read only: pressing it sends nothing and opens
// CDC's "CGP Profile Submission" dialog, the declaration page (86, "info"), whose own
// Submit (request Update) sends the corrected profile (known-issues #531). It is not page
// 62's "Submit Update Request" (request Submit_Update, still protected, E5).
const HubUpdateLabel = "Submit Update"

// HubUpdateOpener presses the hub's "Submit Update" and returns the declaration dialog's
// address it opens, "" when the hub has no such button. The press sends nothing to CDC.
type HubUpdateOpener interface {
	OpenHubUpdate(ctx context.Context, hubURL string) (string, error)
}

// IsDeclarationDialog: a dialog address of CDC's declaration page (86, slug "info").
func IsDeclarationDialog(u string) bool {
	return strings.Contains(strings.SplitN(u, "?", 2)[0], "centralized-gateway-portal/info")
}

// HubBrokerStep names page 62 as the hub's "Submit Asset Class" opens it for an
// applicant not yet submitted. CDC's address names no sub-step there; the
// daily walk records its reading under this one so the map's shape of that
// view (cmd/cdcmap-build, read 2026-10-31) is compared every day.
const HubBrokerStep = "62.1"

// OpenFromHub presses the hub's forward button (navigation only) and returns the
// page 62 address CDC opened.
func (f BrokerTagFlow) OpenFromHub(ctx context.Context, instance string) (string, error) {
	hub := HubPath
	if instance != "" {
		hub += "?session=" + instance
	}
	res, err := mappedSubmit(ctx, f.S, SubmitSpec{URL: hub, PageID: "56", ClickLabel: HubForwardLabel, ExpectRedirect: true})
	if err != nil {
		return "", err
	}
	if !strings.Contains(res.Redirect, "cgp-asset-class") {
		return "", &StepError{Page: "56", Request: HubForwardLabel, Message: "the hub's " + HubForwardLabel + " did not open page 62"}
	}
	return res.Redirect, nil
}

// reTranID is a home row's reference as CDC shows it: year-id (2026-127953).
var reTranID = regexp.MustCompile(`^(\d{4})-(\d+)$`)

// RequestViewURL is the link CDC's home puts on an application row's button to
// page 62's read-only view of that broker request (cdcmap.RequestView), built
// from the row when home draws the row without the button. Read live
// (integrations/live-broker/captures/cgp-portal-page, an Alpha application at
// "Approval Pending at Intermediary"): cgp-asset-class?p62_transaction_id=127953
// &p62_transaction_year=2026&p62_is_edit=TBR&p62_asset_class=SM
// &p62_intermediary_name=00208&p62_status=Approval%20Pending%20at%20Intermediary
// &p62_transaction_id_2=127953&p62_transaction_year_2=2026&session=..., from the
// row's TRAN_ID 2026-127953, ELEMENT_ID 00208 and status. On 2026-11-12 an
// applicant with a Discrepant draft had home rows with no button and a hub with
// no "Submit Asset Class" (known-issues #363). The link is only read (GET);
// nothing on the page it opens is pressed.
func RequestViewURL(row ApplicationRow, instance string) (string, bool) {
	m := reTranID.FindStringSubmatch(strings.TrimSpace(row.TranID))
	element, status := strings.TrimSpace(row.ElementID), strings.TrimSpace(row.Status)
	if m == nil || element == "" || strings.Trim(element, "0123456789") != "" || status == "" || instance == "" {
		return "", false
	}
	year, id := m[1], m[2]
	q := func(v string) string { return strings.ReplaceAll(url.QueryEscape(v), "+", "%20") }
	return BrokerTagPage + "?p62_transaction_id=" + id + "&p62_transaction_year=" + year +
		"&p62_is_edit=TBR&p62_asset_class=SM&p62_intermediary_name=" + q(element) +
		"&p62_status=" + q(status) + "&p62_transaction_id_2=" + id + "&p62_transaction_year_2=" + year +
		"&session=" + q(instance), true
}

// SubmitProfile posts page 62's "Submit Profile" on the page the hub opened.
func (f BrokerTagFlow) SubmitProfile(ctx context.Context, pageURL string, a BrokerTagAnswers) (SubmitResult, error) {
	items, err := BrokerTagItems(a)
	if err != nil {
		return SubmitResult{}, err
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{URL: pageURL, PageID: "62", Request: "Submit", Items: items, ExpectRedirect: true})
}

// HubForwardState reads the document hub's "Submit Asset Class" from the page:
// whether it is drawn and whether CDC drew it disabled (read live 2026-11-22 on
// 10bcfca1: <button ... disabled="" type="button" id="Button2"> around the label;
// 2026-11-23 the same hub drew it enabled after page 50.4's "Verify IBAN & Proceed
// Next" was pressed again, known-issues #453).
func HubForwardState(pageHTML string) (found, disabled bool) {
	at := strings.Index(pageHTML, ">"+HubForwardLabel+"<")
	if at < 0 {
		return false, false
	}
	open := strings.LastIndex(pageHTML[:at], "<button")
	if open < 0 {
		return true, false
	}
	end := strings.Index(pageHTML[open:], ">")
	if end < 0 {
		return true, false
	}
	tag := strings.ToLower(pageHTML[open : open+end])
	return true, regexp.MustCompile(`\sdisabled(\s|=|$)`).MatchString(tag) || strings.Contains(tag, `aria-disabled="true"`)
}
