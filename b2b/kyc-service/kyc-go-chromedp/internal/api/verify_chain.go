package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Phase B1 (owner, 2026-11-30): true form-first. After pyPSX's email code (Q3: every
// draft has a verified owner) the person gives five things up front, the intake: the
// CNIC (already on the application), the CNIC's date of issue, the email and mobile
// for the KYC application, and the IBAN, with the account type. They then go
// straight to the form and the documents, and CDC's fixed page 50 chain runs from the
// intake in the background: registration's start, the date, the email code, the SMS
// code and the IBAN are queued by kyc-api as soon as CDC allows each one, so the
// person only types a code or presses Confirm, from the header's Verify panel,
// whenever they choose.
//
// Codes are sent eagerly (owner, Q1 of the B1 questions, 2026-11-30): a problem (an
// existing CDC account, a wrong date, a SIM not in the person's name, the liveness
// check) shows while the person starts the form, not at the end. A CDC code lasts
// 4 minutes (kycstate.CodeTTL); the panel says so, and Resend asks CDC for a new one
// through the same step as before (a new warm CDC session when the old one ended;
// the worker's idle reaper closes an unused window, steps/sessions). Nothing the
// person typed on the form or uploaded is touched by either.
//
// One rule keeps it from ever looping: each step is queued by the chain at most once
// (any job of that step already queued, by the chain or by the person, ends it);
// a refusal is the person's to fix in the panel. Registration follows the page's own
// three tries (registration.js). KYC_VERIFY_CHAIN=off turns the chain off at once.
// (KYC_CANONICAL_JOURNEY=off turned it off too until Step 2b removed that switch.)

func verifyChainOn() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("KYC_VERIFY_CHAIN")), "off")
}

// intakeKey marks identity_details written by the intake (its time, RFC 3339).
const intakeKey = kycstate.IntakeKey

// entryFor is the first screen's descriptor for this application (owner,
// 2026-12-01; kycstate.EntryFor): the hosted page's exchange and entry action and the
// Elements route "entry" give the same one (D11). A saved intake is never asked again.
func (s *Server) entryFor(ctx context.Context, tenant, app string) kycstate.Entry {
	saved := false
	if d, err := s.st.GetDraft(ctx, tenant, app); err == nil {
		saved = kycstate.IntakeSaved(d.Sections)
	}
	return kycstate.EntryFor(saved)
}

// saveIntake checks and keeps the intake on identity_details, the section the
// verification steps already read (email, mobile, iban, belongs_to) plus the date.
// The mobile is the person's own unless they say otherwise in the Verify panel.
//
// Every good value is kept even when another is refused (owner, 2026-12-06: one bad
// IBAN threw all four away, so the date, the email, the mobile and the IBAN were all
// asked again in Verify). The first refused field is returned; the chain runs the
// steps whose value it has, and the Verify panel asks only the missing one.
func (s *Server) saveIntake(ctx context.Context, v custody.Session, b map[string]json.RawMessage) (string, string) {
	str := func(k string) string { var x string; _ = json.Unmarshal(b[k], &x); return strings.TrimSpace(x) }
	fields := map[string]json.RawMessage{}
	field, problem := "", ""
	refuse := func(f, p string) {
		if field == "" {
			field, problem = f, p
		}
	}
	if date, err := cgp.ParseIssueDate(str("issue_date"), time.Now()); err == nil {
		fields["issue_date"] = rawValue(date)
	} else {
		refuse("issue_date", "Enter the date of issue printed on your CNIC (DD/MM/YYYY).")
	}
	if iban, err := cgp.CheckPakistanIBAN(str("iban")); err == nil {
		fields["iban"] = rawValue(iban)
	} else {
		refuse("iban", err.Error())
	}
	if email, ok := custody.ValidKYCEmail(str("email")); ok {
		fields["email"] = rawValue(email)
	} else {
		refuse("email", "Enter your own email. CDC sends a code to it, and CDC and your broker will contact you there.")
	}
	if mobile, ok := custody.ValidKYCMobile(str("mobile")); ok {
		fields["mobile"] = rawValue(mobile)
	} else {
		refuse("mobile", "Enter the mobile number registered to your CNIC (03XXXXXXXXX). CDC sends a code to it.")
	}
	if len(fields) == 0 {
		return field, problem
	}
	fields[intakeKey] = rawValue(time.Now().UTC().Format(time.RFC3339))
	if saved := s.identityInputs(ctx, v.Tenant, v.AppID); saved["belongs_to"] == "" {
		fields["belongs_to"] = rawValue("Self")
	}
	if e := s.saveIdentityInputs(ctx, v, fields); e != nil {
		return "", "Could not save your details. Try again in a minute."
	}
	return field, problem
}

