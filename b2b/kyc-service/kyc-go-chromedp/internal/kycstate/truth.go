// Package kycstate is the canonical application state (KYC overhaul Phase 2):
// CDCTruth, what kyc-worker last read on CDC, and Evaluate, the one pure function
// that turns it, the applicant's draft and the document proofs into what to show
// and do next. In Gate 3 it runs in shadow beside the old state paths; nothing a
// partner or the hosted page receives is built from it yet.
//
// The package reads no database and talks to no CDC: its callers hand it values.
package kycstate

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// AccountType is CDC's type: Sahulat (ASN) or Normal (NOR).
const (
	Sahulat = "ASN"
	Normal  = "NOR"
)

// GateStatus is one verification's state as CDC shows it.
type GateStatus string

const (
	GateUnknown    GateStatus = ""            // never read
	GateNotStarted GateStatus = "NOT_STARTED" // CDC says not done
	GateInProgress GateStatus = "IN_PROGRESS" // done on our side, waiting for the person on CDC (the CDC Access app)
	GatePending    GateStatus = "PENDING"     // CDC has not answered yet (the IBAN, D4)
	GateVerified   GateStatus = "VERIFIED"    // CDC's own flag says so
	GateFailed     GateStatus = "FAILED"      // CDC refused it
)

// Profile statuses, from CDC's home (page 1).
const (
	ProfileUnknown   = ""
	ProfileNone      = "NO_PROFILE"
	ProfileDraft     = "DRAFT"
	ProfileSubmitted = "SUBMITTED"
	ProfileTBR       = "TBR"
	ProfileApproved  = "APPROVED"
	ProfileOpened    = "ACCOUNT_OPENED"
	ProfileRejected  = "REJECTED"
)

// Sources: what part of CDC a value was read from (CDCTruth.ReadAt).
const (
	SourceHome       = "home"
	SourcePage50     = "page50"
	SourceHub        = "hub"
	SourceSubmission = "submission"
)

// TruthSchema is CDCTruth's JSON version.
const TruthSchema = 1

// CDCTruth is written only by kyc-worker (store.UpdateCDCTruth), from CDC reads.
// Flags and CDC's words (masked), never a person's value, code, password or session.
type CDCTruth struct {
	Schema        int    `json:"schema"`
	ProfileStatus string `json:"profile_status,omitempty"`
	AccountType   string `json:"account_type,omitempty"`
	// AuthReady: a sign-in reached CDC's home (contract 9999/LOGIN).
	AuthReady  bool       `json:"auth_ready"`
	Page50     Page50     `json:"page50"`
	Hub        Hub        `json:"hub"`
	Submission Submission `json:"submission"`
	// ReadAt is the last read of each source.
	ReadAt map[string]time.Time `json:"read_at,omitempty"`
	// Verdicts are the v2 contracts' verdicts, "page/action" -> verdict.
	Verdicts map[string]string `json:"verdicts,omitempty"`
	// Elsewhere (#510, Phase B1, owner 2026-11-30): CDC's home shows an application
	// with another broker and none with this one. ElsewherePending: it waits for
	// CDC's approval (CDC takes no second broker's application until the first is
	// approved); ElsewhereOpened: CDC approved it ("Account Opened"), so the person
	// connects the approved account to this broker. "" for neither.
	Elsewhere string `json:"elsewhere,omitempty"`
}

// Elsewhere values (CDCTruth.Elsewhere).
const (
	ElsewherePending = "pending"
	ElsewhereOpened  = "opened"
)

type Page50 struct {
	// Step1: the CNIC's date of issuance (and, on Sahulat, all of step 1).
	Step1 GateStatus `json:"step1,omitempty"`
	// DateLocked: P50_BIO_CHECK_NADRA_TABLE = disabled, CDC checked the date (D5).
	DateLocked *bool `json:"date_locked,omitempty"`
	// Liveness: Normal only, P50_NADRA_VERIFIED_1 = Y (D5).
	Liveness GateStatus `json:"liveness,omitempty"`
	Email    GateStatus `json:"email,omitempty"`
	Mobile   GateStatus `json:"mobile,omitempty"`
	// MobileScrutiny: Normal's 50.3 asks who the SIM belongs to.
	MobileScrutiny bool       `json:"mobile_scrutiny,omitempty"`
	IBAN           GateStatus `json:"iban,omitempty"`
	// IBANFlag is P50_RAAST_CHECK as read ("Y", "N" or "").
	IBANFlag string `json:"iban_flag,omitempty"`
	// IBANWords: CDC's IBAN sentence, digits and emails masked.
	IBANWords     string `json:"iban_words,omitempty"`
	IBANBoxLocked *bool  `json:"iban_box_locked,omitempty"`
}

