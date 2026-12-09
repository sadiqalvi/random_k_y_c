package cgp

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Session is the transport the CGP flows drive (a port of the parts of CgpSession
// that flow/*.py use). The production implementation runs each Submit through the
// browser's OWN context (single identity, in-page apex.submit) — see the
// browser-backed adapter in internal/steps. Tests use a fake, so the whole
// sub-step sequence + its guards are verifiable offline.
type Session interface {
	// Get returns a page's rendered HTML (no submit, no side effects).
	Get(ctx context.Context, url string) (string, error)
	// Submit performs one APEX submit and returns the classified result.
	Submit(ctx context.Context, spec SubmitSpec) (SubmitResult, error)
	// ReadLiveValue types items and reads back a value a CGP Dynamic Action/AJAX
	// fills in (e.g. the bank name for an IBAN). No submit. Never fails the caller —
	// returns ("", nil) on timeout/navigation/lookup error (port of transport.read_live_value).
	ReadLiveValue(ctx context.Context, url string, items map[string]string, waitForItem string) (string, error)
	// DeriveValues types setItems and reads back the values CGP's own Dynamic
	// Action computes for readItems (e.g. province code from city). No submit.
	DeriveValues(ctx context.Context, url string, setItems map[string]string, readItems []string) (map[string]string, error)
	// ReadPageSchema returns every rendered form item as the live DOM presents it
	// (kind, value, options, visible, readonly, required). Port of transport.read_page_schema.
	// setItems optionally fires change so Dynamic Actions settle before the read.
	ReadPageSchema(ctx context.Context, url, prefix string, setItems map[string]string) ([]PageSchemaItem, error)
	// ReadPagePrompts reads CDC *_LABEL prompt items (hidden inputs whose wrapper
	// visibility matters). Port of transport.read_page_prompts. A nil map value
	// means the id is absent from this render's markup.
	ReadPagePrompts(ctx context.Context, url string, itemIDs []string, setItems map[string]string) (map[string]*PagePrompt, error)
	// ReadDomDiagnostics returns every visibility measure for the named items with
	// no verdict. Port of transport.read_dom_diagnostics.
	ReadDomDiagnostics(ctx context.Context, url string, itemIDs []string, setItems map[string]string) (map[string]DomDiagnostic, error)
}

// IdentitySession is retained as an alias so existing references keep compiling.
type IdentitySession = Session

// SubmitSpec mirrors session.submit's parameters.
type SubmitSpec struct {
	// RequestAlternatives are the map's other names for Request; the browser
	// submits whichever of Request and these the page shows (cdcmap.Action).
	RequestAlternatives []string
	// ItemAlternatives are other CDC names for an item (cdcmap.Field.Aliases);
	// the browser sends whichever the page renders (owner, 2026-10-30: nothing
	// is deleted from the map, CDC may go back to an old name).
	ItemAlternatives map[string][]string
	// OptionalItems are sent only when the page renders them: fields CDC may
	// no longer show (cdcmap.MayBeAbsent) and answers to questions CDC added.
	OptionalItems []string
	// After marks a press made again because CDC refused the first one for a
	// tick it shows only then (cdcmap.AfterProceed / AfterSave). The render
	// before it is observed as such; it is never pressed a third time.
	After string
	// AgentPass marks a submit made for a page the repair agent mapped, or the
	// press made again after one (agent_pages.go). It never starts another round.
	AgentPass bool
	// OpenedFrom is the page a dialog read by the walk was opened from; it goes
	// on the reading (cdcmap.Observation.From). Reads only.
	OpenedFrom string
	// CDCMapVersion identifies the reviewed metadata used for this submit.
	CDCMapVersion string
	URL           string
	PageID        string
	Request       string
	Items         map[string]string
	// Expect is a substring the success message must contain; ExpectRedirect
	// requires a redirect. Exactly one must be set (mirrors session.submit).
	Expect         string
	ExpectRedirect bool
	// FireChangeFor names items whose CGP Dynamic Action must be allowed to run
	// (e.g. changing P50_EMAIL_ADDRESS / P50_MOBILE_NUMBER re-computes verification
	// state and re-opens SSP-locked fields).
	FireChangeFor []string
	// ClickLabel, when set, submits by clicking the dialog button with this label
	// (letting CGP's own page decide the request fired) instead of naming Request
	// — used where the wire request is discovered at runtime, e.g. a delete dialog.
	ClickLabel string
	// ObserveStep, for a page read only: the sub-step the map records this
	// reading under when CDC's address names none (HubBrokerStep).
	ObserveStep string
	// SkipNavigate submits on the page the browser is ALREADY on, without a fresh
	// render of URL. Signup's Register uses it: the warm window is already sitting on
	// page 66 (arrived via the page-65 redirect that dispatched the OTP), and
	// re-navigating there could re-dispatch the OTP and strand the code the user just
	// received. Only meaningful for a live, warm, browser-backed session.
	SkipNavigate bool
	// AwaitChangeRequests waits, after the FireChangeFor fill, until the page has
	// no requests in flight (bounded) before submitting. The CNIC issue date sets
	// it: CDC checks that date with NADRA from the date field's own action,
	// and 2026-10-27 live showed Next going out under a second after the fill and
	// CDC keeping the date unchecked (not locked) on step 1, three times. So does
	// 52.2 when a city's province was not read beforehand (SubmitAddress): CDC's
	// action on the city fills the province (2026-12-09).
	AwaitChangeRequests bool
	// ChangeOnly presses no button. It sets the FireChangeFor items as typing does
	// and lets the page submit CDC's own change handler makes go through (the
	// session aborts every other submit), then waits for the page to come back.
	// Page 50's mobile number (read 2026-11-13, cdc-walk -probe-change): the
	// handler runs a server check (P50_MOBILE_NUMBER, P50_RELATIVE_CNIC) and then
	// submits the page; only after that page does CDC draw "Generate OTP"
	// (SMS_OTP) and the code box, and record the number's owner (P50_BELONG_TO is
	// not drawn for a SIM registered to the CNIC). The session had aborted that
	// submit on every press ("fetch: aborting unarmed submit"), so CDC answered
	// every mobile press with "Mobile Number Belongs To must be selected".
	ChangeOnly bool
	// RequireItem, with SkipNavigate, guards that this APEX item exists on the
	// current page before dispatching — so a Register never fires on the wrong page
	// if the warm window has drifted. An absent item surfaces as SessionExpired.
	RequireItem string
	// SkipValidate omits validate:true on apex.submit (port of session.submit
	// validate=False). Draft saves must not force validation — CGP's real
	// "Save As Draft" button never sets it (confirmed live 2026-08).
	SkipValidate bool
}

// SubmitResult is a classified CGP reply (subset of CgpResponse).
type SubmitResult struct {
	OK             bool
	Raw            string
	Redirect       string
	NextQuery      map[string]string // query params carried forward by a redirect
	SuccessMessage string
	Errors         []string
}

// IdentityFlow drives CGP page 50's sub-steps over an IdentitySession (port of
// flow/identity.IdentityFlow). Each method submits ONE sub-step; the caller (a
// job per API call) holds state across the human OTP pauses.
type IdentityFlow struct{ S IdentitySession }

// ReadState reads everything page 50 already knows — one GET, no submit.
func (f IdentityFlow) ReadState(ctx context.Context, c IdentityContext) (VerificationState, error) {
	body, err := mappedGet(ctx, f.S, c.URL())
	if err != nil {
		return VerificationState{}, err
	}
	vs := ParseIdentityState(body)
	vs.ReadStep = c.CurrentStep
	if vs.AccountType == "" {
		vs.AccountType = strings.ToUpper(strings.TrimSpace(c.AccountType))
	}
	return vs, nil
}

// ReadStateAcrossSubSteps reads every sub-step and merges. One GET is NOT enough:
// the Y/N flags are on every render but the status TEXT and the IBAN's state are
// per-sub-step. The reads are independent GETs on one authenticated session, so
// they run concurrently; a sub-step that fails contributes nothing rather than
// failing the whole read (port of read_state_across_sub_steps).
func (f IdentityFlow) ReadStateAcrossSubSteps(ctx context.Context, c IdentityContext) VerificationState {
	steps := []string{StepBiometric, StepEmail, StepMobile, StepIBAN}
	results := make([]VerificationState, len(steps))
	ok := make([]bool, len(steps))
	var wg sync.WaitGroup
	for i, step := range steps {
		wg.Add(1)
		go func(i int, step string) {
			defer wg.Done()
			if st, err := f.ReadState(ctx, c.WithStep(step)); err == nil {
				results[i], ok[i] = st, true
			}
		}(i, step)
	}
	wg.Wait()
	var parts []VerificationState
	for i := range steps {
		if ok[i] {
			parts = append(parts, results[i])
		}
	}
	return MergeStates(parts)
}

// GotoStep walks to a sub-step without submitting — exactly what CGP's own "Next"
// does on a sub-step with nothing left to do. Used to skip a channel the
// registration OTP already verified; never to jump over one that still needs an OTP.
func (f IdentityFlow) GotoStep(ctx context.Context, c IdentityContext, step string) (IdentityContext, error) {
	moved := c.WithStep(step)
	if _, err := mappedGet(ctx, f.S, moved.URL()); err != nil {
		return c, err
	}
	return moved, nil
}

// AcknowledgeBiometric fires BIO_Next — advances CGP past the biometric gate that
// CDC Access already confirmed in-app (this does not itself verify).
func (f IdentityFlow) AcknowledgeBiometric(ctx context.Context, c IdentityContext) (IdentityContext, error) {
	res, err := f.submit(ctx, SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, Request: identityAction("next").Request, RequestAlternatives: identityAction("next").Alternatives,
		Items: map[string]string{identityField("uin"): c.CNIC}, ExpectRedirect: true,
	})
	if err != nil {
		return c, err
	}
	return IdentityContextFromQuery(res.NextQuery, c), nil
}

