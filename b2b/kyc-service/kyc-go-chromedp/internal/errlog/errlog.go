// Package errlog names the errors a partner may see in its error log (owner,
// 2026-11-21: partners should see every error, "wrong fill, no fill, incorrect fill
// and the cdc's actual rejection reason", on every mode: hosted page, secure fields
// and the plain API).
//
// What a partner sees is fixed words only (owner, same day, "Field + kind, no CDC
// text"): when, which page and section, which question of pyPSX's form, the KIND of
// error and a CATEGORY. Never what the person typed, never pyPSX's specific message
// ("Use DD/MM/YYYY" says too much about an answer), never CDC's own words (its
// reviewer notes and error texts carry the person's details). The person still sees
// the exact message on pyPSX's field. docs/ERROR_LOG.md has the full list.
package errlog

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
)

// Kinds: what went wrong. A partner can match on these; never change one's meaning.
const (
	Missing       = "missing"       // a required answer or document was not given ("no fill")
	WrongFormat   = "wrong_format"  // an answer in the wrong form: not yes/no, not text, wrong file type ("wrong fill")
	NotAccepted   = "not_accepted"  // an answer not among the choices, or a value CDC owns was changed ("incorrect fill")
	PasswordRule  = "password_rule" // a new CDC password breaks CDC's rules, or the two copies differ
	Mismatch      = "details_mismatch"
	NeedsConsent  = "consent_needed" // an agreement or declaration must be accepted first
	NeedsVerify   = "verification_needed"
	SessionEnded  = "session_ended" // the hosted page's session ended; open it again from the app
	NotNow        = "not_now"       // the step cannot run now (another CDC step is running, sign in first)
	TooMany       = "too_many_tries"
	Refused       = "refused" // any other refusal of the request
	CDCRefused    = "cdc_refused"
	CDCWaiting    = "waiting_on_person" // CDC needs the person: a liveness check, the CNIC issue date
	CDCChanged    = "cdc_changed"       // CDC changed its form; the step waits until pyPSX maps it
	CDCDown       = "cdc_unavailable"   // CDC's portal failed or was slow; pyPSX tries again
	CDCCorrection = "cdc_correction"    // CDC reviewed the application and asked for corrections
	CDCRejected   = "cdc_rejected"      // CDC rejected the application
	PyPSXFault    = "pypsx_fault"       // pyPSX could not finish; safe to try again
	// A submission CDC would not take (partner report H53, 2026-11-23): CDC draws
	// "Submit Asset Class" disabled and keeps it so after page 50.4 is pressed again.
	IBANNotVerified = "iban_not_verified" // ... and CDC's RAAST check of the bank account says N
	CDCHeld         = "cdc_held"          // ... and the IBAN is verified or unread: CDC's reason is not known
)

// Kinds lists every kind, in the order above.
func Kinds() []string {
	return []string{Missing, WrongFormat, NotAccepted, PasswordRule, Mismatch, NeedsConsent, NeedsVerify, SessionEnded, NotNow, TooMany, Refused, CDCRefused, CDCWaiting, CDCChanged, CDCDown, CDCCorrection, CDCRejected, PyPSXFault, IBANNotVerified, CDCHeld}
}

// Sources: where the error came from.
const (
	SourceRequest = "request"    // pyPSX refused an answer or a request before anything went to CDC
	SourceStep    = "cdc_step"   // a step pyPSX ran on CDC's portal
	SourceReview  = "cdc_review" // CDC's review of the submitted application
)

// Categories: which part of the application. Fixed words.
var sectionCategory = map[string]string{
	"identity": "identity", "personal": "personal", "address": "address", "profession": "profession",
	"nominee": "nominee", "zakat": "zakat", "fatca": "fatca", "sdd": "due_diligence",
	"broker": "investment_profile", "documents": "documents", "document": "documents",
	"declaration": "declaration", "review": "review", "submit": "submit",
}

// FormCategory is the category of a form group: personal.address is the address.
func FormCategory(section, group string) string {
	if section == "personal" && group == "address" {
		return "address"
	}
	return SectionCategory(section)
}

