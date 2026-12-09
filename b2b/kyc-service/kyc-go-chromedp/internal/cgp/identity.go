package cgp

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
)

// Identity Verification — CGP page 50 (Go port of onboarding_worker/flow/identity.py).
//
// Page 50 has four sequential sub-steps, two of which pause for a human-relayed
// OTP:
//
//	BIO_Next                                  (biometric already cleared in-app)
//	EMAIL_OTP -> [pause for email code] -> Proceed_Email_Verification
//	SMS_OTP   -> [pause for SMS code]   -> Proceed_Mobile_Verification
//	Proceed_RAAST_Verification                (IBAN -> bank, RAAST)
//
// Not all four are always live: registration's own OTP may already have verified
// one channel (P50_EMAIL_VERIFIED=Y), so that sub-step renders with no OTP field
// and is walked past with GotoStep, never submitted. ReadState is what tells a
// caller which case it is in. State travels in the redirect query string — read
// the next URL from the previous response rather than rebuilding it.
//
// This maps onto the two-stage design (KYC_SERVICE.md §14.2): Stage 1 is this live
// verification of email/mobile/IBAN against the portal; the rest of the form is
// filled by the user and submitted asynchronously later.

const IdentityPage = "/cdc/cgp/r/centralized-gateway-portal/profile-validation"

// Page 50 sub-step numbers, as they appear in p50_current_step.
const (
	StepBiometric = "1"
	StepEmail     = "2"
	StepMobile    = "3"
	StepIBAN      = "4"
)

// Mobile-owner values for P50_BELONG_TO (verbatim from a live render — the
// submitted value is the mixed-case word, not the upper-case display label).
const (
	OwnerSelf     = "Self"
	OwnerBusiness = "Business"
)

// familyBelongsTo are the owner values that require the authorization declaration
// and a relative CNIC (the FAMILY cases). Business is deliberately NOT here — it
// needs a letterhead document instead, and CGP accepts Business with DECLARATION=N.
var familyBelongsTo = map[string]bool{
	"Father": true, "Husband": true, "Mother": true, "Son": true, "Daughter": true,
	"Spouse": true, "Parent": true, "Child": true, "Sibling": true,
	"Family": true, "Close Family Member": true,
}

// VerificationState is what page 50 says is already verified, read from its own
// hidden items. A nil (absent) flag means CGP did not render that item — which is
// NOT the same as "not verified".
type VerificationState struct {
	Biometric   *bool
	Email       *bool
	Mobile      *bool
	IBAN        *bool // P50_RAAST_CHECK (Y/N), else the status image, else CDC's words (IBANSignals)
	AccountType string

	EmailValue  string // P50_EMAIL_ADDRESS — the value the email verdict is about
	MobileValue string // P50_MOBILE_NUMBER
	IBANValue   string // P50_IBAN

	BiometricText string // CGP's own status sentence per channel (shown to the user as-is)
	EmailText     string
	MobileText    string
	IBANText      string // where CDC spells out what to do about a rejection
	// IBANSignals is every IBAN signal page 50.4 carries, for logs and the nightly
	// checks: "flag=Y image=tick_green.png words=verified box=locked" (2026-11-23).
	IBANSignals string

	OffersProceed bool // CGP renders Proceed only once the whole page is finished

	// Step 1's date of issuance (identity_step1.go). Rendered on sub-step 1 only.
	IssueDate         string // P50_UIN_DATE_OF_ISSUE, DD/MM/YYYY
	IssueDateRendered bool   // the date field is on this render
	IssueDateLocked   bool   // P50_BIO_CHECK_NADRA_TABLE = "disabled": CDC has checked the date
	// NoStep1Next: a step-1 render (the date field is on it) where neither name of
	// step 1's forward button (map action "next": Proceed_Biometric, BIO_Next)
	// appears anywhere. Read live 2026-11-13 on a Normal account after "CNIC
	// Verified Successfully": "Proceed_Biometric appears 0 time(s)" (CDC_PROTECTED I11).
	NoStep1Next bool
	// The mobile step's buttons, by APEX request (map actions send_mobile = SMS_OTP,
	// verify_mobile = Proceed_Mobile_Verification), read the way the observer reads
	// "requests in page". Read live 2026-11-13 on 50.3 of a Normal account whose SIM
	// is registered to the CNIC: only "Verify Mobile Number" (Proceed_Mobile_Verification)
	// with the number box; no SMS_OTP button, no P50_BELONG_TO, no P50_SMS_OTP
	// (CDC_PROTECTED I12). CDC's text: "Please generate and input SMS OTP (if
	// required) to verify your mobile number. Click 'Verify Mobile Number' to proceed."
	OffersSMSSend      bool
	OffersMobileVerify bool

	// Step1Passed is set by a caller whose BIO_Next CDC just answered by moving the
	// applicant past step 1 (never by the parser: page 50 has no flag for it on an
	// Asaan account).
	Step1Passed bool

	// For the v2 contracts (internal/cdcmap/contracts, overhaul 1.7): page 50's
	// flag items as this render drew them (ProofItems, by CDC name), the sub-step
	// it was read on (ReadStep, "1" to "4"), every sub-step's items once merged
	// (StepItems), and the sub-step CDC's answer to step 1's Next named
	// (PressedTo, set by the caller that pressed it). In memory only: never in a
	// job result, a log or the database. Flags and CDC's status words only, never
	// the email, mobile, IBAN or date.
	ProofItems map[string]string            `json:"-"`
	ReadStep   string                       `json:"-"`
	StepItems  map[string]map[string]string `json:"-"`
	PressedTo  string                       `json:"-"`
}

