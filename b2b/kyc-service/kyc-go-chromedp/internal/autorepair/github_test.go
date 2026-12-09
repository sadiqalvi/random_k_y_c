package autorepair

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestGitHubOpensBranchAndPullRequestOnly(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var tree, pull map[string]any
	branchExists := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("auth header missing")
		}
		calls = append(calls, r.Method+" "+r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/pypsx/pypsx-cleaned/git/ref/heads/main":
			w.Write([]byte(`{"object":{"sha":"base1"}}`))
		case r.Method == "GET" && r.URL.Path == "/repos/pypsx/pypsx-cleaned/git/commits/base1":
			w.Write([]byte(`{"tree":{"sha":"tree1"}}`))
		case r.Method == "POST" && r.URL.Path == "/repos/pypsx/pypsx-cleaned/git/trees":
			_ = json.Unmarshal(raw, &tree)
			w.Write([]byte(`{"sha":"tree2"}`))
		case r.Method == "POST" && r.URL.Path == "/repos/pypsx/pypsx-cleaned/git/commits":
			w.Write([]byte(`{"sha":"commit2"}`))
		case r.Method == "POST" && r.URL.Path == "/repos/pypsx/pypsx-cleaned/git/refs":
			if branchExists {
				w.WriteHeader(422)
				return
			}
			w.WriteHeader(201)
		case r.Method == "PATCH" && r.URL.Path == "/repos/pypsx/pypsx-cleaned/git/refs/heads/kyc/agent-abcd1234":
			w.Write([]byte(`{}`))
		case r.Method == "POST" && r.URL.Path == "/repos/pypsx/pypsx-cleaned/pulls":
			_ = json.Unmarshal(raw, &pull)
			w.WriteHeader(201)
			w.Write([]byte(`{"html_url":"https://github.com/pypsx/pypsx-cleaned/pull/77"}`))
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	g := GitHub{Token: "tok", Repo: "pypsx/pypsx-cleaned", API: srv.URL}
	files := map[string][]byte{kycRoot + "internal/cdcmap/pages/50.json": []byte("{}\n"), kycRoot + "docs/cdc-repairs/abcd1234.md": []byte("# r\n")}
	url, err := g.OpenPR(context.Background(), PullRequest{Branch: "kyc/agent-abcd1234", Title: "kyc: CDC map fix for page 50", Body: "b", Files: files, CommitMessage: "kyc: x"})
	if err != nil || url != "https://github.com/pypsx/pypsx-cleaned/pull/77" {
		t.Fatalf("open: %v %s", err, url)
	}
	if pull["base"] != "main" || pull["head"] != "kyc/agent-abcd1234" || pull["draft"] != false {
		t.Fatalf("pull: %+v", pull)
	}
	if tree["base_tree"] != "tree1" || len(tree["tree"].([]any)) != 2 {
		t.Fatalf("tree: %+v", tree)
	}
	for _, c := range calls {
		if strings.Contains(c, "heads/main") && !strings.HasPrefix(c, "GET") || strings.Contains(c, "merge") {
			t.Fatalf("touched main or merged: %v", calls)
		}
	}
	// The agent may only write map pages and its records, never code or main.
	for name, pr := range map[string]PullRequest{
		"code file":  {Branch: "kyc/agent-abcd1234", Files: map[string][]byte{kycRoot + "internal/cgp/login.go": []byte("x")}},
		"main":       {Branch: "main", Files: files},
		"other repo": {Branch: "kyc/agent-abcd1234", Files: map[string][]byte{"AGENTS.md": []byte("x")}},
	} {
		if _, err := g.OpenPR(context.Background(), pr); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestGitHubAppendKeepsEveryOldLine(t *testing.T) {
	old := "# CDC change log\n\n| Seen | Page |\n|---|---|\n| 2026-10-29 | 55.1 |\n"
	var tree map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/git/ref/heads/main"):
			w.Write([]byte(`{"object":{"sha":"b1"}}`))
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/git/commits/b1"):
			w.Write([]byte(`{"tree":{"sha":"t1"}}`))
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/contents/"):
			body, _ := json.Marshal(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(old))})
			w.Write(body)
		case strings.HasSuffix(r.URL.Path, "/git/trees"):
			_ = json.Unmarshal(raw, &tree)
			w.Write([]byte(`{"sha":"t2"}`))
		case strings.HasSuffix(r.URL.Path, "/git/commits"):
			w.Write([]byte(`{"sha":"c2"}`))
		case strings.HasSuffix(r.URL.Path, "/git/refs"):
			w.WriteHeader(201)
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			w.WriteHeader(201)
			w.Write([]byte(`{"html_url":"https://github.com/pypsx/pypsx-cleaned/pull/9"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	g := GitHub{Token: "tok", Repo: "pypsx/pypsx-cleaned", API: srv.URL}
	row := "| 2026-10-30 | 52.1 | list changed |\n"
	_, err := g.OpenPR(context.Background(), PullRequest{Branch: "kyc/agent-abcd1234", Files: map[string][]byte{kycRoot + "docs/cdc-repairs/abcd1234.md": []byte("x")}, Append: map[string][]byte{kycRoot + "docs/CDC_CHANGE_LOG.md": []byte(row)}})
	if err != nil {
		t.Fatal(err)
	}
	var appended string
	for _, e := range tree["tree"].([]any) {
		m := e.(map[string]any)
		if strings.HasSuffix(m["path"].(string), "CDC_CHANGE_LOG.md") {
			appended = m["content"].(string)
		}
	}
	if !strings.HasPrefix(appended, strings.TrimRight(old, "\n")) || !strings.HasSuffix(appended, row) {
		t.Fatalf("append: %q", appended)
	}
	if _, err := g.OpenPR(context.Background(), PullRequest{Branch: "kyc/agent-abcd1234", Files: map[string][]byte{kycRoot + "docs/cdc-repairs/abcd1234.md": []byte("x")}, Append: map[string][]byte{kycRoot + "docs/CDC_PROTECTED.md": []byte(row)}}); err == nil {
		t.Fatal("appended to a file outside the records")
	}
}
