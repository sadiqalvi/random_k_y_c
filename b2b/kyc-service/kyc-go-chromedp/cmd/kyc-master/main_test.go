package main

import (
	"testing"
)

// Every test the fix ledger names exists (owner, 2026-11-21: "how to make sure
// each of these fix works the next time"). A renamed or deleted test would make a
// fix's proof disappear without anyone noticing; this fails CI instead.
func TestLedgerTestsExist(t *testing.T) {
	names, err := LedgerTests(LedgerFiles("../../docs")...)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) < 50 {
		t.Fatalf("the ledger names only %d tests", len(names))
	}
	pkgs, err := readPackages("../..")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, p := range pkgs {
		for _, f := range p.Funcs {
			if f.Test {
				have[f.Name] = true
			}
		}
	}
	for _, n := range names {
		if !have[n] {
			t.Errorf("the ledger names %s, which no test file has: rename it in docs/KYC_MASTER.md (or KYC_MASTER_FIXED.md) too", n)
		}
	}
}

// The generator runs on this module (the pre-live gate runs it with -check).
func TestGenerateCoversEveryPart(t *testing.T) {
	files, err := Generate("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"FUNCTIONS.md", "TESTS.md", "WORKERS.md", "ERRORS.md", "CDC_MAP.md"} {
		if len(files[name]) < 1000 {
			t.Errorf("%s is %d bytes", name, len(files[name]))
		}
	}
}
