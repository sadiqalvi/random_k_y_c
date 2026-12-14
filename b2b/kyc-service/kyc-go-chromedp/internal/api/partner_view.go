// What a partner and the admin views see of an application without its values: safeApp
// (masked), cdcProfile and cdcChecks, job pages and submission failures as fixed words.
// The hosted page, the admin console and the retired-key reads use them. Moved out of
// partner_flow.go in HOSTED_ROADMAP Step 2a (2026-12-08).
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// failedJobState is a refused job's reason as a fixed word, from the flags the job
// set where the refusal was known, never guessed from its text and never CDC's
// words (partner report H25 and H31, 2026-11-18: every refusal was "invalid", and
// the secure fields read a refused CNIC issue date as invalid_cnic):
//   - issue_date_rejected: CDC did not accept the CNIC's date of issuance
//     (steps.step1PendingOutcome, issue_date_rejected)
//   - cnic_not_verified: CDC could not verify the CNIC itself ("citizen number is
//     not verified", 2026-11-18); the date is not the problem
//   - already_registered: CDC already has an account for this CNIC; registration
//     was stopped and sign-in is next (steps/signup.go, next existing_account)
//   - bank_not_found: CDC gave no bank name for the IBAN after three tries, so the
//     IBAN was not sent (steps.bankNameOutcome; partner report H38, 2026-11-20)
//   - invalid: anything else
func failedJobState(result string) string {
	var r struct {
		Next              string `json:"next"`
		IssueDateRejected bool   `json:"issue_date_rejected"`
		CNICNotVerified   bool   `json:"cnic_not_verified"`
		BankNotFound      bool   `json:"bank_not_found"`
	}
	_ = json.Unmarshal([]byte(result), &r)
	switch {
	case r.CNICNotVerified:
		return "cnic_not_verified"
	case r.IssueDateRejected:
		return "issue_date_rejected"
	case r.Next == "existing_account":
		return "already_registered"
	case r.BankNotFound:
		return "bank_not_found"
	}
	return "invalid"
}

// contactOfRecord: the person behind this application has a contact of record
// (custody.Person.KYC). Read only; false without hosted custody.
func (s *Server) contactOfRecord(ctx context.Context, a store.Application) bool {
	if s.managed == nil || a.CNIC == "" {
		return false
	}
	p, e := s.managed.Person(ctx, a.CNIC)
	return e == nil && p.KYC
}

func (s *Server) safeApp(ctx context.Context, a store.Application) map[string]any {
	email, mobile := "", ""
	if meta, e := s.uiMetadata(ctx, a.Tenant, a.ID, nil); e == nil {
		email, mobile = meta.Email, meta.Mobile
	}
	// Once CDC registration made the applicant's own email and mobile the contact
	// of record (owner, 2026-11-13), the first screen's pair is not the one any check
	// uses, so it is not given: a partner that filled its form from it was refused
	// (partner report H35, 2026-11-19). Nor is the record, not even masked (owner,
	// 2026-11-19): the partner asks for "the email and mobile from your application",
	// and only a wrong try answers with the masked hint (mismatchDetail).
	ofRecord := s.contactOfRecord(ctx, a)
	if ofRecord {
		email, mobile = "", ""
	}
	// One rule with the webhooks' status (store.Application.ReviewStatus): corrections
	// are open while CDC's status says TBR or its home lists notes (owner, 2026-12-09,
	// replacing D9; b4931fa1 showed "under review" while CDC asked for the father's
	// name to be corrected).
	status := a.ReviewStatus()
	// The sign-in found the account already opened with this broker: the status
	// says so, as the journey's cdc_profile does (partner report H29, 2026-11-18:
	// it stayed "in_progress", "Registering CDC account"). Only this view moves:
	// the ledger stays IN_PROGRESS, because COMPLETED would put the person on the
	// broker's account-opening queue (internalSubmitted lists "approved") for an
	// account the broker has already opened.
	openedHere := status == "in_progress" && s.openedHere(ctx, a)
	if openedHere {
		status = "approved"
	}
	sending := ""
	if status == "in_progress" {
		sending = s.submissionState(ctx, a.Tenant, a.ID)
	}
	stage, label := "registration", "Registering CDC account"
	if sending == "running" {
		// The submission sends every page and document to CDC, several minutes
		// (partner report H51, 2026-11-22: it read "in_progress", "Completing
		// application", so a returning page opened the form).
		status, stage, label = "submitting", "submitting", "Sending to CDC"
	} else if sending == "failed" && !strings.HasPrefix(a.CurrentPage, "identity:") {
		stage, label = "submission_failed", "Not sent to CDC: submit again"
	} else if a.IdentityDone() {
		stage, label = "form", "Completing application"
	} else if strings.HasPrefix(a.CurrentPage, "identity:") || a.CurrentPage == "awaiting_issue_date" || a.CurrentPage == "awaiting_biometric" {
		stage, label = "identity", "Verifying identity"
	}
	switch status {
	case "submitted":
		stage, label = "submitted", "Submitted to CDC"
	case "under_review":
		stage, label = "under_review", "Under review at CDC"
	case "approved":
		stage, label = "approved", "Approved"
		if openedHere {
			stage, label = "account_opened", "Account already open with the broker"
		}
	case "rejected":
		stage, label = "rejected", "Rejected"
	case "needs_correction":
		stage, label = "action_required", "Corrections requested"
	}
	return map[string]any{"id": a.ID, "status": status, "stage_key": stage, "stage": label, "account_label": accountLabel(a.AccountType), "account_type": policy.Of(a.AccountType), "broker_code": a.BrokerCode, "broker_name": a.BrokerName, "trading_key_id": a.TradingKeyID, "trading_key_label": a.TradingKeyLabel, "email": email, "mobile": mobile, "contact_of_record": ofRecord, "created_at": a.CreatedAt, "updated_at": a.UpdatedAt, "partner_ui": true,
		// The submission's current status and every remark (owner, 2026-10-30);
		// digits and emails masked in this sealed view.
		"cdc_status": a.CDCStatus, "cdc_reference": a.CDCReference, "broker_request_status": a.BrokerRequestStatus,
		"broker_request_status_date": a.BrokerRequestStatusDate, "broker_request_reference": a.BrokerRequestReference,
		"remarks": remarksOf(a, true)}
}
func (s *Server) partnerApplication(r *http.Request, a store.Application) any {
	if s.isSealed(r.Context(), a.Tenant, a.ID) {
		m := s.safeApp(r.Context(), a)
		s.withStatusCheck(r.Context(), a, m) // a submitted application's CDC status, read on view
		return m
	}
	out := publicApp(a)
	out.StatusCheck = s.statusCheck(r.Context(), a)
	return out
}

