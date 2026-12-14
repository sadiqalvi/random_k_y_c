package store

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
)

// A status or remark saved with CDC's HTML codes by the reader before 2026-12-14 loads as
// a person reads it (b4931fa1: "Validated&#x2F; Approved"), so partners, the hosted page and
// the comparison with the next reading (eventmail's "status changed") see the same words.
func TestPostgres_CDCWordsDecodedOnLoad(t *testing.T) {
	p := pgForTest(t)
	ctx := context.Background()
	tenant := "pgtest-" + NewID()[:8]
	a, err := p.CreateApplication(ctx, Application{Tenant: tenant, CNIC: "42101" + time.Now().Format("150405") + "41", Status: string(ledger.Completed)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(ctx, `UPDATE kyc_applications SET cdc_status=$2, cdc_remarks=$3, broker_request_status=$4, broker_request_remarks=$5 WHERE id=$1`,
		a.ID, "Validated&#x2F; Approved", "Father&#x27;s name", "Approval Pending at Intermediary", "R&D &amp; ops"); err != nil {
		t.Fatal(err)
	}
	got, err := p.GetApplication(ctx, tenant, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CDCStatus != "Validated/ Approved" || got.CDCRemarks != "Father's name" ||
		got.BrokerRequestStatus != "Approval Pending at Intermediary" || got.BrokerRequestRemarks != "R&D & ops" {
		t.Fatalf("loaded %q / %q / %q / %q", got.CDCStatus, got.CDCRemarks, got.BrokerRequestStatus, got.BrokerRequestRemarks)
	}
}

func TestCDCWords(t *testing.T) {
	for in, want := range map[string]string{
		"Validated&#x2F; Approved": "Validated/ Approved",
		"Account Opened":           "Account Opened",
		"R&D":                      "R&D",
		"":                         "",
	} {
		if got := cdcWords(in); got != want {
			t.Errorf("cdcWords(%q) = %q, want %q", in, got, want)
		}
	}
}
