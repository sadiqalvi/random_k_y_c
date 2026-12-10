package kycstate

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// Version names this evaluator's rules; a stored evaluation carries it.
// kycstate/2 (Gate 5): form_open, the drawer's step and the switch action from state.
// kycstate/3 (Phase B1, 2026-11-30): next is the form while the verifications are
// done from the header's Verify panel (verify_badge, verification), the #510 stages
// for an application with another broker, the NADRA read as a submit prerequisite.
const Version = "kycstate/3"

// Input is everything Evaluate reads. The caller loads it; Evaluate does no I/O.
type Input struct {
	ApplicationID string
	// RequestedType is the type on record (kyc_applications.account_type).
	RequestedType string
	Truth         CDCTruth
	TruthVersion  int64
	// Draft is kyc_drafts' sections (the applicant's answers, written by kyc-api).
	Draft     map[string]json.RawMessage
	Documents []DocumentProof
	Signals   Signals
	Now       time.Time
}

// DocumentProof is one active uploaded file (store.DocumentProof, mapped by the caller).
type DocumentProof struct {
	Kind       string
	SHA256     string
	SlotStatus string // not_sent, sent, listed, rejected, deleted
	BytesGone  bool   // the sealed bytes are past their week (E15)
}

// Signals are pyPSX's own facts, not CDC's: they decide the steps before CDC has
// anything to say.
type Signals struct {
	EmailProved           bool   // the email code pyPSX sent was entered
	Path                  string // "new", "existing", "returning", "reset" (asked to reset the CDC password) or ""
	CDCAccountExists      bool   // CDC answered "User Already Exist", or pyPSX holds a sign-in
	ReuseAvailable        bool   // a kept, proven CDC sign-in
	RegistrationCodesSent bool   // CDC sent the two sign-up codes (page 65)
	Registered            bool   // pyPSX's Register on page 66 went through
	CodeRefused           string // "email" or "mobile": CDC refused the last code
	SubmissionRunning     bool
	SubmissionFailed      bool
	CheckingCDC           bool // a read of CDC's home is queued or running
	WaitingForCDCUpdate   bool // a CDC page change holds this application
	// ResetPending: the newest flow job left a password reset (page 94) whose codes
	// are fresh and the person has not come back from (H28).
	ResetPending bool
	// CDCAnsweredExisting: page 63 was refused with "User Already Exist" (H31).
	CDCAnsweredExisting bool
	// Mode is how the application is onboarded (migration 0028, F21): plain (the
	// partner's own API, no pyPSX email code), sealed, hosted, or "" (not recorded).
	Mode string
	// NadraRead: CDC's form (NADRA's details and every form page) has been read once
	// (a completed schema form_pages job). Phase B1: no longer a wait before the form,
	// a submit prerequisite for the hosted page and the secure fields (nadra_not_read).
	NadraRead bool
	// CodeSent / CodeSentAt: the channel whose CDC code was sent last and is not
	// verified yet ("email", "mobile"; "register" for the two sign-up codes), and
	// when. The Verify panel says the codes are on their way, or have expired (B1).
	CodeSent   string
	CodeSentAt time.Time
	// IssueDateRefused: the newest date-of-issue step sent to CDC was refused (owner,
	// 2026-12-06: the date was refused and nothing said so). CDC's page 50 read keeps the
	// date step NOT_STARTED after a wrong date, so the gate alone never showed it.
	IssueDateRefused bool
	// RegistrationStopped: a sign-up job failed or was superseded. pyPSX's background
	// chain then registers no more (api driveVerification), so no codes are on their way.
	RegistrationStopped bool
}

// FormReader is the version of CDC's form read that also records CDC's display-only
// items (2026-10-28); an older read counts as not read (api.formReader).
const FormReader = 2

// CodeTTL is how long a CDC code is taken (fake-cdc's 240 s, CDC_PROTECTED P9; the
// owner's "codes expire in 4 minutes", 2026-11-30).
const CodeTTL = 4 * time.Minute

// ModePlain: the partner's own API calls; pyPSX's email code is never asked.
const ModePlain = "plain"

// Journey is Evaluate's output: one versioned, server-driven description of the
// application (ERRATA D11, G2e). Partner apps, Elements and hosted.html render it as
// data: which step, which checks and what CDC still needs, with no rule of their own.
type Journey struct {
	Version       string `json:"version"`
	ApplicationID string `json:"application_id"`
	StateVersion  int64  `json:"state_version"`
	// AccountType is CDC's type when CDC has shown one, else the type on record.
	AccountType   string `json:"account_type"`
	RequestedType string `json:"requested_type,omitempty"`
	// TypeSwitch: the type on record differs from CDC's. A switch on page 113 after
	// registration is not offered until #312 is proven on fake-CDC (G2f). Its
	// Reason is shown to people: plain words only (#9).
	TypeSwitch *TypeSwitch `json:"type_switch,omitempty"`

	Stage  string `json:"stage"`  // canonical stage, see the Stage* constants
	Status string `json:"status"` // the partner-facing status
	Next   string `json:"next"`   // the step to show
	Action string `json:"action"` // continue, wait, none
	// CheckingCDC: a read of CDC's home is queued or running; the route goes on.
	CheckingCDC bool `json:"checking_cdc"`
	// Page50Unread: kycstate.Page50Unread, for kyc-api's own read (not sent).
	Page50Unread bool `json:"-"`
	// FormOpen: form-first (canonical-state spec §4.1.1, F17): the questionnaire and
	// the documents can be filled now, whatever the drawer still has to verify. Closed
	// only while CDC holds a submitted, approved, opened or rejected application, a
	// submission runs, or a CDC page change holds the application. Also closed on the
	// existing-account path until CDC's sign-in (owner, 2026-12-01: CDC's home may hold
	// an application pending or opened elsewhere, or a draft to continue).
	FormOpen bool `json:"form_open"`
	// IntakeSaved: the intake (date of issue, IBAN) is kept; a first screen never asks
	// it again (Case A, owner 2026-12-01; kycstate.EntryFor).
	IntakeSaved bool `json:"intake_saved"`

	Gates     []Gate              `json:"gates"`
	Drawer    FloatingDrawerState `json:"drawer"`
	Sections  []SectionReq        `json:"sections"`
	Documents []DocumentReq       `json:"documents"`
	// DocumentSlots: every document the person may give, required and optional,
	// with its rule as data (Phase A3, owner 2026-11-30, Q5): a page shows the
	// required ones first and the rest under "Add more documents (Optional)", and
	// decides again while the person types (reference.DocumentSlot).
	DocumentSlots []DocumentSlotUI `json:"document_slots"`

	CanSubmit      bool       `json:"can_submit"`
	SubmitBlockers []string   `json:"submit_blockers,omitempty"`
	Warnings       []string   `json:"warnings,omitempty"`
	Remarks        []RemarkUI `json:"remarks,omitempty"`
	Actions        []Action   `json:"actions"`

	// VerifyBadge is the number on the header's Verify button (Phase B1, owner
	// 2026-11-30): the verifications still to do. An IBAN CDC took but has not
	// confirmed is not one (D4, G5b).
	VerifyBadge int `json:"verify_badge"`
	// Verification is what the Verify panel shows, the same on the hosted page and in
	// the Elements group 'verification' (D11).
	Verification VerifyPanel `json:"verification"`
	// Notice: plain words for a page to show instead of the form, with its code
	// (#510: pending_at_other_broker, broker_connect).
	Notice *Notice `json:"notice,omitempty"`
}