// proofItemKeys are the page 50 items a contract reads (flags and CDC's words).
var proofItemKeys = []string{"nadra_verified_1", "bio_check_nadra_table", "acc_type_code", "account_type_code",
	"email_verified", "pmd_verified", "raast_check", "iban_disable_check", "raast_verified1", "nadra_verified1",
	"nadra_verified_val", "iban_status", "iban_status_non_ver", "email_status", "email_status_non_ver",
	"pmd_status", "pmd_status_non_ver"}

// Complete reports whether page 50 is done and must not be driven again. Both the
// three channel flags AND CGP's own Proceed control are required — the flags alone
// would call it complete while the IBAN is still missing (the IBAN has no Y/N
// flag), and Proceed alone would trust one button for everything.
func (v VerificationState) Complete() bool {
	return v.Step1Done() && isTrue(v.Email) && isTrue(v.Mobile) && v.OffersProceed
}

// Step1Done reports page 50's first sub-step cleared: the liveness flag (Normal
// accounts, and every account that did the old biometric), CDC's Next having
// moved the applicant on (Step1Passed), or, on an Asaan / Sahulat account, which
// needs no liveness check, the date of issuance checked and locked by CDC.
func (v VerificationState) Step1Done() bool {
	return isTrue(v.Biometric) || v.Step1Passed || (v.IsSahulat() && v.IssueDateVerified())
}

// NextStep is the first sub-step that still has work in it.
func (v VerificationState) NextStep() string {
	if !isTrue(v.Email) {
		return StepEmail
	}
	if !isTrue(v.Mobile) {
		return StepMobile
	}
	return StepIBAN
}

func isTrue(b *bool) bool { return b != nil && *b }

func boolPtr(b bool) *bool { return &b }

// _COMPLETE_REQUEST: CGP's own "this page is already complete" control. Rendered
// only after every sub-step (including the IBAN) is satisfied — a clean read-only
// "page 50 is finished" signal. We never submit it (R3: never fire an unseen request).
var reCompleteRequest = regexp.MustCompile(`apex\.submit\(\{\s*request\s*:\s*'Proceed'`)

// Per-channel status IMAGE items, in preference order per channel (CGP ships a typo
// twin for email and a sibling for mobile; whichever renders first with a
// recognised filename wins).
var statusImageItems = map[string][]string{
	"biometric": {identityField("nadra_verified1")},
	"email":     {identityField("email_verified1"), identityField("emal_verified1")},
	"mobile":    {identityField("pmd_verified1"), identityField("pmd_verified11")},
	"iban":      {identityField("raast_verified1")},
}

