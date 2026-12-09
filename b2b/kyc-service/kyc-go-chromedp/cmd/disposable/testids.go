package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// TestID is one throwaway CDC login used by the disposable app's self-tests. The
// password is held only in this process and only ever handed to the CGP login form
// in the headless browser — never returned to the browser UI, queued, or logged.
type TestID struct {
	Label    string `json:"label"`
	CNIC     string `json:"cnic"`
	Password string `json:"password"`
	Note     string `json:"note"`
}

type testIDFile struct {
	TestIDs []TestID `json:"test_ids"`
}

// loadTestIDs reads the local fixtures file (testdata/test_ids.json by default).
func loadTestIDs(path string) ([]TestID, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("test ids: %w", err)
	}
	var f testIDFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("test ids: %w", err)
	}
	for i := range f.TestIDs {
		f.TestIDs[i].CNIC = cgp.Digits(f.TestIDs[i].CNIC)
	}
	return f.TestIDs, nil
}

// find returns the test id for a CNIC (digits-normalised), or false.
func find(ids []TestID, cnic string) (TestID, bool) {
	want := cgp.Digits(cnic)
	for _, id := range ids {
		if id.CNIC == want {
			return id, true
		}
	}
	return TestID{}, false
}

// safe returns a copy without the password, for anything shown to the UI/logs.
func (t TestID) safe() map[string]string {
	return map[string]string{
		"label":     t.Label,
		"cnic":      t.CNIC,
		"cnic_mask": maskCNIC(t.CNIC),
		"note":      t.Note,
	}
}

func maskCNIC(cnic string) string {
	if len(cnic) < 5 {
		return "*****"
	}
	return cnic[:3] + strings.Repeat("*", len(cnic)-5) + cnic[len(cnic)-2:]
}
