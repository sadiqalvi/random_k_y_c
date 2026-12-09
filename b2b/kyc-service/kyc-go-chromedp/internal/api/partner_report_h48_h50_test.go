package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Partner report H50 (2026-11-22): CDC takes a document up to 2.5 MB
// (data-max-file-size="2559" KB), the CNIC, signature and address proofs only as
// PNG or JPEG, and the zakat forms only as a PDF of up to 600 KB. pyPSX took any
// PDF, PNG or JPEG up to 15 MB, so CDC refused it at the submit.
func TestDocumentsFollowCDCsRules(t *testing.T) {
	png, pdf := "image/png", "application/pdf"
	for _, c := range []struct {
		kind, ct string
		size     int
		ok       bool
	}{
		{"cnic_front", png, 2559 << 10, true},
		{"cnic_front", png, 2559<<10 + 1, false},
		{"cnic_front", pdf, 1000, false},
		{"permanent_address_proof", pdf, 1000, false},
		{"mailing_address_proof", "image/jpeg", 1000, true},
		{"zakat_cz50", pdf, 600 << 10, true},
		{"zakat_cz50", pdf, 600<<10 + 1, false},
		{"zakat_declaration", png, 1000, false},
		{"fatca_w9", pdf, 2 << 20, true},
		{"fatca_w9", "text/plain", 10, false},
	} {
		if got := cgp.DocumentProblem(c.kind, c.ct, c.size) == ""; got != c.ok {
			t.Errorf("%s %s %d bytes: taken %v, want %v (%q)", c.kind, c.ct, c.size, got, c.ok, cgp.DocumentProblem(c.kind, c.ct, c.size))
		}
	}

	// The shared save (partner API, hosted page and secure fields) refuses what CDC refuses.
	h, st := newTestServerWithStore()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011","account_type":"ASN"}`, "good", "s3cret")
	var app struct{ ID string }
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	base := "/v1/kyc/applications/" + app.ID
	jpeg := "\xff\xd8\xff\xe0jpeg"
	put := func(kind string, data []byte) *http.Response {
		r := do(t, h, "PUT", base+"/draft/documents/"+kind, `{"file_base64":"`+base64.StdEncoding.EncodeToString(data)+`","filename":"a"}`, "good", "s3cret")
		return r.Result()
	}
	big := append([]byte(jpeg), make([]byte, 2559<<10)...)
	if r := put("cnic_front", big); r.StatusCode != 422 {
		t.Fatalf("a 2.5 MB + CNIC front: %d, want 422", r.StatusCode)
	}
	if r := put("permanent_address_proof", []byte("%PDF-1.4 x")); r.StatusCode != 422 {
		t.Fatalf("a PDF address proof: %d, want 422", r.StatusCode)
	}
	if r := put("cnic_front", []byte(jpeg)); r.StatusCode != 200 {
		t.Fatalf("a small JPEG CNIC front: %d", r.StatusCode)
	}
	docs, _ := st.ListDraftDocuments(context.Background(), "t1", app.ID, false)
	if len(docs) != 1 {
		t.Fatalf("saved documents: %d, want 1", len(docs))
	}
}

// A section save goes while CDC's form is read (the read writes no draft), and is
// still refused while any other CDC job runs, the submission above all (H48 and
// the wait after opening the form, 2026-11-22).
func TestSectionSaveDuringAFormReadOnly(t *testing.T) {
	f := newUIFixture(t)
	f.verify("existing")
	ctx := context.Background()
	save := func() string {
		rec := f.hosted("save_form", map[string]any{"section": "zakat", "group": "answers", "fields": map[string]any{"Status": "5"}})
		if rec.Code < 400 {
			return "saved"
		}
		return refusedState(t, rec)
	}
	read, _ := f.s.st.EnqueueJob(ctx, store.Job{Tenant: f.app.Tenant, ApplicationID: f.app.ID, Step: "schema", Payload: []byte(`{"sub_step":"form_pages","offline_after":true}`)})
	if got := save(); got == "busy" {
		t.Fatal("a section save was refused while CDC's form was read")
	}
	_ = f.s.st.CompleteJob(ctx, read.ID)
	_, _ = f.s.st.EnqueueJob(ctx, store.Job{Tenant: f.app.Tenant, ApplicationID: f.app.ID, Step: "submission", Payload: []byte(`{}`)})
	if got := save(); got != "submitting" { // H51: the submission has its own word
		t.Fatalf("a section save during the submission: %q, want submitting", got)
	}
}
