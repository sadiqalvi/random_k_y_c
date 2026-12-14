package cgp

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Resume / status reader — port of flow/resume.py's home-page parse + ResumeNavigator.
// After a submitted application is reviewed by CDC compliance, any objection lands
// in home's **"Profile Discrepancies"** grid, and the application is put back into
// an editable "TBR" (to-be-rectified) state. This is where "does my submitted form
// show the right errors" is actually answered — each row names the flagged field,
// its section, and the reviewer's free-text note (e.g. "PLS UPLOAD CNIC OF BOTH").

// HomePath is the post-login resume hub.
const HomePath = "/cdc/cgp/r/centralized-gateway-portal/home"

// PageBySlug maps home nav slugs to APEX page ids (flow/resume.py PAGE_BY_SLUG).
var PageBySlug = map[string]string{
	"profile-validation": "50",
	"personal-info":      "52",
	"other-details":      "54",
	"risk-profiling":     "55",
	"investor-documents": "67",
	"cgp-asset-class":    "62",
	"review":             "90",
}

// SlugByPage is the reverse of PageBySlug.
var SlugByPage = func() map[string]string {
	m := make(map[string]string, len(PageBySlug))
	for s, p := range PageBySlug {
		m[p] = s
	}
	return m
}()

// FlowOrder is the order CGP walks pages so "furthest reachable" has meaning.
var FlowOrder = []string{"50", "52", "54", "55", "67", "90", "86", "62"}

// Discrepancy is one row of home's Profile Discrepancies grid.
type Discrepancy struct {
	FieldName   string `json:"field_name,omitempty"`
	Section     string `json:"section,omitempty"`
	Note        string `json:"note,omitempty"` // the reviewer's instruction
	ResolveURL  string `json:"resolve_url,omitempty"`
	ResolvePage string `json:"resolve_page,omitempty"`
}

// HomeStatus is the subset of the resume state that answers "where does this
// application stand, and what did CDC flag".
type HomeStatus struct {
	DiscrepancyFlag bool          `json:"discrepancy_flag"` // home's P1_DISCREPANCY_CHECK == "1"
	Discrepancies   []Discrepancy `json:"discrepancies,omitempty"`
}

// HasDiscrepancy reports whether CDC compliance raised anything to rectify — either
// home's own flag is set or the grid actually parsed rows (either alone suffices).
func (h HomeStatus) HasDiscrepancy() bool {
	return h.DiscrepancyFlag || len(h.Discrepancies) > 0
}

var (
	// P1_DISCREPANCY_CHECK: home sets this hidden item to "1" when compliance has
	// raised at least one discrepancy on this profile (verified live 2026-09-15).
	reDiscrepancyFlag = regexp.MustCompile(`(?i)id="P1_DISCREPANCY_CHECK"[^>]*\bvalue="([^"]*)"`)
	reIGModel         = regexp.MustCompile(`var\s+gIg\w*data\s*=\s*\{`)
	reIGValues        = regexp.MustCompile(`(?s)"values"\s*:\s*\[(.*?)\]\s*,\s*"(?:firstRow|moreData|totalRows)"`)
	reMetaStart       = regexp.MustCompile(`\{\s*"salt"`)
	reStrCell         = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
	reEditURL         = regexp.MustCompile(`(?i)"EDIT"\s*:\s*\{\s*"url"\s*:\s*"([^"]+)"`)
	reGVRow           = regexp.MustCompile(`(?is)<tr[^>]*\ba-GV-row\b[^>]*>.*?</tr>`)
	reGVCell          = regexp.MustCompile(`(?is)<td[^>]*\ba-GV-cell\b[^>]*>(.*?)</td>`)
	reHref            = regexp.MustCompile(`(?i)href="([^"]+)"`)
)

// ParseHomeStatus reads the discrepancy flag + grid out of the home HTML.
func ParseHomeStatus(html string) HomeStatus {
	st := HomeStatus{}
	if m := reDiscrepancyFlag.FindStringSubmatch(html); m != nil {
		st.DiscrepancyFlag = strings.TrimSpace(m[1]) == "1"
	}
	st.Discrepancies = ParseDiscrepancies(html)
	return st
}