// driveVerification queues the next page 50 step from the intake when one is due and
// nothing runs (see the package comment above). It is called where a page reads the
// application's state: the hosted page's state and the secure fields' model.
func (s *Server) driveVerification(ctx context.Context, v custody.Session, app store.Application) {
	if !verifyChainOn() || s.managed == nil {
		return
	}
	in := s.identityInputs(ctx, v.Tenant, v.AppID)
	// "I already have a CDC account" (owner, 2026-12-01) gives no intake: the chain
	// still signs in with a kept sign-in and asks for CDC's form read; the date, the
	// codes and the IBAN are the panel's own boxes. Any other path with no intake:
	// nothing (the panel's own boxes ask).
	existing := v.Path == "existing" || v.Path == "returning"
	// A CDC account pyPSX made, with no intake (started before Phase B1, 7e80b24e, or
	// registered from the panel's own boxes): only the kept sign-in, which needs nothing
	// typed (#518). Not in the frozen secure fields, whose page asks for it itself.
	reuseOnly := false
	if in[intakeKey] == "" && !existing {
		if !app.CDCAccountExists() || app.OnboardingMode == store.ModeSealed {
			return
		}
		reuseOnly = true
	}
	jobs, err := s.st.ListJobs(ctx, v.Tenant, v.AppID)
	if err != nil {
		return
	}
	for _, j := range jobs {
		if activeJob(j.Status) || j.Status == store.JobWaitingCDC {
			return
		}
	}
	queued := func(step, sub string) (n int, failed bool) {
		for _, j := range jobs {
			var p struct {
				SubStep string `json:"sub_step"`
			}
			_ = json.Unmarshal(j.Payload, &p)
			if j.Step == step && (sub == "" || p.SubStep == sub) {
				n++
				failed = failed || j.Status == store.JobFailed || j.Status == store.JobSuperseded
			}
		}
		return n, failed
	}
	j := s.evaluateNow(ctx, app)
	if reuseOnly && j.Drawer.Step != "reuse" {
		return
	}
	if !j.FormOpen && j.Drawer.Step != "reuse" { // the existing path's form opens after the sign-in
		return
	}
	ibanDue := func() bool {
		for _, g := range j.Gates {
			if g.Key == "iban" && (g.Status == kycstate.GateVerified || g.Status == kycstate.GateFailed) {
				return false
			}
		}
		n, _ := queued("identity", "iban_verify")
		return n == 0 && in["iban"] != ""
	}
	if (j.Stage == kycstate.StageForm || j.Stage == kycstate.StageSubmissionFailed) && ibanDue() {
		s.chainCommand(ctx, v, app, "iban", "verify_identity", map[string]any{"operation": "iban_verify", "iban": in["iban"]})
		return
	}
	if (j.Stage == kycstate.StageForm || j.Stage == kycstate.StageSubmissionFailed) && s.ibanRecheck(ctx, app, j, jobs) {
		return
	}
	if j.Stage == kycstate.StageForm || j.Stage == kycstate.StageSubmissionFailed {
		// Every check is done (or the IBAN waits for CDC): CDC's form read, the submit
		// prerequisite (nadra_not_read). kyc-worker queues it after the IBAN press
		// (steps/identity.go); an account whose page 50 was done before (a sign-in) never
		// pressed it here, so the chain asks for it, at most three times.
		if hasBlocker(j.SubmitBlockers, kycstate.NadraNotRead) {
			if n, _ := queued("schema", "form_pages"); n < 3 {
				s.chainCommand(ctx, v, app, j.Stage, "prefill", map[string]any{})
			}
		}
		return
	}
	if j.Stage != kycstate.StageRegistration && j.Stage != kycstate.StageIdentity {
		return
	}
	if in[intakeKey] == "" && j.Drawer.Step != "reuse" {
		return // the existing path: only the kept sign-in needs nothing typed
	}
	gate := func(k string) kycstate.GateStatus {
		for _, g := range j.Gates {
			if g.Key == k {
				return g.Status
			}
		}
		return kycstate.GateUnknown
	}
	action, body := "", map[string]any{}
	switch j.Drawer.Step {
	case "register":
		// Page 63, then the password page, until CDC sends its two codes (the page's
		// own three dispatches, registration.js); never after a refusal.
		if n, failed := queued("signup", ""); v.Path == "new" && n < 3 && !failed && in["email"] != "" && in["mobile"] != "" {
			action, body = "register", map[string]any{"email": in["email"], "mobile": in["mobile"]}
		}
	case "reuse":
		// Registered by pyPSX (or a kept, proven sign-in): signing in needs nothing from
		// the person, so the chain does it (the hosted page's own auto-reuse did it only
		// for a returning person). Once: a refused sign-in is the panel's.
		if n, _ := queued("identity", "sign_in"); n == 0 {
			action = "reuse"
		}
	case "issue_date":
		if n, _ := queued("identity", "issue_date"); n == 0 && gate("issue_date") != kycstate.GateFailed && in["issue_date"] != "" {
			action, body = "issue_date", map[string]any{"issue_date": in["issue_date"]}
		}
	case "identity":
		switch {
		case gate("email") != kycstate.GateVerified:
			if n, _ := queued("identity", "email_send"); n == 0 && in["email"] != "" {
				action, body = "verify_identity", map[string]any{"operation": "email_send", "email": in["email"]}
			}
		case gate("mobile") != kycstate.GateVerified:
			if n, _ := queued("identity", "sms_send"); n == 0 && in["mobile"] != "" {
				owner := in["belongs_to"]
				if owner == "" {
					owner = "Self"
				}
				action, body = "verify_identity", map[string]any{"operation": "sms_send", "mobile": in["mobile"], "belongs_to": owner,
					"relative_name": in["relative_name"], "relative_cnic": in["relative_cnic"]}
			}
		}
	}
	// The IBAN: pressed once from the intake unless CDC verified it. PENDING does not
	// mean pressed: before the press CDC already draws P50_RAAST_CHECK = N (E10),
	// which reads pending (D4). Its stage may already be the form (the IBAN is a
	// warning, never a block), so this is checked on both stages.
	before := gate("issue_date") == kycstate.GateVerified && gate("email") == kycstate.GateVerified && gate("mobile") == kycstate.GateVerified &&
		(j.AccountType != kycstate.Normal || gate("liveness") == kycstate.GateVerified) // CDC's page 50 is in order (D5)
	if action == "" && before &&
		gate("iban") != kycstate.GateVerified && gate("iban") != kycstate.GateFailed && in["iban"] != "" {
		if n, _ := queued("identity", "iban_verify"); n == 0 {
			action, body = "verify_identity", map[string]any{"operation": "iban_verify", "iban": in["iban"]}
		}
	}
	if action == "" {
		return
	}
	s.chainCommand(ctx, v, app, j.Drawer.Step, action, body)
}

