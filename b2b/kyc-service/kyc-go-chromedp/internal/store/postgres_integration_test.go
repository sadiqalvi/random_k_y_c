package store

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// Runs against a real Postgres when KYC_TEST_DATABASE_URL is set, e.g.
//
//	KYC_TEST_DATABASE_URL=postgres://pytrader_b2b:gopass@127.0.0.1:5432/pypsx_kyc?sslmode=disable
//
// Every migration is applied on open; the test uses fresh ids so it can re-run.
func pgForTest(t *testing.T) *Postgres {
	t.Helper()
	dsn := os.Getenv("KYC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("KYC_TEST_DATABASE_URL not set")
	}
	p, err := NewPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open + migrate: %v", err)
	}
	t.Cleanup(p.Close)
	kms, err := vault.NewLocalKMS("store-test-master-secret-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	p.SetDocumentSealer(vault.NewBlobSealer(kms), DefaultDocumentTTL)
	return p
}

func TestPostgres_ApplicationJobsDrafts(t *testing.T) {
	p := pgForTest(t)
	ctx := context.Background()
	tenant := "pgtest-" + NewID()[:8]
	cnic := "42101" + time.Now().Format("150405") + "12"

	app, err := p.CreateApplication(ctx, Application{Tenant: tenant, CNIC: cnic, Status: string(ledger.InProgress), AccountType: "NOR"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateApplication(ctx, Application{Tenant: tenant, CNIC: cnic}); err != ErrConflict {
		t.Fatalf("duplicate (tenant, cnic) must conflict, got %v", err)
	}

	// Drafts: save, overwrite, delete a section; documents with and without bytes.
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(p.SaveDraftSection(ctx, tenant, app.ID, "zakat", json.RawMessage(`{"answers":{"Status":"5"}}`)))
	must(p.SaveDraftSection(ctx, tenant, app.ID, "zakat", json.RawMessage(`{"answers":{"Status":"7"}}`)))
	must(p.SaveDraftSection(ctx, tenant, app.ID, "sdd", json.RawMessage(`{"answers":{"IsPEP":false}}`)))
	must(p.SaveDraftSection(ctx, tenant, app.ID, "sdd", nil))
	d, err := p.GetDraft(ctx, tenant, app.ID)
	must(err)
	if len(d.Sections) != 1 || !strings.Contains(string(d.Sections["zakat"]), `"7"`) {
		t.Fatalf("sections: %v", d.Sections)
	}
	must(p.SaveDraftDocument(ctx, tenant, app.ID, DraftDocument{Kind: "cnic_front", Filename: "f.jpg", ContentType: "image/jpeg", Data: []byte("abcdef")}))
	docs, err := p.ListDraftDocuments(ctx, tenant, app.ID, false)
	must(err)
	if len(docs) != 1 || docs[0].Size != 6 || docs[0].Data != nil {
		t.Fatalf("listing without data: %+v", docs)
	}
	docs, _ = p.ListDraftDocuments(ctx, tenant, app.ID, true)
	if string(docs[0].Data) != "abcdef" {
		t.Fatalf("listing with data: %q", docs[0].Data)
	}
	must(p.DeleteDraftDocument(ctx, tenant, app.ID, "cnic_front"))
	if err := p.DeleteDraftDocument(ctx, tenant, app.ID, "cnic_front"); err != ErrNotFound {
		t.Fatalf("second delete: %v", err)
	}
	// Tenant isolation.
	if _, err := p.GetDraft(ctx, "someone-else", app.ID); err != ErrNotFound {
		t.Fatalf("cross-tenant draft read: %v", err)
	}

	// Jobs: enqueue, claim, result, complete.
	j, err := p.EnqueueJob(ctx, Job{ApplicationID: app.ID, Tenant: tenant, Step: "submission", Payload: []byte(`{"sub_step":"submit","mode":"x"}`)})
	must(err)
	c, err := p.ClaimJobFor(ctx, "w1", []string{"submission"})
	must(err)
	if c == nil || c.ID != j.ID {
		t.Fatalf("claimed %+v, want %s", c, j.ID)
	}
	// The worker runs the job from the claimed row: its payload must come back.
	var pl map[string]string
	if err := json.Unmarshal(c.Payload, &pl); err != nil || pl["sub_step"] != "submit" || pl["mode"] != "x" {
		t.Fatalf("claimed payload = %q (%v)", c.Payload, err)
	}
	must(p.SetJobResult(ctx, j.ID, `{"ok":true}`))
	ok, err := p.CompleteClaimedJob(ctx, j.ID, "w1", c.Attempts)
	must(err)
	got, _ := p.GetJob(ctx, tenant, app.ID, j.ID)
	if !ok || got.Status != JobCompleted || got.Result != `{"ok":true}` {
		t.Fatalf("job after complete: %+v", got)
	}

	// Different sub-steps of one step both stay queued; a repeat of the same
	// sub-step supersedes the older one.
	d1, err := p.EnqueueJob(ctx, Job{ApplicationID: app.ID, Tenant: tenant, Step: "signup", Payload: []byte(`{"sub_step":"submit_identity"}`)})
	must(err)
	d2, err := p.EnqueueJob(ctx, Job{ApplicationID: app.ID, Tenant: tenant, Step: "signup", Payload: []byte(`{"sub_step":"submit_password"}`)})
	must(err)
	d3, err := p.EnqueueJob(ctx, Job{ApplicationID: app.ID, Tenant: tenant, Step: "signup", Payload: []byte(`{"sub_step":"submit_password"}`)})
	must(err)
	g1, _ := p.GetJob(ctx, tenant, app.ID, d1.ID)
	g2, _ := p.GetJob(ctx, tenant, app.ID, d2.ID)
	g3, _ := p.GetJob(ctx, tenant, app.ID, d3.ID)
	if g1.Status != JobPending || g2.Status != JobSuperseded || g3.Status != JobPending {
		t.Fatalf("coalescing: details=%s pw1=%s pw2=%s", g1.Status, g2.Status, g3.Status)
	}

	moved, err := p.TransitionStatus(ctx, tenant, app.ID, ledger.Submitted)
	must(err)
	if !moved {
		t.Fatal("IN_PROGRESS → SUBMITTED must be allowed")
	}
}
