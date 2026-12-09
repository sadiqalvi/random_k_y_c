package cgp

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Investor-documents hub parser — port of flow/hub.py.
//
// Dialog URLs are minted per-render (dialogCs) on this page and MUST be read from
// the portal, never constructed. Confirmed live: they live inside
// apex.navigation.dialog('...') handlers, HTML-entity- then JS-\uXXXX-escaped.

// HubPath is the investor-documents page (document dialog source).
const HubPath = "/cdc/cgp/r/centralized-gateway-portal/investor-documents"

// SlugToPageID maps hub dialog path slugs to APEX page ids (flow/hub.py SLUG_TO_ID).
var SlugToPageID = map[string]string{
	"upload-cnic-front":          "67",
	"upload-cnic-back":           "69",
	"upload-spec-signature-card": "70",
	"upload-mailing-address":     "79",
	"upload-permanent-address":   "80",
	"upload-solemn-affirmation":  "82",
	"upload-zakat-declaration":   "81",
	"upload-nom-cnic-front":      "71",
	"upload-nom-cnic-back":       "72",
	"upload-business-pmd":        "75",
	"upload-retirement":          "74",
	"upload-fatca":               "76",
	"upload-profession":          "73",
	"upload-other1":              "116",
	"upload-other2":              "117",
	"upload-other3":              "118",
	"upload-other4":              "119",
	"upload-other5":              "120",
	"info":                       "86",
	AffidavitSlug:                "146",
}

var (
	reDialogNav   = regexp.MustCompile(`apex\.navigation\.dialog\('([^']+)'`)
	reDialogClose = regexp.MustCompile(`apex\.navigation\.dialog\.close\([^,]+,\s*["']([^"']+)["']`)
	reHubOp       = regexp.MustCompile(`(?i)[?&]p\d+_operation=([UVD])`)
	reHubPageID   = regexp.MustCompile(`(?i)[?&]p(\d+)_`)
	reHubRow      = regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`)
	reHubCell     = regexp.MustCompile(`(?is)<td[^>]*headers="([^"]*)"[^>]*>(.*?)</td>`)
	reHubHint     = regexp.MustCompile(`(?is)<a\b[^>]*>(.*?)</a>`)
)

// HubLinks is page_id -> dialog URL, per operation (flow/hub.py HubLinks).
// Get returns the Upload link (first occurrence / "U"); GetOp reaches View/Delete.
type HubLinks struct {
	ByID map[string]string            // page_id -> upload (or sole) URL
	ByOp map[string]map[string]string // page_id -> {"U","V","D"} -> URL
}

// Get returns the Upload dialog URL for pageID (legacy single-URL contract).
func (h HubLinks) Get(pageID string) string {
	if h.ByID == nil {
		return ""
	}
	return h.ByID[pageID]
}

// GetOp returns the dialog URL for operation U/V/D.
func (h HubLinks) GetOp(pageID, op string) string {
	if h.ByOp == nil {
		return ""
	}
	return h.ByOp[pageID][strings.ToUpper(op)]
}

