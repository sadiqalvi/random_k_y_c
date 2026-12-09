package steps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// AccountType records the applicant's Sahulat/Normal choice once and optionally
// drives profile creation (page 1→139) plus a page-113 correction for ASN
// (runtime.select_account_type / _ensure_profile).
//
// A repeat once the step has completed succeeds without re-driving CGP (same
// type) or is refused (a different type): CDC takes the choice once.
func AccountType(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p accountTypePayload
		_ = json.Unmarshal(job.Payload, &p)
		asked, terr := policy.Normalize(p.AccountType)
		if terr != nil {
			return worker.Terminal(terr.Error())
		}

		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("account_type: application not found")
		}
		// The type asked for, else the one chosen at create (Sahulat or Normal,
		// 2026-11-12; Sahulat only from 2026-10-22).
		at := asked
		if at == "" {
			at = policy.Of(app.AccountType)
		}
		// Phase B3 (#312, owner 2026-12-04, Stage 2): an existing CDC account switches on
		// page 113 by the button's own script, while nothing is submitted.
		if p.SubStep == SwitchSubStep {
			return switchOnCDC(ctx, prov, st, job, app, p, at)
		}
		// Asked once. "Done" means this step completed (the application reached
		// the biometric gate or went past it) — NOT that AccountType is set: the
		// create call already records the type the applicant picked, and treating
		// that as done skipped the CDC profile creation entirely (live 2026-09-26).
		if accountTypeDone(app) {
			if at != app.AccountType {
				return worker.Terminal("account_type: the account type is already " + app.AccountType + " on CDC; it can only be chosen once")
			}
			setJobResult(ctx, st, job.ID, stageResult("account_type",
				"account type already recorded as "+app.AccountType+". "+afterAccountType(app.AccountType), nextIssueDate, true))
			return nil
		}
		if app.Status != string(ledger.BiometricPending) && app.Status != string(ledger.InProgress) {
			return worker.Terminal("account_type: application is " + app.Status + "; account type already settled")
		}

		// Record BEFORE any CGP work (runtime.select_account_type).
		if err := st.SetAccountType(ctx, job.Tenant, job.ApplicationID, at); err != nil {
			return err
		}
		// Before CDC has an account (no registration, no sign-in, no password to
		// create a profile with) the type is pyPSX's own record only: nothing else
		// moves. F16 (ERRATA §4b, fixed at Gate 5, owner 2026-11-27): this path
		// went on to write current_page = awaiting_issue_date and the biometric
		// status, which CDCAccountExists() reads as a CDC account, so page 63 was
		// refused for good ("already registered") without asking CDC (rehearsal
		// journey 6). The type can be switched again until registration; the
		// sign-in after Register runs this step again and creates the profile.
		if preCDCChoice(app, p) {
			setJobResult(ctx, st, job.ID, stageResult("account_type",
				"account type "+at+" recorded; CDC has no account yet, so it can still be changed. Next: register on CDC.", nextRegisterFirst, false))
			return nil
		}
		// Page 50's step 1 comes next: the CNIC's date of issuance (and the
		// liveness check on a Normal account).
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "awaiting_issue_date")
		// Park at the step-1 gate (Python runtime._park_at_biometric). Without this
		// the status never left IN_PROGRESS, so the biometric lane's throttle refused
		// every check ("no scan needed: application is IN_PROGRESS").
		_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.BiometricPending)

		// Optional CGP profile creation when credentials are present.
		if strings.TrimSpace(p.Password) != "" {
			if err := ensureProfile(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password, at); err != nil {
				return classify(err)
			}
		}
		setJobResult(ctx, st, job.ID, stageResult("account_type",
			"account type "+at+" recorded. "+afterAccountType(at), nextIssueDate, false))
		return nil
	}
}

