package fakecdc

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

func b64dec(s string) ([]byte, error) {
	s = strings.SplitN(s, "/", 2)[0]
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

// Seed is an account CDC already holds (journey 4: an existing CDC account).
type Seed struct {
	CNIC, Email, Mobile, Password, Type string
	// Verified: page 50 done (step 1, email, mobile, IBAN verified), as an
	// account that finished identity before.
	Verified bool `json:"verified"`
	// FormDone: every form page saved and the CNIC documents on the hub.
	FormDone bool `json:"form_done"`
	// App: an application CDC already holds on home (Phase B1, #510): its broker's
	// code or name and its status ("Approval Pending at Intermediary", "Account
	// Opened", ...), so a journey can meet another broker's application.
	App *SeedApp `json:"app,omitempty"`
}

// SeedApp is a seeded home row.
type SeedApp struct {
	Broker string `json:"broker"`
	Status string `json:"status"`
}

// Tick is something CDC does by itself between two of pyPSX's visits.
type Tick struct {
	CNIC string `json:"cnic"`
	// Liveness: the applicant finished the CDC Access liveness check.
	Liveness bool `json:"liveness"`
	// Return: CDC asks to correct the submitted profile, with this note on CNIC Back
	// (Documents). Since 2026-12-09 the shape read live on 7009 and b4931fa1: the row
	// stays "Approval Pending at Intermediary" and the profile turns "Discrepant"
	// (Application.Discrepant); before, the row turned "TBR", never read live (A6).
	// The note's words are a MODEL.
	Return string `json:"return"`
	// ExpireCodes: every code CDC sent this CNIC is older than its window.
	ExpireCodes bool `json:"expire_codes"`
	// SetType: the person changed the account type on CDC's own page 113
	// (journey 6: what pyPSX reads afterwards).
	SetType string `json:"set_type"`
}

// State is what a journey may read back. Codes are the fake's own, never real.
type State struct {
	Account   *Account `json:"account,omitempty"`
	EmailCode string   `json:"email_code,omitempty"`
	SMSCode   string   `json:"sms_code,omitempty"`
	P50Email  string   `json:"p50_email_code,omitempty"`
	P50SMS    string   `json:"p50_sms_code,omitempty"`
	Missing   []string `json:"missing_docs,omitempty"`
	HubReady  bool     `json:"hub_ready"`
	Events    []Event  `json:"events,omitempty"`
}

func (s *Server) admin(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dec := json.NewDecoder(r.Body)
	switch r.URL.Path {
	case "/_admin/scenario":
		var sc Scenario
		if err := dec.Decode(&sc); err != nil || len(sc.CNIC) != 13 {
			http.Error(w, "scenario needs a 13-digit cnic", http.StatusBadRequest)
			return
		}
		a := s.account(sc.CNIC)
		a.Scenario = sc
		a.Liveness = a.Liveness || sc.LivenessDone
		writeJSON(w, map[string]bool{"ok": true})
	case "/_admin/seed":
		var sd Seed
		if err := dec.Decode(&sd); err != nil || len(sd.CNIC) != 13 {
			http.Error(w, "seed needs a 13-digit cnic", http.StatusBadRequest)
			return
		}
		s.seed(sd)
		writeJSON(w, map[string]bool{"ok": true})
	case "/_admin/tick":
		var t Tick
		if err := dec.Decode(&t); err != nil {
			http.Error(w, "bad tick", http.StatusBadRequest)
			return
		}
		a := s.accounts[t.CNIC]
		if a == nil {
			http.Error(w, "unknown cnic", http.StatusNotFound)
			return
		}
		if t.Liveness {
			a.Liveness = true
		}
		if t.SetType == ASN || t.SetType == NOR {
			if a.Type != t.SetType {
				a.TypeSwitch++
			}
			a.Type = t.SetType
		}
		if t.Return != "" {
			if a.App == nil {
				http.Error(w, "nothing submitted", http.StatusConflict)
				return
			}
			a.App.Discrepant, a.App.Note, a.App.Field, a.App.Section, a.App.NoteKept = true, t.Return, "CNIC Back", "Documents", false
		}
		if t.ExpireCodes {
			old := s.now().Add(-a.Scenario.codeTTL() - 1)
			for _, ss := range s.sessions {
				if su := ss.Signup; su != nil && su.CNIC == a.CNIC {
					su.Email6.SentAt, su.SMS6.SentAt = old, old
				}
			}
			a.P50Email.SentAt, a.P50SMS.SentAt = old, old
		}
		writeJSON(w, map[string]bool{"ok": true})
	case "/_admin/state":
		cnic := r.URL.Query().Get("cnic")
		st := State{}
		if a := s.accounts[cnic]; a != nil {
			st.Account = a
			st.P50Email, st.P50SMS = a.P50Email.Code, a.P50SMS.Code
			st.Missing = s.missingDocs(a)
			st.HubReady = s.hubForwardEnabled(a)
		}
		for _, ss := range s.sessions {
			if su := ss.Signup; su != nil && su.CNIC == cnic {
				st.EmailCode, st.SMSCode = su.Email6.Code, su.SMS6.Code
			}
		}
		for _, e := range s.events {
			if len(cnic) >= 4 && e.CNIC4 == last4(cnic) {
				st.Events = append(st.Events, e)
			}
		}
		writeJSON(w, st)
	case "/_admin/events":
		writeJSON(w, s.events)
	case "/_admin/mail":
		// The rehearsal's mail sink (Gate 6b, journey 9): kyc-api's RESEND_API_URL
		// points here inside the sealed network, so the hosted page's pyPSX email
		// code reaches the journey instead of Resend. POST is Resend's shape; GET
		// ?to= gives the last code sent to that address.
		if r.Method == http.MethodPost {
			var m struct {
				To   []string `json:"to"`
				Text string   `json:"text"`
			}
			if err := dec.Decode(&m); err != nil || len(m.To) == 0 {
				http.Error(w, "bad mail", http.StatusBadRequest)
				return
			}
			for _, to := range m.To {
				s.mail[strings.ToLower(to)] = append(s.mail[strings.ToLower(to)], m.Text)
			}
			s.logf("fake-cdc mail -> %d recipient(s)", len(m.To))
			writeJSON(w, map[string]string{"id": "fake-" + itoa(len(s.mail))})
			return
		}
		msgs := s.mail[strings.ToLower(r.URL.Query().Get("to"))]
		code := ""
		if len(msgs) > 0 {
			code = reMailCode.FindString(msgs[len(msgs)-1])
		}
		writeJSON(w, map[string]any{"count": len(msgs), "code": code})
	default:
		http.NotFound(w, r)
	}
}

var reMailCode = regexp.MustCompile(`\b\d{6}\b`) // was: `\d{6}`)

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// seed makes sd's account as /_admin/seed does (the caller holds s.mu).
func (s *Server) seed(sd Seed) *Account {
	a := s.account(sd.CNIC)
	a.Email, a.Mobile, a.Password, a.Registered = sd.Email, sd.Mobile, sd.Password, true
	if sd.Type != "" {
		s.tran++
		a.Type, a.ProfileID = sd.Type, "2026-"+itoa(43000+s.tran)
	}
	if sd.Verified {
		a.IssueDate, a.DateLocked, a.Step1Done, a.EmailVerified, a.MobileVerified = "01/01/2015", true, true, true, true
		a.Liveness = true
		a.IBAN, a.Bank, a.IBANPressed, a.RaastFlag = "PK36MEZN0000001123456702", "MEEZAN BANK LIMITED", true, "Y"
	}
	if sd.App != nil {
		s.tran++
		a.App = &Application{TranID: itoa(s.tran), Year: "2026", Broker: sd.App.Broker, Status: sd.App.Status, Submitted: s.now()}
	}
	if sd.FormDone {
		for _, k := range []string{"52.1", "52.2", "54.1", "54.3", "54.4", "55.1", "55.2"} {
			a.Done[k] = true
		}
		a.Items["P54_ZAKAT_STATUS"] = "5"
		for _, pg := range []string{"67", "69", "70"} {
			a.Docs[pg] = &Doc{Page: pg, Name: "seed.png", Type: "image/png", Size: 1024, At: s.now()}
		}
	}
	return a
}
