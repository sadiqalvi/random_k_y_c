package fakecdc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Server is the fake portal. One mutex: the worker is the only client and is
// slow (a browser), so contention is not a concern; determinism is.
type Server struct {
	mu       sync.Mutex
	snap     *cdcmap.Snapshot
	accounts map[string]*Account
	sessions map[string]*session
	renders  map[string]*render
	events   []Event
	seq      int64
	tran     int
	now      func() time.Time
	logf     func(string, ...any)
	mail     map[string][]string // the rehearsal's mail sink (/_admin/mail)
	// AcceptAnyCode: any digits pass as CDC's email and SMS codes once one was sent (codeOK).
	// Set before serving; for a laptop's local stack (cmd/fake-cdc -accept-any-code), never the
	// rehearsal, which tests wrong codes.
	AcceptAnyCode bool
	// AcceptAnyDate: any real date of issue passes CDC's step 1 when the CNIC has no scenario
	// date (cmd/fake-cdc -accept-any-date, owner 2026-12-06: only 01/01/2015 passed, and a
	// tester's own date looked like a broken button). Never the rehearsal, which tests wrong dates.
	AcceptAnyDate bool
	// ProvinceDelay is how long a city's province takes to come back (MODEL: CDC's
	// action makes a round trip to its server; its pages answered in 2-4 s in the
	// 2026-12-09 worker log, and a read 900 ms after the city came back empty).
	// A read that does not wait for the answer gets nothing, as on CDC.
	ProvinceDelay time.Duration
}

// New is a fake portal on the shipped map. now may be nil (time.Now).
func New(now func() time.Time) *Server {
	if now == nil {
		now = time.Now
	}
	return &Server{
		snap:     cdcmap.Baseline(),
		accounts: map[string]*Account{},
		sessions: map[string]*session{},
		renders:  map[string]*render{},
		mail:     map[string][]string{},
		seq:      16505550000000,
		tran:     127900,
		now:      now,
		logf:     log.Printf,

		ProvinceDelay: 1500 * time.Millisecond,
	}
}

// SetLogf replaces the request log (tests silence it).
func (s *Server) SetLogf(f func(string, ...any)) { s.logf = f }

const cookieName = "ORA_WWV_APP_101"

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/_admin/"):
		s.admin(w, r)
	case r.URL.Path == "/healthz":
		_, _ = io.WriteString(w, "ok")
	case r.URL.Path == "/cdc/wwv_flow.accept" && r.Method == http.MethodPost:
		s.accept(w, r)
	case r.URL.Path == "/cdc/wwv_flow.ajax" && r.Method == http.MethodPost:
		s.ajax(w, r)
	case strings.HasPrefix(r.URL.Path, portal) && r.Method == http.MethodGet:
		s.get(w, r)
	case r.URL.Path == "/" || r.URL.Path == "/cdc" || r.URL.Path == "/cdc/":
		http.Redirect(w, r, portal+"login", http.StatusFound)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) record(e Event) {
	e.At = s.now()
	s.events = append(s.events, e)
	if len(s.events) > 5000 {
		s.events = s.events[len(s.events)-5000:]
	}
	s.logf("fake-cdc %s %s step=%s request=%s cnic=..%s -> %s", e.Kind, e.Page, e.Step, e.Request, e.CNIC4, e.Outcome)
}

// sessionFor finds the APEX session: the session= parameter, else the cookie.
// An unknown or missing one is a new, signed-out session.
func (s *Server) sessionFor(w http.ResponseWriter, r *http.Request, id string) *session {
	if id == "" {
		if c, err := r.Cookie(cookieName); err == nil {
			id = c.Value
		}
	}
	if ss, ok := s.sessions[id]; ok && id != "" {
		return ss
	}
	ss := &session{ID: s.nextID(""), Created: s.now()}
	s.sessions[ss.ID] = ss
	return ss
}

func setCookie(w http.ResponseWriter, ss *session) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: ss.ID, Path: "/", HttpOnly: true})
}

func (s *Server) newRender(ss *session, pageID, step string, q url.Values) *render {
	r := &render{PSID: s.nextID("9"), Session: ss.ID, Page: pageID, Step: step, Query: map[string]string{}, Rendered: s.now()}
	for k, v := range q {
		if len(v) > 0 {
			r.Query[k] = v[0]
		}
	}
	h := sha256.Sum256([]byte(r.PSID + "|" + ss.ID))
	r.Protect = hex.EncodeToString(h[:12])
	s.renders[r.PSID] = r
	return r
}

func writeHTML(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, body)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// apexError is one entry of an accept's errors (cgp.ParseResponse).
type apexError struct {
	Message  string   `json:"message"`
	PageItem string   `json:"pageItem,omitempty"`
	Location []string `json:"location"`
}

func errorsJSON(msgs ...string) map[string]any {
	var es []apexError
	for _, m := range msgs {
		es = append(es, apexError{Message: m, Location: []string{"inline", "page"}})
	}
	return map[string]any{"errors": es}
}

func itemError(item, msg string) map[string]any {
	return map[string]any{"errors": []apexError{{Message: msg, PageItem: item, Location: []string{"inline", "page"}}}}
}

