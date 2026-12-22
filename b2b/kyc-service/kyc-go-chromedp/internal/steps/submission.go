package steps

// The SUBMISSION RUNNER: the applicant fills the form in (each section saved to our
// draft, nothing sent to CDC), then POST .../submit enqueues ONE job that sends the
// whole application to CDC in CDC's own order, in one logged-in session:
//
//	0  check the draft is complete (answers + predicted documents)
//	1  read home: already submitted? reopened for a discrepancy (resolve mode)?
//	2  page 52     personal details + address
//	3  page 54.1   profession & income
//	4  page 54.3   nominee (absent = opted out)
//	5  page 54.4   zakat
//	6  page 55.1   FATCA
//	7  page 55.2   AML / PEP screening
//	8  pages 67–120 documents: upload the saved files, then check CDC's own list
//	9  page 90     review (best effort, as in Python)
//	10 page 86     declaration — the real submit; the application becomes SUBMITTED
//	11 page 62     broker tagging
//	12 read home: CDC's reference id and status
//
// Port of the Python platform/pytrader-backend onboarding_submission_runner.py
// process_single_submission_job. Each page is driven by that page's own handler
// (personal.go, profession.go, ...), so the runner and the per-page endpoints can
// never disagree about how a page is filled. The per-application claim lock keeps
// every other job for this applicant out while it runs; each page handler leases
// the applicant's one warm CDC session in turn, so it logs in once.
//
// Anything the applicant must fix (a missing answer, CDC refusing a value, a
// document CDC requires that was not supplied) stops the job terminally with
// "action required" naming the section, so the broker can call the person back.
// Anything transient is retried from the top: every page save is idempotent,
// uploaded documents are skipped, and step 1 notices a declaration that already
// went through, so a retry never submits twice.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/errlog"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// SubmissionStep is the job step POST .../submit enqueues.
const SubmissionStep = "submission"

// DraftSections are the form sections a draft can hold, in the order the runner
// sends them to CDC. Each section's JSON is the body the matching
// POST .../steps/{section} endpoint takes, without the password.
var DraftSections = []string{"personal", "profession", "nominee", "zakat", "fatca", "sdd", "broker_tag"}

// IsDraftSection reports whether name is a section a draft can hold.
func IsDraftSection(name string) bool {
	for _, s := range DraftSections {
		if s == name {
			return true
		}
	}
	return false
}

