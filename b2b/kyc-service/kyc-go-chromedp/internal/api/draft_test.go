package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDraft_SaveReadSubmit(t *testing.T) {
	h, st := newTestServerWithStore()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011","account_type":"ASN"}`, "good", "s3cret")
	var app struct{ ID string }
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	if app.ID == "" {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	_ = st.SetAccountType(context.Background(), "t1", app.ID, "ASN")
	base := "/v1/kyc/applications/" + app.ID

	// Unknown section and cross-tenant writes are refused.
	if rec := do(t, h, "PUT", base+"/draft/banana", `{}`, "good", "s3cret"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown section: %d", rec.Code)
	}
	if rec := do(t, h, "PUT", base+"/draft/zakat", `{"answers":{"Status":"5"}}`, "other", "s3cret"); rec.Code != http.StatusNotFound {
		t.Fatalf("other tenant: %d", rec.Code)
	}

	// Submitting an empty draft lists every problem at once.
	rec = do(t, h, "POST", base+"/submit", `{"declaration_accepted":true}`, "good", "s3cret")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"section":"personal"`) {
		t.Fatalf("empty draft submit: %d %s", rec.Code, rec.Body)
	}

	sections := map[string]string{
		"personal": `{"password":"leak","personal":{"full_name":"A","father_husband_name":"B","date_of_birth":"2000-01-01","gender":"M"},
			"address":{"permanent_address":"X","permanent_city":"0332"}}`,
		"profession": `{"answers":{"SourceOfIncome":"P013","GrossAnnualIncome":"J01"}}`,
		"zakat":      `{"answers":{"Status":"5"}}`,
		"fatca":      `{"answers":{"IsUSAPerson":false}}`,
		"sdd":        `{"answers":{"IsPEP":false}}`,
	}
	for name, body := range sections {
		if rec := do(t, h, "PUT", base+"/draft/"+name, body, "good", "s3cret"); rec.Code != http.StatusOK {
			t.Fatalf("save %s: %d %s", name, rec.Code, rec.Body)
		}
	}
	file := base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0jpeg"))
	for _, kind := range []string{"cnic_front", "cnic_back"} {
		if rec := do(t, h, "PUT", base+"/draft/documents/"+kind, `{"file_base64":"`+file+`","filename":"a.jpg"}`, "good", "s3cret"); rec.Code != http.StatusOK {
			t.Fatalf("save doc %s: %d %s", kind, rec.Code, rec.Body)
		}
	}

	rec = do(t, h, "GET", base+"/draft", "", "good", "s3cret")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "leak") {
		t.Fatalf("draft read (password must never be stored): %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"kind":"cnic_front"`) || strings.Contains(rec.Body.String(), file) {
		t.Fatalf("documents listed without their bytes: %s", rec.Body)
	}

	// A Sahulat applicant still needs the signature (document rules).
	rec = do(t, h, "POST", base+"/submit", `{"declaration_accepted":true}`, "good", "s3cret")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "signature") {
		t.Fatalf("missing signature: %d %s", rec.Code, rec.Body)
	}
	do(t, h, "PUT", base+"/draft/documents/signature", `{"file_base64":"`+file+`"}`, "good", "s3cret")

	rec = do(t, h, "POST", base+"/submit", `{"declaration_accepted":true,"consent_share_profile":true,"terms_accepted":true}`, "good", "s3cret")
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"step":"submission"`) {
		t.Fatalf("complete draft submit: %d %s", rec.Code, rec.Body)
	}
}
