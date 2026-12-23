package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap/contracts"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/heartbeat"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Label and Stage are optional: the owner names how far a test account has
// gone (store.Stage*), so the repair proof runner picks one that still shows
// the changed page. Neither is ever a credential.
type walkIdentity struct {
	CNIC     string `json:"cnic"`
	Password string `json:"password"`
	Label    string `json:"label,omitempty"`
	Stage    string `json:"stage,omitempty"`
	// The owner's IBAN pair for the response checks (admin only, sealed; never
	// read from the file).
	OwnIBAN   string `json:"-"`
	OtherIBAN string `json:"-"`
}

// walkFlags receives page 50's status words for the identity being walked.
type walkFlagsKey struct{}
type walkFlagsFunc func(ctx context.Context, page string, flags map[string]string)
type walkObserver struct {
	repo  store.CDCWalkStore
	tally *walkTally // this account's pages and changes, for its nightly result
}

// walkTally is one account's night (admin dashboard, owner 2026-10-31): the
// pages it read and the changes they showed against the map. Page ids, change
// kinds and CDC's item names only.
type walkTally struct {
	mu      sync.Mutex
	snap    *cdcmap.Snapshot
	pages   []string
	changes []walkChange
}

type walkChange struct {
	Page    string `json:"page"`
	Kind    string `json:"kind"`
	Control string `json:"control,omitempty"`
}

func (o walkObserver) Observe(ctx context.Context, e cdcmap.Observation) error {
	if o.tally != nil {
		o.tally.add(e)
	}
	return o.repo.RecordCDCWalkObservation(ctx, e)
}

func (t *walkTally) add(e cdcmap.Observation) {
	t.mu.Lock()
	defer t.mu.Unlock()
	page := e.Page
	if e.Step != "" {
		page = e.Step
	}
	t.pages = append(t.pages, page)
	// An item a v2 contract reads to prove a step, not drawn on this complete
	// reading (overhaul 1.9, kyc-nightly-runs.md gap 1). Only in this account's
	// night and the log: it holds nobody and wakes no repair agent.
	for _, item := range page50Contracts.MissingProofItems(e) {
		t.changes = append(t.changes, walkChange{Page: e.Page, Kind: contracts.ProofItemMissing, Control: item})
		log.Printf("[contracts] %s page=%s step=%s account=%s item=%s", contracts.ProofItemMissing, e.Page, e.Step, contracts.AccountOf(e.AccountType), item)
	}
	if t.snap == nil {
		return
	}
	got, err := cdcmap.Detect(t.snap, e)
	if err != nil {
		return
	}
	for _, c := range got {
		t.changes = append(t.changes, walkChange{Page: e.Page, Kind: c.Kind, Control: c.Control})
	}
}
func (o walkObserver) BeforeWrite(context.Context, string) error {
	return errors.New("CDC walk is read-only")
}

// ReadOnlyCDCWalk logs in once per registered fixture identity. It never creates
// a profile or follows buttons. Only same-origin links CDC actually rendered
// are visited; signed dialog addresses are not constructed or cached for reuse.
func ReadOnlyCDCWalk(ctx context.Context, rc RuntimeConfig, path string) error {
	_, err := ReadOnlyCDCWalkReport(ctx, rc, path)
	return err
}

// WalkReport is one test account's walk, without any value: its label, whether
// CDC's home showed a submitted application, and what the hub's "Submit Asset
// Class" did (Forward "" when it was not pressed).
type WalkReport struct {
	Label           string
	SubmittedBefore bool
	Forward         string
	Landed          string
	Refused         []string // the press's refused requests (page and kind, no values)
	OpenedRefused   []string // page 62's own refused requests while it loaded
	SubmittedAfter  bool
	Correction      string // the correction path on a Discrepant profile (walk_correction.go), "" when not run
	// For the nightly report on the watchdog (walk_report.go): counts only.
	Stage                                    string
	Pages, Changes, ProofMissing, HubMissing int
}

// ReadOnlyCDCWalkReport is ReadOnlyCDCWalk with each account's report.
func ReadOnlyCDCWalkReport(ctx context.Context, rc RuntimeConfig, path string) ([]WalkReport, error) {
	reports, _, err := walkAccounts(ctx, rc, path, nil)
	return reports, err
}

// walkOutcome: what the daily runner needs to schedule (owner, 2026-11-12). A
// login that fails while CDC's login page loads is that account's problem: the
// walk goes on and the account is tried again later (Skipped). A login that
// fails while the login page does not load means CDC is down: the walk stops and
// runs again later (PortalDown). Before 2026-11-12 any failure ended the walk:
// one account's failed login left the four others unread (known-issues #362).
// Since 2026-11-24 the same holds for a failure after the sign-in (a page that
// does not load, a session CDC ends, the account's 15 minutes used up): until then
// it still ended the night for every account after it (owner; kyc-nightly-runs.md
// gap 2, known-issues #466).
type walkOutcome struct {
	PortalDown bool
	Skipped    []walkIdentityRef
	// For the nightly report (walk_report.go): the map the walk read with, and
	// the night's response checks and page audit (nil before they start).
	MapVersion string
	Night      *responseNight
	// Paused: the test accounts the owner paused, which the walk leaves out.
	Paused []string
}

// walkIdentityRef names a skipped account. LoginFailed: CDC did not sign it in;
// otherwise something else stopped its walk.
type walkIdentityRef struct {
	Fingerprint, Label string
	LoginFailed        bool
	Stage              string // for the nightly report only
}

// What the walk does for one account on CDC; tests stand in for the visits.
var (
	walkIdentityFn   = walkRegisteredIdentity
	checkResponsesFn = checkAccountResponses
	portalUpFn       = cdcPortalUp
)