// VerifyPanel is the header Verify panel (Phase B1).
type VerifyPanel struct {
	Items []VerifyItem `json:"items"`
	// Notice: beside the Verify button while a CDC code waits to be entered, or
	// once it has expired (CodeTTL).
	Notice string `json:"notice,omitempty"`
	// CodeExpired: the code sent last is past CodeTTL; Resend sends a new one.
	CodeExpired bool `json:"code_expired,omitempty"`
}

// VerifyItem is one verification in the panel, in CDC's order.
type VerifyItem struct {
	Key   string `json:"key"`   // account, issue_date, biometric, email, mobile, iban
	Label string `json:"label"` // plain words
	// Status: done; due (the one to do now); later (after an earlier one); pending
	// (CDC took it and has not confirmed it yet: the IBAN, never counted, D4).
	Status string `json:"status"`
	// Step is the step that completes it now (drawer.step's words), on the due item.
	Step string `json:"step,omitempty"`
	// Code: the person enters a code CDC sends here; a page offers Resend.
	Code bool `json:"code,omitempty"`
	// Error is why CDC refused what pyPSX sent (status failed), in plain words.
	Error string `json:"error,omitempty"`
	// CodesComing (the account item, due): pyPSX is registering in the background and
	// CDC's two codes are on their way. The pages open the code boxes now, with Resend
	// waiting until CDC has sent them (owner, 2026-12-06: "with the email and sms otp
	// already open so that i can enter them").
	CodesComing bool `json:"codes_coming,omitempty"`
}

// Verify item statuses.
const (
	VerifyDone = "done"
	// VerifyAuto: pyPSX does it in the background from what the person gave (the date of
	// issue, the IBAN, a held sign-in); nothing to press (owner, 2026-12-06).
	VerifyAuto = "auto"
	// VerifyFailed: CDC refused what pyPSX sent; Error says why, and the item's step takes a
	// corrected value.
	VerifyFailed  = "failed"
	VerifyDue     = "due"
	VerifyLater   = "later"
	VerifyPending = "pending"
)

// Notice is a page's words for a stage that replaces the form (#510).
type Notice struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// The #510 words (owner, 2026-11-30): plain, customer-safe (no CDC page, item or
// broker code), the same on every page.
const (
	PendingElsewhereNotice = "You already have an application with CDC that is waiting for approval. CDC accepts an application for another broker only after the first one is approved. Once CDC approves it, come back here to connect your account to this broker."
	OpenedElsewhereNotice  = "You already have an approved CDC account. You do not need to fill in the form again: answer this broker's questions and connect your account."
	// CodesSentNotice is shown beside the Verify button (owner, 2026-11-30, Q1).
	CodesSentNotice   = "Verification codes sent — enter them as soon as they arrive (codes expire in 4 minutes) so we can verify your details early."
	CodeExpiredNotice = "Your verification code has expired. Use Resend to get a new one."
)

type TypeSwitch struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// Stages.
const (
	StageRegistration     = "registration"
	StageIdentity         = "identity"
	StageForm             = "form"
	StageSubmitting       = "submitting"
	StageSubmissionFailed = "submission_failed"
	StageSubmitted        = "submitted"
	StageUnderReview      = "under_review"
	StageNeedsCorrection  = "needs_correction"
	StageApproved         = "approved"
	StageAccountOpened    = "account_opened"
	StageRejected         = "rejected"
	StageWaiting          = "waiting_for_cdc_update"
	// #510 (Phase B1): another broker's application waits for CDC's approval; the
	// form is closed and nothing can be submitted until CDC approves it.
	StagePendingElsewhere = "pending_at_other_broker"
	// #510: CDC approved an account with another broker; this broker is connected
	// to it (page 62's broker request), never the whole form again.
	StageBrokerConnect = "broker_connect"
)

// Gate is one of page 50's checks for this account type.
type Gate struct {
	Key          string     `json:"key"` // issue_date, liveness, email, mobile, iban
	Status       GateStatus `json:"status"`
	Required     bool       `json:"required"`
	BlocksSubmit bool       `json:"blocks_submit"`
	Contract     string     `json:"contract"` // the v2 contract that proves it
}

// FloatingDrawerState drives the verification pill of the hosted page and the
// partner SDK (canonical-state spec §3), from CDC's own flags only.
type FloatingDrawerState struct {
	Visible bool   `json:"visible"`
	Mode    string `json:"mode"` // VERIFY_GATES, EXISTING_ACCOUNT_LOGIN, EXISTING_ACCOUNT_RESET, NONE
	// Step is the verification the pill opens now (a Journey.Next of the registration
	// or identity stage: email_code, register, register_codes, sign_in, reuse,
	// recover, issue_date, biometric, identity), "" when none is due.
	Step string `json:"step,omitempty"`
	// OTPGate: email and mobile together.
	OTPGate GateStatus `json:"otp_gate"`
	// IdentityGate: the issue date, the mobile and the IBAN (PENDING while CDC has
	// not verified the IBAN; it does not block, D4).
	IdentityGate       GateStatus        `json:"identity_gate"`
	BiometricRequired  bool              `json:"biometric_required"` // Normal only
	BiometricGate      GateStatus        `json:"biometric_gate"`
	BiometricHelp      *BiometricPrompt  `json:"biometric_help,omitempty"`
	MobileScrutinyForm bool              `json:"mobile_scrutiny_form"`
	MobileFields       []FieldDescriptor `json:"mobile_fields,omitempty"`
	ActionableErrors   []FieldError      `json:"actionable_errors,omitempty"`
}

