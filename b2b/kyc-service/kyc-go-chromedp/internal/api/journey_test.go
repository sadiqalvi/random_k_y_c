package api

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
	"net/http"
	"strings"
	"testing"
	"time"
)

type observedSession struct {
	cgp.IdentitySession
	Fields []cgp.PageSchemaItem
}

func (s *observedSession) ReadPageSchema(context.Context, string, string, map[string]string) ([]cgp.PageSchemaItem, error) {
	return s.Fields, nil
}

type observedProvider struct{ Session cgp.IdentitySession }

func (p observedProvider) Open(context.Context, string, string) (cgp.IdentitySession, func(), error) {
	return p.Session, func() {}, nil
}
func observeFields(t *testing.T, h http.Handler, st store.Store, app store.Application, fields []cgp.PageSchemaItem) {
	t.Helper()
	rec := do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/schema", `{"sub_step":"schema","password":"synthetic-test","page":"52","step":"1"}`, "good", "s3cret")
	if rec.Code != 202 {
		t.Fatal(rec.Code)
	}
	ctx := context.Background()
	j, e := st.ClaimJobFor(ctx, "test", []string{"schema"})
	if e != nil || j == nil {
		t.Fatal("missing schema job", e)
	}
	if e = steps.Schema(observedProvider{&observedSession{Fields: fields}}, st)(ctx, *j); e != nil {
		t.Fatal(e)
	}
	if e = st.CompleteJob(ctx, j.ID); e != nil {
		t.Fatal(e)
	}
}
func TestObservedRequirementsReachPartnerEndpoint(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	app := createApp(t, h, "good")
	observeFields(t, h, st, app, []cgp.PageSchemaItem{{ID: "P52_NEW_QUESTION", Kind: "text", Label: "How should we contact you?", Visible: true, Required: true}, {ID: "P52_OPTIONAL", Kind: "text", Label: "Optional note", Visible: true}})
	path := "/v1/kyc/applications/" + app.ID + "/journey"
	rec := do(t, h, "GET", path, "", "good", "s3cret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "How should we contact you?") || !strings.Contains(rec.Body.String(), "user_input_required") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// A later full snapshot replaces this source: the deleted question disappears.
	time.Sleep(time.Millisecond)
	observeFields(t, h, st, app, []cgp.PageSchemaItem{{ID: "P52_OPTIONAL", Kind: "text", Label: "Optional note", Visible: true}})
	rec = do(t, h, "GET", path, "", "good", "s3cret")
	if strings.Contains(rec.Body.String(), "P52_NEW_QUESTION") {
		t.Fatal("removed question retained")
	}
	rec = do(t, h, "GET", path, "", "other", "s3cret")
	if rec.Code == 200 {
		t.Fatal("cross-partner disclosure")
	}
}
func (c vaultCreds) RetainedCredentialAvailable(ctx context.Context, cnic string) (bool, error) {
	_, e := c.v.GetRetained(ctx, cnic)
	if e == vault.ErrNotFound {
		return false, nil
	}
	return e == nil, e
}
func TestSameAppReuseAndNewPartnerPasswordProof(t *testing.T) {
	h, st, v := newRetainingServer(t)
	ctx := context.Background()
	source := createApp(t, h, "good")
	v.Retain(ctx, source.CNIC, "t1", source.ID, vault.Secret{Password: "synthetic-test"})
	st.SetCredentialLinked(ctx, "t1", source.ID, true)
	target, e := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: source.CNIC, BrokerCode: "00999", AccountType: "ASN"})
	if e != nil {
		t.Fatal(e)
	}
	body := `{"source_application_id":"` + source.ID + `"}`
	rec := do(t, h, "POST", "/v1/kyc/applications/"+target.ID+"/credentials/reuse", body, "good", "s3cret")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	other, _ := st.CreateApplication(ctx, store.Application{Tenant: "t2", CNIC: source.CNIC, BrokerCode: "00999", AccountType: "ASN"})
	// stubAuth uses other -> t2, see auth stub in api_test.go.
	rec = do(t, h, "POST", "/v1/kyc/applications/"+other.ID+"/credentials/reuse", body, "other", "s3cret")
	if rec.Code != 403 {
		t.Fatal("cross-partner reuse", rec.Code)
	}
}
func TestLatestDocumentSnapshotRemovesOldRequirements(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	app := createApp(t, h, "good")
	ctx := context.Background()
	for i, docs := range [][]cgp.DocumentRow{{{Kind: "cnic_front", PageID: "67", Label: "CNIC front", Required: true}, {PageID: "777", Label: "Additional evidence", Required: true}}, {{Kind: "cnic_front", PageID: "67", Label: "CNIC front", Required: true}}} {
		j, _ := st.EnqueueJob(ctx, store.Job{ApplicationID: app.ID, Tenant: "t1", Step: "documents", Payload: []byte(`{"sub_step":"list"}`)})
		result, _ := json.Marshal(map[string]any{"requirements": journey.Documents(docs)})
		st.SetJobResult(ctx, j.ID, string(result))
		st.CompleteJob(ctx, j.ID)
		rec := do(t, h, "GET", "/v1/kyc/applications/"+app.ID+"/journey", "", "good", "s3cret")
		if (i == 0) != strings.Contains(rec.Body.String(), "Additional evidence") {
			t.Fatal(rec.Body.String())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestObservedAnswersAreStagedAndNeverSilentlySubmitted(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	app := createApp(t, h, "good")
	observeFields(t, h, st, app, []cgp.PageSchemaItem{{ID: "P52_NEW_QUESTION", Kind: "text", Label: "New question", Visible: true, Required: true}, {ID: "P52_LOCKED", Kind: "text", Label: "Locked question", Visible: true, Required: true, Readonly: true}})
	snapshot, e := New(st, stubAuth{}).latestRequirements(context.Background(), "t1", app.ID, "schema:52:1")
	if e != nil {
		t.Fatal(e)
	}
	path := "/v1/kyc/applications/" + app.ID
	body, _ := json.Marshal(map[string]any{"source": snapshot.Source, "version": snapshot.Version, "answers": map[string]string{"P52_NEW_QUESTION": "my answer"}, "password": "MUST_NOT_PERSIST"})
	rec := do(t, h, "POST", path+"/journey/answers", string(body), "good", "s3cret")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"submitted_to_cdc":false`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	draft, _ := st.GetDraft(context.Background(), "t1", app.ID)
	raw, _ := json.Marshal(draft)
	if strings.Contains(string(raw), "MUST_NOT_PERSIST") {
		t.Fatal("extraneous secret persisted")
	}
	rec = do(t, h, "POST", path+"/submit", `{}`, "good", "s3cret")
	if rec.Code != 422 {
		t.Fatal("unmapped answer silently submitted", rec.Code)
	}
	body, _ = json.Marshal(observedAnswers{Source: snapshot.Source, Version: "stale", Answers: map[string]string{"P52_NEW_QUESTION": "answer"}})
	rec = do(t, h, "POST", path+"/journey/answers", string(body), "good", "s3cret")
	if rec.Code != 409 {
		t.Fatal("stale version accepted")
	}
	body, _ = json.Marshal(observedAnswers{Source: snapshot.Source, Version: snapshot.Version, Answers: map[string]string{"P52_LOCKED": "guessed"}})
	rec = do(t, h, "POST", path+"/journey/answers", string(body), "good", "s3cret")
	if rec.Code != 422 {
		t.Fatal("locked field guessed")
	}
}

func TestRemovedStagedQuestionStopsBlockingSubmission(t *testing.T) {
	st := store.NewMemory().WithClock(func() time.Time { return time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC) })
	h := New(st, stubAuth{}).Router()
	app := createApp(t, h, "good")
	observeFields(t, h, st, app, []cgp.PageSchemaItem{{ID: "P52_NEW_QUESTION", Kind: "text", Label: "New question", Visible: true, Required: true}})
	snapshot, _ := New(st, stubAuth{}).latestRequirements(context.Background(), "t1", app.ID, "schema:52:1")
	body, _ := json.Marshal(observedAnswers{Source: snapshot.Source, Version: snapshot.Version, Answers: map[string]string{"P52_NEW_QUESTION": "answer"}})
	path := "/v1/kyc/applications/" + app.ID
	if rec := do(t, h, "POST", path+"/journey/answers", string(body), "good", "s3cret"); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	observeFields(t, h, st, app, []cgp.PageSchemaItem{{ID: "P52_OPTIONAL", Kind: "text", Label: "Remaining optional field", Visible: true}})
	if err := journey.Gate(context.Background(), st, "t1", app.ID); err != nil {
		t.Fatal("obsolete staged question still blocked", err)
	}
	// Clearing an obsolete requirement must not bypass the normal draft checks.
	if rec := do(t, h, "POST", path+"/submit", `{}`, "good", "s3cret"); rec.Code != 422 || !strings.Contains(rec.Body.String(), "PYPSX-2418") {
		t.Fatal("normal incomplete-draft guard changed", rec.Code, rec.Body.String())
	}
}

// An observed answer for a field with a known writer (here the mailing city,
// sent by the personal section) does not block submission; an unknown field
// still does (2026-10-29: a 52.2 answer saved before the form model held every
// submit at "portal requirements changed").
func TestObservedAnswerForKnownFieldDoesNotBlock(t *testing.T) {
	st := store.NewMemory()
	h := New(st, stubAuth{}).Router()
	app := createApp(t, h, "good")
	observeFields(t, h, st, app, []cgp.PageSchemaItem{{ID: "P52_CURRENT_MAILING_CITY", Kind: "text", Label: "City", Visible: true, Required: true}})
	snapshot, _ := New(st, stubAuth{}).latestRequirements(context.Background(), "t1", app.ID, "schema:52:1")
	body, _ := json.Marshal(observedAnswers{Source: snapshot.Source, Version: snapshot.Version, Answers: map[string]string{"P52_CURRENT_MAILING_CITY": "KARACHI"}})
	if rec := do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/journey/answers", string(body), "good", "s3cret"); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if err := journey.Gate(context.Background(), st, "t1", app.ID); err != nil {
		t.Fatal("known field's observed answer blocked submission:", err)
	}
	observeFields(t, h, st, app, []cgp.PageSchemaItem{{ID: "P52_NEW_QUESTION", Kind: "text", Label: "New question", Visible: true, Required: true}})
	if err := journey.Gate(context.Background(), st, "t1", app.ID); err == nil {
		t.Fatal("unknown required field no longer blocks")
	}
}
