package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-11-13: CDC's page 50 gets the email and mobile the applicant types
// for the KYC application, never the first pyPSX email step's; the verify steps
// carry exactly what CDC's codes were sent to (the worker makes them the contact
// of record once CDC accepts the codes). Before this, the SMS verify sent only
// the code and the worker refused it for a missing mobile.
func TestPage50UsesTheTypedKYCContact(t *testing.T) {
	_, st, a, call := hostedFixture(t)
	ctx := context.Background()
	last := func() map[string]any {
		t.Helper()
		jobs, _ := st.ListJobs(ctx, a.Tenant, a.ID)
		store.NewestJobs(jobs)
		if len(jobs) == 0 {
			t.Fatal("no job")
		}
		var p map[string]any
		json.Unmarshal(jobs[0].Payload, &p)
		if e := st.CompleteJob(ctx, jobs[0].ID); e != nil { // free the one-CDC-step-at-a-time fence
			t.Fatal(e)
		}
		return p
	}
	if w := call("verify_identity", `{"operation":"email_send"}`); w.Code != 422 {
		t.Fatal("email code sent without the applicant's email", w.Code)
	}
	if w := call("verify_identity", `{"operation":"email_send","email":" Own@Example.test "}`); w.Code >= 300 {
		t.Fatal("email_send", w.Code, w.Body.String())
	}
	if p := last(); p["email"] != "own@example.test" {
		t.Fatal("email_send did not use the typed email", p["email"])
	}
	if w := call("verify_identity", `{"operation":"email_verify","otp":"123456"}`); w.Code >= 300 {
		t.Fatal("email_verify", w.Code)
	}
	if p := last(); p["email"] != "own@example.test" || p["otp"] != "123456" {
		t.Fatal("email_verify does not carry the email the code went to", p)
	}
	if w := call("verify_identity", `{"operation":"sms_send","mobile":"12345","belongs_to":"Self"}`); w.Code != 422 {
		t.Fatal("not a mobile number", w.Code)
	}
	if w := call("verify_identity", `{"operation":"sms_send","mobile":"+92 300 1112223","belongs_to":"Self"}`); w.Code >= 300 {
		t.Fatal("sms_send", w.Code, w.Body.String())
	}
	if p := last(); p["mobile"] != "03001112223" {
		t.Fatal("sms_send did not use the typed mobile", p["mobile"])
	}
	if w := call("verify_identity", `{"operation":"sms_verify","otp":"654321"}`); w.Code >= 300 {
		t.Fatal("sms_verify", w.Code)
	}
	if p := last(); p["mobile"] != "03001112223" || p["belongs_to"] != "Self" || p["otp"] != "654321" {
		t.Fatal("sms_verify does not carry the number the code went to", p)
	}
}
