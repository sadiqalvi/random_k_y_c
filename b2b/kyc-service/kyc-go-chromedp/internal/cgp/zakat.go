package cgp

import (
	"context"
	"html"
	"regexp"
	"sort"
	"strings"
)

// Zakat declaration — CGP page 54, sub-step 4 (Go port of flow/zakat.py).
//
// The real fourth sub-step of page 54, whose advance is Proceed_mobile (the button
// the nominee step deliberately does NOT fire). Decoded from live probes:
//
//	status 5 (deductible)      date hidden,  required, no document
//	status 6 (non-deductible)  date SHOWN,   required, CZ-50 form
//	status 7 (not applicable)  no date, religion required, affidavit (page 146)
//
// So for 6 the declaration date is a real, user-entered field CGP renders;
// for 5 and 7 it is hidden — writing a date left over from an earlier answer into a
// field the applicant is no longer shown would violate the never-write-a-hidden-
// field rule (flow/items.py). Status 7 showed a date until at least 2026-11-02; read
// live 2026-11-07 on a Sahulat and a Normal account it shows P54_ZAKAT_RELIGION
// instead, and a link to the electronic affidavit (page 146), which CDC requires
// before it lets the page go on. The _1 companions are CGP's own as-of stamps, left
// alone. Statuses 6 and 7 each ask for a follow-up document (CZ-50 / affidavit),
// which land in the generic "other document" slots — see flow/documents.py.

// ZakatPage is page 54 (the other-details page, shared with profession/nominee).
const ZakatPage = ProfessionPage

// ZakatStatus is the verbatim page-54 step-4 render (code → label).
var ZakatStatus = map[string]string{
	"5": "MUSLIM ZAKAT DEDUCTIBLE",
	"6": "MUSLIM ZAKAT NON-DEDUCTIBLE",
	"7": "NOT APPLICABLE",
}

// ZakatDateShownFor is the set of statuses whose declaration date CGP renders (6).
// Status 5 hides the box (probed live 2026-08-22), and status 7 since it asks for
// the religion instead (read live 2026-11-07).
var ZakatDateShownFor = map[string]bool{"6": true}

// ZakatReligionFor is the status that asks for the religion and the affidavit.
const ZakatReligionFor = "7"

// AffidavitSlug is the electronic affidavit's route (page 146, read 2026-11-07).
const AffidavitSlug = "affidavit-solemn-affirmation-form"

// reAffidavitDialog finds the signed address on page 54.4's "clicking here" link.
var reAffidavitDialog = regexp.MustCompile(`apex\.navigation\.dialog\('([^']*` + AffidavitSlug + `[^']*)'`)

// AffidavitDialogURL is the affidavit's dialog address on page 54.4, "" when CDC
// does not offer it. CDC signs it per render: it is read, never built.
func AffidavitDialogURL(html string) string {
	m := reAffidavitDialog.FindStringSubmatch(unescapeAPEX(html))
	if m == nil {
		return ""
	}
	return unescapeAPEX(m[1])
}

// AffidavitOpener types the religion on 54.4 and clicks CDC's affidavit link, as a person
// does, and returns the affidavit's address and page. It submits nothing.
type AffidavitOpener interface {
	OpenAffidavit(ctx context.Context, pageURL, religion string) (dialogURL, html string, err error)
}