// walkAccountTimeout bounds one account's read-only walk, the wait for a browser
// tab included (the tab's own 15 minutes start when it is given).
var walkAccountTimeout = 15 * time.Minute

// errWalkLogin: CDC did not sign this test account in.
var errWalkLogin = errors.New("CDC walk login unavailable")

// walkAccounts is the walk. only (fingerprints), when set, walks just those
// accounts: a skipped account's later try, without the public pages and sign-up.
func walkAccounts(ctx context.Context, rc RuntimeConfig, path string, only map[string]bool) ([]WalkReport, walkOutcome, error) {
	var reports []WalkReport
	var out walkOutcome
	if rc.Pool == nil {
		return nil, out, errors.New("CDC walk needs a browser pool")
	}
	maps, ok := rc.Store.(store.CDCMaps)
	if !ok {
		return nil, out, errors.New("CDC map storage unavailable")
	}
	sink, ok := rc.Store.(store.CDCWalkStore)
	if !ok {
		return nil, out, errors.New("CDC observation storage unavailable")
	}
	snapshot, err := maps.LoadCDCMap(ctx, "")
	if err != nil {
		return nil, out, err
	}
	out.MapVersion = snapshot.Version()
	if paused, err := store.PausedTestAccounts(ctx, rc.Store); err == nil { // for the report only
		for _, label := range paused {
			out.Paused = append(out.Paused, label)
		}
		sort.Strings(out.Paused)
	}
	var fixture struct {
		IDs []walkIdentity `json:"test_ids"`
	}
	fixture.IDs, err = walkIdentities(ctx, rc, path)
	if err != nil {
		return nil, out, err
	}
	ledger, _ := rc.Store.(store.CDCRepairStore)
	if ledger != nil {
		if err := ledger.SyncCDCTestIdentities(ctx, ledgerEntries(fixture.IDs)); err != nil {
			return nil, out, err
		}
	}
	if only == nil {
		walkPublicPages(cdcmap.WithObserver(cdcmap.WithSnapshot(ctx, snapshot), walkObserver{repo: sink}), rc)
		// Sign-up up to the codes page, on a fresh test account when one is due.
		reports = append(reports, walkFreshAccounts(ctx, rc, sink, snapshot, os.Getenv("KYC_CDC_SIGNUP_WALK_NOW") == "true")...)
	}
	// Tonight's page audit: one account, in turn (cdc_page_audit.go).
	if responseChecksWanted(ctx) {
		ctx = withPageAudit(ctx, pageAuditIndex(time.Now(), len(fixture.IDs)))
	}
	night := &responseNight{}
	out.Night = night // filled as the checks run; the report reads it at the end
	// One email for the night's checks, also when the walk stops early.
	defer func() {
		if subject, text, send := responseNightEmail(*night); send {
			alertOwner(ctx, subject, text)
		}
	}()
	results, _ := rc.Store.(store.CDCTestAccountStore)
	for i, id := range fixture.IDs {
		if only != nil && !only[store.TestIdentityFingerprint(id.CNIC)] {
			continue
		}
		// An account the draft probe holds (signed in now, or a sealed copy not put back):
		// its pages show the probe's draft, which the walk would record as CDC's change
		// (Phase B2, draft_probe_weekly.go). It is walked again the next night.
		if why := probeHolds(ctx, rc.Store, store.TestIdentityFingerprint(id.CNIC), time.Now()); why != "" {
			lvlog("CDC walk: %s skipped: %s", walkLabel(id, i), why)
			continue
		}
		// The owner's test-profile drafts first (cdc_test_profiles.go), in their own
		// tab and without the walk's observer, so the walk below reads the pages
		// those answers make CDC show. Off unless KYC_CDC_TEST_PROFILES names it.
		if set := testProfileFor(id); set.Profile != "" {
			if err := applyTestProfile(ctx, rc, snapshot, id, i, set, fixture.IDs); err != nil {
				lvlog("CDC test profile %s (%s) not applied: %v", set.Profile, walkLabel(id, i), err)
			}
		}
		tally := &walkTally{snap: snapshot}
		caller := cdcmap.WithObserver(cdcmap.WithSnapshot(ctx, snapshot), walkObserver{repo: sink, tally: tally})
		walkCtx := caller
		if ledger != nil {
			// The walk changes nothing, so a test identity's flag that moves
			// between walks was moved by CDC: a rule change (plan 3.2). But for the
			// flags our own checks and code runs marked (store.ExpectCDCFlags).
			fp := store.TestIdentityFingerprint(id.CNIC)
			walkCtx = context.WithValue(caller, walkFlagsKey{}, walkFlagsFunc(func(ctx context.Context, page string, flags map[string]string) {
				var expected []string
				if repo, ok := rc.Store.(store.ManagedRepository); ok {
					var err error
					if expected, err = store.ExpectedCDCFlags(ctx, repo, fp, time.Now()); err != nil {
						lvlog("CDC walk: the flags our own checks moved could not be read")
					}
				}
				if _, err := ledger.RecordCDCWalkFlags(ctx, fp, snapshot.Version(), page, flags, expected...); err != nil {
					lvlog("CDC walk flags not recorded")
				}
			}))
		}
		accountCtx, cancelAccount := context.WithTimeout(walkCtx, walkAccountTimeout)
		res, err := walkIdentityFn(accountCtx, rc, id, i)
		cancelAccount()
		if results != nil {
			// The night's result on the account, for the admin dashboard.
			if rerr := results.RecordCDCTestAccountWalk(ctx, store.TestIdentityFingerprint(id.CNIC), walkResultJSON(snapshot.Version(), tally, res, err), time.Now()); rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
				lvlog("CDC walk result not recorded")
			}
		}
		if err != nil {
			// The night's own time is used up, or the worker is stopping: not this
			// account's problem, and nothing after it can be read either.
			if ctx.Err() != nil {
				return reports, out, err
			}
			// Whose problem is it? CDC's login page decides (owner, 2026-11-12).
			if !portalUpFn(ctx, rc) {
				out.PortalDown = true
				return reports, out, errors.New("CDC portal unavailable")
			}
			ref := walkIdentityRef{Fingerprint: store.TestIdentityFingerprint(id.CNIC), Label: walkLabel(id, i), LoginFailed: errors.Is(err, errWalkLogin), Stage: id.Stage}
			if ref.LoginFailed {
				lvlog("CDC walk: %s could not sign in while CDC's login page loads; skipped for now", ref.Label)
			} else {
				lvlog("CDC walk: %s stopped (%v) while CDC's login page loads; skipped for now", ref.Label, err)
			}
			out.Skipped = append(out.Skipped, ref)
			continue
		}
		pages, changes, missing := tally.counts()
		reports = append(reports, WalkReport{Label: walkLabel(id, i), SubmittedBefore: res.SubmittedBefore, Forward: res.Forward.Kind, Landed: res.Forward.Landed, Refused: res.Forward.Blocked, OpenedRefused: res.Forward.OpenedRefused, SubmittedAfter: res.SubmittedAfter, Correction: res.Correction,
			Stage: id.Stage, Pages: pages, Changes: changes, ProofMissing: missing, HubMissing: len(res.HubMissing)})
		// The hub's button on a form-saved account (hub_forward_alert.go).
		alertHubForward(ctx, rc.Store, id, walkLabel(id, i), res, time.Now())
		// The correction path on an account CDC asks to correct (walk_correction.go).
		alertCorrectionPath(ctx, rc.Store, id, walkLabel(id, i), res, time.Now())
		// After the read-only walk, the response checks (cdc_response_checks.go),
		// nightly only.
		if responseChecksWanted(ctx) {
			if cerr := checkResponsesFn(ctx, rc, id, i, res.AccountType, night); cerr != nil {
				lvlog("response checks on %s not run: %v", walkLabel(id, i), cerr)
			}
		}
		if res.SubmittedBefore && preSubmitStage(id.Stage) {
			subject, text := staleStageAlert(walkLabel(id, i), id.Stage)
			alertOwner(ctx, subject, text)
		}
	}
	return reports, out, nil
}

