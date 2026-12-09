package cgp

import (
	"bytes"
	"context"
	"html"
	"net/url"
	"regexp"
	"strings"
)

// Document Upload — CGP page modal dialogs (Go port of flow/documents.py).
//
// The wire format is transport-heavy: a temp-attach multipart POST followed by a
// commit multipart POST, BOTH on one continuous page/DOM (a file input can't
// survive a reload). View is a two-hop GET (dialog HTML → iframe src → bytes);
// delete is discover-the-confirm-button-then-click. Those live behind the
// DocumentSession transport. What this file owns is the deterministic logic:
// the document-kind ↔ APEX-page map, filename sanitisation, View-target parsing,
// content-type sniffing, and delete-confirm-button selection — all parity-tested.
//
// R3 discipline: a dialog's URL (its per-render dialogCs token) is minted fresh on
// the investor-documents hub and is a REQUIRED argument here, never constructed.

// DocumentPages maps a document kind to its APEX page id. The first three are the
// always-required set; the rest were decoded off the investor-documents hub. The
// five "otherN" are CGP's generic, contextually-relabelled conditional slots
// (nominee CNIC, proof-of-income, student card, FATCA W-9, ...).
var DocumentPages = map[string]string{
	"cnic_front":              "67",
	"cnic_back":               "69",
	"signature":               "70",
	"mailing_address_proof":   "79",
	"permanent_address_proof": "80",
	"zakat_declaration":       "82", // status 7 (not applicable) → affidavit
	"zakat_cz50":              "81", // status 6 (non-deductible) → CZ-50 form
	"nominee_cnic_front":      "71", // a nominee was named (54.3); read live 2026-11-03
	"nominee_cnic_back":       "72", // a nominee was named (54.3); read live 2026-11-03
	"business_pmd_letter":     "75", // mobile belongs to a business (P50_BELONG_TO=Business)
	"profession_income_proof": "73", // Normal profile, Other Source of Income non-blank
	"retirement_proof":        "74", // RETIRED applicant (P013)
	"fatca_w9":                "76", // any page-55 US-person answer = Y
	"other1":                  "116",
	"other2":                  "117",
	"other3":                  "118",
	"other4":                  "119",
	"other5":                  "120",
}

// ImageOnlyDocuments are the documents CDC takes only as PNG or JPEG. Read live
// 2026-10-30 on page 69 (CNIC back): a PDF got "Invalid file type. Supported
// file types image/png,image/jpeg." and the file input accepts
// "image/png,image/jpeg". The CNIC front (67) and signature (70) are the same
// kind of dialog and CDC has taken JPEG and PNG there; a PDF is not offered to
// them either, so a person is never left without the document on CDC.
// The two address proofs too: in the live run of 2026-09-04 pages 79 and 80 (and 70)
// took a PNG and silently dropped a PDF, leaving the row empty with no error
// (integrations/live-broker/kyc_onboarding/DEVELOPER_HANDOFF.md "File formats and
// sizes"; added here 2026-11-22, partner report H50).
var ImageOnlyDocuments = map[string]bool{"cnic_front": true, "cnic_back": true, "signature": true, "mailing_address_proof": true, "permanent_address_proof": true}

// PDFOnlyDocuments are the signed forms CDC takes only as a PDF (the same live run).
var PDFOnlyDocuments = map[string]bool{"zakat_cz50": true, "zakat_declaration": true}

// CDC's size caps. Its upload dialogs carry data-max-file-size="2559" (KB; page 67,
// read 2026-09-04), and the zakat forms 600 KB. The Go service took up to 15 MB
// until 2026-11-22 (partner report H50), so a larger file was saved and then
// refused by CDC at the submit.
const (
	MaxDocumentBytes  = 2559 << 10
	MaxZakatFormBytes = 600 << 10
)

// DocumentMaxBytes is the largest file CDC takes for a document kind.
func DocumentMaxBytes(kind string) int {
	if PDFOnlyDocuments[kind] {
		return MaxZakatFormBytes
	}
	return MaxDocumentBytes
}

