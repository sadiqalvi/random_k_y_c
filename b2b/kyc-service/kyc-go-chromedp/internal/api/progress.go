package api

// Where an applicant is in the hosted KYC flow (owner, 2026-10-25): the admin
// console sees the whole process (which screen, which section, which document,
// CDC's open questions, every hosted action); the partner dashboard sees major
// milestones only.
//
// The hosted page (/kyc/hosted/{action}) did not record its own steps: page-level
// progress (current_page, jobs) shows CDC work, not "the user is on the
// profession section". trailHosted records each hosted POST as one event in
// kyc_managed_state under "trail:<tenant>:<application>" (its own row, so it
// never holds the custody row lock). An event keeps only the action, an
// allow-listed label (section, group, document kind, path, page) and the HTTP
// status: never an answer, code, password, email or phone.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// TrailEvent is one hosted-page action.
type TrailEvent struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	Label  string    `json:"label"`
	Detail string    `json:"detail,omitempty"`
	Status int       `json:"status"`
	OK     bool      `json:"ok"`
	Count  int       `json:"count,omitempty"` // the same action repeated within a minute
}

const trailMax = 300

// Reads the page repeats on every render; they say nothing about progress.
var trailSkip = map[string]bool{"state": true, "journey": true, "forms": true, "schema": true, "prefill": true, "documents": true, "mobile_declaration": true, "income_declaration": true}

var trailLabels = map[string]string{
	"exchange":        "Opened the pyPSX KYC page",
	"email":           "Asked for the pyPSX email code",
	"verify":          "Entered the pyPSX email code",
	"reuse":           "Used the saved CDC sign-in",
	"answers":         "Answered CDC's extra questions",
	"save_form":       "Saved a profile section",
	"verify_identity": "CDC identity check (email/SMS codes, bank)",
	"document":        "Uploaded a document",
	"delete_document": "Removed a document",
	"consent":         "Read the agreement / declaration",
	"prepare":         "Saved the profile to CDC",
	"submit":          "Submitted the profile to CDC",
	"correct":         "Sent corrections to CDC",
	"broker":          "Connected the broker",
	"forget":          "Removed the saved sign-in",
	"register":        "CDC registration",
	"signin":          "Signed in to CDC",
	"password":        "CDC password",
	"reset":           "CDC password reset",
	"codes":           "Entered CDC's codes",
	"issue_date":      "Entered the CNIC issue date",
	"biometric":       "Biometric check",
}

// Only these request fields are copied into an event, and only when they are a
// short plain word: they name a place in the flow, not an answer.
var trailFields = regexp.MustCompile(`"(section|group|kind|path|page|step|operation)"\s*:\s*"([A-Za-z0-9_:.\-]{1,40})"`)

type trailKey struct{ tenant, app string }

type trailCache struct {
	mu sync.Mutex
	m  map[string]trailCacheEntry
}
type trailCacheEntry struct {
	k   trailKey
	exp time.Time
}

var hostedApps = trailCache{m: map[string]trailCacheEntry{}}

func (c *trailCache) get(tok string) (trailKey, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[tok]
	if !ok || time.Now().After(e.exp) {
		delete(c.m, tok)
		return trailKey{}, false
	}
	return e.k, true
}
func (c *trailCache) put(tok string, k trailKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 5000 {
		c.m = map[string]trailCacheEntry{}
	}
	c.m[tok] = trailCacheEntry{k, time.Now().Add(30 * time.Minute)}
}

