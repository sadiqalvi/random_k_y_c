package steps

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/pypsx/kyc-go-chromedp/internal/heartbeat"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The night's report on the watchdog (owner, 2026-11-28): every part the owner
// asked for is there, it stays under 64 kB however many accounts, and no CNIC,
// phone, IBAN, email or password survives, even when a label or CDC's error
// carries one. Values below are made up.
func TestWalkReportIsMaskedAndBounded(t *testing.T) {
	pii := []string{"4210112345671", "42101-1234567-1", "03001234567", "+923001234567", "PK36MEZN0000001123456702", "someone@example.com", "S3cret!pass"}
	started := time.Now().Add(-47 * time.Minute)
	reports := []WalkReport{
		{Label: "form-saved", Stage: "form_saved", Forward: "hub_disabled", Pages: 23, Changes: 2, ProofMissing: 1, HubMissing: 1},
		{Label: "phone-03001234567", Stage: "submitted", Forward: "", Pages: 9},
	}
	night := &responseNight{Checked: 5, Audited: true, AuditAccount: "someone@example.com", AuditFindings: 2,
		Wordings: map[string]map[string]int{"iban_wrong": {store.WordingSame: 2}, "email_taken": {store.WordingFirst: 1, store.WordingChanged: 1}, "page_audit": {store.WordingSame: 1}}}
	out := walkOutcome{MapVersion: "v41", Night: night, Paused: []string{"request-sent-needs-fix", "phone-03001234567"}, Skipped: []walkIdentityRef{
		{Label: "cnic-4210112345671", LoginFailed: true, Stage: "registered"},
		{Label: "iban-pending", Stage: "iban_pending"},
	}}
	body := walkSummary("COMPLETED", started, reports, out, []string{"PK36MEZN0000001123456702"}, errors.New("login 42101-1234567-1 with S3cret!pass for someone@example.com refused"))
	t.Logf("report (%d bytes):\n%s", len(body), body)

	for _, want := range []string{
		"walk COMPLETED at ", "duration: 47m", "budget", "map: v41", "accounts walked: 2", "paused by the owner, not walked: request-sent-needs-fix, ",
		"label | stage | status | pages | hub_forward | proof_item_missing | changes",
		"1. form-saved | form_saved | OK | 23 | hub_disabled | 1 | 2",
		"| submitted | OK | 9 | - | 0 | 0",
		"| registered | LOGIN_FAILED |", "4. iban-pending | iban_pending | PARTIAL_ERROR |",
		"response checks: 5 answers", "email_taken: changed 1, first 1", "iban_wrong: same 2",
		"page_audit: <email>, 2 findings", "skipped, tried again at ", "tries used up today: ", "stopped: ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	for _, p := range pii {
		if strings.Contains(body, p) {
			t.Errorf("report carries %q", p)
		}
	}
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`\d{5,}`), regexp.MustCompile(`@\w`), regexp.MustCompile(`(?i)PK\d{2}[A-Z]{4}`)} {
		if m := re.FindString(body); m != "" {
			t.Errorf("report matches %s: %q", re, m)
		}
	}

	// However many accounts, the body stays under 64 kB, cut at a line, valid UTF-8,
	// and the heartbeat client's own cap never cuts it again.
	many := make([]WalkReport, 5000)
	for i := range many {
		many[i] = WalkReport{Label: fmt.Sprintf("account-ünï-%d", i), Stage: "form_saved", Pages: 30}
	}
	big := walkSummary("COMPLETED", started, many, walkOutcome{}, nil, nil)
	if len(big) > WalkReportMax || WalkReportMax > heartbeat.MaxBody || !utf8.ValidString(big) || !strings.HasSuffix(big, "(report cut at 64 kB)\n") {
		t.Fatalf("big report: %d bytes (max %d, heartbeat %d), valid %v, tail %q", len(big), WalkReportMax, heartbeat.MaxBody, utf8.ValidString(big), big[len(big)-40:])
	}
}

// The heartbeat (2026-11-30): an account whose tries are used up was also listed as
// "tried again at", which the worker never does. It is now on one line only.
func TestWalkReportUsedUpIsNotRetried(t *testing.T) {
	out := walkOutcome{Skipped: []walkIdentityRef{{Label: "form-saved", LoginFailed: true}, {Label: "iban-pending"}}}
	body := walkSummary("COMPLETED", time.Now(), nil, out, []string{"form-saved"}, nil)
	retry, used := "", ""
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "skipped, tried again at ") {
			retry = line
		}
		if strings.HasPrefix(line, "tries used up today: ") {
			used = line
		}
	}
	if strings.Contains(retry, "form-saved") || !strings.Contains(retry, "iban-pending") || !strings.Contains(used, "form-saved") {
		t.Fatalf("retry %q, used up %q", retry, used)
	}
	// Every skipped account used up: no retry line at all.
	body = walkSummary("COMPLETED", time.Now(), nil, walkOutcome{Skipped: []walkIdentityRef{{Label: "form-saved"}}}, []string{"form-saved"}, nil)
	if strings.Contains(body, "tried again at") || !strings.Contains(body, "tries used up today: form-saved") {
		t.Fatalf("all used up:\n%s", body)
	}
}
