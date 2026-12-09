package api

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// H32: before the email code the journey says email_code, not register, and
// says whether the email is proved. H26: after the code, the chosen path decides
// between register and sign-in.
func TestPartnerJourneyFollowsEmailProofAndPath(t *testing.T) {
	f := newUIFixture(t)
	if j := f.journey(); j["next"] != "email_code" || j["email_verified"] != false {
		t.Fatalf("before the code: %v %v", j["next"], j["email_verified"])
	}
	f.verify("existing")
	if j := f.journey(); j["next"] != "sign_in" || j["email_verified"] != true {
		t.Fatalf("existing path after the code: %v %v", j["next"], j["email_verified"])
	}

	g := newUIFixture(t)
	g.verify("new")
	if j := g.journey(); j["next"] != "register" || j["email_verified"] != true {
		t.Fatalf("new path after the code: %v %v", j["next"], j["email_verified"])
	}
}

// H31: CDC's "User Already Exist" to a registration. The job read says
// already_registered and the journey says sign_in (it said email_code).
func TestPartnerJourneyAfterCDCAlreadyHasTheAccount(t *testing.T) {
	f := newUIFixture(t)
	f.verify("new")
	ctx := context.Background()
	j, _ := f.s.st.EnqueueJob(ctx, store.Job{Tenant: f.app.Tenant, ApplicationID: f.app.ID, Step: "signup"})
	_ = f.s.st.SetJobResult(ctx, j.ID, `{"next":"existing_account","detail":"CDC already has an account."}`)
	_ = f.s.st.FailJob(ctx, j.ID, "signup: this CNIC is already registered on CDC.", true, 0)
	if e := f.s.managed.Existing(ctx, f.app.Tenant, f.app.ID); e != nil {
		t.Fatal(e)
	}
	if got := f.journey()["next"]; got != "sign_in" {
		t.Fatalf("journey after User Already Exist: %v", got)
	}
	// The job read's fixed word (failedJobState, as the jobs read gives it).
	if job, _ := f.s.st.GetJob(ctx, f.app.Tenant, f.app.ID, j.ID); failedJobState(job.Result) != "already_registered" {
		t.Fatalf("job state: %q from %s", failedJobState(job.Result), job.Result)
	}
	// The person's path moved: register is refused with its own state.
	if in := f.s.managed.SignIn(ctx, f.app.Tenant, f.app.ID); in.Path != "existing" || !in.Verified {
		t.Fatalf("sign-in after Existing: %+v", in)
	}
}

// H25: a refused CNIC issue date is issue_date_rejected, a CDC account that
// exists is already_registered, anything else stays invalid.
func TestFailedJobStateFromTheJobsOwnFlags(t *testing.T) {
	for result, want := range map[string]string{
		`{"ok":false,"next":"issue_date","issue_date_required":true,"issue_date_rejected":true,"cdc_message":"incorrect issue date"}`:                                     "issue_date_rejected",
		`{"ok":false,"next":"issue_date","issue_date_required":true,"issue_date_rejected":false,"cnic_not_verified":true,"cdc_message":"citizen number is not verified"}`: "cnic_not_verified",
		`{"next":"existing_account"}`: "already_registered",
		`{"ok":false,"sub_step":"iban_verify","bank_not_found":true}`: "bank_not_found", // H38
		`{"ok":false,"next":"issue_date","issue_date_required":true,"issue_date_rejected":false}`: "invalid",
		``: "invalid",
	} {
		if got := failedJobState(result); got != want {
			t.Errorf("%s: got %s, want %s", result, got, want)
		}
	}
}