// submissionState is the newest submission job's state: "running" while it is
// queued, running or waiting to try again; "failed" when it ended without the
// application reaching CDC; "" otherwise (none, or it succeeded).
func (s *Server) submissionState(ctx context.Context, tenant, id string) string {
	jobs, err := s.st.ListJobs(ctx, tenant, id)
	if err != nil {
		return ""
	}
	var newest *store.Job
	for i, j := range jobs {
		if j.Step == "submission" && (newest == nil || j.CreatedAt.After(newest.CreatedAt)) {
			newest = &jobs[i]
		}
	}
	switch {
	case newest == nil:
		return ""
	case activeJob(newest.Status) || store.JobHeld(newest.Status): // held for CDC's form or for pyPSX's team (opshold): still being sent
		return "running"
	case newest.Status == store.JobFailed:
		return "failed"
	}
	return ""
}

// openedHere: the sign-in's read of CDC's home found an account already opened
// with this application's broker ("Account Opened", steps.Resume opened_here).
func (s *Server) openedHere(ctx context.Context, a store.Application) bool {
	raw, err := s.st.GetPortalFacts(ctx, a.Tenant, a.ID)
	if err != nil {
		return false
	}
	p, _ := store.FactsFromJSON(raw)["cdc_profile"].(map[string]any)
	return p != nil && p["opened_here"] == true
}