// stepCategory maps a worker step (the lanes in internal/steps/lanes.go), a job's
// sub_step, or a hosted action to a category. Unknown names are "other".
var stepCategory = map[string]string{
	// worker steps
	"signup": "sign_up", "password_reset": "password", "account_type": "account_type",
	"biometric": "identity", "identity": "identity", "resume": "sign_in", "refresh_hub": "sign_in",
	"schema": "personal", "personal": "personal", "profession": "profession", "nominee": "nominee",
	"zakat": "zakat", "fatca": "fatca", "sdd": "due_diligence", "documents": "documents",
	"review": "review", "declaration": "declaration", "broker_tag": "broker_request",
	"submission": "submit", "status_scan": "review",
	// sub_steps and hosted actions
	"sign_in": "sign_in", "signin": "sign_in", "reuse": "sign_in", "iban_verify": "bank",
	"issue_date": "identity", "resend_otp": "contact", "otp": "contact", "codes": "contact",
	"email": "contact", "verify": "contact", "verify_identity": "identity", "password": "password",
	"reset": "password", "register": "sign_up", "document": "documents", "delete_document": "documents",
	"consent": "declaration", "answers": "other_questions", "prepare": "submit", "submit": "submit",
	"correct": "submit", "broker": "broker_request", "address": "address",
}

// StepCategory is the category of a step: the sub_step when it names one (an
// identity job's "iban_verify" is the bank), else the step.
func StepCategory(step, subStep string) string {
	if c, ok := stepCategory[subStep]; ok {
		return c
	}
	if c, ok := stepCategory[step]; ok {
		return c
	}
	return "other"
}

// SectionCategory is the category of a form section ("personal", "sdd", ...).
func SectionCategory(section string) string {
	if c, ok := sectionCategory[section]; ok {
		return c
	}
	return "other"
}

// ReviewCategory turns CDC's own section heading on a correction ("Personal
// Information", "Bank Details", "Documents") into a fixed category, so CDC's words
// are never passed on.
func ReviewCategory(cdcSection string) string {
	s := strings.ToLower(cdcSection)
	for _, kw := range []struct{ word, cat string }{
		{"document", "documents"}, {"cnic", "documents"}, {"signature", "documents"}, {"photo", "documents"},
		{"bank", "bank"}, {"iban", "bank"}, {"address", "address"}, {"nominee", "nominee"},
		{"zakat", "zakat"}, {"fatca", "fatca"}, {"tax", "fatca"}, {"profession", "profession"},
		{"occupation", "profession"}, {"income", "profession"}, {"due diligence", "due_diligence"},
		{"risk", "investment_profile"}, {"broker", "broker_request"}, {"contact", "contact"},
		{"mobile", "contact"}, {"email", "contact"}, {"personal", "personal"}, {"identity", "identity"},
	} {
		if strings.Contains(s, kw.word) {
			return kw.cat
		}
	}
	return "application"
}

// ForCode is the kind of a request refused with a KYC code (ERROR_CODES.md).
// The empty string means the refusal is not one a partner's log carries
// (authentication, unknown routes: the partner's own integration, answered at once).
func ForCode(code string) string {
	switch code {
	case "PYPSX-2413", "PYPSX-2418":
		return Missing
	case "PYPSX-2401", "PYPSX-2402", "PYPSX-2412", "PYPSX-2417":
		return WrongFormat
	case "PYPSX-2414", "PYPSX-2416", "PYPSX-2419", "PYPSX-2422":
		return NotAccepted
	case "PYPSX-2420", "PYPSX-2421":
		return PasswordRule
	case "PYPSX-2428", "PYPSX-2429":
		return Mismatch
	case "PYPSX-2426":
		return NeedsConsent
	case "PYPSX-2424", "PYPSX-2903":
		return NeedsVerify
	case "PYPSX-2427":
		return SessionEnded
	case "PYPSX-2425", "PYPSX-2423":
		return NotNow
	case "PYPSX-2904":
		return TooMany
	case "PYPSX-2901":
		return PyPSXFault
	case "PYPSX-2005", "PYPSX-2006", "PYPSX-2007", "PYPSX-2101", "PYPSX-2102", "PYPSX-2201", "PYPSX-2202", "PYPSX-2203", "PYPSX-2204", "PYPSX-2404":
		return ""
	}
	if strings.HasPrefix(code, "PYPSX-24") {
		return Refused
	}
	return ""
}