// SendEmailOTP dispatches the e-mail OTP (first verification OR a change). The
// FireChangeFor lets CGP's Dynamic Action on P50_EMAIL_ADDRESS clear the stale
// verified state client-side, so the payload never pairs a new address with an
// old "verified=Y".
func (f IdentityFlow) SendEmailOTP(ctx context.Context, c IdentityContext, email string) (IdentityContext, error) {
	res, err := f.submit(ctx, SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, Request: identityAction("send_email").Request,
		Items:         map[string]string{identityField("email_address"): email},
		Expect:        identityAction("send_email").Success,
		FireChangeFor: []string{identityField("email_address")},
	})
	if err != nil {
		return c, err
	}
	return IdentityContextFromQuery(res.NextQuery, c), nil
}

// VerifyEmailOTP submits the e-mail code.
func (f IdentityFlow) VerifyEmailOTP(ctx context.Context, c IdentityContext, otp string) (IdentityContext, error) {
	res, err := f.submit(ctx, SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, Request: identityAction("verify_email").Request,
		Items:  map[string]string{identityField("email_otp"): otp},
		Expect: identityAction("verify_email").Success,
	})
	if err != nil {
		return c, err
	}
	return IdentityContextFromQuery(res.NextQuery, c), nil
}

// SubmitMobileNumber puts the number into CDC's mobile step as a person typing it
// does: CDC's own change handler checks it and submits the page, and the page that
// comes back draws "Generate OTP" and the code box (or shows the number verified).
// No button is pressed (SubmitSpec.ChangeOnly). Read live 2026-11-13 with
// cdc-walk -probe-change: before it, 50.3 drew only "Verify Mobile Number"; after
// it, "Generate OTP" (SMS_OTP), P50_SMS_OTP and "Verify Mobile Number".
func (f IdentityFlow) SubmitMobileNumber(ctx context.Context, c IdentityContext, mobile string) (SubmitResult, error) {
	return f.S.Submit(ctx, SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, ChangeOnly: true,
		Items:         map[string]string{identityField("mobile_number"): mobile},
		FireChangeFor: []string{identityField("mobile_number")},
	})
}