const (
	imageVerified    = "tick_green.png"
	imageNotVerified = "not_verified.png"
)

var identityStateItems = func() []string {
	base := []string{
		identityField("nadra_verified_1"), identityField("email_verified"), identityField("pmd_verified"),
		identityField("account_type_code"), identityField("nadra_verified_val"), identityField("nadra_status"),
		identityField("email_verified_val"), identityField("email_status"), identityField("pmd_status"), identityField("iban_status"),
		identityField("email_status_non_ver"), identityField("pmd_status_non_ver"), identityField("iban_status_non_ver"),
		identityField("nadra_status_non_ver"), identityField("email_address"), identityField("mobile_number"), identityField("iban"),
		identityField("acc_type_code"), identityField("uin_date_of_issue"), identityField("bio_check_nadra_table"),
		identityField("raast_check"), identityField("iban_disable_check"),
	}
	for _, items := range statusImageItems {
		base = append(base, items...)
	}
	return base
}()

// ParseIdentityState decodes page 50's VerificationState from its rendered HTML
// (port of identity.parse_state). The Y/N flag is authoritative where CGP renders
// one; the status image fills in for a channel whose flag is absent and is the
// sole source for the IBAN.
func ParseIdentityState(pageHTML string) VerificationState {
	values := ReadItems(pageHTML, identityStateItems)

	flag := func(item string) *bool {
		v, ok := values[item]
		if !ok {
			return nil
		}
		return boolPtr(strings.EqualFold(strings.TrimSpace(v), "Y"))
	}
	statusImage := func(channel string) *bool {
		for _, item := range statusImageItems[channel] {
			got := strings.TrimSpace(values[item])
			if strings.HasSuffix(got, imageVerified) {
				return boolPtr(true)
			}
			if strings.HasSuffix(got, imageNotVerified) {
				return boolPtr(false)
			}
		}
		return nil
	}
	verified := func(channel string, flagVal *bool) *bool {
		if flagVal != nil {
			return flagVal
		}
		return statusImage(channel)
	}
	firstText := func(keys ...string) string {
		for _, k := range keys {
			if got := strings.TrimSpace(values[k]); got != "" {
				return got
			}
		}
		return ""
	}

	_, dateRendered := values[identityField("uin_date_of_issue")]
	vs := VerificationState{
		Biometric: verified("biometric", flag(identityField("nadra_verified_1"))),
		Email:     verified("email", flag(identityField("email_verified"))),
		Mobile:    verified("mobile", flag(identityField("pmd_verified"))),
		IBAN:      statusImage("iban"),
		// P50_ACC_TYPE_CODE (NOR / ASN) is what CDC renders now, on every sub-step.
		AccountType:   strings.ToUpper(firstText(identityField("account_type_code"), identityField("acc_type_code"))),
		BiometricText: firstText(identityField("nadra_verified_val"), identityField("nadra_status"), identityField("nadra_status_non_ver")),
		EmailText:     firstText(identityField("email_verified_val"), identityField("email_status"), identityField("email_status_non_ver")),
		MobileText:    firstText(identityField("pmd_status"), identityField("pmd_status_non_ver")),
		IBANText:      firstText(identityField("iban_status"), identityField("iban_status_non_ver")),
		EmailValue:    firstText(identityField("email_address")),
		MobileValue:   firstText(identityField("mobile_number")),
		IBANValue:     firstText(identityField("iban")),
		OffersProceed: reCompleteRequest.MatchString(html.UnescapeString(pageHTML)),

		IssueDate:         firstText(identityField("uin_date_of_issue")),
		IssueDateRendered: dateRendered,
		IssueDateLocked:   strings.EqualFold(strings.TrimSpace(values[identityField("bio_check_nadra_table")]), "disabled"),
		NoStep1Next:       dateRendered && !step1NextDrawn(pageHTML),

		OffersSMSSend:      pageOffersRequest(pageHTML, identityAction("send_mobile").Request),
		OffersMobileVerify: pageOffersRequest(pageHTML, identityAction("verify_mobile").Request),
	}
	// The IBAN's status can be words with no image (read live 2026-11-22, application
	// 10bcfca1: "IBAN has not been verified. Please input correct IBAN in 'Identity
	// Verification' section or contact CDCPL ..." in P50_IBAN_STATUS_NON_VER, no
	// image). With the image alone the verdict read as unknown, and the IBAN step
	// took CDC's moving on for success (known-issues #453).
	if vs.IBAN == nil {
		vs.IBAN = IBANVerdictFromText(vs.IBANText)
	}
	// CDC's own flag wins, as for the other channels. Read live 2026-11-23 on 50.4:
	// test account 2009, verified: P50_RAAST_CHECK "Y", P50_RAAST_VERIFIED1
	// tick_green.png, P50_IBAN_STATUS shown "Your IBAN has been verified
	// successfully.", P50_IBAN_DISABLE_CHECK "disabled" (the IBAN box locked);
	// application 10bcfca1, not verified: "N", not_verified.png,
	// P50_IBAN_STATUS_NON_VER shown "IBAN has not been verified...", "enabled". The
	// four agreed on both. CDC normally gives its verdict on the page refresh right
	// after "Verify IBAN & Proceed Next" (owner, 2026-11-23); 2009 read not verified
	// on all four at 14:20 PKT and verified later that day (known-issues #458), so
	// the submission reads it again (steps.runner.checkIBAN).
	flagIBAN := flag(identityField("raast_check"))
	if flagIBAN != nil {
		vs.IBAN = flagIBAN
	}
	vs.IBANSignals = ibanSignals(flagIBAN, values[identityField("raast_verified1")], vs.IBANText, values[identityField("iban_disable_check")])
	for _, key := range proofItemKeys {
		if v, ok := values[identityField(key)]; ok {
			if vs.ProofItems == nil {
				vs.ProofItems = map[string]string{}
			}
			vs.ProofItems[identityField(key)] = v
		}
	}
	return vs
}

