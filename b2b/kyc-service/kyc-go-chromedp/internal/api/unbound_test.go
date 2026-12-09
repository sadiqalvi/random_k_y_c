package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
)

// Option (a), the CNIC typed once (owner, 2026-12-05): a hosted key may leave cnic out; the
// person types it on the hosted page. These tests are the four edge cases the owner named.

// unboundAuth adds an own-app (sealed) key to stubAuth's keys.
type unboundAuth struct{}

func (unboundAuth) Authenticate(keyID, secret string) (Principal, error) {
	if keyID == "ui" && secret == "s3cret" {
		return Principal{PartnerUI: true, Tenant: "t1", Scopes: []string{"kyc:write", "kyc:read"}}, nil
	}
	return stubAuth{}.Authenticate(keyID, secret)
}

type unboundRig struct {
	h    http.Handler
	st   *store.Memory
	m    *custody.Manager
	mail *verificationMail
	now  time.Time
}

func newUnboundRig(t *testing.T) *unboundRig {
	t.Helper()
	_, st, v := newRetainingServer(t)
	mem := st.(*store.Memory)
	rig := &unboundRig{st: mem, mail: &verificationMail{}, now: time.Now().UTC()}
	mem.SetClock(func() time.Time { return rig.now })
	rig.m = &custody.Manager{Repo: mem, Key: []byte(strings.Repeat("k", 32)), Mail: rig.mail, Now: func() time.Time { return rig.now }}
	rig.h = New(st, unboundAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(rig.m, "https://kyc.example.test").Router()
	return rig
}

func (g *unboundRig) partner(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	rec := do(t, g.h, method, path, body, "good", "s3cret")
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// hosted posts one hosted-page action with the session cookie (none for exchange).
func (g *unboundRig) hosted(action, body, session string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
	r.Header.Set("Origin", "https://kyc.example.test")
	r.Header.Set("Content-Type", "application/json")
	if session != "" {
		r.AddCookie(&http.Cookie{Name: "kyc_user", Value: session})
	}
	w := httptest.NewRecorder()
	g.h.ServeHTTP(w, r)
	return w
}

// open makes a handoff for id and exchanges it, as the page does; the session cookie.
func (g *unboundRig) open(t *testing.T, id string) (string, map[string]any) {
	t.Helper()
	code, h := g.partner(t, "POST", "/v1/kyc/applications/"+id+"/handoff", `{}`)
	if code != 201 {
		t.Fatalf("handoff %s: %d %v", id, code, h)
	}
	link, _ := h["url"].(string)
	_, token, _ := strings.Cut(link, "#")
	rec := g.hosted("exchange", `{"token":"`+token+`"}`, "")
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	for _, c := range rec.Result().Cookies() {
		if c.Name == "kyc_user" {
			return c.Value, out
		}
	}
	t.Fatalf("exchange: %d %s", rec.Code, rec.Body)
	return "", nil
}

const (
	unboundCNIC = "4210100000031"
	earlierCNIC = "4210100000042"
)

// Case 2, 3 and the single entry: an application without a CNIC is created at once, is no
// application anywhere (no job, no custody person, no webhook, no admin row) until the CNIC
// is typed once on the page, and then is one, with the same id.
func TestUnboundApplicationTakesItsCNICOnceOnTheHostedPage(t *testing.T) {
	ctx := context.Background()
	g := newUnboundRig(t)
	_ = g.st.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: "t1", URL: "https://hooks.partner.test/kyc", Active: true, Since: g.now.Add(-time.Hour)})
	emitter := &webhooks.Emitter{Store: g.st, Now: func() time.Time { return g.now }}

	code, app := g.partner(t, "POST", "/v1/kyc/applications", `{}`)
	id, _ := app["id"].(string)
	if code != 201 || id == "" || app["status"] != unboundStatus || app["cnic"] != "" || app["cnic_bound"] != false {
		t.Fatalf("create without a CNIC: %d %v", code, app)
	}
	// Nothing anywhere sees it yet.
	if _, err := g.st.GetApplication(ctx, "t1", id); err == nil {
		t.Fatal("an application row before the CNIC")
	}
	if list, total, _ := g.st.ListApplications(ctx, "t1", store.ApplicationFilter{Limit: 50}); total != 0 || len(list) != 0 {
		t.Fatalf("listed before the CNIC (admin counts): %d", total)
	}
	if n, err := emitter.Tick(ctx); err != nil || n != 0 {
		t.Fatalf("a webhook before the CNIC: %d %v", n, err)
	}
	if code, j := g.partner(t, "GET", "/v1/kyc/applications/"+id+"/journey", ""); code != 200 || j["status"] != "awaiting_cnic" || j["next"] != "hosted_page" {
		t.Fatalf("journey before the CNIC: %d %v", code, j)
	}
	for _, path := range []string{"/steps/identity", "/submit", "/resume"} {
		if code, out := g.partner(t, "POST", "/v1/kyc/applications/"+id+path, `{}`); code != 409 || out["code"] != "PYPSX-2433" || out["state"] != "awaiting_cnic" {
			t.Fatalf("%s before the CNIC: %d %v", path, code, out)
		}
	}
	if code, _ := g.partner(t, "GET", "/v1/kyc/applications/"+id+"/draft", ""); code != 409 {
		t.Fatalf("draft before the CNIC: %d", code)
	}

	// The page: no CNIC bound yet, so it is asked once.
	session, ex := g.open(t, id)
	if ex["cnic_bound"] != false {
		t.Fatalf("exchange: %v", ex)
	}
	for name := range g.st.CustodyRows() {
		if strings.HasPrefix(name, "p:") {
			t.Fatal("a person's row before the CNIC")
		}
	}
	if rec := g.hosted("email", `{"cnic":"4210","path":"new","account_type":"ASN","email":"one@example.test","mobile":"03000000000"}`, session); rec.Code != 422 || !strings.Contains(rec.Body.String(), "PYPSX-2412") {
		t.Fatalf("a short CNIC: %d %s", rec.Code, rec.Body)
	}
	rec := g.hosted("email", `{"cnic":"42101-0000003-1","path":"new","account_type":"ASN","email":"one@example.test","mobile":"03000000000"}`, session)
	var sent map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &sent)
	if rec.Code != 200 || sent["application_id"] != id || g.mail.code == "" {
		t.Fatalf("the CNIC typed once: %d %s", rec.Code, rec.Body)
	}
	a, err := g.st.GetApplication(ctx, "t1", id)
	if err != nil || a.CNIC != unboundCNIC || a.OnboardingMode != store.ModeHosted || a.BrokerCode == "" {
		t.Fatalf("the application after the CNIC: %+v %v", a, err)
	}
	if v, err := g.m.Get(ctx, session); err != nil || v.CNIC != unboundCNIC || v.AppID != id {
		t.Fatalf("the session after the CNIC: %+v %v", v, err)
	}
	if rec := g.hosted("verify", `{"code":"`+g.mail.code+`","consent":true}`, session); rec.Code != 200 {
		t.Fatalf("verify: %d %s", rec.Code, rec.Body)
	}
	// Now an application like any other.
	if code, out := g.partner(t, "GET", "/v1/kyc/applications/"+id, ""); code != 200 || out["cnic"] != unboundCNIC || out["resolved_application_id"] != nil {
		t.Fatalf("GET after the CNIC: %d %v", code, out)
	}
	if n, err := emitter.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("created after the CNIC: %d %v", n, err)
	}
	evs, _, _ := g.st.WebhookDeliveries(ctx, "t1", 10)
	if len(evs) != 1 || evs[0].Event != webhooks.EventCreated || evs[0].ApplicationID != id {
		t.Fatalf("events: %+v", evs)
	}
	// A second link opens with the CNIC bound: the page asks it as before (ConfirmCNIC).
	if _, ex := g.open(t, id); ex["cnic_bound"] != true {
		t.Fatalf("second exchange: %v", ex)
	}
}

