package autorepair

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// GitHub opens the agent's branch and pull request through the REST API, so
// the worker needs no checkout (plan 3.8). The token needs contents and pull
// request rights on Repo only. It never pushes to Base and never merges.
type GitHub struct {
	Token string
	Repo  string // owner/name
	Base  string // default main
	API   string // default https://api.github.com
	HTTP  *http.Client
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var branchName = regexp.MustCompile(`^kyc/agent-[a-z0-9-]{4,64}$`)
var repoPath = regexp.MustCompile(`^b2b/kyc-service/kyc-go-chromedp/(internal/cdcmap/pages/[0-9]{1,4}\.json|docs/cdc-repairs/[a-z0-9-]{4,64}\.md)$`)
var appendPath = regexp.MustCompile(`^b2b/kyc-service/kyc-go-chromedp/docs/(CDC_CHANGE_LOG|SAHULAT_FORM|cdc-repairs/INDEX)\.md$`)

func (g GitHub) base() string {
	if g.Base == "" {
		return "main"
	}
	return g.Base
}
func (g GitHub) api() string {
	if g.API == "" {
		return "https://api.github.com"
	}
	return strings.TrimRight(g.API, "/")
}

func (g GitHub) call(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.api()+"/repos/"+g.Repo+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := g.HTTP
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := c.Do(req)
	if err != nil {
		return 0, errors.New("GitHub request failed")
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		// Never echo the response body: it can contain request data.
		return res.StatusCode, fmt.Errorf("GitHub %s %s answered %d", method, strings.SplitN(path, "?", 2)[0], res.StatusCode)
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return res.StatusCode, errors.New("invalid GitHub response")
	}
	return res.StatusCode, nil
}

// OpenPR commits Files on Branch (created from Base, or moved if it exists) and
// opens a pull request into Base, or returns the one already open.
func (g GitHub) OpenPR(ctx context.Context, pr PullRequest) (string, error) {
	if g.Token == "" || !repoName.MatchString(g.Repo) {
		return "", errors.New("GitHub repository and token required")
	}
	if !branchName.MatchString(pr.Branch) || pr.Branch == g.base() || len(pr.Files) == 0 || len(pr.Files) > 10 {
		return "", errors.New("invalid agent branch or files")
	}
	paths := make([]string, 0, len(pr.Files))
	for p := range pr.Files {
		if !repoPath.MatchString(p) {
			return "", errors.New("the agent may only write CDC map pages and repair records")
		}
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if _, err := g.call(ctx, "GET", "/git/ref/heads/"+g.base(), nil, &ref); err != nil {
		return "", err
	}
	var commit struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if _, err := g.call(ctx, "GET", "/git/commits/"+ref.Object.SHA, nil, &commit); err != nil {
		return "", err
	}
	type entry struct {
		Path    string `json:"path"`
		Mode    string `json:"mode"`
		Type    string `json:"type"`
		Content string `json:"content"`
	}
	tree := make([]entry, 0, len(paths)+len(pr.Append))
	for _, p := range paths {
		tree = append(tree, entry{Path: p, Mode: "100644", Type: "blob", Content: string(pr.Files[p])})
	}
	// Append-only records (owner, 2026-10-30: the holy grail and the change log
	// keep every old line). The file is read from Base and the lines go at its end.
	appendPaths := make([]string, 0, len(pr.Append))
	for p := range pr.Append {
		if !appendPath.MatchString(p) {
			return "", errors.New("the agent may only append to the change log and the Sahulat form")
		}
		appendPaths = append(appendPaths, p)
	}
	sort.Strings(appendPaths)
	for _, p := range appendPaths {
		var file struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		if _, err := g.call(ctx, "GET", "/contents/"+p+"?ref="+g.base(), nil, &file); err != nil {
			return "", err
		}
		old, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
		if err != nil || file.Encoding != "base64" {
			return "", errors.New("could not read " + p + " on " + g.base())
		}
		next := strings.TrimRight(string(old), "\n") + "\n" + strings.TrimRight(string(pr.Append[p]), "\n") + "\n"
		if !strings.HasPrefix(next, strings.TrimRight(string(old), "\n")) {
			return "", errors.New("append would change existing lines")
		}
		tree = append(tree, entry{Path: p, Mode: "100644", Type: "blob", Content: next})
	}
	var newTree struct {
		SHA string `json:"sha"`
	}
	if _, err := g.call(ctx, "POST", "/git/trees", map[string]any{"base_tree": commit.Tree.SHA, "tree": tree}, &newTree); err != nil {
		return "", err
	}
	var newCommit struct {
		SHA string `json:"sha"`
	}
	if _, err := g.call(ctx, "POST", "/git/commits", map[string]any{"message": pr.CommitMessage, "tree": newTree.SHA, "parents": []string{ref.Object.SHA}}, &newCommit); err != nil {
		return "", err
	}
	status, err := g.call(ctx, "POST", "/git/refs", map[string]string{"ref": "refs/heads/" + pr.Branch, "sha": newCommit.SHA}, nil)
	if status == http.StatusUnprocessableEntity {
		// The branch exists from an earlier attempt of the same repair.
		_, err = g.call(ctx, "PATCH", "/git/refs/heads/"+pr.Branch, map[string]any{"sha": newCommit.SHA, "force": true}, nil)
	}
	if err != nil {
		return "", err
	}
	var opened struct {
		HTMLURL string `json:"html_url"`
	}
	status, err = g.call(ctx, "POST", "/pulls", map[string]any{"title": pr.Title, "head": pr.Branch, "base": g.base(), "body": pr.Body, "draft": pr.Draft}, &opened)
	if status == http.StatusUnprocessableEntity {
		owner := strings.SplitN(g.Repo, "/", 2)[0]
		var list []struct {
			HTMLURL string `json:"html_url"`
		}
		if _, err := g.call(ctx, "GET", "/pulls?state=open&head="+owner+":"+pr.Branch, nil, &list); err != nil || len(list) == 0 {
			return "", errors.New("pull request not opened")
		}
		return list[0].HTMLURL, nil
	}
	if err != nil {
		return "", err
	}
	return opened.HTMLURL, nil
}
