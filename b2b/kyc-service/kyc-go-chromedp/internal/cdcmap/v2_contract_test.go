package cdcmap_test

import (
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap/contracts"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// TestCDCMapV2Contract is the gate of cdc-map-v2-state-contract.md §6, as
// corrected by overhaul ERRATA E8/D6 (contracts beside the map) and E18 (page 87
// and the corrected page 50 items):
//  1. every action: the map's 35, the eight it does not hold, and page 87;
//  2. no action without a proof, for every account type it runs on;
//  3. every item a proof reads is a field of its page, with a recorded shape on
//     the sub-step it is read on;
//  4. the Sahulat and Normal income lists are non-empty and disjoint (E11: one item,
//     two lists).
func TestCDCMapV2Contract(t *testing.T) {
	snap, set := cdcmap.Baseline(), contracts.Baseline()

	mapped := 0
	for _, id := range snap.PageIDs() {
		p, _ := snap.Page(id)
		mapped += len(p.Actions)
	}
	if mapped != 35 {
		t.Errorf("the map holds %d actions; 35 when the contracts were written (2026-11-26): a new action needs its contract", mapped)
	}
	if missing := set.Uncovered(snap); len(missing) != 0 {
		t.Errorf("map actions without a contract: %v", missing)
	}
	unmapped := [][2]string{{"9999", "LOGIN"}, {"1", "create_profile"}, {"139", "start"}, {"56", "upload_attach"}, {"56", "upload_commit"}, {"56", "upload_delete"}, {"56", "Save_as_Draft"}, {"56", "submit_asset_class"}}
	for _, pa := range unmapped {
		if a, ok := set.Action(pa[0], pa[1]); !ok || a.Source != contracts.SourceGo {
			t.Errorf("unmapped action %s/%s: %+v", pa[0], pa[1], a)
		}
	}
	if f, ok := set.File("87"); !ok || !f.OffMap || len(f.Actions) == 0 {
		t.Errorf("page 87: %+v", f)
	}
	total := 0
	for _, id := range set.Pages() {
		f, _ := set.File(id)
		for key, a := range f.Actions {
			total++
			for _, acct := range a.AccountTypes {
				if len(a.Proof[acct].AllOf) == 0 {
					t.Errorf("%s/%s has no proof for %s", id, key, acct)
				}
			}
			if a.Source == contracts.SourceMap {
				p, _ := snap.Page(id)
				if m := p.Actions[key]; m.Redirect && len(a.Proof) == 0 {
					t.Errorf("%s/%s: redirect-only", id, key)
				}
			}
		}
	}
	if total != 35+8+1 {
		t.Errorf("%d contracts, want 44 (35 + 8 + page 87)", total)
	}
	if err := set.CheckAgainst(snap); err != nil {
		t.Error(err)
	}

	asn, ok1 := reference.ItemOptionsFor("P54_GROSS_ANNUAL_INCOME", "ASN")
	nor, ok2 := reference.ItemOptionsFor("P54_GROSS_ANNUAL_INCOME", "NOR")
	if !ok1 || !ok2 || len(asn) == 0 || len(nor) == 0 {
		t.Fatalf("income lists: %d Sahulat, %d Normal", len(asn), len(nor))
	}
	codes := map[string]bool{}
	for _, o := range asn {
		codes[o.Value] = true
	}
	for _, o := range nor {
		if codes[o.Value] {
			t.Errorf("income code %s is on both lists", o.Value)
		}
	}
}
