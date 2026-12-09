package api

import (
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-10-30: every path in the map is tested regularly. The dashboard
// lists every map page with when the daily walk last read it; a page no walk
// read in two days is flagged.
func TestMapCoverageFlagsPagesTheWalkDidNotRead(t *testing.T) {
	now := time.Date(2026, 10, 30, 22, 0, 0, 0, time.UTC)
	recent, old := now.Add(-3*time.Hour), now.Add(-72*time.Hour)
	m := cdcmap.Baseline()
	out := mapCoverage(m, []store.CDCPageCoverage{{Page: "52", LastWalk: &recent}, {Page: "55", LastWalk: &old, LastLive: &recent}}, now)
	if len(out) != len(m.PageIDs()) {
		t.Fatalf("%d rows for %d pages", len(out), len(m.PageIDs()))
	}
	by := map[string]map[string]any{}
	for _, row := range out {
		by[row["page"].(string)] = row
	}
	if by["52"]["walk_stale"] != false || by["55"]["walk_stale"] != true || by["63"]["walk_stale"] != true {
		t.Fatalf("stale flags: 52 %v, 55 %v, 63 %v", by["52"]["walk_stale"], by["55"]["walk_stale"], by["63"]["walk_stale"])
	}
	if by["67"]["address"] != "upload-cnic-front" || by["67"]["dialog"] != true || by["62"]["address"] != "cgp-asset-class" {
		t.Fatalf("addresses: %v %v", by["67"], by["62"])
	}
}

// Owner, 2026-11-02: a page the read-only walk cannot open says why, and every
// such reason names a page that is in the map. Pages the walk reads (login,
// sign-up step 1, reset, account type) carry no reason.
func TestMapCoverageExplainsPagesTheWalkCannotRead(t *testing.T) {
	m := cdcmap.Baseline()
	by := map[string]map[string]any{}
	for _, row := range mapCoverage(m, nil, time.Now()) {
		by[row["page"].(string)] = row
	}
	for page := range cdcmap.WalkCannotRead {
		if _, ok := by[page]; !ok {
			t.Fatalf("reason for page %s, which is not in the map", page)
		}
		if by[page]["walk_note"] == nil {
			t.Fatalf("page %s has no reason", page)
		}
	}
	for _, page := range []string{"9999", "63", "94", "113", "50", "62"} {
		if note, ok := by[page]["walk_note"]; ok {
			t.Fatalf("page %s is read by the walk but has a reason: %v", page, note)
		}
	}
}