// walkIdentities is who the walk signs in as: the owner's active accounts from
// the admin dashboard (sealed in the database, opened with the vault key) first,
// then the file's (TEST_IDS_FILE, optional) that are not already among them; at
// most ten (store.MaxActiveTestAccounts). An account without a password (one
// that has not signed up on CDC) cannot be walked.
func walkIdentities(ctx context.Context, rc RuntimeConfig, path string) ([]walkIdentity, error) {
	var ids []walkIdentity
	seen := map[string]bool{}
	if ts, ok := rc.Store.(store.CDCTestAccountStore); ok && rc.TestAccountSealer != nil {
		accounts, err := ts.CDCTestAccounts(ctx)
		if err != nil {
			return nil, errors.New("CDC walk test accounts unavailable")
		}
		for _, a := range accounts {
			if !a.Active {
				continue
			}
			cnic, details, sealed, err := store.OpenTestAccountDetails(ctx, rc.TestAccountSealer, a)
			password := details.Password
			if err != nil {
				return nil, errors.New("CDC walk test accounts unreadable")
			}
			// A fresh account has no CDC login: the sign-up walk uses it instead.
			if !sealed || password == "" || a.Stage == store.StageFresh || seen[a.Fingerprint] {
				continue
			}
			seen[a.Fingerprint] = true
			ids = append(ids, walkIdentity{CNIC: cnic, Password: password, Label: a.Label, Stage: a.Stage, OwnIBAN: details.OwnIBAN, OtherIBAN: details.OtherIBAN})
		}
	}
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("CDC walk identity file unavailable")
		}
		var fixture struct {
			IDs []walkIdentity `json:"test_ids"`
		}
		if json.Unmarshal(raw, &fixture) != nil || len(fixture.IDs) < 1 || len(fixture.IDs) > 5 {
			return nil, errors.New("CDC walk needs one to five registered test accounts")
		}
		for _, id := range fixture.IDs {
			if len(cgp.Digits(id.CNIC)) != 13 || id.Password == "" {
				return nil, errors.New("invalid CDC walk identity")
			}
			if fp := store.TestIdentityFingerprint(id.CNIC); !seen[fp] {
				seen[fp] = true
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("CDC walk has no test accounts (admin dashboard or TEST_IDS_FILE)")
	}
	if len(ids) > store.MaxActiveTestAccounts {
		lvlog("CDC walk: %d test accounts, walking the first %d", len(ids), store.MaxActiveTestAccounts)
		ids = ids[:store.MaxActiveTestAccounts]
	}
	return ids, nil
}

// walkResultJSON is an account's night as the admin dashboard shows it.
func walkResultJSON(version string, t *walkTally, res walkResult, err error) json.RawMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]any{
		"ok": err == nil, "map": version, "pages": t.pages, "changes": t.changes,
		"submitted": res.SubmittedBefore, "hub_forward": res.Forward.Kind, "submitted_after": res.SubmittedAfter,
		"account_type": res.AccountType, "correction_path": res.Correction,
	}
	// t.pages, not out["pages"]: a nil []string inside an interface is not nil, so
	// a walk that failed at login saved "pages": null and the admin KYC page
	// crashed on it (2026-11-12, other-broker's 04:01 walk).
	if t.pages == nil {
		out["pages"] = []string{}
	}
	if len(res.HubMissing) > 0 {
		out["hub_missing"] = res.HubMissing
	}
	if t.changes == nil {
		out["changes"] = []walkChange{}
	}
	if err != nil {
		out["error"] = err.Error() // the walk's fixed messages, never a value
		out["status"] = "LOGIN_FAILED"
		if !errors.Is(err, errWalkLogin) {
			out["status"] = "PARTIAL_ERROR" // not its login (walkOutcome)
		}
	}
	raw, _ := json.Marshal(out)
	return raw
}