// ibanSignals words page 50.4's four IBAN signals for a log line; an absent one
// is "-". The IBAN itself is never in it.
func ibanSignals(flag *bool, image, words, box string) string {
	f := "-"
	if flag != nil {
		f = map[bool]string{true: "Y", false: "N"}[*flag]
	}
	img := "-"
	if image = strings.TrimSpace(image); image != "" {
		img = image[strings.LastIndex(image, "/")+1:]
	}
	w := "-"
	if v := IBANVerdictFromText(words); v != nil {
		w = map[bool]string{true: "verified", false: "not_verified"}[*v]
	} else if strings.TrimSpace(words) != "" {
		w = "other"
	}
	b := "-"
	switch strings.ToLower(strings.TrimSpace(box)) {
	case "disabled":
		b = "locked"
	case "enabled":
		b = "open"
	}
	return "flag=" + f + " image=" + img + " words=" + w + " box=" + b
}

// IBANVerdictFromText reads CDC's IBAN status words: "not verified" (or "not been
// verified") is false, another "verified" true, anything else unknown (nil).
func IBANVerdictFromText(text string) *bool {
	t := strings.ToLower(text)
	switch {
	case strings.Contains(t, "not been verified") || strings.Contains(t, "not verified") || strings.Contains(t, "unverified"):
		return boolPtr(false)
	case strings.Contains(t, "verified"):
		return boolPtr(true)
	}
	return nil
}

// MobileByPMD: CDC's mobile step offers "Verify Mobile Number" and no SMS_OTP button,
// so the number is checked against the CNIC's registered SIMs by that press alone
// (CDC_PROTECTED I12). Where CDC also draws SMS_OTP, the code flow (I3) applies.
func (v VerificationState) MobileByPMD() bool { return v.OffersMobileVerify && !v.OffersSMSSend }

