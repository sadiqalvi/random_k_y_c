package steps

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// 2009's page 50.4 as CDC drew it on 2026-11-23, verified (digits are fixtures).
const page504Verified = `<html><body><h2>Bank Account Verification</h2>
<input type="hidden" id="P50_RAAST_CHECK" name="P50_RAAST_CHECK" value="Y">
<input type="hidden" id="P50_RAAST_VERIFIED1" name="P50_RAAST_VERIFIED1" value="cgp/r/101/files/static/v692/tick_green.png">
<input type="text" id="P50_IBAN" name="P50_IBAN" value="PK78BAHL1127007800234001">
<textarea id="P50_IBAN_STATUS" name="P50_IBAN_STATUS">Your IBAN has been verified successfully. Click "Proceed to Next Step" to proceed.</textarea>
<script>var secret = "never sent";</script>
<p>Contact 4210112345671 or owner@example.test</p></body></html>`

type fakeReader map[string]string

func (f fakeReader) Get(_ context.Context, u string) (string, error) {
	for k, v := range f {
		if strings.Contains(u, k) {
			return v, nil
		}
	}
	return "<html><body>nothing</body></html>", nil
}

type fakeGemini struct {
	got      []repair.AuditPage
	findings []repair.AuditFinding
}

func (g *fakeGemini) AuditPages(_ context.Context, p []repair.AuditPage) ([]repair.AuditFinding, error) {
	g.got = p
	return g.findings, nil
}

type fakeDeepSeek struct{ calls int }

func (d *fakeDeepSeek) ProposeFix(_ context.Context, f repair.AuditFinding, _ map[string]string, reader string) (repair.FixProposal, error) {
	d.calls++
	return repair.FixProposal{Where: "internal/cgp/identity.go ParseIdentityState", Change: "read P50_RAAST_CHECK", Code: "// sketch", Test: "TestX", Protect: "I6"}, nil
}

type fakePR struct{ prs []autorepair.PullRequest }

func (p *fakePR) OpenPR(_ context.Context, pr autorepair.PullRequest) (string, error) {
	p.prs = append(p.prs, pr)
	return "https://example.test/pr/1", nil
}

// Owner, 2026-11-23: Gemini reads one test account whole each night, in turn,
// next to pyPSX's reading; its findings are kept, emailed, and DeepSeek's
// proposals go to a held record, never into the code.
func TestPageAuditReadsTheWholePageAndHoldsTheProposals(t *testing.T) {
	ctx := context.Background()
	c := cgp.IdentityContext{CNIC: "4210100002009", Instance: "123", AccountType: "ASN"}
	pages := readAuditPages(ctx, fakeReader{"p50_current_step=4": page504Verified}, c, []string{"iban_this_cnic (own): accepted, verdict verified; CDC: "})
	var p504 repair.AuditPage
	for _, p := range pages {
		if p.Page == "50.4" {
			p504 = p
		}
	}
	if !strings.Contains(p504.Text, "Your IBAN has been verified successfully") || p504.Items["P50_RAAST_CHECK"] != "Y" || !strings.Contains(p504.Items["P50_RAAST_VERIFIED1"], "tick_green") {
		t.Fatalf("page 50.4 as Gemini reads it: %+v", p504)
	}
	if strings.Contains(p504.Text, "never sent") || strings.Contains(p504.Text, "4210112345671") || strings.Contains(p504.Text, "owner@example.test") || strings.Contains(p504.Items["P50_IBAN"], "1127007800234001") {
		t.Fatalf("scripts, digits and emails must not reach Gemini: %q %q", p504.Text, p504.Items["P50_IBAN"])
	}
	if !strings.HasPrefix(p504.PyPSX["iban"], "verified") || len(p504.Events) != 1 {
		t.Fatalf("pyPSX's reading and tonight's events go with the page: %+v", p504.PyPSX)
	}

	st := store.NewMemory()
	night := &responseNight{}
	g := &fakeGemini{findings: []repair.AuditFinding{
		{ID: p504.ID, Kind: "missed_signal", Field: "iban", PageSays: "Your IBAN has been verified successfully.", PyPSX: "unknown", Summary: "The words say verified."},
		{ID: p504.ID, Kind: "new_message", Field: "other", PageSays: "Bank Account Verification", Summary: "a"},
		{ID: p504.ID, Kind: "new_message", Field: "other", PageSays: "Proceed to Next Step", Summary: "b"},
		{ID: p504.ID, Kind: "new_message", Field: "other", PageSays: "Click", Summary: "c"},
	}}
	d, pr := &fakeDeepSeek{}, &fakePR{}
	now := time.Date(2026, 11, 23, 23, 30, 0, 0, time.UTC)
	got := pageAudit(ctx, st, g, d, pr, pages, responseAccount{Fingerprint: "fp2009", Label: "iban-pending", AccountType: "ASN"}, night, now)
	if len(got) != 4 || d.calls != 3 {
		t.Fatalf("findings %d, DeepSeek calls %d (three a night at most)", len(got), d.calls)
	}
	if len(pr.prs) != 1 || !pr.prs[0].Draft || pr.prs[0].Branch != "kyc/agent-audit-2026-11-24-iban-pending" {
		t.Fatalf("one held record: %+v", pr.prs)
	}
	for path, body := range pr.prs[0].Files {
		if !strings.HasPrefix(path, "b2b/kyc-service/kyc-go-chromedp/docs/cdc-repairs/audit-") || !strings.Contains(string(body), "P50_RAAST_CHECK") || !strings.Contains(string(body), "nothing was changed") {
			t.Fatalf("record %s: %s", path, body)
		}
	}
	rows, _ := st.CDCResponsesSince(ctx, time.Time{}, 0)
	findings := 0
	for _, r := range rows {
		if r.Outcome == store.ResponseFinding && r.Check == "audit_iban" && r.Verdict == "missed_signal" {
			findings++
		}
	}
	if findings != 1 {
		t.Fatalf("the finding is kept with the night's answers: %+v", rows)
	}
	subject, text, send := responseNightEmail(*night)
	if !send || !strings.Contains(subject, "page audit") || !strings.Contains(text, "Your IBAN has been verified successfully") || !strings.Contains(text, "https://example.test/pr/1") {
		t.Fatalf("email %q %q", subject, text)
	}

	// No finding: no record, nothing to email from the audit.
	pr2 := &fakePR{}
	pageAudit(ctx, st, &fakeGemini{}, d, pr2, pages, responseAccount{Fingerprint: "fp", Label: "x"}, &responseNight{}, now)
	if len(pr2.prs) != 0 {
		t.Fatal("no record without a finding")
	}
}

// Every account in turn: n nights cover n accounts, one a night, and only the
// marked account is audited (off stops it).
func TestPageAuditTakesEachAccountInTurn(t *testing.T) {
	seen := map[int]bool{}
	start := time.Date(2026, 11, 24, 4, 0, 0, 0, karachi())
	for d := 0; d < 7; d++ {
		seen[pageAuditIndex(start.AddDate(0, 0, d), 7)] = true
	}
	if len(seen) != 7 {
		t.Fatalf("seven nights must cover seven accounts: %v", seen)
	}
	ctx := withPageAudit(context.Background(), 2)
	if !pageAuditWanted(ctx, 2) || pageAuditWanted(ctx, 1) || pageAuditWanted(context.Background(), 2) {
		t.Fatal("only tonight's account")
	}
	t.Setenv("KYC_CDC_PAGE_AUDIT", "off")
	if pageAuditWanted(ctx, 2) {
		t.Fatal("off stops it")
	}
}
