package cgp

import "testing"

func TestSessionBlob_Roundtrip(t *testing.T) {
	ora, inst := UnpackSessionBlob(PackSessionBlob("ORA123", "999"))
	if ora != "ORA123" || inst != "999" {
		t.Fatalf("roundtrip mismatch: %q %q", ora, inst)
	}
}

func TestSessionBlob_GarbageDegradesNeverCrashes(t *testing.T) {
	for _, bad := range []string{"", "not json", "[]", "null", "{", `{"ora":123}`} {
		ora, inst := UnpackSessionBlob(bad)
		if ora != "" || inst != "" {
			t.Errorf("garbage %q must degrade to empty, got %q %q", bad, ora, inst)
		}
	}
}
