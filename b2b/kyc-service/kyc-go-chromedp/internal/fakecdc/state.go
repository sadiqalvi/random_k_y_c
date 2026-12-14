// Package fakecdc is a stand-in for CDC's portal (Oracle APEX application 101)
// for the rehearsal (docs/kyc-overhaul/fake-cdc-and-rehearsal-spec.md, Phase 3).
// The real worker drives it with Chromium exactly as it drives CDC.
//
// Where its behaviour comes from (ERRATA A6, G3d): the page structure is the
// shipped CDC map itself (internal/cdcmap/pages, read live), rendered per
// sub-step and account type; CDC's words, redirects and flags are the ones
// docs/CDC_PROTECTED.md and the cgp package record as read live. Where the repo
// has no reading, the behaviour is a model and says so (MODEL in a comment, and
// in docs/kyc-overhaul/fake-cdc.md): page 139's address, page 113 on an
// existing account (#312), the TBR remarks text.
//
// It is deterministic: no randomness, ids from counters, codes fixed per
// account (Scenario). Nothing here may ever be pointed at by a production
// worker: cgp.CDCBaseURL refuses any address but CDC's without
// KYC_ALLOW_FAKE_CDC=true and a local host.
package fakecdc

import (
	"fmt"
	"time"
)

// Account types, CDC's codes.
const (
	ASN = "ASN"
	NOR = "NOR"
)

// Scenario is what a journey sets for one CNIC before it starts
// (POST /_admin/scenario). Zero values are CDC's ordinary answers.
type Scenario struct {
	CNIC string `json:"cnic"`
	// The date of issuance NADRA holds (DD/MM/YYYY). Another date gets
	// "incorrect issue date" (CDC_PROTECTED I13).
	IssueDate string `json:"issue_date,omitempty"`
	// Codes CDC "sends". Each resend adds 1 to the last digit (only the latest
	// codes match, CDC_PROTECTED P9).
	EmailCode string `json:"email_code,omitempty"`
	SMSCode   string `json:"sms_code,omitempty"`
	// CodeTTLSeconds: a code older than this is refused as expired (0 = 240 s,
	// the 4-minute window of the spec).
	CodeTTLSeconds int `json:"code_ttl_seconds,omitempty"`
	// Normal liveness in CDC Access: done already, or done later (POST
	// /_admin/tick {"liveness":true}).
	LivenessDone bool `json:"liveness_done,omitempty"`
	// SIMNotOwn: the mobile is not registered to this CNIC, so CDC does not verify
	// it by itself after step 1 and asks who it belongs to (NOR:50.3, I12).
	SIMNotOwn bool `json:"sim_not_own,omitempty"`
	// RaastAfter: the IBAN's P50_RAAST_CHECK stays N for this many reads of
	// 50.4 after the press, then reads Y (#458). -1: never verified.
	RaastAfter int `json:"raast_after,omitempty"`
	// IBANImageOnly: CDC draws no P50_RAAST_CHECK flag, only the status image
	// and words (the response toggle of the spec; read 2026-11-22 on 10bcfca1).
	IBANImageOnly bool `json:"iban_image_only,omitempty"`
	// HubDisabled: page 56 draws "Submit Asset Class" disabled (#453, D11).
	HubDisabled bool `json:"hub_disabled,omitempty"`
	// TypeLinkOnExisting: page 50 keeps the Change Account Type dialog link in
	// its HTML after step 1 is done. False (the default) is #312 as recorded:
	// an existing account's page has no link (MODEL of E17).
	TypeLinkOnExisting bool `json:"type_link_on_existing,omitempty"`
	// DocDrift: page 56 lists a document by a rule the CDC map does not have, as if
	// CDC had changed its rules (Phase B2: the weekly draft probe's test must see it,
	// steps/draft_probe_weekly_test.go). A test's switch, never a reading of CDC.
	DocDrift []DocDrift `json:"doc_drift,omitempty"`
	// NoProvinceAnswer: the city's action (GET_PROVINCE) answers nothing for this CNIC, so
	// page 52.2 is sent with no province and refused, as on 2026-12-09 (b4931fa1, #525) when
	// pyPSX read the province too early. A test's switch (rehearsal journey 16, the ops hold),
	// never a reading of CDC; turned off again with the same call.
	NoProvinceAnswer bool `json:"no_province_answer,omitempty"`
}

// DocDrift: while the saved item Item is Value, document Page is listed as Need
// ("required" or "optional").
type DocDrift struct {
	Item  string `json:"item"`
	Value string `json:"value"`
	Page  string `json:"page"`
	Need  string `json:"need"`
}

func (s Scenario) codeTTL() time.Duration {
	if s.CodeTTLSeconds > 0 {
		return time.Duration(s.CodeTTLSeconds) * time.Second
	}
	return 240 * time.Second
}

