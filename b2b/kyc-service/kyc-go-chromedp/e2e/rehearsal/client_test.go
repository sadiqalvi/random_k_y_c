//go:build rehearsal

// Package rehearsal holds the seven end-to-end journeys of Phase 3
// (docs/kyc-overhaul/fake-cdc.md). They run only inside the sealed rehearsal
// network (scripts/rehearse.sh): partner API calls go through the live nginx
// file to kyc-api, the worker drives fake-cdc with Chromium, and the
// assertions read Postgres.
//
//	REHEARSAL_API        https://brokerapi.pypsx.com (resolved to REHEARSAL_NGINX)
//	REHEARSAL_NGINX      host:port nginx listens on (nginx-direct:443)
//	REHEARSAL_FAKE_CDC   http://fake-cdc:8080 (its /_admin endpoints only)
//	REHEARSAL_DB         the rehearsal Postgres
//	REHEARSAL_KEY_ID / REHEARSAL_KEY_SECRET  the seeded partner key
package rehearsal

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type stack struct {
	api, fake, keyID, secret string
	http                     *http.Client
	db                       *sql.DB
}

func newStack(t *testing.T) *stack {
	t.Helper()
	api := os.Getenv("REHEARSAL_API")
	if api == "" {
		t.Skip("REHEARSAL_API not set: the journeys run in scripts/rehearse.sh")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // the rehearsal's own certificate
	if ng := os.Getenv("REHEARSAL_NGINX"); ng != "" {
		d := &net.Dialer{Timeout: 10 * time.Second}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasSuffix(addr, ":443") && strings.Contains(addr, "pypsx.com") {
				addr = ng
			}
			return d.DialContext(ctx, network, addr)
		}
	}
	s := &stack{api: strings.TrimRight(api, "/"), fake: strings.TrimRight(env("REHEARSAL_FAKE_CDC", "http://127.0.0.1:18080"), "/"),
		keyID: env("REHEARSAL_KEY_ID", "KYC_REHEARSAL"), secret: os.Getenv("REHEARSAL_KEY_SECRET"),
		http: &http.Client{Transport: tr, Timeout: 120 * time.Second}}
	if dsn := os.Getenv("REHEARSAL_DB"); dsn != "" {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		s.db = db
	}
	return s
}

type resp struct {
	Code int
	Body []byte
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("not JSON (%d): %.300s", r.Code, r.Body)
	}
	return m
}

func (s *stack) call(t *testing.T, method, path string, body any) resp {
	t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		case []byte:
			rd = bytes.NewReader(b)
		default:
			raw, _ := json.Marshal(b)
			rd = bytes.NewReader(raw)
		}
	}
	req, _ := http.NewRequest(method, s.api+path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("PYPSX-ORG-API-KEY-ID", s.keyID)
	req.Header.Set("PYPSX-ORG-API-SECRET-KEY", s.secret)
	res, err := s.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, b}
}