// DocumentAccept is the file types CDC takes for a kind, as a file input's accept.
func DocumentAccept(kind string) string {
	switch {
	case ImageOnlyDocuments[kind]:
		return "image/png,image/jpeg"
	case PDFOnlyDocuments[kind]:
		return "application/pdf"
	}
	return "application/pdf,image/png,image/jpeg"
}

// DocumentProblem is why CDC would refuse this file for this kind, in the words
// the person sees, or "" when CDC takes it. contentType is sniffed from the bytes.
func DocumentProblem(kind, contentType string, size int) string {
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	switch {
	case ImageOnlyDocuments[kind] && !ImageType(ct):
		return "CDC takes this document only as a PNG or JPEG image."
	case PDFOnlyDocuments[kind] && ct != "application/pdf":
		return "CDC takes this form only as a PDF."
	case ct != "application/pdf" && !ImageType(ct):
		return "Upload a PDF, PNG or JPEG."
	case size > DocumentMaxBytes(kind):
		if PDFOnlyDocuments[kind] {
			return "CDC takes this form up to 600 KB. Choose a smaller file."
		}
		return "CDC takes this document up to 2.5 MB. Choose a smaller file."
	}
	return ""
}

// ImageType reports a PNG or JPEG content type.
func ImageType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	return ct == "image/png" || ct == "image/jpeg" || ct == "image/jpg"
}

// DocumentKindByPage is the reverse map, so a hub row (which knows only its APEX
// page id) can be turned back into a kind.
var DocumentKindByPage = func() map[string]string {
	m := make(map[string]string, len(DocumentPages))
	for kind, page := range DocumentPages {
		m[page] = kind
	}
	return m
}()

// DocumentUploadAnswers is one document to upload.
type DocumentUploadAnswers struct {
	Kind        string // a DocumentPages key
	FileBytes   []byte
	Filename    string
	ContentType string // default image/jpeg
}

var (
	reFilenameBad = regexp.MustCompile(`[^A-Za-z0-9 ()_-]`)
	reExtBad      = regexp.MustCompile(`[^A-Za-z0-9]`)
)

// CGPSafeFilename reduces a filename to what CGP's upload validator accepts
// ("alphabets, numbers, spaces or special characters -_)( only"). The extension
// is preserved (single trailing .ext); the stem has disallowed characters turned
// into spaces, runs collapsed, and an emptied stem falls back to fallback (the
// document kind) — so a phone export like "WhatsApp Image 2026-09-06 at 2.04.42
// PM (1).jpeg" (whose interior dots trip the validator) becomes a valid name.
func CGPSafeFilename(filename, fallback string) string {
	base := filename
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	stem, ext := base, ""
	if dot := strings.LastIndex(base, "."); dot >= 0 {
		stem, ext = base[:dot], base[dot+1:]
	}
	stem = reFilenameBad.ReplaceAllString(stem, " ")
	stem = strings.Trim(strings.Join(strings.Fields(stem), " "), " -_")
	if stem == "" {
		stem = fallback
	}
	ext = strings.ToLower(reExtBad.ReplaceAllString(ext, ""))
	if ext != "" {
		return stem + "." + ext
	}
	return stem
}

var (
	reViewIframe = regexp.MustCompile(`(?is)<iframe[^>]*\bsrc\s*=\s*["']([^"']+)["']`)
	reBaseHref   = regexp.MustCompile(`(?is)<base[^>]*\bhref\s*=\s*["']([^"']+)["']`)
	reUnicodeEsc = regexp.MustCompile(`\\u([0-9a-fA-F]{4})`)
)

// unescapeAPEX HTML-entity-unescapes then decodes JS \uXXXX escapes (both layers
// are genuinely present in CGP source) — port of hub.unescape_apex.
func unescapeAPEX(raw string) string {
	text := html.UnescapeString(raw)
	return reUnicodeEsc.ReplaceAllStringFunc(text, func(m string) string {
		g := reUnicodeEsc.FindStringSubmatch(m)
		var r rune
		for _, c := range g[1] {
			r = r*16 + hexVal(c)
		}
		return string(r)
	})
}