// ParseDiscrepancies extracts the grid rows from whichever form the page carries —
// the APEX Interactive Grid JS data model first (server-rendered home only ships
// the model, not the built <tr> rows), the rendered DOM rows second. De-duped by
// (field, note).
func ParseDiscrepancies(html string) []Discrepancy {
	rows := parseDiscrepancyModel(html)
	if len(rows) == 0 {
		rows = parseDiscrepancyDOM(html)
	}
	var out []Discrepancy
	seen := map[string]bool{}
	for _, d := range rows {
		key := d.FieldName + "\x00" + d.Note
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, d)
	}
	return out
}

// reJSUnicode is a JavaScript \uXXXX escape. CDC's grid model writes an apostrophe as
// ' and & as & (read live 2026-12-09 on b4931fa1: "Father's/Husband's
// Name"). They were kept as text, and the masked views then hid the digits.
var reJSUnicode = regexp.MustCompile(`\\u([0-9a-fA-F]{4})`)

func jsUnescape(s string) string {
	s = reJSUnicode.ReplaceAllStringFunc(s, func(m string) string {
		var r rune
		fmt.Sscanf(m[2:], "%04x", &r)
		return string(r)
	})
	r := strings.NewReplacer(`\/`, "/", `&`, "&", "&amp;", "&")
	return r.Replace(s)
}

// parseDiscrepancyModel reads the IG JS model. Column layout (verified live):
//
//	[ "", <field_code>, "<Field Name>", <acct_desc>, "<page>", "<step>",
//	  "A", "<Section>", <field_code>, "<Discrepancy note>", {metadata} ]
//
// The note is the last string cell before the metadata; the section is two cells
// before it; the resolve url is fields.EDIT.url in the metadata.
func parseDiscrepancyModel(html string) []Discrepancy {
	var out []Discrepancy
	for _, mv := range reIGModel.FindAllStringIndex(html, -1) {
		end := mv[1]
		hi := end + 40000
		if hi > len(html) {
			hi = len(html)
		}
		seg := html[end:hi]
		vm := reIGValues.FindStringSubmatch(seg)
		if vm == nil {
			continue
		}
		valuesTxt := vm[1]
		for _, sm := range reMetaStart.FindAllStringIndex(valuesTxt, -1) {
			metaStart := sm[0]
			rowStart := strings.LastIndex(valuesTxt[:metaStart], "[")
			if rowStart == -1 {
				continue
			}
			var cells []string
			for _, c := range reStrCell.FindAllStringSubmatch(valuesTxt[rowStart:metaStart], -1) {
				cells = append(cells, jsUnescape(c[1]))
			}
			if len(cells) == 0 {
				continue
			}
			var resolveURL string
			if em := reEditURL.FindStringSubmatch(valuesTxt[metaStart:]); em != nil {
				resolveURL = jsUnescape(em[1])
			}
			note := cells[len(cells)-1]
			section := ""
			if len(cells) >= 3 {
				section = cells[len(cells)-3]
			}
			fieldName := cells[0]
			if len(cells) > 3 {
				fieldName = cells[2]
			}
			if note == "" && resolveURL == "" {
				continue
			}
			out = append(out, Discrepancy{
				FieldName: fieldName, Section: section, Note: note,
				ResolveURL: resolveURL, ResolvePage: ResolvePageFromURL(resolveURL),
			})
		}
	}
	return out
}

// parseDiscrepancyDOM is the fallback for a page that serves the grid already built.
func parseDiscrepancyDOM(html string) []Discrepancy {
	var out []Discrepancy
	for _, tr := range reGVRow.FindAllString(html, -1) {
		var cells []string
		for _, c := range reGVCell.FindAllStringSubmatch(tr, -1) {
			cells = append(cells, stripTags(c[1]))
		}
		if len(cells) < 3 {
			continue
		}
		d := Discrepancy{FieldName: cells[0], Section: cells[1], Note: cells[2]}
		if len(cells) >= 4 {
			if m := reHref.FindStringSubmatch(cells[3]); m != nil {
				d.ResolveURL = strings.ReplaceAll(m[1], "&amp;", "&")
			}
		}
		d.ResolvePage = ResolvePageFromURL(d.ResolveURL)
		if d.Note == "" && d.FieldName == "" {
			continue
		}
		out = append(out, d)
	}
	return out
}