// ownerChange: the owner's own change handler records it on CDC (a server call on
// P50_BELONG_TO), so a chosen owner other than Self is set with its change event.
// Self is CDC's own default for a SIM registered to the CNIC, where CDC does not
// draw the select at all (2026-11-13).
func ownerChange(belongsTo string) []string {
	if belongsTo == "" || belongsTo == OwnerSelf {
		return nil
	}
	return []string{identityField("belong_to")}
}

// SendSMSOTP presses "Generate OTP" (SMS_OTP) on the page SubmitMobileNumber left:
// the number is already CDC's, so it is filled quietly, and an owner other than
// Self is set with its own change event (ownerChange). Until 2026-11-13 the
// number's change was fired here, and CDC's page submit that it makes was aborted
// by the session; CDC still sent a code, but never recorded the owner.
func (f IdentityFlow) SendSMSOTP(ctx context.Context, c IdentityContext, mobile, belongsTo, relativeCNIC, relativeName string, declarationAccepted bool) (IdentityContext, error) {
	if belongsTo == "" {
		belongsTo = OwnerSelf
	}
	items, err := MobileItems(mobile, belongsTo, relativeCNIC, relativeName, declarationAccepted)
	if err != nil {
		return c, err
	}
	res, err := f.submit(ctx, SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, Request: identityAction("send_mobile").Request, Items: items,
		Expect:        identityAction("send_mobile").Success,
		FireChangeFor: ownerChange(belongsTo),
	})
	if err != nil {
		return c, err
	}
	return IdentityContextFromQuery(res.NextQuery, c), nil
}

