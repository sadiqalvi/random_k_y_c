package legal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type memStore struct {
	docs   map[string][]Document
	forms  map[string]Form
	synced time.Time
}

func (m *memStore) SaveLegalDocument(_ context.Context, d Document) (bool, error) {
	if m.docs == nil {
		m.docs = map[string][]Document{}
	}
	for _, o := range m.docs[d.ID] {
		if o.Version == d.Version {
			return false, nil
		}
	}
	m.docs[d.ID] = append(m.docs[d.ID], d)
	return true, nil
}
func (m *memStore) LegalDocuments(context.Context) ([]Document, error) { return nil, nil }
func (m *memStore) LegalDocument(context.Context, string) (Document, bool, error) {
	return Document{}, false, nil
}
func (m *memStore) LegalSyncedAt(context.Context) (time.Time, error) { return m.synced, nil }
func (m *memStore) SetLegalSyncedAt(_ context.Context, at time.Time) error {
	m.synced = at
	return nil
}

// A fake of GitHub's contents API: a folder with a README, a document and a file
// the owner adds later.
func fakeGitHub(t *testing.T, files map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(404) // what GitHub answers for a private repo without a token
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/repos/o/r/contents/")
		if strings.Contains(r.Header.Get("Accept"), "raw") {
			text, ok := files[p]
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Write([]byte(text))
			return
		}
		if text, ok := files[p]; ok {
			json.NewEncoder(w).Encode(contentEntry{Type: "file", Name: p[strings.LastIndex(p, "/")+1:], Path: p, SHA: "sha-" + text[:3]})
			return
		}
		var list []contentEntry
		for name, text := range files {
			if strings.HasPrefix(name, p+"/") {
				list = append(list, contentEntry{Type: "file", Name: name[len(p)+1:], Path: name, SHA: "sha-" + text[:3]})
			}
		}
		if list == nil {
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(list)
	}))
}

// Owner, 2026-11-07: "when i update it, we dont have to change anything in the
// code". A changed file gets a new version, a new file appears, and the old version
// stays for acceptances that name it.
func TestSyncPicksUpWhatTheOwnerChanges(t *testing.T) {
	files := map[string]string{
		"users/00_README.md":           "# Index\nOpen decisions",
		"users/01_Terms_of_Service.md": "# pyPSX Terms of Service\n\n**DRAFT v0.1**\n\nText one.",
	}
	gh := fakeGitHub(t, files)
	defer gh.Close()
	f := Fetcher{Repo: "o/r", Ref: "main", Paths: []string{"users"}, Token: "tok", API: gh.URL}
	st := &memStore{}
	now := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	changed, err := Sync(context.Background(), st, f, now)
	if err != nil || len(changed) != 1 || changed[0] != "terms-of-service" {
		t.Fatalf("%v %v", changed, err)
	}
	if !st.synced.Equal(now) {
		t.Fatal("sync time not kept")
	}
	if changed, _ = Sync(context.Background(), st, f, now); len(changed) != 0 {
		t.Fatalf("nothing changed, but %v", changed)
	}
	files["users/01_Terms_of_Service.md"] = "v2 # pyPSX Terms of Service\n\nFinal."
	files["users/10_New_Policy.md"] = "# A new policy\n\nText."
	changed, err = Sync(context.Background(), st, f, now)
	if err != nil || len(changed) != 2 {
		t.Fatalf("%v %v", changed, err)
	}
	if len(st.docs["terms-of-service"]) != 2 {
		t.Fatal("the earlier version must be kept")
	}
	if _, ok := st.docs["new-policy"]; !ok {
		t.Fatal("a new file in the folder must appear with no code change")
	}
	if _, ok := st.docs["readme"]; ok || st.docs["index"] != nil {
		t.Fatal("the internal README was published")
	}
}

func (m *memStore) SaveLegalForm(_ context.Context, f Form) (bool, error) {
	if m.forms == nil {
		m.forms = map[string]Form{}
	}
	if o, ok := m.forms[f.Name]; ok && o.Version == f.Version {
		return false, nil
	}
	m.forms[f.Name] = f
	return true, nil
}
func (m *memStore) LegalForms(context.Context) ([]Form, error) { return nil, nil }
func (m *memStore) LegalForm(context.Context, string) (Form, bool, error) {
	return Form{}, false, nil
}

