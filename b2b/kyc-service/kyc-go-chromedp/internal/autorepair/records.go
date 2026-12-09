package autorepair

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Disk keeps the agent's records in the code on the server instead of a pull
// request (owner, 2026-10-30: "the changes will be made directly to the code on
// the cloud server", which the owner's own job saves to GitHub every day).
// Root is the repository's top directory as the worker sees it. The rules are
// GitHub's: only map pages and repair records are written, and the change log
// and the Sahulat form only get lines appended.
//
// The map the live flow uses is the released version in the database, not
// these files; they keep the code in step, so the next build ships what is
// live. So a map page is written only for a released fix (never for a held
// one), and a rollback puts the page back (RestorePage).
type Disk struct {
	Root string
}

// PageRestorer puts a page file back after a rollback. A pull request needs
// none: it is simply not merged.
type PageRestorer interface {
	RestorePage(ctx context.Context, page string, content []byte) error
}

func (d Disk) check() error {
	if d.Root == "" {
		return errors.New("records directory not set")
	}
	if fi, err := os.Stat(filepath.Join(d.Root, filepath.FromSlash(kycRoot+"internal/cdcmap/pages"))); err != nil || !fi.IsDir() {
		return errors.New("records directory is not the repository (no CDC map pages)")
	}
	return nil
}

func (d Disk) OpenPR(_ context.Context, pr PullRequest) (string, error) {
	if err := d.check(); err != nil {
		return "", err
	}
	if !branchName.MatchString(pr.Branch) || len(pr.Files) == 0 || len(pr.Files) > 10 {
		return "", errors.New("invalid agent record")
	}
	record := ""
	paths := make([]string, 0, len(pr.Files))
	for p := range pr.Files {
		if !repoPath.MatchString(p) {
			return "", errors.New("the agent may only write CDC map pages and repair records")
		}
		paths = append(paths, p)
		if strings.Contains(p, "/docs/cdc-repairs/") {
			record = p
		}
	}
	for p := range pr.Append {
		if !appendPath.MatchString(p) {
			return "", errors.New("the agent may only append to the change log and the Sahulat form")
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		// A held fix is not live: its candidate page must not reach the code.
		if pr.Draft && strings.Contains(p, "/internal/cdcmap/pages/") {
			continue
		}
		if err := d.write(p, pr.Files[p]); err != nil {
			return "", err
		}
	}
	appendPaths := make([]string, 0, len(pr.Append))
	for p := range pr.Append {
		appendPaths = append(appendPaths, p)
	}
	sort.Strings(appendPaths)
	for _, p := range appendPaths {
		full := filepath.Join(d.Root, filepath.FromSlash(p))
		old, err := os.ReadFile(full)
		if err != nil {
			return "", errors.New("could not read " + p)
		}
		next := strings.TrimRight(string(old), "\r\n") + "\n" + strings.TrimRight(string(pr.Append[p]), "\n") + "\n"
		if err := d.write(p, []byte(next)); err != nil {
			return "", err
		}
	}
	if record == "" {
		record = paths[0]
	}
	return "server:" + record, nil
}

func (d Disk) RestorePage(_ context.Context, page string, content []byte) error {
	if err := d.check(); err != nil {
		return err
	}
	p := kycRoot + "internal/cdcmap/pages/" + page + ".json"
	if !repoPath.MatchString(p) {
		return errors.New("invalid page")
	}
	return d.write(p, content)
}

// write replaces a file whole (temporary file, then rename), so a reader or
// the daily save never sees half a page.
func (d Disk) write(rel string, content []byte) error {
	full := filepath.Join(d.Root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return errors.New("could not create the record directory")
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".agent-*")
	if err != nil {
		return errors.New("could not write " + rel)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return errors.New("could not write " + rel)
	}
	if err := tmp.Close(); err != nil {
		return errors.New("could not write " + rel)
	}
	if err := os.Rename(tmp.Name(), full); err != nil {
		return errors.New("could not write " + rel)
	}
	return nil
}