// pageOffersRequest reports a button or script in the page that submits request
// name, with the same pattern the observer uses for "requests in page"
// (steps.pageButtons). A bare mention of the name does not count: on 2026-11-13
// "SMS_OTP appears 1 time(s)" on a 50.3 that had no such request.
func pageOffersRequest(pageHTML, name string) bool {
	if name == "" {
		return false
	}
	re := regexp.MustCompile(`(?:request\s*[:=]\s*|apex\.submit\(\s*|"attribute0[0-9]"\s*:\s*)['"]` + regexp.QuoteMeta(name) + `['"]`)
	return re.MatchString(html.UnescapeString(pageHTML))
}

// step1NextDrawn reports whether step 1's forward button appears in the page
// under any of the names the map gives it.
func step1NextDrawn(pageHTML string) bool {
	next := identityAction("next")
	for _, name := range append([]string{next.Request}, next.Alternatives...) {
		if name != "" && strings.Contains(pageHTML, name) {
			return true
		}
	}
	return false
}

// MergeStates folds each sub-step's partial view of page 50 into one: first
// non-nil/non-empty wins per field (each sub-step reports only what it owns), and
// OffersProceed is a logical OR (port of identity.merge_states).
func MergeStates(parts []VerificationState) VerificationState {
	var out VerificationState
	pickBool := func(get func(VerificationState) *bool) *bool {
		for _, p := range parts {
			if v := get(p); v != nil {
				return v
			}
		}
		return nil
	}
	pickStr := func(get func(VerificationState) string) string {
		for _, p := range parts {
			if v := get(p); v != "" {
				return v
			}
		}
		return ""
	}
	out.Biometric = pickBool(func(s VerificationState) *bool { return s.Biometric })
	out.Email = pickBool(func(s VerificationState) *bool { return s.Email })
	out.Mobile = pickBool(func(s VerificationState) *bool { return s.Mobile })
	out.IBAN = pickBool(func(s VerificationState) *bool { return s.IBAN })
	out.AccountType = pickStr(func(s VerificationState) string { return s.AccountType })
	out.BiometricText = pickStr(func(s VerificationState) string { return s.BiometricText })
	out.EmailText = pickStr(func(s VerificationState) string { return s.EmailText })
	out.MobileText = pickStr(func(s VerificationState) string { return s.MobileText })
	out.IBANText = pickStr(func(s VerificationState) string { return s.IBANText })
	out.EmailValue = pickStr(func(s VerificationState) string { return s.EmailValue })
	out.MobileValue = pickStr(func(s VerificationState) string { return s.MobileValue })
	out.IBANValue = pickStr(func(s VerificationState) string { return s.IBANValue })
	// The step that shows most of the IBAN's signals: the flag and the box are on
	// every step, the image and the words on 50.4 only. Not merged until 2026-11-24:
	// the nightly checks never saw CDC's locked box (known-issues #467).
	for _, p := range parts {
		if p.IBANSignals != "" && (out.IBANSignals == "" || strings.Count(p.IBANSignals, "=-") < strings.Count(out.IBANSignals, "=-")) {
			out.IBANSignals = p.IBANSignals
		}
	}
	for _, p := range parts {
		if p.OffersProceed {
			out.OffersProceed = true
			break
		}
	}
	for _, p := range parts {
		out.Step1Passed = out.Step1Passed || p.Step1Passed
	}
	for _, p := range parts { // each sub-step's own flags, for the contracts
		if p.ReadStep != "" && p.ProofItems != nil {
			if out.StepItems == nil {
				out.StepItems = map[string]map[string]string{}
			}
			out.StepItems[p.ReadStep] = p.ProofItems
		}
		if out.PressedTo == "" {
			out.PressedTo = p.PressedTo
		}
	}
	for _, p := range parts { // the date field renders on sub-step 1 only
		if p.IssueDateRendered {
			out.IssueDate, out.IssueDateRendered, out.IssueDateLocked, out.NoStep1Next = p.IssueDate, true, p.IssueDateLocked, p.NoStep1Next
			break
		}
	}
	for _, p := range parts { // the mobile buttons render on sub-step 3 only
		if p.OffersMobileVerify || p.OffersSMSSend {
			out.OffersMobileVerify, out.OffersSMSSend = p.OffersMobileVerify, p.OffersSMSSend
			break
		}
	}
	return out
}