// Blank forms come from the repo too (owner, 2026-11-07: "i will add that form on
// the github repo"). The forms folder may not exist yet: that is not a failure.
func TestSyncForms(t *testing.T) {
	files := map[string]string{"users/01_Terms.md": "# Terms\n\nx"}
	gh := fakeGitHub(t, files)
	defer gh.Close()
	f := Fetcher{Repo: "o/r", Ref: "main", Paths: []string{"users", "forms"}, Token: "tok", API: gh.URL}
	st := &memStore{}
	if _, err := Sync(context.Background(), st, f, time.Now()); err != nil {
		t.Fatalf("a missing forms folder failed the sync: %v", err)
	}
	files["forms/zakat_declaration.pdf"] = "%PDF-1.7 blank"
	files["forms/notes.txt"] = "ignored"
	changed, err := Sync(context.Background(), st, f, time.Now())
	if err != nil || len(changed) != 1 || changed[0] != "zakat_declaration.pdf" || string(st.forms["zakat_declaration.pdf"].Content) != "%PDF-1.7 blank" {
		t.Fatalf("%v %v %v", changed, err, st.forms)
	}
	files["forms/fake.pdf"] = "<html>not a pdf"
	if _, err := Sync(context.Background(), st, f, time.Now()); err == nil {
		t.Fatal("a file named .pdf that is not one was kept")
	}
}

// A sync that cannot read changes nothing and the last versions stay.
func TestFailedSyncKeepsTheLastVersions(t *testing.T) {
	gh := fakeGitHub(t, map[string]string{"users/01_Terms.md": "# T\n\nx"})
	defer gh.Close()
	f := Fetcher{Repo: "o/r", Ref: "main", Paths: []string{"users"}, Token: "wrong", API: gh.URL}
	st := &memStore{}
	if _, err := Sync(context.Background(), st, f, time.Now()); err == nil {
		t.Fatal("a bad token must fail the sync")
	}
	if !st.synced.IsZero() || len(st.docs) != 0 {
		t.Fatal("a failed sync must not count")
	}
}

func TestParse(t *testing.T) {
	d := Parse("01_Terms_of_Service.md", "users/01_Terms_of_Service.md", "abc", "# pyPSX Terms\r\n\r\n**DRAFT v0.1 — 6 Oct 2026**\r\n\r\nReal text.\r\n\r\n> Drafting note: confirm the items.\r\n> Second line of the note.\r\n\r\nMore text.\r\n", time.Now())
	if d.ID != "terms-of-service" || d.Title != "pyPSX Terms" || !d.Draft || d.Version != "abc" {
		t.Fatalf("%+v", d)
	}
	if strings.Contains(d.Markdown, "Drafting note") || strings.Contains(d.Markdown, "Second line") {
		t.Fatalf("a drafting note was kept: %s", d.Markdown)
	}
	if !strings.Contains(d.Markdown, "More text.") {
		t.Fatalf("text after the note was lost: %s", d.Markdown)
	}
	if final := Parse("02_X.md", "x", "s", "# X\n\nVersion 1.0\n\nEffective 1 Jan.\n\nOur draft of history is here.", time.Now()); final.Draft {
		t.Fatal("the word draft in the body, past the heading lines, is not a draft mark")
	}
}

// Nothing in a document can become a script on the sign-up pages.
func TestRenderEscapes(t *testing.T) {
	out := HTML("# Title <script>x</script>\n\nA <img src=x onerror=y> **bold** [ok](https://a.example/b) [bad](javascript:alert(1))\n\n| A | B |\n|---|---|\n| <b>1</b> | 2 |\n\n- one\n- two\n\n> quote\n")
	for _, bad := range []string{"<script", "<img", "<b>1", `href="javascript`} {
		if strings.Contains(out, bad) {
			t.Errorf("rendered %q: %s", bad, out)
		}
	}
	for _, want := range []string{"<h1>", "<strong>bold</strong>", `href="https://a.example/b"`, "<table>", "<td>", "<li>one</li>", "<blockquote>"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %s", want, out)
		}
	}
}