func walkLabel(id walkIdentity, index int) string {
	if id.Label != "" {
		return id.Label
	}
	return fmt.Sprintf("test-id-%d", index+1)
}

// walkResult is what one identity's walk found that is not a page reading.
type walkResult struct {
	AccountType     string        // what CDC's home shows: ASN or NOR
	SubmittedBefore bool          // CDC's home showed a submitted application at sign-in
	Locked          bool          // CDC holds a submitted, approved or opened application (LockedForTests)
	HubMissing      []string      // what the document hub showed as missing (hubMissing)
	Forward         forwardResult // the hub's "Submit Asset Class" (Kind "" when not pressed)
	Discrepant      bool          // CDC's home lists corrections for the profile
	Correction      string        // the correction path's outcome (walk_correction.go), "" when not run
	// CorrectionDetail: what the correction press opened and tried to send (owner's email).
	CorrectionDetail string
	SubmittedAfter   bool // CDC's home shows a submitted application after the press
}

// ledgerEntries names fixture identities for the repair ledger, never with a
// credential. An entry without a stage is "unknown": read proofs only.
func ledgerEntries(ids []walkIdentity) []store.CDCTestIdentity {
	out := make([]store.CDCTestIdentity, 0, len(ids))
	for i, id := range ids {
		label, stage := id.Label, id.Stage
		if label == "" {
			label = fmt.Sprintf("test-id-%d", i+1)
		}
		if !store.ValidStage(stage) {
			stage = store.StageUnknown
		}
		out = append(out, store.CDCTestIdentity{Fingerprint: store.TestIdentityFingerprint(id.CNIC), Label: label, Stage: stage})
	}
	return out
}
func walkRegisteredIdentity(ctx context.Context, rc RuntimeConfig, id walkIdentity, index int) (walkResult, error) {
	var res walkResult
	if err := rc.Pace.wait(ctx); err != nil {
		return res, err
	}
	tab, err := rc.Pool.Acquire(ctx, fmt.Sprintf("cdc-readonly-walk-%d", index), 15*time.Minute)
	if err != nil {
		return res, errors.New("CDC walk browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 15*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	login, err := cgp.Login(browser, rc.Endpoints, cgp.Digits(id.CNIC), id.Password)
	if err != nil || !login.OK {
		if err == nil {
			lvlog("CDC walk sign-in refused (%s): %s", walkLabel(id, 0), login.Refusal)
		}
		return res, errWalkLogin
	}
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	if err := s.enableReadOnly(browser); err != nil {
		return res, errors.New("CDC walk read-only protection unavailable")
	}
	home, err := cgp.ReadHomeHTML(browser, 20*time.Second)
	if err != nil {
		return res, errors.New("CDC walk home unavailable")
	}
	if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: "1"}, false); err != nil {
		return res, err
	}
	links := map[string]string{}
	for _, section := range cgp.ParseHubSections(home) {
		if !section.Disabled {
			links[section.Href] = ""
		}
	}
	state, err := cgp.ParseHome(home, "")
	if err == nil {
		res.SubmittedBefore, res.Locked = state.HasSubmittedApplication(), state.LockedForTests()
		res.Discrepant = state.NotesOpen() // a note kept after its correction asks nothing (2026-12-10)
		res.AccountType = strings.ToUpper(state.AccountType)
		ctx = walkPageContext(ctx, res)
		for page, href := range state.Links {
			if href != "" {
				links[href] = page
			}
		}
	}
	base, err := url.Parse(rc.Endpoints.BaseURL)
	if err != nil {
		return res, errors.New("invalid CDC walk origin")
	}
	// CDC's home links only each page's first step, so the walk never read the
	// others (owner, 2026-11-06: the Normal account's differences can be on any
	// of them). Plain reads, the same addresses the schema job reads.
	subSteps := map[string]bool{}
	if instance := instanceFromHome(home); instance != "" {
		for _, u := range walkSubStepURLs(cgp.Digits(id.CNIC), instance) {
			links[u.url] = u.page
			subSteps[u.url] = true
		}
	}
	queue := make([]string, 0, len(links))
	for href := range links {
		queue = append(queue, href)
	}
	sort.Strings(queue)
	seen := map[string]bool{}
	reads := 0
	hubURL := ""
	accountTypeRead := false
	for len(queue) > 0 {
		href := queue[0]
		queue = queue[1:]
		u, err := url.Parse(href)
		if err != nil {
			continue
		}
		u = base.ResolveReference(u)
		if u.Scheme != base.Scheme || u.Host != base.Host || !strings.HasPrefix(u.Path, "/cdc/cgp/r/centralized-gateway-portal/") || strings.Contains(u.Path, "signup") || strings.Contains(u.Path, "reset-password") || strings.Contains(u.Path, "logout") {
			continue
		}
		if seen[u.String()] {
			continue
		}
		seen[u.String()] = true
		reads++
		if reads > 100 {
			return res, errors.New("CDC walk reachable-page limit exceeded")
		}
		body, err := s.Get(ctx, u.String())
		if err != nil {
			return res, errors.New("CDC walk page unavailable")
		}
		page := links[href]
		actual := cgp.ReadItems(body, []string{"pFlowStepId"})["pFlowStepId"]
		if actual == "9999" {
			return res, errors.New("CDC walk session expired")
		}
		// CDC's returned page wins over a stale link label or expected slug.
		if actual != "" {
			page = actual
		}
		if page == "" {
			page = cgp.PageBySlug[u.Path[strings.LastIndex(u.Path, "/")+1:]]
		}
		if page == "" {
			page = actual
			if page == "" {
				continue
			}
		}
		if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: page, URL: u.String()}, false); err != nil {
			return res, err
		}
		if page == "56" {
			hubURL = u.String()
			res.HubMissing = hubMissing(body)
		}
		// The status words are read from the page CDC's home links. Another
		// sub-step can draw none of them, which would read as a rule change.
		if record, ok := ctx.Value(walkFlagsKey{}).(walkFlagsFunc); ok && page == "50" && !subSteps[href] {
			record(ctx, page, cgp.IdentityFlags(ctx, body))
		}
		// Page 113 (Account Type) is a dialog behind a button on 50/52/54/55 and
		// was never read (owner, 2026-11-02). Its address is minted per render
		// (cgp/account_type.go), so it is opened at once from the page just read,
		// once per account, like a document dialog: a GET, nothing pressed.
		if !accountTypeRead && !subSteps[href] && (page == "50" || page == "52" || page == "54" || page == "55") {
			d := cgp.AccountTypeDialogURL(body)
			if d == "" {
				// CDC's button opens it by script; the page has no link to read
				// (read live 2026-11-06, cdc_account_type_press.go).
				pressed, err := s.accountTypeDialogByPress(ctx)
				if err != nil {
					lvlog("CDC walk: Account Type on page %s: %v", page, err)
				}
				d = pressed
			}
			if d != "" {
				accountTypeRead = true
				if ref, err := url.Parse(d); err == nil {
					du := base.ResolveReference(ref).String()
					seen[du] = true
					dbody, err := s.Get(ctx, du)
					if err != nil {
						return res, errors.New("CDC walk page unavailable")
					}
					switch cgp.ReadItems(dbody, []string{"pFlowStepId"})["pFlowStepId"] {
					case "9999":
						return res, errors.New("CDC walk session expired")
					case "", "113":
						if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: "113", URL: du}, false); err != nil {
							return res, err
						}
					default:
						lvlog("CDC walk: the Account Type button opened another page")
					}
				}
			}
		}
		// Page 146 (the zakat affidavit) is a dialog behind a link on 54.4, for zakat
		// not applicable (read live 2026-11-07). Opened and read; its Submit is not
		// pressed, and this tab refuses it anyway.
		if page == "54" {
			if d := cgp.AffidavitDialogURL(body); d != "" {
				if ref, err := url.Parse(d); err == nil {
					du := base.ResolveReference(ref).String()
					if !seen[du] {
						seen[du] = true
						if dbody, err := s.Get(ctx, du); err == nil && cgp.ReadItems(dbody, []string{"pFlowStepId"})["pFlowStepId"] == "146" {
							if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: "146", URL: du}, false); err != nil {
								return res, err
							}
						}
					}
				}
			}
		}
		// Any other dialog behind a link on a form page (owner, 2026-11-08: new
		// pages are mapped by DeepSeek, not held). Opened with a GET and read,
		// never pressed. A dialog with nothing to submit (help, information) is
		// skipped. A dialog the map does not know is a new_page with its whole
		// reading and the page it was opened from (cdcmap.Observation.From); an
		// agent-mapped one is compared like any page.
		if page == "52" || page == "54" || page == "55" || page == "62" || agentPage(cdcmap.FromContext(ctx), page) {
			for _, d := range cgp.DialogLinks(body) {
				ref, err := url.Parse(d)
				if err != nil {
					continue
				}
				du := base.ResolveReference(ref).String()
				if seen[du] {
					continue
				}
				seen[du] = true
				dbody, err := s.Get(ctx, du)
				if err != nil {
					continue
				}
				id := cgp.ReadItems(dbody, []string{"pFlowStepId"})["pFlowStepId"]
				if id == "" || id == "9999" || id == "113" || id == "146" || !submitsSomething(dbody) {
					continue
				}
				if known, ok := cdcmap.FromContext(ctx).Page(id); ok && known.Agent == nil {
					continue
				}
				if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: id, URL: du, OpenedFrom: page}, false); err != nil {
					return res, err
				}
			}
		}
		for _, section := range cgp.ParseHubSections(body) {
			if !section.Disabled && !seen[section.Href] {
				queue = append(queue, section.Href)
			}
		}
		// Document dialogs are discovered only from the just-read hub. Each href
		// is visited at most once, without upload/delete or any APEX accept.
		for _, row := range cgp.ParseDocumentRows(body) {
			if row.UploadURL != "" && !seen[row.UploadURL] {
				links[row.UploadURL] = row.PageID
				queue = append(queue, row.UploadURL)
			}
		}
	}
	if reads == 0 {
		return res, errors.New("CDC walk has no reachable pages")
	}
	// A profile CDC asks to correct: the correction path, read only (walk_correction.go;
	// owner, 2026-12-10: 7009 runs it every night).
	if hubURL != "" && res.SubmittedBefore && res.Discrepant && walkForwardEnabled() {
		res.Correction, res.CorrectionDetail = s.walkCorrectionPath(ctx, browser, walkLabel(id, index), hubURL)
	}
	if hubURL == "" || res.SubmittedBefore || !walkForwardEnabled() {
		return res, nil
	}
	// The hub's "Submit Asset Class", for an account CDC shows as not submitted
	// (hub_forward_walk.go). Read-only: whatever it tries to send is refused.
	fwd, err := s.pressForwardReadOnly(ctx, hubURL, cgp.HubForwardLabel)
	if err != nil {
		return res, errors.New("CDC walk hub forward unavailable")
	}
	res.Forward = fwd
	lvlog("CDC walk: hub %q: %s %s refused=%v page62_refused=%v", cgp.HubForwardLabel, fwd.Kind, fwd.Landed, fwd.Blocked, fwd.OpenedRefused)
	if fwd.Kind == ForwardOpened62 || (fwd.Kind == ForwardSentRequest && fwd.Landed == "cgp-asset-class") {
		// Page 62 as the hub opened it, read like any page (also when the press
		// tried to send something: the owner is told, and the page is still read).
		var landed string
		_ = chromedp.Run(browser, chromex.Evaluate(`location.href`, &landed))
		if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: "62", URL: landed, ObserveStep: cgp.HubBrokerStep}, false); err != nil {
			return res, err
		}
	}
	if fwd.Kind != ForwardAbsent && fwd.Kind != ForwardDisabled {
		// CDC's home again: did the press submit the application?
		homeURL := cgp.HomePath
		if q, err := url.Parse(hubURL); err == nil && q.Query().Get("session") != "" {
			homeURL += "?session=" + q.Query().Get("session")
		}
		if ref, err := url.Parse(homeURL); err == nil {
			if body, err := s.Get(ctx, base.ResolveReference(ref).String()); err == nil {
				if after, err := cgp.ParseHome(body, ""); err == nil {
					res.SubmittedAfter = after.HasSubmittedApplication()
				}
			}
		}
	}
	if subject, text, ok := forwardAlert(id.Label, fwd, res.SubmittedAfter); ok {
		alertOwner(ctx, subject, text)
	}
	return res, nil
}

