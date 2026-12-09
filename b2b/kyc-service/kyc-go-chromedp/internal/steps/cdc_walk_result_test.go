package steps

import (
	"encoding/json"
	"errors"
	"testing"
)

// A walk that fails at login has read no page. Its saved result must still carry
// lists: "pages": null blanked the admin KYC page (2026-11-12).
func TestWalkResultJSON_FailedLoginHasEmptyLists(t *testing.T) {
	raw := walkResultJSON("v1", &walkTally{}, walkResult{}, errors.New("CDC walk login unavailable"))
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"pages", "changes"} {
		if _, ok := out[k].([]any); !ok {
			t.Fatalf("%s = %v, want a list", k, out[k])
		}
	}
	if out["ok"] != false || out["error"] != "CDC walk login unavailable" {
		t.Fatalf("ok/error = %v/%v", out["ok"], out["error"])
	}
}