// cdcProfile is what CDC's home showed after sign-in (steps.Resume), in words:
// (a Normal account stopped here as "normal" until 2026-11-12, when Normal opened),
// "corrections" (CDC asked for changes), "submitted" (already sent to CDC), or nil.
// Both UIs route by it (2026-10-29).
func (s *Server) cdcProfile(ctx context.Context, a store.Application) map[string]any {
	// checking: the read of CDC's home queued after sign-in has not finished. The
	// page waits on one screen instead of stepping through the identity pages
	// first (2026-10-29: it showed the CNIC page, then the form, then stopped).
	if jobs, e := s.st.ListJobs(ctx, a.Tenant, a.ID); e == nil {
		store.NewestJobs(jobs)
		for _, j := range jobs {
			if j.Step == "resume" {
				if j.Status == store.JobPending || j.Status == store.JobClaimed || j.Status == store.JobRetry || j.Status == store.JobWaitingCDC {
					return map[string]any{"state": "checking", "detail": "Checking your CDC account…"}
				}
				break
			}
		}
	}
	raw, err := s.st.GetPortalFacts(ctx, a.Tenant, a.ID)
	if err != nil {
		return nil
	}
	p, _ := store.FactsFromJSON(raw)["cdc_profile"].(map[string]any)
	if p == nil {
		return nil
	}
	state := ""
	switch {
	case p["opened_here"] == true:
		state = "opened"
	// #510 (Phase B1, owner 2026-11-30): another broker's application and none with
	// this one. Its "submitted" and "approved" are that broker's, not this one's: a
	// pending one is not "already submitted" here, and an opened one is never a
	// pending block (it connects to this broker).
	case p["elsewhere"] == kycstate.ElsewherePending:
		state = "pending_elsewhere"
	case p["elsewhere"] == kycstate.ElsewhereOpened:
		state = "opened_elsewhere"
	case p["corrections"] == true:
		state = "corrections"
	case p["submitted"] == true || p["approved"] == true:
		state = "submitted"
	}
	if state == "" {
		return nil
	}
	broker := a.BrokerName
	if broker == "" {
		broker = "this broker"
	}
	msg := map[string]string{
		"opened":            "You already have an account with " + broker + " on CDC. Nothing more is needed.",
		"corrections":       "CDC has asked for corrections to your submitted application. Review them and send them back.",
		"submitted":         "Your application is already submitted to CDC. Nothing more is needed on the form.",
		"pending_elsewhere": kycstate.PendingElsewhereNotice,
		"opened_elsewhere":  kycstate.OpenedElsewhereNotice,
	}[state]
	at, _ := p["account_type"].(string)
	return map[string]any{"state": state, "detail": msg, "read_at": p["read_at"], "account_type": at}
}

// cdcChecks is what CDC's page 50 last showed for this application, as status
// words only ("verified" / "needed"), never a value. 2026-10-27: test1 asked for
// an email CDC had already verified, because the partner page could not see
// page 50's flags. From the newest identity job that read page 50.
func (s *Server) cdcChecks(ctx context.Context, a store.Application) map[string]string {
	jobs, e := s.st.ListJobs(ctx, a.Tenant, a.ID)
	if e != nil {
		return nil
	}
	store.NewestJobs(jobs)
	// A verification that succeeded after the last page-50 read counts too:
	// 2026-10-28 the IBAN's own job said "identity complete" while the older
	// read still said IBAN needed, and the page sent the person back to Bank.
	later := map[string]bool{}
	for _, j := range jobs {
		if j.Step != "identity" || (j.Status != store.JobCompleted && j.Status != store.JobFailed) {
			continue
		}
		var probe map[string]any
		if json.Unmarshal([]byte(j.Result), &probe) == nil {
			if _, read := probe["email_verified"]; read {
				break // reached the newest page-50 read
			}
		}
		if j.Status == store.JobCompleted {
			switch subStepOf(j.Payload) {
			case "iban_verify", "verify_iban", "iban":
				later["iban"] = true
			case "email_verify":
				later["email"] = true
			case "sms_verify":
				later["mobile"] = true
			}
		}
	}
	complete := a.CurrentPage == "identity:complete" || a.IdentityDone()
	for _, j := range jobs {
		if j.Step != "identity" || (j.Status != store.JobCompleted && j.Status != store.JobFailed) {
			continue
		}
		var r map[string]any
		if json.Unmarshal([]byte(j.Result), &r) != nil {
			continue
		}
		if _, ok := r["email_verified"]; !ok {
			continue // this job did not read page 50
		}
		word := func(done bool) string {
			if done {
				return "verified"
			}
			return "needed"
		}
		flag := func(k string) bool { b, _ := r[k].(bool); return b }
		out := map[string]string{
			"email":   word(complete || later["email"] || flag("email_verified")),
			"mobile":  word(complete || later["mobile"] || flag("mobile_verified")),
			"iban":    word(complete || later["iban"] || flag("iban_verified")),
			"read_at": j.UpdatedAt.UTC().Format(time.RFC3339),
		}
		// The IBAN is read again at every submission and its verdict written onto
		// the IBAN step (partner report H53, 2026-11-23: "verified" from a read 3 days
		// old while CDC said N): read_at is then that read's time.
		if ij := newestIBANJob(jobs); ij != nil && ij.UpdatedAt.After(j.UpdatedAt) {
			out["read_at"] = ij.UpdatedAt.UTC().Format(time.RFC3339)
		}
		if complete && newestIBANUnconfirmed(jobs) {
			out["iban"] = "unconfirmed" // CDC took it; its own check did not confirm it (#453)
		}
		out["issue_date"] = "verified"
		if !complete && (flag("issue_date_required") || flag("issue_date_rejected")) {
			out["issue_date"] = "needed"
		}
		out["liveness"] = "not_required"
		if flag("liveness_required") {
			out["liveness"] = "needed"
		}
		return out
	}
	return nil
}

