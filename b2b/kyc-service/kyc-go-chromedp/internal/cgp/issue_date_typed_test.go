package cgp

import (
	"testing"
	"time"
)

func TestParseIssueDateTypedForms(t *testing.T) {
	now := time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"23102020": "23/10/2020", "20201023": "23/10/2020", "23.10.2020": "23/10/2020",
		"3.1.2019": "03/01/2019", "23/10/2020": "23/10/2020", "2020-10-23": "23/10/2020",
	} {
		got, err := ParseIssueDate(in, now)
		if err != nil || got != want {
			t.Fatalf("ParseIssueDate(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"32132020", "2310202", "23102030", "23-10-2020"} {
		if _, err := ParseIssueDate(bad, now); err == nil {
			t.Fatalf("ParseIssueDate(%q) accepted", bad)
		}
	}
}
