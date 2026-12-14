// Package feed loads kycstate.Evaluate's input from the store. The worker (after a
// truth write) and the API (the shadow parity check, the canonical descriptor) both
// use it, so the two never build the input differently. It only reads.
//
// F14 (owner, 2026-11-27, ERRATA G3b and G4f): every signal is built here, from the
// database, the same way for kyc-api and kyc-worker. Before Gate 5 the API added the
// sign-in's signals (the email code, the path, a kept sign-in) and the worker did not,
// so the two evaluated different inputs for the same application.
package feed

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// CredentialReader says whether pyPSX keeps a retained CDC sign-in for a CNIC
// (steps.VaultCredentials). Both processes hold one over the same vault table.
type CredentialReader interface {
	RetainedCredentialAvailable(context.Context, string) (bool, error)
}

// Sources are readers the store does not carry itself. A process sets them once
// at start (SetSources); a nil reader means "no kept sign-in" for both processes.
type Sources struct {
	Credentials CredentialReader
}

var sources Sources

// SetSources is called once by cmd/server and cmd/worker with the same vault.
func SetSources(s Sources) { sources = s }

// StaleResetAfter: a password reset whose codes are older than this is no longer
// the next step (partner report H28, 2026-11-18; the signed-in session's own idle
// limit). The API's journeyFor uses the same value.
const StaleResetAfter = 30 * time.Minute

// Load builds the input for app. ok is false when the store keeps no canonical
// state or the application has no row yet. extra is OR-ed onto the signals read
// here (a test, or a fact a caller holds in memory); kyc-api and kyc-worker pass none.
func Load(ctx context.Context, st store.Store, app store.Application, extra kycstate.Signals, now time.Time) (kycstate.Input, store.ApplicationState, bool) {
	ss, ok := st.(store.ApplicationStates)
	if !ok {
		return kycstate.Input{}, store.ApplicationState{}, false
	}
	row, err := ss.GetApplicationState(ctx, app.Tenant, app.ID)
	if err != nil {
		return kycstate.Input{}, store.ApplicationState{}, false
	}
	in := kycstate.Input{ApplicationID: app.ID, RequestedType: app.AccountType, Truth: kycstate.ParseTruth(row.CDCTruth), TruthVersion: row.StateVersion, Now: now}
	if d, err := st.GetDraft(ctx, app.Tenant, app.ID); err == nil {
		in.Draft = map[string]json.RawMessage{}
		for k, v := range d.Sections {
			in.Draft[k] = v
		}
	}
	if proofs, err := ss.ListDocumentProofs(ctx, app.Tenant, app.ID, false); err == nil {
		for _, p := range proofs {
			in.Documents = append(in.Documents, kycstate.DocumentProof{Kind: p.Kind, SHA256: p.SHA256, SlotStatus: p.CDCSlotStatus, BytesGone: p.BytesGone(now)})
		}
	}
	in.Signals = merge(Signals(ctx, st, app, now), extra)
	in.Truth = Bridge(ctx, st, app, in.Truth) // a source no worker read has filled yet (record.go)
	return in, row, true
}

// Signals are pyPSX's own facts for app, all read from the database: the
// application row, its jobs, the custody state (the email code, the path chosen)
// and the retained sign-in. One function, so kyc-api and kyc-worker agree (F14).
func Signals(ctx context.Context, st store.Store, app store.Application, now time.Time) kycstate.Signals {
	s := kycstate.Signals{
		CDCAccountExists:      app.CDCAccountExists(),
		Registered:            app.CurrentPage == "signup:complete",
		RegistrationCodesSent: app.CurrentPage == "signup:awaiting_otp", // steps/signup.go: page 65 sent the codes
		Mode:                  app.OnboardingMode,                       // migration 0028 (F21)
	}
	var signIn custody.AppSignIn
	if repo, ok := st.(store.ManagedRepository); ok {
		m := &custody.Manager{Repo: repo}
		signIn = m.SignIn(ctx, app.Tenant, app.ID)
		s.EmailProved, s.Path = signIn.Verified, signIn.Path
		s.ReuseAvailable = reuseAvailable(ctx, m, app.CNIC)
	}
	if jobs, err := st.ListJobs(ctx, app.Tenant, app.ID); err == nil {
		jobSignals(&s, jobs, signIn, now)
		codeSignals(&s, jobs)
	}
	return s
}