func redirect(u string) map[string]any { return map[string]any{"redirectURL": u} }

// get renders a portal page.
func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slug := strings.TrimPrefix(r.URL.Path, portal)
	q := r.URL.Query()
	ss := s.sessionFor(w, r, q.Get("session"))
	setCookie(w, ss)
	h, ok := getHandlers[slug]
	if !ok {
		s.record(Event{Kind: "get", Page: slug, Outcome: "404"})
		http.NotFound(w, r)
		return
	}
	if h.auth && ss.CNIC == "" {
		// CDC sends a signed-out visitor to its sign-in page.
		s.record(Event{Kind: "get", Page: slug, Outcome: "login"})
		http.Redirect(w, r, portal+"login?session="+ss.ID, http.StatusFound)
		return
	}
	var acct *Account
	if ss.CNIC != "" {
		acct = s.accounts[ss.CNIC]
	}
	body, outcome := h.fn(s, ss, acct, q)
	s.record(Event{Kind: "get", Page: h.page, Step: q.Get("p" + h.page + "_current_step"), CNIC4: last4(ss.CNIC), Outcome: outcome})
	writeHTML(w, body)
}

type getHandler struct {
	page string
	auth bool
	fn   func(*Server, *session, *Account, url.Values) (string, string)
}

// submission is one wwv_flow.accept as the page script built it.
type submission struct {
	Page, Request, PSID, Instance string
	Items                         map[string]string
	r                             *render
	ss                            *session
	acct                          *Account
	form                          url.Values
	file                          *Doc
	fileBytes                     []byte
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := submission{Items: map[string]string{}}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeJSON(w, errorsJSON("Upload failed"))
			return
		}
		sub.form = r.MultipartForm.Value
		if fh := r.MultipartForm.File["p_files"]; len(fh) > 0 {
			f, err := fh[0].Open()
			if err == nil {
				b, _ := io.ReadAll(f)
				_ = f.Close()
				h := sha256.Sum256(b)
				sub.fileBytes = b
				sub.file = &Doc{Name: fh[0].Filename, Type: fh[0].Header.Get("Content-Type"), Size: len(b), SHA256: hex.EncodeToString(h[:]), At: s.now()}
			}
		}
	} else {
		_ = r.ParseForm()
		sub.form = r.PostForm
	}
	sub.Page = sub.form.Get("p_flow_step_id")
	sub.Request = sub.form.Get("p_request")
	sub.PSID = sub.form.Get("p_page_submission_id")
	sub.Instance = sub.form.Get("p_instance")
	if raw := sub.form.Get("p_json"); raw != "" {
		var pj struct {
			PageItems struct {
				ItemsToSubmit []struct {
					N string `json:"n"`
					V string `json:"v"`
				} `json:"itemsToSubmit"`
				Protected string `json:"protected"`
			} `json:"pageItems"`
		}
		if json.Unmarshal([]byte(raw), &pj) == nil {
			for _, it := range pj.PageItems.ItemsToSubmit {
				sub.Items[it.N] = it.V
			}
			if rr := s.renders[sub.PSID]; rr != nil && pj.PageItems.Protected != rr.Protect {
				s.record(Event{Kind: "accept", Page: sub.Page, Request: sub.Request, Outcome: "protected_violation"})
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, "Session state protection violation: This may be caused by manual alteration of protected page item P"+sub.Page+"_UIN.")
				return
			}
		}
	}
	rr := s.renders[sub.PSID]
	if rr == nil || rr.Session != sub.Instance || rr.Page != sub.Page {
		// APEX: a submit without a render of this page in this session.
		s.record(Event{Kind: "accept", Page: sub.Page, Request: sub.Request, Outcome: "no_render"})
		writeJSON(w, errorsJSON("Your session has expired. Please sign in again."))
		return
	}
	upload := r.URL.Query().Get("p_upload") == "1"
	if rr.Used && !upload {
		// p_page_submission_id is single-use.
		s.record(Event{Kind: "accept", Page: sub.Page, Request: sub.Request, Outcome: "resubmitted"})
		writeJSON(w, errorsJSON("This page was already submitted and can not be re-submitted."))
		return
	}
	sub.r = rr
	sub.ss = s.sessions[sub.Instance]
	if sub.ss == nil {
		writeJSON(w, errorsJSON("Your session has expired. Please sign in again."))
		return
	}
	if sub.ss.CNIC != "" {
		sub.acct = s.accounts[sub.ss.CNIC]
	}
	h, ok := acceptHandlers[sub.Page]
	if !ok {
		s.record(Event{Kind: "accept", Page: sub.Page, Request: sub.Request, CNIC4: last4(sub.ss.CNIC), Outcome: "no_handler"})
		writeJSON(w, errorsJSON("Invalid Request"))
		return
	}
	if h.auth && sub.acct == nil {
		writeJSON(w, errorsJSON("Your session has expired. Please sign in again."))
		return
	}
	resp, outcome := h.fn(s, &sub)
	// APEX spends the submission id when CDC takes the submit: a refused one (a
	// wrong code) can be pressed again on the same render (P6, P12: the window is
	// kept for the retyped code).
	if _, refused := resp["errors"]; !refused && !upload {
		rr.Used = true
	}
	cnic := sub.ss.CNIC
	if cnic == "" && sub.ss.Signup != nil {
		cnic = sub.ss.Signup.CNIC
	}
	kind := "accept"
	if upload {
		kind = "upload"
	}
	s.record(Event{Kind: kind, Page: sub.Page, Step: rr.Step, Request: sub.Request, CNIC4: last4(cnic), Outcome: outcome})
	writeJSON(w, resp)
}