// Case 1: the CNIC typed is one this partner already has an application for (at this broker).
// Nothing new is made; the id the partner holds answers for that application everywhere, the
// webhook says linked, and external_user_id finds it again.
func TestUnboundCNICOfAnEarlierApplicationResolvesToIt(t *testing.T) {
	ctx := context.Background()
	g := newUnboundRig(t)
	_ = g.st.SaveWebhookEndpoint(ctx, store.WebhookEndpoint{Tenant: "t1", URL: "https://hooks.partner.test/kyc", Active: true, Since: g.now.Add(-time.Hour)})
	code, earlier := g.partner(t, "POST", "/v1/kyc/applications", `{"cnic":"`+earlierCNIC+`"}`)
	earlierID, _ := earlier["id"].(string)
	if code != 201 {
		t.Fatalf("earlier: %d %v", code, earlier)
	}
	// The same user id twice before the CNIC: one application.
	code, b := g.partner(t, "POST", "/v1/kyc/applications", `{"external_user_id":"user-77"}`)
	shellID, _ := b["id"].(string)
	if code != 201 || b["external_user_id"] != "user-77" {
		t.Fatalf("create with a user id: %d %v", code, b)
	}
	if code, again := g.partner(t, "POST", "/v1/kyc/applications", `{"external_user_id":"user-77"}`); code != 200 || again["id"] != shellID {
		t.Fatalf("the same user id again: %d %v", code, again)
	}
	if code, out := g.partner(t, "POST", "/v1/kyc/applications", `{"external_user_id":"a@b.test"}`); code != 422 || out["state"] != "invalid_external_user_id" {
		t.Fatalf("an email as user id: %d %v", code, out)
	}

	session, _ := g.open(t, shellID)
	rec := g.hosted("email", `{"cnic":"`+earlierCNIC+`","path":"new","account_type":"ASN","email":"two@example.test","mobile":"03000000000"}`, session)
	var sent map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &sent)
	if rec.Code != 200 || sent["application_id"] != earlierID {
		t.Fatalf("bind to the earlier application: %d %s", rec.Code, rec.Body)
	}
	if _, err := g.st.GetApplication(ctx, "t1", shellID); err == nil {
		t.Fatal("a second application was made for the same person")
	}
	if list, total, _ := g.st.ListApplications(ctx, "t1", store.ApplicationFilter{Limit: 50}); total != 1 || list[0].ID != earlierID {
		t.Fatalf("applications: %d", total)
	}
	// The partner polls the id it holds: the earlier application, named.
	code, got := g.partner(t, "GET", "/v1/kyc/applications/"+shellID, "")
	if code != 200 || got["id"] != earlierID || got["resolved_application_id"] != earlierID || got["cnic"] != earlierCNIC {
		t.Fatalf("GET by the old id: %d %v", code, got)
	}
	if code, j := g.partner(t, "GET", "/v1/kyc/applications/"+shellID+"/journey", ""); code != 200 || j["resolved_application_id"] != earlierID {
		t.Fatalf("journey by the old id: %d %v", code, j)
	}
	if code, h := g.partner(t, "POST", "/v1/kyc/applications/"+shellID+"/handoff", `{}`); code != 201 || h["resolved_application_id"] != earlierID {
		t.Fatalf("handoff by the old id: %d %v", code, h)
	}
	if code, again := g.partner(t, "POST", "/v1/kyc/applications", `{"external_user_id":"user-77"}`); code != 200 || again["id"] != earlierID || again["resolved_application_id"] != earlierID {
		t.Fatalf("the user id after: %d %v", code, again)
	}
	// Another partner never reaches it through the alias.
	if rec := do(t, g.h, "GET", "/v1/kyc/applications/"+shellID, "", "other", "s3cret"); rec.Code != 404 {
		t.Fatalf("another partner: %d", rec.Code)
	}
	evs, _, _ := g.st.WebhookDeliveries(ctx, "t1", 10)
	if len(evs) != 1 || evs[0].Event != webhooks.EventLinked || evs[0].ApplicationID != shellID {
		t.Fatalf("linked event: %+v", evs)
	}
	var p map[string]any
	_ = json.Unmarshal(evs[0].Payload, &p)
	if len(p) != 6 || p["stage"] != "linked" {
		t.Fatalf("linked payload: %v", p)
	}
	// A second tab of the same link, typing another person's CNIC, is refused: the row is resolved.
	session2, _ := g.open(t, shellID)
	if rec := g.hosted("email", `{"cnic":"`+unboundCNIC+`","path":"new","account_type":"ASN","email":"x@example.test","mobile":"03000000000"}`, session2); rec.Code != 422 || !strings.Contains(rec.Body.String(), "PYPSX-2429") {
		t.Fatalf("second tab: %d %s", rec.Code, rec.Body)
	}
}