type Hub struct {
	// Button: the hub's "Submit Asset Class": enabled, disabled or absent.
	Button string          `json:"button,omitempty"`
	Slots  map[string]Slot `json:"slots,omitempty"` // by document kind
}

type Slot struct {
	Page     string `json:"page,omitempty"`
	Required bool   `json:"required"`
	Listed   bool   `json:"listed"`
}

type Submission struct {
	// Status is CDC's words for the application (masked).
	Status string `json:"status,omitempty"`
	// Reference: CDC's TRAN_ID (year-id), not personal.
	Reference string `json:"reference,omitempty"`
	// Declared: page 86 was sent and CDC opened page 87.
	Declared bool     `json:"declared,omitempty"`
	Remarks  []Remark `json:"remarks,omitempty"`
}

// Remark is one part CDC asks to correct, its words masked.
type Remark struct {
	Section string `json:"section,omitempty"`
	Field   string `json:"field,omitempty"`
	Note    string `json:"note,omitempty"`
	Page    string `json:"page,omitempty"`
}

// ParseTruth reads a stored truth; an empty or unreadable one is a fresh truth.
func ParseTruth(raw []byte) CDCTruth {
	var t CDCTruth
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &t)
	}
	t.Schema = TruthSchema
	return t
}

func (t CDCTruth) Encode() []byte {
	t.Schema = TruthSchema
	b, _ := json.Marshal(t)
	return b
}

func (t *CDCTruth) touch(source string, at time.Time) {
	if t.ReadAt == nil {
		t.ReadAt = map[string]time.Time{}
	}
	t.ReadAt[source] = at.UTC()
}

func (t *CDCTruth) verdict(key, v string) {
	if v == "" {
		return
	}
	if t.Verdicts == nil {
		t.Verdicts = map[string]string{}
	}
	t.Verdicts[key] = v
}

// Page50Reading is one read of page 50 (any sub-steps). nil is "not shown".
type Page50Reading struct {
	AccountType   string
	Step1Done     *bool
	DateLocked    *bool
	Liveness      *bool // P50_NADRA_VERIFIED_1
	Email         *bool
	Mobile        *bool
	IBANFlag      string // P50_RAAST_CHECK
	IBAN          *bool  // CDC's verdict as Go reads it (flag, else image, else words)
	IBANWords     string
	IBANBoxLocked *bool
	// PageComplete: CDC drew page 50's own Proceed control, which it renders only
	// once every sub-step, the IBAN included, is satisfied (cgp OffersProceed).
	PageComplete bool
	// Verdicts from the v2 contracts on this read ("50/next", "50/verify_iban").
	Verdicts map[string]string
}

// ApplyPage50 merges a page 50 read. What the read did not show is kept.
func (t *CDCTruth) ApplyPage50(r Page50Reading, at time.Time) {
	if at := normType(r.AccountType); at != "" {
		t.AccountType = at
	}
	p := &t.Page50
	if r.DateLocked != nil {
		p.DateLocked = r.DateLocked
	}
	if r.Step1Done != nil {
		p.Step1 = gate(*r.Step1Done, GateNotStarted)
	}
	if r.Liveness != nil {
		switch {
		case *r.Liveness:
			p.Liveness = GateVerified
		case p.DateLocked != nil && *p.DateLocked:
			p.Liveness = GateInProgress // the date is checked; the person's turn in CDC Access
		default:
			p.Liveness = GateNotStarted
		}
	}
	if r.Email != nil {
		p.Email = gate(*r.Email, GateNotStarted)
	}
	if r.Mobile != nil {
		p.Mobile = gate(*r.Mobile, GateNotStarted)
	}
	p.MobileScrutiny = t.AccountType == Normal && p.Mobile != GateVerified
	switch flag := strings.ToUpper(strings.TrimSpace(r.IBANFlag)); {
	case flag == "Y":
		p.IBAN, p.IBANFlag = GateVerified, "Y"
	case flag == "N":
		p.IBAN, p.IBANFlag = GatePending, "N" // D4: not yet verified, never blocking
	case r.IBAN != nil:
		p.IBAN = gate(*r.IBAN, GatePending)
	case r.PageComplete && p.IBAN == GateUnknown:
		// CDC finished page 50 but this read drew no IBAN flag (a sign-in on an
		// account verified earlier, rehearsal journey 4): CDC took the IBAN step, and
		// only P50_RAAST_CHECK = Y proves it verified, so it is pending (D4: a
		// warning, never a block). Found by the Gate 5 rehearsal, F14's last line.
		p.IBAN = GatePending
	}
	if w := cdcmap.MaskText(r.IBANWords); w != "" {
		p.IBANWords = w
	}
	if r.IBANBoxLocked != nil {
		p.IBANBoxLocked = r.IBANBoxLocked
	}
	for k, v := range r.Verdicts {
		t.verdict(k, v)
	}
	t.AuthReady = true // page 50 is drawn only to a signed-in session
	t.touch(SourcePage50, at)
}

