package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"testing"
)

// Fixtures without a worker explicitly complete background jobs without simulating CDC progress.
func finishFixtureWarm(t *testing.T, st store.Store, a store.Application) {
	t.Helper()
	jobs, e := st.ListJobs(context.Background(), a.Tenant, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, j := range jobs {
		var p map[string]any
		json.Unmarshal(j.Payload, &p)
		if p["sub_step"] == "warm" || p["sub_step"] == "prepare_identity" || p["background_registration"] != nil {
			if e = st.CompleteJob(context.Background(), j.ID); e != nil {
				t.Fatal(e)
			}
		}
	}
}
func registrationJobs(jobs []store.Job) []store.Job {
	out := []store.Job{}
	for _, j := range jobs {
		var p map[string]any
		json.Unmarshal(j.Payload, &p)
		if p["sub_step"] != "warm" && p["sub_step"] != "prepare_identity" && p["background_registration"] == nil {
			out = append(out, j)
		}
	}
	return out
}

// Owner, 2026-11-13: the email and mobile on the CDC KYC application are typed by
// the applicant at the CDC step. Nothing is registered on CDC during the pyPSX
// email (the background start of 2026-10-27 used the first step's contact, which
// a partner's app fills), and a refused contact queues nothing. (Through the secure
// fields' register until Step 2b, 2026-12-08; the hosted page's register is the same
// command.)
func TestNoCDCRegistrationBeforeTheApplicantsKYCContact(t *testing.T) {
	f := newUIFixture(t)
	f.verify("new")
	jobs, _ := f.s.st.ListJobs(context.Background(), "t1", f.app.ID)
	if len(jobs) != 0 {
		t.Fatal("CDC registration queued during the pyPSX email", len(jobs))
	}
	f.hosted("register", map[string]any{})
	f.hosted("register", map[string]any{"email": "own@example.test", "mobile": "12345"})
	if jobs, _ = f.s.st.ListJobs(context.Background(), "t1", f.app.ID); len(jobs) != 0 {
		t.Fatal("a refused contact queued work", len(jobs))
	}
}

// Registration starts both CDC stages in one job with the applicant's own contact,
// normalised, never the first step's. (TestSealedRegistrationStartsBothCDCStages until
// Step 2b.)
func TestRegistrationStartsBothCDCStages(t *testing.T) {
	f := newUIFixture(t)
	f.verify("new")
	if rec := f.hosted("register", map[string]any{"email": "Own@Example.test", "mobile": "+92 300 1112223"}); rec.Code >= 400 {
		t.Fatal("register", rec.Code, rec.Body.String())
	}
	jobs, _ := f.s.st.ListJobs(context.Background(), "t1", f.app.ID)
	jobs = registrationJobs(jobs)
	if len(jobs) != 1 {
		t.Fatal("missing registration job")
	}
	var p map[string]any
	json.Unmarshal(jobs[0].Payload, &p)
	if p["sub_step"] != "start" || p["password"] != nil {
		t.Fatal("registration did not securely bundle both stages")
	}
	// The applicant's own contact, normalised; never the first step's
	// synthetic@example.test / 03000000000.
	if p["email"] != "own@example.test" || p["mobile"] != "03001112223" {
		t.Fatal("registration did not use the applicant's KYC contact", p["email"], p["mobile"])
	}
}

func TestExistingPathDoesNotWarmSignup(t *testing.T) {
	f := newUIFixture(t)
	f.verify("existing")
	jobs, _ := f.s.st.ListJobs(context.Background(), "t1", f.app.ID)
	if len(jobs) != 0 {
		t.Fatal("existing path opened registration")
	}
}

type failedVerificationMail struct{}

func (failedVerificationMail) Send(context.Context, string, string) error {
	return errors.New("synthetic delivery failure")
}

// One request carries the contact and the path and sends the code; the session holds
// exactly that, unverified. Asked again at once, the page is told to wait (429), and the
// code already sent still works: a cooldown is never a failure. (Through the secure
// fields' email-code/start until Step 2b; the hosted page's email is the same step.)
func TestVerificationStartsWithOneRequest(t *testing.T) {
	f := newUIFixture(t)
	body := map[string]any{"cnic": f.app.CNIC, "email": "synthetic@example.test", "mobile": "03000000000", "path": "new"}
	if rec := f.hosted("email", body); rec.Code != 200 || f.mail.code == "" {
		t.Fatal("single request did not send the code", rec.Code, rec.Body.String())
	}
	v, err := f.s.managed.Get(context.Background(), f.cookie.Value)
	if err != nil || v.Verified || !v.DeliveryAccepted || v.Path != "new" || v.Email != "synthetic@example.test" {
		t.Fatal("contact/path/challenge scope incomplete")
	}
	if rec := f.hosted("email", body); rec.Code != 200 && rec.Code != 429 {
		t.Fatal("a send asked again at once:", rec.Code, rec.Body.String())
	}
	if rec := f.hosted("verify", map[string]any{"code": f.mail.code, "consent": true}); rec.Code != 200 {
		t.Fatal("valid code incorrectly treated as failed", rec.Code, rec.Body.String())
	}
}

// A send the provider refused is never reported as sent, the first time or on a resend.
func TestFailedFirstEmailAndLimitedResendAreNeverSuccess(t *testing.T) {
	f := newUIFixture(t)
	f.s.managed.Mail = failedVerificationMail{}
	body := map[string]any{"cnic": f.app.CNIC, "email": "synthetic@example.test", "mobile": "03000000000", "path": "new"}
	if rec := f.hosted("email", body); rec.Code == 200 {
		t.Fatal("failed send represented as sent", rec.Body.String())
	}
	if rec := f.hosted("email", body); rec.Code == 200 {
		t.Fatal("a resend after a failed send claimed success", rec.Body.String())
	}
}
