package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Partner report H35 (2026-11-19): once CDC registration made the applicant's own
// email and mobile the contact of record, the application read still gave the
// first screen's pair, a partner filled its form from it, and the email check
// refused it. Now (owner, 2026-11-19): the read gives neither pair, only
// contact_of_record: true, so the partner asks for "the email and mobile from your
// application"; a wrong try answers with the record masked; the right one works.
// (Through the secure fields until Step 2b, 2026-12-08; coming back is a new hosted link.)
func TestContactOfRecordIsAskedForNotGiven(t *testing.T) {
	f := newUIFixture(t)
	ctx := context.Background()
	const first, firstMobile = "first.screen@example.test", "03000007700"
	const kyc, kycMobile = "kyc.person@example.test", "03061234537"
	// start: the first screen on a new link to the hosted page (the person comes back).
	start := func(email, mobile string) (int, map[string]any) {
		t.Helper()
		token, e := f.s.managed.Handoff(ctx, f.application0())
		if e != nil {
			t.Fatal(e)
		}
		f.cookie = nil
		rec := f.hosted("exchange", map[string]any{"token": token})
		if rec.Code != 200 {
			t.Fatal("exchange", rec.Code, rec.Body.String())
		}
		f.cookie = rec.Result().Cookies()[0]
		rec = f.hosted("email", map[string]any{"cnic": f.app.CNIC, "email": email, "mobile": mobile, "path": "existing"})
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	read := func(route string) (map[string]any, string) {
		t.Helper()
		out := f.application()
		if route == "journey" {
			out = f.journey()
		}
		raw, _ := json.Marshal(out)
		return out, string(raw)
	}

	// The first screen: its pair is the application's contact until CDC confirms another.
	if code, out := start(first, firstMobile); code != 200 {
		t.Fatalf("first email step: %d %v", code, out)
	}
	if rec := f.hosted("verify", map[string]any{"code": f.mail.code, "consent": true}); rec.Code != 200 {
		t.Fatalf("verify: %d %s", rec.Code, rec.Body.String())
	}
	// (The secure fields' own contact step echoed the first screen's pair here until Step
	// 2b; the hosted page keeps it in the person's session, so the read never had it.)
	if app, raw := read(""); app["contact_of_record"] != false || strings.Contains(raw, "kyc.person") {
		t.Fatalf("before registration: %s", raw)
	}

	// CDC registration confirms the applicant's own pair (steps.recordKYCContact).
	if _, e := f.s.managed.RecordKYCContact(ctx, f.app.CNIC, kyc, kycMobile); e != nil {
		t.Fatal(e)
	}
	for _, route := range []string{"", "journey"} {
		out, raw := read(route)
		if out["contact_of_record"] != true {
			t.Fatalf("%q: contact_of_record not said: %s", route, raw)
		}
		// Neither pair, not even masked, before a wrong try (owner, 2026-11-19).
		for _, leak := range []string{first, "kyc.person", "@example.test", "0306", "537", "7700"} {
			if strings.Contains(raw, leak) {
				t.Fatalf("%q gives %q before any try: %s", route, leak, raw)
			}
		}
	}

	// Coming back with the first screen's pair: refused, with the masked hint.
	code, out := start(first, firstMobile)
	detail, _ := out["detail"].(string)
	if code != 422 || out["code"] != "PYPSX-2428" || !strings.Contains(detail, "you gave on your CDC account application: k•••@example.test, 0306•••537.") || !strings.Contains(detail, "use these for everything") {
		t.Fatalf("wrong pair: %d %v", code, out)
	}
	if strings.Contains(detail, "kyc.person") || strings.Contains(detail, kycMobile) {
		t.Fatal("the hint shows the contact unmasked:", detail)
	}

	// With the pair from the application: the code goes to that email.
	f.s.managed.Now = func() time.Time { return time.Now().Add(2 * time.Minute) } // past the one-minute send guard
	if code, out := start(kyc, kycMobile); code != 200 || f.mail.to != kyc {
		t.Fatalf("right pair: %d %v (sent to %q)", code, out, f.mail.to)
	}
}