// HomeReading is one read of CDC's home (page 1) for this application's broker.
type HomeReading struct {
	AccountType string
	HasProfile  bool
	Submitted   bool
	TBR         bool
	Approved    bool
	OpenedHere  bool
	Rejected    bool
	Status      string
	Reference   string
	Remarks     []Remark
	// Elsewhere: ElsewherePending, ElsewhereOpened or "" (#510; steps.homeReading).
	Elsewhere string
}

// ApplyHome merges a home read; a home read is a whole answer, so the profile
// status and remarks are replaced.
func (t *CDCTruth) ApplyHome(r HomeReading, at time.Time) {
	if at := normType(r.AccountType); at != "" {
		t.AccountType = at
	}
	switch {
	case r.OpenedHere:
		t.ProfileStatus = ProfileOpened
	case r.TBR:
		t.ProfileStatus = ProfileTBR
	case r.Rejected:
		t.ProfileStatus = ProfileRejected
	case r.Approved:
		t.ProfileStatus = ProfileApproved
	case r.Submitted:
		t.ProfileStatus = ProfileSubmitted
	case r.HasProfile:
		t.ProfileStatus = ProfileDraft
	default:
		t.ProfileStatus = ProfileNone
	}
	t.Elsewhere = r.Elsewhere // a whole answer: "" clears it once this broker has a row
	t.Submission.Status = cdcmap.MaskText(r.Status)
	if r.Reference != "" {
		t.Submission.Reference = r.Reference
	}
	t.Submission.Remarks = nil
	for _, m := range r.Remarks {
		t.Submission.Remarks = append(t.Submission.Remarks, Remark{Section: cdcmap.MaskText(m.Section), Field: cdcmap.MaskText(m.Field), Note: cdcmap.MaskText(m.Note), Page: m.Page})
	}
	t.AuthReady = true
	t.verdict("9999/LOGIN", "proven") // home drew: the sign-in's own proof
	t.touch(SourceHome, at)
}

// HubReading is one read of the document hub (page 56).
type HubReading struct {
	Button string // enabled, disabled, absent, or "" when not read
	Rows   []HubRow
}

type HubRow struct {
	Kind, Page         string
	Required, Uploaded bool
}

// ApplyHub merges a hub read: the rows read replace the slots.
func (t *CDCTruth) ApplyHub(r HubReading, at time.Time) {
	if r.Button != "" {
		t.Hub.Button = r.Button
	}
	if r.Rows != nil {
		t.Hub.Slots = map[string]Slot{}
		for _, row := range r.Rows {
			if row.Kind == "" {
				continue
			}
			t.Hub.Slots[row.Kind] = Slot{Page: row.Page, Required: row.Required, Listed: row.Uploaded}
		}
	}
	t.AuthReady = true
	t.touch(SourceHub, at)
}

// ApplyTypeSwitch records a confirmed page-113 switch of an existing account (Phase
// B3, #312; read live on 9899 2026-12-03, ERRATA L22 and L33). To Normal, CDC asks the
// CNIC check, its date lock, the liveness and the mobile again: those gates go back to
// unknown until page 50 is read (the worker queues that read). The email and IBAN stay.
// To Sahulat every verification stays, and the hub's forward button closes until 52.2,
// 54.4 and 55.2 are pressed on again, so the hub's word is forgotten until it is read.
func (t *CDCTruth) ApplyTypeSwitch(to string, at time.Time) {
	to = normType(to)
	if to == "" {
		return
	}
	from := t.AccountType
	t.AccountType = to
	if from == to {
		return
	}
	if to == Normal {
		t.Page50.Step1, t.Page50.Liveness, t.Page50.Mobile = GateUnknown, GateUnknown, GateUnknown
		t.Page50.DateLocked, t.Page50.MobileScrutiny = nil, false
	}
	t.Hub.Button = ""
	t.touch(SourceHome, at)
}

// ApplyDeclared records page 86 sent and CDC's congratulation (page 87) opened.
func (t *CDCTruth) ApplyDeclared(at time.Time) {
	t.Submission.Declared = true
	t.verdict("86/Submit", "proven")
	t.touch(SourceSubmission, at)
}

func gate(ok bool, otherwise GateStatus) GateStatus {
	if ok {
		return GateVerified
	}
	return otherwise
}

func normType(t string) string {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case Normal:
		return Normal
	case Sahulat:
		return Sahulat
	}
	return ""
}