// walkPageContext marks what CDC's home said of this account for the readings
// that follow. Account type: compared with that type's shape (cdcmap/normal.go),
// so a Normal account's differences are not a change on the Sahulat map.
// Submitted: the pages are drawn read-only, so what differs on them is recorded
// and holds nobody (cdcmap.Change.Submitted, known-issues #465).
func walkPageContext(ctx context.Context, res walkResult) context.Context {
	return cdcmap.WithSubmitted(cdcmap.WithAccountType(ctx, res.AccountType), res.SubmittedBefore)
}

type walkPageURL struct{ page, url string }

// walkSubStepURLs are the sub-steps of the form pages that home does not link.
// 54.2 is not listed: pyPSX has never seen CDC use it (known-issues #256).
func walkSubStepURLs(cnic, instance string) []walkPageURL {
	var out []walkPageURL
	for _, p := range []struct {
		page, path, prefix string
		steps              []string
	}{
		{"50", cgp.IdentityPage, "p50", []string{"2", "3", "4"}},
		{"52", cgp.PersonalPage, "p52", []string{"2"}},
		{"54", cgp.ProfessionPage, "p54", []string{"3", "4"}},
		{"55", cgp.FatcaPage, "p55", []string{"2"}},
	} {
		for _, step := range p.steps {
			out = append(out, walkPageURL{p.page, cgp.AdvanceURL("", p.path, p.prefix, cnic, instance, step)})
		}
	}
	return out
}

