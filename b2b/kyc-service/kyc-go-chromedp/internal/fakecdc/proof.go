package fakecdc

import (
	"net/http"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// The autorepair proof (KYC overhaul 5.2, gate 3): a fake drawn from a repair's
// candidate map, served in the proof runner's own process on an httptest server.
// It never goes through cgp.CDCBaseURL: no worker and no applicant job reaches it,
// and the two locks of E20 stay as they are.

// NewForMap is a fake whose pages are drawn from snap instead of the shipped map.
func NewForMap(now func() time.Time, snap *cdcmap.Snapshot) *Server {
	s := New(now)
	if snap != nil {
		s.snap = snap
	}
	s.logf = func(string, ...any) {}
	// The proofs press over HTTP and wait for each answer: there is no browser
	// read to be early, so the round trip is not modelled (it only slows a gate).
	s.ProvinceDelay = 0
	return s
}

// ProofHandler serves GET /proof/<page>?step=<52.1>&account=<ASN|NOR>: the page as
// fake-cdc draws it for that sub-step and account type, with the same renderer the
// journeys use (every item of the candidate that has a shape there).
func (s *Server) ProofHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/proof/")
		if r.Method != http.MethodGet || id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.snap.Page(id); !ok {
			http.NotFound(w, r)
			return
		}
		ss := &session{ID: s.nextID(""), Created: s.now()}
		s.sessions[ss.ID] = ss
		step := r.URL.Query().Get("step")
		rd := s.newRender(ss, id, step, r.URL.Query())
		writeHTML(w, s.html(rd, page{ID: id, Step: step, Account: r.URL.Query().Get("account")}))
	})
}

// ProofSignIn makes, in this fake only, a made-up account of type account
// (ASN or NOR) that has finished page 50, signs a new session in and returns the
// session id. Gate 3 uses it to press the changed form page over HTTP
// (wwv_flow.accept) the way the worker's page script does (Gate 6b, 5.6). The
// CNIC is a fixed made-up number that exists only inside this process.
func (s *Server) ProofSignIn(account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account != NOR {
		account = ASN
	}
	cnic := "9000000000001"
	if account == NOR {
		cnic = "9000000000002"
	}
	s.seed(Seed{CNIC: cnic, Email: "proof@fake-cdc.local", Mobile: "03000000000", Password: "proof-only", Type: account, Verified: true})
	ss := &session{ID: s.nextID(""), Created: s.now(), CNIC: cnic}
	s.sessions[ss.ID] = ss
	return ss.ID
}

// ProofFormPath is the portal address of a form sub-step ("52.1") for session,
// and false for a step fake-cdc has no submission model for (only 52, 54 and 55
// take a form press here).
func ProofFormPath(step, session string) (string, bool) {
	if _, ok := formSteps[step]; !ok {
		return "", false
	}
	pg, n, _ := strings.Cut(step, ".")
	return pageURL(formSlug[pg], q("p"+pg+"_current_step", n, "session", session)), true
}

// ModelBehaviours are the parts of fake-cdc that are a MODEL (no CDC reading in the
// repo, fake-cdc.md M1-M5): a repair touching one is proven against a guess, so it
// is held for the owner, never released (cross-gate audit fix 7, owner 2026-11-27).
// A page listed with no items is a model as a whole.
var ModelBehaviours = map[string]struct {
	Why   string
	Items []string
}{
	"139": {Why: "page 139 (Start dialog) was never read live (M1, G16)"},
	"113": {Why: "page 113 after registration is a model (M2, #312, E17)"},
	"66":  {Why: "where Register lands was never read (M3, F10)"},
	"62":  {Why: "the TBR request view's words are a model (M4, A6)", Items: []string{"P62_STATUS", "P62_REJECT_REMARKS"}},
	"52":  {Why: "one province code for every city is a model (M5)", Items: []string{"P52_PERMANENT_PROVINCE", "P52_PERMANENT_PROVINCE_CODE", "P52_CURRENT_MAILING_PROVINCE", "P52_CURRENT_MAILING_PROVINCE_CODE"}},
}

// ModelFor says whether a change on page touching items rests on a MODEL behaviour.
func ModelFor(page string, items []string) (string, bool) {
	m, ok := ModelBehaviours[page]
	if !ok {
		return "", false
	}
	if len(m.Items) == 0 {
		return m.Why, true
	}
	for _, it := range items {
		for _, mi := range m.Items {
			if strings.EqualFold(it, mi) {
				return m.Why, true
			}
		}
	}
	return "", false
}
