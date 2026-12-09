package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWalkBucketsRespectsSharedBudgets(t *testing.T) {
	t.Setenv("CGP_MAX_PER_MINUTE", "3")
	t.Setenv("CGP_IP_MAX_PER_MINUTE", "4")
	t.Setenv("CGP_GLOBAL_MAX_PER_MINUTE", "5")
	bs, err := walkBuckets("account", "egress")
	if err != nil || len(bs) != 3 {
		t.Fatal("shared budgets missing")
	}
	for i, rate := range []int{3, 4, 5} {
		if bs[i].RatePerMin != rate || bs[i].Burst != 1 {
			t.Fatal("configured pacing ignored")
		}
	}
	t.Setenv("CGP_MAX_PER_MINUTE", "invalid")
	if _, err := walkBuckets("account", "egress"); err == nil {
		t.Fatal("invalid budget silently accepted")
	}
}

func TestPrepareFixtureFiltersAndNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "source.json"), filepath.Join(dir, "target.json")
	raw := `{"test_ids":[{"cnic":"1111111111111","password":"synthetic"},{"cnic":"2222222222222","password":""}]}`
	if err := os.WriteFile(source, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := prepareFixture(source, target); err != nil || n != 1 {
		t.Fatalf("count=%d error=%v", n, err)
	}
	before, _ := os.ReadFile(target)
	var got fixture
	if json.Unmarshal(before, &got) != nil || len(got.IDs) != 1 || got.IDs[0].Password != "synthetic" {
		t.Fatal("registered fixture not preserved")
	}
	if _, err := prepareFixture(source, target); err == nil {
		t.Fatal("overwrote existing fixture")
	}
	after, _ := os.ReadFile(target)
	if string(after) != string(before) {
		t.Fatal("existing fixture changed")
	}
}

func TestPrepareFixtureRejectsInvalidBeforeCreating(t *testing.T) {
	for _, raw := range []string{`{`, `{"test_ids":[]}`, `{"test_ids":[{"cnic":"1111111111111","password":""}]}`, `{"test_ids":[{"cnic":"bad","password":"synthetic"}]}`, `{"test_ids":[{"cnic":"1111111111111","password":"synthetic"},{"cnic":"1111111111111","password":"synthetic"}]}`} {
		dir := t.TempDir()
		source, target := filepath.Join(dir, "source.json"), filepath.Join(dir, "target.json")
		os.WriteFile(source, []byte(raw), 0600)
		if _, err := prepareFixture(source, target); err == nil {
			t.Fatal("accepted invalid fixture")
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatal("created invalid fixture")
		}
	}
}