// walkPublicPages reads CDC's pages that come before sign-in: login (9999),
// sign-up step 1 (63) and password reset (94), once a night, in their own
// read-only tab (owner, 2026-11-02: these showed "not read"). The signed-in walk
// skips signup and reset links on purpose, because their buttons send codes or
// create a registration; this only opens the bare addresses, the same GETs the
// sign-up warm-up (cgp.SignupWarmURL) and the reset start (cgp.ResetPasswordURL)
// make, with every POST refused. A failure here is logged and does not stop
// the accounts' walk.
func walkPublicPages(ctx context.Context, rc RuntimeConfig) {
	if err := rc.Pace.wait(ctx); err != nil {
		return
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-readonly-walk-public", 5*time.Minute)
	if err != nil {
		lvlog("CDC walk: public pages: browser unavailable")
		return
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 5*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	if err := s.enableReadOnly(browser); err != nil {
		lvlog("CDC walk: public pages: read-only protection unavailable")
		return
	}
	base := strings.TrimRight(rc.Endpoints.BaseURL, "/")
	for _, p := range []struct{ id, url string }{
		{"9999", rc.Endpoints.LoginURL()},
		{"63", base + cgp.SignupWarmURL(rc.Endpoints.Intermediary)},
		{"94", base + cgp.ResetPasswordURL()},
	} {
		body, err := s.Get(ctx, p.url)
		if err != nil {
			lvlog("CDC walk: public page %s unavailable", p.id)
			continue
		}
		if actual := cgp.ReadItems(body, []string{"pFlowStepId"})["pFlowStepId"]; actual != "" && actual != p.id {
			lvlog("CDC walk: public page %s opened page %s", p.id, actual)
			continue
		}
		if err := s.captureCDCPage(ctx, browser, cgp.SubmitSpec{PageID: p.id, URL: p.url}, false); err != nil {
			lvlog("CDC walk: public page %s not recorded", p.id)
		}
	}
}

// cdcPortalUp: CDC's login page loads and is the login page. Read-only, no
// sign-in. Used when a test account's login fails, to tell CDC being down from
// that one account's problem (owner, 2026-11-12).
func cdcPortalUp(ctx context.Context, rc RuntimeConfig) bool {
	if err := rc.Pace.wait(ctx); err != nil {
		return false
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-readonly-walk-portal", 2*time.Minute)
	if err != nil {
		return false
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 2*time.Minute)
	defer cancel()
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	if err := s.enableReadOnly(browser); err != nil {
		return false
	}
	body, err := s.Get(ctx, rc.Endpoints.LoginURL())
	if err != nil {
		return false
	}
	return cgp.ReadItems(body, []string{"pFlowStepId"})["pFlowStepId"] == "9999" && rePassword.MatchString(body)
}

// Retry times (owner, 2026-11-12): CDC down, the whole walk again in 30 minutes;
// one account's login failing, that account alone in 4 hours. Either way never in
// DeepSeek's peak hours, when a change the walk finds would cost double to repair
// (autorepair.NextOffPeak).
const (
	portalRetryAfter  = 30 * time.Minute
	accountRetryAfter = 4 * time.Hour
)

func offPeak(t time.Time) time.Time { return autorepair.NextOffPeak(t).In(t.Location()) }

// dailyWalkTick: the day's walk once it may run (04:00 Karachi, once a day),
// else a skipped account's own later try. RunDailyCDCWalk calls it every minute.
func dailyWalkTick(ctx context.Context, rc RuntimeConfig, repo store.ManagedRepository, path string, now time.Time) {
	claimed, err := store.ClaimCDCWalk(ctx, repo, now)
	hb := heartbeatFn() // the dead-man's switch (internal/heartbeat); nil when not configured
	if err == nil && claimed {
		hb.Start(ctx)
		// 45 minutes for five accounts until 2026-11-23; ten accounts and their
		// response checks (cdc_response_checks.go) need about twice that.
		runctx, cancel := context.WithTimeout(ctx, WalkBudget)
		reports, out, werr := walkAccountsFn(withResponseChecks(runctx), rc, path, nil)
		cancel()
		// The writes after the walk get their own 10 s from now. Made before the
		// walk (since 2026-10-31), it had run out by its end (about 10 minutes),
		// so the day's walk was never marked done, stayed RUNNING, and a
		// portal-down retry or a failed account's next try could not be booked
		// (found 2026-11-22: RUNNING after the 04:00 walk read every account).
		finish, done := context.WithTimeout(context.WithoutCancel(ctx), walkFinishTimeout)
		defer done()
		if out.PortalDown {
			at := offPeak(now.Add(portalRetryAfter))
			if booked, _ := store.RetryCDCWalk(finish, repo, now, at); booked {
				// No ping: the retry sends /start again, and the watchdog waits.
				lvlog("CDC walk: CDC's portal did not load; the walk runs again at %s", at.Format(time.RFC3339))
			} else {
				hb.Fail(finish, fmt.Sprintf("walk PORTAL_DOWN: CDC's login page did not load after %d retries today", store.MaxCDCWalkRetries))
				alertOwner(ctx, "pyPSX KYC: CDC's portal has not loaded today", fmt.Sprintf("The nightly read-only walk could not load CDC's login page after %d retries today. It runs again tomorrow at 04:00 Pakistan time.", store.MaxCDCWalkRetries))
			}
		} else {
			_ = store.FinishCDCWalk(finish, repo, now, werr == nil)
		}
		exhausted := skipAccounts(finish, repo, now, out.Skipped, true)
		switch {
		case out.PortalDown:
		case werr != nil:
			hb.Fail(finish, walkSummary("ERROR", now, reports, out, exhausted, werr))
		case len(exhausted) > 0:
			hb.Fail(finish, walkSummary("PARTIAL_ERROR", now, reports, out, exhausted, nil))
		default:
			// Skipped accounts with a try booked are not a failure yet (their own try
			// in 4 hours, off DeepSeek's peak): the summary says so, and each try
			// reports on its own (below): a crash or used-up tries send /fail, so the
			// night's success never hides them (Gate 6b; heartbeat package doc).
			hb.Success(finish, walkSummary("COMPLETED", now, reports, out, nil, nil))
		}
		return
	}
	// A skipped account's own later try.
	due, err := store.ClaimSkippedCDCAccounts(ctx, repo, now)
	if err != nil || len(due) == 0 {
		return
	}
	only := map[string]bool{}
	for _, fp := range due {
		only[fp] = true
	}
	runctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	// Gap #8 (cross-gate audit fix 3): the retried account gets its response checks
	// once it signs in, as on the night (each check still stops on a submitted or
	// opened account, cgp.ResumeState.LockedForTests). Until then it had none.
	// No /start: the try can be 8 hours after the night (4 hours, then DeepSeek's
	// peak), past the watchdog's grace; its outcome is a success, a /log or a /fail
	// on the night's check (heartbeat package doc, Gate 6b). Until Gate 6b a try
	// that crashed sent nothing, and the night's success stood.
	reports, out, werr := walkAccountsFn(withResponseChecks(runctx), rc, path, only)
	cancel()
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), walkFinishTimeout)
	defer done()
	if out.PortalDown {
		// Not this account's fault: the same try again later, not counted.
		at := offPeak(now.Add(portalRetryAfter))
		for _, fp := range due {
			_, _, _ = store.SkipCDCTestAccount(finish, repo, fp, at, false)
		}
		hb.Log(finish, fmt.Sprintf("walk RETRY_PORTAL_DOWN at %s\n%d account try moved to %s (not counted)\n", now.In(pakistanTime()).Format("2006-01-02 15:04 MST"), len(due), at.In(pakistanTime()).Format("15:04 MST")))
		return
	}
	exhausted := skipAccounts(finish, repo, now, out.Skipped, true)
	switch {
	case werr != nil:
		hb.Fail(finish, walkSummary("RETRY_ERROR", now, reports, out, exhausted, werr))
	case len(exhausted) > 0:
		hb.Fail(finish, walkSummary("PARTIAL_ERROR", now, reports, out, exhausted, nil))
	case len(out.Skipped) > 0:
		hb.Log(finish, walkSummary("RETRY_REBOOKED", now, reports, out, nil, nil))
	default:
		hb.Success(finish, walkSummary("RETRY_COMPLETED", now, reports, out, nil, nil))
	}
}

// walkFinishTimeout bounds each write after a walk (its state, retries, skips).
var walkFinishTimeout = 10 * time.Second

// walkAccountsFn is walkAccounts; a test stands in for the CDC visit.
var walkAccountsFn = walkAccounts

func RunDailyCDCWalk(ctx context.Context, rc RuntimeConfig, path string) {
	repo, ok := rc.Store.(store.ManagedRepository)
	if !ok {
		return
	}
	run := func() { dailyWalkTick(ctx, rc, repo, path, time.Now()) }
	run()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			run()
		}
	}
}

