package store

import (
	"context"
	"testing"
)

func TestMergePortalFacts_NadraWriteOnce(t *testing.T) {
	stored := map[string]any{
		"nadra": map[string]any{"account_type": "ASN", "full_name": "A"},
	}
	merged := MergePortalFacts(stored, map[string]any{
		"nadra": map[string]any{"account_type": "ASN", "full_name": "B"},
	})
	n := merged["nadra"].(map[string]any)
	if n["full_name"] != "A" {
		t.Fatalf("same-type nadra must be write-once, got %v", n)
	}
	merged = MergePortalFacts(stored, map[string]any{
		"nadra": map[string]any{"account_type": "NOR", "full_name": "C"},
	})
	n = merged["nadra"].(map[string]any)
	if n["full_name"] != "C" {
		t.Fatalf("type switch should replace nadra, got %v", n)
	}
}

func TestNadraCacheUsable(t *testing.T) {
	facts := map[string]any{
		"account_type": "ASN",
		"nadra":        map[string]any{"account_type": "ASN", "full_name": "X"},
	}
	if _, ok := NadraCacheUsable(facts, "ASN"); !ok {
		t.Fatal("expected usable")
	}
	if _, ok := NadraCacheUsable(facts, "NOR"); ok {
		t.Fatal("type mismatch must miss")
	}
}

func TestMemoryPortalFacts(t *testing.T) {
	m := NewMemory()
	a, err := m.CreateApplication(context.Background(), Application{Tenant: "t1", CNIC: "4210100000011"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := m.MergeAndStorePortalFacts(context.Background(), "t1", a.ID, map[string]any{
		"nadra": map[string]any{"account_type": "ASN", "full_name": "Ada"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) == "{}" {
		t.Fatal("expected facts stored")
	}
	got, err := m.GetPortalFacts(context.Background(), "t1", a.ID)
	if err != nil || !containsBytes(got, []byte("Ada")) {
		t.Fatalf("get = %s err=%v", got, err)
	}
}

func containsBytes(b, sub []byte) bool {
	return stringIndex(string(b), string(sub)) >= 0
}

func stringIndex(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
