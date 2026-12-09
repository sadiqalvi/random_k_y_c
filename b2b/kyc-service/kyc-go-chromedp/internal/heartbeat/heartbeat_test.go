package heartbeat

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type recorder struct {
	mu    sync.Mutex
	paths []string
	body  []string
	fail  int // answer 500 this many times first
}

func (r *recorder) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		b, _ := io.ReadAll(q.Body)
		if r.fail > 0 {
			r.fail--
			w.WriteHeader(500)
			return
		}
		r.paths = append(r.paths, q.Method+" "+q.URL.Path)
		r.body = append(r.body, string(b))
	})
}

func TestPingsStartSuccessFail(t *testing.T) {
	rec := &recorder{}
	srv := httptest.NewServer(rec.handler())
	defer srv.Close()
	c, err := New(srv.URL + "/ping/abc/")
	if err != nil || c == nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c.Start(ctx)
	c.Success(ctx, "walk COMPLETED")
	c.Fail(ctx, strings.Repeat("x", MaxBody+50))
	if got := strings.Join(rec.paths, ","); got != "POST /ping/abc/start,POST /ping/abc,POST /ping/abc/fail" {
		t.Fatalf("paths %s", got)
	}
	if rec.body[1] != "walk COMPLETED" || len(rec.body[2]) != MaxBody {
		t.Fatalf("bodies: %q %d", rec.body[1], len(rec.body[2]))
	}
}

func TestRetriesOnceAndNeverLogsTheURL(t *testing.T) {
	rec := &recorder{fail: 2}
	srv := httptest.NewServer(rec.handler())
	defer srv.Close()
	c, _ := New(srv.URL + "/ping/secret-uuid")
	var logged []string
	c.logf = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	c.Start(context.Background())
	if len(rec.paths) != 0 || len(logged) != 1 {
		t.Fatalf("two failures: delivered %v, logged %v", rec.paths, logged)
	}
	for _, l := range logged {
		if strings.Contains(l, "secret-uuid") {
			t.Fatal("the check's URL was logged")
		}
	}
}

func TestOnlyHTTPSOrLoopback(t *testing.T) {
	for _, bad := range []string{"http://hc-ping.com/x", "ftp://x", "not a url"} {
		if _, err := New(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if c, err := New(""); c != nil || err != nil {
		t.Fatal("unset must be a nil client")
	}
	var nilClient *Client
	nilClient.Start(context.Background()) // unset: does nothing
	if c, err := New("https://hc-ping.com/uuid"); err != nil || c == nil {
		t.Fatal(err)
	}
}
