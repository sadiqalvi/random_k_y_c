package api

import (
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"testing"
)

// Sahulat by default, Normal when asked (owner, 2026-11-12); any other type is
// refused wherever it appears.
func TestAccountTypesAPI(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	if rec.Code != 201 || app.AccountType != "ASN" {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000029","account_type":"normal"}`, "good", "s3cret")
	var normal store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &normal)
	if rec.Code != 201 || normal.AccountType != "NOR" {
		t.Fatalf("normal: %d %s", rec.Code, rec.Body.String())
	}
	// Asked again before any CDC work: the type follows the new choice.
	rec = do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011","account_type":"NOR"}`, "good", "s3cret")
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	if rec.Code != 200 || app.AccountType != "NOR" {
		t.Fatalf("switch before CDC: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/v1/kyc/field-rules?account_type=NOR", "/v1/kyc/doc-rules?account_type=NOR"} {
		if rec := do(t, h, "GET", path, ``, "good", "s3cret"); rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/v1/kyc/applications", `{"cnic":"4210100000011","account_type":"BUS"}`},
		{"POST", "/v1/kyc/applications/" + app.ID + "/steps/account_type", `{"account_type":"CORP"}`},
		{"PUT", "/v1/kyc/applications/" + app.ID + "/draft/profession", `{"answers":{"AccountType":"X"}}`},
		{"GET", "/v1/kyc/field-rules?account_type=BUS", ``},
	} {
		rec := do(t, h, tc.method, tc.path, tc.body, "good", "s3cret")
		if rec.Code != 422 {
			t.Fatalf("%s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
}
