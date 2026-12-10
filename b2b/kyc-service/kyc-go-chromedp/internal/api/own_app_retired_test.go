package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("not JSON (%d): %q", rec.Code, rec.Body.String())
	}
	return out
}

// retiredAuth: "own-app" is a key made for the partner's own app before Step 2b.
type retiredAuth struct{}

func (retiredAuth) Authenticate(key, secret string) (Principal, error) {
	if key == "own-app" {
		return Principal{Tenant: "t1", PartnerUI: true, Scopes: []string{"kyc:read", "kyc:write"}, BrokerCode: "00208", TradingKeyID: "synthetic-key"}, nil
	}
	return stubAuth{}.Authenticate(key, secret)
}

// sealedApplication: an application started in the secure fields (partnerFlow marked it
// so, uiMeta.Enabled and onboarding mode sealed), on a server with hosted onboarding.
func sealedApplication(t *testing.T) (*uiFixture, store.Application) {
	t.Helper()
	f := newUIFixture(t)
	f.s.auth = retiredAuth{}
	f.h = f.s.Router()
	ctx := context.Background()
	rec := do(t, f.h, "POST", "/v1/kyc/applications", `{"cnic":"4210177777771"}`, "good", "s3cret")
	if rec.Code != 201 {
		t.Fatal("create", rec.Code, rec.Body.String())
	}
	var a store.Application
	json.Unmarshal(rec.Body.Bytes(), &a)
	a.Tenant = "t1" // not in the create answer
	if _, e := f.s.uiMetadata(ctx, a.Tenant, a.ID, func(m *uiMeta) error { m.Enabled = true; return nil }); e != nil {
		t.Fatal(e)
	}
	f.s.setOnboardingMode(ctx, a.Tenant, a.ID, store.ModeSealed)
	a, _ = f.s.st.GetApplication(ctx, a.Tenant, a.ID)
	return f, a
}

// Step 2b (2026-12-08): the secure fields are gone. A key made for the partner's own app
// reads its applications masked, as before, and hands them to the hosted page; anything
// else is 403 own_app_retired. A sealed application stays masked for every key.
func TestOwnAppKeysAreRetired(t *testing.T) {
	f, a := sealedApplication(t)
	ctx := context.Background()
	job, _ := f.s.st.EnqueueJob(ctx, store.Job{Tenant: a.Tenant, ApplicationID: a.ID, Step: "identity", Payload: []byte(`{"sub_step":"read_state"}`)})
	_ = f.s.st.FailJob(ctx, job.ID, "identity: CDC said the session ended", true, 0)
	for _, key := range []string{"own-app", "good"} {
		rec := do(t, f.h, "GET", "/v1/kyc/applications/"+a.ID, "", key, "s3cret")
		b := decodeBody(t, rec)
		if rec.Code != 200 || b["cnic"] != nil || b["id"] != a.ID || b["partner_ui"] != true {
			t.Fatalf("%s: application read not masked: %d %v", key, rec.Code, b)
		}
		if rec = do(t, f.h, "GET", "/v1/kyc/applications/"+a.ID+"/journey", "", key, "s3cret"); rec.Code != 200 || decodeBody(t, rec)["next"] == nil {
			t.Fatalf("%s: journey: %d %s", key, rec.Code, rec.Body.String())
		}
		rec = do(t, f.h, "GET", "/v1/kyc/applications/"+a.ID+"/jobs", "", key, "s3cret")
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "session ended") || !strings.Contains(rec.Body.String(), `"state":"`) {
			t.Fatalf("%s: jobs are not fixed words: %d %s", key, rec.Code, rec.Body.String())
		}
		if rec = do(t, f.h, "GET", "/v1/kyc/applications/"+a.ID+"/errors", "", key, "s3cret"); rec.Code != 200 {
			t.Fatalf("%s: error log: %d", key, rec.Code)
		}
	}
	if rec := do(t, f.h, "GET", "/v1/kyc/legal-documents", "", "own-app", "s3cret"); rec.Code != 200 {
		t.Fatalf("the public lists on an own-app key: %d", rec.Code)
	}
	// Anything the secure fields did is refused, with what to do instead.
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/v1/kyc/applications", `{"cnic":"4210177777772"}`},
		{"POST", "/v1/kyc/elements-session", `{"origin":"https://partner.test"}`},
		{"POST", "/v1/kyc/applications/" + a.ID + "/register", `{}`},
		{"POST", "/v1/kyc/applications/" + a.ID + "/email-code", `{}`},
		{"GET", "/v1/kyc/applications/" + a.ID + "/form", ``},
	} {
		rec := do(t, f.h, c.method, c.path, c.body, "own-app", "s3cret")
		if b := decodeBody(t, rec); rec.Code != 403 || b["code"] != "PYPSX-2430" || b["state"] != "own_app_retired" || !strings.Contains(b["detail"].(string), "handoff") {
			t.Fatalf("%s %s: %d %v", c.method, c.path, rec.Code, b)
		}
	}
	// The way on: the hosted page, at any stage; "stage" from the old code is read and not used.
	rec := do(t, f.h, "POST", "/v1/kyc/applications/"+a.ID+"/handoff", `{"stage":"review"}`, "own-app", "s3cret")
	if b := decodeBody(t, rec); rec.Code != 201 || !strings.HasPrefix(b["url"].(string), f.s.hostedOrigin+"/kyc/hosted/#") {
		t.Fatalf("handoff: %d %v", rec.Code, b)
	}
}