// trailHosted wraps the hosted handler and records its POST actions.
func (s *Server) trailHosted(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		action := chi.URLParam(r, "action")
		repo, ok := s.st.(store.ManagedRepository)
		if r.Method != http.MethodPost || s.managed == nil || !ok || trailSkip[action] {
			next(w, r)
			return
		}
		// Peek at most 64 KB for the allow-listed fields; the handler reads the
		// whole body as before (documents can be large).
		var head []byte
		if r.Body != nil {
			head, _ = io.ReadAll(io.LimitReader(r.Body, 64<<10))
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), r.Body))
		}
		sw := &bodyWriter{ResponseWriter: w} // keeps a refusal's body for the error log
		started := time.Now()
		next(sw, r)
		// Slow page actions, by name and time only (2026-10-30: "a few seconds to
		// move to the next page"), so the slow step can be found in the log.
		if took := time.Since(started); took > 700*time.Millisecond {
			log.Printf("hosted %s took %dms (status %d)", action, took.Milliseconds(), sw.status)
		}

		tok, _ := s.hostedSession(r)
		if action == "exchange" { // the cookie is new: read it from the response
			for _, h := range sw.Header().Values("Set-Cookie") {
				if v, found := strings.CutPrefix(h, "kyc_user="); found {
					tok, _, _ = strings.Cut(v, ";")
				}
			}
		}
		if tok == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
		defer cancel()
		k, found := hostedApps.get(tok)
		if !found {
			v, e := s.managed.Get(ctx, tok)
			if e != nil || v.AppID == "" {
				return
			}
			k = trailKey{v.Tenant, v.AppID}
			hostedApps.put(tok, k)
		}
		var details []string
		place := map[string]string{}
		for _, m := range trailFields.FindAllSubmatch(head, -1) {
			details = append(details, string(m[1])+"="+string(m[2]))
			place[string(m[1])] = string(m[2])
		}
		// The partners' error log (error_log.go, owner 2026-11-21).
		s.recordRefusal(ctx, refusalEntries(k.tenant, k.app, channelHosted, action, place["section"], place["group"], sw.status, sw.body))
		label := trailLabels[action]
		if label == "" {
			label = strings.ReplaceAll(action, "_", " ")
		}
		status := sw.status
		if status == 0 {
			status = 200
		}
		ev := TrailEvent{At: time.Now().UTC(), Action: action, Label: label, Detail: strings.Join(details, " "), Status: status, OK: status < 400}
		_ = appendTrail(ctx, repo, k, ev)
	}
}

func trailStoreKey(k trailKey) string { return "trail:" + k.tenant + ":" + k.app }

func appendTrail(ctx context.Context, repo store.ManagedRepository, k trailKey, ev TrailEvent) error {
	return repo.ManagedUpdate(ctx, trailStoreKey(k), func(raw *json.RawMessage) error {
		var list []TrailEvent
		_ = json.Unmarshal(*raw, &list)
		if n := len(list); n > 0 {
			last := &list[n-1]
			if last.Action == ev.Action && last.Detail == ev.Detail && last.OK == ev.OK && ev.At.Sub(last.At) < time.Minute {
				last.At, last.Status = ev.At, ev.Status
				if last.Count == 0 {
					last.Count = 1
				}
				last.Count++
				b, e := json.Marshal(list)
				*raw = b
				return e
			}
		}
		list = append(list, ev)
		if len(list) > trailMax {
			list = list[len(list)-trailMax:]
		}
		b, e := json.Marshal(list)
		*raw = b
		return e
	})
}

func (s *Server) readTrail(ctx context.Context, tenant, app string) []TrailEvent {
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		return nil
	}
	var list []TrailEvent
	_ = repo.ManagedUpdate(ctx, trailStoreKey(trailKey{tenant, app}), func(raw *json.RawMessage) error {
		_ = json.Unmarshal(*raw, &list)
		return nil
	})
	return list
}

// Milestone is one major point of the process; the partner sees only these.
type Milestone struct {
	Key   string     `json:"key"`
	Label string     `json:"label"`
	Done  bool       `json:"done"`
	At    *time.Time `json:"at,omitempty"`
}

var sectionNames = map[string]string{
	"personal": "Personal details", "address": "Address", "profession": "Profession and income",
	"nominee": "Nominee", "zakat": "Zakat", "fatca": "FATCA / tax", "sdd": "Due diligence (AML)",
}

func firstOK(trail []TrailEvent, actions ...string) *time.Time {
	for _, ev := range trail {
		if !ev.OK {
			continue
		}
		for _, a := range actions {
			if ev.Action == a {
				t := ev.At
				return &t
			}
		}
	}
	return nil
}

func jobDone(jobs []store.Job, steps ...string) *time.Time {
	for _, j := range jobs {
		if j.Status != store.JobCompleted {
			continue
		}
		for _, s := range steps {
			if j.Step == s {
				t := j.UpdatedAt
				return &t
			}
		}
	}
	return nil
}