func (s *stack) fakePost(t *testing.T, path string, body any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	res, err := http.Post(s.fake+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("fake-cdc %s: %v", path, err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("fake-cdc %s: %d %s", path, res.StatusCode, b)
	}
}

type fakeState struct {
	Account *struct {
		Type, ProfileID                                      string
		Registered, Step1Done, EmailVerified, MobileVerified bool
		DateLocked, Liveness, IBANPressed                    bool
		RaastFlag, BelongTo                                  string
		TypeSwitch                                           int
		Done                                                 map[string]bool
		Docs                                                 map[string]*struct {
			Name   string
			Size   int
			SHA256 string
		}
		App *struct {
			TranID, Status, Remarks string
			Resubmits               int
			Discrepant, NoteKept    bool
		}
	} `json:"account"`
	EmailCode string   `json:"email_code"`
	SMSCode   string   `json:"sms_code"`
	P50Email  string   `json:"p50_email_code"`
	P50SMS    string   `json:"p50_sms_code"`
	Missing   []string `json:"missing_docs"`
	HubReady  bool     `json:"hub_ready"`
	Events    []struct {
		Kind, Page, Step, Request, Outcome string
	} `json:"events"`
}

func (s *stack) fakeState(t *testing.T, cnic string) fakeState {
	t.Helper()
	res, err := http.Get(s.fake + "/_admin/state?cnic=" + cnic)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var st fakeState
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

// pressed: how many times the worker sent this request on this page.
func (st fakeState) pressed(page, request string) (n int) {
	for _, e := range st.Events {
		if (e.Kind == "accept" || e.Kind == "upload") && e.Page == page && e.Request == request {
			n++
		}
	}
	return n
}

func (st fakeState) outcome(page, request string) []string {
	var out []string
	for _, e := range st.Events {
		if e.Kind == "accept" && e.Page == page && (request == "" || e.Request == request) {
			out = append(out, e.Outcome)
		}
	}
	return out
}

type job struct {
	ID        string          `json:"job_id"`
	Status    string          `json:"status"`
	Done      bool            `json:"done"`
	Succeeded bool            `json:"succeeded"`
	Result    json.RawMessage `json:"result"`
	Error     string          `json:"error"`
}

func (j job) result() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(j.Result, &m)
	return m
}

// step enqueues one call that answers 202 with a job, and waits for the job.
func (s *stack) step(t *testing.T, app, path string, body any, wait time.Duration) job {
	t.Helper()
	r := s.call(t, "POST", "/v1/kyc/applications/"+app+path, body)
	if r.Code != 202 && r.Code != 200 {
		t.Fatalf("POST %s: %d %.400s", path, r.Code, r.Body)
	}
	var j job
	_ = json.Unmarshal(r.Body, &j)
	if j.ID == "" {
		var m map[string]any
		_ = json.Unmarshal(r.Body, &m)
		if id, _ := m["sign_in_job_id"].(string); id != "" {
			j.ID = id
		} else {
			return job{Done: true, Succeeded: true, Result: r.Body}
		}
	}
	return s.wait(t, app, j.ID, wait)
}

func (s *stack) wait(t *testing.T, app, id string, wait time.Duration) job {
	t.Helper()
	deadline := time.Now().Add(wait)
	var j job
	for time.Now().Before(deadline) {
		r := s.call(t, "GET", "/v1/kyc/applications/"+app+"/jobs/"+id, nil)
		_ = json.Unmarshal(r.Body, &j)
		if j.Done {
			return j
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("job %s not done after %s: %s %s", id, wait, j.Status, j.Error)
	return j
}

func mustOK(t *testing.T, what string, j job) map[string]any {
	t.Helper()
	if !j.Succeeded {
		t.Fatalf("%s: job %s %s: %s | result %s", what, j.ID, j.Status, j.Error, j.Result)
	}
	t.Logf("%s: ok %s", what, truncate(string(j.Result), 300))
	return j.result()
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func (s *stack) createApp(t *testing.T, cnic, accountType string) string {
	t.Helper()
	body := map[string]string{"cnic": cnic}
	if accountType != "" {
		body["account_type"] = accountType
	}
	r := s.call(t, "POST", "/v1/kyc/applications", body)
	if r.Code != 201 {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	m := r.json(t)
	id, _ := m["id"].(string)
	if id == "" {
		if a, ok := m["application"].(map[string]any); ok {
			id, _ = a["id"].(string)
		}
	}
	if id == "" {
		t.Fatalf("no application id: %s", r.Body)
	}
	return id
}

func (s *stack) app(t *testing.T, id string) map[string]any {
	t.Helper()
	r := s.call(t, "GET", "/v1/kyc/applications/"+id, nil)
	if r.Code != 200 {
		t.Fatalf("get application: %d %s", r.Code, r.Body)
	}
	return r.json(t)
}

func str(m map[string]any, k string) string { v, _ := m[k].(string); return v }

func fmtDur(d time.Duration) string { return fmt.Sprintf("%.1fs", d.Seconds()) }
