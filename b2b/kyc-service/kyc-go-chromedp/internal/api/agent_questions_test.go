package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-11-08: a personal question on a page the agent mapped is brought
// to the front end via the API. The partner's journey lists it with the other
// questions; the answer is saved for the worker; the form's to-do list names it
// until it is answered.
func TestAgentPersonalQuestionReachesTheAPI(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	base := cdcmap.Baseline()
	m, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{
		{Op: cdcmap.OpAddPage, Page: "147", Path: "/cdc/cgp/r/centralized-gateway-portal/family-details", Forward: "Submit", Agent: &cdcmap.AgentPage{Kind: cdcmap.AgentDialog, Parent: "54", Since: "2026-11-08"}},
		{Op: cdcmap.OpAddField, Page: "147", Key: "P147_MOTHER", Name: "P147_MOTHER", Answer: &cdcmap.Answer{Mode: cdcmap.AnswerAsk, Label: "Mother's name", Kind: "text", Since: "2026-11-08"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProvenCDCMap(ctx, m, func(context.Context, *cdcmap.Snapshot) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := st.ActivateCDCMap(ctx, base.Version(), m.Version()); err != nil {
		t.Fatal(err)
	}
	srv := New(st, stubAuth{})
	h := srv.Router()
	app := createApp(t, h, "good")
	app.Tenant = "t1" // stubAuth's tenant for "good"
	rec := do(t, h, "GET", "/v1/kyc/applications/"+app.ID+"/journey", "", "good", "s3cret")
	var j struct {
		Action       string `json:"action"`
		Requirements []struct {
			Source, Version string
			Items           []struct {
				ID, Label  string
				NeedsInput bool `json:"needs_input"`
			}
		} `json:"requirements"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &j) != nil || rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var source, version string
	for _, r := range j.Requirements {
		if r.Source == "agent:147" && len(r.Items) == 1 && r.Items[0].ID == "P147_MOTHER" && r.Items[0].Label == "Mother's name" && r.Items[0].NeedsInput {
			source, version = r.Source, r.Version
		}
	}
	if source == "" || j.Action != "user_input_required" {
		t.Fatalf("the question is not in the journey: %s", rec.Body.String())
	}
	draft, _ := st.GetDraft(ctx, app.Tenant, app.ID)
	if inc := srv.agentIncomplete(ctx, draft); len(inc) != 1 || !strings.Contains(strings.Join(inc[0]["missing"].([]string), ","), "Mother's name") {
		t.Fatalf("not on the to-do list: %+v", inc)
	}
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/journey/answers", `{"source":"`+source+`","version":"`+version+`","answers":{"P147_MOTHER":"Ayesha"}}`, "good", "s3cret")
	if rec.Code != 200 {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body.String())
	}
	draft, _ = st.GetDraft(ctx, app.Tenant, app.ID)
	if !strings.Contains(string(draft.Sections["observed:agent:147"]), "Ayesha") || srv.agentIncomplete(ctx, draft) != nil {
		t.Fatal("the answer was not saved for the worker")
	}
}