func pageAtLeast(p string, prefixes ...string) bool {
	for _, x := range prefixes {
		if p == x || strings.HasPrefix(p, x) {
			return true
		}
	}
	return false
}

func milestones(a store.Application, trail []TrailEvent, jobs []store.Job, sections []string, docs []store.DraftDocument, emailVerified bool) []Milestone {
	submitted := a.Status == "SUBMITTED" || a.Status == "COMPLETED" || a.Status == "REJECTED" ||
		pageAtLeast(a.CurrentPage, "declaration:complete", "62", "status:", "submitted")
	created := a.CreatedAt
	ms := []Milestone{{Key: "started", Label: "Application started", Done: true, At: &created}}
	opened := firstOK(trail, "exchange")
	ms = append(ms, Milestone{Key: "opened", Label: "Opened the pyPSX KYC page", Done: opened != nil || emailVerified || submitted, At: opened})
	ver := firstOK(trail, "verify", "reuse")
	ms = append(ms, Milestone{Key: "email_verified", Label: "Email verified with pyPSX", Done: ver != nil || emailVerified || submitted, At: ver})
	cdc := a.CredentialLinkedAt
	ms = append(ms, Milestone{Key: "cdc_account", Label: "CDC account ready (signed in or registered)", Done: a.CDCAccountExists() || a.IdentityDone() || submitted, At: cdc})
	idt := jobDone(jobs, "identity")
	ms = append(ms, Milestone{Key: "identity", Label: "Identity verified at CDC (email, mobile, bank)", Done: a.IdentityDone() || submitted, At: idt})
	prof := firstOK(trail, "prepare")
	ms = append(ms, Milestone{Key: "profile", Label: "Profile filled in", Done: prof != nil || submitted || len(sections) >= 4, At: prof})
	var docAt *time.Time
	for _, d := range docs {
		t := d.UpdatedAt
		if docAt == nil || t.After(*docAt) {
			docAt = &t
		}
	}
	ms = append(ms, Milestone{Key: "documents", Label: "Documents uploaded", Done: len(docs) > 0 || submitted, At: docAt})
	sub := jobDone(jobs, "declaration", "submission")
	ms = append(ms, Milestone{Key: "submitted", Label: "Submitted to CDC", Done: submitted, At: sub})
	brk := jobDone(jobs, "broker_tag")
	ms = append(ms, Milestone{Key: "broker", Label: "Broker connected (" + firstNonEmptyStr(a.BrokerName, a.BrokerCode) + ")", Done: brk != nil || a.CurrentPage == "62" || a.Status == "COMPLETED", At: brk})
	decided := a.CDCCheckedAt
	label := "CDC decision"
	switch a.Status {
	case "COMPLETED":
		label = "Approved by CDC"
	case "REJECTED":
		label = "Rejected by CDC"
	}
	ms = append(ms, Milestone{Key: "decision", Label: label, Done: a.Status == "COMPLETED" || a.Status == "REJECTED", At: decided})
	return ms
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// nowDoing says, in words, where the applicant is: the last hosted action, or
// CDC's own progress when that is newer.
func nowDoing(a store.Application, trail []TrailEvent, next string) string {
	nextText := map[string]string{
		"register": "has to register a CDC account", "sign_in": "has to sign in to CDC",
		"login_requirements": "CDC asks for more sign-in details", "reset": "is resetting the CDC password",
		"registration_codes": "has to enter CDC's registration codes", "issue_date": "has to enter the CNIC issue date",
		"biometric": "has to finish the biometric in the CDC Access app", "form": "is filling in the profile",
		"submitted": "has submitted; waiting for CDC",
	}[next]
	if len(trail) == 0 {
		if nextText == "" {
			return "Has not opened the pyPSX KYC page yet"
		}
		return "Has not opened the pyPSX KYC page yet; then " + nextText
	}
	last := trail[len(trail)-1]
	s := "Last: " + strings.ToLower(last.Label[:1]) + last.Label[1:]
	if last.Detail != "" {
		s += " (" + last.Detail + ")"
	}
	if !last.OK {
		s += ", refused"
	}
	if nextText != "" {
		s += ". Next: " + nextText
	}
	return s
}

// adminProgress is the full picture for the admin console.
func (s *Server) adminProgress(ctx context.Context, a store.Application, jobs []store.Job) map[string]any {
	trail := s.readTrail(ctx, a.Tenant, a.ID)
	draft, _ := s.st.GetDraft(ctx, a.Tenant, a.ID)
	docs, _ := s.st.ListDraftDocuments(ctx, a.Tenant, a.ID, false)
	sections := []map[string]string{}
	names := []string{}
	for k := range draft.Sections {
		if strings.HasPrefix(k, "observed:") || strings.HasPrefix(k, "consent:") || k == "sahulat_conversion" {
			continue
		}
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		sections = append(sections, map[string]string{"key": k, "label": firstNonEmptyStr(sectionNames[k], k)})
	}
	consents := []string{}
	for k := range draft.Sections {
		if strings.HasPrefix(k, "consent:") {
			consents = append(consents, strings.TrimPrefix(k, "consent:"))
		}
	}
	sort.Strings(consents)
	verified, path := false, ""
	if s.managed != nil {
		if v, ok := s.managed.Enrolled(ctx, a.Tenant, a.ID); ok {
			verified, path = v.Verified, v.Path
		}
	}
	j, _ := s.journeyFor(ctx, a.Tenant, a)
	next, _ := j["next"].(string)
	open := []map[string]any{}
	if b, e := json.Marshal(j["requirements"]); e == nil {
		var snaps []struct {
			Source string `json:"source"`
			Items  []struct {
				ID          string `json:"id"`
				Label       string `json:"label"`
				Kind        string `json:"kind"`
				Required    bool   `json:"required"`
				NeedsInput  bool   `json:"needs_input"`
				Review      bool   `json:"review_required"`
				AnswerSaved bool   `json:"answer_saved"`
			} `json:"items"`
		}
		_ = json.Unmarshal(b, &snaps)
		for _, sn := range snaps {
			for _, it := range sn.Items {
				if (it.NeedsInput && !it.AnswerSaved) || it.Review {
					open = append(open, map[string]any{"source": sn.Source, "id": it.ID, "label": firstNonEmptyStr(it.Label, it.ID), "kind": it.Kind, "required": it.Required, "review": it.Review})
				}
			}
		}
	}
	docList := make([]map[string]any, 0, len(docs))
	for _, d := range docs {
		docList = append(docList, map[string]any{"kind": d.Kind, "filename": d.Filename, "size": d.Size, "updated_at": d.UpdatedAt})
	}
	pathText := map[string]string{"new": "A: new to CDC", "existing": "B: has a CDC account", "returning": "C: used pyPSX KYC before"}[path]
	return map[string]any{
		"now":              nowDoing(a, trail, next),
		"next":             next,
		"action":           j["action"],
		"path":             pathText,
		"email_verified":   verified,
		"current_page":     a.CurrentPage,
		"sections_saved":   sections,
		"consents_read":    consents,
		"documents":        docList,
		"open_questions":   open,
		"milestones":       milestones(a, trail, jobs, names, docs, verified),
		"trail":            trail,
		"draft_updated_at": draft.UpdatedAt,
	}
}

// partnerProgress is the partner's view: milestones and one line of status.
func (s *Server) partnerProgress(ctx context.Context, a store.Application, jobs []store.Job) map[string]any {
	trail := s.readTrail(ctx, a.Tenant, a.ID)
	draft, _ := s.st.GetDraft(ctx, a.Tenant, a.ID)
	docs, _ := s.st.ListDraftDocuments(ctx, a.Tenant, a.ID, false)
	names := []string{}
	for k := range draft.Sections {
		if !strings.HasPrefix(k, "observed:") && !strings.HasPrefix(k, "consent:") && k != "sahulat_conversion" {
			names = append(names, k)
		}
	}
	verified := false
	if s.managed != nil {
		if v, ok := s.managed.Enrolled(ctx, a.Tenant, a.ID); ok {
			verified = v.Verified
		}
	}
	ms := milestones(a, trail, jobs, names, docs, verified)
	current := ""
	for _, m := range ms {
		if !m.Done {
			current = m.Label
			break
		}
	}
	return map[string]any{"milestones": ms, "waiting_on": current}
}