// codeSignals: CDC's form read (NadraRead) and the CDC code sent last that is not
// verified yet (Phase B1, the Verify panel's notice): the newest identity job that
// sent or verified a code decides; the two sign-up codes while page 65 waits.
func codeSignals(s *kycstate.Signals, all []store.Job) {
	jobs := append([]store.Job(nil), all...)
	store.NewestJobs(jobs)
	if s.RegistrationCodesSent {
		if at := RegistrationCodesSentAt(jobs); !at.IsZero() {
			s.CodeSent, s.CodeSentAt = "register", at
		}
	}
	channel := ""
	for _, j := range jobs {
		if j.Status != store.JobCompleted {
			continue
		}
		var r struct {
			SubStep string `json:"sub_step"`
			Reader  int    `json:"reader"`
		}
		_ = json.Unmarshal([]byte(j.Result), &r)
		if j.Step == "schema" && r.SubStep == "form_pages" && r.Reader >= kycstate.FormReader {
			s.NadraRead = true
		}
		if j.Step != "identity" || channel != "" {
			continue
		}
		var p struct {
			SubStep string `json:"sub_step"`
		}
		_ = json.Unmarshal(j.Payload, &p)
		switch p.SubStep {
		case "email_send":
			channel, s.CodeSent, s.CodeSentAt = "email", "email", j.UpdatedAt
		case "sms_send":
			channel, s.CodeSent, s.CodeSentAt = "mobile", "mobile", j.UpdatedAt
		case "email_verify", "sms_verify":
			channel = "verified" // the newest code was used
		}
	}
	if s.CodeSent == "" && s.RegistrationCodesSent {
		s.CodeSent = "register"
	}
}

// reuseAvailable: a proven, current CDC sign-in is kept for this CNIC (the API's
// reuseAvailable, partner_flow.go, H42).
func reuseAvailable(ctx context.Context, m *custody.Manager, cnic string) bool {
	if sources.Credentials == nil {
		return false
	}
	p, err := m.Person(ctx, cnic)
	if err != nil || p.Stale || p.ProvenAt.IsZero() {
		return false
	}
	yes, err := sources.Credentials.RetainedCredentialAvailable(ctx, cnic)
	return err == nil && yes
}

// jobSignals: the newest submission job running or failed, a home read queued, a
// map hold, and where the newest flow job left the registration (H28, H31).
func jobSignals(s *kycstate.Signals, all []store.Job, signIn custody.AppSignIn, now time.Time) {
	jobs := append([]store.Job(nil), all...)
	store.NewestJobs(jobs) // newest first, as journeyFor reads them
	var submission, resume *store.Job
	flowSeen := false
	for i := range jobs {
		j := &jobs[i]
		if j.Status == store.JobWaitingCDC {
			s.WaitingForCDCUpdate = true // the map gate's own hold (journeyFor)
		}
		switch j.Step {
		case "submission":
			// The newest by creation, as the API's submissionState picks it.
			if submission == nil || j.CreatedAt.After(submission.CreatedAt) {
				submission = j
			}
		case "resume":
			if resume == nil {
				resume = j
			}
		}
		// The newest finished flow job routes the registration, as journeyFor's
		// "latest": identity, signup, password_reset or submission.
		if !flowSeen && (j.Status == store.JobCompleted || j.Status == store.JobFailed) &&
			(j.Step == "identity" || j.Step == "signup" || j.Step == "password_reset" || j.Step == "submission") {
			flowSeen = true
			var r struct {
				Next string `json:"next"`
			}
			_ = json.Unmarshal([]byte(j.Result), &r)
			switch r.Next {
			case "reset":
				// H28: codes older than the session's idle limit are not a reset in
				// progress; nor is one the person came back from (email proved again).
				fresh := j.UpdatedAt.IsZero() || now.Sub(j.UpdatedAt) <= StaleResetAfter
				back := !signIn.ProvedAt.IsZero() && signIn.ProvedAt.After(j.UpdatedAt)
				s.ResetPending = fresh && !back
			case "existing_account":
				s.CDCAnsweredExisting = true // H31: CDC said "User Already Exist" at 63
			}
		}
	}
	// A sign-up job that failed or was superseded stops the background registration
	// (api driveVerification's "never after a refusal").
	for i := range jobs {
		if j := &jobs[i]; j.Step == "signup" && (j.Status == store.JobFailed || j.Status == store.JobSuperseded) {
			s.RegistrationStopped = true
		}
	}
	// The newest date-of-issue step (jobs are newest first): refused, until one passes.
	for i := range jobs {
		if j := &jobs[i]; j.Step == "identity" && subStepOf(j.Payload) == "issue_date" {
			s.IssueDateRefused = j.Status == store.JobFailed
			break
		}
	}
	running := func(j *store.Job) bool {
		// A held job (WAITING_CDC, or WAITING_PYPSX: held for pyPSX's team, owner 2026-12-14)
		// is still on its way: the person reads "being sent", never a failure.
		return j != nil && (j.Status == store.JobPending || j.Status == store.JobClaimed || j.Status == store.JobRetry || store.JobHeld(j.Status))
	}
	s.SubmissionRunning = running(submission)
	s.SubmissionFailed = submission != nil && submission.Status == store.JobFailed
	s.CheckingCDC = running(resume)
	// A page 50 read running is CDC being checked too (#5).
	for i := range jobs {
		if j := &jobs[i]; j.Step == "identity" && Page50ReadSubStep(j.Payload) && running(j) {
			s.CheckingCDC = true
		}
	}
}

