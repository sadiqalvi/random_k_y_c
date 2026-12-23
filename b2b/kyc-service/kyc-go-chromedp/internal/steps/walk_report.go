package steps

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap/contracts"
)

// WalkReportMax caps the nightly report sent as a ping's body (Healthchecks.io
// keeps up to 100 kB of a body and shows it in the check's Events tab; owner,
// 2026-11-28: 64 kB, well under it). heartbeat.MaxBody is the same number.
const WalkReportMax = 64_000

// counts is the tally's pages read, map changes, and the v2 proof items missing.
func (t *walkTally) counts() (pages, changes, proofMissing int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.changes {
		if c.Kind == contracts.ProofItemMissing {
			proofMissing++
		} else {
			changes++
		}
	}
	return len(t.pages), changes, proofMissing
}

// walkSummary is the night's report for the watchdog (Healthchecks.io's Events
// tab, owner 2026-11-28): status, time, duration, map, budget; one line per
// account; the response checks by verdict; the page audit; the skipped
// accounts and their next try. Counts and fixed words only: every free text
// (labels, the error) goes through cdcmap.MaskText, and the whole body through
// scrubPII, so no CNIC, phone, IBAN, email or password reaches the watchdog.
// It is sent at the same ping points as before (heartbeat package doc): no
// extra ping, so Healthchecks' 5 pings a minute is never near.
func walkSummary(status string, started time.Time, reports []WalkReport, out walkOutcome, exhausted []string, err error) string {
	var b strings.Builder
	now := time.Now()
	fmt.Fprintf(&b, "walk %s at %s\n", status, now.In(pakistanTime()).Format("2006-01-02 15:04 MST"))
	if !started.IsZero() && now.After(started) {
		fmt.Fprintf(&b, "duration: %s of the %s budget\n", now.Sub(started).Round(time.Second), WalkBudget)
	}
	if out.MapVersion != "" {
		fmt.Fprintf(&b, "map: %s\n", cdcmap.MaskText(out.MapVersion))
	}
	fmt.Fprintf(&b, "accounts walked: %d\n", len(reports))
	if len(out.Paused) > 0 { // on purpose, so not a failure (known-issues #558)
		names := make([]string, len(out.Paused))
		for i, p := range out.Paused {
			names[i] = mask(p)
		}
		fmt.Fprintf(&b, "paused by the owner, not walked: %s\n", strings.Join(names, ", "))
	}
	if len(reports) > 0 || len(out.Skipped) > 0 {
		b.WriteString("\n#  label | stage | status | pages | hub_forward | proof_item_missing | changes\n")
	}
	row := 0
	for _, r := range reports {
		row++
		fwd := r.Forward
		if fwd == "" && r.Correction != "" {
			// A Discrepant profile's hub: the correction path (walk_correction.go).
			fwd = "submit_update:" + r.Correction
		}
		if fwd == "" {
			fwd = "-"
		}
		fmt.Fprintf(&b, "%d. %s | %s | OK | %d | %s | %d | %d\n", row, mask(r.Label), mask(dash(r.Stage)), r.Pages, mask(fwd), r.ProofMissing, r.Changes)
	}
	for _, s := range out.Skipped {
		row++
		st := "PARTIAL_ERROR"
		if s.LoginFailed {
			st = "LOGIN_FAILED"
		}
		fmt.Fprintf(&b, "%d. %s | %s | %s | - | - | - | -\n", row, mask(s.Label), mask(dash(s.Stage)), st)
	}
	if n := out.Night; n != nil && (n.Checked > 0 || n.Audited) {
		fmt.Fprintf(&b, "\nresponse checks: %d answers\n", n.Checked)
		checks := make([]string, 0, len(n.Wordings))
		for c := range n.Wordings {
			checks = append(checks, c)
		}
		sort.Strings(checks)
		for _, c := range checks {
			w := n.Wordings[c]
			kinds := make([]string, 0, len(w))
			for k := range w {
				kinds = append(kinds, k)
			}
			sort.Strings(kinds)
			parts := make([]string, 0, len(kinds))
			for _, k := range kinds {
				parts = append(parts, fmt.Sprintf("%s %d", k, w[k]))
			}
			fmt.Fprintf(&b, "  %s: %s\n", mask(c), strings.Join(parts, ", "))
		}
		if n.Audited {
			fmt.Fprintf(&b, "page_audit: %s, %d findings\n", mask(n.AuditAccount), n.AuditFindings)
		}
	}
	// An account whose tries are used up today is not tried again: it is named
	// only on the "tries used up" line (2026-11-30: the heartbeat said both of the
	// same account, "tried again at 05:30" and "tries used up today").
	used := map[string]bool{}
	for _, e := range exhausted {
		used[e] = true
	}
	labels := make([]string, 0, len(out.Skipped))
	for _, s := range out.Skipped {
		if !used[s.Label] {
			labels = append(labels, mask(s.Label))
		}
	}
	if len(labels) > 0 {
		at := offPeak(started.Add(accountRetryAfter))
		if started.IsZero() {
			at = offPeak(now.Add(accountRetryAfter))
		}
		fmt.Fprintf(&b, "\nskipped, tried again at %s (in %s, off DeepSeek's peak): %s\n", at.In(pakistanTime()).Format("15:04 MST"), accountRetryAfter, strings.Join(labels, ", "))
	}
	if len(exhausted) > 0 {
		masked := make([]string, len(exhausted))
		for i, e := range exhausted {
			masked[i] = mask(e)
		}
		fmt.Fprintf(&b, "tries used up today: %s\n", strings.Join(masked, ", "))
	}
	if err != nil {
		fmt.Fprintf(&b, "stopped: %s\n", stopReason(err))
	}
	return capReport(scrubPII(b.String()), WalkReportMax)
}

// mask scrubs a value (an IBAN and an email whole, first) and then masks it as
// CDC's words are masked (cdcmap.MaskText: no run of 4 or more digits, no email).
func mask(s string) string { return cdcmap.MaskText(scrubPII(s)) }

// stopReason is why the walk stopped, only when it is plain words: the walk's own
// errors are fixed messages ("CDC portal unavailable", "context deadline
// exceeded"). Anything with a digit or a symbol could hold a value a pattern
// cannot know (a password), so it is not sent; the worker's log has it.
var plainReason = regexp.MustCompile(`^[A-Za-z' ,.:()/-]{1,200}$`)

func stopReason(err error) string {
	s := strings.TrimSpace(err.Error())
	if plainReason.MatchString(s) {
		return s
	}
	return "an error whose words are not sent here (docker logs kyc-worker has it)"
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// scrubPII is the last pass over the whole report: an email, a run of 5 or more
// digits (a CNIC, phone or account; the report's own numbers are counts, dates
// and times, never 5 digits), and a Pakistani IBAN never pass, whatever a label
// or an error held.
var (
	scrubEmail  = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)
	scrubIBAN   = regexp.MustCompile(`(?i)\bPK\d{2}[A-Z0-9]{4}[0-9 ]{8,}`)
	scrubDigits = regexp.MustCompile(`\d{5,}`)
)

func scrubPII(s string) string {
	s = scrubEmail.ReplaceAllString(s, "<email>")
	s = scrubIBAN.ReplaceAllString(s, "<iban>")
	return scrubDigits.ReplaceAllString(s, "<n>")
}

// capReport keeps the report under max bytes, cut at a line, with a last line
// saying so.
func capReport(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const note = "\n(report cut at 64 kB)\n"
	cut := s[:max-len(note)]
	if i := strings.LastIndexByte(cut, '\n'); i > 0 {
		cut = cut[:i]
	}
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + note
}
