package kycstate

import "encoding/json"

// The first screen (owner, 2026-12-01): which paths the person can take and which
// boxes each asks, one descriptor for the hosted page and Elements (D11).
//
//   - new: CNIC, email, mobile, then the intake (date of issue, IBAN) and the
//     account type. The form opens after pyPSX's email code (Phase B1).
//   - existing ("I already have a CDC account"): CNIC, email and mobile only. No
//     date of issue, no IBAN, no page 63 registration: after the email code the
//     person signs in to CDC (or resets the password), CDC's home is read, and
//     #510 routes (broker_connect, the pending notice) or the draft opens. The
//     mobile stays (owner, 2026-12-01): custody.Begin sends a returning person's
//     code only when the email and the mobile match the contact of record.
//
// An application whose intake is saved (Case A, a new browser on a fresh link)
// never asks the date of issue or the IBAN again (owner, 2026-12-01).

// Entry field keys, in the order they are asked.
const (
	EntryCNIC      = "cnic"
	EntryEmail     = "email"
	EntryMobile    = "mobile"
	EntryIssueDate = "issue_date"
	EntryIBAN      = "iban"
)

// EntryPath is one choice on the first screen.
type EntryPath struct {
	Key   string `json:"key"`   // "new" or "existing", the path custody.Begin takes
	Label string `json:"label"` // shown as is
	// Fields are the boxes asked on this path, EntryCNIC first.
	Fields []string `json:"fields"`
	// AccountType: the Sahulat / Normal choice is asked (a new CDC account only; an
	// existing one keeps CDC's type).
	AccountType bool `json:"account_type"`
}

// Entry is the first screen's descriptor.
type Entry struct {
	Paths []EntryPath `json:"paths"`
	// IntakeSaved: this application's intake is kept; it is not asked again.
	IntakeSaved bool `json:"intake_saved"`
}

// EntryFor is the first screen for an application whose intake is (or is not) saved.
func EntryFor(intakeSaved bool) Entry {
	fields := []string{EntryCNIC, EntryEmail, EntryMobile}
	newFields := append([]string(nil), fields...)
	if !intakeSaved {
		newFields = append(newFields, EntryIssueDate, EntryIBAN)
	}
	return Entry{IntakeSaved: intakeSaved, Paths: []EntryPath{
		{Key: "new", Label: "I am new to CDC", Fields: newFields, AccountType: true},
		{Key: "existing", Label: "I already have a CDC account", Fields: fields},
	}}
}

// IntakeKey marks the identity_details written by the intake (its time, RFC 3339).
const IntakeKey = "intake_at"

// IntakeSaved: the draft's identity_details hold an intake.
func IntakeSaved(draft map[string]json.RawMessage) bool {
	var d map[string]json.RawMessage
	if json.Unmarshal(draft["identity_details"], &d) != nil {
		return false
	}
	var at string
	return json.Unmarshal(d[IntakeKey], &at) == nil && at != ""
}

// existingPath: the person said they already have a CDC account (or pyPSX knows
// them: custody turns a known CNIC into "returning").
func existingPath(p string) bool { return p == "existing" || p == "returning" }

// signInStep: the steps that reach an existing CDC account.
func signInStep(next string) bool { return next == "sign_in" || next == "reuse" || next == "recover" }
