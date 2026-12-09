package steps

// The nightly page audit (owner, 2026-11-23: "use gemini to actually run through
// the nightly run 1 id per day at least ... gemini will read the whole page, it
// will be able to tell that verified is written there, and then tell deepseek to
// adjust the code so that this side or this thing is also checked ... over the
// course of the week gemini will have successfully completed all of the test
// ids ... make sure gemini is also using read and write capabilities").
//
// Each night one test account, in turn (the Karachi day number modulo the number
// of accounts walked), is read whole after its response checks, in the same
// signed-in session. So Gemini sees the pages after tonight's writes, with
// what was sent and CDC's answers. The pages: CDC's home and page 50's four steps.
// Each goes to Gemini as its visible text and CDC's own items (digits and emails
// masked), next to what pyPSX read from that page (cgp.ParseIdentityState,
// cgp.ParseHome). Gemini names every disagreement and quotes the page
// (repair.AuditPages drops a finding that does not quote it). Each finding is
// kept with the night's answers (check audit_<field>, outcome finding), goes into
// the owner's email, and DeepSeek proposes the change to pyPSX's reader for it
// (repair.ProposeFix). The proposal is a record in a held pull request
// (docs/cdc-repairs/audit-*.md) for a person to review; nothing in the code
// changes by itself. KYC_CDC_PAGE_AUDIT=off stops it; it needs the Gemini key
// (free tier), and DeepSeek's key and approval for the proposals.

