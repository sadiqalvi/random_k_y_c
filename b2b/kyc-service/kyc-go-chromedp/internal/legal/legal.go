// Package legal keeps pyPSX's legal documents for the KYC platform in step with the
// owner's GitHub repo (owner, 2026-11-07: "you can make it so that you can weekly
// update the documentation on our side from there, so that when i update it, we dont
// have to change anything in the code"). The repo is the only place they are edited.
// A sync reads it, keeps every version it has seen, and the API always serves the
// newest. A failed sync changes nothing: the last good version stays on.
package legal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Defaults: the owner's repo and the documents a person using KYC can be shown.
// A folder is listed on every sync, so a new file in it needs no change here.
// Left out on purpose: 00_README (internal open decisions), the partner contracts
// (MSA, order form, SLA, DPA) and the broker and due-diligence folders, which are
// between pyPSX and a company, not for an applicant. KYC_LEGAL_PATHS overrides.
const (
	DefaultRepo = "amaanjbutt/pypsx-costing"
	DefaultRef  = "main"
)

var DefaultPaths = []string{
	"02_Legal_and_Compliance/2.3_Customer_Documents/users",
	"02_Legal_and_Compliance/2.3_Customer_Documents/broker-api/05_End_User_Terms_Flow_Down.md",
	// Blank forms (PDF) a person fills in and uploads, the owner adds them here
	// (owner, 2026-11-07). A path that does not exist yet is skipped.
	"02_Legal_and_Compliance/2.6_Forms",
}

// Form is one version of a blank form from the repo: a PDF a person downloads,
// fills in and uploads. Name is the file name, which says which document it is
// for (api.formKind).
type Form struct {
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Source    string    `json:"source"`
	Content   []byte    `json:"-"`
	FetchedAt time.Time `json:"fetched_at"`
}

// FormStore keeps every version of the forms, beside the documents.
type FormStore interface {
	SaveLegalForm(ctx context.Context, f Form) (bool, error)
	LegalForms(ctx context.Context) ([]Form, error) // newest of each, with content
	LegalForm(ctx context.Context, name string) (Form, bool, error)
}

const maxForm = 5 << 20

var formName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,120}\.pdf$`)

// errMissing: GitHub has no such path (yet).
var errMissing = errors.New("not in the repo")

// DefaultEvery is how often the repo is read (owner, 2026-11-07: weekly).
const DefaultEvery = 7 * 24 * time.Hour

const maxDocument = 1 << 20

// Document is one version of one document.
type Document struct {
	ID string `json:"id"` // terms-of-service, from the file name
	// Title is the document's first heading.
	Title string `json:"title"`
	// Version is the repo's blob sha for this text. It is what an acceptance
	// records, and it changes when the owner changes the file.
	Version string `json:"version"`
	Source  string `json:"source"` // path in the repo
	// Draft: the document still says DRAFT in its heading lines.
	Draft     bool      `json:"draft"`
	Markdown  string    `json:"markdown"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Store keeps every version seen. Save reports whether this version is new.
type Store interface {
	SaveLegalDocument(ctx context.Context, d Document) (bool, error)
	LegalDocuments(ctx context.Context) ([]Document, error)
	LegalDocument(ctx context.Context, id string) (Document, bool, error)
	LegalSyncedAt(ctx context.Context) (time.Time, error)
	SetLegalSyncedAt(ctx context.Context, at time.Time) error
}

// Fetcher reads the repo through GitHub's contents API.
type Fetcher struct {
	Repo  string
	Ref   string
	Paths []string
	Token string // needed: the repo is private (read 2026-11-07, 404 without one)
	HTTP  *http.Client
	API   string // tests only
}

// FromEnv is the fetcher the settings describe. ok is false when no token is set:
// the sync is then off, and the API serves what it already holds.
func FromEnv() (Fetcher, bool) {
	f := Fetcher{Repo: DefaultRepo, Ref: DefaultRef, Paths: DefaultPaths, Token: strings.TrimSpace(os.Getenv("KYC_LEGAL_GITHUB_TOKEN"))}
	if v := strings.TrimSpace(os.Getenv("KYC_LEGAL_REPO")); v != "" {
		f.Repo = v
	}
	if v := strings.TrimSpace(os.Getenv("KYC_LEGAL_REF")); v != "" {
		f.Ref = v
	}
	if v := strings.TrimSpace(os.Getenv("KYC_LEGAL_PATHS")); v != "" {
		f.Paths = nil
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				f.Paths = append(f.Paths, p)
			}
		}
	}
	return f, f.Token != ""
}

type contentEntry struct {
	Type string `json:"type"`
	Name string `json:"name"`
	Path string `json:"path"`
	SHA  string `json:"sha"`
}

func (f Fetcher) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (f Fetcher) get(ctx context.Context, repoPath, accept string, max int64) ([]byte, error) {
	api := f.API
	if api == "" {
		api = "https://api.github.com"
	}
	u := api + "/repos/" + f.Repo + "/contents/" + (&url.URL{Path: repoPath}).EscapedPath() + "?ref=" + url.QueryEscape(f.Ref)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if f.Token != "" {
		req.Header.Set("Authorization", "Bearer "+f.Token)
	}
	res, err := f.client().Do(req)
	if err != nil {
		return nil, errors.New("GitHub unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", errMissing, repoPath)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %d for %s", res.StatusCode, repoPath)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return nil, errors.New("GitHub answer unreadable")
	}
	if int64(len(raw)) > max {
		return nil, fmt.Errorf("%s is too large", repoPath)
	}
	return raw, nil
}

