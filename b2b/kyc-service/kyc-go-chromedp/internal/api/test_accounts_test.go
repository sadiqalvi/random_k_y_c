package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type xorSealer struct{}

func (xorSealer) Seal(_ context.Context, aad, plain []byte) ([]byte, error) {
	out := append(append([]byte{}, aad...), 0xff)
	for _, b := range plain {
		out = append(out, b^0x33)
	}
	return out, nil
}
func (xorSealer) Open(_ context.Context, aad, sealed []byte) ([]byte, error) {
	if !bytes.HasPrefix(sealed, append(append([]byte{}, aad...), 0xff)) {
		return nil, errors.New("wrong account")
	}
	var out []byte
	for _, b := range sealed[len(aad)+1:] {
		out = append(out, b^0x33)
	}
	return out, nil
}

func postInternal(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("PYPSX-KYC-INTERNAL-TOKEN", "s3rv1ce")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Owner, 2026-10-31: the admin dashboard shows the test accounts with their
// full CNIC and what each tests, and adds new ones with CNIC and password.
func TestTestAccountsForTheAdmin(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).WithTestAccountSealer(xorSealer{}).Router()
	if rec := do(t, h, "GET", "/v1/internal/kyc/test-accounts", "", "good", "s3cret"); rec.Code != 401 {
		t.Fatalf("a partner key reached the test accounts: %d", rec.Code)
	}
	rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"42101-3606989-9","password":"Pw-secret-1","label":"form-saved","stage":"form_saved","purpose":"document hub and broker page","added_by":"owner@example.test"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"4210100000002","label":"no-password","stage":"registered"}`); rec.Code != 422 {
		t.Fatalf("a signed-up account needs its password: %d", rec.Code)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"4210100000003","label":"fresh-one","stage":"fresh","purpose":"sign-up"}`); rec.Code != 200 {
		t.Fatalf("a fresh account has no password: %d %s", rec.Code, rec.Body)
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"123","password":"x","label":"bad","stage":"fresh"}`); rec.Code != 422 {
		t.Fatalf("bad cnic: %d", rec.Code)
	}
	rec = doInternal(t, h, "GET", "/v1/internal/kyc/test-accounts")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `"cnic":"42101-3606989-9"`) || !strings.Contains(body, "document hub and broker page") || strings.Contains(body, "Pw-secret-1") {
		t.Fatalf("%d %s", rec.Code, body)
	}
	var list struct {
		Accounts []map[string]any `json:"accounts"`
		Walked   int              `json:"walked"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Accounts) != 2 || list.Walked != 1 {
		t.Fatalf("accounts %v walked %d", list.Accounts, list.Walked)
	}
	// An update without a password keeps the saved one.
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts", `{"cnic":"4210136069899","label":"form-saved","stage":"form_saved","purpose":"updated"}`); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	accounts, _ := st.CDCTestAccounts(context.Background())
	for _, a := range accounts {
		if a.Label == "form-saved" {
			if _, password, _, _ := store.OpenTestAccount(context.Background(), xorSealer{}, a); password != "Pw-secret-1" {
				t.Fatal("the saved password was lost")
			}
			// Pause, then walk again.
			fp := a.Fingerprint
			if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts/"+fp+"/active", `{"active":false}`); rec.Code != 200 {
				t.Fatalf("pause: %d", rec.Code)
			}
		}
	}
	if rec := postInternal(t, h, "/v1/internal/kyc/test-accounts/nope/active", `{"active":true}`); rec.Code != 404 {
		t.Fatalf("missing: %d", rec.Code)
	}
}

func TestTestAccountsNeedTheVaultKey(t *testing.T) {
	h := New(store.NewMemory(), stubAuth{}).WithKeyMinting("s3rv1ce", &fakeMinter{}).Router()
	if rec := doInternal(t, h, "GET", "/v1/internal/kyc/test-accounts"); rec.Code != 503 {
		t.Fatalf("%d", rec.Code)
	}
}

// Owner, 2026-10-31: KYC is not public yet; only the listed partner's keys work.
func TestOnlyOpenPartnersReachKYC(t *testing.T) {
	h := New(store.NewMemory(), stubAuth{}).WithOpenPartners([]string{" t1 "}).Router()
	if rec := do(t, h, "GET", "/v1/admin/kyc/applications", "", "good", "s3cret"); rec.Code != 200 {
		t.Fatalf("listed partner: %d %s", rec.Code, rec.Body)
	}
	rec := do(t, h, "GET", "/v1/admin/kyc/applications", "", "other", "s3cret")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "PYPSX-2102") {
		t.Fatalf("other partner: %d %s", rec.Code, rec.Body)
	}
	open := New(store.NewMemory(), stubAuth{}).Router()
	if rec := do(t, open, "GET", "/v1/admin/kyc/applications", "", "other", "s3cret"); rec.Code != 200 {
		t.Fatalf("no list (development): every partner, got %d", rec.Code)
	}
}
