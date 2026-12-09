package main

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// SelfTest is the result of driving one live login against CGP with a test ID —
// the answer to "am I being logged in, can I read my verification state, and how
// fast". Timings are milliseconds; every stage is reported even when a later one
// fails, so a slow-but-working login is distinguishable from a broken one.
type SelfTest struct {
	CNIC          string       `json:"cnic"`
	LoginOK       bool         `json:"login_ok"`
	Stages        []StageTime  `json:"stages"`
	TotalMS       int64        `json:"total_ms"`
	HubSections   []HubSection `json:"hub_sections,omitempty"`
	Verification  *VerifState  `json:"verification,omitempty"`
	Status        *StatusView  `json:"status,omitempty"`
	Instance      string       `json:"instance,omitempty"` // flow session instance read from the hub
	Error         string       `json:"error,omitempty"`
	ErrorKind     string       `json:"error_kind,omitempty"` // bad_credentials | challenge | unavailable | transient
}

// StatusView is the submitted-application status: CDC compliance objections, if any.
type StatusView struct {
	DiscrepancyFlag bool              `json:"discrepancy_flag"`
	HasDiscrepancy  bool              `json:"has_discrepancy"`
	Discrepancies   []DiscrepancyView `json:"discrepancies,omitempty"`
}

// DiscrepancyView is one CDC objection row.
type DiscrepancyView struct {
	Field   string `json:"field,omitempty"`
	Section string `json:"section,omitempty"`
	Note    string `json:"note,omitempty"`
}

// StageTime is one measured phase.
type StageTime struct {
	Name string `json:"name"`
	MS   int64  `json:"ms"`
	OK   bool   `json:"ok"`
	Note string `json:"note,omitempty"`
}

// HubSection is one post-login hub tile (what the applicant can act on).
type HubSection struct {
	Label    string `json:"label"`
	Route    string `json:"route"`
	Disabled bool   `json:"disabled"`
}

// VerifState is the page-50 verification snapshot, rendered for the UI. The
// *Value fields are the actual data CGP holds for each channel — what the user
// verified, so they can see/confirm it (and, for real users, what we store as the
// reference to detect later drift on the portal).
type VerifState struct {
	Biometric   string `json:"biometric"`
	Email       string `json:"email"`
	Mobile      string `json:"mobile"`
	IBAN        string `json:"iban"`
	EmailValue  string `json:"email_value,omitempty"`
	MobileValue string `json:"mobile_value,omitempty"`
	IBANValue   string `json:"iban_value,omitempty"`
	Complete    bool   `json:"complete"`
}