// ParseHub extracts per-document dialog URLs from investor-documents HTML.
// Port of flow/hub.py::parse_hub.
func ParseHub(pageHTML string) HubLinks {
	text := unescapeAPEX(pageHTML)
	byID := map[string]string{}
	byOp := map[string]map[string]string{}
	for _, m := range reDialogNav.FindAllStringSubmatch(text, -1) {
		raw := m[1]
		if !strings.Contains(raw, "session=") {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		slug := pathSlug(u.Path)
		pageID := PageIDForSlug(slug, raw)
		if pageID == "" {
			continue
		}
		op := "U"
		if om := reHubOp.FindStringSubmatch(raw); om != nil {
			op = strings.ToUpper(om[1])
		}
		if byOp[pageID] == nil {
			byOp[pageID] = map[string]string{}
		}
		if _, ok := byOp[pageID][op]; !ok {
			byOp[pageID][op] = raw
		}
		if _, ok := byID[pageID]; !ok {
			byID[pageID] = raw
		}
	}
	return HubLinks{ByID: byID, ByOp: byOp}
}

// PageIDForSlug resolves an APEX page id from a hub slug, falling back to the
// p<N>_ query param on the dialog URL (flow/hub.py::page_id_for).
func PageIDForSlug(slug, uploadURL string) string {
	if known := SlugToPageID[slug]; known != "" {
		return known
	}
	if uploadURL == "" {
		return ""
	}
	if m := reHubPageID.FindStringSubmatch(uploadURL); m != nil {
		return m[1]
	}
	return ""
}

func pathSlug(path string) string {
	path = strings.TrimRight(path, "/")
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// DocumentRow is one row of the hub's Upload Documents grid (flow/hub.py DocumentRow).
type DocumentRow struct {
	PageID    string `json:"page_id,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Label     string `json:"label"`
	Required  bool   `json:"required"`
	Status    string `json:"status,omitempty"`
	FileName  string `json:"file_name,omitempty"`
	Hint      string `json:"hint,omitempty"`
	UploadURL string `json:"upload_url,omitempty"`
	Uploaded  bool   `json:"uploaded"`
}

// ParseDocumentRows reads the required-document list from the hub HTML.
// Port of flow/hub.py::parse_document_rows. Dedupes by (page_id, label).
func ParseDocumentRows(pageHTML string) []DocumentRow {
	text := unescapeAPEX(pageHTML)
	var rows []DocumentRow
	for _, m := range reHubRow.FindAllStringSubmatch(text, -1) {
		cells := map[string]string{}
		for _, c := range reHubCell.FindAllStringSubmatch(m[1], -1) {
			cells[strings.TrimSpace(c[1])] = c[2]
		}
		rawLabel, ok := cells["DOCUMENT"]
		if !ok {
			continue
		}
		hint := ""
		if hm := reHubHint.FindStringSubmatch(rawLabel); hm != nil {
			hint = hubCellText(hm[1])
		}
		label := hubCellText(reHubHint.ReplaceAllString(rawLabel, " "))
		label = strings.TrimRight(strings.TrimSpace(label), " *")
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		uploadURL, pageID := "", ""
		if link := reDialogNav.FindStringSubmatch(cells["UPLOAD_DOC"]); link != nil {
			uploadURL = link[1]
			u, err := url.Parse(uploadURL)
			slug := ""
			if err == nil {
				slug = pathSlug(u.Path)
			}
			pageID = PageIDForSlug(slug, uploadURL)
		}
		status := hubCellText(cells["STATUS"])
		uploaded := status != "" && !strings.Contains(strings.ToLower(status), "not uploaded")
		kind := ""
		if pageID != "" {
			kind = DocumentKindByPage[pageID]
		}
		rows = append(rows, DocumentRow{
			PageID: pageID, Kind: kind, Label: label,
			// "Not Required" contains "required" too. Preserve the positive marker
			// while keeping an explicitly optional document optional (mutation test).
			Required: strings.Contains(strings.ToLower(hubCellText(cells["MANDATORY"])), "required") && !strings.Contains(strings.ToLower(hubCellText(cells["MANDATORY"])), "not required"),
			Status:   status, FileName: hubCellText(cells["FILE_NAME"]), Hint: hint,
			UploadURL: uploadURL, Uploaded: uploaded,
		})
	}
	seen := map[string]bool{}
	var out []DocumentRow
	for _, r := range rows {
		key := r.PageID + "\x00" + r.Label
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	return out
}

func hubCellText(fragment string) string {
	s := html.UnescapeString(reTags.ReplaceAllString(fragment, " "))
	return strings.TrimSpace(reWS.ReplaceAllString(s, " "))
}

// DialogCloseURL extracts the URL from apex.navigation.dialog.close(..., "url").
func DialogCloseURL(raw string) string {
	text := unescapeAPEX(raw)
	if m := reDialogClose.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// DialogOpenURL extracts the URL from apex.navigation.dialog('url', ...): a
// dialog CDC's own answer opens, never one pyPSX builds. 2026-10-30: page 62's
// "Submit Profile" answers by opening the declaration (page 86, "info").
func DialogOpenURL(raw string) string {
	text := unescapeAPEX(raw)
	if m := reDialogNav.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// DialogURLs lists every apex.navigation.dialog('url') a page renders, in
// order (CDC's own signed links, never built by pyPSX).
func DialogURLs(pageHTML string) []string {
	text := unescapeAPEX(pageHTML)
	var out []string
	for _, m := range reDialogNav.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

// HubDiagnostic describes the document hub as structure only, for a log line
// when CDC offers no declaration (2026-10-30: every section and document saved,
// yet no page 86 link): each dialog's slug, resolved page and operation, then
// the hub's sections (label, route, disabled). No URLs, sessions or values.
func HubDiagnostic(pageHTML string) string {
	text := unescapeAPEX(pageHTML)
	seen := map[string]bool{}
	var dialogs []string
	for _, m := range reDialogNav.FindAllStringSubmatch(text, -1) {
		u, err := url.Parse(m[1])
		if err != nil {
			continue
		}
		slug := pathSlug(u.Path)
		op := ""
		if om := reHubOp.FindStringSubmatch(m[1]); om != nil {
			op = strings.ToUpper(om[1])
		}
		key := slug + "(" + PageIDForSlug(slug, m[1]) + ")" + op
		if !seen[key] {
			seen[key] = true
			dialogs = append(dialogs, key)
		}
	}
	var sections []string
	for _, s := range ParseHubSections(pageHTML) {
		label := s.Label
		if len(label) > 40 {
			label = label[:40]
		}
		sections = append(sections, fmt.Sprintf("%s/%s/disabled=%v", label, s.Route, s.Disabled))
	}
	// Buttons and the requests the page's script can send (label only for a
	// button, digits masked; never values).
	var buttons []string
	for _, m := range reHubButton.FindAllStringSubmatch(text, -1) {
		label := strings.TrimSpace(reTags.ReplaceAllString(m[2], ""))
		label = reDigits.ReplaceAllString(label, "#")
		if len(label) > 30 {
			label = label[:30]
		}
		req := ""
		if rm := reHubRequest.FindStringSubmatch(m[1]); rm != nil {
			req = rm[1]
		}
		buttons = append(buttons, label+"|"+req)
	}
	reqs := map[string]bool{}
	for _, m := range reHubRequest.FindAllStringSubmatch(text, -1) {
		reqs[m[1]] = true
	}
	var requests []string
	for r := range reqs {
		requests = append(requests, r)
	}
	sort.Strings(requests)
	return "dialogs=" + strings.Join(dialogs, ",") + " || sections=" + strings.Join(sections, " ; ") +
		" || buttons=" + strings.Join(buttons, " ; ") + " || requests=" + strings.Join(requests, ",")
}

var (
	reHubButton  = regexp.MustCompile(`(?is)<button([^>]*)>(.*?)</button>`)
	reHubRequest = regexp.MustCompile(`(?:request\s*[:=]\s*|apex\.submit\(\s*|"attribute0[0-9]"\s*:\s*)['"]([A-Z][A-Za-z0-9]*_[A-Za-z0-9_]+)['"]`)

	reDigits = regexp.MustCompile(`[0-9]`)
)