// ForJob is the kind of a worker step's error. Order matters: a CDC validation
// error wraps a StepError, so it is matched before the generic cases.
func ForJob(err error) string {
	var (
		hold       *cdcmap.HoldError
		validation *cgp.ValidationError
		protected  *cgp.ProtectedItemError
		cred       *cgp.CredentialRejectedError
		policy     *cgp.PasswordPolicyError
		down       *cgp.UnavailableError
		expired    *cgp.SessionExpiredError
		bio        *cgp.BiometricPendingError
		issue      *cgp.IssueDatePendingError
		loginReq   *cgp.LoginRequirementsError
	)
	var kinded interface{ ErrorKind() string }
	switch {
	case err == nil:
		return ""
	case errors.As(err, &kinded) && kinded.ErrorKind() != "":
		return kinded.ErrorKind() // a step that named its kind (worker.TerminalKind)
	case errors.As(err, &hold), errors.Is(err, journey.ErrMappingRequired):
		return CDCChanged
	case errors.As(err, &policy):
		return PasswordRule
	case errors.As(err, &validation), errors.As(err, &protected), errors.As(err, &cred):
		return CDCRefused
	case errors.As(err, &bio), errors.As(err, &issue), errors.As(err, &loginReq):
		return CDCWaiting
	case errors.Is(err, journey.ErrUnanswered):
		return Missing
	case errors.As(err, &down), errors.As(err, &expired), errors.Is(err, context.DeadlineExceeded):
		return CDCDown
	}
	// steps.classify hands a final error to the worker as worker.Terminal(text), so
	// the type is gone by the time it gets here. These are pyPSX's own fixed
	// prefixes (cgp.ValidationError.Error, ProtectedItemError.Error,
	// steps.ErrBadCredentials), never CDC's words.
	text := strings.ToLower(err.Error())
	for _, p := range []struct{ prefix, kind string }{
		{"cgp validation ", CDCRefused}, {"apex rejected a change to a protected item", CDCRefused},
		{"cgp login failed", CDCRefused},
	} {
		if strings.Contains(text, p.prefix) {
			return p.kind
		}
	}
	var final interface{ Terminal() bool }
	if errors.As(err, &final) && final.Terminal() {
		return Refused // a final refusal pyPSX names itself ("already settled", "not found")
	}
	return PyPSXFault
}

// reValidation is pyPSX's own prefix for CDC's validation (cgp.ValidationError.Error),
// as it reaches the worker inside a step's text: the page, then CDC's first message.
var reValidation = regexp.MustCompile(`cgp validation (\d+)/[^:]*: (.+)`)

// Refusal is the question a CDC validation at a step was about, in pyPSX's words.
type Refusal struct {
	Category string // address, personal, ... (FormCategory of the answer)
	Field    string // pyPSX's key for the question (mailing_province)
	// PyPSXFills: the person never answers it (pyPSX fills it, or it is CDC's own),
	// so there is nothing for them to change and the fault is pyPSX's.
	PyPSXFills bool
}