// entries lists a folder, or the one file a path names.
func (f Fetcher) entries(ctx context.Context, repoPath string) ([]contentEntry, error) {
	raw, err := f.get(ctx, repoPath, "application/vnd.github+json", 4<<20)
	if err != nil {
		return nil, err
	}
	var list []contentEntry
	if json.Unmarshal(raw, &list) == nil {
		return list, nil
	}
	var one contentEntry
	if json.Unmarshal(raw, &one) != nil || one.Path == "" {
		return nil, errors.New("GitHub answer not understood")
	}
	return []contentEntry{one}, nil
}

// Fetch reads every document and form. Any failure fails the whole read, so a
// half-read repo never looks like documents were withdrawn. A configured path the
// repo does not have yet (the forms folder before the owner adds it) is skipped;
// with no document at all the read fails, which is also what a wrong token gives.
func (f Fetcher) Fetch(ctx context.Context, now time.Time) ([]Document, []Form, error) {
	var out []Document
	var forms []Form
	seen := map[string]string{}
	for _, p := range f.Paths {
		entries, err := f.entries(ctx, p)
		if errors.Is(err, errMissing) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for _, e := range entries {
			if e.Type == "file" && strings.HasSuffix(strings.ToLower(e.Name), ".pdf") && formName.MatchString(e.Name) {
				raw, err := f.get(ctx, e.Path, "application/vnd.github.raw+json", maxForm)
				if err != nil {
					return nil, nil, err
				}
				if !strings.HasPrefix(string(raw), "%PDF-") {
					return nil, nil, fmt.Errorf("%s is not a PDF", e.Path)
				}
				forms = append(forms, Form{Name: e.Name, Version: e.SHA, Source: e.Path, Content: raw, FetchedAt: now.UTC()})
				continue
			}
			if e.Type != "file" || !strings.HasSuffix(strings.ToLower(e.Name), ".md") || internalFile(e.Name) {
				continue
			}
			raw, err := f.get(ctx, e.Path, "application/vnd.github.raw+json", maxDocument)
			if err != nil {
				return nil, nil, err
			}
			d := Parse(e.Name, e.Path, e.SHA, string(raw), now)
			if other, dup := seen[d.ID]; dup {
				return nil, nil, fmt.Errorf("%s and %s have the same id", other, e.Path)
			}
			seen[d.ID] = e.Path
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil, nil, errors.New("no documents found in the repo")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out, forms, nil
}

func internalFile(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), "00_") || strings.EqualFold(name, "README.md")
}

var (
	idPrefix  = regexp.MustCompile(`^[0-9]+[_-]`)
	idUnsafe  = regexp.MustCompile(`[^a-z0-9]+`)
	draftMark = regexp.MustCompile(`(?i)\bdraft\b`)
)

// Parse turns a file into a Document. Drafting notes are left out: they are
// addressed to the founders ("confirm the bracketed items"), and the repo's own
// README says to remove them before a document is shown.
func Parse(name, source, sha, text string, now time.Time) Document {
	id := strings.TrimSuffix(path.Base(name), path.Ext(name))
	id = idPrefix.ReplaceAllString(id, "")
	id = strings.Trim(idUnsafe.ReplaceAllString(strings.ToLower(id), "-"), "-")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	note := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(strings.ToLower(strings.TrimLeft(t, "> *_")), "drafting note") {
			note = strings.HasPrefix(t, ">")
			continue
		}
		if note && strings.HasPrefix(t, ">") {
			continue
		}
		note = false
		kept = append(kept, l)
	}
	d := Document{ID: id, Source: source, Version: sha, Markdown: strings.TrimSpace(strings.Join(kept, "\n")) + "\n", FetchedAt: now.UTC()}
	head := 0
	for _, l := range kept {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if d.Title == "" && strings.HasPrefix(t, "# ") {
			d.Title = strings.TrimSpace(strings.TrimPrefix(t, "# "))
		}
		if draftMark.MatchString(t) {
			d.Draft = true
		}
		if head++; head >= 3 {
			break
		}
	}
	if d.Title == "" {
		d.Title = strings.ReplaceAll(id, "-", " ")
	}
	return d
}

// Sync reads the repo once and keeps what changed. Changed names the documents
// with a new version.
func Sync(ctx context.Context, st Store, f Fetcher, now time.Time) (changed []string, err error) {
	docs, forms, err := f.Fetch(ctx, now)
	if err != nil {
		return nil, err
	}
	for _, d := range docs {
		isNew, err := st.SaveLegalDocument(ctx, d)
		if err != nil {
			return changed, err
		}
		if isNew {
			changed = append(changed, d.ID)
		}
	}
	if fs, ok := st.(FormStore); ok {
		for _, form := range forms {
			isNew, err := fs.SaveLegalForm(ctx, form)
			if err != nil {
				return changed, err
			}
			if isNew {
				changed = append(changed, form.Name)
			}
		}
	}
	return changed, st.SetLegalSyncedAt(ctx, now)
}

// Run syncs when one is due: at start if the last was more than every ago, then
// checks each hour. The due time is kept in the store, so a restart does not read
// again, and a failure is tried at the next check.
func Run(ctx context.Context, st Store, f Fetcher, every time.Duration, logf func(string, ...any)) {
	check := func() {
		last, err := st.LegalSyncedAt(ctx)
		if err != nil {
			logf("legal documents: store unavailable")
			return
		}
		if !last.IsZero() && time.Since(last) < every {
			return
		}
		changed, err := Sync(ctx, st, f, time.Now())
		if err != nil {
			logf("legal documents: sync failed: %v; the last versions stay on", err)
			return
		}
		logf("legal documents: synced from %s, changed: %s", f.Repo, strings.Join(changed, ", "))
	}
	check()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			check()
		}
	}
}