// Account is one CNIC on the fake portal.
type Account struct {
	CNIC, Email, Mobile, Password string
	Registered                    bool
	Scenario                      Scenario

	Type       string // "" until Create Profile (I14), then ASN or NOR
	ProfileID  string // "2026-<n>" once Create Profile is pressed
	TypeSwitch int    // 113 Saves CDC took

	// page 50
	IssueDate      string // as typed, kept once CDC checked it
	DateLocked     bool   // P50_BIO_CHECK_NADRA_TABLE "disabled"
	Liveness       bool   // P50_NADRA_VERIFIED_1 "Y" (Normal)
	Step1Done      bool   // CDC moved the applicant to 50.2
	EmailVerified  bool
	MobileVerified bool
	BelongTo       string
	MobileTyped    bool // the number's change handler submitted it (I12)
	IBAN, Bank     string
	IBANPressed    bool
	RaastFlag      string // "", "N", "Y"
	RaastReads     int
	P50Email       otp
	P50SMS         otp

	// form pages: every item CDC saved, and the sub-steps it took forward
	Items     map[string]string
	Done      map[string]bool // "52.1" ... "55.2"
	Docs      map[string]*Doc // page id -> the file CDC holds
	Affidavit bool
	// AffidavitBlank: page 146 was submitted with no religion on it (#519).
	AffidavitBlank bool

	App *Application
}

type otp struct {
	Code   string
	SentAt time.Time
	Sends  int
}

// Doc is a file CDC holds on a hub slot.
type Doc struct {
	Page, Name, Type string
	Size             int
	SHA256           string
	At               time.Time
}

// Application is the row on home once page 62's Submit (or 86's Update) went.
type Application struct {
	TranID, Year string
	Status       string // "Approval Pending at Intermediary", "TBR", ...
	Remarks      string
	Broker       string
	Submitted    time.Time
	Resubmits    int
	// Discrepant: CDC asks to correct the submitted profile, as read live (7009 since
	// 15-SEP, b4931fa1 on 2026-12-09): the row keeps "Approval Pending at Intermediary",
	// the profile reads "Discrepant", home lists Note in its grid, the form pages and
	// the document hub take changes, and the hub's "Submit Update" opens the declaration.
	Discrepant bool
	Note       string // the grid's note on Field in Section
	Field      string
	Section    string
	// NoteKept: the corrected profile was sent and CDC still lists Note in its grid,
	// with the discrepancy flag, while the profile no longer reads "Discrepant" (read
	// live on b4931fa1, 2026-12-10 11:50 PKT; cgp.NotesOpen).
	NoteKept bool
}

// correctable: CDC takes changes to a submitted profile (asked to correct it).
func (a *Account) correctable() bool {
	return a.App != nil && (a.App.Status == "TBR" || a.App.Discrepant)
}

func (a *Account) itemOr(id, def string) string {
	if v, ok := a.Items[id]; ok {
		return v
	}
	return def
}

func (a *Account) profileStatus() string {
	if a.App != nil && a.App.Discrepant {
		return "Discrepant"
	}
	if a.App != nil {
		return a.App.Status
	}
	return "Saved As Draft"
}

func (a *Account) typeLabel() string {
	switch a.Type {
	case NOR:
		return "Normal"
	case ASN:
		return "Sahulat"
	}
	return ""
}

// signup is a registration in progress in one browser session (pages 63-66).
type signup struct {
	CNIC, Email, Mobile string
	PasswordSet         bool
	Password            string
	Email6, SMS6        otp
}

// session is one APEX session (p_instance / the session= parameter).
type session struct {
	ID      string
	CNIC    string // signed in
	Signup  *signup
	Created time.Time
	// Religion is what the affidavit link's click sent (#519).
	Religion string
}

// render is one page as served: its one-time submission id and what it was.
type render struct {
	PSID     string
	Session  string
	Page     string
	Step     string
	Query    map[string]string
	Used     bool
	Staged   map[string]*Doc // upload dialogs: the file the attach staged
	Protect  string
	Rendered time.Time
}

// Event is one request CDC saw, for the journeys' assertions. Page, request
// and outcome only: never a value.
type Event struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"` // get | accept | ajax | upload
	Page    string    `json:"page"`
	Step    string    `json:"step,omitempty"`
	Request string    `json:"request,omitempty"`
	CNIC4   string    `json:"cnic4,omitempty"` // last four digits only
	Outcome string    `json:"outcome"`
}

func last4(cnic string) string {
	if len(cnic) < 4 {
		return cnic
	}
	return cnic[len(cnic)-4:]
}

func (s *Server) nextID(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s%d", prefix, s.seq)
}