type BiometricPrompt struct {
	Instructions  []string `json:"instructions"`
	CanConfirmNow bool     `json:"can_confirm_now"` // the date is checked: the liveness check can be done
	StatusMessage string   `json:"status_message"`
	Contract      string   `json:"contract"` // 50/next: step_advanced + date_locked + liveness_done
}

type FieldError struct {
	Gate    string `json:"gate"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// Item is the CDC item it belongs to, so a page draws the error beside it.
	Item string `json:"item,omitempty"`
}

// FieldDescriptor is a CDC item as the map records it, for a form drawn from data.
type FieldDescriptor struct {
	// Key is the map's own name for the question (belong_to, ...): what a partner's answer
	// names it by, since partners do not see Item (PR 2, api.partnerView).
	Key      string   `json:"key,omitempty"`
	Item     string   `json:"item"`
	Label    string   `json:"label"` // the question in words, so no client keeps its own
	Step     string   `json:"step"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Choices  []string `json:"choices,omitempty"`
}

type SectionReq struct {
	Key      string `json:"key"`
	Step     string `json:"step"` // the UI step that fills it
	Required bool   `json:"required"`
	Saved    bool   `json:"saved"`
}

type DocumentReq struct {
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
	Source   string `json:"source"`   // cdc (the hub's own list) or predicted (from the answers)
	Saved    bool   `json:"saved"`    // pyPSX holds the file
	AtCDC    bool   `json:"at_cdc"`   // CDC's hub lists it
	Expired  bool   `json:"expired"`  // the bytes are past their week (E15)
	Reupload bool   `json:"reupload"` // needed and neither saved nor at CDC
}

type DocumentSlotUI struct {
	reference.DocumentSlot
	Required bool   `json:"required"` // with the saved answers, or CDC's hub once read
	Source   string `json:"source"`   // cdc (the hub's list) or rules
	Saved    bool   `json:"saved"`
	AtCDC    bool   `json:"at_cdc"`
}

type RemarkUI struct {
	Step    string `json:"step"`
	Section string `json:"section,omitempty"`
	Field   string `json:"field,omitempty"`
	Note    string `json:"note,omitempty"`
}