// IBAN re-checks (owner, 2026-12-07, a live ID: "my iban is still being shown as Waiting for CDC").
// CDC answers the IBAN press late (2009 and 6301, 2026-11-23: not verified on the press, verified
// on a later read), and nothing read page 50 again before the submission (#459). So while the form
// is open, the IBAN was pressed and CDC still says pending, the chain queues a read of page 50
// (identity read_state_full: it reads, never presses) every ibanRecheckEvery, at most
// ibanRechecks times after the press. The submission still checks the IBAN itself.
const (
	ibanRecheckEvery = 5 * time.Minute
	ibanRechecks     = 6
)

func (s *Server) ibanRecheck(ctx context.Context, app store.Application, j kycstate.Journey, jobs []store.Job) bool {
	if gateOf(j.Gates, "iban") != kycstate.GatePending {
		return false
	}
	var pressed time.Time
	for _, job := range jobs {
		if job.Step == "identity" && subStepOf(job.Payload) == "iban_verify" && job.Status == store.JobCompleted && job.CreatedAt.After(pressed) {
			pressed = job.CreatedAt
		}
	}
	if pressed.IsZero() {
		return false
	}
	last, reads := pressed, 0
	for _, job := range jobs {
		if job.Step == "identity" && subStepOf(job.Payload) == "read_state_full" && job.CreatedAt.After(pressed) {
			reads++
			if job.CreatedAt.After(last) {
				last = job.CreatedAt
			}
		}
	}
	if reads >= ibanRechecks || time.Since(last) < ibanRecheckEvery {
		return false
	}
	if _, err := s.st.EnqueueJob(ctx, store.Job{ApplicationID: app.ID, Tenant: app.Tenant, Step: "identity", Payload: []byte(`{"sub_step":"read_state_full"}`)}); err != nil {
		log.Printf("[chain] application=%s iban re-check not queued: %v", app.ID, err)
		return false
	}
	log.Printf("[chain] application=%s iban re-check %d of %d queued (CDC said pending)", app.ID, reads+1, ibanRechecks)
	return true
}

func gateOf(gs []kycstate.Gate, key string) kycstate.GateStatus {
	for _, g := range gs {
		if g.Key == key {
			return g.Status
		}
	}
	return kycstate.GateUnknown
}

// chainCommand runs one hosted action for the chain, through the same command path a
// page's press takes (verifiedCommand: its checks, the lease, the running-job fence).
// Its log line names the step and the operation, never a value.
func (s *Server) chainCommand(ctx context.Context, v custody.Session, app store.Application, step, action string, body map[string]any) {
	data := map[string]json.RawMessage{}
	for k, x := range body {
		data[k] = rawValue(x)
	}
	raw, _ := json.Marshal(data)
	req, _ := http.NewRequestWithContext(ctx, "POST", "/kyc/hosted/"+action, bytes.NewReader(raw))
	out := &privateResponse{}
	s.verifiedCommand(out, req, action, raw, data, v, app)
	op, _ := body["operation"].(string)
	log.Printf("[chain] application=%s step=%s %s %s: %d", app.ID, step, action, op, out.status)
}

func hasBlocker(list []string, b string) bool {
	for _, x := range list {
		if x == b {
			return true
		}
	}
	return false
}