// affidavitSpace folds white space, which CDC's page draws as it likes.
func affidavitSpace(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// AffidavitShows reports whether html is page 146 with the religion filled in: its item
// P146_RELIGION, or CDC's own sentence "(Religion: ...)". A religion elsewhere on the page
// (an address, a name) does not count.
func AffidavitShows(page, religion string) bool {
	want := affidavitSpace(religion)
	if want == "" || ReadItems(page, []string{"pFlowStepId"})["pFlowStepId"] != "146" {
		return false
	}
	if affidavitSpace(html.UnescapeString(ReadItems(page, []string{"P146_RELIGION"})["P146_RELIGION"])) == want {
		return true
	}
	m := reAffidavitReligion.FindStringSubmatch(html.UnescapeString(reTags.ReplaceAllString(page, " ")))
	return m != nil && affidavitSpace(m[1]) == want
}

var reAffidavitReligion = regexp.MustCompile(`(?i)\(\s*religion\s*:([^)]*)\)`)

// ZakatDocumentRequired maps the statuses that ask for a supporting document.
var ZakatDocumentRequired = map[string]string{
	"6": "Zakat Declaration CZ-50 form",
	"7": "Affidavit / Solemn Affirmation",
}

// ZakatAnswers is page 54 sub-step 4's answer set.
type ZakatAnswers struct {
	Status          string // "5" | "6" | "7"
	DeclarationDate string // normally left to CGP; user-entered for 6
	// Religion is for status 7 (read live 2026-11-07). CDC's electronic affidavit
	// (page 146) is then sent with it, with no question of its own: owner,
	// 2026-11-07, "make the tick automatic, and the user does not need to see this
	// extra popup ... from the users point, they simply enter religion and then press
	// submit". CDC fills it from the saved answers (religion, date).
	Religion string
}

// ZakatItems builds page 54 sub-step 4's payload. Deliberately does NOT validate
// the status (a draft of a not-yet-chosen status is legitimate; refusing an unknown
// status is ZakatFlow.Submit's job). The date is sent only for the two statuses
// CGP renders it for, then through the answered-only rule.
func ZakatItems(a ZakatAnswers) map[string]string {
	items := map[string]string{"P54_ZAKAT_STATUS": a.Status}
	if strings.TrimSpace(a.DeclarationDate) != "" && ZakatDateShownFor[a.Status] {
		items["P54_ZAKAT_DECLARATION_DATE"] = ToCGPDate(a.DeclarationDate)
	}
	if a.Status == ZakatReligionFor {
		items["P54_ZAKAT_RELIGION"] = strings.TrimSpace(a.Religion)
	}
	return answeredOnly(items)
}

// ZakatFlow drives CGP page 54 sub-step 4 over a Session.
type ZakatFlow struct{ S Session }

// Submit answers the Zakat page and advances off page 54 with Proceed_mobile. url
// may come from the nominee step's redirect, honoured only when it names sub-step 4
// (CGP's intra-page redirects carry no sub-step; following one blindly lands on the
// nominee sub-step). P54_CURRENT_STEP=4 is merged here — it says which sub-step is
// being ADVANCED, not one of the answers, so it is not in ZakatItems (the draft
// path). Refuses an unknown status before spending a render + single-use token.
func (f ZakatFlow) Submit(ctx context.Context, cnic, instance, url string, a ZakatAnswers) (SubmitResult, error) {
	if _, ok := ZakatStatus[a.Status]; !ok {
		return SubmitResult{}, &StepError{Page: "54", Request: "Proceed_mobile",
			Message: "unknown Zakat status " + a.Status + "; expected one of " + zakatStatusList()}
	}
	if a.Status == ZakatReligionFor {
		if err := f.submitAffidavit(ctx, cnic, instance, url, a); err != nil {
			return SubmitResult{}, err
		}
	}
	items := ZakatItems(a)
	items["P54_CURRENT_STEP"] = "4"
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: AdvanceURL(url, ZakatPage, "p54", cnic, instance, "4"), PageID: "54",
		Request: "Proceed_mobile", Items: items, ExpectRedirect: true,
	})
}

// submitAffidavit sends CDC's electronic affidavit for status 7. CDC writes the
// person's name, father's name, age, address and religion into it from what is saved,
// so the religion is saved as a draft first; then the page is read for the dialog's
// signed address and page 146's Submit is pressed. Without it CDC answers "Affidavit
// / Solemn Affirmation Form must be submitted to proceed".
func (f ZakatFlow) submitAffidavit(ctx context.Context, cnic, instance, url string, a ZakatAnswers) error {
	if strings.TrimSpace(a.Religion) == "" {
		return NewValidationError("54", "Proceed_mobile", []string{"zakat not applicable: enter your religion"})
	}
	pageURL := AdvanceURL(url, ZakatPage, "p54", cnic, instance, "4")
	if _, err := SaveDraft(ctx, f.S, pageURL, "54", "4", ZakatItems(a)); err != nil {
		return err
	}
	// CDC writes the religion into the affidavit only when its link is clicked: the click
	// sends P54_ZAKAT_RELIGION, and a saved draft does not keep it (read live on 9899,
	// 2026-12-03; known-issues #519). Opened by its address, the statement read
	// "Non-Muslim (Religion: )".
	opener, ok := f.S.(AffidavitOpener)
	if !ok {
		return &StepError{Page: "146", Request: "Submit", Message: "the affidavit cannot be opened as CDC needs it, so it was not submitted"}
	}
	dialog, affidavit, err := opener.OpenAffidavit(ctx, pageURL, strings.TrimSpace(a.Religion))
	if err != nil {
		return err
	}
	if dialog == "" {
		return &StepError{Page: "54", Request: "Proceed_mobile", Message: "CDC did not offer the affidavit on page 54.4"}
	}
	if !AffidavitShows(affidavit, a.Religion) {
		return &StepError{Page: "146", Request: "Submit", Message: "CDC's affidavit does not show the religion given, so it was not submitted"}
	}
	_, err = mappedSubmit(ctx, f.S, SubmitSpec{URL: dialog, PageID: "146", Request: "Submit", Items: map[string]string{}, ExpectRedirect: true})
	return err
}

func zakatStatusList() string {
	keys := make([]string, 0, len(ZakatStatus))
	for k := range ZakatStatus {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+" ("+ZakatStatus[k]+")")
	}
	return strings.Join(parts, ", ")
}
