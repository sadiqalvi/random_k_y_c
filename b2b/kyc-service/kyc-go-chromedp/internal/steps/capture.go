package steps

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Capture lines for mapping CDC's paths from the logs (owner, 2026-10-30: an
// account submitted before with wrong documents, then switched to Sahulat, is
// used to capture the sending process). Structure and CDC's own words only:
// never a CNIC, name, value, file name or reviewer note.

// homeShape is CDC's home in one line: account type, each application's broker
// and status with how pyPSX reads it, the discrepancy flag and which pages home
// links to. A status none of pyPSX's words match is marked "unrecognised", so a
// new CDC status shows in the log before it decides a path wrongly.
func homeShape(s cgp.ResumeState) string {
	apps := make([]string, 0, len(s.Applications))
	for _, a := range s.Applications {
		apps = append(apps, fmt.Sprintf("%s:%q:%s", a.ElementName, a.Status, statusReading(a)))
	}
	drafts := make([]string, 0, len(s.ProfileDrafts))
	for _, d := range s.ProfileDrafts {
		drafts = append(drafts, fmt.Sprintf("%q", d.Status))
	}
	sections := map[string]bool{}
	for _, d := range s.Discrepancies {
		if d.Section != "" {
			sections[d.Section] = true
		}
	}
	links := make([]string, 0, len(s.Links))
	for id := range s.Links {
		links = append(links, id)
	}
	sort.Strings(links)
	return fmt.Sprintf("account=%s apps=[%s] drafts=[%s] discrepancy_flag=%v discrepancies=%d sections=%s links=%s",
		s.AccountType, strings.Join(apps, " "), strings.Join(drafts, " "), s.DiscrepancyCheck, len(s.Discrepancies),
		strings.Join(sortedKeys(sections), ","), strings.Join(links, ","))
}

func statusReading(a cgp.ApplicationRow) string {
	var r []string
	if a.IsApproved() {
		r = append(r, "approved")
	}
	if a.IsTBR() {
		r = append(r, "tbr")
	}
	if a.IsSubmitted() {
		r = append(r, "submitted")
	}
	if len(r) == 0 {
		return "unrecognised"
	}
	return strings.Join(r, "+")
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// documentsShape is CDC's document list in one line: page, kind, required,
// uploaded, CDC's status words and whether CDC's file name equals the saved
// file's (never the names).
func documentsShape(rows []cgp.DocumentRow, saved map[string]store.DraftDocument) string {
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		kind := row.Kind
		if kind == "" {
			kind = cgp.DocumentKindByPage[row.PageID]
		}
		name := "no-name"
		if row.FileName != "" {
			name = "name-differs"
			if d, ok := saved[kind]; ok && d.Filename == row.FileName {
				name = "name-same"
			} else if !ok {
				name = "name-not-saved"
			}
		}
		parts = append(parts, fmt.Sprintf("%s:%s:req=%v:up=%v:%q:%s", row.PageID, kind, row.Required, row.Uploaded, row.Status, name))
	}
	return strings.Join(parts, " ")
}

// Which saved file pyPSX last sent to CDC for each document kind, in the
// application's portal facts ("documents_sent": kind -> {saved_at, cdc_name}).
// Written after each upload CDC lists.
type sentDocument struct {
	SavedAt string `json:"saved_at"`
	CDCName string `json:"cdc_name,omitempty"`
}

func sentDocuments(ctx context.Context, st store.Store, tenant, appID string) map[string]sentDocument {
	out := map[string]sentDocument{}
	raw, err := st.GetPortalFacts(ctx, tenant, appID)
	if err != nil {
		return out
	}
	b, _ := json.Marshal(store.FactsFromJSON(raw)["documents_sent"])
	if json.Unmarshal(b, &out) != nil || out == nil { // "null" leaves a nil map
		out = map[string]sentDocument{}
	}
	return out
}

func recordSentDocument(ctx context.Context, st store.Store, tenant, appID string, sent map[string]sentDocument, kind string, d store.DraftDocument, rows []cgp.DocumentRow) {
	rec := sentDocument{SavedAt: d.UpdatedAt.UTC().Format(time.RFC3339Nano)}
	for _, row := range rows {
		if row.PageID == cgp.DocumentPages[kind] {
			rec.CDCName = row.FileName
		}
	}
	sent[kind] = rec
	_, _ = st.MergeAndStorePortalFacts(ctx, tenant, appID, map[string]any{"documents_sent": sent})
	noteDocumentListed(ctx, st, tenant, appID, kind) // the proof outlives the bytes (E15)
}

// replaceHeld decides whether a document CDC already holds is replaced by the
// saved one. Before 2026-10-30 a held document was always kept outside resolve
// mode: a retried job must not upload twice (the runner retries from the top).
// That kept wrong files an earlier attempt left on CDC when the person uploaded
// new ones in pyPSX and CDC had not flagged a correction. Now:
//   - pyPSX sent this saved file (same saved_at): kept, as before (retries);
//   - pyPSX sent an older one: replaced (the person uploaded a new file);
//   - pyPSX never sent one: replaced when CDC shows a file name and it is not the
//     saved file's name (a file from somewhere else); kept when CDC shows no name
//     or the same name. If CDC renames uploads, this replaces once, then the
//     record keeps it.
func replaceHeld(d store.DraftDocument, sent map[string]sentDocument, row cgp.DocumentRow) (bool, string) {
	if rec, ok := sent[d.Kind]; ok {
		if rec.SavedAt == d.UpdatedAt.UTC().Format(time.RFC3339Nano) {
			return false, "pyPSX sent this file"
		}
		return true, "a newer file than the one pyPSX sent"
	}
	if row.FileName != "" && row.FileName != d.Filename {
		return true, "CDC holds a file pyPSX did not send"
	}
	return false, "CDC holds it (no record, same or no file name)"
}

// sentRequestView reports page 62 showing a broker request already sent: a
// read-only view with CDC's sent-consent items and only "Submit Update Request"
// (read-only walk 2026-10-30, known-issues #258). pyPSX does not send updates.
func sentRequestView(items []cgp.PageSchemaItem) bool {
	for _, it := range items {
		switch it.ID {
		case "P62_CONSENT2", "P62_ACCEPTANCE2_1", "P62_INTDOC_1", "P62_INTDOC_1_1":
			return true
		}
	}
	return false
}
