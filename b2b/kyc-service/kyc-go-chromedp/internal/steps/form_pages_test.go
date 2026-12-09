package steps

import (
	"context"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// One visit reads every form page (owner, 2026-10-28); a page CDC did not render
// is left out instead of emptying that form.
func TestSchemaFormPagesReadsEveryPageOnce(t *testing.T) {
	st := newIDStore(t)
	ctx := context.Background()
	if _, err := st.MergeAndStorePortalFacts(ctx, "t1", "app1", map[string]any{"account_type": "ASN", "nadra": map[string]any{"full_name": "TEST NAME", "account_type": "ASN"}}); err != nil {
		t.Fatal(err)
	}
	sess := &fakeIDSession{schema: func(url string) []cgp.PageSchemaItem {
		if strings.Contains(url, "p55_current_step=2") {
			return nil // CDC did not render it
		}
		return []cgp.PageSchemaItem{{ID: "P5X_ITEM", Visible: true}}
	}}
	prov := &fakeWarmProvider{sessions: []cgp.IdentitySession{sess}, instance: "INST"}
	job, err := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: "schema", Payload: []byte(`{"password":"pw","sub_step":"form_pages","offline_after":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := Schema(prov, st)(ctx, job); err != nil {
		t.Fatal(err)
	}
	if sess.schemaReads != len(FormPages) {
		t.Fatalf("pages read = %d, want %d", sess.schemaReads, len(FormPages))
	}
	got, _ := st.GetJob(ctx, "t1", "app1", job.ID)
	for _, page := range []string{`"52.1"`, `"52.2"`, `"54.1"`, `"54.3"`, `"54.4"`, `"55.1"`} {
		if !strings.Contains(got.Result, page) {
			t.Errorf("result lacks %s", page)
		}
	}
	if !strings.Contains(got.Result, `"missing":["55.2"]`) {
		t.Fatalf("an empty page must be reported, not stored: %s", got.Result)
	}
}