// An own-app key never reads an application the hosted page holds (owner D7, 2026-11-29).
func TestOwnAppKeyDoesNotReadAHostedApplication(t *testing.T) {
	f, _ := sealedApplication(t)
	f.verify("new") // f.app is on the hosted page
	f.s.setOnboardingMode(context.Background(), f.app.Tenant, f.app.ID, store.ModeHosted)
	rec := do(t, f.h, "GET", "/v1/kyc/applications/"+f.app.ID, "", "own-app", "s3cret")
	if b := decodeBody(t, rec); rec.Code != 409 || b["state"] != "hosted_application" {
		t.Fatalf("own-app read of a hosted application: %d %v", rec.Code, b)
	}
}

// D6 (owner, 2026-11-29): another type after CDC work began is 409 account_type_locked,
// not 200 with the old type. (In partner_boundary_test.go until Step 2b.)
func TestRepeatCreateWithAnotherTypeAfterCDCWorkIsRefused(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000007-1","account_type":"ASN"}`, "good", "s3cret")
	if rec.Code != 201 {
		t.Fatalf("create %d %s", rec.Code, rec.Body.String())
	}
	var a store.Application
	json.Unmarshal(rec.Body.Bytes(), &a)
	if rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000007-1","account_type":"NOR"}`, "good", "s3cret"); rec.Code != 200 {
		t.Fatalf("before CDC the type still changes: %d", rec.Code)
	}
	if err := st.UpdateProgress(context.Background(), "t1", a.ID, "signup:awaiting_otp"); err != nil {
		t.Fatal(err)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000007-1","account_type":"ASN"}`, "good", "s3cret")
	if b := decodeBody(t, rec); rec.Code != 409 || b["code"] != "PYPSX-2425" || b["state"] != "account_type_locked" {
		t.Fatalf("after CDC work: %d %v", rec.Code, b)
	}
	if rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000007-1","account_type":"NOR"}`, "good", "s3cret"); rec.Code != 200 {
		t.Fatalf("the same type again is still 200: %d", rec.Code)
	}
}