// Problem is one thing the applicant must supply or fix before (or after) submit.
type Problem struct {
	Section string `json:"section"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
	// Ref is pyPSX's own reference for the case (a known issue), for the team and
	// the logs; never shown to a person (partner report #9, 2026-11-30).
	Ref string `json:"ref,omitempty"`
}

type submissionPayload struct {
	Password string `json:"password"`
	// Managed hosted journeys stage CDC saves before consent pages become available.
	DeclarationVersion string `json:"declaration_version,omitempty"`
	PrepareOnly        bool   `json:"prepare_only,omitempty"`
	ProfileOnly        bool   `json:"profile_only,omitempty"`
	// Mode "resolve" re-submits an application CDC reopened for a discrepancy:
	// saved documents replace the ones on CDC. Detected automatically too.
	Mode                string `json:"mode,omitempty"`
	DeclarationAccepted bool   `json:"declaration_accepted"`
	ApplicantName       string `json:"applicant_name,omitempty"`
	// Page 62 consent; used when the broker_tag section does not carry its own.
	ConsentShareProfile bool `json:"consent_share_profile"`
	TermsAccepted       bool `json:"terms_accepted"`
}

// SubmissionHandlers are the per-page handlers the runner drives.
type SubmissionHandlers struct {
	Personal, Profession, Nominee, Zakat, Fatca, Sdd, Review, Declaration, BrokerTag worker.Handler
}

// CheckDraft reports what is still missing from an application's draft: required
// answers per section and the documents Predict says CDC will ask for. It is the
// API's pre-submit check (422 with this list) and the runner's first step.
func CheckDraft(ctx context.Context, st store.Store, tenant, appID string, sub submissionPayload) ([]Problem, error) {
	app, err := st.GetApplication(ctx, tenant, appID)
	if err != nil {
		return nil, err
	}
	d, err := st.GetDraft(ctx, tenant, appID)
	if err != nil {
		return nil, err
	}
	docs, err := st.ListDraftDocuments(ctx, tenant, appID, false)
	if err != nil {
		return nil, err
	}
	return checkDraft(app, d, docs, sub), nil
}

// CheckSubmission is CheckDraft for the API: raw is the POST .../submit body.
func CheckSubmission(ctx context.Context, st store.Store, tenant, appID string, raw []byte) ([]Problem, error) {
	var sub submissionPayload
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &sub); err != nil {
			return []Problem{{Section: "submit", Message: "body is not valid JSON"}}, nil
		}
	}
	return CheckDraft(ctx, st, tenant, appID, sub)
}

func checkDraft(app store.Application, d store.Draft, docs []store.DraftDocument, sub submissionPayload) []Problem {
	var out []Problem
	need := func(section, field, value, msg string) {
		if strings.TrimSpace(value) == "" {
			out = append(out, Problem{Section: section, Field: field, Message: msg})
		}
	}
	has := func(section string) bool { _, ok := d.Sections[section]; return ok }
	for _, s := range []string{"personal", "profession", "zakat", "fatca", "sdd"} {
		if !has(s) {
			out = append(out, Problem{Section: s, Message: s + " section has not been saved"})
		}
	}
	if !sub.DeclarationAccepted && !sub.PrepareOnly {
		out = append(out, Problem{Section: "declaration", Field: "declaration_accepted",
			Message: "the applicant must accept CDC's declaration to submit"})
	}

	var pp personalPayload
	if has("personal") {
		_ = json.Unmarshal(d.Sections["personal"], &pp)
		if pp.Details == nil {
			pp.Details = pp.Personal
		}
		if pp.Details == nil {
			out = append(out, Problem{Section: "personal", Field: "personal", Message: "personal details are missing"})
		} else {
			need("personal", "full_name", pp.Details.FullName, "full name is required")
			need("personal", "father_husband_name", pp.Details.FatherHusbandName, "father / husband name is required")
			need("personal", "date_of_birth", pp.Details.DateOfBirth, "date of birth is required")
			need("personal", "gender", pp.Details.Gender, "gender is required")
		}
		if pp.Address == nil {
			out = append(out, Problem{Section: "personal", Field: "address", Message: "address is missing"})
		} else {
			// What page 52.2 is sent (cgp.AddressItems): the mailing block as given,
			// or the permanent address copied as the mailing one. A Sahulat profile's
			// permanent address is CDC's own (display-only, or not on the page at
			// all), so it is never required from the person (2026-10-29: submit
			// stopped on "permanent address is required" for an address CDC holds).
			if pp.Address.MailingDiffers != nil && *pp.Address.MailingDiffers {
				need("personal", "mailing_address", pp.Address.MailingAddress, "mailing address is required")
				need("personal", "mailing_city", pp.Address.MailingCity, "mailing city is required")
			} else {
				need("personal", "permanent_address", pp.Address.PermanentAddress, "mailing address is required (the permanent address is copied as the mailing one)")
				need("personal", "permanent_city", pp.Address.PermanentCity, "mailing city is required")
			}
		}
	}

	var prof cgp.ProfessionAnswers
	if has("profession") {
		var p professionPayload
		_ = unmarshalAnswers(d.Sections["profession"], &p)
		if p.Answers == nil {
			out = append(out, Problem{Section: "profession", Field: "answers", Message: "profession answers are missing"})
		} else {
			prof = *p.Answers
			need("profession", "source_of_income", prof.SourceOfIncome, "occupation (source of income) is required")
			need("profession", "gross_annual_income", prof.GrossAnnualIncome, "gross annual income is required")
			occ := prof.SourceOfIncome
			switch {
			case occ == "":
			case !inList(reference.OccFundProvider, occ):
				need("profession", "profession_industry", prof.ProfessionIndustry, "occupation industry is required")
				if prof.ProfessionIndustry == "Others (Please specify)" {
					need("profession", "industry_other", prof.IndustryOther, "say which industry")
				}
				need("profession", "employer_or_business_name", prof.EmployerOrBusinessName, "employer / business name is required")
				need("profession", "job_title", prof.JobTitle, "job title is required")
				need("profession", "department", prof.Department, "department is required")
				need("profession", "employer_address", prof.EmployerAddress, "employer / business address is required")
				need("profession", "employer_city", prof.EmployerCity, "employer / business city is required")
				need("profession", "employer_country", prof.EmployerCountry, "employer / business country is required")
			case inList(reference.OccShowsFundProvider, occ):
				need("profession", "fund_provider", prof.FundProvider, "who provides the funds is required")
				if prof.UndertakingAccepted == nil || !*prof.UndertakingAccepted {
					out = append(out, Problem{Section: "profession", Field: "undertaking_accepted",
						Message: "CDC requires the undertaking for this occupation"})
				}
			}
		}
	}

	var zak cgp.ZakatAnswers
	if has("zakat") {
		var z zakatPayload
		_ = unmarshalAnswers(d.Sections["zakat"], &z)
		if z.Answers != nil {
			zak = *z.Answers
		}
		if zak.Status != "5" && zak.Status != "6" && zak.Status != "7" {
			out = append(out, Problem{Section: "zakat", Field: "status", Message: "zakat status must be 5, 6 or 7"})
		}
		if zak.Status == cgp.ZakatReligionFor {
			if strings.TrimSpace(zak.Religion) == "" {
				out = append(out, Problem{Section: "zakat", Field: "religion", Message: "zakat not applicable: enter your religion"})
			}
		}
	}

	fatcaYes := false
	if has("fatca") {
		var f fatcaPayload
		_ = unmarshalAnswers(d.Sections["fatca"], &f)
		if f.Answers == nil {
			out = append(out, Problem{Section: "fatca", Field: "answers", Message: "FATCA answers are missing"})
		} else {
			for _, b := range []*bool{f.Answers.IsUSAPerson, f.Answers.BornInUSA, f.Answers.USAMailAddress,
				f.Answers.USAPOAOrAuthorisedSignatory, f.Answers.USATelephone} {
				if b != nil && *b {
					fatcaYes = true
				}
			}
		}
	}
	if has("sdd") {
		var s sddPayload
		_ = unmarshalAnswers(d.Sections["sdd"], &s)
		if s.Answers == nil {
			out = append(out, Problem{Section: "sdd", Field: "answers", Message: "screening answers are missing"})
		}
	}

	// Documents: the kinds CDC will ask for, from the same rules the UI uses.
	saved := map[string]bool{}
	for _, doc := range docs {
		saved[doc.Kind] = true
	}
	if app.AccountType != "" && prof.SourceOfIncome != "" {
		for _, kind := range reference.Predict(reference.PredictAnswers{
			AccountType: app.AccountType, Occupation: prof.SourceOfIncome, OtherSource: prof.OtherSource,
			Zakat: zak.Status, Fatca: fatcaYes, FundProvider: prof.FundProvider,
		}) {
			if !saved[kind] {
				out = append(out, Problem{Section: "documents", Field: kind, Message: "document " + kind + " has not been uploaded"})
			}
		}
	}
	return out
}

func inList(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Submission returns the submission runner handler.
func Submission(prov IdentitySessionProvider, st store.Store, h SubmissionHandlers) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		if err := journey.Gate(ctx, st, job.Tenant, job.ApplicationID); err != nil {
			if errors.Is(err, journey.ErrMappingRequired) {
				return worker.Terminal(err.Error())
			}
			return err
		}
		var p submissionPayload
		_ = json.Unmarshal(job.Payload, &p)
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("submission: application not found")
		}
		r := &runner{ctx: ctx, st: st, prov: prov, job: job, app: app, p: p, started: time.Now()}

		// 0. The draft must be complete. The API checks this before enqueueing; a
		// draft edited since then is caught here.
		probs, err := CheckDraft(ctx, st, job.Tenant, job.ApplicationID, p)
		if err != nil {
			return err
		}
		if len(probs) > 0 {
			return r.actionRequired(probs[0].Section, probs)
		}
		if p.Password == "" {
			return worker.Terminal("submission: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		draft, err := st.GetDraft(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return err
		}

		// 1. Where is the application on CDC?
		r.phase("status_check")
		home, err := r.readHome()
		if err != nil {
			return err
		}
		// Preserve the no-double-submit guard, but never attribute another broker's
		// global profile submission to this target broker.
		scoped := brokerHome(home, app)
		if app.BrokerCode != "" && hasPriorBrokerApplication(home) && len(scoped.Applications) == 0 {
			next := "broker_review"
			if home.CanOpen("62") {
				next = "broker_account"
			}
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": false, "next": next, "detail": "Your existing profile needs a separate, confirmed connection to this broker."}))
			return worker.Terminal("submission: broker-specific connection must be confirmed before submission")
		}
		home = scoped
		resolve := strings.EqualFold(p.Mode, "resolve") || home.HasDiscrepancy() || anyTBR(home)
		if !resolve && home.HasSubmittedApplication() {
			// A previous attempt got through the declaration (or the person submitted
			// on CDC directly): never submit twice — finish the broker tag if needed.
			r.log("already submitted on CDC — skipping to broker tagging")
			r.markSubmitted()
			if p.PrepareOnly || p.ProfileOnly {
				setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "next": "broker_consent", "detail": "Profile already submitted. Review broker terms before connecting."}))
				return nil
			}
			if !brokerTagged(home) {
				if err := r.brokerTag(h.BrokerTag, draft); err != nil {
					return err
				}
			}
			return r.finish("already submitted on CDC")
		}
		if resolve {
			r.log("resolve mode: re-submitting an application CDC reopened for a discrepancy (asked=%v discrepancy=%v tbr=%v)", strings.EqualFold(p.Mode, "resolve"), home.HasDiscrepancy(), anyTBR(home))
		} else {
			r.log("new submission: CDC shows no submitted application for this broker")
		}

		// 2–7. The form pages, in CDC's order.
		for _, s := range []struct {
			section string
			handler worker.Handler
			extra   map[string]any
		}{
			{"personal", h.Personal, map[string]any{"sub_step": "all"}},
			{"profession", h.Profession, nil},
			{"nominee", h.Nominee, nil},
			{"zakat", h.Zakat, nil},
			{"fatca", h.Fatca, nil},
			{"sdd", h.Sdd, nil},
		} {
			raw, ok := draft.Sections[s.section]
			if !ok {
				if s.section != "nominee" {
					return r.actionRequired(s.section, []Problem{{Section: s.section, Message: s.section + " section has not been saved"}})
				}
				raw = json.RawMessage(`{"answers":null}`) // no nominee = opted out
			}
			if s.section == "personal" {
				raw = withPage50IssueDate(raw, draft)
			}
			if err := r.page(s.section, s.handler, raw, s.extra); err != nil {
				return err
			}
		}

		// 8. Documents.
		if err := r.documents(resolve); err != nil {
			return err
		}

		// Stop before legal acceptance. CDC may only offer its declaration after
		// form saves/uploads; never invent acceptance to make that page available.
		if p.PrepareOnly {
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "next": "declaration_consent", "detail": "Information saved on CDC. Load and review the declaration before submitting."}))
			return nil
		}
		// A held test identity stops here: everything is saved on CDC, nothing is
		// submitted (hold.go; owner, 2026-10-29).
		if Held(app.CNIC) {
			r.log("held test identity: answers and documents saved on CDC, declaration not sent")
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "held": true, "next": "held", "detail": heldDetail}))
			return nil
		}
		// 9–10. Review, then the declaration. Their dialog URLs are minted per render:
		// review on home (else the hub), the declaration (slug "info") on the
		// investor-documents hub — Python close_review / submit_declaration.
		home, err = r.readHome()
		if err != nil {
			return err
		}
		hub, err := r.readHubLinks()
		if err != nil {
			return err
		}
		reviewURL := home.Links["90"]
		if reviewURL == "" {
			reviewURL = hub.Get("90")
		}
		if u := reviewURL; u != "" {
			if err := r.page("review", h.Review, json.RawMessage(`{}`), map[string]any{"dialog_url": u}); err != nil {
				// Python treats the review close as best effort: the declaration is
				// what CDC checks. Only an action-required stop is final.
				if worker.IsTerminal(err) {
					return err
				}
				r.log("review close skipped: %v", err)
			}
		}
		declURL := hub.Get("86")
		if declURL == "" && resolve {
			// Corrections (owner, 2026-12-09, #531): on a profile CDC asks to correct the
			// hub has "Submit Update" in place of "Submit Asset Class"; it opens the
			// declaration (read live on 7009, 2026-12-10), whose Update sends the
			// corrected profile. The pages and documents above were sent first.
			sent, err := r.sendCorrections(h.Declaration, draft)
			if err != nil {
				return err
			}
			if sent {
				return r.finish("corrections sent to CDC")
			}
		}
		if declURL == "" {
			// CDC's order since 2026-10-30 (known-issues #252): no declaration on
			// the hub; its "Submit Asset Class" opens page 62, and page 62's "Submit
			// Profile" sends the profile with the broker request in one submit.
			r.log("hub offers no declaration: %s", hubSummary(ctx, prov, job, app, p.Password))
			if BrokerHeld(app.CNIC) {
				// The broker request now goes with the submit, so a broker-held test
				// identity is not submitted either (hold.go).
				r.log("held test identity: everything saved on CDC; the submit now includes the broker request, so it is not sent")
				setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "held": true, "next": "held", "detail": brokerHeldDetail}))
				return nil
			}
			declURL, err := r.submitProfile(draft, !home.HasSubmittedApplication())
			if err != nil {
				return err
			}
			// 2026-10-30 live: "Submit Profile" does not submit. CDC answers by
			// opening its declaration (page 86, "info"); that dialog's Submit
			// (request Update) is the submit. pyPSX marked the application
			// SUBMITTED on "Submit Profile" while CDC's home still showed only a
			// saved draft.
			if declURL == "" {
				return r.holdForOps("submit_profile", []Problem{{Section: "submit_profile", Message: "CDC did not open its declaration after \"Submit Profile\"; nothing more was sent. A person must check the page."}})
			}
			name := strings.TrimSpace(p.ApplicantName)
			if name == "" {
				name = applicantName(draft)
			}
			if err := r.page("declaration", h.Declaration, json.RawMessage(`{}`), map[string]any{
				"dialog_url": declURL, "applicant_name": name,
				"documents_confirmed": true, "declaration_accepted": true,
			}); err != nil {
				return err
			}
			// Submitted only when CDC's home shows it.
			after, err := r.readHome()
			if err != nil {
				return err
			}
			if !brokerHome(after, app).HasSubmittedApplication() && !after.HasSubmittedApplication() {
				// pyPSX's team checks it (owner, 2026-12-14): the person can do nothing, and a
				// replay reads home first (D9), so it is never sent twice.
				return r.holdForOps("submit_profile", []Problem{{Section: "submit_profile", Message: "CDC took the declaration, but its home does not show the application as submitted yet. pyPSX did not mark it submitted; check CDC's status."}})
			}
			r.markSubmitted()
			return r.finish("submitted to CDC with the broker request")
		}
		// CDC's declaration text is kept current by the separate agreements service
		// (owner, 2026-10-29: the person ticks what pyPSX shows, a placeholder until
		// that service is connected, and moves on). So a different live text no
		// longer stops the submit as verifyConsentVersion did; it is read and
		// recorded (best effort) so the agreements service and the receipt know.
		declarationText := map[string]any{"accepted_version": p.DeclarationVersion}
		if sess, _, release, e := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password); e == nil {
			if live, e := liveConsentVersion(ctx, st, job, sess, declURL, "86"); e == nil {
				declarationText["cdc_version"], declarationText["changed"] = live, live != p.DeclarationVersion
			} else {
				r.log("declaration text not read (submitting anyway): %v", e)
			}
			release()
		} else {
			return e
		}
		r.log("declaration: accepted %s, CDC text changed=%v", p.DeclarationVersion, declarationText["changed"])
		name := strings.TrimSpace(p.ApplicantName)
		if name == "" {
			name = applicantName(draft)
		}
		if err := r.page("declaration", h.Declaration, json.RawMessage(`{}`), map[string]any{
			"dialog_url": declURL, "applicant_name": name,
			"documents_confirmed": true, "declaration_accepted": true,
		}); err != nil {
			return err
		}
		r.markSubmitted()

		// CDC may only offer page 62 after the declaration. Hosted journeys stop
		// here until that actual broker agreement and risk answers are reviewed.
		if p.ProfileOnly {
			// Home is read now, in the same run (cross-gate audit fix 5, owner
			// 2026-11-27): without it the canonical state stayed "declared" until the
			// next weekday status check, so an applicant who sent on a Friday night
			// waited for Monday (declared_before_home). Best effort: CDC took page 86.
			r.confirmHome()
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": true, "next": "broker_consent", "declaration": declarationText, "detail": "Profile submitted. Review broker terms and questions before connecting."}))
			return nil
		}
		// 11. Broker tagging.
		if err := r.brokerTag(h.BrokerTag, draft); err != nil {
			return err
		}
		return r.finish("submitted to CDC")
	}
}

// runner carries one submission job's state.
type runner struct {
	ctx     context.Context
	st      store.Store
	prov    IdentitySessionProvider
	job     store.Job
	app     store.Application
	p       submissionPayload
	started time.Time
	done    []string
	cur     string
	iban    *bool // CDC's IBAN verdict as last read on page 50.4 in this run (checkIBAN)
}

func (r *runner) log(format string, a ...any) {
	log.Printf("[submission %s] "+format, append([]any{r.job.ApplicationID}, a...)...)
}

// phase records progress on the job (a partner polling it sees the current page)
// and on the application.
func (r *runner) phase(name string) {
	if r.cur != "" && r.cur != name {
		r.done = append(r.done, r.cur)
	}
	r.cur = name
	r.log("%s (%s elapsed)", name, time.Since(r.started).Round(time.Second))
	setJobResult(r.ctx, r.st, r.job.ID, mustJSON(map[string]any{
		"ok": false, "sub_step": "submission", "phase": name, "completed": r.done,
	}))
	_ = r.st.UpdateProgress(r.ctx, r.job.Tenant, r.job.ApplicationID, "submission:"+name)
}

// page runs one page's own handler with the saved section plus the password.
func (r *runner) page(section string, h worker.Handler, raw json.RawMessage, extra map[string]any) error {
	r.phase(section)
	body := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return r.holdForOps(section, []Problem{{Section: section, Message: "saved answers are not valid JSON"}})
		}
	}
	for k, v := range extra {
		body[k] = v
	}
	body["password"] = r.p.Password
	injectAccountType(section, body, r.app.AccountType)
	payload, _ := json.Marshal(body)
	// ID "" keeps the page handler from overwriting this job's result.
	err := h(r.ctx, store.Job{ApplicationID: r.job.ApplicationID, Tenant: r.job.Tenant, Step: section, Payload: payload})
	if err == nil {
		return nil
	}
	if worker.IsTerminal(err) {
		return r.actionRequired(section, []Problem{{Section: section, Message: err.Error()}})
	}
	return fmt.Errorf("submission: %s: %w", section, err)
}

// withPage50IssueDate gives 52.1 the CNIC date of issue page 50 checked (owner,
// 2026-12-04, Stage 2; ERRATA L9, L13: CDC's 52.1 date equals page 50's): the date in
// identity_details (the intake, or a correction in the Verify panel) replaces the one the
// form holds, which could be older. No page 50 date given here (an account signed in
// with, Case B): the form's date, or CDC's own, as before.
func withPage50IssueDate(raw json.RawMessage, d store.Draft) json.RawMessage {
	var id struct {
		IssueDate string `json:"issue_date"`
	}
	if json.Unmarshal(d.Sections["identity_details"], &id) != nil || strings.TrimSpace(id.IssueDate) == "" {
		return raw
	}
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return raw
	}
	for _, k := range []string{"details", "personal"} {
		if m, ok := body[k].(map[string]any); ok {
			m["cnic_issue_date"] = cgp.ToCGPDate(strings.TrimSpace(id.IssueDate))
		}
	}
	out, err := json.Marshal(body)
	if err != nil {
		return raw
	}
	return out
}

// injectAccountType fills the account type the page builders use to drop items CDC
// locks on Asaan profiles, when the saved answers do not say.
func injectAccountType(section string, body map[string]any, at string) {
	if at == "" {
		return
	}
	set := func(m map[string]any, key string) {
		if v, _ := m[key].(string); v == "" {
			m[key] = at
		}
	}
	switch section {
	case "personal":
		for _, k := range []string{"personal", "details"} {
			if m, ok := body[k].(map[string]any); ok {
				set(m, "account_type")
			}
		}
	case "profession":
		if m, ok := body["answers"].(map[string]any); ok {
			set(m, "AccountType")
		}
	}
}

// actionRequired stops the job for good: the applicant must supply or fix
// something, so a retry would fail the same way.
func (r *runner) actionRequired(section string, probs []Problem) error {
	return r.actionRequiredKind(section, "", probs)
}

// actionRequiredKind is actionRequired with the error log's kind named (partner
// report H53): the result carries it as "reason", and the worker's error log entry
// gets it instead of the generic "refused".
func (r *runner) actionRequiredKind(section, kind string, probs []Problem) error {
	// CDC refused a question the person never answers (pyPSX or CDC fills it): pyPSX's to
	// fix, so held for the team, never put to the person (owner, 2026-12-14; #525).
	if kind == "" {
		if f, ok := pyPSXFilled(probs); ok {
			return r.holdFault(section, opshold.FaultPyPSXField, f, probs)
		}
	}
	msgs := make([]string, 0, len(probs))
	for _, p := range probs {
		msgs = append(msgs, p.Message)
	}
	r.log("action required in %s: %s", section, strings.Join(msgs, "; "))
	res := map[string]any{
		"ok": false, "sub_step": "submission", "phase": r.cur, "completed": r.done,
		"action_required": true, "section": section, "problems": probs,
	}
	if kind != "" {
		res["reason"] = kind
	}
	setJobResult(r.ctx, r.st, r.job.ID, mustJSON(res))
	_ = r.st.UpdateProgress(r.ctx, r.job.Tenant, r.job.ApplicationID, "submission:action_required:"+section)
	_ = r.st.SetLastError(r.ctx, r.job.Tenant, r.job.ApplicationID, "action required in "+section+": "+strings.Join(msgs, "; "))
	if kind != "" {
		return worker.TerminalKind(kind, "submission: action required in "+section+": "+strings.Join(msgs, "; "))
	}
	return worker.Terminal("submission: action required in " + section + ": " + strings.Join(msgs, "; "))
}

// pyPSXFilled: every problem is CDC refusing a question the person never answers (pyPSX or
// CDC fills it, errlog.RefusedField). field is the first one's: pyPSX's key and CDC's page.
func pyPSXFilled(probs []Problem) (field errlog.Refusal, ok bool) {
	for i, p := range probs {
		r, found := errlog.RefusedField(errors.New(p.Message))
		if !found || !r.PyPSXFills {
			return errlog.Refusal{}, false
		}
		if i == 0 {
			field = r
		}
	}
	return field, len(probs) > 0
}

// holdForOps stops the job for pyPSX's team (internal/opshold, owner 2026-12-14): a stop the
// person cannot fix (pyPSX's code or setup, or a CDC answer only the team can read). Unlike
// actionRequired, nothing reaches the person or the partner: no "action required" on the
// application, no last error, no error-log entry. The worker holds the job (WAITING_PYPSX),
// the person reads "being sent", and the team replays it after the fix. The result keeps the
// problems for the team; the job's partner view never shows it (api jobStatus).
func (r *runner) holdForOps(section string, probs []Problem) error {
	return r.holdFault(section, opshold.FaultInternal, errlog.Refusal{}, probs)
}

func (r *runner) holdFault(section, fault string, field errlog.Refusal, probs []Problem) error {
	msgs := make([]string, 0, len(probs))
	for _, p := range probs {
		msgs = append(msgs, p.Message)
	}
	r.log("held for pyPSX in %s (%s): %s", section, fault, strings.Join(msgs, "; "))
	setJobResult(r.ctx, r.st, r.job.ID, mustJSON(map[string]any{
		"ok": false, "sub_step": "submission", "phase": r.cur, "completed": r.done,
		"held_for_ops": true, "fault": fault, "section": section, "problems": probs,
	}))
	page := section
	if m := reCDCPage.FindStringSubmatch(strings.Join(msgs, " ")); m != nil {
		page = m[1]
	}
	return &opshold.HoldError{Fault: fault, Section: section, Page: page, Field: field.Field,
		Reason: "submission: held for pyPSX in " + section + ": " + strings.Join(msgs, "; ")}
}

// reCDCPage is CDC's page in pyPSX's own validation prefix ("cgp validation 52/...").
var reCDCPage = regexp.MustCompile(`cgp validation (\d+)/`)

// readHome reads CDC's home (resume state) on the applicant's session.
func (r *runner) readHome() (cgp.ResumeState, error) {
	sess, instance, release, err := openWarm(r.ctx, r.prov, SessionKey(r.job.Tenant, r.app.CNIC), r.p.Password)
	if err != nil {
		return cgp.ResumeState{}, sessionOpenError("submission", err)
	}
	defer release()
	url := cgp.HomePath
	if instance != "" {
		url += "?session=" + instance
	}
	html, err := cgp.MapGet(r.ctx, sess, url)
	if err != nil {
		return cgp.ResumeState{}, classify(err)
	}
	st, err := cgp.ParseHome(html, instance)
	if err != nil {
		return cgp.ResumeState{}, classify(err)
	}
	r.log("home: %s", homeShape(st))
	return st, nil
}

// readHubLinks reads the investor-documents hub's dialog URLs.
func (r *runner) readHubLinks() (cgp.HubLinks, error) {
	sess, instance, release, err := openWarm(r.ctx, r.prov, SessionKey(r.job.Tenant, r.app.CNIC), r.p.Password)
	if err != nil {
		return cgp.HubLinks{}, sessionOpenError("submission", err)
	}
	defer release()
	url := cgp.HubPath
	if instance != "" {
		url += "?session=" + instance
	}
	html, err := cgp.MapGet(r.ctx, sess, url)
	if err != nil {
		return cgp.HubLinks{}, classify(err)
	}
	return cgp.ParseHub(html), nil
}

// documents uploads the saved files CDC does not already hold (all of them in
// resolve mode, replacing CDC's copy), then checks CDC's own list: a document CDC
// requires that we do not have is the applicant's to supply.
func (r *runner) documents(resolve bool) error {
	r.phase("documents")
	saved, err := r.st.ListDraftDocuments(r.ctx, r.job.Tenant, r.job.ApplicationID, true)
	if err != nil {
		return err
	}
	sess, instance, release, err := openWarm(r.ctx, r.prov, SessionKey(r.job.Tenant, r.app.CNIC), r.p.Password)
	if err != nil {
		return sessionOpenError("submission", err)
	}
	defer release()
	docSess, ok := sess.(cgp.DocumentSession)
	if !ok {
		return r.holdForOps("documents", []Problem{{Section: "documents", Message: "the CDC session does not support document uploads"}})
	}
	flow := cgp.DocumentsFlow{S: docSess}
	hubURL := cgp.HubPath
	if instance != "" {
		hubURL += "?session=" + instance
	}
	readHub := func() ([]cgp.DocumentRow, cgp.HubLinks, error) {
		html, err := cgp.MapGet(r.ctx, sess, hubURL)
		if err != nil {
			return nil, cgp.HubLinks{}, classify(err)
		}
		rows := cgp.ParseDocumentRows(html)
		noteHub(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, rows, "")
		return rows, cgp.ParseHub(html), nil
	}
	byKind := map[string]store.DraftDocument{}
	for _, d := range saved {
		byKind[d.Kind] = d
	}
	sent := sentDocuments(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID)
	rows, links, err := readHub()
	if err != nil {
		return err
	}
	r.log("CDC documents: %s", documentsShape(rows, byKind))
	uploaded := map[string]bool{}
	for _, row := range rows {
		if row.Uploaded {
			uploaded[row.PageID] = true
		}
	}
	for _, doc := range saved {
		pageID := cgp.DocumentPages[doc.Kind]
		if pageID == "" {
			return r.holdForOps("documents", []Problem{{Section: "documents", Field: doc.Kind, Message: "unknown document kind " + doc.Kind}})
		}
		// Checked before CDC's copy is deleted (2026-10-30: a CNIC back PDF was
		// refused after CDC's file had been deleted, leaving none on CDC).
		// CDC's size caps too (partner report H50, 2026-11-22): a file saved before
		// they were checked is asked for again, never sent to be refused.
		if why := cgp.DocumentProblem(doc.Kind, doc.ContentType, docSize(doc)); why != "" {
			return r.actionRequired("documents", []Problem{{Section: "documents", Field: doc.Kind, Message: why + " Upload it again."}})
		}
		if uploaded[pageID] {
			// In resolve mode too: CDC's copy is replaced only by a file pyPSX has
			// not sent (2026-10-30: each correction retry deleted and re-sent the
			// CNIC back CDC already held, the same file).
			var row cgp.DocumentRow
			for _, x := range rows {
				if x.PageID == pageID {
					row = x
				}
			}
			replace, why := replaceHeld(doc, sent, row)
			if resolve {
				why = "resolve mode: " + why
			}
			r.log("document %s: CDC holds one; replace=%v (%s)", doc.Kind, replace, why)
			if !replace {
				continue
			}
			if del := links.GetOp(pageID, "D"); del != "" {
				if _, err := flow.Delete(r.ctx, del, pageID); err != nil {
					return fmt.Errorf("submission: documents: replace %s: %w", doc.Kind, classify(err))
				}
				if rows, links, err = readHub(); err != nil {
					return err
				}
			}
		}
		up := links.GetOp(pageID, "U")
		if up == "" {
			up = links.Get(pageID)
		}
		if up == "" {
			// CDC offers no upload slot for it: this applicant's answers do not call
			// for that document on CDC. Not an error — CDC's own list is checked below.
			r.log("document %s: CDC offers no upload slot, skipped", doc.Kind)
			continue
		}
		r.log("uploading %s (%d bytes)", doc.Kind, doc.Size)
		if _, err := flow.Upload(r.ctx, up, cgp.DocumentUploadAnswers{
			Kind: doc.Kind, FileBytes: doc.Data, Filename: doc.Filename, ContentType: doc.ContentType,
		}); err != nil {
			// The upload's confirmation can be missed while the file did reach CDC
			// (2026-10-30 live: the CNIC front and the signature each "never fired",
			// and the next attempt found both on CDC; each miss restarted the whole
			// job). CDC's own document list decides before this is called a failure,
			// a refusal read off the dialog included (2026-10-30: a PNG still
			// "Processing" was reported as refused).
			// CDC's list may lag its save by a few seconds: read it up to three
			// times, 10 s apart, before the upload counts as failed.
			listed := false
			for try := 0; try < 3 && !listed; try++ {
				if try > 0 {
					cgp.SleepCtx(r.ctx, hubRecheckDelay)
				}
				if again, againLinks, herr := readHub(); herr == nil && rowUploaded(again, pageID) {
					rows, links, listed = again, againLinks, true
				}
			}
			if listed {
				r.log("document %s: confirmation missed, but CDC lists it as uploaded", doc.Kind)
				recordSentDocument(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, sent, doc.Kind, doc, rows)
				continue
			}
			if e := classify(err); worker.IsTerminal(e) {
				return r.actionRequired("documents", []Problem{{Section: "documents", Field: doc.Kind, Message: e.Error()}})
			}
			// The same upload failing again is not a passing fault: each retry
			// re-saves every page and tries it once more (2026-10-30: the CNIC back,
			// a PDF, failed eight times running and the person saw "Sending" for
			// ten minutes). From the second attempt it stops for a person.
			if r.job.Attempts >= 2 {
				return r.actionRequired("documents", []Problem{{Section: "documents", Field: doc.Kind,
					Message: "CDC did not take this document on two attempts. Upload it again as a JPG or PNG image, or a clearer file."}})
			}
			return fmt.Errorf("submission: documents: %s: %w", doc.Kind, err)
		}
		if rows, links, err = readHub(); err != nil {
			return err
		}
		if rowUploaded(rows, pageID) {
			recordSentDocument(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, sent, doc.Kind, doc, rows)
		}
	}
	r.log("CDC documents after uploads: %s", documentsShape(rows, byKind))
	var missing []Problem
	for _, row := range rows {
		if row.Required && !row.Uploaded {
			kind := row.Kind
			if kind == "" {
				kind = cgp.DocumentKindByPage[row.PageID]
			}
			missing = append(missing, Problem{Section: "documents", Field: kind, Message: "CDC requires " + row.Label})
		}
	}
	if len(missing) > 0 {
		sort.Slice(missing, func(i, j int) bool { return missing[i].Field < missing[j].Field })
		return r.actionRequired("documents", missing)
	}
	return nil
}

// hubRecheckDelay is the gap between reads of CDC's document list after an
// unconfirmed upload (tests shorten it).
var hubRecheckDelay = 10 * time.Second

// rowUploaded reports whether CDC's document list shows pageID's document uploaded.
func rowUploaded(rows []cgp.DocumentRow, pageID string) bool {
	for _, row := range rows {
		if row.PageID == pageID && row.Uploaded {
			return true
		}
	}
	return false
}

// hubSummary is the hub's structure in one log line (cgp.HubDiagnostic).
func hubSummary(ctx context.Context, prov IdentitySessionProvider, job store.Job, app store.Application, password string) string {
	sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), password)
	if err != nil {
		return "unavailable"
	}
	defer release()
	u := cgp.HubPath
	if instance != "" {
		u += "?session=" + instance
	}
	html, err := cgp.MapGet(ctx, sess, u)
	if err != nil {
		return "unavailable"
	}
	return cgp.HubDiagnostic(html)
}

// sendCorrections sends a corrected profile to CDC (owner, 2026-12-09, known-issues #531):
// the hub's "Submit Update" opens CDC's declaration, and its Update sends it. It reports
// false, sending nothing, when the hub has no "Submit Update" (the caller goes on as
// before). After the declaration CDC's home must no longer list this broker's corrections;
// if it still does, the run stops for a person and nothing is marked.
func (r *runner) sendCorrections(declaration worker.Handler, d store.Draft) (bool, error) {
	r.phase("corrections")
	sess, instance, release, err := openWarm(r.ctx, r.prov, SessionKey(r.job.Tenant, r.app.CNIC), r.p.Password)
	if err != nil {
		return false, sessionOpenError("submission", err)
	}
	op, ok := sess.(cgp.HubUpdateOpener)
	if !ok {
		release()
		return false, nil
	}
	hub := cgp.HubPath
	if instance != "" {
		hub += "?session=" + instance
	}
	dialog, err := op.OpenHubUpdate(r.ctx, hub)
	release()
	if err != nil {
		if e := classify(err); worker.IsTerminal(e) {
			return false, r.actionRequired("corrections", []Problem{{Section: "corrections", Message: e.Error()}})
		}
		return false, fmt.Errorf("submission: the hub's Submit Update: %w", err)
	}
	if dialog == "" {
		r.log("corrections: the hub shows no \"%s\"", cgp.HubUpdateLabel)
		return false, nil
	}
	r.log("corrections: the hub's \"%s\" opened the declaration", cgp.HubUpdateLabel)
	name := strings.TrimSpace(r.p.ApplicantName)
	if name == "" {
		name = applicantName(d)
	}
	if err := r.page("declaration", declaration, json.RawMessage(`{}`), map[string]any{
		"dialog_url": dialog, "applicant_name": name,
		"documents_confirmed": true, "declaration_accepted": true,
	}); err != nil {
		return false, err
	}
	after, err := r.readHome()
	if err != nil {
		return false, err
	}
	recordCDC(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, after)
	if mine := brokerHome(after, r.app); mine.HasDiscrepancy() || anyTBR(mine) {
		// What CDC does after the corrected profile is sent was never read live: if it
		// keeps the notes, a person looks (and the 30-minute status scan reads home again).
		return false, r.holdForOps("corrections", []Problem{{Section: "corrections", Message: "CDC took the declaration but its home still lists the corrections. pyPSX marked nothing; check CDC's status."}})
	}
	r.markSubmitted()
	return true, nil
}

// submitProfile is CDC's final step since 2026-10-30: the hub's "Submit Asset
// Class" (navigation only) opens page 62; its risk questions are answered as the
// form does (age bracket from the date of birth, else a saved answer, else CDC's
// second choice; owner, 2026-10-29), the asset class is the stock market, the
// broker the application's, the consents the sign-up tick's; then "Submit
// Profile" sends it all. CDC's page 62 text is recorded with the receipt.
// notSubmitted: CDC's home shows no submitted application (only then may a
// recorded broker request's declaration be sent from page 62).
func (r *runner) submitProfile(d store.Draft, notSubmitted bool) (string, error) {
	r.phase("asset_class")
	sess, instance, opened, err := openWarm(r.ctx, r.prov, SessionKey(r.job.Tenant, r.app.CNIC), r.p.Password)
	if err != nil {
		return "", sessionOpenError("submission", err)
	}
	release := sync.OnceFunc(opened) // readHome below takes the session again
	defer release()
	// Every button before this one must have been taken by CDC, or it draws "Submit
	// Asset Class" disabled and its press does nothing (2026-11-22, 10bcfca1: eight
	// tries, nothing submitted, known-issues #453). The hub is read first; when the
	// button is disabled, page 50.4's "Verify IBAN & Proceed Next" (the identity
	// step's last button) is pressed again, as on 2026-11-23 when that press enabled
	// it; if it stays disabled the run stops for a person, and the owner is told.
	// The IBAN is checked again here (owner, 2026-11-23): CDC normally gives its
	// verdict on the page refresh right after the IBAN press; when the identity
	// step did not see it, the submission reads page 50.4 once more.
	r.checkIBAN(sess, instance, "at submission")
	if err := r.hubForwardReady(sess, instance); err != nil {
		release()
		return "", err
	}
	flow := cgp.BrokerTagFlow{S: sess}
	pageURL, err := flow.OpenFromHub(r.ctx, instance)
	if err != nil {
		release()
		// Owner, 2026-10-31: if "Submit Asset Class" ever submits the application
		// by itself, tell the owner. Page 62 did not open, so CDC's home says
		// whether the press submitted it; the broker request was not sent.
		if home, herr := r.readHome(); herr == nil && home.HasSubmittedApplication() && notSubmitted {
			alertOwner(r.ctx, "pyPSX KYC: CDC submitted an application on \"Submit Asset Class\"",
				"An applicant's run pressed the document hub's \"Submit Asset Class\". CDC did not open the broker page (62), and its home now shows the application as submitted, so the broker request and the risk answers were not sent. The run stopped for a person.\n\nPlease check that application on CDC by hand and give a new CNIC for testing (owner, 2026-10-31).")
			return "", r.holdForOps("asset_class", []Problem{{Section: "asset_class", Message: "CDC submitted the application when \"Submit Asset Class\" was pressed, without the broker page; the broker request was not sent. A person must check it on CDC."}})
		}
		if e := classify(err); worker.IsTerminal(e) {
			return "", r.actionRequired("asset_class", []Problem{{Section: "asset_class", Message: e.Error()}})
		}
		return "", fmt.Errorf("submission: open page 62: %w", err)
	}
	items, err := sess.ReadPageSchema(r.ctx, pageURL, "P62_", nil)
	if err != nil {
		return "", fmt.Errorf("submission: read page 62: %w", classify(err))
	}
	broker, ok := reference.BrokerByCode(r.app.BrokerCode)
	if !ok {
		return "", r.holdForOps("asset_class", []Problem{{Section: "asset_class", Message: "the application's broker is not configured"}})
	}
	r.log("page 62 read: %s", schemaShape(items))
	if sentRequestView(items) && notSubmitted {
		// The broker request is recorded on CDC and shown read-only. 2026-10-30
		// 21:13 live (owner's test account): after a "Submit Profile" whose
		// declaration was not sent, this view still shows "Submit Profile" (its
		// script opens the declaration, page 86 "info") and hides "Submit Update
		// Request"; CDC's home shows only a saved draft. The declaration is the
		// missing step: its link is taken from the page CDC rendered. Where the
		// page offers no declaration (only "Submit Update Request", #258), nothing
		// is pressed.
		html, err := cgp.MapGet(r.ctx, sess, pageURL)
		if err != nil {
			return "", fmt.Errorf("submission: read page 62: %w", classify(err))
		}
		var slugs []string
		for _, u := range cgp.DialogURLs(html) {
			path := strings.SplitN(u, "?", 2)[0]
			slugs = append(slugs, pathSlug(path))
			if strings.HasSuffix(path, "centralized-gateway-portal/info") {
				r.log("page 62 shows the broker request recorded; its \"Submit Profile\" opens the declaration, which is sent now")
				return u, nil
			}
		}
		r.log("page 62 shows the broker request recorded and offers no declaration (dialogs=%s)", strings.Join(slugs, ","))
		return "", r.holdForOps("asset_class", []Problem{{Section: "asset_class", Message: "CDC shows the broker request as already sent. pyPSX does not send updates to it yet, so nothing was pressed.", Ref: "known-issues #258"}})
	}
	if sentRequestView(items) {
		return "", r.holdForOps("asset_class", []Problem{{Section: "asset_class", Message: "CDC shows the broker request as already sent and the application submitted. pyPSX does not send updates to it yet, so nothing was pressed.", Ref: "known-issues #258"}})
	}
	category, categoryCode, ok := categoryItem(items)
	if !ok {
		return "", r.holdForOps("asset_class", []Problem{{Section: "asset_class", Message: "CDC's broker request offers no \"Both Conventional & Shariah Compliant\" category, so nothing was sent. pyPSX's team checks it."}}) // page 62
	}
	answers := cgp.BrokerTagAnswers{
		AssetClass: "SM", IntermediaryCategory: categoryCode, CategoryItem: category, BrokerCode: broker.Code, IntermediaryCode: broker.IntermediaryID,
		AccountType:         r.app.AccountType,
		ConsentShareProfile: r.p.ConsentShareProfile, TermsAccepted: r.p.TermsAccepted, IntermediaryDocsAccepted: true,
		RiskAnswers: riskAnswers(items, r.dateOfBirth(d), savedRiskAnswers(d)),
	}
	if answers.AccountType == "" {
		answers.AccountType = cgp.AccountAsaan
	}
	if v, e := liveConsentVersion(r.ctx, r.st, r.job, sess, pageURL, "62"); e == nil {
		r.log("page 62 terms recorded (version %.12s)", v)
	}
	r.phase("submit_profile")
	res, err := flow.SubmitProfile(r.ctx, pageURL, answers)
	if err != nil {
		if e := classify(err); worker.IsTerminal(e) {
			return "", r.actionRequired("submit_profile", []Problem{{Section: "submit_profile", Message: e.Error()}})
		}
		return "", fmt.Errorf("submission: submit profile: %w", err)
	}
	_ = r.st.UpdateProgress(r.ctx, r.job.Tenant, r.job.ApplicationID, "62")
	decl := cgp.DialogOpenURL(res.Redirect)
	r.log("page 62 Submit Profile: CDC opened %s", pathSlug(strings.SplitN(decl, "?", 2)[0]))
	if !strings.Contains(decl, "centralized-gateway-portal/info") {
		return "", nil
	}
	return decl, nil
}

// categoryItem is where page 62 takes the intermediary category and the code of
// "Both Conventional & Shariah Compliant" there, from a read of the page. The
// page opened after approval names it P62_INTERMEDIARY_CATEGORY; the page opened
// from the hub (2026-10-30) P62_INTERMEDIARY_CATEGORY_STP. A list that has
// neither CS nor that label is not guessed at: ok is false.
func categoryItem(items []cgp.PageSchemaItem) (name, code string, ok bool) {
	var hub *cgp.PageSchemaItem
	for i := range items {
		switch items[i].ID {
		case cgp.CategoryItemApproved:
			code, ok = categoryCode(items[i])
			return cgp.CategoryItemApproved, code, ok
		case cgp.CategoryItemHub:
			hub = &items[i]
		}
	}
	if hub == nil {
		// Not in the read (a radio group can render late): the name pyPSX has
		// always sent; CDC's answer to the submit says if it is wrong.
		return cgp.CategoryItemApproved, "CS", true
	}
	code, ok = categoryCode(*hub)
	return cgp.CategoryItemHub, code, ok
}

func categoryCode(it cgp.PageSchemaItem) (string, bool) {
	want := strings.ToLower(cgp.IntermediaryCategoryLabels["CS"])
	real := 0
	for _, o := range it.Options {
		if strings.TrimSpace(o.Code) == "" {
			continue
		}
		real++
		label := strings.ToLower(strings.Join(strings.Fields(o.Label), " "))
		if o.Code == "CS" || label == want || strings.Contains(label, "conventional") && strings.Contains(label, "shariah") {
			return o.Code, true
		}
	}
	return "CS", real == 0
}

// schemaShape is a page read as structure only: each item's id, kind, shown
// (V), required (R), locked (L) and option count, in page order. Never values.
func schemaShape(items []cgp.PageSchemaItem) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		flags := ""
		for _, f := range []struct {
			on bool
			c  string
		}{{it.Visible, "V"}, {it.Required, "R"}, {it.Readonly, "L"}} {
			if f.on {
				flags += f.c
			}
		}
		parts = append(parts, fmt.Sprintf("%s:%s:%s:%d", it.ID, it.Kind, flags, len(it.Options)))
	}
	return strings.Join(parts, " ")
}

// riskAnswers fills page 62's risk questions from CDC's live choices.
func riskAnswers(items []cgp.PageSchemaItem, dob string, saved map[string]string) map[string]string {
	out := map[string]string{}
	risk := map[string]bool{}
	for _, id := range cgp.RiskItems {
		risk[id] = true
	}
	for _, it := range items {
		if !risk[it.ID] {
			continue
		}
		live := make([]reference.Option, 0, len(it.Options))
		for _, o := range it.Options {
			live = append(live, reference.Option{Value: o.Code, Label: o.Label})
		}
		answer := reference.MatchRiskAnswer(it.ID, saved[it.ID], live)
		if answer == "" && it.ID == "P62_AGE_BRACKET" {
			answer = reference.MatchRiskAnswer(it.ID, reference.AgeBracket(dob, time.Now()), live)
		}
		if answer == "" {
			answer = reference.SecondChoice(live)
		}
		if answer != "" {
			out[it.ID] = answer
		}
	}
	return out
}

// savedRiskAnswers are any page 62 answers saved with the form, by CDC item.
func savedRiskAnswers(d store.Draft) map[string]string {
	out := map[string]string{}
	var section struct{ Answers map[string]any }
	_ = json.Unmarshal(d.Sections["broker"], &section)
	for k, v := range section.Answers {
		if s, ok := v.(string); ok && s != "" {
			if item := reference.RiskItemByKey[k]; item != "" {
				out[item] = s
			}
		}
	}
	return out
}

// dateOfBirth: the saved answer, else NADRA's value from the form read.
func (r *runner) dateOfBirth(d store.Draft) string {
	var personal map[string]map[string]any
	_ = json.Unmarshal(d.Sections["personal"], &personal)
	if v, _ := personal["details"]["date_of_birth"].(string); v != "" {
		return v
	}
	raw, _ := r.st.GetPortalFacts(r.ctx, r.job.Tenant, r.job.ApplicationID)
	nadra, _ := store.FactsFromJSON(raw)["nadra"].(map[string]any)
	p, _ := nadra["personal"].(map[string]any)
	v, _ := p["P52_DATE_OF_BIRTH"].(string)
	return v
}

// brokerTag runs page 62 with the saved broker_tag section, or the defaults with
// the consent given at submit.
func (r *runner) brokerTag(h worker.Handler, d store.Draft) error {
	if BrokerHeld(r.app.CNIC) { // a held test identity (hold.go)
		r.log("broker request held for this test identity")
		return nil
	}
	body := map[string]any{}
	if raw, ok := d.Sections["broker_tag"]; ok {
		_ = json.Unmarshal(raw, &body)
	}
	answers, _ := body["answers"].(map[string]any)
	if answers == nil {
		answers = map[string]any{}
	}
	// The broker the application was opened for (reference.Brokers).
	if b, ok := reference.BrokerByCode(r.app.BrokerCode); ok {
		if v, _ := answers["broker_code"].(string); v == "" {
			answers["broker_code"] = b.Code
		}
		if v, _ := answers["intermediary_code"].(string); v == "" {
			answers["intermediary_code"] = b.IntermediaryID
		}
	}
	if _, ok := answers["consent_share_profile"]; !ok {
		answers["consent_share_profile"] = r.p.ConsentShareProfile
	}
	if _, ok := answers["terms_accepted"]; !ok {
		answers["terms_accepted"] = r.p.TermsAccepted
	}
	body["answers"] = answers
	raw, _ := json.Marshal(body)
	return r.page("broker_tag", h, raw, nil)
}

func (r *runner) markSubmitted() {
	if moved, err := r.st.TransitionStatus(r.ctx, r.job.Tenant, r.job.ApplicationID, ledger.Submitted); err != nil {
		r.log("could not mark SUBMITTED: %v", err)
	} else if moved {
		r.log("application marked SUBMITTED")
	}
}

// finish reads CDC's reference id and status and records the outcome.
func (r *runner) finish(detail string) error {
	r.phase("done")
	out := map[string]any{"ok": true, "sub_step": "submission", "detail": detail, "completed": r.done,
		"took_seconds": int(time.Since(r.started).Seconds())}
	if home, err := r.readHome(); err == nil {
		home = brokerHome(home, r.app)
		for _, a := range home.Applications {
			out["reference_id"], out["cgp_status"] = a.TranID, a.Status
			break
		}
		recordCDC(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, home)
	} else {
		r.log("final home read failed (the submission itself went through): %v", err)
	}
	setJobResult(r.ctx, r.st, r.job.ID, mustJSON(out))
	_ = r.st.SetLastError(r.ctx, r.job.Tenant, r.job.ApplicationID, "")
	return r.st.UpdateProgress(r.ctx, r.job.Tenant, r.job.ApplicationID, "submitted")
}

// recordCDC stores CDC's status text, reference and discrepancies on the
// application (dashboard / admin read them without CDC traffic).
func recordCDC(ctx context.Context, st store.Store, tenant, appID string, home cgp.ResumeState) {
	var status, ref string
	app, err := st.GetApplication(ctx, tenant, appID)
	if err != nil {
		return
	}
	if emptyHome(app, home) { // every reader of home (status scan, resume, submission)
		return
	}
	whole := home // noteHome reads every row: #510 tells another broker's apart (homeReading)
	home = brokerHome(home, app)
	for _, a := range home.Applications {
		status, ref = a.Status, a.TranID
		break
	}
	var disc json.RawMessage
	if home.HasDiscrepancy() {
		disc, _ = json.Marshal(home.Discrepancies)
		if string(disc) == "null" {
			disc = json.RawMessage(`[]`)
		}
	}
	if st.RecordCDCStatus(ctx, tenant, appID, status, ref, disc, time.Now()) == nil {
		afterCDCReading(ctx, app, status, ref, disc)
		recordReviewErrors(ctx, st, app, status, disc)
	}
	noteHome(ctx, st, app, whole) // the canonical state (state_truth.go); it scopes to this broker itself
}

// recordReviewErrors writes CDC's review outcome to the partners' error log
// (store.ErrorLog; owner, 2026-11-21: partners see "the cdc's actual rejection
// reason" as a kind and category, never CDC's words) when it is new: the
// application turned rejected, or the set of parts CDC asks to correct changed.
// One entry per part (errlog.ReviewCategory of CDC's section and field heading).
func recordReviewErrors(ctx context.Context, st store.Store, prev store.Application, status string, disc json.RawMessage) {
	el, ok := st.(store.ErrorLog)
	if !ok {
		return
	}
	parts := func(raw json.RawMessage) map[string]bool {
		var list []cgp.Discrepancy
		_ = json.Unmarshal(raw, &list)
		out := map[string]bool{}
		for _, d := range list {
			out[errlog.ReviewCategory(d.Section+" "+d.FieldName)] = true
		}
		return out
	}
	now, before := parts(disc), parts(prev.Discrepancies)
	low := strings.ToLower(status)
	kind := ""
	switch {
	case strings.Contains(low, "rejected") || strings.Contains(low, "declined"):
		if strings.EqualFold(prev.CDCStatus, status) {
			return
		}
		kind = errlog.CDCRejected
	case len(now) > 0 || strings.Contains(low, "tbr"):
		if strings.EqualFold(prev.CDCStatus, status) && maps.Equal(now, before) {
			return
		}
		kind = errlog.CDCCorrection
	default:
		return
	}
	if len(now) == 0 {
		now["application"] = true
	}
	at := time.Now().UTC()
	var entries []store.ErrorEntry
	for _, cat := range slices.Sorted(maps.Keys(now)) {
		entries = append(entries, store.ErrorEntry{At: at, Tenant: prev.Tenant, ApplicationID: prev.ID, Source: errlog.SourceReview, Kind: kind, Category: cat, Step: "status"})
	}
	_ = el.RecordErrors(ctx, entries)
}

func anyTBR(s cgp.ResumeState) bool {
	for _, a := range s.Applications {
		if a.IsTBR() {
			return true
		}
	}
	return false
}

// brokerTagged: CDC's status names the intermediary once page 62 went through
// ("Approval Pending at Intermediary"; Python checks the same word).
func brokerTagged(s cgp.ResumeState) bool {
	for _, a := range s.Applications {
		if strings.Contains(strings.ToLower(a.Status), "intermediary") {
			return true
		}
	}
	return false
}

func applicantName(d store.Draft) string {
	var pp personalPayload
	if raw, ok := d.Sections["personal"]; ok {
		_ = json.Unmarshal(raw, &pp)
	}
	if pp.Details == nil {
		pp.Details = pp.Personal
	}
	if pp.Details != nil && strings.TrimSpace(pp.Details.FullName) != "" {
		return pp.Details.FullName
	}
	return "Applicant"
}

// SubmissionLane is the submission runner's lane. One job drives every page, so
// it gets a long deadline; two workers let two applicants submit at once.
func SubmissionLane(d Deps) worker.Lane {
	h := SubmissionHandlers{
		Personal:    Personal(d.Identity, d.Store, d.Provinces),
		Profession:  Profession(d.Identity, d.Store),
		Nominee:     Nominee(d.Identity, d.Store),
		Zakat:       Zakat(d.Identity, d.Store),
		Fatca:       Fatca(d.Identity, d.Store),
		Sdd:         Sdd(d.Identity, d.Store),
		Review:      Review(d.Identity, d.Store),
		Declaration: Declaration(d.Identity, d.Store),
		BrokerTag:   BrokerTag(d.Identity, d.Store),
	}
	return worker.Lane{
		Name: "submission-runner", Page: "pages 52 → 54 → 55 → documents → 90 → 86 → 62 (whole application)",
		Handlers:   map[string]worker.Handler{SubmissionStep: Submission(d.Identity, d.Store, h)},
		Workers:    2,
		JobTimeout: 20 * time.Minute,
	}
}

// docSize is a saved document's size: its bytes when loaded, else the stored size.
func docSize(d store.DraftDocument) int {
	if len(d.Data) > 0 {
		return len(d.Data)
	}
	return d.Size
}

// hubForwardReady makes sure the hub's "Submit Asset Class" can be pressed (see
// submitProfile). A hub that cannot be read is left to the press as before.
func (r *runner) hubForwardReady(sess cgp.IdentitySession, instance string) error {
	hub := cgp.HubPath
	if instance != "" {
		hub += "?session=" + instance
	}
	read := func() (bool, bool) {
		html, err := cgp.MapGet(r.ctx, sess, hub)
		if err != nil {
			return false, false
		}
		found, disabled := cgp.HubForwardState(html)
		noteHub(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, nil, hubButton(found, disabled))
		return found, disabled
	}
	found, disabled := read()
	if !found || !disabled {
		return nil
	}
	r.log("hub: %q is disabled; pressing page 50.4's Verify IBAN & Proceed Next again", cgp.HubForwardLabel)
	pressed := r.pressIBANAgain(sess, instance)
	if _, disabled = read(); !disabled {
		r.log("hub: %q enabled after the page-50.4 press", cgp.HubForwardLabel)
		return nil
	}
	// Why, for the person and the partner (partner report H53, 2026-11-23): on
	// 10bcfca1 the button stayed disabled while CDC's RAAST check said N, so an IBAN
	// CDC has not verified is named; otherwise CDC's reason is not known.
	kind := errlog.CDCHeld
	if r.iban != nil && !*r.iban {
		kind = errlog.IBANNotVerified
	}
	return r.actionRequiredKind("asset_class", kind, []Problem{{Section: "asset_class", Message: "CDC keeps \"" + cgp.HubForwardLabel + "\" disabled (page 50.4 pressed again: " + pressed + "). Nothing was submitted; a person must check the application on CDC."}})
}

// pressIBANAgain presses page 50.4's "Verify IBAN & Proceed Next" with the IBAN on
// CDC's page and the bank name CDC gives for it. It says what happened, in words.
func (r *runner) pressIBANAgain(sess cgp.IdentitySession, instance string) string {
	f := cgp.IdentityFlow{S: sess}
	c := cgp.IdentityContext{CNIC: cgp.Digits(r.app.CNIC), Instance: instance, AccountType: r.app.AccountType}.WithStep(cgp.StepIBAN)
	vs, err := f.ReadState(r.ctx, c)
	if err != nil {
		return "page 50.4 did not open"
	}
	iban := cgp.NormalizeIBAN(vs.IBANValue)
	if iban == "" {
		return "no IBAN on CDC's page"
	}
	bank, _ := f.LookupBankName(r.ctx, c, iban)
	if bank == "" {
		return "CDC gave no bank name"
	}
	if _, err := f.VerifyIBAN(r.ctx, c, iban, bank); err != nil && !isIBANAlreadyVerified(err) {
		return "CDC refused it: " + maskDigits.ReplaceAllString(err.Error(), "#")
	}
	r.checkIBAN(sess, instance, "after page 50.4 was pressed again")
	return "CDC took it"
}

// checkIBAN reads page 50.4's IBAN verdict and logs its four signals (CDC_PROTECTED
// I6). Owner, 2026-11-23: CDC answers the IBAN press nearly at once, on the page
// refresh after it ("Your IBAN has been verified successfully." with a tick); if
// pyPSX did not get that answer then, it checks again at submission. A verified
// IBAN is written onto the newest IBAN step the identity step left unconfirmed,
// so the journey's cdc_checks.iban says verified. Not verified, nothing changes:
// the submission goes on, as CDC lets it (option A, known-issues #453).
func (r *runner) checkIBAN(sess cgp.IdentitySession, instance, when string) {
	f := cgp.IdentityFlow{S: sess}
	c := cgp.IdentityContext{CNIC: cgp.Digits(r.app.CNIC), Instance: instance, AccountType: r.app.AccountType}.WithStep(cgp.StepIBAN)
	vs, err := f.ReadState(r.ctx, c)
	if err != nil {
		r.log("IBAN %s: page 50.4 not read", when)
		return
	}
	r.log("IBAN %s: %s", when, vs.IBANSignals)
	notePage50(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, "iban_read", "", vs, r.app.AccountType)
	if vs.IBAN == nil {
		return
	}
	r.iban = vs.IBAN
	// Both ways (partner report H53, 2026-11-23): 10bcfca1's journey said "verified"
	// from a read of 2026-11-20 while CDC's RAAST check said N on 2026-11-23.
	at := time.Now().UTC().Format("2006-01-02 15:04 UTC")
	if *vs.IBAN && recordIBANVerdict(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, true, "CDC verified it "+when+", "+at) {
		r.log("IBAN %s: CDC has verified it now; the IBAN step's warning is cleared", when)
	}
	if !*vs.IBAN && recordIBANVerdict(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, false, "CDC has not verified it "+when+", "+at) {
		r.log("IBAN %s: CDC has not verified it; the IBAN step now says so", when)
	}
}

// recordIBANVerdict writes CDC's IBAN verdict read later onto the newest completed
// IBAN step: verified clears its warning (iban_verified true), not verified sets
// it (iban_verified false), so the journey's cdc_checks.iban follows CDC. The
// step's detail keeps what was seen at the press, with note added. It reports
// whether the step changed; a step already saying the same is left alone.
func recordIBANVerdict(ctx context.Context, st store.Store, tenant, appID string, verified bool, note string) bool {
	jobs, err := st.ListJobs(ctx, tenant, appID)
	if err != nil {
		return false
	}
	var newest *store.Job
	for i, j := range jobs {
		var p struct {
			SubStep string `json:"sub_step"`
		}
		_ = json.Unmarshal(j.Payload, &p)
		if j.Step == "identity" && j.Status == store.JobCompleted && p.SubStep == "iban_verify" && (newest == nil || j.UpdatedAt.After(newest.UpdatedAt)) {
			newest = &jobs[i]
		}
	}
	if newest == nil {
		return false
	}
	var res map[string]any
	if json.Unmarshal([]byte(newest.Result), &res) != nil {
		return false
	}
	if was, said := res["iban_verified"].(bool); (verified && (!said || was)) || (!verified && said && !was) {
		return false // already says so (a step with no verdict counts as verified)
	}
	res["iban_verified"] = verified
	detail, _ := res["detail"].(string)
	res["detail"] = strings.TrimSpace(detail + " Later: " + note + ".")
	setJobResult(ctx, st, newest.ID, mustJSON(res))
	return true
}

// SubmissionDeadLetter tells the owner when a submission ends without reaching CDC,
// whatever the reason (owner, 2026-11-23: "i dont want a repeat of yesterday"; on
// 2026-11-22 a failed submission was found by the partner, not by pyPSX). Wired as
// the worker's OnDeadLetter. No CNIC, name or answer: the application id's start,
// the phase reached and the reason, digits masked.
func SubmissionDeadLetter(st store.Store) func(job store.Job, reason string) {
	return func(job store.Job, reason string) {
		if job.Step != SubmissionStep {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		phase := ""
		if got, err := st.GetJob(ctx, job.Tenant, job.ApplicationID, job.ID); err == nil {
			var res struct {
				Phase     string   `json:"phase"`
				Completed []string `json:"completed"`
			}
			if json.Unmarshal([]byte(got.Result), &res) == nil {
				phase = res.Phase
				if len(res.Completed) > 0 {
					phase += " (done: " + strings.Join(res.Completed, ", ") + ")"
				}
			}
		}
		id := job.ApplicationID
		if len(id) > 8 {
			id = id[:8]
		}
		alertOwner(ctx, "pyPSX KYC: a submission did not reach CDC ("+id+")",
			"A submission job ended without the application reaching CDC.\n\nApplication: "+id+"\nStopped at: "+phase+"\nReason: "+maskDigits.ReplaceAllString(reason, "#")+
				"\n\nThe person's page says it was not sent (journey review, submission failed). Check the application before they try again.\n")
	}
}

// confirmHome reads CDC's home right after page 87 and records it (status,
// reference, the canonical truth), so the application reads submitted at once.
func (r *runner) confirmHome() {
	home, err := r.readHome()
	if err != nil {
		r.log("home after the declaration not read (the status check reads it later): %v", err)
		return
	}
	recordCDC(r.ctx, r.st, r.job.Tenant, r.job.ApplicationID, home)
}