// skipAccounts books each failed account's next try, or tells the owner once
// its tries for the day are used up: then it is the account, not CDC. It returns
// the labels whose tries are used up (the heartbeat's /fail).
func skipAccounts(ctx context.Context, repo store.ManagedRepository, now time.Time, failed []walkIdentityRef, count bool) (exhausted []string) {
	for _, f := range failed {
		at := offPeak(now.Add(accountRetryAfter))
		tries, booked, err := store.SkipCDCTestAccount(ctx, repo, f.Fingerprint, at, count)
		switch {
		case err != nil:
			lvlog("CDC walk: %s's next try not booked", f.Label)
		case booked:
			lvlog("CDC walk: %s is tried again at %s", f.Label, at.Format(time.RFC3339))
		default:
			subject, text := skippedAlert(f, tries)
			alertOwner(ctx, subject, text)
			exhausted = append(exhausted, f.Label)
		}
	}
	return exhausted
}

// skippedAlert is the owner's email for an account whose tries are used up.
func skippedAlert(f walkIdentityRef, tries int) (subject, text string) {
	if !f.LoginFailed {
		return "pyPSX KYC: test account " + f.Label + " could not be walked", fmt.Sprintf("The read-only walk of test account %s stopped %d times today (a page that did not load, a session CDC ended, no browser, or its 15 minutes used up) while CDC's login page was working. The other accounts were walked. The reason is on Admin > KYC > test accounts. It is tried again tomorrow at 04:00 Pakistan time.", f.Label, tries)
	}
	return "pyPSX KYC: test account " + f.Label + " cannot sign in to CDC", fmt.Sprintf("The read-only walk could not sign in as test account %s %d times today while CDC's login page was working. Check its CDC password (Admin > KYC > test accounts). It is tried again tomorrow at 04:00 Pakistan time.", f.Label, tries)
}

