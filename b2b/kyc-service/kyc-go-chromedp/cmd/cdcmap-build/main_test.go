package main

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// #469 (cross-gate audit fix 6): the builder run on an unchanged tree gives the
// pages the repo ships, byte for byte, twice in a row; page 50 is the reviewed file
// (no unreviewed step 1 to 3 or Sahulat presence shapes).
func TestBuildIsRepeatable(t *testing.T) {
	if err := os.Chdir("../.."); err != nil { // the module root, as the tool runs
		t.Fatal(err)
	}
	before, _ := pageJSON(mustPage(t, "50"))
	first, err := buildPages()
	if err != nil {
		t.Fatal(err)
	}
	second, err := buildPages()
	if err != nil {
		t.Fatal(err)
	}
	var drift []string
	ids := make([]string, 0, len(first))
	for id := range first {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		a, err := pageJSON(first[id])
		if err != nil {
			t.Fatal(err)
		}
		b, _ := pageJSON(second[id])
		if !bytes.Equal(a, b) {
			t.Errorf("page %s differs between two runs", id)
		}
		shipped, err := os.ReadFile(filepath.Join("internal/cdcmap/pages", id+".json"))
		if err != nil {
			t.Errorf("page %s: the builder makes a page the repo does not ship", id)
			continue
		}
		if !bytes.Equal(bytes.ReplaceAll(shipped, []byte("\r\n"), []byte("\n")), a) {
			drift = append(drift, id)
		}
	}
	if after, _ := pageJSON(mustPage(t, "50")); !bytes.Equal(before, after) {
		t.Error("the builder changed the process-wide baseline's page 50")
	}
	if len(drift) > 0 {
		t.Errorf("run on this tree the builder would rewrite pages %v", drift)
	}
}

func mustPage(t *testing.T, id string) cdcmap.Page {
	t.Helper()
	p, ok := cdcmap.Baseline().Page(id)
	if !ok {
		t.Fatalf("no page %s", id)
	}
	return p
}