// Action is something the person or pyPSX can do next, with the contract it rests on.
type Action struct {
	Key      string `json:"key"`
	Enabled  bool   `json:"enabled"`
	Contract string `json:"contract,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// Choices: the values the action takes (switch_account_type: ASN, NOR).
	Choices []string `json:"choices,omitempty"`
	// Current: the value on record now (switch_account_type: the type).
	Current string `json:"current,omitempty"`
	// Confirm: words a page shows, with Continue and Cancel, before it sends that
	// choice (switch_account_type: NOR, owner 2026-11-30, Q10). Every page shows
	// the same words: the hosted page, Elements and a partner's own app.
	Confirm map[string]string `json:"confirm,omitempty"`
}

// NormalSwitchNotice is the owner's words before a switch to a Normal account
// (2026-11-30, decision Q10).
const NormalSwitchNotice = "You are switching to a Normal account. To complete your application, you will need to complete biometric verification in the CDC Access app, verify your mobile number ownership, and provide proof of your income or profession. All details you have already entered will remain saved."

// The draft's sections in the order the submission sends them (steps.DraftSections)
// and the UI step that fills each. Nominee and the broker's questions are optional.
var sectionOrder = []SectionReq{
	{Key: "personal", Step: "personal", Required: true},
	{Key: "profession", Step: "profession", Required: true},
	{Key: "nominee", Step: "nominee"},
	{Key: "zakat", Step: "zakat", Required: true},
	{Key: "fatca", Step: "fatca", Required: true},
	{Key: "sdd", Step: "sdd", Required: true},
	{Key: "broker_tag", Step: "review"},
}

// SectionRequired is the one rule for whether a draft section must be saved
// before submit (F27, Gate 6c). Evaluate's SubmitBlockers and the hosted page's
// incomplete list (api.formIncomplete) both read it. A section never saved that
// is not required is opted out: the submission sends nominee as
// {"answers":null} (steps.Submission), which CDC takes as no nominee (D4).
// A key not in sectionOrder counts as required.
func SectionRequired(key string) bool {
	for _, s := range sectionOrder {
		if s.Key == key {
			return s.Required
		}
	}
	return true
}

// Evaluate is pure and deterministic: the same input always gives the same Journey.
func Evaluate(in Input) Journey {
	t := in.Truth
	j := Journey{Version: Version, ApplicationID: in.ApplicationID, StateVersion: in.TruthVersion, RequestedType: normType(in.RequestedType), Action: "continue"}
	j.AccountType = t.AccountType
	if j.AccountType == "" {
		j.AccountType = j.RequestedType
	}
	if j.AccountType == "" {
		j.AccountType = Sahulat // pyPSX's default type (policy.AccountType)
	}
	if j.RequestedType != "" && t.AccountType != "" && j.RequestedType != t.AccountType {
		j.TypeSwitch = &TypeSwitch{From: t.AccountType, To: j.RequestedType, Allowed: false,
			Reason: "CDC holds a different account type for you. The type CDC holds is the one used."}
	}
	normal := j.AccountType == Normal

	j.Gates = gates(t.Page50, normal)
	identityDone := true
	for _, g := range j.Gates {
		if g.Required && g.BlocksSubmit {
			identityDone = false
		}
	}
	j.Sections = sections(in.Draft)
	j.Documents = documents(in, j.AccountType)
	j.DocumentSlots = documentSlots(in, j.AccountType)
	j.Remarks = remarks(t.Submission.Remarks)
	j.Drawer = drawer(in, j.Gates, normal)

	switch {
	case in.Signals.WaitingForCDCUpdate:
		j.Stage = StageWaiting
	case t.ProfileStatus == ProfileOpened:
		j.Stage = StageAccountOpened
	case t.ProfileStatus == ProfileApproved:
		j.Stage = StageApproved
	case t.ProfileStatus == ProfileRejected:
		j.Stage = StageRejected
	case t.ProfileStatus == ProfileTBR:
		j.Stage = StageNeedsCorrection
	case t.ProfileStatus == ProfileSubmitted && t.Submission.Status != "":
		j.Stage = StageUnderReview
	case t.ProfileStatus == ProfileSubmitted || t.Submission.Declared:
		j.Stage = StageSubmitted
	case in.Signals.SubmissionRunning:
		j.Stage = StageSubmitting
	case t.Elsewhere == ElsewherePending:
		j.Stage = StagePendingElsewhere
	case t.Elsewhere == ElsewhereOpened:
		j.Stage = StageBrokerConnect
	case in.Signals.SubmissionFailed && identityDone:
		j.Stage = StageSubmissionFailed
	case !t.AuthReady || t.ProfileStatus == ProfileNone && !identityTouched(t.Page50):
		j.Stage = StageRegistration
	case !identityDone:
		j.Stage = StageIdentity
	default:
		j.Stage = StageForm
	}
	j.Status = statusOf(j.Stage)
	j.Next, j.Action = nextStep(in, j, normal)
	j.CheckingCDC = in.Signals.CheckingCDC
	j.Page50Unread = Page50Unread(t)
	switch j.Stage {
	case StageRegistration, StageIdentity, StageForm, StageSubmissionFailed, StageNeedsCorrection:
		j.FormOpen = true
	}
	// The pill: the registration and identity steps are verified from the drawer
	// while the person fills the form (form-first, F17).
	if j.Stage == StageRegistration || j.Stage == StageIdentity {
		j.Drawer.Step = j.Next
		if j.Next == CheckingCDCStep {
			j.Drawer.Step = ""
		}
		if j.Drawer.Mode == "NONE" {
			j.Drawer.Mode = "VERIFY_GATES"
		}
		j.Drawer.Visible = true
		// True form-first (Phase B1, owner 2026-11-30, G2): once pyPSX's email code has
		// proved who owns the draft (Q3), next is the form, never a verification page:
		// the drawer's step (and the Verify panel's due item) holds the verification,
		// done from the header whenever the person chooses. CDC's page 50 being read is
		// no wait either (checking_cdc stays a flag).
		// The existing-account path (owner, 2026-12-01) is the exception: until CDC's
		// sign-in the next step is the sign-in (or the reset, or the kept sign-in), and
		// the form stays closed, so nothing is typed for an account CDC shows pending
		// or opened elsewhere. CDC's home read then routes it (#510) or opens the draft.
		switch {
		case existingPath(in.Signals.Path) && !t.AuthReady && signInStep(j.Next):
			j.FormOpen = false
		case j.Next != "email_code":
			j.Next, j.Action = formNext(j), "continue"
		}
	}
	j.IntakeSaved = IntakeSaved(in.Draft)
	switch j.Stage {
	case StagePendingElsewhere:
		j.Notice = &Notice{Code: StagePendingElsewhere, Message: PendingElsewhereNotice}
	case StageBrokerConnect:
		j.Notice = &Notice{Code: StageBrokerConnect, Message: OpenedElsewhereNotice}
	}
	j.Verification, j.VerifyBadge = verification(in, j, normal)

	// can_submit: on the form, every required check, section and document done.
	// The IBAN not yet verified by CDC is a warning, never a blocker (D4).
	if t.Page50.IBAN == GatePending {
		j.Warnings = append(j.Warnings, "iban_not_verified")
	}
	if j.TypeSwitch != nil {
		j.Warnings = append(j.Warnings, "account_type_differs_from_cdc")
	}
	if j.Stage != StageForm && j.Stage != StageSubmissionFailed {
		j.SubmitBlockers = append(j.SubmitBlockers, "stage:"+j.Stage)
	}
	if !t.AuthReady {
		j.SubmitBlockers = append(j.SubmitBlockers, "not_signed_in_on_cdc")
	}
	for _, g := range j.Gates {
		if g.Required && g.BlocksSubmit {
			j.SubmitBlockers = append(j.SubmitBlockers, "gate:"+g.Key)
		}
	}
	for _, s := range j.Sections {
		if s.Required && !s.Saved {
			j.SubmitBlockers = append(j.SubmitBlockers, "section:"+s.Key)
		}
	}
	for _, d := range j.Documents {
		if d.Reupload {
			j.SubmitBlockers = append(j.SubmitBlockers, "document:"+d.Kind)
		}
	}
	if t.Hub.Button == "disabled" || t.Hub.Button == "absent" {
		j.SubmitBlockers = append(j.SubmitBlockers, "hub_button:"+t.Hub.Button)
	}
	// CDC's form read (NADRA's details) is a submit prerequisite, no longer a wait
	// before the form (Phase B1, G1, G4, G6). kyc-worker still queues it after the
	// IBAN (steps/identity.go); the plain partner API never needed it.
	if in.Signals.Mode != ModePlain && !in.Signals.NadraRead {
		j.SubmitBlockers = append(j.SubmitBlockers, NadraNotRead)
	}
	j.CanSubmit = len(j.SubmitBlockers) == 0
	j.Actions = actions(j, normal, preCDC(in), postCDCSwitch(in, j))
	return j
}

// NadraNotRead is the submit blocker while CDC's form has not been read (B1).
const NadraNotRead = "nadra_not_read"

// formNext is the form's next step: the first required section not saved, then
// documents to give, then review (the end of nextStep, Phase B1).
func formNext(j Journey) string {
	for _, sec := range j.Sections {
		if sec.Required && !sec.Saved {
			return sec.Step
		}
	}
	for _, d := range j.Documents {
		if d.Reupload {
			return "documents"
		}
	}
	return "review"
}

// verifyLabels are the Verify panel's words (plain, both pages).
var verifyLabels = map[string]string{
	"account":    "Verify your CDC account", // CreateAccountLabel on the "new to CDC" path
	"issue_date": "CNIC date of issue",
	"biometric":  "Liveness check in CDC Access",
	"email":      "Email code",
	"mobile":     "Mobile code",
	"iban":       "Bank account (IBAN)",
}

// CreateAccountLabel is the account item's words on the "I am new to CDC" path (owner,
// 2026-12-06: "your cdc account, should be create your account or verify your account").
const CreateAccountLabel = "Create your CDC account"

// verification is the header Verify panel and its badge (Phase B1). Every item
// follows CDC's own flags; the first not done is due, the rest later. The badge
// counts only while the form is open (the verifications are still to do).
func verification(in Input, j Journey, normal bool) (VerifyPanel, int) {
	p := VerifyPanel{}
	registration := j.Stage == StageRegistration
	status := func(g GateStatus) string {
		switch g {
		case GateVerified:
			return VerifyDone
		case GatePending:
			return VerifyPending
		}
		return VerifyLater
	}
	account := VerifyItem{Key: "account", Status: VerifyDone}
	if registration {
		account.Status = VerifyLater
		account.Code = j.Drawer.Step == "register" || j.Drawer.Step == "register_codes" || j.Drawer.Step == "recover"
	}
	items := []VerifyItem{account, {Key: "issue_date", Status: status(gateOf(j.Gates, "issue_date").Status)}}
	if normal {
		items = append(items, VerifyItem{Key: "biometric", Status: status(gateOf(j.Gates, "liveness").Status)})
	}
	items = append(items,
		VerifyItem{Key: "email", Status: status(gateOf(j.Gates, "email").Status), Code: true},
		VerifyItem{Key: "mobile", Status: status(gateOf(j.Gates, "mobile").Status), Code: true},
		VerifyItem{Key: "iban", Status: status(gateOf(j.Gates, "iban").Status)})
	// The person is asked only for CDC's codes (owner, 2026-12-06: "they should only be asked to
	// verify their email and phone otp"): the date of issue and the IBAN pyPSX holds, and a held
	// sign-in, run in the background (api driveVerification); a refusal shows with its reason.
	var held map[string]string
	_ = json.Unmarshal(in.Draft["identity_details"], &held)
	auto := func(key string) bool {
		switch key {
		case "issue_date", "iban":
			return held[key] != ""
		case "account":
			return j.Drawer.Step == "reuse"
		}
		return false
	}
	refused := map[string]string{} // the drawer's own words for CDC's refusal (one text, two places)
	for _, e := range j.Drawer.ActionableErrors {
		if e.Gate == "issue_date" || e.Gate == "iban" {
			refused[e.Gate] = e.Message
		}
	}
	due, badge, blocked := "", 0, false
	for i := range items {
		items[i].Label = verifyLabels[items[i].Key]
		if items[i].Status == VerifyDone || items[i].Status == VerifyPending {
			continue
		}
		if why := refused[items[i].Key]; why != "" {
			items[i].Status, items[i].Error, items[i].Step = VerifyFailed, why, j.Drawer.Step
			badge++
			blocked = true // CDC's checks go in order: nothing after it is due
			continue
		}
		if auto(items[i].Key) {
			items[i].Status = VerifyAuto
			blocked = true
			continue
		}
		badge++
		if due == "" && !blocked && j.Drawer.Step != "" && j.Drawer.Step != "email_code" {
			due, items[i].Status, items[i].Step = items[i].Key, VerifyDue, j.Drawer.Step
		}
	}
	// The account item: "Create" on the new-to-CDC path, "Verify" when the person has one.
	creating := in.Signals.Path == "new" && !in.Signals.CDCAnsweredExisting
	for i := range items {
		if items[i].Key != "account" {
			continue
		}
		if creating {
			items[i].Label = CreateAccountLabel
		}
		// The chain registers from the intake's email and mobile (api driveVerification,
		// case "register"); page 65 is what makes CDC send the codes (CDC_PROTECTED P2).
		items[i].CodesComing = items[i].Status == VerifyDue && j.Drawer.Step == "register" && creating &&
			held[IntakeKey] != "" && held["email"] != "" && held["mobile"] != "" && !in.Signals.RegistrationStopped
	}
	p.Items = items
	switch j.Stage {
	case StageRegistration, StageIdentity, StageForm, StageSubmissionFailed:
	default:
		return p, 0 // nothing more to verify here (submitted, opened, #510 ...)
	}
	s := in.Signals
	if s.CodeSent != "" && (s.CodeSent == due || s.CodeSent == "register" && due == "account") {
		p.Notice = CodesSentNotice
		if !s.CodeSentAt.IsZero() && !in.Now.IsZero() && in.Now.Sub(s.CodeSentAt) > CodeTTL {
			p.Notice, p.CodeExpired = CodeExpiredNotice, true
		}
	}
	return p, badge
}

// preCDC: CDC holds no account for this application yet (no sign-in has reached
// CDC, registration not finished, CDC did not say it exists). The account type is
// then pyPSX's own record and may switch (F16 fixed, G4a).
func preCDC(in Input) bool {
	s := in.Signals
	return !in.Truth.AuthReady && !s.CDCAccountExists && !s.Registered && !s.CDCAnsweredExisting
}

// CheckingCDCStep is Journey.Next while CDC's page 50 is being read after a
// sign-in: no verification step is drawn until CDC says which one is due (#5).
const CheckingCDCStep = "checking_cdc"

// Page50Unread: a sign-in reached CDC, but page 50 was never read and nothing on
// record (feed.Bridge) says where its checks stand.
func Page50Unread(t CDCTruth) bool {
	return t.AuthReady && t.ReadAt[SourcePage50].IsZero() && !identityTouched(t.Page50)
}

func identityTouched(p Page50) bool {
	return p.Step1 != GateUnknown || p.Email != GateUnknown || p.Mobile != GateUnknown || p.IBAN != GateUnknown
}

// gates are page 50's checks: Normal adds liveness. A gate blocks until CDC's flag
// says verified, except the IBAN, which CDC may answer late (pending, D4).
func gates(p Page50, normal bool) []Gate {
	blocks := func(s GateStatus) bool { return s != GateVerified }
	out := []Gate{{Key: "issue_date", Status: p.Step1, Required: true, BlocksSubmit: blocks(p.Step1), Contract: "50/next"}}
	if normal {
		// The date lock is CDC's check of the date on a Normal account (D5).
		date := p.Step1
		if p.DateLocked != nil && *p.DateLocked {
			date = GateVerified
		}
		out[0].Status, out[0].BlocksSubmit = date, blocks(date)
		out = append(out, Gate{Key: "liveness", Status: p.Liveness, Required: true, BlocksSubmit: blocks(p.Liveness), Contract: "50/next"})
	}
	out = append(out,
		Gate{Key: "email", Status: p.Email, Required: true, BlocksSubmit: blocks(p.Email), Contract: "50/verify_email"},
		Gate{Key: "mobile", Status: p.Mobile, Required: true, BlocksSubmit: blocks(p.Mobile), Contract: "50/verify_mobile"},
		Gate{Key: "iban", Status: p.IBAN, Required: true, BlocksSubmit: p.IBAN != GateVerified && p.IBAN != GatePending, Contract: "50/verify_iban"})
	return out
}

func gateOf(gs []Gate, key string) Gate {
	for _, g := range gs {
		if g.Key == key {
			return g
		}
	}
	return Gate{Key: key}
}

func sections(draft map[string]json.RawMessage) []SectionReq {
	out := make([]SectionReq, 0, len(sectionOrder))
	for _, s := range sectionOrder {
		raw := strings.TrimSpace(string(draft[s.Key]))
		s.Saved = raw != "" && raw != "null" && raw != "{}"
		out = append(out, s)
	}
	return out
}

// answers reads what the document rules need from the draft, by the answer
// types' own field names (JSON is case-insensitive here).
type draftAnswers struct {
	Occupation, OtherSource, FundProvider, Zakat, MobileOwner string
	USPerson, Nominee                                         bool
}

func readAnswers(draft map[string]json.RawMessage) draftAnswers {
	var a draftAnswers
	var prof struct {
		Answers struct{ SourceOfIncome, OtherSource, FundProvider string }
	}
	var zakat struct{ Answers struct{ Status string } }
	var fatca struct{ Answers struct{ IsUSAPerson *bool } }
	var nominee struct{ Answers struct{ Name string } }
	var identity map[string]string
	_ = json.Unmarshal(draft["profession"], &prof)
	_ = json.Unmarshal(draft["zakat"], &zakat)
	_ = json.Unmarshal(draft["fatca"], &fatca)
	_ = json.Unmarshal(draft["nominee"], &nominee)
	_ = json.Unmarshal(draft["identity_details"], &identity)
	a.Occupation, a.OtherSource, a.FundProvider = prof.Answers.SourceOfIncome, prof.Answers.OtherSource, prof.Answers.FundProvider
	a.Zakat, a.MobileOwner = zakat.Answers.Status, identity["belongs_to"]
	a.USPerson = fatca.Answers.IsUSAPerson != nil && *fatca.Answers.IsUSAPerson
	a.Nominee = strings.TrimSpace(nominee.Answers.Name) != ""
	return a
}

// documents: CDC's own hub list when it has been read, else the documents the
// answers call for (reference.Predict, as the API's required_documents). A file
// counts when pyPSX holds it or CDC lists it; one whose bytes are gone still
// counts if CDC holds it (E15).
func documents(in Input, accountType string) []DocumentReq {
	required := map[string]string{}
	if len(in.Truth.Hub.Slots) > 0 {
		for kind, s := range in.Truth.Hub.Slots {
			if s.Required {
				required[kind] = "cdc"
			}
		}
	} else {
		// The one rule source (Phase A3, 2026-11-30): page 56 in the CDC map, nominee included.
		for _, k := range reference.RequiredDocumentKinds(accountType, reference.DocumentAnswers(in.Draft)) {
			required[k] = "predicted"
		}
	}
	held := map[string]DocumentProof{}
	for _, d := range in.Documents {
		held[d.Kind] = d
	}
	kinds := map[string]bool{}
	for k := range required {
		kinds[k] = true
	}
	for k := range held {
		kinds[k] = true
	}
	out := []DocumentReq{}
	for k := range kinds {
		p, saved := held[k]
		atCDC := in.Truth.Hub.Slots[k].Listed || saved && p.SlotStatus == "listed"
		d := DocumentReq{Kind: k, Required: required[k] != "", Source: required[k], Saved: saved && !p.BytesGone, AtCDC: atCDC, Expired: saved && p.BytesGone}
		if d.Source == "" {
			d.Source = "saved"
		}
		d.Reupload = d.Required && !d.Saved && !d.AtCDC
		out = append(out, d)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Kind < out[k].Kind })
	return out
}

// documentSlots: the rules' slots for the type; once CDC's hub is read, its rows
// decide (required or optional) and a kind it lists that the rules lack is added.
func documentSlots(in Input, accountType string) []DocumentSlotUI {
	answers := reference.DocumentAnswers(in.Draft)
	held := map[string]DocumentProof{}
	for _, d := range in.Documents {
		held[d.Kind] = d
	}
	hub := in.Truth.Hub.Slots
	out := []DocumentSlotUI{}
	add := func(s reference.DocumentSlot, required bool, source string) {
		p, saved := held[s.Kind]
		out = append(out, DocumentSlotUI{DocumentSlot: s, Required: required, Source: source, Saved: saved && !p.BytesGone,
			AtCDC: hub[s.Kind].Listed || saved && p.SlotStatus == "listed"})
	}
	seen := map[string]bool{}
	for _, s := range reference.DocumentRules(accountType) {
		if len(hub) == 0 {
			if s.Optional || s.Always || len(s.RequiredWhen) > 0 {
				add(s, s.RequiredFor(answers), "rules")
			}
			continue
		}
		h, listed := hub[s.Kind]
		if !listed && !s.Optional {
			continue
		}
		seen[s.Kind] = true
		s.Always, s.RequiredWhen, s.Optional = listed && h.Required, nil, !(listed && h.Required)
		add(s, s.Always, "cdc")
	}
	extra := []string{}
	for kind := range hub {
		if !seen[kind] {
			extra = append(extra, kind)
		}
	}
	sort.Strings(extra) // Evaluate is deterministic
	for _, kind := range extra {
		h := hub[kind]
		add(reference.DocumentSlot{Kind: kind, Page: h.Page, Label: reference.DocumentLabel(kind), Always: h.Required, Optional: !h.Required}, h.Required, "cdc")
	}
	return out
}

// remarks puts CDC's corrections on the step that fixes each one.
func remarks(list []Remark) []RemarkUI {
	var out []RemarkUI
	for _, r := range list {
		out = append(out, RemarkUI{Step: remarkStep(r.Section + " " + r.Field), Section: r.Section, Field: r.Field, Note: cdcmap.MaskText(r.Note)})
	}
	return out
}

func remarkStep(words string) string {
	w := strings.ToLower(words)
	for _, m := range []struct{ word, step string }{
		{"document", "documents"}, {"cnic", "documents"}, {"signature", "documents"}, {"nominee", "nominee"},
		{"zakat", "zakat"}, {"fatca", "fatca"}, {"tax", "fatca"}, {"diligence", "sdd"}, {"risk", "sdd"},
		{"occupation", "profession"}, {"profession", "profession"}, {"income", "profession"},
		{"address", "address"}, {"bank", "identity"}, {"iban", "identity"}, {"mobile", "identity"}, {"email", "identity"},
		{"personal", "personal"}, {"name", "personal"},
	} {
		if strings.Contains(w, m.word) {
			return m.step
		}
	}
	return "review"
}

func drawer(in Input, gs []Gate, normal bool) FloatingDrawerState {
	t := in.Truth
	d := FloatingDrawerState{Mode: "NONE"}
	switch {
	case (in.Signals.CDCAccountExists || in.Signals.CDCAnsweredExisting) && !t.AuthReady && (in.Signals.ResetPending || !in.Signals.ReuseAvailable && in.Signals.Path == "reset"):
		d.Visible, d.Mode = true, "EXISTING_ACCOUNT_RESET"
	case (in.Signals.CDCAccountExists || in.Signals.CDCAnsweredExisting) && !t.AuthReady:
		d.Visible, d.Mode = true, "EXISTING_ACCOUNT_LOGIN"
	case t.AuthReady && (t.ProfileStatus == ProfileDraft || t.ProfileStatus == ProfileUnknown || t.ProfileStatus == ProfileNone):
		d.Mode = "VERIFY_GATES"
	}
	email, mobile := gateOf(gs, "email").Status, gateOf(gs, "mobile").Status
	switch {
	case email == GateVerified && mobile == GateVerified:
		d.OTPGate = GateVerified
	case in.Signals.CodeRefused != "" || email == GateVerified || mobile == GateVerified:
		d.OTPGate = GateInProgress // one channel done, or a code to enter again
	default:
		d.OTPGate = GateNotStarted
	}
	if in.Signals.CodeRefused != "" {
		d.ActionableErrors = append(d.ActionableErrors, FieldError{Gate: in.Signals.CodeRefused, Code: "code_refused", Message: "CDC did not accept the code. Ask for a new one and enter it in the same session."})
	}
	issue, iban := gateOf(gs, "issue_date").Status, gateOf(gs, "iban").Status
	if iban == GateFailed {
		d.ActionableErrors = append(d.ActionableErrors, FieldError{Gate: "iban", Code: "iban_refused", Item: "P50_IBAN", Message: "CDC did not accept this IBAN. Check it and enter it again."})
	}
	if issue == GateFailed || (in.Signals.IssueDateRefused && issue != GateVerified) {
		d.ActionableErrors = append(d.ActionableErrors, FieldError{Gate: "issue_date", Code: "issue_date_refused", Item: "P50_UIN_DATE_OF_ISSUE", Message: "CDC did not accept this date of issuance. Enter the date printed on your CNIC."})
	}
	switch {
	case issue == GateVerified && mobile == GateVerified && iban == GateVerified:
		d.IdentityGate = GateVerified
	case issue == GateVerified && mobile == GateVerified && iban == GatePending:
		d.IdentityGate = GatePending
	case issue == GateUnknown && mobile == GateUnknown && iban == GateUnknown:
		d.IdentityGate = GateNotStarted
	default:
		d.IdentityGate = GateInProgress
	}
	if normal {
		d.BiometricRequired = true
		d.BiometricGate = gateOf(gs, "liveness").Status
		if d.BiometricGate == GateUnknown {
			d.BiometricGate = GateNotStarted
		}
		locked := t.Page50.DateLocked != nil && *t.Page50.DateLocked
		if d.BiometricGate != GateVerified {
			msg := "Confirm your CNIC's date of issuance first; CDC checks it with NADRA."
			if locked {
				msg = "CDC has checked your CNIC date. Complete the liveness check in the CDC Access app, then confirm here."
			}
			d.BiometricHelp = &BiometricPrompt{
				Instructions:  []string{"Open the CDC Access app on your phone.", "Sign in with your CDC account and complete the face (liveness) check.", "Come back and confirm: pyPSX reads CDC's page again."},
				CanConfirmNow: locked, StatusMessage: msg, Contract: "50/next",
			}
		}
		if t.Page50.MobileScrutiny || mobile != GateVerified {
			d.MobileScrutinyForm = mobile != GateVerified
			if d.MobileScrutinyForm {
				d.MobileFields = mobileFields()
			}
		}
	}
	if d.Mode == "VERIFY_GATES" {
		d.Visible = d.OTPGate != GateVerified || d.IdentityGate == GateInProgress || d.IdentityGate == GateNotStarted || normal && d.BiometricGate != GateVerified
	}
	return d
}

// mobileLabels are the words for Normal's 50.3 questions (the map records no label).
var mobileLabels = map[string]string{
	"belong_to":                  "Who the mobile number is registered to",
	"relative_cnic":              "The relative's CNIC",
	"relative_name_company_name": "The relative's or the business's name",
	"declaration":                "Declaration for a number not in your name",
}

// mobileFields are Normal's 50.3 questions as the map records them (NOR:50.3):
// who the SIM belongs to and, for a relative or a business, their details.
func mobileFields() []FieldDescriptor {
	p, ok := cdcmap.Baseline().Page("50")
	if !ok {
		return nil
	}
	var out []FieldDescriptor
	for _, key := range []string{"belong_to", "relative_cnic", "relative_name_company_name", "declaration"} {
		f, ok := p.Fields[key]
		if !ok {
			continue
		}
		c, ok := f.Variants["NOR:50.3"]
		if !ok {
			continue
		}
		fd := FieldDescriptor{Key: key, Item: f.Name, Label: mobileLabels[key], Step: "50.3", Kind: c.Kind, Required: c.Required}
		if opts, ok := reference.ItemOptions(f.Name); ok {
			for _, o := range opts {
				fd.Choices = append(fd.Choices, o.Value)
			}
		}
		out = append(out, fd)
	}
	return out
}

func statusOf(stage string) string {
	switch stage {
	case StageSubmitting:
		return "submitting"
	case StageSubmitted:
		return "submitted"
	case StageUnderReview:
		return "under_review"
	case StageNeedsCorrection:
		return "needs_correction"
	case StageApproved, StageAccountOpened:
		return "approved"
	case StageRejected:
		return "rejected"
	case StagePendingElsewhere:
		return StagePendingElsewhere
	}
	return "in_progress"
}

func nextStep(in Input, j Journey, normal bool) (string, string) {
	s := in.Signals
	switch j.Stage {
	case StageWaiting:
		return StageWaiting, "wait"
	case StageSubmitting:
		return "submitting", "wait"
	case StageAccountOpened, StageApproved, StageRejected, StageSubmitted, StageUnderReview, StageSubmissionFailed:
		return "review", "continue"
	case StageNeedsCorrection:
		return "corrections", "continue"
	case StagePendingElsewhere:
		return StagePendingElsewhere, "none"
	case StageBrokerConnect:
		return StageBrokerConnect, "continue"
	case StageRegistration:
		// A queued read of CDC's home does not stop the route (F14, home_read_pending
		// closed at Gate 5): the journey says checking_cdc and the person goes on.
		switch {
		case !s.EmailProved && s.Mode != ModePlain: // F21: a plain application has no email code
			return "email_code", "continue"
		case s.CDCAccountExists || s.Registered || s.CDCAnsweredExisting || s.Path == "existing" || s.Path == "returning":
			if s.ResetPending {
				return "recover", "continue" // H28: a fresh reset the person has not come back from
			}
			if s.ReuseAvailable {
				return "reuse", "continue"
			}
			if s.Path == "reset" {
				return "recover", "continue"
			}
			return "sign_in", "continue"
		case s.RegistrationCodesSent:
			return "register_codes", "continue"
		}
		return "register", "continue"
	case StageIdentity:
		// Signed in but page 50 never read (partner report #5, 2026-11-30): while a
		// read runs, which check is due is unknown, so no step is drawn (the issue
		// date flashed before). kyc-api queues the read (api.queuePage50Read); with
		// none running (it failed, or cannot run) the steps show as before.
		if Page50Unread(in.Truth) && s.CheckingCDC {
			return CheckingCDCStep, "wait"
		}
		if gateOf(j.Gates, "issue_date").Status != GateVerified {
			return "issue_date", "continue"
		}
		if normal && gateOf(j.Gates, "liveness").Status != GateVerified {
			return "biometric", "continue"
		}
		return "identity", "continue"
	}
	return formNext(j), "continue"
}

func actions(j Journey, normal, beforeCDC, afterCDC bool) []Action {
	out := []Action{
		{Key: "verify_otp", Enabled: j.Drawer.OTPGate != GateVerified && j.Stage == StageIdentity, Contract: "50/verify_email"},
		{Key: "verify_identity", Enabled: j.Drawer.IdentityGate != GateVerified && j.Stage == StageIdentity, Contract: "50/verify_iban"},
	}
	if normal {
		out = append(out, Action{Key: "verify_biometric", Enabled: j.Drawer.BiometricGate != GateVerified && j.Drawer.BiometricHelp != nil && j.Drawer.BiometricHelp.CanConfirmNow, Contract: "50/next"})
	}
	out = append(out,
		// Whenever the form is open (form-first, F17; partner report #9 / Phase A5,
		// 2026-11-30): pyPSX keeps the file and CDC gets it at submit; it was disabled
		// during registration and identity while form_open said the form was open.
		Action{Key: "upload_documents", Enabled: j.FormOpen, Contract: "56/upload_commit"},
		Action{Key: "submit", Enabled: j.CanSubmit, Contract: "86/Submit", Reason: strings.Join(j.SubmitBlockers, ",")},
		// Corrections (owner, 2026-12-09, #531): open while CDC asks for them. The
		// submission sends the corrected pages and documents, then the hub's "Submit
		// Update" opens the declaration (read live on 7009, 2026-12-10) and its Update
		// sends them. Page 62's Submit_Update stays protected (E5). Reason is the
		// refusal's state word (owner, 2026-11-29): kyc.correct() answers 409 with it.
		correctionsAction(j.Stage),
		// #510: an approved CDC account connects to this broker by page 62's broker
		// request (the existing broker job), never by the whole form.
		Action{Key: "connect_broker", Enabled: j.Stage == StageBrokerConnect, Contract: "62/broker_request"},
	)
	// The type switch control is drawn from this action only (G4c, D11). Before CDC
	// has an account it is pyPSX's record (POST .../account-type). After, on the hosted
	// page only, CDC's page 113 while nothing is submitted (Phase B3, #312, owner
	// 2026-12-04, Stage 2; postCDCSwitch). Elsewhere CDC holds the type (H1: Sealed
	// Elements are retired and do not get B3).
	sw := Action{Key: "switch_account_type", Current: j.AccountType, Choices: []string{Sahulat, Normal}, Confirm: map[string]string{Normal: NormalSwitchNotice}}
	switch {
	case beforeCDC:
		sw.Enabled, sw.Contract = true, "pypsx/account_type"
		sw.Reason = "CDC has no account yet: the type can be changed; answers already given are kept"
	case afterCDC:
		sw.Enabled, sw.Contract = true, "113/Save"
		sw.Reason = PostCDCSwitchReason
	case j.TypeSwitch != nil:
		sw.Contract, sw.Reason = "113/Save", j.TypeSwitch.Reason
	default:
		sw.Contract = "113/Save"
		// Plain words (partner report #9, 2026-11-30): the reason is shown to people.
		// Why it is not offered is ERRATA G4c and known issue #312 (Phase B3).
		sw.Reason = "CDC already holds your account type, so it cannot be changed here."
	}
	return append(out, sw)
}

// PostCDCSwitchReason: the switch is CDC's (page 113), before anything is submitted.
const PostCDCSwitchReason = "The type can be changed until the application is submitted. Answers already given are kept."

// postCDCSwitch: the hosted page may switch an existing CDC account's type on page 113
// (Phase B3, #312). Only while CDC holds nothing submitted (its profile is none or a
// draft, page 86 never sent), no submission runs, and pyPSX holds a sign-in to press it
// with. The worker checks CDC's home again before it presses (steps.switchableOnCDC).
func postCDCSwitch(in Input, j Journey) bool {
	t, s := in.Truth, in.Signals
	if s.Mode != "hosted" || !t.AuthReady || s.SubmissionRunning || t.Submission.Declared || t.Elsewhere != "" {
		return false
	}
	switch t.ProfileStatus {
	case ProfileUnknown, ProfileNone, ProfileDraft:
	default:
		return false
	}
	switch j.Stage {
	case StageIdentity, StageForm, StageSubmissionFailed:
		return true
	}
	return false
}

// NoCorrectionsAsked is submit_corrections' reason and kyc.correct()'s refusal state
// when CDC asks for no corrections. Until 2026-12-09 the action was always off with
// reason corrections_protected (ERRATA E5, A6); the owner opened it (known-issues #531).
const NoCorrectionsAsked = "no_corrections_requested"

// correctionsAction is submit_corrections: enabled while CDC asks for corrections.
func correctionsAction(stage string) Action {
	if stage == StageNeedsCorrection {
		return Action{Key: "submit_corrections", Enabled: true, Contract: "56/Submit Update+86/Update"}
	}
	return Action{Key: "submit_corrections", Enabled: false, Contract: "56/Submit Update+86/Update", Reason: NoCorrectionsAsked}
}