// afterAccountType says what page 50's step 1 will ask for next: the CNIC's date
// of issuance for every account, and the liveness check in CDC Access on a Normal
// one (an Asaan / Sahulat account goes straight on to email after the date).
func afterAccountType(at string) string {
	if at == cgp.AccountNormal {
		return "Next: " + cgp.IssueDateInstruction + " A Normal account also needs the liveness check: " + cgp.BiometricInstruction
	}
	return "Next: " + cgp.IssueDateInstruction
}

// nextRegisterFirst: the account type was chosen before CDC has an account.
const nextRegisterFirst = "register"

// preCDCChoice: the type is chosen while CDC has no account for this application
// (registration not finished, no sign-in held) and no password was given to
// create a profile with. Such a choice touches nothing but the type on record
// (F16). With a password the old path runs (the caller asked for a profile).
func preCDCChoice(app store.Application, p accountTypePayload) bool {
	return !app.CDCAccountExists() && strings.TrimSpace(p.Password) == ""
}

// accountTypeDone reports whether the account-type step has completed: it parks
// the application at the biometric gate, and every later stage moves
// current_page past registration.
func accountTypeDone(app store.Application) bool {
	if app.AccountType == "" {
		return false
	}
	if app.Status == string(ledger.BiometricPending) {
		return true
	}
	return app.CurrentPage != "" && !strings.HasPrefix(app.CurrentPage, "signup:")
}

// ensureProfile is the synchronous half of runtime._ensure_profile:
// create as NORMAL (only observed path), then switch via page 113 when ASN.
// key is the SessionKey (broker-scoped); CDC is addressed with its CNIC.
func ensureProfile(ctx context.Context, prov IdentitySessionProvider, key, password, wantType string) error {
	sess, instance, release, err := openWarm(ctx, prov, key, password)
	if err != nil {
		if isBadCredentials(err) {
			return worker.Terminal("account_type: CGP login failed (bad credentials?)")
		}
		return err
	}
	defer release()

	homeURL := cgp.HomePath
	if instance != "" {
		homeURL += "?session=" + instance
	}
	homeHTML, err := cgp.MapGet(ctx, sess, homeURL)
	if err != nil {
		return err
	}
	state, err := cgp.ParseHome(homeHTML, instance)
	if err != nil {
		return err
	}
	return ensureProfileOn(ctx, sess, state, LoginCNIC(key), wantType)
}

// ensureProfileOn creates / corrects the CDC profile on a session the caller
// already holds (the sign-in check runs it on the applicant's leased window; a
// second GetOrOpen there would wait on its own lease). state is home as just read.
func ensureProfileOn(ctx context.Context, sess cgp.IdentitySession, state cgp.ResumeState, cnic, wantType string) error {
	var (
		homeHTML string
		err      error
	)
	created := state.NeedsAccountType()
	if !created && policy.CheckType(state.AccountType) != nil {
		return worker.Terminal("CDC shows an unknown account type " + state.AccountType + "; a person must check it")
	}
	// An existing profile of the other type is switched only while it is an
	// unsubmitted draft (owner, 2026-10-23); a submitted one keeps CDC's type.
	if !created && state.AccountType != "" && !strings.EqualFold(state.AccountType, wantType) && !canConvertNormalDraft(state) {
		return worker.Terminal("the " + policy.Label(state.AccountType) + " CDC profile is submitted, completed or ambiguous; its account type cannot be changed")
	}
	if created {
		// Always create as NORMAL — Sahulat create is unobserved (test_account_type_once).
		createAs := cgp.AccountNormal
		if !containsStr(state.AccountTypeChoices, cgp.AccountNormal) {
			if len(state.AccountTypeChoices) == 0 {
				return nil
			}
			createAs = state.AccountTypeChoices[0]
		}
		if _, err := (cgp.ProfileStartFlow{S: sess}).StartProfile(ctx, state.Instance, createAs); err != nil {
			return err
		}
		homeHTML, err = cgp.MapGet(ctx, sess, cgp.HomeURL(state.Instance))
		if err != nil {
			return err
		}
		state, err = cgp.ParseHome(homeHTML, state.Instance)
		if err != nil {
			return err
		}
	}
	if state.AccountType != "" && state.AccountType != wantType {
		_, err = (cgp.AccountTypeFlow{S: sess}).Submit(ctx, cnic, state.Instance,
			cgp.AccountTypeAnswers{AccountType: wantType}, "50", "")
		if err != nil {
			return err
		}
	}
	// Bootstrap is complete only when CDC confirms the type asked for (owner
	// 2026-10-22 for Sahulat; Normal too since 2026-11-12).
	vs, err := (cgp.IdentityFlow{S: sess}).ReadState(ctx, cgp.IdentityContext{CNIC: cnic, Instance: state.Instance, CurrentStep: cgp.StepBiometric})
	if err != nil {
		return err
	}
	if !strings.EqualFold(vs.AccountType, wantType) {
		return worker.Terminal("CDC did not confirm the " + policy.Label(wantType) + " account type; onboarding stopped")
	}
	return nil
}