// runSelfTest logs in once, reads the hub, and reads the page-50 verification
// state — timing each — over ONE fresh browser session bound to the CNIC's egress.
func runSelfTest(ctx context.Context, pool *browser.Pool, endpoints cgp.Endpoints, id TestID, sessionTimeout, hubTimeout time.Duration) (res SelfTest) {
	res = SelfTest{CNIC: id.CNIC}
	start := time.Now()
	// Named return so the deferred total is actually reflected in the response.
	defer func() { res.TotalMS = time.Since(start).Milliseconds() }()

	sess, err := pool.Acquire(ctx, id.CNIC, sessionTimeout)
	if err != nil {
		res.Error = err.Error()
		res.ErrorKind = "transient"
		res.Stages = append(res.Stages, StageTime{Name: "acquire_browser", OK: false, Note: err.Error()})
		return res
	}
	defer sess.Release()
	res.Stages = append(res.Stages, StageTime{Name: "acquire_browser", MS: time.Since(start).Milliseconds(), OK: true})

	// Stage 1 — login (the Cloudflare/reCAPTCHA-dominated cost). Retry once on a
	// transient navigation/DNS error (e.g. ERR_NAME_NOT_RESOLVED), which is a blip,
	// not a login failure.
	t := time.Now()
	login, err := cgp.Login(sess.Ctx, endpoints, id.CNIC, id.Password)
	if err != nil && isTransientNav(err) {
		res.Stages = append(res.Stages, StageTime{Name: "login_retry", OK: true, Note: "retrying after transient: " + err.Error()})
		login, err = cgp.Login(sess.Ctx, endpoints, id.CNIC, id.Password)
	}
	loginMS := time.Since(t).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		res.ErrorKind = classifyLiveErr(err)
		res.Stages = append(res.Stages, StageTime{Name: "login", MS: loginMS, OK: false, Note: err.Error()})
		return res
	}
	if !login.OK {
		res.LoginOK = false
		res.ErrorKind = "bad_credentials"
		res.Error = "login did not reach home (bad credentials, or a challenge/redirect bounced us)"
		res.Stages = append(res.Stages, StageTime{Name: "login", MS: loginMS, OK: false, Note: "no /home"})
		return res
	}
	res.LoginOK = true
	res.Stages = append(res.Stages, StageTime{Name: "login", MS: loginMS, OK: true})

	// Stage 2 — read the post-login home once: hub sections AND the application
	// status / CDC "Profile Discrepancies" (where a submitted app's objections show).
	t = time.Now()
	var sections []cgp.HubSection
	home, err := cgp.ReadHomeHTML(sess.Ctx, hubTimeout)
	hubMS := time.Since(t).Milliseconds()
	if err != nil {
		res.Stages = append(res.Stages, StageTime{Name: "read_home", MS: hubMS, OK: false, Note: err.Error()})
	} else {
		sections = cgp.ParseHubSections(home)
		for _, s := range sections {
			res.HubSections = append(res.HubSections, HubSection{Label: s.Label, Route: s.Route, Disabled: s.Disabled})
		}
		status := cgp.ParseHomeStatus(home)
		res.Status = &StatusView{
			DiscrepancyFlag: status.DiscrepancyFlag,
			HasDiscrepancy:  status.HasDiscrepancy(),
		}
		for _, d := range status.Discrepancies {
			res.Status.Discrepancies = append(res.Status.Discrepancies, DiscrepancyView{
				Field: d.FieldName, Section: d.Section, Note: d.Note,
			})
		}
		res.Stages = append(res.Stages, StageTime{Name: "read_home", MS: hubMS, OK: true})
	}

	// Stage 3 — read the page-50 verification state (the "can I verify my info"
	// read). CGP only renders the verification widgets with a valid flow `session`
	// instance, which the hub's "Identity Verification" link carries — so read the
	// instance from that href rather than hitting page 50 with an empty session
	// (which renders no widgets and reads back all-unknown).
	idCtx := cgp.IdentityContext{CNIC: id.CNIC}
	if inst := instanceFromSections(sections); inst != "" {
		idCtx.Instance = inst
		res.Instance = inst
	}
	t = time.Now()
	flow := cgp.IdentityFlow{S: &liveSession{ctx: sess.Ctx, base: endpoints.BaseURL}}
	vs := flow.ReadStateAcrossSubSteps(sess.Ctx, idCtx)
	verMS := time.Since(t).Milliseconds()
	res.Verification = &VerifState{
		Biometric: verdict(vs.Biometric), Email: verdict(vs.Email),
		Mobile: verdict(vs.Mobile), IBAN: verdict(vs.IBAN), Complete: vs.Complete(),
		EmailValue: vs.EmailValue, MobileValue: vs.MobileValue, IBANValue: vs.IBANValue,
	}
	res.Stages = append(res.Stages, StageTime{Name: "read_verification", MS: verMS, OK: true})
	return res
}

func verdict(b *bool) string {
	switch {
	case b == nil:
		return "unknown"
	case *b:
		return "verified"
	default:
		return "not verified"
	}
}

// instanceFromSections pulls the flow `session` instance from the hub's Identity
// Verification link (…?p50_uin=<cnic>&p50_current_step=1&session=<instance>).
func instanceFromSections(sections []cgp.HubSection) string {
	for _, s := range sections {
		if s.Route != "profile-validation" || s.Href == "" {
			continue
		}
		if u, err := url.Parse(s.Href); err == nil {
			if v := u.Query().Get("session"); v != "" {
				return v
			}
		}
	}
	return ""
}

func isTransientNav(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "ERR_NAME_NOT_RESOLVED") ||
		strings.Contains(s, "ERR_CONNECTION") ||
		strings.Contains(s, "ERR_TIMED_OUT") ||
		strings.Contains(s, "ERR_NETWORK_CHANGED")
}

func classifyLiveErr(err error) string {
	switch {
	case asErr[*cgp.ChallengeError](err):
		return "challenge"
	case asErr[*cgp.UnavailableError](err):
		return "unavailable"
	case asErr[*cgp.SessionExpiredError](err):
		return "session_expired"
	default:
		return "transient"
	}
}