import (
	"context"
	"fmt"
	"html"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type pageAuditKey struct{}

// withPageAudit marks which account (its index in tonight's walk) is audited.
func withPageAudit(ctx context.Context, index int) context.Context {
	return context.WithValue(ctx, pageAuditKey{}, index)
}

// pageAuditIndex is tonight's account: every account once in n nights.
func pageAuditIndex(now time.Time, n int) int {
	if n <= 0 {
		return -1
	}
	t := now.In(karachi())
	day := int(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400)
	return day % n
}

func karachi() *time.Location {
	if loc, err := time.LoadLocation("Asia/Karachi"); err == nil {
		return loc
	}
	return time.FixedZone("PKT", 5*3600)
}

func pageAuditWanted(ctx context.Context, index int) bool {
	i, ok := ctx.Value(pageAuditKey{}).(int)
	return ok && i == index && os.Getenv("KYC_CDC_PAGE_AUDIT") != "off"
}

// auditModels are the page audit's two models: Gemini reads, DeepSeek proposes.
type auditModels interface {
	AuditPages(context.Context, []repair.AuditPage) ([]repair.AuditFinding, error)
}
type fixModel interface {
	ProposeFix(context.Context, repair.AuditFinding, map[string]string, string) (repair.FixProposal, error)
}

// pageReader reads one CDC page as HTML in the signed-in session.
type pageReader interface {
	Get(ctx context.Context, rawURL string) (string, error)
}

// auditReaders: how pyPSX reads each field today, for DeepSeek's proposal.
var auditReaders = map[string]string{
	"iban":               "internal/cgp/identity.go ParseIdentityState: IBAN verdict from P50_RAAST_CHECK (Y/N), else the status image P50_RAAST_VERIFIED1 (tick_green.png / not_verified.png), else CDC's words in P50_IBAN_STATUS / P50_IBAN_STATUS_NON_VER (IBANVerdictFromText). steps/identity.go iban_verify reads it after the press. CDC_PROTECTED I6.",
	"email":              "internal/cgp/identity.go ParseIdentityState: P50_EMAIL_VERIFIED (Y/N) and the email status words. CDC_PROTECTED I2, I6.",
	"mobile":             "internal/cgp/identity.go ParseIdentityState: P50_PMD_VERIFIED (Y/N), the mobile status words, OffersSMSSend/OffersMobileVerify from the page's requests. CDC_PROTECTED I3, I6, I12.",
	"issue_date":         "internal/cgp/identity.go ParseIdentityState: P50_UIN_DATE_OF_ISSUE, IssueDateLocked from P50_BIO_CHECK_NADRA_TABLE=disabled, Step1Done; cgp/errors.go words for a refused date. CDC_PROTECTED I1, I13.",
	"liveness":           "internal/cgp/identity.go ParseIdentityState: P50_NADRA_VERIFIED_1 (Y/N) and the biometric status words (BiometricText). CDC_PROTECTED I6, I8.",
	"account_type":       "internal/cgp/identity.go ParseIdentityState AccountType (P50_ACC_TYPE_CODE), cgp/resume.go ParseHome AccountType. CDC_PROTECTED I14.",
	"application_status": "internal/cgp/resume.go ParseHome Applications and ApplicationRow.IsSubmitted / IsApproved / IsTBR (status words). known-issues #261.",
	"other":              "internal/cgp (CDC page readers) and internal/steps (the jobs).",
}

var (
	reScriptStyle = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	reTag         = regexp.MustCompile(`(?s)<[^>]+>`)
	reInput       = regexp.MustCompile(`(?is)<(input|textarea|select)\b[^>]*\bid="(P[0-9]+_[A-Z0-9_]+)"[^>]*>`)
	reValue       = regexp.MustCompile(`(?is)\bvalue="([^"]*)"`)
	reImg         = regexp.MustCompile(`(?is)<img\b[^>]*\bsrc="([^"]*(?:verified|tick|cross|status)[^"]*)"`)
)

// auditPageFrom turns one page's HTML into what Gemini reads: the visible text
// and CDC's items, masked (cdcmap.MaskText keeps flags like Y/N and images).
func auditPageFrom(id, page, raw string) repair.AuditPage {
	text := reScriptStyle.ReplaceAllString(raw, " ")
	text = reTag.ReplaceAllString(text, "\n")
	var lines []string
	for _, l := range strings.Split(html.UnescapeString(text), "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	t := cdcmap.MaskText(strings.Join(lines, "\n"))
	if len(t) > 7900 {
		t = t[:7900]
	}
	items := map[string]string{}
	for _, m := range reInput.FindAllStringSubmatch(raw, -1) {
		if len(items) >= 190 {
			break
		}
		v := ""
		if vm := reValue.FindStringSubmatch(m[0]); vm != nil {
			v = html.UnescapeString(vm[1])
		}
		if len(v) > 200 {
			v = "<" + fmt.Sprint(len(v)) + " chars>"
		}
		items[m[2]] = cdcmap.MaskText(v)
	}
	for i, m := range reImg.FindAllStringSubmatch(raw, 8) {
		items[fmt.Sprintf("image_%d", i+1)] = m[1]
	}
	return repair.AuditPage{ID: id, Page: page, Text: t, Items: items, PyPSX: map[string]string{}}
}

func verdictOf(b *bool) string { return verdictWord(b) }

// readAuditPages reads home and page 50's four steps with pyPSX's own readings.
func readAuditPages(ctx context.Context, r pageReader, c cgp.IdentityContext, events []string) []repair.AuditPage {
	var pages []repair.AuditPage
	if raw, err := r.Get(ctx, homeURLFor(c.Instance)); err == nil {
		p := auditPageFrom("a1", "1", raw)
		if home, err := cgp.ParseHome(raw, c.Instance); err == nil {
			words, verdict := homeStatusWords(home)
			p.PyPSX["account_type"] = home.AccountType
			p.PyPSX["application_status"] = verdict + ": " + words
		}
		pages = append(pages, p)
	}
	for i, step := range []string{cgp.StepBiometric, cgp.StepEmail, cgp.StepMobile, cgp.StepIBAN} {
		raw, err := r.Get(ctx, c.WithStep(step).URL())
		if err != nil {
			continue
		}
		p := auditPageFrom(fmt.Sprintf("a%d", i+2), "50."+step, raw)
		vs := cgp.ParseIdentityState(raw)
		p.PyPSX["liveness"] = verdictOf(vs.Biometric) + " " + strings.TrimSpace(vs.BiometricText)
		p.PyPSX["email"] = verdictOf(vs.Email) + " " + strings.TrimSpace(vs.EmailText)
		p.PyPSX["mobile"] = verdictOf(vs.Mobile) + " " + strings.TrimSpace(vs.MobileText)
		p.PyPSX["iban"] = verdictOf(vs.IBAN) + " " + strings.TrimSpace(vs.IBANText)
		p.PyPSX["issue_date"] = fmt.Sprintf("step 1 done %v, date locked %v", vs.Step1Done(), vs.IssueDateLocked)
		p.PyPSX["account_type"] = vs.AccountType
		for k, v := range p.PyPSX {
			p.PyPSX[k] = cdcmap.MaskText(strings.TrimSpace(v))
		}
		pages = append(pages, p)
	}
	if len(events) > 40 {
		events = events[:40]
	}
	for i := range pages {
		pages[i].Events = events
	}
	return pages
}

// runPageAudit is tonight's audit of one account, on its signed-in session.
func runPageAudit(ctx context.Context, st store.Store, r pageReader, c cgp.IdentityContext, acct responseAccount, night *responseNight) {
	gemini, err := autorepair.ModelFromEnv("gemini")
	if err != nil {
		lvlog("page audit off: %v", err)
		return
	}
	var deepseek fixModel
	if os.Getenv("KYC_DEEPSEEK_API_KEY") != "" {
		if d, err := autorepair.ModelFromEnv("deepseek"); err == nil {
			deepseek = d
		}
	}
	pr, _ := autorepair.PRWriterFromEnv()
	var events []string
	if night != nil {
		events = night.Events[acct.Fingerprint]
	}
	pages := readAuditPages(ctx, r, c, events)
	pageAudit(ctx, st, gemini, deepseek, pr, pages, acct, night, time.Now())
}

// pageAudit sends the pages to Gemini, keeps its findings, and has DeepSeek
// propose a fix for each (at most three a night) in one held pull request.
func pageAudit(ctx context.Context, st store.Store, gemini auditModels, deepseek fixModel, pr autorepair.PRWriter, pages []repair.AuditPage, acct responseAccount, night *responseNight, now time.Time) []repair.AuditFinding {
	if len(pages) == 0 {
		return nil
	}
	findings, err := gemini.AuditPages(ctx, pages)
	if err != nil {
		recordResponse(ctx, st, night, acct, store.CDCResponse{Check: "page_audit", Sent: "Gemini read " + fmt.Sprint(len(pages)) + " pages", Outcome: store.ResponseError, Words: err.Error(), Source: "audit"})
		return nil
	}
	if night != nil {
		night.Audited, night.AuditAccount, night.AuditFindings = true, acct.Label, len(findings)
	}
	pageOf := map[string]repair.AuditPage{}
	for _, p := range pages {
		pageOf[p.ID] = p
	}
	recordResponse(ctx, st, night, acct, store.CDCResponse{Check: "page_audit", Sent: "Gemini read " + fmt.Sprint(len(pages)) + " pages", Outcome: store.ResponseAccepted,
		Words: fmt.Sprintf("%d findings", len(findings)), Verdict: map[bool]string{true: "agrees", false: "disagrees"}[len(findings) == 0], Source: "audit"})
	var record strings.Builder
	proposed := 0
	for _, f := range findings {
		p := pageOf[f.ID]
		recordResponse(ctx, st, night, acct, store.CDCResponse{Check: "audit_" + f.Field, Sent: "Gemini read page " + p.Page, Outcome: store.ResponseFinding, Words: f.PageSays, Verdict: f.Kind, Source: "audit"})
		line := fmt.Sprintf("%s, page %s, %s (%s): the page says %q; pyPSX read %q. %s", acct.Label, p.Page, f.Field, strings.ReplaceAll(f.Kind, "_", " "), f.PageSays, f.PyPSX, f.Summary)
		if night != nil {
			night.Findings = append(night.Findings, line)
		}
		fmt.Fprintf(&record, "## %s on page %s: %s\n\n- Account: %s (%s)\n- Kind: %s\n- The page says: %q\n- pyPSX read: %q\n- Gemini: %s\n\n", f.Field, p.Page, strings.ReplaceAll(f.Kind, "_", " "), acct.Label, acct.AccountType, f.Kind, f.PageSays, f.PyPSX, f.Summary)
		if deepseek == nil || proposed >= 3 {
			record.WriteString("No proposal (DeepSeek off, or three already tonight).\n\n")
			continue
		}
		proposed++
		fix, err := deepseek.ProposeFix(ctx, f, p.Items, auditReaders[f.Field])
		if err != nil {
			fmt.Fprintf(&record, "DeepSeek gave no proposal: %v\n\n", err)
			continue
		}
		fmt.Fprintf(&record, "### DeepSeek's proposal (for review; nothing was changed)\n\n- Where: %s\n- Change: %s\n- Test: %s\n- CDC_PROTECTED: %s\n\n```go\n%s\n```\n\n", fix.Where, fix.Change, fix.Test, fix.Protect, fix.Code)
	}
	if len(findings) == 0 || pr == nil {
		return findings
	}
	slug := auditSlug(now, acct.Label)
	body := fmt.Sprintf("# Page audit %s: %s\n\nGemini read %d pages of test account %s after the night's checks (CDC_PROTECTED G21) and found %d disagreements with pyPSX's reading. Each quotes CDC's page. DeepSeek's proposals are for a person to review: apply one by a normal pull request with its test, then close this one.\n\n%s",
		now.In(karachi()).Format("2006-01-02"), acct.Label, len(pages), acct.Label, len(findings), record.String())
	url, err := pr.OpenPR(ctx, autorepair.PullRequest{
		Branch: "kyc/agent-" + slug, Title: "KYC page audit " + now.In(karachi()).Format("2006-01-02") + ": " + acct.Label + " (held for review)", Draft: true,
		Body: "Held for review: Gemini's findings and DeepSeek's proposals. Nothing in the code changed.", CommitMessage: "kyc: page audit record " + slug,
		Files: map[string][]byte{"b2b/kyc-service/kyc-go-chromedp/docs/cdc-repairs/" + slug + ".md": []byte(body)},
	})
	if err != nil {
		lvlog("page audit record not written: %v", err)
	} else if night != nil {
		night.Findings = append(night.Findings, "Record: "+url)
	}
	return findings
}

var reSlugBad = regexp.MustCompile(`[^a-z0-9-]+`)

func auditSlug(now time.Time, label string) string {
	s := "audit-" + now.In(karachi()).Format("2006-01-02") + "-" + reSlugBad.ReplaceAllString(strings.ToLower(label), "-")
	if len(s) > 64 {
		s = s[:64]
	}
	return strings.TrimRight(s, "-")
}
