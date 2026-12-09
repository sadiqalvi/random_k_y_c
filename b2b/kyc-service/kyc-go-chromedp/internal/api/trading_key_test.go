package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// KYC keys tied to trading keys (2026-10-25).
type keyAuth struct{}

func (keyAuth) Authenticate(keyID, secret string) (Principal, error) {
	all := []string{"kyc:write", "kyc:read", "kyc:admin"}
	switch keyID {
	case "kA":
		return Principal{Tenant: "t1", Scopes: all, TradingKeyID: "TK_A", TradingKeyLabel: "app A", BrokerCode: "00208"}, nil
	case "kB":
		return Principal{Tenant: "t1", Scopes: all, TradingKeyID: "TK_B", TradingKeyLabel: "app B", BrokerCode: "00208"}, nil
	case "kX":
		return Principal{Tenant: "t1", Scopes: all, TradingKeyID: "TK_X", TradingKeyLabel: "other broker", BrokerCode: "99999"}, nil
	case "plain":
		return Principal{Tenant: "t1", Scopes: all}, nil
	}
	return Principal{}, ErrUnauthorized
}

func TestTradingKeyBindsBrokerAndJoiningKey(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	srv := New(st, keyAuth{})
	h := srv.Router()
	app := func(rec *httptest.ResponseRecorder) store.Application {
		t.Helper()
		var a store.Application
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		return a
	}
	// Made with kyc_key_A: it joins through trading key A, at A's broker.
	a := app(do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "kA", "s"))
	if a.TradingKeyID != "TK_A" || a.TradingKeyLabel != "app A" || a.BrokerCode != "00208" || a.TradingKeyAt == nil {
		t.Fatalf("create: %+v", a)
	}
	// The same person through another KYC key of the partner: the same
	// application, still on the key it joined through (never moved; a later
	// move is the trading side's commission switch).
	b := app(do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "kB", "s"))
	if b.ID != a.ID || b.TradingKeyID != "TK_A" {
		t.Fatalf("second key: %+v", b)
	}
	// A key opens accounts at its own broker only.
	if rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011","broker_code":"00208"}`, "kX", "s"); rec.Code != 422 {
		t.Fatalf("other broker create = %d", rec.Code)
	}
	// There is no move route.
	if rec := do(t, h, "POST", "/v1/kyc/applications/"+a.ID+"/trading-key", `{}`, "kA", "s"); rec.Code != 404 && rec.Code != 405 {
		t.Fatalf("move route still answers %d", rec.Code)
	}

	// Submitted applicants (for the broker's Account opening tab): only after
	// submission, with the saved name and the current trading key.
	other := app(do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000029"}`, "kB", "s"))
	_ = st.SaveDraftSection(ctx, "t1", a.ID, "personal", json.RawMessage(`{"details":{"full_name":"Test Person"}}`))
	list := func() []SubmittedApplicant {
		rec := httptest.NewRecorder()
		srv.internalSubmitted(rec, httptest.NewRequest("GET", "/v1/internal/kyc/submitted", nil))
		var body struct {
			Applicants []SubmittedApplicant `json:"applicants"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body.Applicants
	}
	if got := list(); len(got) != 0 {
		t.Fatalf("listed before submission: %+v", got)
	}
	if err := st.UpdateProgress(ctx, "t1", a.ID, "declaration:complete"); err != nil {
		t.Fatal(err)
	}
	got := list()
	if len(got) != 1 || got[0].ApplicationID != a.ID || got[0].FullName != "Test Person" || got[0].TradingKeyID != "TK_A" ||
		got[0].BrokerCode != "00208" || got[0].PartnerID != "t1" || got[0].CNIC != "4210100000011" {
		t.Fatalf("submitted: %+v (other %s must not be listed)", got, other.ID)
	}
}