func hexVal(c rune) rune {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10
	}
	return 0
}

// ParseViewTarget returns the URL serving the stored file, out of a View dialog's
// own HTML — resolved the way a browser does: against the page's own <base href>
// when it has one, else against the dialog's own URL. Returns "" when the dialog
// rendered no iframe (a real answer: nothing stored), not a parse failure.
func ParseViewTarget(pageHTML, dialogURL string) string {
	text := unescapeAPEX(pageHTML)
	m := reViewIframe.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	src := strings.TrimSpace(m[1])
	root := dialogURL
	if b := reBaseHref.FindStringSubmatch(text); b != nil {
		root = resolveRef(dialogURL, strings.TrimSpace(b[1]))
	}
	if root == "" {
		return src
	}
	return resolveRef(root, src)
}

// resolveRef resolves ref against base like a browser (urljoin).
func resolveRef(base, ref string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// magic maps a file's leading bytes to its real content type. CDC's reported type
// is NOT reliable (it re-encodes on upload but echoes the type it was given), so
// the bytes get the last word.
var magic = []struct {
	sig []byte
	typ string
}{
	{[]byte("\xff\xd8\xff"), "image/jpeg"},
	{[]byte("\x89PNG\r\n\x1a\n"), "image/png"},
	{[]byte("%PDF-"), "application/pdf"},
	{[]byte("GIF8"), "image/gif"},
}

// SniffContentType returns the real content type from the leading bytes, falling
// back to reported when nothing matches.
func SniffContentType(body []byte, reported string) string {
	for _, m := range magic {
		if bytes.HasPrefix(body, m.sig) {
			return m.typ
		}
	}
	return reported
}

// Button is one dialog button as rendered (label + its onclick).
type Button struct {
	Label   string
	OnClick string
}

var (
	reConfirmOnclick = regexp.MustCompile(`(?i)request\s*:\s*['"]delete['"]`)
	reDismissOnclick = regexp.MustCompile(`(?i)request\s*:\s*['"](cancel|close)['"]`)
)

// dismissLabels are the ordinary APEX back-out vocabulary; readOnlyLabels read the
// document rather than removing it. Both are excluded when eliminating to find the
// confirm button.
var dismissLabels = map[string]bool{
	"cancel": true, "close": true, "back": true, "no": true, "dismiss": true,
	"return": true, "exit": true, "cancel & close": true,
}
var readOnlyLabels = map[string]bool{
	"preview": true, "view": true, "open": true, "download": true, "print": true,
}

// FindConfirmButton picks the button that CONFIRMS a delete, out of what the
// dialog really has — two passes, strongest evidence first: (1) the button whose
// onclick fires request:'Delete' (captured, so recognition not inference); (2)
// elimination of back-out + read-only buttons, taking the single survivor.
// Returns nil rather than a guess when neither pass yields exactly one button, so
// the caller fails loudly instead of clicking something arbitrary.
func FindConfirmButton(buttons []Button) *Button {
	var exact []Button
	for _, b := range buttons {
		if reConfirmOnclick.MatchString(b.OnClick) {
			exact = append(exact, b)
		}
	}
	if len(exact) == 1 {
		return &exact[0]
	}
	var candidates []Button
	for _, b := range buttons {
		label := strings.ToLower(strings.TrimSpace(b.Label))
		if dismissLabels[label] || readOnlyLabels[label] || reDismissOnclick.MatchString(b.OnClick) {
			continue
		}
		candidates = append(candidates, b)
	}
	if len(candidates) != 1 {
		return nil
	}
	return &candidates[0]
}

// DocumentSession is the transport the documents flow drives. It is separate from
// Session because document I/O is distinct (multipart upload, raw bytes, dialog
// buttons). The production adapter runs these through the browser's own context;
// the mutating ones are gated on a disposable app.
type DocumentSession interface {
	Get(ctx context.Context, url string) (string, error)
	GetBytes(ctx context.Context, url string) ([]byte, string, error)
	Upload(ctx context.Context, url string, spec UploadSpec) (SubmitResult, error)
	ReadButtons(ctx context.Context, url string) ([]Button, error)
	Submit(ctx context.Context, spec SubmitSpec) (SubmitResult, error)
}

// UploadSpec is one temp-attach+commit upload (the transport does both hops on
// one DOM).
type UploadSpec struct {
	PageID      string
	FileBytes   []byte
	Filename    string
	ContentType string
}

// DocumentsFlow drives document upload/view/delete over a DocumentSession.
type DocumentsFlow struct{ S DocumentSession }

// Upload attaches a document and lets CGP's own widget commit it (one continuous
// DOM). url is the dialog URL sourced from the hub — never constructed.
func (f DocumentsFlow) Upload(ctx context.Context, dialogURL string, a DocumentUploadAnswers) (SubmitResult, error) {
	if dialogURL == "" {
		return SubmitResult{}, &StepError{Page: pageOf(a.Kind), Request: "upload",
			Message: "the document dialog's URL is not yet known — it must be sourced from the investor-documents hub, never constructed"}
	}
	pageID, ok := DocumentPages[a.Kind]
	if !ok {
		return SubmitResult{}, &StepError{Page: "67", Request: "upload",
			Message: "unknown document kind " + a.Kind}
	}
	ct := a.ContentType
	if ct == "" {
		ct = "image/jpeg"
	}
	return f.S.Upload(ctx, dialogURL, UploadSpec{
		PageID:      pageID,
		FileBytes:   a.FileBytes,
		Filename:    CGPSafeFilename(a.Filename, a.Kind),
		ContentType: ct,
	})
}

// View fetches what CGP is holding for one document row (two GET hops, pure read).
// Returns (bytes, content_type). url is the View dialog URL from the hub.
func (f DocumentsFlow) View(ctx context.Context, dialogURL, pageID string) ([]byte, string, error) {
	if dialogURL == "" {
		return nil, "", &StepError{Page: pageID, Request: "view",
			Message: "the document's View dialog URL is not yet known — source it from the hub, never construct it"}
	}
	dialogHTML, err := mappedGet(ctx, f.S, dialogURL)
	if err != nil {
		return nil, "", err
	}
	target := ParseViewTarget(dialogHTML, dialogURL)
	if target == "" {
		return nil, "", &StepError{Page: pageID, Request: "view",
			Message: "CDC's View dialog rendered no document frame — there may be nothing stored for this row"}
	}
	body, contentType, err := f.S.GetBytes(ctx, target)
	if err != nil {
		return nil, "", err
	}
	contentType = SniffContentType(body, contentType)
	if strings.HasPrefix(contentType, "text/html") {
		return nil, "", &StepError{Page: pageID, Request: "view",
			Message: "CDC served a page instead of the stored file (the portal session may have expired)"}
	}
	return body, contentType, nil
}

// Delete removes one document through CGP's own confirmation dialog: render once
// to read the real buttons, identify the confirm button (never guess), then click
// it. The caller must re-read the hub afterwards to confirm the row is gone.
func (f DocumentsFlow) Delete(ctx context.Context, dialogURL, pageID string) (SubmitResult, error) {
	if dialogURL == "" {
		return SubmitResult{}, &StepError{Page: pageID, Request: "delete",
			Message: "CDC's hub did not offer a delete link for this document"}
	}
	buttons, err := f.S.ReadButtons(ctx, dialogURL)
	if err != nil {
		return SubmitResult{}, err
	}
	confirm := FindConfirmButton(buttons)
	if confirm == nil {
		labels := make([]string, 0, len(buttons))
		for _, b := range buttons {
			labels = append(labels, b.Label)
		}
		return SubmitResult{}, &StepError{Page: pageID, Request: "delete",
			Message: "could not identify the confirm button on CDC's delete dialog (buttons: " + strings.Join(labels, ", ") + ") — refusing to click one at random"}
	}
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: dialogURL, PageID: pageID, Request: "", ClickLabel: confirm.Label,
		Items: map[string]string{}, ExpectRedirect: true,
	})
}

func pageOf(kind string) string {
	if p, ok := DocumentPages[kind]; ok {
		return p
	}
	return "67"
}