// RefusedField names the question of a step's CDC validation error (2026-12-09,
// application b4931fa1: the log said "CDC refused this answer" and named no question
// though the worker knew it was "Mailing Address Province"). CDC's message starts
// with its field's label; the label is matched to the item in the CDC form list
// (cdcmap form_list.json) on that page, longest label first, and the item to pyPSX's
// answer key. Only the key is returned, never CDC's words or the person's value. A
// display select with no answer of its own takes its hidden _CODE item's (the
// province follows the city into P52_..._PROVINCE_CODE). ok is false when no label
// matches.
func RefusedField(err error) (r Refusal, ok bool) {
	if err == nil {
		return r, false
	}
	m := reValidation.FindStringSubmatch(err.Error())
	if m == nil {
		return r, false
	}
	page, msg := m[1], strings.ToLower(strings.TrimSpace(m[2]))
	items := cdcmap.Form().Items
	onPage := func(it cdcmap.FormItem) bool { return strings.SplitN(it.Step, ".", 2)[0] == page }
	var hit *cdcmap.FormItem
	for i := range items {
		it := &items[i]
		if !onPage(*it) || it.Label == "" || !strings.HasPrefix(msg, strings.ToLower(it.Label)) {
			continue
		}
		if hit == nil || len(it.Label) > len(hit.Label) {
			hit = it
		}
	}
	if hit == nil {
		return r, false
	}
	answer := hit.Answer
	if answer == "" {
		for _, it := range items {
			if onPage(it) && it.ID == hit.ID+"_CODE" && it.Answer != "" {
				answer = it.Answer
			}
		}
	}
	r.PyPSXFills = hit.PyPSX == "filled" || hit.PyPSX == "cdc"
	parts := strings.Split(answer, ".")
	switch {
	case len(parts) >= 3:
		r.Category, r.Field = FormCategory(parts[0], parts[1]), parts[len(parts)-1]
	case len(parts) >= 1 && parts[0] != "":
		r.Category, r.Field = SectionCategory(parts[0]), parts[len(parts)-1]
	}
	if r.Field == "" {
		return r, false
	}
	return r, true
}

// White-label words (Step 1b, issue #8, owner 2026-12-04): no sentence here names
// "pyPSX's page" or "the pyPSX page"; the person's page is the hosted verification page,
// whoever's brand it wears (TestErrorWordsAreWhiteLabel).
//
// DescribeFor is Describe for an application's onboarding mode (plain, sealed,
// hosted or ""): where the person reads CDC's corrections depends on it (partner
// report #10, 2026-11-30: the sentence said "on pyPSX's page" to partners whose
// people never see pyPSX's page. Since 2026-12-09 (owner, known-issues #531) the person
// sends the corrections from the hosted verification page.
func DescribeFor(kind, mode string) string {
	if kind == CDCCorrection {
		switch mode {
		case "hosted":
			return "CDC reviewed the application and asked for corrections. The person sees CDC's notes on the hosted verification page, makes the corrections there and sends them to CDC."
		case "plain", "sealed":
			return "CDC reviewed the application and asked for corrections. CDC's notes are in the application's remarks; the person makes and sends the corrections on the hosted verification page (open it with a new handoff link)."
		}
	}
	return Describe(kind)
}

// Describe is the fixed sentence a partner may show for a kind. It never carries
// the person's details or CDC's words.
func Describe(kind string) string {
	return map[string]string{
		Missing:         "A required answer or document was not given.",
		WrongFormat:     "An answer was in the wrong form.",
		NotAccepted:     "An answer was not one of the accepted choices.",
		PasswordRule:    "The new CDC password does not meet CDC's rules.",
		Mismatch:        "The details do not match the ones pyPSX holds for this person.",
		NeedsConsent:    "An agreement or declaration must be accepted first.",
		NeedsVerify:     "The person must verify on the hosted verification page first.",
		SessionEnded:    "The secure session ended. Open the verification page again from your app; answers are saved.",
		NotNow:          "The step could not run now. Try again in a moment.",
		TooMany:         "Too many attempts. Wait before trying again.",
		Refused:         "pyPSX refused the request.",
		CDCRefused:      "CDC refused this answer. The person must change it on the verification page.",
		CDCWaiting:      "CDC needs the person to finish a check before it continues.",
		CDCChanged:      "CDC changed this part of its form. The step continues once pyPSX has updated it; nothing to do.",
		CDCDown:         "CDC's portal did not answer. pyPSX tries again by itself.",
		CDCCorrection:   "CDC reviewed the application and asked for corrections. CDC's notes are on the application; the person makes and sends the corrections on the hosted verification page.",
		CDCRejected:     "CDC rejected the application.",
		PyPSXFault:      "pyPSX could not finish this step. It is safe to try again.",
		IBANNotVerified: "CDC has not verified the bank account yet, so it did not take the application. Check the IBAN, or submit again later.",
		CDCHeld:         "CDC did not take the application yet. Nothing was sent; submit again later.",
	}[kind]
}
