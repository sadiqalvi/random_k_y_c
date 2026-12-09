package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type errorLogReply struct {
	Status string           `json:"status"`
	Open   []map[string]any `json:"open"`
	Errors []map[string]any `json:"errors"`
}

func readErrorLog(t *testing.T, body string) errorLogReply {
	t.Helper()
	var out errorLogReply
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err, body)
	}
	return out
}

func hasEntry(list []map[string]any, kind, category, field string) bool {
	for _, e := range list {
		if e["kind"] == kind && (category == "" || e["category"] == category) && (field == "" || e["field"] == field) {
			return true
		}
	}
	return false
}

// A refused section save names each question by the form's key and a fixed kind;
// pyPSX's message and what was typed are never kept (owner, 2026-11-21).
func TestErrorLogRefusalKeepsOnlyFixedWords(t *testing.T) {
	body := []byte(`{"code":"PYPSX-2413","detail":"Please answer: Reason 01/01/1990 LEAK-NAME-7f3a.","fields":[{"key":"PEPReason","state":"missing"},{"key":"Gender","state":"not_a_choice"},{"key":"DateOfBirth","state":"invalid"}]}`)
	got := refusalEntries("t1", "app1", channelHosted, "save_form", "sdd", "answers", 422, body)
	if len(got) != 3 || got[0].Kind != errlog.Missing || got[1].Kind != errlog.NotAccepted || got[2].Kind != errlog.WrongFormat {
		t.Fatalf("entries = %+v", got)
	}
	if got[0].Field != "PEPReason" || got[0].Category != "due_diligence" || got[0].Section != "Due diligence" || got[0].Page == "" || got[0].Code != "PYPSX-2413" {
		t.Fatalf("place = %+v", got[0])
	}
	raw, _ := json.Marshal(got)
	for _, leak := range []string{"Please answer", "1990", "LEAK-NAME"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("entry carries %q: %s", leak, raw)
		}
	}
	// Authentication and unknown applications are the partner's integration, not an applicant's error.
	if e := refusalEntries("t1", "", channelAPI, "applications", "", "", 401, []byte(`{"code":"PYPSX-2006"}`)); len(e) != 0 {
		t.Fatalf("auth refusal logged: %+v", e)
	}
	if e := refusalEntries("t1", "app1", channelAPI, "x", "", "", 200, nil); len(e) != 0 {
		t.Fatal("success logged")
	}
}

// Plain API: a refused step and a refused CNIC reach the partner's log; another
// partner sees neither.
func TestErrorLogPlainAPI(t *testing.T) {
	h := newTestServer()
	app := createApp(t, h, "good")
	if rec := do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/bogus", `{}`, "good", "s3cret"); rec.Code != 422 {
		t.Fatal("bogus step", rec.Code)
	}
	if rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"123"}`, "good", "s3cret"); rec.Code != 422 {
		t.Fatal("bad cnic", rec.Code)
	}
	rec := do(t, h, "GET", "/v1/kyc/applications/"+app.ID+"/errors", "", "readonly", "s3cret")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	log := readErrorLog(t, rec.Body.String())
	if !hasEntry(log.Errors, errlog.NotAccepted, "", "") || log.Status != "in_progress" {
		t.Fatalf("application log = %s", rec.Body.String())
	}
	if log.Errors[0]["message"] == "" || log.Errors[0]["channel"] != channelAPI || log.Errors[0]["step"] != "bogus" {
		t.Fatalf("entry = %+v", log.Errors[0])
	}
	all := readErrorLog(t, do(t, h, "GET", "/v1/kyc/errors?kind=wrong_format", "", "good", "s3cret").Body.String())
	if len(all.Errors) != 1 || all.Errors[0]["code"] != "PYPSX-2412" {
		t.Fatalf("partner log = %+v", all.Errors)
	}
	if rec := do(t, h, "GET", "/v1/kyc/applications/"+app.ID+"/errors", "", "other", "s3cret"); rec.Code != 404 {
		t.Fatal("other partner read the log", rec.Code)
	}
	if other := readErrorLog(t, do(t, h, "GET", "/v1/kyc/errors", "", "other", "s3cret").Body.String()); len(other.Errors) != 0 {
		t.Fatalf("other partner sees %+v", other.Errors)
	}
	if rec := do(t, h, "GET", "/v1/kyc/errors?since=yesterday", "", "good", "s3cret"); rec.Code != 422 {
		t.Fatal("bad since", rec.Code)
	}
}

// Hosted page: a refused section save is logged with its questions.
func TestErrorLogHostedPage(t *testing.T) {
	s, _, app, call := hostedFixture(t)
	if w := call("save_form", `{"section":"sdd","group":"answers","fields":{"_sdd_none":false,"IsPEP":true,"AccountOpenRefused":false,"OffshoreTaxLinks":false,"DealsPreciousItems":false,"IsDualNational":false}}`); w.Code != 422 {
		t.Fatal("a Yes without its details saved", w.Code)
	}
	rec := do(t, s.Router(), "GET", "/v1/kyc/applications/"+app.ID+"/errors", "", "good", "s3cret")
	log := readErrorLog(t, rec.Body.String())
	if !hasEntry(log.Errors, errlog.Missing, "due_diligence", "PEPReason") || log.Errors[0]["channel"] != channelHosted {
		t.Fatalf("hosted log = %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Please answer") {
		t.Fatal("pyPSX's message reached the partner")
	}
}

// CDC's review: the part CDC asks to correct is a category, CDC's words never pass.
func TestErrorLogCDCReviewHasNoCDCWords(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	app := createApp(t, h, "good")
	disc := json.RawMessage(`[{"section":"Bank Details","field_name":"IBAN","note":"LEAK-CDC-NOTE IBAN PK36 does not match"},{"section":"Documents","field_name":"CNIC Front","note":"LEAK-CDC-NOTE blurred"}]`)
	if err := st.RecordCDCStatus(context.Background(), "t1", app.ID, "TBR", "TRAN-1", disc, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := do(t, h, "GET", "/v1/kyc/applications/"+app.ID+"/errors", "", "good", "s3cret")
	log := readErrorLog(t, rec.Body.String())
	if log.Status != "needs_correction" || !hasEntry(log.Open, errlog.CDCCorrection, "bank", "") || !hasEntry(log.Open, errlog.CDCCorrection, "documents", "") {
		t.Fatalf("review = %s", rec.Body.String())
	}
	for _, leak := range []string{"LEAK-CDC-NOTE", "PK36", "Bank Details", "CNIC Front"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Fatalf("CDC's words reached the partner: %q", leak)
		}
	}
}
