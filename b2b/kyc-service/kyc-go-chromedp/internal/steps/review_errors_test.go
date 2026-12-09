package steps

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// CDC's review reaches the partners' error log once per change, by part, without
// CDC's words (owner, 2026-11-21).
func TestReviewErrorsOncePerChangeWithoutCDCWords(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	app := store.Application{ID: "a1", Tenant: "t1"}
	disc := json.RawMessage(`[{"section":"Bank Details","field_name":"IBAN","note":"LEAK-CDC-NOTE PK36"}]`)
	recordReviewErrors(ctx, st, app, "TBR", disc)
	app.CDCStatus, app.Discrepancies = "TBR", json.RawMessage(`[ {"section": "Bank Details", "field_name": "IBAN", "note": "reworded"} ]`)
	recordReviewErrors(ctx, st, app, "TBR", disc) // the same parts again: the 30-minute scan
	recordReviewErrors(ctx, st, app, "Rejected", nil)
	got, _ := st.ErrorsFor(ctx, "t1", "a1", time.Time{}, 0)
	if len(got) != 2 || got[0].Kind != errlog.CDCCorrection || got[0].Category != "bank" || got[1].Kind != errlog.CDCRejected || got[1].Category != "application" {
		t.Fatalf("entries %+v", got)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "LEAK") || strings.Contains(string(raw), "Bank Details") {
		t.Fatalf("CDC's words kept: %s", raw)
	}
}