// H28: a reset whose codes went out long ago is no longer the next step; a fresh
// one still is.
func TestStaleResetIsNotTheNextStep(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	s := New(st, stubAuth{})
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011"})
	reset := func(at time.Time) {
		st.SetClock(func() time.Time { return at })
		j, _ := st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "password_reset"})
		_ = st.SetJobResult(ctx, j.ID, `{"ok":true,"sub_step":"send_codes","next":"reset"}`)
		_ = st.CompleteJob(ctx, j.ID)
		st.SetClock(time.Now)
	}
	reset(time.Now().Add(-4 * 24 * time.Hour))
	if j, _ := s.journeyFor(ctx, a.Tenant, a); j["next"] == "reset" {
		t.Fatal("a reset from four days ago is still next")
	}
	reset(time.Now())
	if j, _ := s.journeyFor(ctx, a.Tenant, a); j["next"] != "reset" {
		t.Fatalf("a reset just started is not next: %v", j["next"])
	}
}

// H29: the sign-in found the account already opened with this broker; the
// partner's status says so, and the journey has nothing more to fill in.
func TestOpenedAccountShowsInTheStatusRead(t *testing.T) {
	f := newUIFixture(t)
	ctx := context.Background()
	if _, e := f.s.st.MergeAndStorePortalFacts(ctx, f.app.Tenant, f.app.ID, map[string]any{"cdc_profile": map[string]any{"opened_here": true, "account_type": "ASN"}}); e != nil {
		t.Fatal(e)
	}
	app := f.application()
	if app["status"] != "approved" || app["stage_key"] != "account_opened" {
		t.Fatalf("status read: %v %v", app["status"], app["stage_key"])
	}
	if got := f.journey()["next"]; got != "review" {
		t.Fatalf("journey: %v", got)
	}
	// The ledger is untouched, so the broker's account-opening queue does not
	// list an account the broker already opened.
	if a, _ := f.s.st.GetApplication(ctx, f.app.Tenant, f.app.ID); a.Status != "IN_PROGRESS" {
		t.Fatalf("ledger moved: %s", a.Status)
	}
}

// H35 (2026-11-20): a step refused before anything reaches CDC says why as a
// fixed word outside the sealed reply. The issue date pressed while another CDC
// step runs is "busy"; the saved sign-in that pyPSX cannot use is
// "password_needed". Both were a bare {complete: false}.
func TestStepRefusalsCarryTheirState(t *testing.T) {
	f := newUIFixture(t)
	f.verify("existing")
	state := func(action string, body any) string {
		t.Helper()
		return refusedState(t, f.hosted(action, body))
	}
	if got := state("reuse", map[string]any{}); got != "password_needed" {
		t.Fatalf("reuse without a saved sign-in: %q", got)
	}
	ctx := context.Background()
	if _, e := f.s.st.EnqueueJob(ctx, store.Job{Tenant: f.app.Tenant, ApplicationID: f.app.ID, Step: "identity"}); e != nil {
		t.Fatal(e)
	}
	if got := state("issue_date", map[string]any{"issue_date": "10/01/2020"}); got != "busy" {
		t.Fatalf("issue date while a CDC step runs: %q", got)
	}
}

// H36 (2026-11-20): a job's error reaches the partner and the person without
// pyPSX's internal prefix; CDC's or pyPSX's own words stay.
func TestPublicJobErrorDropsTheInternalPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"cgp validation 66/Register: OTP doesn't match. Please input correct Email OTP.":       "OTP doesn't match. Please input correct Email OTP.",
		"cgp validation 50/Proceed_Mobile_Verification: Local Mobile Number must be filled":    "Local Mobile Number must be filled",
		"identity/sms_send: missing mobile":                                                    "missing mobile",
		"signup: this CNIC is already registered on CDC.":                                      "this CNIC is already registered on CDC.",
		"CDC could not verify this CNIC (CDC: citizen number is not verified). Keep the date.": "CDC could not verify this CNIC (CDC: citizen number is not verified). Keep the date.",
		"": "",
	} {
		if got := publicJobError(in); got != want {
			t.Errorf("publicJobError(%q) = %q, want %q", in, got, want)
		}
	}
}