func containsStr(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

type accountTypePayload struct {
	AccountType string `json:"account_type"`
	Password    string `json:"password,omitempty"`
	SubStep     string `json:"sub_step,omitempty"`
}

// AccountTypeLane is the Sahulat/Normal profile lane (pages 1/139, switch on 113).
func AccountTypeLane(d Deps) worker.Lane {
	return formLane("page-113-account-type", "pages 1/139 → 113 (account type)", "account_type", AccountType(d.Identity, d.Store))
}

// SwitchSubStep is the account_type job of an existing CDC account (Phase B3, #312):
// kyc-api queues it from the hosted page's type choice (api/canonical.go).
const SwitchSubStep = "switch"

// typePresser is a session that can render a page and press its Change Account Type
// button (liveBrowserSession, cdc_account_type_press.go). CDC draws no dialog link on
// an existing account's page (#312, read live 2026-11-06 and 2026-12-03): the button's
// own script opens page 113.
type typePresser interface {
	navigateForPress(ctx context.Context, rawURL string) (struct{}, error)
	accountTypeDialogByPress(ctx context.Context) (string, error)
}

// switchableOnCDC: CDC's home shows nothing submitted and no discrepancy (the owner's
// rule of 2026-10-23, and Stage 2's "guarded by !HasSubmittedApplication()"). A
// submitted application keeps CDC's type: corrections go by page 62, never page 113.
func switchableOnCDC(home cgp.ResumeState) error {
	if home.HasSubmittedApplication() || home.HasDiscrepancy() {
		return errors.New("account_type: CDC shows a submitted application; its account type cannot be changed")
	}
	for _, a := range home.Applications {
		if a.IsApproved() {
			return errors.New("account_type: CDC shows an approved application; its account type cannot be changed")
		}
	}
	return nil
}

// switchOnCDC changes an existing CDC account's type on page 113 (Phase B3, #312).
// The dialog is opened from page 52.1, by its link when CDC draws one, else by the
// button's press; then home must show the new type. What CDC does to the rest was read
// live on 9899 (2026-12-03, ERRATA L22, L33): to Normal it asks the CNIC check, its date
// lock, the liveness and the mobile again; to Sahulat it keeps them, drops the place of
// birth, income and industry, and closes the hub until 52.2, 54.4 and 55.2 are pressed
// on again (the submission runner walks them, steps/submission.go). The page 50 read
// queued after records CDC's new truth, so the gates follow CDC, not a guess.
func switchOnCDC(ctx context.Context, prov IdentitySessionProvider, st store.Store, job store.Job, app store.Application, p accountTypePayload, want string) error {
	if !app.CDCAccountExists() {
		return worker.Terminal("account_type: CDC has no account yet; the type is pyPSX's record until registration")
	}
	key := SessionKey(job.Tenant, app.CNIC)
	sess, instance, release, err := openWarm(ctx, prov, key, p.Password)
	if err != nil {
		if isBadCredentials(err) {
			return worker.Terminal("account_type: CGP login failed (bad credentials?)")
		}
		return err
	}
	defer release()
	home, err := readHome(ctx, sess, instance)
	if err != nil {
		return err
	}
	if err := switchableOnCDC(home); err != nil {
		return worker.Terminal(err.Error())
	}
	if !strings.EqualFold(home.AccountType, want) {
		cnic := LoginCNIC(key)
		dialog, err := accountTypeDialog(ctx, sess, cnic, home.Instance)
		if err != nil {
			return err
		}
		if _, err := (cgp.AccountTypeFlow{S: sess}).Submit(ctx, cnic, home.Instance, cgp.AccountTypeAnswers{AccountType: want}, "52", dialog); err != nil {
			return classify(err)
		}
		after, err := readHome(ctx, sess, home.Instance)
		if err != nil {
			return err
		}
		if !strings.EqualFold(after.AccountType, want) {
			return worker.Terminal("CDC did not confirm the " + policy.Label(want) + " account type; nothing else was changed")
		}
	}
	if err := st.SetAccountType(ctx, job.Tenant, job.ApplicationID, want); err != nil {
		return err
	}
	noteTruth(ctx, st, job.Tenant, job.ApplicationID, store.StateEvent{Type: "account_type_switched", Page: "113", Request: "Save",
		Payload: eventPayload(map[string]any{"to": want})}, func(t *kycstate.CDCTruth) {
		t.ApplyTypeSwitch(want, time.Now())
	})
	// CDC's page 50 is read again: the gates a switch to Normal reopened show as due.
	_, _ = st.EnqueueJob(ctx, store.Job{Tenant: job.Tenant, ApplicationID: job.ApplicationID, Step: "identity", Payload: []byte(`{"sub_step":"read_state_full"}`)})
	// And CDC's form pages: the form draws its lists from CDC's last read, which holds
	// the old type's (the income: Normal J01-J06, Sahulat J07-J10, L19), so a saved
	// income valid only for the old type would pass as answered (rehearsal journey 13).
	_, _ = st.EnqueueJob(ctx, store.Job{Tenant: job.Tenant, ApplicationID: job.ApplicationID, Step: "schema", Payload: []byte(`{"sub_step":"form_pages","offline_after":true}`)})
	setJobResult(ctx, st, job.ID, stageResult("account_type", "account type changed to "+want+" on CDC. "+afterAccountType(want), nextIssueDate, false))
	return nil
}

// accountTypeDialog is page 113's address from page 52.1: the link when CDC draws one,
// else what the button's press opens.
func accountTypeDialog(ctx context.Context, sess cgp.IdentitySession, cnic, instance string) (string, error) {
	page := cgp.AdvanceURL("", cgp.PersonalPage, "p52", cnic, instance, "1")
	body, err := cgp.MapGet(ctx, sess, page)
	if err != nil {
		return "", err
	}
	if d := cgp.AccountTypeDialogURL(body); d != "" {
		return d, nil
	}
	pr, ok := sess.(typePresser)
	if !ok {
		return "", worker.Terminal("account_type: this session cannot press CDC's Account Type button")
	}
	if _, err := pr.navigateForPress(ctx, page); err != nil {
		return "", err
	}
	d, err := pr.accountTypeDialogByPress(ctx)
	if err != nil {
		return "", err
	}
	if d == "" {
		return "", worker.Terminal("account_type: CDC shows no Account Type button on page 52")
	}
	return d, nil
}

// Owner 2026-10-23: convert abandoned Normal drafts, never rewrite submitted
// history. Explicit draft evidence is required; an empty or unknown home is not proof.
func canConvertNormalDraft(s cgp.ResumeState) bool {
	if s.HasSubmittedApplication() || s.HasDiscrepancy() {
		return false
	}
	for _, a := range s.Applications {
		if a.IsApproved() || !strings.Contains(strings.ToLower(a.Status), "draft") {
			return false
		}
	}
	for _, p := range s.ProfileDrafts {
		if !p.IsDraft() {
			return false
		}
	}
	return s.HasDraftProfile() || len(s.Applications) > 0
}
