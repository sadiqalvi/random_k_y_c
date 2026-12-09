package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func doInternal(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestInternal_KeysApplicationsLimits(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).Router()
	ctx := context.Background()

	// Keys: list is per partner, revoke only the partner's own.
	_, _ = st.CreateAPIKey(ctx, store.APIKey{ID: "k1", Prefix: "KYC_A", PartnerID: "P1", IsActive: true, Label: "app"})
	_, _ = st.CreateAPIKey(ctx, store.APIKey{ID: "k2", Prefix: "KYC_B", PartnerID: "P2", IsActive: true})
	rec := doInternal(t, h, "GET", "/v1/internal/kyc/keys?partner_id=P1")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"prefix":"KYC_A"`) || strings.Contains(rec.Body.String(), "KYC_B") {
		t.Fatalf("list keys: %d %s", rec.Code, rec.Body)
	}
	if rec := doInternal(t, h, "DELETE", "/v1/internal/kyc/keys/k2?partner_id=P1"); rec.Code != 404 {
		t.Fatalf("revoking another partner's key must 404, got %d", rec.Code)
	}
	if rec := doInternal(t, h, "DELETE", "/v1/internal/kyc/keys/k1?partner_id=P1"); rec.Code != 200 {
		t.Fatalf("revoke: %d", rec.Code)
	}

	// Applications: per partner, or all (admin); stage + last-updated source.
	a1, _ := st.CreateApplication(ctx, store.Application{Tenant: "P1", CNIC: "4210100000011", AccountType: "NOR",
		BrokerCode: "00208", BrokerName: "ALPHA CAPITAL (PRIVATE) LIMITED", CurrentPage: "personal:complete"})
	_, _ = st.CreateApplication(ctx, store.Application{Tenant: "P2", CNIC: "4210100000029", Status: "SUBMITTED"})
	_ = st.RecordCDCStatus(ctx, "P1", a1.ID, "Approval Pending", "2026-1", json.RawMessage(`[{"field_name":"Full Name"}]`), time.Now().Add(time.Minute))

	rec = doInternal(t, h, "GET", "/v1/internal/kyc/applications?partner_id=P1")
	var list struct {
		Applications []ApplicationView `json:"applications"`
		Total        int               `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total != 1 || len(list.Applications) != 1 {
		t.Fatalf("partner list: %s", rec.Body)
	}
	v := list.Applications[0]
	// CDC lists a note: corrections are open, so the stage is action_required (owner,
	// 2026-12-09, #529; it was "form", from the progress marker alone).
	if v.BrokerName == "" || v.CNICMasked != "42101*******1" || v.AccountLabel != "Normal" || !v.HasDiscrep ||
		v.LastUpdatedBy != "cdc_check" || v.StageKey != "action_required" {
		t.Fatalf("view: %+v", v)
	}
	rec = doInternal(t, h, "GET", "/v1/internal/kyc/applications")
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total != 2 {
		t.Fatalf("admin list must span partners: %s", rec.Body)
	}

	if rec := doInternal(t, h, "GET", "/v1/internal/kyc/limits"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "ALPHA CAPITAL") {
		t.Fatalf("limits: %d %s", rec.Code, rec.Body)
	}
	// Without the token nothing is reachable.
	req := httptest.NewRequest("GET", "/v1/internal/kyc/applications", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != 401 {
		t.Fatalf("no token: %d", rr.Code)
	}
}

func TestCreateApplication_Broker(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011","broker_code":"99999"}`, "good", "s3cret")
	if rec.Code != 422 {
		t.Fatalf("unknown broker: %d", rec.Code)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	if !strings.Contains(rec.Body.String(), `"broker_code":"00208"`) || !strings.Contains(rec.Body.String(), "ALPHA CAPITAL") {
		t.Fatalf("default broker: %s", rec.Body)
	}
}
