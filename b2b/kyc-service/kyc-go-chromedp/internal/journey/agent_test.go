package journey

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func agentMapWithQuestion(t *testing.T) *cdcmap.Snapshot {
	t.Helper()
	base := cdcmap.Baseline()
	m, _, err := cdcmap.Apply(base, cdcmap.Patch{Base: base.Version(), Ops: []cdcmap.Op{
		{Op: cdcmap.OpAddPage, Page: "147", Path: "/cdc/cgp/r/centralized-gateway-portal/family-details", Forward: "Submit", Agent: &cdcmap.AgentPage{Kind: cdcmap.AgentDialog, Parent: "54", Since: "2026-11-08"}},
		{Op: cdcmap.OpAddField, Page: "147", Key: "P147_MOTHER", Name: "P147_MOTHER", Answer: &cdcmap.Answer{Mode: cdcmap.AnswerAsk, Label: "Mother's name", Kind: "text", Since: "2026-11-08"}},
		{Op: cdcmap.OpAddField, Page: "147", Key: "P147_TYPE", Name: "P147_TYPE", Answer: &cdcmap.Answer{Mode: cdcmap.AnswerDefault, Value: "EQ", Since: "2026-11-08"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Owner, 2026-11-08: a personal question on a page the agent mapped is brought
// to the applicant via the API; a generic one is not.
func TestAgentQuestionsAskOnlyPersonal(t *testing.T) {
	snaps := AgentQuestions(agentMapWithQuestion(t))
	if len(snaps) != 1 || snaps[0].Source != "agent:147" || len(snaps[0].Items) != 1 {
		t.Fatalf("%+v", snaps)
	}
	it := snaps[0].Items[0]
	if it.ID != "P147_MOTHER" || it.Label != "Mother's name" || !it.Required || !it.NeedsInput || !it.MappingKnown {
		t.Fatalf("%+v", it)
	}
	if AgentQuestions(cdcmap.Baseline()) != nil {
		t.Fatal("questions without an agent page")
	}
}

// Submit waits for the answer; once given, the agent answer does not count as an
// unknown mapping.
func TestGateWaitsForAgentAnswers(t *testing.T) {
	m := agentMapWithQuestion(t)
	ctx := cdcmap.WithSnapshot(context.Background(), m)
	st := store.NewMemory()
	a, _ := st.CreateApplication(ctx, store.Application{Tenant: "t", CNIC: "4210100000011", BrokerCode: "00208"})
	if err := Gate(ctx, st, "t", a.ID); !errors.Is(err, ErrUnanswered) {
		t.Fatalf("unanswered: %v", err)
	}
	snap := AgentQuestions(m)[0]
	raw, _ := json.Marshal(map[string]any{"source": snap.Source, "version": snap.Version, "answers": map[string]string{"P147_MOTHER": "Ayesha"}})
	if err := st.SaveDraftSection(ctx, "t", a.ID, "observed:"+snap.Source, raw); err != nil {
		t.Fatal(err)
	}
	if err := Gate(ctx, st, "t", a.ID); err != nil {
		t.Fatalf("answered: %v", err)
	}
	// Without the agent page in the map, nothing is asked.
	if err := Gate(cdcmap.WithSnapshot(context.Background(), cdcmap.Baseline()), store.NewMemory(), "t", a.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("baseline: %v", err)
	}
}