type acceptHandler struct {
	auth bool
	fn   func(*Server, *submission) (map[string]any, string)
}

// ajax answers apex.server.process: the IBAN's bank, a city's province.
func (s *Server) ajax(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	proc := strings.TrimPrefix(r.PostForm.Get("p_request"), "APPLICATION_PROCESS=")
	if proc == "GET_PROVINCE" && s.ProvinceDelay > 0 {
		time.Sleep(s.ProvinceDelay) // before the lock: the rest of the portal keeps answering
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	args := map[string]string{}
	names, values := r.PostForm["p_arg_names"], r.PostForm["p_arg_values"]
	for i, n := range names {
		if i < len(values) {
			args[n] = values[i]
		}
	}
	var items []map[string]string
	switch proc {
	case "GET_BANK_NAME":
		iban := strings.ToUpper(strings.ReplaceAll(args["P50_IBAN"], " ", ""))
		items = append(items, map[string]string{"id": "P50_BANK_NAME", "value": bankFor(iban)})
	case "GET_PROVINCE":
		if ss := s.sessions[r.PostForm.Get("p_instance")]; ss != nil && s.accounts[ss.CNIC] != nil && s.accounts[ss.CNIC].Scenario.NoProvinceAnswer {
			break // journey 16: no province comes back (Scenario.NoProvinceAnswer)
		}
		// CDC writes the code into the hidden *_PROVINCE_CODE item, which is what its
		// submit carries (the select beside it is display-only and goes empty; live
		// 2026-09-04, b2c onboarding_worker transport.derive_values). The fake fills
		// both, the select for what the page shows.
		for k, v := range args {
			p := provinceFor(v)
			items = append(items,
				map[string]string{"id": strings.Replace(k, "_CITY", "_PROVINCE", 1), "value": p},
				map[string]string{"id": strings.Replace(k, "_CITY", "_PROVINCE_CODE", 1), "value": p})
		}
	}
	if proc == "AFFIDAVIT_RELIGION" { // the affidavit link's click, and nothing else, keeps the religion (#519)
		if ss := s.sessions[r.PostForm.Get("p_instance")]; ss != nil {
			ss.Religion = args["P54_ZAKAT_RELIGION"]
		}
	}
	out := map[string]any{"item": items}
	if proc == "ACCOUNT_TYPE_DIALOG" { // the Change Account Type button's script (#312, pages_identity.go)
		if ss := s.sessions[r.PostForm.Get("p_instance")]; ss != nil && ss.CNIC != "" {
			out["url"] = s.accountTypeDialogURL(ss, r.PostForm.Get("x01"))
		}
	}
	// The signed-in session's last four, as the page events carry, so a journey's
	// /_admin/state?cnic= lists the account's background requests too.
	cnic4 := ""
	if ss := s.sessions[r.PostForm.Get("p_instance")]; ss != nil && ss.CNIC != "" {
		cnic4 = last4(ss.CNIC)
	}
	s.record(Event{Kind: "ajax", Page: r.PostForm.Get("p_flow_step_id"), Request: proc, CNIC4: cnic4, Outcome: "ok"})
	writeJSON(w, out)
}

// bankFor is CDC's lookup from the IBAN's bank code (characters 5-8,
// CDC_PROTECTED I5). Unknown codes give nothing ("Bank name must be filled", I15).
func bankFor(iban string) string {
	if len(iban) < 8 {
		return ""
	}
	return map[string]string{
		"MEZN": "MEEZAN BANK LIMITED", "ABPA": "ALLIED BANK LIMITED", "SCBL": "STANDARD CHARTERED BANK (PAKISTAN) LIMITED",
		"HABB": "HABIB BANK LIMITED", "UNIL": "UNITED BANK LIMITED", "MUCB": "MCB BANK LIMITED", "BAHL": "BANK AL HABIB LIMITED",
	}[iban[4:8]]
}

func provinceFor(city string) string {
	if city == "" {
		return ""
	}
	return "1" // the fake has one province code for every city (MODEL)
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func (s *Server) account(cnic string) *Account {
	a := s.accounts[cnic]
	if a == nil {
		a = &Account{CNIC: cnic, Items: map[string]string{}, Done: map[string]bool{}, Docs: map[string]*Doc{}}
		s.accounts[cnic] = a
	}
	return a
}

func codeFor(base string, sends int, def string) string {
	if base == "" {
		base = def
	}
	if sends <= 1 {
		return base
	}
	n := len(base) - 1
	d := (int(base[n]-'0') + sends - 1) % 10
	return fmt.Sprintf("%s%d", base[:n], d)
}