// VerifyMobileByPMD is pressed after SubmitMobileNumber when CDC still draws only
// "Verify Mobile Number" (owner on CDC's own page, 2026-11-18: the number re-typed,
// then Verify, then "Generate OTP" appeared). The number is CDC's since that submit,
// so it goes quietly (its change would run CDC's handler and page submit again);
// an owner other than Self is set with its own change event (ownerChange).
//
// VerifyMobileByPMD presses "Verify Mobile Number" with the number, its owner and no
// code, on a mobile step that draws no SMS_OTP button (VerificationState.MobileByPMD;
// read live 2026-11-13, CDC_PROTECTED I12): what a person on CDC's own page does.
// CDC checks the number against the SIMs registered to the CNIC. Its postcondition
// is the redirect every page-50 press answered with that day; CDC's verdict is read
// from page 50 afterwards by the caller (P50_PMD_VERIFIED and its status words).
//
// The owner (P50_BELONG_TO) is required: the first live press sent the number alone
// and CDC answered "Mobile Number Belongs To must be selected" and "Provided Mobile
// Number is not registered with the CNIC" (2026-11-13 20:35). P50_BELONG_TO is not
// on the page until CDC's change handler on P50_MOBILE_NUMBER re-opens it (as for
// SendSMSOTP), so the number's change is fired first and its requests awaited
// before the owner is filled (G6's pattern).
func (f IdentityFlow) VerifyMobileByPMD(ctx context.Context, c IdentityContext, mobile, belongsTo, relativeCNIC, relativeName string, declarationAccepted bool) (SubmitResult, error) {
	if belongsTo == "" {
		belongsTo = OwnerSelf
	}
	items, err := MobileItems(mobile, belongsTo, relativeCNIC, relativeName, declarationAccepted)
	if err != nil {
		return SubmitResult{}, err
	}
	owner := ownerChange(belongsTo)
	return f.submit(ctx, SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, Request: identityAction("verify_mobile_pmd").Request,
		Items: items, ExpectRedirect: true,
		FireChangeFor: owner, AwaitChangeRequests: len(owner) > 0,
	})
}

// VerifySMSOTP submits the mobile code. It MUST re-supply the mobile number, not
// just the OTP: unlike the e-mail address — which CGP pre-fills on every page-50
// render, so verify_email can carry the OTP alone — CGP does NOT persist
// P50_MOBILE_NUMBER across a fresh render. A verify that carried only P50_SMS_OTP
// was rejected by the portal with "Provided Mobile Number is not registered with
// the CNIC. Please provide registered Mobile Number" (observed live 2026-09-22):
// the number field came back empty, so CDC validated the OTP against nothing. We
// re-supply the number (and, for family/business, the owner) exactly as the
// still-filled form a human clicks Verify on would carry.
//
// VerifySMSOTP fills the number CDC holds, the owner (only where CDC draws it) and
// the code, and presses "Verify Mobile Number". 2026-11-13: the code verify had
// left the owner out for Self, then fired the number's change, which CDC's own
// handler answers with a page submit the session aborted; neither reached CDC.
// The owner is recorded at the send, when the number is submitted
// (SubmitMobileNumber); here nothing is changed, as a person only types the code.
func (f IdentityFlow) VerifySMSOTP(ctx context.Context, c IdentityContext, mobile, otp, belongsTo, relativeCNIC, relativeName string, declarationAccepted bool) (IdentityContext, error) {
	if belongsTo == "" {
		belongsTo = OwnerSelf
	}
	spec := SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, Request: identityAction("verify_mobile").Request,
		Expect: identityAction("verify_mobile").Success,
	}
	// Every owner, Self too (owner, 2026-11-13: "Myself is the default; if the user
	// selects another, we replace it"). The Self case used to carry only the number
	// and the code, on the untested belief that CDC's locked P50_BELONG_TO already
	// read Self; CDC answered "Mobile Number Belongs To must be selected" (live
	// 2026-11-13 20:53, CDC_PROTECTED I4/I12). So the number's change handler runs
	// first, its requests are awaited, then the owner and the code are filled.
	items, err := MobileItems(mobile, belongsTo, relativeCNIC, relativeName, declarationAccepted)
	if err != nil {
		return c, err
	}
	items[identityField("sms_otp")] = otp
	spec.Items = items
	// The number is NOT changed again here: CDC holds it since the send
	// (SubmitMobileNumber), and a person enters only the code. Re-firing the
	// number's change runs CDC's handler again (its server check and page submit),
	// the risk the 2026-09-25 replay note records (extra codes, each voiding the
	// last).
	//
	// The owner is chosen with its change event, every owner, Self too: after
	// "Generate OTP" CDC draws Belongs To beside the code box and a person selects
	// it before Verify (owner on CDC's own page, 2026-11-18). Where CDC does not draw
	// it (a SIM registered to the CNIC, 2026-11-13) the fill finds no item and only
	// the number and the code go.
	spec.FireChangeFor = []string{identityField("belong_to")}
	spec.AwaitChangeRequests = true
	res, err := f.submit(ctx, spec)
	if err != nil {
		return c, err
	}
	return IdentityContextFromQuery(res.NextQuery, c), nil
}