func (s *Server) projectApplications(ctx context.Context, apps []store.Application) []any {
	out := make([]any, 0, len(apps))
	for _, a := range apps {
		if s.isSealed(ctx, a.Tenant, a.ID) {
			out = append(out, s.safeApp(ctx, a))
		} else {
			out = append(out, a)
		}
	}
	return out
}

// ibanUnconfirmed: an IBAN step CDC took without confirming the account
// (steps/identity.go iban_verify, "iban_verified": false).
func ibanUnconfirmed(result string) bool {
	var r struct {
		SubStep      string `json:"sub_step"`
		IBANVerified *bool  `json:"iban_verified"`
	}
	return json.Unmarshal([]byte(result), &r) == nil && r.SubStep == "iban_verify" && r.IBANVerified != nil && !*r.IBANVerified
}

// newestIBANUnconfirmed: the newest completed IBAN step is one CDC did not confirm.
func newestIBANUnconfirmed(jobs []store.Job) bool {
	newest := newestIBANJob(jobs)
	return newest != nil && ibanUnconfirmed(newest.Result)
}

// newestIBANJob is the newest completed IBAN step (nil when there is none).
func newestIBANJob(jobs []store.Job) *store.Job {
	var newest *store.Job
	for i, j := range jobs {
		if j.Step == "identity" && j.Status == store.JobCompleted && subStepOf(j.Payload) == "iban_verify" && (newest == nil || j.UpdatedAt.After(newest.UpdatedAt)) {
			newest = &jobs[i]
		}
	}
	return newest
}

// pageJob is a job as the hosted page and the secure fields read it: a failed
// submission also carries its kind and the sentence to show (partner report H52).
func (s *Server) pageJob(ctx context.Context, j store.Job) jobStatusResp {
	js := jobStatus(j)
	if j.Step == "submission" && j.Status == store.JobFailed {
		js.Kind = s.submissionFailureKind(ctx, j)
		js.Message = submissionFailureMessage(js.Kind)
	}
	// D4 (owner, 2026-12-14): a submission still on its way after opshold.LongWait (held for
	// pyPSX's team, as a rule) gets one calm line; never a reason. A wait for CDC's form has
	// its own sentence on the page.
	if j.Step == "submission" && !js.Done && j.Status != store.JobWaitingCDC && jobNow().Sub(j.CreatedAt) >= opshold.LongWait {
		js.Notice = opshold.LongWaitNotice
	}
	return js
}

// submissionFailureKind is why a submission failed, as the error log names it:
// the kind the submission wrote in its result ("reason": iban_not_verified,
// cdc_held), else the worker's error log entry for the job, else, for a send that
// failed before the log existed, pyPSX's own "CDC did not answer" (cgp's
// UnavailableError text, never CDC's words). "" when none says.
func (s *Server) submissionFailureKind(ctx context.Context, j store.Job) string {
	var res struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal([]byte(j.Result), &res) == nil && res.Reason != "" {
		return res.Reason
	}
	if el, ok := s.st.(store.ErrorLog); ok {
		if list, err := el.ErrorsFor(ctx, j.Tenant, j.ApplicationID, j.CreatedAt.Add(-time.Minute), 500); err == nil {
			kind := ""
			for _, e := range list {
				if e.JobID == j.ID && e.Kind != "" {
					kind = e.Kind // oldest first: the last is the final try's
				}
			}
			if kind != "" {
				return kind
			}
		}
	}
	if strings.Contains(j.LastError, "CDC did not answer") {
		return errlog.CDCDown
	}
	return ""
}

// submissionFailureMessage is the review section's sentence for a failed send
// (partner report H52, 2026-11-23: it showed "max attempts (8) reached:
// submission: open page 62: CDC did not answer 56/ within 30s ..."). Fixed
// sentences only: never the job's text, CDC's words or the person's details.
func submissionFailureMessage(kind string) string {
	switch kind {
	case errlog.IBANNotVerified:
		return "CDC has not verified your bank account yet, so it did not take your application. Check your IBAN, or submit again later."
	case errlog.CDCHeld:
		return "CDC did not take your application yet. Your answers are saved: submit again later."
	case errlog.CDCDown, errlog.PyPSXFault:
		return "CDC did not answer. Your answers are saved: submit again in a few minutes."
	case errlog.CDCRefused, errlog.NotAccepted, errlog.WrongFormat:
		return "CDC did not accept one of your answers. Check the items below and submit again."
	case errlog.Missing:
		return "Some answers are missing. Finish the items below and submit again."
	case errlog.CDCChanged:
		return "CDC changed part of its form. Your answers are saved: submit again later."
	}
	return "Your application was not sent to CDC. Your answers are saved: submit again."
}