func stripTags(s string) string {
	return strings.TrimSpace(reWS.ReplaceAllString(reTags.ReplaceAllString(s, ""), " "))
}

// ApplicationRow is one row of the applications table on home (flow/resume.py).
type ApplicationRow struct {
	TranID        string `json:"tran_id,omitempty"`
	ElementID     string `json:"element_id,omitempty"`
	ElementName   string `json:"element_name,omitempty"`
	Status        string `json:"status,omitempty"`
	StatusDate    string `json:"status_date,omitempty"`
	AccountNumber string `json:"account_number,omitempty"`
	Remarks       string `json:"remarks,omitempty"`
	ActionURL     string `json:"action_url,omitempty"`
}

// IsSubmitted reports CDC has this application in a post-submit review state.
func (a ApplicationRow) IsSubmitted() bool {
	s := strings.ToLower(a.Status)
	for _, k := range []string{"pending", "tbr", "review", "submitted", "in review", "approval pending"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// IsApproved reports a terminal-good CDC state ("Account Opened" or "approved").
func (a ApplicationRow) IsApproved() bool {
	s := strings.ToLower(a.Status)
	return strings.Contains(s, "account opened") || strings.Contains(s, "approved")
}

// IsTBR reports to-be-rectified / action-required / resubmit.
func (a ApplicationRow) IsTBR() bool {
	s := strings.ToLower(a.Status)
	return strings.Contains(s, "tbr") || strings.Contains(s, "action required") || strings.Contains(s, "resubmit")
}

// ProfileDraft is a "My Profile" timeline card before TRAN_ID exists.
type ProfileDraft struct {
	ProfileID string `json:"profile_id,omitempty"`
	Status    string `json:"status,omitempty"`
}

// IsSubmitted mirrors ApplicationRow.IsSubmitted for profile cards.
func (p ProfileDraft) IsSubmitted() bool {
	s := strings.ToLower(p.Status)
	for _, k := range []string{"pending", "tbr", "review", "submitted", "in review", "approval pending"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// IsDraft reports Saved As Draft (and not submitted).
func (p ProfileDraft) IsDraft() bool {
	s := strings.ToLower(p.Status)
	return (strings.Contains(s, "saved as draft") || strings.Contains(s, "draft")) && !p.IsSubmitted()
}

// ResumeState is what CGP says about this user right after login (flow/resume.py ResumeState).
type ResumeState struct {
	Instance           string            `json:"instance"`
	UIN                string            `json:"uin,omitempty"`
	Links              map[string]string `json:"links,omitempty"` // page id -> href
	Applications       []ApplicationRow  `json:"applications,omitempty"`
	ProfileDrafts      []ProfileDraft    `json:"profile_drafts,omitempty"`
	DiscrepancyCheck   bool              `json:"discrepancy_check"`
	Discrepancies      []Discrepancy     `json:"discrepancies,omitempty"`
	AccountTypeChoices []string          `json:"account_type_choices,omitempty"`
	AccountType        string            `json:"account_type,omitempty"`
}

// CanOpen reports whether home offers a link for pageID.
func (s ResumeState) CanOpen(pageID string) bool {
	_, ok := s.Links[pageID]
	return ok
}

// FurthestOpenPage is the latest page in FlowOrder that home links to.
func (s ResumeState) FurthestOpenPage() string {
	var last string
	for _, p := range FlowOrder {
		if _, ok := s.Links[p]; ok {
			last = p
		}
	}
	return last
}

// HasDiscrepancy mirrors HomeStatus.HasDiscrepancy: home lists correction notes (or
// raises its flag). After a correction is sent CDC keeps listing them: NotesOpen says
// whether they are still asked for.
func (s ResumeState) HasDiscrepancy() bool {
	return s.DiscrepancyCheck || len(s.Discrepancies) > 0
}

// ProfileDiscrepant: CDC's profile card reads "Discrepant" (it asks to correct the
// submitted profile; 7009 since 15-SEP, b4931fa1 on 2026-12-09).
func (s ResumeState) ProfileDiscrepant() bool {
	for _, p := range s.ProfileDrafts {
		if strings.Contains(strings.ToLower(p.Status), "discrepan") {
			return true
		}
	}
	return false
}

// NotesOpen reports whether the correction notes home lists are still asked for. CDC
// keeps listing a note after the corrected profile is sent: read live on b4931fa1 on
// 2026-12-10 (11:48 PKT profile "Discrepant", one note; 11:50, after pyPSX sent the
// corrected pages and the declaration, profile "Approval Pending", the same note and the
// discrepancy flag still on home; then CDC emailed the person that the profile was
// reviewed and approved). So the profile card decides: listed notes are open while it
// reads "Discrepant", and history once it reads anything else. With no profile card
// read, a listed note counts (owner, 2026-12-09: "a note CDC lists now is open").
func (s ResumeState) NotesOpen() bool {
	if !s.HasDiscrepancy() {
		return false
	}
	if len(s.ProfileDrafts) == 0 {
		return true
	}
	return s.ProfileDiscrepant()
}

// OpenNotesOnly is s without notes CDC keeps listing after their correction was sent
// (NotesOpen false): what every reading that asks "does CDC ask for corrections now"
// should see.
func (s ResumeState) OpenNotesOnly() ResumeState {
	if s.HasDiscrepancy() && !s.NotesOpen() {
		s.Discrepancies, s.DiscrepancyCheck = nil, false
	}
	return s
}

// HasSubmittedApplication is true when any application or profile draft is submitted.
func (s ResumeState) HasSubmittedApplication() bool {
	for _, a := range s.Applications {
		if a.IsSubmitted() {
			return true
		}
	}
	for _, p := range s.ProfileDrafts {
		if p.IsSubmitted() {
			return true
		}
	}
	return false
}

// LockedForTests: CDC holds a submitted, approved or opened application for this
// CNIC, so nothing pyPSX does for its own testing may write to it (draft, account
// type, IBAN check, code run). Only for the owner's test accounts: an applicant's
// flow keeps HasSubmittedApplication, because a person whose account is opened
// with one broker may still apply to another (owner, 2026-11-24, D1 and D3).
// Until then an opened account counted as free: on 2026-11-24 the night sent a
// wrong IBAN to two of them, and CDC refused it (known-issues #315, #467).
func (s ResumeState) LockedForTests() bool {
	if s.HasSubmittedApplication() {
		return true
	}
	for _, a := range s.Applications {
		if a.IsApproved() {
			return true
		}
	}
	for _, p := range s.ProfileDrafts {
		if (ApplicationRow{Status: p.Status}).IsApproved() {
			return true
		}
	}
	return false
}

// HasDraftProfile reports an in-progress Profile ID + draft card.
func (s ResumeState) HasDraftProfile() bool {
	for _, p := range s.ProfileDrafts {
		if p.IsDraft() {
			return true
		}
	}
	return false
}

var (
	reResumeLink   = regexp.MustCompile(`(?i)href="([^"]*centralized-gateway-portal/([a-z0-9-]+)\?[^"]*)"`)
	reProfileDraft = regexp.MustCompile(`(?is)Profile ID:\s*([\w-]+).*?Status:\s*([^<]+?)\s*</span>`)
	reAppTR        = regexp.MustCompile(`(?is)<tr[^>]*>.*?</tr>`)
)

// ResolvePageFromURL returns the APEX page id behind a resume/resolve URL.
func ResolvePageFromURL(raw string) string {
	if raw == "" {
		return ""
	}
	m := regexp.MustCompile(`(?i)centralized-gateway-portal/([a-z0-9-]+)\?`).FindStringSubmatch(raw)
	if m == nil {
		return ""
	}
	return PageBySlug[m[1]]
}

// ParseHome extracts the full resume state from home HTML (flow/resume.py::parse_home).
func ParseHome(html string, fallbackInstance string) (ResumeState, error) {
	if !strings.Contains(html, "centralized-gateway-portal") {
		return ResumeState{}, &StepError{Page: "1", Request: "home",
			Message: "home page did not render — session is probably gone"}
	}
	st := ResumeState{
		Instance: fallbackInstance,
		Links:    map[string]string{},
	}
	for _, m := range reResumeLink.FindAllStringSubmatch(html, -1) {
		href, slug := m[1], m[2]
		pageID := PageBySlug[slug]
		if pageID == "" {
			continue
		}
		clean := strings.ReplaceAll(href, "&amp;", "&")
		if _, ok := st.Links[pageID]; !ok {
			st.Links[pageID] = clean
		}
		q, _ := url.ParseQuery(queryOf(clean))
		for k, vs := range q {
			if strings.HasSuffix(k, "_uin") && len(vs) > 0 && st.UIN == "" {
				st.UIN = vs[0]
			}
			if k == "session" && len(vs) > 0 {
				st.Instance = vs[0]
			}
		}
	}
	st.Applications = parseApplicationRows(html)
	st.ProfileDrafts = parseProfileDrafts(html)
	hs := ParseHomeStatus(html)
	st.DiscrepancyCheck = hs.DiscrepancyFlag || len(hs.Discrepancies) > 0
	st.Discrepancies = hs.Discrepancies
	// flow/resume.parse_home: account_type_choices + account_type from profile_start.
	st.AccountTypeChoices = ReadAccountTypeChoices(html)
	st.AccountType = AccountTypeFromHome(html)
	return st, nil
}

// NeedsAccountType reports whether home is still showing Create Profile cards
// (flow/resume.ResumeState.needs_account_type).
func (s ResumeState) NeedsAccountType() bool {
	return len(s.AccountTypeChoices) > 0
}

func queryOf(href string) string {
	if i := strings.IndexByte(href, '?'); i >= 0 {
		return href[i+1:]
	}
	return ""
}

func parseApplicationRows(html string) []ApplicationRow {
	var rows []ApplicationRow
	for _, tr := range reAppTR.FindAllString(html, -1) {
		if !strings.Contains(tr, "headers=") {
			continue
		}
		cell := func(col string) string {
			re := regexp.MustCompile(`(?is)headers=['"][^'"]*` + col + `[^'"]*['"][^>]*>(.*?)</td>`)
			m := re.FindStringSubmatch(tr)
			if m == nil {
				return ""
			}
			return cellText(m[1]) // CDC's HTML codes decoded (text.go)
		}
		tranID, status := cell("TRAN_ID"), cell("STATUS")
		if tranID == "" && status == "" {
			continue
		}
		actionURL := ""
		if bm := regexp.MustCompile(`(?is)headers=['"][^'"]*BUTTON[^'"]*['"][^>]*>(.*?)</td>`).FindStringSubmatch(tr); bm != nil {
			if hm := reHref.FindStringSubmatch(bm[1]); hm != nil {
				actionURL = strings.ReplaceAll(hm[1], "&amp;", "&")
			}
		}
		rows = append(rows, ApplicationRow{
			TranID: tranID, ElementID: cell("ELEMENT_ID"), ElementName: cell("ELEMENT_ID_DISPLAY"),
			Status: status, StatusDate: cell("STATUS_DATE"), AccountNumber: cell("ACCNUMBER"),
			Remarks: cell("REMARKS"), ActionURL: actionURL,
		})
	}
	return rows
}

func parseProfileDrafts(html string) []ProfileDraft {
	seen := map[string]bool{}
	var out []ProfileDraft
	for _, m := range reProfileDraft.FindAllStringSubmatch(html, -1) {
		pid := strings.TrimSpace(m[1])
		if seen[pid] {
			continue
		}
		seen[pid] = true
		out = append(out, ProfileDraft{ProfileID: pid, Status: cellText(m[2])})
	}
	return out
}

// DecideResume picks the page id to continue at (flow/resume.py ResumeNavigator.resume).
// preferPage is honoured only when CGP still offers that page.
func DecideResume(state ResumeState, preferPage string) (string, error) {
	target := ""
	if preferPage != "" && state.CanOpen(preferPage) {
		target = preferPage
	}
	if target == "" {
		target = state.FurthestOpenPage()
	}
	if target == "" {
		return "", &StepError{Page: "1", Request: "resume",
			Message: "home offered no flow pages — nothing to resume (expected at least one of " + strings.Join(FlowOrder, ", ") + ")"}
	}
	if !state.CanOpen(target) {
		return "", &StepError{Page: target, Request: "resume",
			Message: fmt.Sprintf("home does not offer page %s (%s) for this user",
				target, SlugByPage[target])}
	}
	return target, nil
}
