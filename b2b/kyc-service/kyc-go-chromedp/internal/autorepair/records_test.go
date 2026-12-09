package autorepair

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Owner, 2026-10-30: the agent's changes go into the code on the server, which
// the owner's job saves to GitHub daily. Same rules as a pull request: map pages
// and records only, the logs append-only; a held fix never writes its page.
func TestDiskRecordsFollowThePullRequestRules(t *testing.T) {
	root := t.TempDir()
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	if err := os.MkdirAll(at(kycRoot+"internal/cdcmap/pages"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(at(kycRoot+"docs"), 0o755)
	oldLog := "# CDC change log\n\n| Seen | Page |\n|---|---|\n| 2026-10-29 | 55.1 |\n"
	os.WriteFile(at(kycRoot+"docs/CDC_CHANGE_LOG.md"), []byte(oldLog), 0o644)
	os.WriteFile(at(kycRoot+"internal/cdcmap/pages/54.json"), []byte("old\n"), 0o644)
	d := Disk{Root: root}
	row := "| 2026-10-30 | 54.1 | tickbox after proceed |\n"
	pr := PullRequest{Branch: "kyc/agent-abcd1234", Draft: true,
		Files:  map[string][]byte{kycRoot + "internal/cdcmap/pages/54.json": []byte("candidate\n"), kycRoot + "docs/cdc-repairs/abcd1234.md": []byte("# r\n")},
		Append: map[string][]byte{kycRoot + "docs/CDC_CHANGE_LOG.md": []byte(row)}}
	where, err := d.OpenPR(context.Background(), pr)
	if err != nil || where != "server:"+kycRoot+"docs/cdc-repairs/abcd1234.md" {
		t.Fatalf("held: %q %v", where, err)
	}
	if page, _ := os.ReadFile(at(kycRoot + "internal/cdcmap/pages/54.json")); string(page) != "old\n" {
		t.Fatal("a held fix wrote its map page")
	}
	log, _ := os.ReadFile(at(kycRoot + "docs/CDC_CHANGE_LOG.md"))
	if !strings.HasPrefix(string(log), strings.TrimRight(oldLog, "\n")) || !strings.HasSuffix(string(log), row) {
		t.Fatalf("log: %q", log)
	}
	pr.Draft = false
	if _, err := d.OpenPR(context.Background(), pr); err != nil {
		t.Fatal(err)
	}
	if page, _ := os.ReadFile(at(kycRoot + "internal/cdcmap/pages/54.json")); string(page) != "candidate\n" {
		t.Fatal("released page not written")
	}
	if err := d.RestorePage(context.Background(), "54", []byte("old\n")); err != nil {
		t.Fatal(err)
	}
	if page, _ := os.ReadFile(at(kycRoot + "internal/cdcmap/pages/54.json")); string(page) != "old\n" {
		t.Fatal("rollback did not restore the page")
	}
	for name, bad := range map[string]PullRequest{
		"code file":  {Branch: "kyc/agent-abcd1234", Files: map[string][]byte{kycRoot + "internal/cgp/login.go": []byte("x")}},
		"protected":  {Branch: "kyc/agent-abcd1234", Files: map[string][]byte{kycRoot + "docs/cdc-repairs/abcd1234.md": []byte("x")}, Append: map[string][]byte{kycRoot + "docs/CDC_PROTECTED.md": []byte(row)}},
		"escape":     {Branch: "kyc/agent-abcd1234", Files: map[string][]byte{kycRoot + "docs/cdc-repairs/../../x.md": []byte("x")}},
		"bad branch": {Branch: "main", Files: map[string][]byte{kycRoot + "docs/cdc-repairs/abcd1234.md": []byte("x")}},
	} {
		if _, err := d.OpenPR(context.Background(), bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := (Disk{Root: t.TempDir()}).OpenPR(context.Background(), pr); err == nil {
		t.Fatal("wrote into a directory that is not the repository")
	}
}