// IdentityContext carries page 50's query-string state across its sub-steps.
type IdentityContext struct {
	CNIC        string
	Instance    string // the "session" query param
	CurrentStep string
	// AccountType is CDC's type as home shows it, or the type on record, for a
	// render of page 50 that leaves its own type field empty (read 2026-11-13 on
	// a Normal account registered minutes before: account_type ""). Without it
	// step 1 could not tell that the liveness check was due. Never in the URL.
	AccountType string
}

// URL builds page 50's URL for the current sub-step.
func (c IdentityContext) URL() string {
	q := url.Values{}
	q.Set("p50_uin", c.CNIC)
	q.Set("p50_current_step", c.CurrentStep)
	q.Set("session", c.Instance)
	return fmt.Sprintf("%s?%s", identityPageMap.Path, q.Encode())
}

// WithStep returns a copy positioned at another sub-step (no submit).
func (c IdentityContext) WithStep(step string) IdentityContext {
	c.CurrentStep = step
	return c
}

// IdentityContextFromQuery rebuilds the context from a redirect's query params,
// falling back to the previous context for any absent key (port of from_query).
func IdentityContextFromQuery(q map[string]string, previous IdentityContext) IdentityContext {
	get := func(k, def string) string {
		if v, ok := q[k]; ok && v != "" {
			return v
		}
		return def
	}
	return IdentityContext{
		CNIC:        get("p50_uin", previous.CNIC),
		Instance:    get("session", previous.Instance),
		CurrentStep: get("p50_current_step", previous.CurrentStep),
		AccountType: previous.AccountType,
	}
}

// MobileItems builds the items the mobile sub-step carries, including the
// declaration, applying CGP's own field-visibility rules (port of mobile_items):
//
//   - Self: only P50_MOBILE_NUMBER + P50_BELONG_TO.
//   - Family: requires the authorization declaration (declarationAccepted) and
//     carries P50_RELATIVE_CNIC + P50_RELATIVE_NAME_COMPANY_NAME + P50_DECLARATION=Y.
//   - Business: no relative CNIC (CGP hides it). A non-empty company name is still
//     accepted into P50_RELATIVE_NAME_COMPANY_NAME when a caller supplies one
//     (Python mobile_items does the same), but the demo UI does not collect it —
//     Business is accepted with DECLARATION=N and needs a letterhead document later.
//
// Never sends a blank value (CGP overwrites with it) — empty entries are dropped.
// Port of flow/identity.py mobile_items.
func MobileItems(mobile, belongsTo, relativeCNIC, relativeName string, declarationAccepted bool) (map[string]string, error) {
	items := map[string]string{identityField("mobile_number"): mobile, identityField("belong_to"): belongsTo}
	if belongsTo != OwnerSelf {
		if familyBelongsTo[belongsTo] && !declarationAccepted {
			return nil, &StepError{Page: "50", Request: "SMS_OTP",
				Message: "using a family member's mobile number requires accepting the authorization declaration"}
		}
		if familyBelongsTo[belongsTo] {
			items[identityField("relative_cnic")] = relativeCNIC
		}
		items[identityField("relative_name_company_name")] = relativeName
		if declarationAccepted {
			items[identityField("declaration")] = "Y"
		}
	}
	return answeredOnly(items), nil
}

// AnsweredOnly drops empty values so a blank never overwrites CGP's own state
// (port of flow/items.answered_only). Draft saves and advance builders share this.
func AnsweredOnly(items map[string]string) map[string]string {
	out := make(map[string]string, len(items))
	for k, v := range items {
		if strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	return out
}

// answeredOnly is retained as an unexported alias for call sites in this package.
func answeredOnly(items map[string]string) map[string]string { return AnsweredOnly(items) }

// StepError is a CGP step precondition failure (port of errors.CgpStepError). It
// is a user-actionable/programming error surfaced before any submit.
type StepError struct {
	Page    string
	Request string
	Message string
}

func (e *StepError) Error() string {
	return fmt.Sprintf("cgp step %s/%s: %s", e.Page, e.Request, e.Message)
}