// agentPage: a page the repair agent mapped (cdcmap.Page.Agent).
func agentPage(m *cdcmap.Snapshot, id string) bool {
	if m == nil {
		return false
	}
	p, ok := m.Page(id)
	return ok && p.Agent != nil
}

// submitsSomething: the page has a button that submits a request to CDC that
// passes it (not Back, Close, Cancel, Delete), and no password field. 2026-11-08:
// page 62's links opened "change password" (107) and a document viewer with
// only Back_1 (134); both were read as new pages and held.
var reSubmits = regexp.MustCompile(`apex\.submit\(\s*['"]([A-Za-z][A-Za-z0-9_]*)['"]|request\s*:\s*['"]([A-Za-z][A-Za-z0-9_]*)['"]`)
var reNotForward = regexp.MustCompile(`(?i)cancel|close|back|previous|prev_|delete|remove|reset|logout|sign_?out`)
var rePassword = regexp.MustCompile(`(?i)type\s*=\s*["']?password`)

func submitsSomething(html string) bool {
	if rePassword.MatchString(html) {
		return false
	}
	for _, m := range reSubmits.FindAllStringSubmatch(html, -1) {
		name := m[1] + m[2]
		if !reNotForward.MatchString(name) {
			return true
		}
	}
	return false
}

// ReadOnlyCDCWalkFor walks one test account by its label: the same read-only walk,
// without the public pages and sign-up (owner, 2026-11-18: check the Sahulat map
// with one account, outside the 04:00 walk).
func ReadOnlyCDCWalkFor(ctx context.Context, rc RuntimeConfig, label string) ([]WalkReport, error) {
	ids, err := walkIdentities(ctx, rc, "")
	if err != nil {
		return nil, err
	}
	only := map[string]bool{}
	for i, id := range ids {
		if walkLabel(id, i) == label {
			only[store.TestIdentityFingerprint(id.CNIC)] = true
		}
	}
	if len(only) == 0 {
		return nil, errors.New("no test account with that label")
	}
	reports, _, err := walkAccounts(ctx, rc, "", only)
	return reports, err
}

// WalkBudget is the nightly walk's deadline: every account's own limit, ten of them
// (store.MaxActiveTestAccounts), plus walkOverhead for the public pages, the sign-up
// walk and the response checks between accounts. It was 45 minutes for five
// read-only accounts, then a flat 2 hours (owner, 2026-11-23), which ten accounts at
// their 15 minutes (150) could pass (ERRATA E22; cross-gate audit fix 3, owner
// 2026-11-27): 170 minutes now. The dead-man's grace (DEPLOY_SINGAPORE.md) is 6
// hours after the last /start (Gate 6b): the budget plus a portal-down retry moved
// past DeepSeek's 06:00-09:00 PKT peak (heartbeat package doc).
var WalkBudget = time.Duration(store.MaxActiveTestAccounts)*walkAccountTimeout + walkOverhead

// walkOverhead: the public pages and the sign-up walk (about 5 minutes on
// 2026-11-24) and the response checks between accounts, with room.
const walkOverhead = 20 * time.Minute

// heartbeatFn is the dead-man's switch client (KYC_WALK_HEARTBEAT_URL), read at
// each tick; a test stands in for it.
var heartbeatFn = heartbeat.FromEnv
