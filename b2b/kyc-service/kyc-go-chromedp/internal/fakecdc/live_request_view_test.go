package fakecdc

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"
)

// The live capture of page 62's request view (owner approval Q8, 2026-11-30): kept
// masked, and the protected request is recorded as CDC drew it (hidden while the
// broker request is pending).
func TestLiveRequestViewFixture(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/live/page62_request_view_pending_2026-11-30.json")
	if err != nil {
		t.Fatal(err)
	}
	// What CDC drew (home, page 62, the stored words), read_at dates aside.
	var parts map[string]json.RawMessage
	_ = json.Unmarshal(raw, &parts)
	for _, k := range []string{"home", "page62", "stored"} {
		cdc := regexp.MustCompile(`"read_at": "[^"]*"`).ReplaceAll(parts[k], nil)
		if m := regexp.MustCompile(`\d{4,}|@\w|(?i)PK\d{2}[A-Z]{4}`).Find(cdc); m != nil {
			t.Fatalf("%s not masked: %q", k, m)
		}
	}
	var f struct {
		Page62 struct {
			Buttons []struct {
				Request string `json:"request"`
				Shown   bool   `json:"shown"`
			} `json:"buttons"`
		} `json:"page62"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range f.Page62.Buttons {
		if b.Request == "Submit_Update" {
			found = true
			if b.Shown {
				t.Fatal("Submit_Update recorded as shown")
			}
		}
	}
	if !found {
		t.Fatal("Submit_Update not recorded")
	}
}