// D8 (owner, 2026-11-29): a hosted handoff takes a registered return_url and refuses any
// other. (In partner_boundary_test.go until Step 2b.)
func TestHostedHandoffReturnURL(t *testing.T) {
	f := newUIFixture(t)
	t.Setenv("KYC_PARTNER_RETURN_URLS", `{"t1":["https://partner.test/kyc/done"]}`)
	rec := do(t, f.h, "POST", "/v1/kyc/applications", `{"cnic":"4210166666661"}`, "good", "s3cret")
	id := decodeBody(t, rec)["id"].(string)
	rec = do(t, f.h, "POST", "/v1/kyc/applications/"+id+"/handoff", `{"return_url":"https://evil.test/"}`, "good", "s3cret")
	if b := decodeBody(t, rec); rec.Code != 422 || b["state"] != "return_url_not_registered" {
		t.Fatalf("unregistered: %d %v", rec.Code, b)
	}
	rec = do(t, f.h, "POST", "/v1/kyc/applications/"+id+"/handoff", `{"return_url":"https://partner.test/kyc/done"}`, "good", "s3cret")
	b := decodeBody(t, rec)
	if rec.Code != 201 || !strings.HasPrefix(b["url"].(string), f.s.hostedOrigin+"/kyc/hosted/#") {
		t.Fatalf("registered: %d %v", rec.Code, b)
	}
	token := strings.TrimPrefix(b["url"].(string), f.s.hostedOrigin+"/kyc/hosted/#")
	v, err := f.s.managed.Exchange(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	if sess, _ := f.s.managed.Get(context.Background(), v); sess.ReturnURL != "https://partner.test/kyc/done" || sess.Stage == "review" {
		t.Fatalf("session return %q stage %q", sess.ReturnURL, sess.Stage)
	}
	if rec = do(t, f.h, "POST", "/v1/kyc/applications/"+id+"/handoff", "", "good", "s3cret"); rec.Code != 201 {
		t.Fatalf("no body is still a handoff: %d", rec.Code)
	}
}

type updateCounter struct {
	store.Store
	updates int
}

func (u *updateCounter) ManagedUpdate(ctx context.Context, key string, fn func(*json.RawMessage) error) error {
	if strings.HasPrefix(key, "partner-ui:") {
		u.updates++
	}
	return u.Store.(store.ManagedRepository).ManagedUpdate(ctx, key, fn)
}

func (u *updateCounter) ManagedGet(ctx context.Context, key string) (json.RawMessage, error) {
	return u.Store.(store.ManagedReader).ManagedGet(ctx, key)
}

// P2-3 (2026-11-29): reading applications writes no partner-ui row (isSealed reads
// through managedRead). (TestSealedCheckWritesNothing until Step 2b.)
func TestApplicationReadsWriteNothing(t *testing.T) {
	f := newUIFixture(t)
	counter := &updateCounter{Store: f.s.st}
	f.s.st = counter
	f.h = f.s.Router()
	for i := 0; i < 3; i++ {
		do(t, f.h, "GET", "/v1/kyc/applications/no-such-application", "", "good", "s3cret")
		do(t, f.h, "GET", "/v1/kyc/applications/"+f.app.ID+"/journey", "", "good", "s3cret")
		do(t, f.h, "GET", "/v1/kyc/applications/"+f.app.ID, "", "good", "s3cret")
	}
	if counter.updates != 0 {
		t.Fatalf("%d managed-state writes for reads", counter.updates)
	}
}

// Corrections (owner, 2026-12-09, #531; before, always refused with corrections_protected,
// E5): with nothing CDC asks to correct, correct is refused up front with
// no_corrections_requested, and Evaluate's action says the same word, so no page draws a
// live button. While CDC asks for corrections the action is enabled
// (TestEvaluate "TBR" case, journey 7).
func TestCorrectIsRefusedWithNothingToCorrect(t *testing.T) {
	f := newUIFixture(t)
	f.verify("existing")
	rec := f.hosted("correct", map[string]any{})
	if b := decodeBody(t, rec); rec.Code != 409 || b["code"] != "PYPSX-2425" || b["state"] != "no_corrections_requested" {
		t.Fatalf("correct: %d %v", rec.Code, b)
	}
	for _, a := range f.s.evaluateNow(context.Background(), f.application0()).Actions {
		if a.Key == "submit_corrections" && (a.Enabled || a.Reason != "no_corrections_requested") {
			t.Fatalf("submit_corrections action: %+v", a)
		}
	}
}

// D3 (owner, 2026-11-29): an unknown route is a JSON 404 (PYPSX-2205), before any session
// check; /v1/kyc/elements-session, the secure fields' (removed in Step 2b), is one now.
func TestRoutesAnswerWhatTheyAre(t *testing.T) {
	f := newUIFixture(t)
	for _, path := range []string{"/v1/kyc/applications/" + f.app.ID + "/element-session", "/v1/kyc/applications/" + f.app.ID + "/foo-bar-baz", "/v1/kyc/foo-bar-baz"} {
		rec := do(t, f.h, "GET", path, "", "good", "s3cret")
		if b := decodeBody(t, rec); rec.Code != 404 || b["code"] != "PYPSX-2205" {
			t.Fatalf("%s: %d %v", path, rec.Code, b)
		}
	}
	rec := do(t, f.h, "POST", "/v1/kyc/elements-session", `{"origin":"https://partner.test"}`, "good", "s3cret")
	if b := decodeBody(t, rec); rec.Code != 404 || b["code"] != "PYPSX-2205" || b["state"] != "unknown_route" {
		t.Fatalf("elements-session: %d %v", rec.Code, b)
	}
	if rec = do(t, f.h, "GET", "/v1/kyc/seal-key", "", "", ""); rec.Code != 404 {
		t.Fatalf("seal-key is gone: %d", rec.Code)
	}
	if rec = do(t, f.h, "GET", "/v1/kyc-elements/1.0.0/kyc-elements.js", "", "", ""); rec.Code != 404 {
		t.Fatalf("the secure fields' scripts are gone: %d", rec.Code)
	}
}

// Owner, 2026-10-27: pyPSX's hosted page may continue an application started in the secure
// fields, at any stage, with the hosted key. (sealed_handoff_test.go until Step 2b, which
// removed the sealing key it set up; the rule is own_app_retired.go's now.)
func TestHostedKeyContinuesSealedApplication(t *testing.T) {
	f, a := sealedApplication(t)
	hand := do(t, f.h, "POST", "/v1/kyc/applications/"+a.ID+"/handoff", `{}`, "good", "s3cret")
	if hand.Code != 201 || !strings.Contains(hand.Body.String(), "https://kyc.example.test/kyc/hosted/#") {
		t.Fatalf("sealed continue: %d %s", hand.Code, hand.Body.String())
	}
}
