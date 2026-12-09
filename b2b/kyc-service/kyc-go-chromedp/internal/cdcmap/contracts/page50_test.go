package contracts

import (
	"reflect"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

func TestShippedContractsMatchTheMap(t *testing.T) {
	if err := Baseline().CheckAgainst(cdcmap.Baseline()); err != nil {
		t.Fatal(err)
	}
}

// ERRATA E1/D5: Sahulat step 1 is proven only by CDC moving on; Normal also needs
// the date locked (P50_BIO_CHECK_NADRA_TABLE = disabled) and the liveness flag
// (P50_NADRA_VERIFIED_1 = Y). The specs had the two items swapped.
func TestPage50Step1ContractIsD5(t *testing.T) {
	a, ok := Baseline().Action("50", "next")
	if !ok || a.Request != "Proceed_Biometric" || !reflect.DeepEqual(a.Alternatives, []string{"BIO_Next"}) {
		t.Fatalf("next: %+v", a)
	}
	asn := a.Proof[Sahulat].AllOf
	if len(asn) != 1 || asn[0].Mode != ModeStepAdvanced || asn[0].FromStep != "50.1" {
		t.Fatalf("Sahulat step 1: %+v", asn)
	}
	got := map[string]Check{}
	for _, c := range a.Proof[Normal].AllOf {
		got[c.Name] = c
	}
	if len(got) != 3 || got["step_advanced"].Mode != ModeStepAdvanced ||
		got["date_locked"].Item != "P50_BIO_CHECK_NADRA_TABLE" || !reflect.DeepEqual(got["date_locked"].ExpectedValues, []string{"disabled"}) ||
		got["liveness_done"].Item != "P50_NADRA_VERIFIED_1" || !reflect.DeepEqual(got["liveness_done"].ExpectedValues, []string{"Y"}) {
		t.Fatalf("Normal step 1: %+v", got)
	}
}

// ERRATA E2/D4: P50_RAAST_CHECK = Y proves the IBAN; N is pending and never
// blocks the submit; the press needs CDC's bank name first.
func TestPage50IBANContractIsD4(t *testing.T) {
	a, _ := Baseline().Action("50", "verify_iban")
	for _, acct := range []string{Sahulat, Normal} {
		p := a.Proof[acct]
		if len(p.AllOf) != 1 || p.AllOf[0].Item != "P50_RAAST_CHECK" || p.AllOf[0].ReadStep != "50.4" || !reflect.DeepEqual(p.AllOf[0].ExpectedValues, []string{"Y"}) {
			t.Fatalf("%s proof: %+v", acct, p.AllOf)
		}
		if p.Async == nil || p.Async.PendingWhen != "N" || p.Async.BlocksSubmit || p.Async.PendingState != "IBAN_PENDING" {
			t.Fatalf("%s async: %+v", acct, p.Async)
		}
	}
	bank := false
	for _, pre := range a.Preconditions {
		bank = bank || pre.Type == PreItemNonEmpty && pre.Item == "P50_BANK_NAME" && pre.ReadStep == "50.4"
	}
	if !bank {
		t.Fatalf("no bank-name precondition: %+v", a.Preconditions)
	}
	if a.Next == nil || !reflect.DeepEqual(a.Next.OnPending, []string{"52.1"}) {
		t.Fatalf("pending does not go on: %+v", a.Next)
	}
}