// Case 2: an application that never got its CNIC is gone after 24 hours, with its user id;
// a partner cannot fill the table; an own-app key still needs the CNIC (case 3).
func TestUnboundApplicationsExpireAndAreLimited(t *testing.T) {
	ctx := context.Background()
	g := newUnboundRig(t)
	code, b := g.partner(t, "POST", "/v1/kyc/applications", `{"external_user_id":"u-1"}`)
	id, _ := b["id"].(string)
	if code != 201 {
		t.Fatal(code)
	}
	g.now = g.now.Add(store.UnboundTTL + time.Minute)
	if code, _ := g.partner(t, "GET", "/v1/kyc/applications/"+id, ""); code != 404 {
		t.Fatalf("expired: %d", code)
	}
	if code, _ := g.partner(t, "POST", "/v1/kyc/applications/"+id+"/handoff", `{}`); code != 404 {
		t.Fatalf("handoff of an expired one: %d", code)
	}
	if n, err := g.st.DeleteExpiredUnbound(ctx, g.now); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if ext, _ := g.st.ExternalUser(ctx, "t1", b["broker_code"].(string), "u-1"); ext != "" {
		t.Fatal("the user id outlived its application")
	}
	if code, again := g.partner(t, "POST", "/v1/kyc/applications", `{"external_user_id":"u-1"}`); code != 201 || again["id"] == id {
		t.Fatalf("after the sweep: %d %v", code, again)
	}
	// An own-app key: the CNIC is required as before.
	if rec := do(t, g.h, "POST", "/v1/kyc/applications", `{}`, "ui", "s3cret"); rec.Code == 201 {
		t.Fatalf("own-app key without a CNIC: %d %s", rec.Code, rec.Body)
	}
	// Without the hosted page, the CNIC is required as before.
	plain := New(store.NewMemory(), stubAuth{}).Router()
	if rec := do(t, plain, "POST", "/v1/kyc/applications", `{}`, "good", "s3cret"); rec.Code != 422 || !strings.Contains(rec.Body.String(), "PYPSX-2412") {
		t.Fatalf("no hosted page: %d %s", rec.Code, rec.Body)
	}
	// The limit per partner.
	for i := 0; i < 3; i++ {
		if _, err := g.st.CreateUnbound(ctx, store.UnboundApplication{Tenant: "t9", BrokerCode: "00208"}, 3); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.st.CreateUnbound(ctx, store.UnboundApplication{Tenant: "t9", BrokerCode: "00208"}, 3); err != store.ErrTooMany {
		t.Fatalf("over the limit: %v", err)
	}
}

// Case 3: a session without a CNIC reaches nothing but the first screen: every verified action
// and the worker's work need an application with a CNIC, and none panics on an empty one.
func TestUnboundSessionReachesOnlyTheFirstScreen(t *testing.T) {
	g := newUnboundRig(t)
	_, b := g.partner(t, "POST", "/v1/kyc/applications", `{}`)
	id, _ := b["id"].(string)
	session, _ := g.open(t, id)
	if rec := g.hosted("entry", `{}`, session); rec.Code != 200 || !strings.Contains(rec.Body.String(), "issue_date") {
		t.Fatalf("entry: %d %s", rec.Code, rec.Body)
	}
	for _, action := range []string{"state", "journey", "forms", "verify", "save", "submit", "documents"} {
		rec := g.hosted(action, `{}`, session)
		if rec.Code < 400 || rec.Code >= 500 {
			t.Fatalf("%s without a CNIC: %d %s", action, rec.Code, rec.Body)
		}
	}
	// ConfirmCNIC on a session with no CNIC never matches (a CNIC is bound first, unbound.go).
	if err := g.m.ConfirmCNIC(context.Background(), session, unboundCNIC); err == nil {
		t.Fatal("an empty CNIC matched")
	}
}
