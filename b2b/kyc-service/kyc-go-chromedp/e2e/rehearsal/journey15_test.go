//go:build rehearsal

package rehearsal

import (
	"os"
	"testing"
	"time"
)

// ---- 15. Option (a): the CNIC typed once (owner, 2026-12-05) -----------------------
//
// The partner's "Open account" sends no CNIC; the person types it once, on the hosted page,
// through nginx, kyc-api and Postgres as production has them (no browser: the page's own
// presses, as journey 9). Then the edge case the owner named first: the CNIC typed is one the
// partner already has an application for, so the id it holds becomes that application's
// alias. Fast: no CDC step runs.

func TestJourney15CNICTypedOnce(t *testing.T) {
	if os.Getenv("REHEARSAL_BROWSER") == "1" {
		t.Skip("runs in the journeys service")
	}
	t.Setenv("REHEARSAL_NGINX", env("REHEARSAL_NGINX_HOSTED", "nginx:443")) // kyc-api, hosted onboarding on
	s := newStack(t)
	start := time.Now()

	// A new person.
	a := newApplicant(171, "ASN")
	user := "j15-" + env("REHEARSAL_RUN", "000") + "-171"
	r := s.call(t, "POST", "/v1/kyc/applications", map[string]string{"external_user_id": user})
	m := r.json(t)
	id := str(m, "id")
	if r.Code != 201 || id == "" || str(m, "status") != "AWAITING_CNIC" || str(m, "cnic") != "" {
		t.Fatalf("open account without a CNIC: %d %s", r.Code, r.Body)
	}
	if again := s.call(t, "POST", "/v1/kyc/applications", map[string]string{"external_user_id": user}); again.Code != 200 || str(again.json(t), "id") != id {
		t.Fatalf("the same user id again: %d %s", again.Code, again.Body)
	}
	if r := s.call(t, "POST", "/v1/kyc/applications/"+id+"/steps/identity", map[string]any{}); r.Code != 409 || str(r.json(t), "code") != "PYPSX-2433" {
		t.Fatalf("a step before the CNIC: %d %s", r.Code, r.Body)
	}
	var rows int
	if err := s.db.QueryRow(`SELECT count(*) FROM kyc_applications WHERE id=$1`, id).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("an application row before the CNIC: %d %v", rows, err)
	}
	token := s.handoffToken(t, id)
	h := s.hostedBrowser(t)
	ex := h.post(t, "exchange", map[string]string{"token": token})
	if ex.Code != 200 || ex.json(t)["cnic_bound"] != false {
		t.Fatalf("exchange: %d %s", ex.Code, ex.Body)
	}
	// Typed once, with the email and mobile; then pyPSX's code.
	sent := h.post(t, "email", map[string]string{"cnic": a.CNIC, "path": "new", "account_type": "ASN", "email": a.Email, "mobile": a.Mobile})
	if sent.Code != 200 || str(sent.json(t), "application_id") != id {
		t.Fatalf("the CNIC typed once: %d %s", sent.Code, sent.Body)
	}
	if v := h.post(t, "verify", map[string]any{"code": s.mailCode(t, a.Email), "consent": true, "terms_version": "pypsx-cdc-terms-2026-10-29"}); v.Code != 200 {
		t.Fatalf("verify: %d %s", v.Code, v.Body)
	}
	if got := s.storeApp(t, id); got.CNIC != a.CNIC || got.OnboardingMode != "hosted" {
		t.Fatalf("the application after the CNIC: cnic ..%s mode %q", got.CNIC[len(got.CNIC)-2:], got.OnboardingMode)
	}
	if app := s.app(t, id); str(app, "cnic") != a.CNIC || str(app, "status") == "AWAITING_CNIC" {
		t.Fatalf("GET after the CNIC: %v", app["status"])
	}
	t.Logf("15a: application %s… made by the CNIC typed on the page", id[:8])

	// The CNIC of an application this partner already has.
	b := newApplicant(172, "ASN")
	earlier := s.createApp(t, b.CNIC, "ASN")
	r = s.call(t, "POST", "/v1/kyc/applications", map[string]any{})
	shell := str(r.json(t), "id")
	if r.Code != 201 || shell == "" {
		t.Fatalf("open account again: %d %s", r.Code, r.Body)
	}
	h2 := s.hostedBrowser(t)
	if ex := h2.post(t, "exchange", map[string]string{"token": s.handoffToken(t, shell)}); ex.Code != 200 {
		t.Fatalf("exchange: %d %s", ex.Code, ex.Body)
	}
	sent = h2.post(t, "email", map[string]string{"cnic": b.CNIC, "path": "new", "account_type": "ASN", "email": b.Email, "mobile": b.Mobile})
	if sent.Code != 200 || str(sent.json(t), "application_id") != earlier {
		t.Fatalf("the earlier person's CNIC: %d %s", sent.Code, sent.Body)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM kyc_applications WHERE id=$1 OR cnic=$2`, shell, b.CNIC).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("applications for the earlier person: %d %v", rows, err)
	}
	got := s.app(t, shell)
	if str(got, "id") != earlier || str(got, "resolved_application_id") != earlier {
		t.Fatalf("polling the id the partner made: %v %v", got["id"], got["resolved_application_id"])
	}
	if j := s.call(t, "GET", "/v1/kyc/applications/"+shell+"/journey", nil); j.Code != 200 || str(j.json(t), "resolved_application_id") != earlier {
		t.Fatalf("the journey by the old id: %d %.300s", j.Code, j.Body)
	}
	if u, _ := s.parity(t, earlier, "j15 resolved"); u != 0 {
		t.Fatalf("parity on the earlier application: %d unexplained", u)
	}
	t.Logf("15b: %s… is %s… (resolved_application_id)", shell[:8], earlier[:8])
	t.Logf("JOURNEY 15 PASS (%s)", fmtDur(time.Since(start)))
}

// handoffToken makes a handoff link for id and returns its one-time token.
func (s *stack) handoffToken(t *testing.T, id string) string {
	t.Helper()
	r := s.call(t, "POST", "/v1/kyc/applications/"+id+"/handoff", map[string]any{})
	if r.Code != 201 {
		t.Fatalf("handoff: %d %s", r.Code, r.Body)
	}
	link := str(r.json(t), "url")
	for i := len(link) - 1; i >= 0; i-- {
		if link[i] == '#' {
			return link[i+1:]
		}
	}
	t.Fatalf("no token in the handoff link")
	return ""
}