// LookupBankName reads back the bank name CGP's live AJAX resolves an IBAN to (no
// submit). "" if it doesn't resolve — callers must not block on it, only use it to
// fill P50_BANK_NAME when available.
func (f IdentityFlow) LookupBankName(ctx context.Context, c IdentityContext, iban string) (string, error) {
	// Only the first 8 characters are needed to resolve the bank: a Pakistani IBAN
	// is PK + 2 check digits + a 4-char bank code (positions 5–8) + the account, so
	// CGP's AJAX has everything it needs to fill P50_BANK_NAME from those 8 alone.
	// Typing the whole IBAN just to look up the bank is slower for no gain.
	probe := NormalizeIBAN(iban)
	if len(probe) >= 8 {
		prefix := probe[:8]
		val, err := mappedReadValue(ctx, f.S, c.URL(), map[string]string{identityField("iban"): prefix}, identityField("bank_name"))
		if err == nil && val != "" {
			return val, nil
		}
	}
	// Fallback to full 24-char IBAN if prefix alone did not resolve
	if len(probe) == 24 {
		return mappedReadValue(ctx, f.S, c.URL(), map[string]string{identityField("iban"): probe}, identityField("bank_name"))
	}
	return "", nil
}

// NormalizeIBAN strips spaces and upper-cases an IBAN so it matches CGP's mask
// (PK00XXXX0000000000000000, 24 chars, no spaces). A user typing "PK36 MEZN …" is
// otherwise rejected as "not a valid IBAN format".
func NormalizeIBAN(iban string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(iban), " ", ""))
}

// pakistanIBAN: PK, 2 check digits, a 4-letter bank code, 16 account digits.
var pakistanIBAN = regexp.MustCompile(`^PK[0-9]{2}[A-Z]{4}[0-9]{16}$`)

// CheckPakistanIBAN normalizes an IBAN (upper case, no spaces) and refuses one
// that is not a Pakistani IBAN, before any CDC request (owner, 2026-10-28:
// one rule on the API for the hosted page and partners alike).
func CheckPakistanIBAN(iban string) (string, error) {
	n := NormalizeIBAN(iban)
	if !pakistanIBAN.MatchString(n) {
		return n, fmt.Errorf("Enter a Pakistani IBAN: PK, 2 digits, the 4-letter bank code and 16 digits (24 characters)")
	}
	return n, nil
}

// VerifyIBAN submits the final page-50 sub-step (RAAST). bankName (from
// LookupBankName) is submitted alongside the IBAN — CGP's own real submission
// includes P50_BANK_NAME/_1, and omitting it risks submitting a required field
// empty. Returns the raw result; page 50 is done after this.
func (f IdentityFlow) VerifyIBAN(ctx context.Context, c IdentityContext, iban, bankName string) (SubmitResult, error) {
	items := map[string]string{identityField("iban"): NormalizeIBAN(iban)}
	if bankName != "" {
		items[identityField("bank_name")] = bankName
		items[identityField("bank_name_1")] = bankName
	}
	return f.submit(ctx, SubmitSpec{
		URL: c.URL(), PageID: identityPageMap.ID, Request: identityAction("verify_iban").Request,
		Items: items, ExpectRedirect: true,
	})
}