func subStepOf(payload []byte) string {
	var p struct {
		SubStep string `json:"sub_step"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.SubStep
}

// Page50ReadSubStep: an identity job that only reads page 50 (or signs in, which
// reads it), never one that sends a value to CDC.
func Page50ReadSubStep(payload []byte) bool {
	var p struct {
		SubStep string `json:"sub_step"`
	}
	_ = json.Unmarshal(payload, &p)
	switch p.SubStep {
	case "sign_in", "signin", "login", "session_check", "read_state", "state", "warmup", "resume", "read_state_full", "state_full", "full_state":
		return true
	}
	return false
}

func merge(a, b kycstate.Signals) kycstate.Signals {
	a.EmailProved = a.EmailProved || b.EmailProved
	if a.Path == "" {
		a.Path = b.Path
	}
	a.CDCAccountExists = a.CDCAccountExists || b.CDCAccountExists
	a.ReuseAvailable = a.ReuseAvailable || b.ReuseAvailable
	a.RegistrationCodesSent = a.RegistrationCodesSent || b.RegistrationCodesSent
	a.Registered = a.Registered || b.Registered
	if a.CodeRefused == "" {
		a.CodeRefused = b.CodeRefused
	}
	a.SubmissionRunning = a.SubmissionRunning || b.SubmissionRunning
	a.SubmissionFailed = a.SubmissionFailed || b.SubmissionFailed
	a.CheckingCDC = a.CheckingCDC || b.CheckingCDC
	a.WaitingForCDCUpdate = a.WaitingForCDCUpdate || b.WaitingForCDCUpdate
	a.ResetPending = a.ResetPending || b.ResetPending
	a.CDCAnsweredExisting = a.CDCAnsweredExisting || b.CDCAnsweredExisting
	a.RegistrationStopped = a.RegistrationStopped || b.RegistrationStopped
	if a.Mode == "" {
		a.Mode = b.Mode
	}
	a.NadraRead = a.NadraRead || b.NadraRead
	a.IssueDateRefused = a.IssueDateRefused || b.IssueDateRefused
	if a.CodeSent == "" {
		a.CodeSent, a.CodeSentAt = b.CodeSent, b.CodeSentAt
	}
	return a
}

// Evaluate loads and evaluates app; ok as Load.
func Evaluate(ctx context.Context, st store.Store, app store.Application, extra kycstate.Signals, now time.Time) (kycstate.Journey, store.ApplicationState, bool) {
	in, row, ok := Load(ctx, st, app, extra, now)
	if !ok {
		return kycstate.Journey{}, row, false
	}
	return kycstate.Evaluate(in), row, true
}
