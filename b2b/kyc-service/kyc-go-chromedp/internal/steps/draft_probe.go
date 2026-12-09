package steps

// The draft probe (owner, 2026-12-03, Stage 1; AGENT_RULES.md section 1, ERRATA 4l):
// what CDC asks next when an answer changes. It saves one answer as a draft on one of
// the owner's two probe accounts, reads the document list (page 56) and the form pages,
// puts the old answers back, and reads them again.
//
// Off unless KYC_CDC_DRAFT_PROBE=on (but for the restore at kyc-worker's start, O10). Guards:
//   - only the accounts in probeAccounts, each with the account type it must have;
//   - an automated run (KYC_CDC_DRAFT_PROBE_RUN=automated, the weekly schedule) only on
//     2009 and only read, probe and restore: 9899 is probed by hand (B2 guard, Stage 2);
//   - only an account whose home shows no submitted, approved or opened application;
//   - the tab can send nothing but the listed Save As Draft requests (submit_guard.go);
//   - the old answers are kept, sealed, in the database before the first write. While
//     they are there no new probe starts on that account; only ProbeRestore runs;
//   - the restore runs on a context of its own (a cancelled run still restores), is
//     read back, and only an equal reading clears the record.
//
// Reports hold CDC's structure and CDC's own answer codes, never a typed value.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// ProbeEnabled: KYC_CDC_DRAFT_PROBE=on, and nothing else.
func ProbeEnabled() bool { return os.Getenv("KYC_CDC_DRAFT_PROBE") == "on" }

// ProbeContinueClosed: KYC_CDC_DRAFT_PROBE_CLOSED=continue, set only where the owner said
// so for the run (9899, 2026-12-03: "Yes, run all"; they reopen the button by hand).
func ProbeContinueClosed() bool { return os.Getenv("KYC_CDC_DRAFT_PROBE_CLOSED") == "continue" }

// probeAccounts is the whole list (last four digits), with the types each may have.
var probeAccounts = map[string][]string{
	"2009": {cgp.AccountAsaan},
	"9899": {cgp.AccountNormal, cgp.AccountAsaan},
}

// probeAutomatedAccounts: the only account an automated (scheduled, unattended) probe may
// touch. B2 guard (owner, 2026-12-04, Stage 2): 9899's occupation drafts closed its hub's
// "Submit Asset Class" and it opened again only after pages 52, 54 and 55 were pressed on
// by hand (ERRATA L15, L32, L33), so the weekly probe never runs on 9899: 9899 is probed
// by hand only, with the owner present. Automated runs are 2009 only.
var probeAutomatedAccounts = map[string]bool{"2009": true}

// probeAutomatedModes: what an automated run may do (HOSTED_ROADMAP.md Step 5: read,
// Save As Draft, restore; never page 50, 113, 62 or 86).
var probeAutomatedModes = map[string]bool{"read": true, "snapshot": true, "probe": true, "restore": true}

// ProbeAutomated: KYC_CDC_DRAFT_PROBE_RUN=automated, which a schedule sets and a person
// running the probe by hand does not.
func ProbeAutomated() bool { return os.Getenv("KYC_CDC_DRAFT_PROBE_RUN") == "automated" }

// The weekly run in kyc-worker (draft_probe_weekly.go) marks its context: it is
// automated whatever the environment says.
type automatedProbeKey struct{}

func withAutomatedProbe(ctx context.Context) context.Context {
	return context.WithValue(ctx, automatedProbeKey{}, true)
}

// probeAutomatedRun: this run is unattended (the environment's flag or the weekly run).
func probeAutomatedRun(ctx context.Context) bool {
	v, _ := ctx.Value(automatedProbeKey{}).(bool)
	return v || ProbeAutomated()
}

// The restore at kyc-worker's start (draft_probe_weekly.go, RestorePendingDraftProbe)
// marks its context: it may put a kept copy back with KYC_CDC_DRAFT_PROBE off (O10).
type startupRestoreKey struct{}

func withStartupRestore(ctx context.Context) context.Context {
	return context.WithValue(ctx, startupRestoreKey{}, true)
}

func startupRestore(ctx context.Context) bool {
	v, _ := ctx.Value(startupRestoreKey{}).(bool)
	return v
}

// What a run's end means for the weekly record (draft_probe_weekly.go). The messages
// are the ones the probe gave before these had names.
var (
	errProbeNotRestored = errors.New("NOT RESTORED")
	errProbeNotChecked  = errors.New("NOT CHECKED")
	errProbePending     = errors.New("an earlier probe is not restored yet")
	errProbeHubClosed   = errors.New("Submit Asset Class was enabled before and is disabled now")
	errProbeSubmitted   = errors.New("home shows a submitted application")
	errProbeOutOfTime   = errors.New("too little time left in the browser to put a draft back")
)

// The probe's browser and how much of it a draft needs (first live weekly run, 2009,
// 2026-12-08 00:52 PKT). The test-account sign-in's window lived 10 minutes; the weekly set
// (five drafts, each with every form page read after it, put back and read again) took about
// 13, so the window ended after the fifth draft and before its restore: NOT RESTORED, put
// back by the restore mode. One draft's turn took about 2 minutes live. So the probe's window
// lives probeBrowserLife, and no draft starts with less than probeDraftReserve of it left: a
// draft is only sent when its restore can still run in the same window.
const (
	probeBrowserLife  = 40 * time.Minute
	probeDraftReserve = 6 * time.Minute
)

// probeWindow is a probe's CDC whose browser has an end (liveProbe). The fakes have none.
type probeWindow interface {
	left() (time.Duration, bool)
}

// probeAutomatedRefusal refuses what an automated run may not do; nil for a run by hand.
func probeAutomatedRefusal(last4, mode string) error {
	if !ProbeAutomated() {
		return nil
	}
	return automatedRefusal(last4, mode)
}

// automatedRefusal: an unattended run probes 2009 only, and only reads, snapshots,
// probes and restores (B2 guard, ERRATA M13).
func automatedRefusal(last4, mode string) error {
	if !probeAutomatedAccounts[last4] {
		return errors.New("an automated probe runs on 2009 only; " + last4 + " is probed by hand, with the owner")
	}
	if !probeAutomatedModes[mode] {
		return errors.New("an automated probe may only read, probe and restore")
	}
	return nil
}

// probeNoZakat: a zakat draft can disable "Submit Asset Class" (#317), which would stop
// 9899's nightly read of page 62. Asked of the owner first (ERRATA L3).
var probeNoZakat = map[string]bool{"9899": true}

// draftGuard: every Save As Draft the probe may press.
var draftGuard = submitGuard{
	"52": {"Save_as_Draft_Personal": true, "Save_as_Draft_Contact": true},
	"54": {"Save_as_Draft_profession": true, "Save_as_Draft_nominee": true, "Save_as_Draft_zakat": true},
	"55": {"Save_as_Draft_fatca": true, "Save_as_Draft_sdd": true},
}

// probeSteps are the form pages read whole: before, during and after.
var probeSteps = []struct{ Page, Step, Path, Prefix string }{
	{"52", "1", cgp.PersonalPage, "p52"}, {"52", "2", cgp.PersonalPage, "p52"},
	{"54", "1", cgp.ProfessionPage, "p54"}, {"54", "3", cgp.ProfessionPage, "p54"}, {"54", "4", cgp.ProfessionPage, "p54"},
	{"55", "1", cgp.FatcaPage, "p55"}, {"55", "2", cgp.FatcaPage, "p55"},
}

// ProbeTrigger is one answer changed: the step and the item.
// Fund is set with an occupation that asks who provides the funds.
type ProbeTrigger struct{ Page, Step, Item, Code, Fund string }

func (t ProbeTrigger) items() map[string]string {
	m := map[string]string{t.Item: t.Code}
	if t.Fund != "" {
		m["P54_FUND_PROVIDER"] = t.Fund
	}
	return m
}

func (t ProbeTrigger) key() string { return t.Page + "." + t.Step }

// name is the trigger's key in a report: "P54_ZAKAT_STATUS=6", "+fund=FATHER" with a fund
// provider. The provider is in the name: "+fund" alone gave two triggers one key, and the second
// overwrote the first's readings (first live run, 2026-12-08: P015 with FATHER, then MOTHER).
func (t ProbeTrigger) name() string {
	if t.Fund != "" {
		return t.Item + "=" + t.Code + "+fund=" + t.Fund
	}
	return t.Item + "=" + t.Code
}

var probeItems = map[string]ProbeTrigger{
	"occupation": {"54", "1", "P54_SOURCE_EARNING_INCOME", "", ""},
	"nominee":    {"54", "3", "P54_NOMINEE", "", ""},
	"zakat":      {"54", "4", "P54_ZAKAT_STATUS", "", ""},
	"fatca":      {"55", "1", "P55_USA_PERSON", "", ""},
}

// ParseProbeTrigger reads "occupation:P013", "zakat:6", "fatca:Y", "nominee:BROTHER".
func ParseProbeTrigger(raw string) (ProbeTrigger, error) {
	name, code, ok := strings.Cut(strings.TrimSpace(raw), ":")
	code, fund, withFund := strings.Cut(code, "+")
	t, known := probeItems[name]
	if withFund && (name != "occupation" || !regexp.MustCompile(`^[A-Z0-9_ ]{1,20}$`).MatchString(fund)) {
		return t, fmt.Errorf("trigger %q: only an occupation takes +<fund provider code>", raw)
	}
	t.Fund = fund
	if !ok || !known || !regexp.MustCompile(`^[A-Z0-9_ ]{1,20}$`).MatchString(code) {
		return t, fmt.Errorf("trigger %q is not occupation|nominee|zakat|fatca:<CDC code>", raw)
	}
	t.Code = code
	return t, nil
}

type probeItem struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Visible  bool   `json:"visible"`
	Readonly bool   `json:"readonly"`
	Required bool   `json:"required"`
}
type probeBaseline map[string]map[string]probeItem // "54.1" -> item -> reading

// ProbeDoc is one page 56 row, structure only.
type ProbeDoc struct {
	Page     string `json:"page"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
	Uploaded bool   `json:"uploaded"`
}

// ProbeHubState is page 56: its rows and the forward button.
type ProbeHubState struct {
	Docs            []ProbeDoc `json:"docs"`
	ForwardFound    bool       `json:"forward_found"`
	ForwardDisabled bool       `json:"forward_disabled"`
	Sections        []string   `json:"sections,omitempty"`
}

// ProbeField is one item in a report.
type ProbeField struct {
	ID, Kind string
	Visible  bool
	Required bool
	Readonly bool
	Filled   bool
	Code     string   `json:",omitempty"` // CDC's own code, only for the items probed
	Options  []string `json:",omitempty"`
}

// ProbeReport is one run.
type ProbeReport struct {
	Account     string                         `json:"account"`
	Type        string                         `json:"type"`
	At          time.Time                      `json:"at"`
	Page50      string                         `json:"page50,omitempty"`
	Page50After string                         `json:"page50_after,omitempty"`
	Home        string                         `json:"home,omitempty"`
	Hub         *ProbeHubState                 `json:"hub,omitempty"`
	Pages       map[string][]ProbeField        `json:"pages,omitempty"`
	Peeks       map[string][]string            `json:"peeks,omitempty"`   // trigger -> changes, nothing saved
	Saved       map[string]*ProbeHubState      `json:"saved,omitempty"`   // trigger -> page 56 after the draft
	Changed     map[string]map[string][]string `json:"changed,omitempty"` // trigger -> step -> changes
	// After: every form step read after the trigger's draft, before its restore
	// (trigger -> step -> fields), as masked as Pages. Refused: triggers whose draft
	// CDC refused. Drift: where what CDC asked after a draft differs from the map
	// (draft_probe_drift.go).
	After    map[string]map[string][]ProbeField `json:"after,omitempty"`
	Refused  []string                           `json:"refused,omitempty"`
	Drift    []ProbeDrift                       `json:"drift,omitempty"`
	Extra    map[string]json.RawMessage         `json:"extra,omitempty"`
	Restored string                             `json:"restored,omitempty"`
	Notes    []string                           `json:"notes,omitempty"`
	Blocked  []string                           `json:"blocked,omitempty"`
}

func (r *ProbeReport) note(f string, a ...any) { r.Notes = append(r.Notes, fmt.Sprintf(f, a...)) }

var reProbeCode = regexp.MustCompile(`^(Y|N|[A-Z]{0,2}\d{1,3}|[A-Z]{3,20})$`)
var probeCodeItems = map[string]bool{"P54_SOURCE_EARNING_INCOME": true, "P54_ZAKAT_STATUS": true, "P55_USA_PERSON": true, "P54_NOMINEE": true, "P54_GROSS_ANNUAL_INCOME": true, "P54_FUND_PROVIDER": true}

func probeFields(items []cgp.PageSchemaItem) []ProbeField {
	out := []ProbeField{}
	for _, it := range items {
		f := ProbeField{ID: it.ID, Kind: it.Kind, Visible: it.Visible, Required: it.Required, Readonly: it.Readonly, Filled: strings.TrimSpace(it.Value) != ""}
		if probeCodeItems[it.ID] {
			if reProbeCode.MatchString(it.Value) {
				f.Code = it.Value
			}
			for _, o := range it.Options {
				f.Options = append(f.Options, o.Code+"="+o.Label)
			}
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].ID < out[k].ID })
	return out
}

func probeReading(items []cgp.PageSchemaItem) map[string]probeItem {
	m := map[string]probeItem{}
	for _, it := range items {
		m[it.ID] = probeItem{Kind: it.Kind, Value: it.Value, Visible: it.Visible, Readonly: it.Readonly, Required: it.Required}
	}
	return m
}

// probeDiff names what differs, never a value.
func probeDiff(before, after map[string]probeItem) []string {
	ids := map[string]bool{}
	for id := range before {
		ids[id] = true
	}
	for id := range after {
		ids[id] = true
	}
	out := []string{}
	for id := range ids {
		b, inB := before[id]
		a, inA := after[id]
		switch {
		case !inB:
			out = append(out, fmt.Sprintf("%s: added (%s, shown %v, required %v)", id, a.Kind, a.Visible, a.Required))
		case !inA:
			out = append(out, id+": gone")
		default:
			var c []string
			if b.Visible != a.Visible {
				c = append(c, fmt.Sprintf("shown %v->%v", b.Visible, a.Visible))
			}
			if b.Required != a.Required {
				c = append(c, fmt.Sprintf("required %v->%v", b.Required, a.Required))
			}
			if b.Readonly != a.Readonly {
				c = append(c, fmt.Sprintf("locked %v->%v", b.Readonly, a.Readonly))
			}
			if b.Value != a.Value {
				c = append(c, fmt.Sprintf("value changed (filled %v->%v)", b.Value != "", a.Value != ""))
			}
			if len(c) > 0 {
				out = append(out, id+": "+strings.Join(c, ", "))
			}
		}
	}
	sort.Strings(out)
	return out
}

// probeDifferent is the items whose stored answer differs (what a restore must settle).
// A display-only item is CDC's, and is compared too.
func probeDifferent(before, after map[string]probeItem) []string {
	var out []string
	for id, b := range before {
		if a, ok := after[id]; (ok && a.Value != b.Value) || (!ok && b.Value != "") {
			out = append(out, id)
		}
	}
	for id, a := range after {
		if _, ok := before[id]; !ok && a.Value != "" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// restoreItems: every answer the person could give on this step as it was, plus a blank
// where the probe left something. Locked and display-only items are CDC's, never sent.
func restoreItems(before, now map[string]probeItem) map[string]string {
	items := map[string]string{}
	for id, b := range before {
		// Locked then and now is CDC's. Locked only then (the fund provider, under
		// another occupation) is still the probe's own to put back.
		if n, ok := now[id]; b.Kind == "display" || (b.Readonly && (!ok || n.Readonly)) {
			continue
		}
		if b.Value != "" || now[id].Value != "" {
			items[id] = b.Value
		}
	}
	for id, a := range now {
		if _, ok := before[id]; !ok && a.Value != "" && a.Kind != "display" && !a.Readonly {
			items[id] = ""
		}
	}
	return items
}

// ---- the sealed pending record ----------------------------------------------

type probePending struct {
	Sealed string    `json:"sealed,omitempty"`
	At     time.Time `json:"at"`
	Steps  []string  `json:"steps,omitempty"`
}

func probeKey(fp string) string { return "draft_probe_pending:" + fp }
func probeAAD(fp string) []byte { return []byte("draft_probe\x00" + fp) }

func savePending(ctx context.Context, st store.Store, sealer store.DocumentSealer, fp string, b probeBaseline, steps []string) error {
	repo, ok := st.(store.ManagedRepository)
	if !ok || sealer == nil {
		return errors.New("the probe needs the database and the vault key")
	}
	raw, _ := json.Marshal(b)
	sealed, err := sealer.Seal(ctx, probeAAD(fp), raw)
	if err != nil {
		return errors.New("the old answers could not be sealed")
	}
	return repo.ManagedUpdate(ctx, probeKey(fp), func(r *json.RawMessage) error {
		var p probePending
		if json.Unmarshal(*r, &p) == nil && p.Sealed != "" {
			return errProbePending
		}
		*r, _ = json.Marshal(probePending{Sealed: base64.StdEncoding.EncodeToString(sealed), At: time.Now().UTC(), Steps: steps})
		return nil
	})
}

func loadPending(ctx context.Context, st store.Store, sealer store.DocumentSealer, fp string) (probeBaseline, []string, error) {
	return loadPendingAt(ctx, st, sealer, probeKey(fp), fp)
}

// loadPendingAt opens the sealed copy kept under key.
func loadPendingAt(ctx context.Context, st store.Store, sealer store.DocumentSealer, key, fp string) (probeBaseline, []string, error) {
	repo, ok := st.(store.ManagedRepository)
	if !ok || sealer == nil {
		return nil, nil, errors.New("the probe needs the database and the vault key")
	}
	var p probePending
	if err := repo.ManagedUpdate(ctx, key, func(r *json.RawMessage) error { return json.Unmarshal(*r, &p) }); err != nil {
		return nil, nil, err
	}
	if p.Sealed == "" {
		return nil, nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(p.Sealed)
	if err != nil {
		return nil, nil, errors.New("the pending record is unreadable")
	}
	plain, err := sealer.Open(ctx, probeAAD(fp), raw)
	if err != nil {
		return nil, nil, errors.New("the pending record does not open with this key")
	}
	var b probeBaseline
	if err := json.Unmarshal(plain, &b); err != nil {
		return nil, nil, errors.New("the pending record is unreadable")
	}
	return b, p.Steps, nil
}

func clearPending(ctx context.Context, st store.Store, fp string) error {
	repo, ok := st.(store.ManagedRepository)
	if !ok {
		return errors.New("no database")
	}
	return repo.ManagedUpdate(ctx, probeKey(fp), func(r *json.RawMessage) error { *r = json.RawMessage(`{}`); return nil })
}

// ---- on CDC ------------------------------------------------------------------

// probeCDC is what the probe does on CDC, so its rules are tested without CDC.
type probeCDC interface {
	Read(ctx context.Context, step string, set map[string]string) ([]cgp.PageSchemaItem, error)
	Draft(ctx context.Context, step string, items map[string]string, fire ...string) error
	Hub(ctx context.Context) (*ProbeHubState, error)
	Locked(ctx context.Context) (bool, error)
}

type liveProbe struct {
	s              *liveBrowserSession
	cnic, instance string
}

// left is what remains of the browser's window (testSignInFor's life).
func (l liveProbe) left() (time.Duration, bool) {
	dl, ok := l.s.ctx.Deadline()
	if !ok {
		return 0, false
	}
	return time.Until(dl), true
}

func (l liveProbe) at(step string) (page, sub, path, prefix string, err error) {
	for _, p := range probeSteps {
		if p.Page+"."+p.Step == step {
			return p.Page, p.Step, p.Path, p.Prefix, nil
		}
	}
	return "", "", "", "", errors.New("unknown step")
}

func (l liveProbe) Read(ctx context.Context, step string, set map[string]string) ([]cgp.PageSchemaItem, error) {
	page, sub, path, prefix, err := l.at(step)
	if err != nil {
		return nil, err
	}
	// CDC fills and shows some items by its own requests after the page is up: a
	// reading taken before them would be a wrong baseline, so they are waited for.
	pageURL := cgp.AdvanceURL("", path, prefix, l.cnic, l.instance, sub)
	var items []cgp.PageSchemaItem
	if len(set) > 0 {
		items, err = l.s.ReadPageSchema(ctx, pageURL, "P"+page+"_", set)
	} else if _, err = l.s.navigateForPress(ctx, pageURL); err == nil {
		l.s.awaitIdle(ctx)
		items, err = l.s.ReadCurrentPageSchema(ctx, "P"+page+"_")
	}
	if err != nil {
		return nil, fmt.Errorf("page %s unavailable", step)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("page %s came back empty", step)
	}
	return items, nil
}

func (l liveProbe) Draft(ctx context.Context, step string, items map[string]string, fire ...string) error {
	page, sub, path, prefix, err := l.at(step)
	if err != nil {
		return err
	}
	if _, err := cgp.SaveDraftExact(ctx, l.s, cgp.AdvanceURL("", path, prefix, l.cnic, l.instance, sub), page, sub, items, fire...); err != nil {
		return errors.New(draftRefusal(err))
	}
	return nil
}

func (l liveProbe) Hub(ctx context.Context) (*ProbeHubState, error) {
	body, err := l.s.Get(ctx, cgp.HubPath+"?session="+l.instance)
	if err != nil {
		return nil, errors.New("page 56 unavailable")
	}
	return hubState(body)
}

func hubState(body string) (*ProbeHubState, error) {
	if cgp.ReadItems(body, []string{"pFlowStepId"})["pFlowStepId"] != "56" {
		return nil, errors.New("page 56 did not open")
	}
	h := &ProbeHubState{}
	for _, r := range cgp.ParseDocumentRows(body) {
		h.Docs = append(h.Docs, ProbeDoc{Page: r.PageID, Label: r.Label, Required: r.Required, Uploaded: r.Uploaded})
	}
	if len(h.Docs) == 0 {
		return nil, errors.New("page 56 lists no documents")
	}
	h.ForwardFound, h.ForwardDisabled = cgp.HubForwardState(body)
	for _, sec := range cgp.ParseHubSections(body) {
		h.Sections = append(h.Sections, fmt.Sprintf("%s (%s): disabled %v", sec.Label, sec.Route, sec.Disabled))
	}
	return h, nil
}

func (l liveProbe) Locked(ctx context.Context) (bool, error) {
	body, err := l.s.Get(ctx, cgp.HomeURL(l.instance))
	if err != nil {
		return true, errors.New("home unavailable")
	}
	st, err := cgp.ParseHome(body, "")
	if err != nil {
		return true, errors.New("home not understood")
	}
	return st.LockedForTests(), nil
}

// ---- the rules -----------------------------------------------------------------

func probeReadAll(ctx context.Context, c probeCDC) (probeBaseline, map[string][]ProbeField, error) {
	b, rep := probeBaseline{}, map[string][]ProbeField{}
	for _, p := range probeSteps {
		k := p.Page + "." + p.Step
		items, err := c.Read(ctx, k, nil)
		if err != nil {
			return nil, nil, err
		}
		b[k], rep[k] = probeReading(items), probeFields(items)
	}
	return b, rep, nil
}

// probeRestore puts back every step in steps and reads it. Two passes: the second lets
// the changed answer's own action run first. It returns what still differs.
func probeRestore(ctx context.Context, c probeCDC, base probeBaseline, steps []string) ([]string, error) {
	left := []string{}
	for _, k := range steps {
		before := base[k]
		for pass := 0; ; pass++ {
			items, err := c.Read(ctx, k, nil)
			if err != nil {
				return nil, err
			}
			now := probeReading(items)
			diff := probeDifferent(before, now)
			if len(diff) == 0 {
				break
			}
			if pass == 2 {
				for _, id := range diff {
					left = append(left, k+" "+id)
				}
				break
			}
			var fire []string
			if pass == 1 {
				for _, t := range probeItems {
					if t.key() == k && before[t.Item].Value != "" {
						fire = append(fire, t.Item)
					}
				}
			}
			if err := c.Draft(ctx, k, restoreItems(before, now), fire...); err != nil {
				return nil, fmt.Errorf("restore of %s refused: %v", k, err)
			}
		}
	}
	return left, nil
}

// runProbe saves each trigger, reads, and restores before the next one.
func runProbe(ctx context.Context, st store.Store, sealer store.DocumentSealer, c probeCDC, last4, fp string, triggers []ProbeTrigger, rep *ProbeReport) (err error) {
	if pending, _, e := loadPending(ctx, st, sealer, fp); e != nil {
		return e
	} else if pending != nil {
		return fmt.Errorf("%w: run the restore first", errProbePending)
	}
	for _, t := range triggers {
		if t.Item == "P54_ZAKAT_STATUS" && probeNoZakat[last4] {
			return errors.New("zakat is not probed on this account: it can disable Submit Asset Class (#317); ask the owner")
		}
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing saved")
	}
	base, pages, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	rep.Pages = pages
	if rep.Hub, err = c.Hub(ctx); err != nil {
		return err
	}
	rep.Saved, rep.Changed = map[string]*ProbeHubState{}, map[string]map[string][]string{}
	rep.After = map[string]map[string][]ProbeField{}
	// What each draft made CDC ask, against the map (draft_probe_drift.go): also for the
	// triggers before a stop, which were each restored.
	defer func() { rep.Drift = probeDrift(cdcmap.Baseline(), rep, triggers) }()
	for _, t := range triggers {
		name := t.name()
		if base[t.key()][t.Item].Value == t.Code {
			rep.note("%s is the answer already saved; not sent", name)
			continue
		}
		if w, ok := c.(probeWindow); ok {
			if left, ok := w.left(); ok && left < probeDraftReserve {
				rep.note("stopped before %s: %s left in the browser, too little to put a draft back", name, left.Round(time.Second))
				return fmt.Errorf("%s: %w", name, errProbeOutOfTime)
			}
		}
		if e := probeOne(ctx, st, sealer, c, fp, base, t, name, rep); e != nil {
			return fmt.Errorf("%s: %w", name, e)
		}
		// The forward button closed by a save and not opened by the restore stops the run.
		after, e := c.Hub(ctx)
		if e != nil {
			return e
		}
		if after.ForwardFound && after.ForwardDisabled && !rep.Hub.ForwardDisabled {
			rep.note("after %s and its restore, Submit Asset Class is disabled (it was enabled)", name)
			if ProbeContinueClosed() && !probeAutomatedRun(ctx) { // never unattended
				continue
			}
			return errProbeHubClosed
		}
		if d := docDiff(rep.Hub, after); len(d) > 0 {
			rep.note("page 56 after restoring %s differs: %s", name, strings.Join(d, "; "))
		}
	}
	return nil
}

func probeOne(ctx context.Context, st store.Store, sealer store.DocumentSealer, c probeCDC, fp string, base probeBaseline, t ProbeTrigger, name string, rep *ProbeReport) (err error) {
	if err := savePending(ctx, st, sealer, fp, base, []string{t.key()}); err != nil {
		return err
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		if e := probeFinish(rctx, st, c, fp, base, []string{t.key()}, rep); e != nil {
			err = errors.Join(err, e)
		}
	}()
	// The fund provider is locked until its occupation is saved (9899, 2026-12-03: sent
	// together, CDC kept it blank), so it goes in a second draft.
	first := t
	first.Fund = ""
	drafts := []map[string]string{first.items()}
	if t.Fund != "" {
		drafts = append(drafts, t.items())
	}
	for _, d := range drafts {
		if e := c.Draft(ctx, t.key(), d); e != nil {
			rep.note("%s: draft refused: %s", name, e)
			rep.Refused = append(rep.Refused, name)
			return nil // CDC's answer is the finding; the restore still runs
		}
	}
	if rep.Saved[name], err = c.Hub(ctx); err != nil {
		return err
	}
	now, fields, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	if rep.After != nil {
		rep.After[name] = fields
	}
	rep.Changed[name] = map[string][]string{}
	for k := range base {
		if d := probeDiff(base[k], now[k]); len(d) > 0 {
			rep.Changed[name][k] = d
		}
	}
	return nil
}

// probeFinish restores, reads back every form page, and clears the record only if all agree.
// A failed restore or read-back is tried again, probeRestoreTries in all, probeRestoreWait
// apart, while the context lasts (first live run, 2026-12-08 09:32 PKT: the laptop's network
// changed during the reads after a draft; the restore failed at once, the name not resolving,
// and -mode restore put the draft back two minutes later). probeRestore reads before it sends,
// so a second try sends only what is still different; a read-back sends nothing.
var (
	probeRestoreTries = 4
	probeRestoreWait  = 30 * time.Second
)

func probeFinish(ctx context.Context, st store.Store, c probeCDC, fp string, base probeBaseline, steps []string, rep *ProbeReport) error {
	var (
		left []string
		now  probeBaseline
		err  error
	)
	for try := 1; ; try++ {
		if left, err = probeRestore(ctx, c, base, steps); err != nil {
			rep.Restored, err = "failed", fmt.Errorf("%w: %v", errProbeNotRestored, err)
		} else if now, _, err = probeReadAll(ctx, c); err != nil {
			rep.Restored, err = "not checked", fmt.Errorf("%w: %v", errProbeNotChecked, err)
		} else {
			break
		}
		if try >= probeRestoreTries || ctx.Err() != nil {
			return err
		}
		rep.note("restore try %d of %d: %v; again in %s", try, probeRestoreTries, err, probeRestoreWait)
		cgp.SleepCtx(ctx, probeRestoreWait)
	}
	for k := range base {
		for _, id := range probeDifferent(base[k], now[k]) {
			left = append(left, k+" "+id)
		}
	}
	if len(left) > 0 {
		rep.Restored = "differs"
		rep.note("still different after the restore: %s", strings.Join(left, ", "))
		return fmt.Errorf("%w: %s", errProbeNotRestored, strings.Join(left, ", "))
	}
	rep.Restored = "equal"
	return clearPending(ctx, st, fp)
}

func docDiff(a, b *ProbeHubState) []string {
	m := map[string]ProbeDoc{}
	for _, d := range a.Docs {
		m[d.Page+" "+d.Label] = d
	}
	var out []string
	for _, d := range b.Docs {
		old, ok := m[d.Page+" "+d.Label]
		if !ok {
			out = append(out, fmt.Sprintf("+%s %s (required %v)", d.Page, d.Label, d.Required))
		} else if old != d {
			out = append(out, fmt.Sprintf("~%s %s (required %v->%v, uploaded %v->%v)", d.Page, d.Label, old.Required, d.Required, old.Uploaded, d.Uploaded))
		}
		delete(m, d.Page+" "+d.Label)
	}
	for _, d := range m {
		out = append(out, fmt.Sprintf("-%s %s (required %v)", d.Page, d.Label, d.Required))
	}
	sort.Strings(out)
	return out
}

// ---- running it ------------------------------------------------------------------

func probeIdentity(ctx context.Context, rc RuntimeConfig, idsPath, last4 string) (walkIdentity, []string, error) {
	types, ok := probeAccounts[last4]
	if !ok {
		return walkIdentity{}, nil, errors.New("only 2009 and 9899 can be probed")
	}
	ids, err := walkIdentities(ctx, rc, idsPath)
	if err != nil {
		return walkIdentity{}, nil, err
	}
	var found []walkIdentity
	for _, id := range ids {
		if lastFour(id.CNIC) == last4 {
			found = append(found, id)
		}
	}
	if len(found) != 1 {
		return walkIdentity{}, nil, fmt.Errorf("%d test accounts end in %s, want one", len(found), last4)
	}
	return found[0], types, nil
}

// DraftProbe runs one mode on one account: read (every POST refused), peek (answers
// changed on the page, nothing sent), probe (drafts, each restored) or restore.
func DraftProbe(ctx context.Context, rc RuntimeConfig, idsPath, last4, mode string, triggers []ProbeTrigger) (rep *ProbeReport, err error) {
	rep = &ProbeReport{Account: last4, At: time.Now().UTC()}
	// Off, but for the worker's start putting back a kept copy (restore only; an
	// unattended run, so 2009 only, below).
	if !ProbeEnabled() && (mode != "restore" || !startupRestore(ctx)) {
		return rep, errors.New("off: set KYC_CDC_DRAFT_PROBE=on")
	}
	if err := probeAutomatedRefusal(last4, mode); err != nil {
		return rep, err
	}
	// The weekly run (draft_probe_weekly.go) is automated whatever the environment says.
	if probeAutomatedRun(ctx) {
		if err := automatedRefusal(last4, mode); err != nil {
			return rep, err
		}
	}
	id, types, err := probeIdentity(ctx, rc, idsPath, last4)
	if err != nil {
		return rep, err
	}
	life := 10 * time.Minute
	if mode == "probe" {
		life = probeBrowserLife
	}
	s, browser, home, instance, done, err := testSignInFor(ctx, rc, id, "cdc-draft-probe", life)
	defer done()
	if err != nil {
		return rep, err
	}
	defer func() {
		s.mu.Lock()
		rep.Blocked = append([]string(nil), s.blocked...)
		s.mu.Unlock()
	}()
	switch mode {
	case "read", "snapshot", "affidavit", "page85", "sim-owner":
		if err := s.enableReadOnly(browser); err != nil {
			return rep, errors.New("read-only protection unavailable")
		}
	case "peek":
		if err := s.setGuard(browser, submitGuard{}); err != nil {
			return rep, errors.New("guard unavailable")
		}
	case "probe", "restore", "reopen", "religion", "to-sahulat", "to-normal", "issue-date", "liveness-press", "sms", "open-form", "fix-form", "page52":
		if err := s.setGuard(browser, draftGuard); err != nil {
			return rep, errors.New("guard unavailable")
		}
	default:
		return rep, errors.New("mode is read, snapshot, peek, probe, restore, reopen or religion")
	}
	st, err := cgp.ParseHome(home, "")
	if err != nil {
		return rep, errors.New("home not understood")
	}
	rep.Type = strings.ToUpper(st.AccountType)
	words, verdict := homeStatusWords(st)
	rep.Home = verdict + ": " + words
	okType := false
	for _, t := range types {
		okType = okType || t == rep.Type
	}
	if !okType {
		return rep, fmt.Errorf("home shows account type %q, want one of %v", rep.Type, types)
	}
	if err := testDraftsAllowed(st); err != nil {
		return rep, err
	}
	cnic, fp := cgp.Digits(id.CNIC), store.TestIdentityFingerprint(id.CNIC)
	c := liveProbe{s: s, cnic: cnic, instance: instance}
	idc := cgp.IdentityContext{CNIC: cnic, Instance: instance, AccountType: rep.Type}
	rep.Page50 = page50Words(ctx, s, idc)
	switch mode {
	case "read":
		if _, rep.Pages, err = probeReadAll(ctx, c); err != nil {
			return rep, err
		}
		if rep.Hub, err = c.Hub(ctx); err != nil {
			return rep, err
		}
		rep.Extra = map[string]json.RawMessage{}
		if items, e := c.Read(ctx, "52.1", nil); e == nil {
			if html, e := s.Get(ctx, idc.WithStep(cgp.StepBiometric).URL()); e == nil {
				d52, d50 := probeReading(items)["P52_UIN_DATE_OF_ISSUANCE"].Value, cgp.ParseIdentityState(html).IssueDate
				rep.note("issue date: 52.1 filled %v, page 50 filled %v, the same %v", d52 != "", d50 != "", d52 != "" && cgp.ToCGPDate(d52) == cgp.ToCGPDate(d50))
			}
		}
		for _, step := range []string{cgp.StepBiometric, cgp.StepEmail, cgp.StepMobile, cgp.StepIBAN} {
			if _, err := s.Get(ctx, idc.WithStep(step).URL()); err != nil {
				return rep, errors.New("page 50." + step + " did not open")
			}
			var out string
			if err := chromedp.Run(browser, chromex.Evaluate(probeMobileJS, &out)); err == nil {
				out = regexp.MustCompile(`\d{5,}`).ReplaceAllString(out, "#")
				out = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`).ReplaceAllString(out, "<email>")
				if json.Valid([]byte(out)) {
					rep.Extra["50."+step] = json.RawMessage(out)
				}
			}
		}
	case "snapshot":
		// Keeps what CDC holds now, sealed, with the triggers' answers as the ones to put
		// back: the repair of a change made outside a probe. Read only.
		base, pages, e := probeReadAll(ctx, c)
		if e != nil {
			return rep, e
		}
		rep.Pages = pages
		var steps []string
		for _, t := range triggers {
			it, ok := base[t.key()][t.Item]
			if !ok {
				return rep, errors.New(t.Item + " is not on the page")
			}
			it.Value = t.Code
			base[t.key()][t.Item] = it
			steps = append(steps, t.key())
		}
		if len(steps) == 0 {
			return rep, errors.New("name the answers to put back")
		}
		if e := savePending(ctx, rc.Store, rc.TestAccountSealer, fp, base, steps); e != nil {
			return rep, e
		}
	case "sim-owner":
		// #498: what 50.3 shows for each SIM owner, chosen on the page in the read-only tab
		// (every send refused, the number never touched, no button pressed).
		for _, owner := range []string{"Self", "Business", "Father"} {
			if _, e := s.navigateForPress(ctx, idc.WithStep(cgp.StepMobile).URL()); e != nil {
				return rep, errors.New("50.3 unavailable")
			}
			s.awaitIdle(ctx)
			var missing []string
			if e := chromedp.Run(browser, chromex.Evaluate(fillJS(fillLiveFn, [][2]string{{"P50_BELONG_TO", owner}}), &missing)); e != nil || len(missing) > 0 {
				return rep, errors.New("50.3 offers no owner to choose")
			}
			cgp.SleepCtx(ctx, 3*time.Second)
			var out string
			_ = chromedp.Run(browser, chromex.Evaluate(`(function(){function v(e){return !!(e&&(e.offsetParent||e.getClientRects().length))}
return ['P50_DECLARATION','P50_RELATIVE_CNIC','P50_RELATIVE_NAME_COMPANY_NAME','P50_DECL_LABEL','P50_SMS_OTP'].map(function(n){var e=document.getElementById(n),c=document.getElementById(n+'_CONTAINER');if(!e)return n+' absent';return n+(v(e)||v(c)?' shown':' hidden')+(e.type==='checkbox'?(e.checked?' ticked':' unticked'):(e.value?' filled':' blank'))+(e.disabled?' disabled':'')+((c&&c.className.indexOf('is-required')>=0)||e.required?' required':'')}).join('; ')+' | owner='+(document.getElementById('P50_BELONG_TO')||{}).value+' | buttons '+[].slice.call(document.querySelectorAll('button')).filter(v).map(function(b){return (b.innerText||'').trim()}).filter(function(t){return /otp|verify|next|proceed/i.test(t)}).join(',')})()`, &out))
			rep.note("%s: %s", owner, out)
		}
	case "page85":
		// Where Proceed_Liveness leads, opened by a plain GET in the read-only tab.
		if _, e := s.Get(ctx, "/cdc/cgp/r/centralized-gateway-portal/identity-verification?session="+instance); e != nil {
			return rep, errors.New("page 85 unavailable")
		}
		s.awaitIdle(ctx)
		var out string
		if e := chromedp.Run(browser, chromex.Evaluate(`(function(){function t(x,n){return String(x==null?'':x).replace(/\s+/g,' ').trim().slice(0,n)}
function vis(e){return !!(e.offsetParent||e.getClientRects().length)}
return JSON.stringify({page:(document.getElementById('pFlowStepId')||{}).value||'',path:location.pathname,title:document.title,text:t(document.body.innerText,2500),
buttons:[].slice.call(document.querySelectorAll('button,a.t-Button,input[type=button]')).filter(vis).map(function(b){return t(b.innerText||b.value,50)+' | '+t(b.getAttribute('onclick'),120)}),
items:[].slice.call(document.querySelectorAll('[id^="P85_"]')).filter(function(e){return 'value' in e}).map(function(e){return e.id+' '+(e.type||'')+(vis(e)?' shown':' hidden')+(e.value?' filled':' blank')}),
images:[].slice.call(document.querySelectorAll('img,canvas,iframe,video')).filter(vis).map(function(e){return e.tagName+' '+t((e.getAttribute('src')||'').split('?')[0].replace(/^data:.*/,'data'),80)+' '+t(e.alt,60)}),
links:[].slice.call(document.querySelectorAll('a')).filter(vis).map(function(a){return t(a.innerText,40)+' -> '+t((a.getAttribute('href')||'').split('?')[0],90)}).slice(0,25)})})()`, &out)); e != nil || !json.Valid([]byte(out)) {
			return rep, errors.New("page 85 not read")
		}
		out = regexp.MustCompile(`\d{4,}`).ReplaceAllString(out, "#")
		out = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`).ReplaceAllString(out, "<email>")
		if json.Valid([]byte(out)) {
			rep.Extra = map[string]json.RawMessage{"85": json.RawMessage(out)}
		}
		// The button pressed where every send is refused: what it tries, and where it goes.
		var what string
		_ = chromedp.Run(browser, chromex.Evaluate(`(function(){var b=[].slice.call(document.querySelectorAll('button,a.t-Button')).filter(function(x){return (x.innerText||'').trim()==='Proceed for Next Verification Step'});if(b.length!==1)return 'found '+b.length;window.__sub=[];var r=window.apex&&apex.submit;if(r){var o=apex.submit;apex.submit=function(a){window.__sub.push(typeof a==='string'?a:String((a&&a.request)||''));return o.apply(apex,arguments)}}
var h=b[0].outerHTML.replace(/[0-9]{5,}/g,'#').replace(/(session|cs)=[^&"' ]+/g,'$1=x').slice(0,400);b[0].click();return h})()`, &what))
		cgp.SleepCtx(ctx, 3*time.Second)
		var subs, path string
		_ = chromedp.Run(browser, chromex.Evaluate(`JSON.stringify(window.__sub||null)`, &subs), chromex.Evaluate(`location.pathname`, &path))
		rep.note("button: %s", what)
		rep.note("pressed with sends refused: submit requests %s, now on %s", subs, path)
	case "affidavit":
		// Where CDC holds the religion: 54.4's box and the affidavit dialog (146), opened
		// by a plain GET in the read-only tab. Filled or blank only, never the value.
		u := cgp.AdvanceURL("", cgp.ZakatPage, "p54", cnic, instance, "4")
		body, e := s.Get(ctx, u)
		if e != nil {
			return rep, errors.New("54.4 unavailable")
		}
		filled := func(html, id string) bool {
			return strings.TrimSpace(cgp.ReadItems(html, []string{id})[id]) != ""
		}
		rep.note("54.4: religion filled %v", filled(body, "P54_ZAKAT_RELIGION"))
		// CDC's own rules on the zakat items and the link, structure only.
		var rules string
		if err := chromedp.Run(browser, chromex.Evaluate(`(function(){var o={};
try{o.rules=apex.da.gEventList.filter(function(e){return /ZAKAT|RELIGION/.test(JSON.stringify(e))}).map(function(e){return {trig:e.triggeringElement,ev:e.bindEventType,cond:e.triggeringConditionType,expr:e.triggeringExpression,acts:(e.actionList||[]).map(function(a){return {act:a.action,when:a.eventResult,onload:a.executeOnPageInit,items:a.attribute01,ret:a.attribute02,aff:a.affectedElements,ajax:!!a.ajaxIdentifier,js:a.javascriptFunction?String(a.javascriptFunction).slice(0,400):''}})}})}catch(x){o.rules=String(x)}
o.items=[].slice.call(document.querySelectorAll('[id^="P54_ZAKAT"]')).filter(function(e){return 'value' in e}).map(function(e){return e.id+' '+e.type+(e.value?' filled':' blank')+(e.disabled?' disabled':'')+(e.readOnly?' readonly':'')+(e.getAttribute('onchange')?' onchange='+e.getAttribute('onchange').slice(0,200):'')});
o.links=[].slice.call(document.querySelectorAll('a')).filter(function(a){return /affidavit|here/i.test(a.outerHTML)}).map(function(a){return a.outerHTML.replace(/[0-9]{5,}/g,'#').replace(/(cs|Cs)=[-A-Za-z0-9_]+/g,'$1=x').slice(0,700)}).slice(0,4);
return JSON.stringify(o)})()`, &rules)); err == nil && json.Valid([]byte(rules)) {
			rep.Extra = map[string]json.RawMessage{"54.4": json.RawMessage(rules)}
		} else {
			rep.note("54.4 rules not read: %v, %d characters", err, len(rules))
		}
		d := cgp.AffidavitDialogURL(body)
		rep.note("affidavit link offered %v", d != "")
		if d != "" {
			dbody, e := s.Get(ctx, d)
			if e != nil {
				return rep, errors.New("146 unavailable")
			}
			rep.note("opened page %s: religion filled %v, Submit button drawn %v", cgp.ReadItems(dbody, []string{"pFlowStepId"})["pFlowStepId"], filled(dbody, "P146_RELIGION"), strings.Contains(dbody, "request:'Submit'") || strings.Contains(dbody, ">Submit<"))
			var ids string
			_ = chromedp.Run(browser, chromex.Evaluate(`JSON.stringify([].slice.call(document.querySelectorAll('[id^="P146_"]')).filter(function(e){return 'value' in e}).map(function(e){return e.id+' '+e.type+' '+(String(e.value||'')?'filled':'blank')+(e.readOnly||e.disabled?' locked':'')}))`, &ids))
			rep.note("146 items: %s", ids)
			if want := strings.ToLower(strings.TrimSpace(os.Getenv("KYC_PROBE_RELIGION"))); want != "" {
				var text string
				_ = chromedp.Run(browser, chromex.Evaluate(`document.body.innerText`, &text))
				at := strings.Index(strings.ToLower(text), "religion")
				rep.note("the owner's word: on 54.4 %v, in 146's html %v, in 146's shown text %v; the text mentions religion %v, %d characters shown", strings.Contains(strings.ToLower(body), want), strings.Contains(strings.ToLower(dbody), want), strings.Contains(strings.ToLower(text), want), at >= 0, len(text))
				// The affidavit's own words, names and numbers masked.
				for _, l := range regexp.MustCompile(`[^.
]*(?i:religio|muslim|faith)[^.
]*`).FindAllString(text, 6) {
					l = regexp.MustCompile(`\d{3,}`).ReplaceAllString(l, "#")
					for id, v := range cgp.ReadItems(dbody, []string{"P146_FULL_NAME", "P146_FATHER_HUSBAND_NAME", "P146_CURRENT_ADDRESS"}) {
						if v != "" {
							l = strings.ReplaceAll(l, v, "<"+id+">")
						}
					}
					rep.note("146 line: %s", strings.TrimSpace(truncateRunes(l, 300)))
				}
			}
		}
	case "peek":
		rep.Peeks = map[string][]string{}
		plain := map[string]map[string]probeItem{}
		for _, t := range triggers {
			if plain[t.key()] == nil {
				items, err := c.Read(ctx, t.key(), nil)
				if err != nil {
					return rep, err
				}
				plain[t.key()] = probeReading(items)
			}
			items, err := c.Read(ctx, t.key(), map[string]string{t.Item: t.Code})
			if err != nil {
				return rep, err
			}
			rep.Peeks[t.Item+"="+t.Code] = probeDiff(plain[t.key()], probeReading(items))
		}
	case "probe":
		err = runProbe(ctx, rc.Store, rc.TestAccountSealer, c, last4, fp, triggers, rep)
	case "religion":
		err = probeReligion(ctx, rc, s, c, cnic, instance, last4, fp, rep)
	case "to-sahulat":
		err = probeSwitch(ctx, rc, s, c, idc, cnic, instance, last4, fp, cgp.AccountNormal, cgp.AccountAsaan, rep)
	case "to-normal":
		err = probeSwitch(ctx, rc, s, c, idc, cnic, instance, last4, fp, cgp.AccountAsaan, cgp.AccountNormal, rep)
	case "issue-date":
		err = probeIssueDate(ctx, s, c, idc, last4, rep)
	case "liveness-press":
		err = probeLivenessPress(ctx, s, c, idc, last4, rep)
	case "sms":
		err = probeSMS(ctx, s, browser, c, idc, last4, rep)
	case "open-form":
		err = probeOpenForm(ctx, rc, s, c, idc, last4, fp, rep)
	case "fix-form":
		err = probeFixForm(ctx, rc, s, c, cnic, instance, last4, fp, rep)
	case "page52":
		err = probePage52(ctx, rc, s, browser, c, cnic, instance, last4, fp, rep)
	case "reopen":
		err = probeReopen(ctx, s, c, cnic, instance, last4, rep.Type, rep)
	case "restore":
		base, steps, e := loadPending(ctx, rc.Store, rc.TestAccountSealer, fp)
		if e != nil {
			return rep, e
		}
		if base == nil {
			rep.Restored = "nothing pending"
			return rep, nil
		}
		err = probeFinish(ctx, rc.Store, c, fp, base, steps, rep)
	}
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	rep.Page50After = page50Words(actx, s, idc)
	if locked, e := c.Locked(actx); e == nil && locked {
		rep.note("HOME SHOWS A SUBMITTED OR OPENED APPLICATION NOW")
		err = errors.Join(err, errProbeSubmitted)
	}
	return rep, err
}

// awaitIdle waits for the page's own requests to end (bounded).
func (s *liveBrowserSession) awaitIdle(caller context.Context) {
	ctx, done := s.op(caller, opReadTimeout)
	defer done()
	s.settle(ctx)
}

// probeReopen presses 55.1's Next and 55.2's Proceed once each, with CDC's own saved
// answers and nothing filled, to open "Submit Asset Class" again on 9899 (owner, in the
// chat, 2026-12-03: "You press it once"; ERRATA 4l L10). Page 55's forward presses do not
// submit the application. Stops at the first answer that is not a plain move on.
func probeReopen(ctx context.Context, s *liveBrowserSession, c probeCDC, cnic, instance, last4, accountType string, rep *ProbeReport) error {
	if last4 != "9899" || accountType != cgp.AccountNormal {
		return errors.New("only 9899 as Normal may be reopened")
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing pressed")
	}
	base, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	if rep.Hub, err = c.Hub(ctx); err != nil {
		return err
	}
	if !rep.Hub.ForwardFound || !rep.Hub.ForwardDisabled {
		rep.note("Submit Asset Class is not disabled: nothing pressed")
		return nil
	}
	s.mu.Lock()
	s.guardOnce = map[string]bool{"55/Next_FATCA": true, "55/Proceed_mobile": true}
	s.mu.Unlock()
	for _, p := range []struct{ sub, request string }{{"1", "Next_FATCA"}, {"2", "Proceed_mobile"}} {
		// Submit itself, not mappedSubmit: no second press for any reason.
		res, err := s.Submit(ctx, cgp.SubmitSpec{URL: cgp.AdvanceURL("", cgp.FatcaPage, "p55", cnic, instance, p.sub), PageID: "55", Request: p.request, ExpectRedirect: true})
		if err != nil {
			return fmt.Errorf("55.%s %s: %s", p.sub, p.request, draftRefusal(err))
		}
		rep.note("55.%s %s: moved on to %s", p.sub, p.request, cgpShortURL(res.Redirect))
	}
	if rep.Saved == nil {
		rep.Saved = map[string]*ProbeHubState{}
	}
	if rep.Saved["after"], err = c.Hub(ctx); err != nil {
		return err
	}
	now, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	for k := range base {
		if d := probeDiff(base[k], now[k]); len(d) > 0 {
			rep.note("changed on %s: %s", k, strings.Join(d, "; "))
		}
	}
	return nil
}

// probeReligion (owner, in the chat, 2026-12-03, for 9899 and once; ERRATA 4l L18): saves
// KYC_PROBE_RELIGION, the owner's own text, on 54.4 as a draft. Only if "Submit Asset
// Class" is still closed it presses, once each: the affidavit's Submit (146), 54.4's
// Proceed, 55.1's Next, 55.2's Proceed. It stops at the first answer that is not a plain
// move on, and never presses an affidavit whose religion is blank.
func probeReligion(ctx context.Context, rc RuntimeConfig, s *liveBrowserSession, c probeCDC, cnic, instance, last4, fp string, rep *ProbeReport) error {
	religion := strings.TrimSpace(os.Getenv("KYC_PROBE_RELIGION"))
	if last4 != "9899" || rep.Type != cgp.AccountNormal || religion == "" {
		return errors.New("only 9899 as Normal, with the owner's text")
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing sent")
	}
	base, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	if base["54.4"]["P54_ZAKAT_STATUS"].Value != cgp.ZakatReligionFor {
		return errors.New("zakat is not 'not applicable' on this account")
	}
	if rep.Hub, err = c.Hub(ctx); err != nil {
		return err
	}
	if !rep.Hub.ForwardDisabled {
		rep.note("Submit Asset Class is already open: nothing sent")
		return nil
	}
	if err := savePending(ctx, rc.Store, rc.TestAccountSealer, fp, base, nil); err != nil {
		return err
	}
	open := func(after string) (bool, error) {
		h, err := c.Hub(ctx)
		if err != nil {
			return false, err
		}
		rep.note("after %s: Submit Asset Class open %v", after, h.ForwardFound && !h.ForwardDisabled)
		rep.Saved = map[string]*ProbeHubState{"last": h}
		return h.ForwardFound && !h.ForwardDisabled, nil
	}
	finish := func() error {
		s.mu.Lock()
		s.guardPages = nil // the last reads send nothing at all
		s.mu.Unlock()
		now, _, err := probeReadAll(ctx, c)
		if err != nil {
			return err
		}
		clean := true
		for k := range base {
			for _, id := range probeDifferent(base[k], now[k]) {
				rep.note("answer differs: %s %s", k, id)
				clean = clean && id == "P54_ZAKAT_RELIGION"
			}
		}
		if !clean {
			return errors.New("an answer other than the religion differs; the sealed copy is kept")
		}
		return clearPending(ctx, rc.Store, fp)
	}
	// CDC keeps the religion by the box's own background request: with those refused the
	// draft was taken and the affidavit stayed blank (2026-12-03).
	s.mu.Lock()
	s.guardPages = map[string]bool{"54": true, "146": true}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.guardPages = nil
		s.mu.Unlock()
	}()
	if err := c.Draft(ctx, "54.4", map[string]string{"P54_ZAKAT_STATUS": cgp.ZakatReligionFor, "P54_ZAKAT_RELIGION": religion}, "P54_ZAKAT_RELIGION"); err != nil {
		return fmt.Errorf("religion draft refused: %v", err)
	}
	ok, err := open("the religion draft")
	if err != nil {
		return err
	}
	if ok {
		return finish()
	}
	u54 := cgp.AdvanceURL("", cgp.ZakatPage, "p54", cnic, instance, "4")
	body, err := s.Get(ctx, u54)
	if err != nil {
		return errors.New("54.4 unavailable")
	}
	dialog := cgp.AffidavitDialogURL(body)
	if dialog == "" {
		return errors.New("CDC did not offer the affidavit")
	}
	s.mu.Lock()
	s.guardOnce = map[string]bool{"146/Submit": true, "54/Proceed_mobile": true, "55/Next_FATCA": true, "55/Proceed_mobile": true}
	s.mu.Unlock()
	press := func(page, name, url, request string, items map[string]string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := s.Submit(ctx, cgp.SubmitSpec{URL: url, PageID: page, Request: request, Items: items, ExpectRedirect: true})
		if err != nil {
			return fmt.Errorf("%s %s: %s", name, request, draftRefusal(err))
		}
		rep.note("%s %s: moved on", name, request)
		return nil
	}
	// The dialog's link is for one render, so the affidavit page is read as it is pressed:
	// a first GET of the link tells whether CDC filled the religion in.
	dbody, err := s.Get(ctx, dialog)
	if err != nil || cgp.ReadItems(dbody, []string{"pFlowStepId"})["pFlowStepId"] != "146" {
		return errors.New("146 did not open")
	}
	holds := func(b string) bool { return strings.Contains(strings.ToLower(b), strings.ToLower(religion)) }
	if !holds(dbody) {
		// As a person does: type it on the page, wait for CDC's own request, open the link.
		rep.note("the affidavit is blank after the draft; typing it on the page")
		if _, err := s.navigateForPress(ctx, u54); err != nil {
			return errors.New("54.4 unavailable")
		}
		s.awaitIdle(ctx)
		var missing []string
		if err := chromedp.Run(s.ctx, chromex.Evaluate(fillJS(fillLiveFn, [][2]string{{"P54_ZAKAT_RELIGION", religion}}), &missing)); err != nil || len(missing) > 0 {
			return errors.New("the religion box could not be typed in")
		}
		s.awaitIdle(ctx)
		// CDC's rule on the link (".run-da-link", read 2026-12-03): the click sends
		// P54_ZAKAT_RELIGION, and that is what the affidavit shows. Nothing else keeps it.
		var clicked bool
		if err := chromedp.Run(s.ctx, chromex.Evaluate(`(function(){var l=document.querySelectorAll('a.run-da-link');if(l.length!==1)return false;l[0].click();return true})()`, &clicked)); err != nil || !clicked {
			return errors.New("the affidavit link could not be clicked")
		}
		cgp.SleepCtx(ctx, 2*time.Second)
		s.awaitIdle(ctx)
		var html string
		if err := chromedp.Run(s.ctx, chromex.Evaluate(`document.documentElement.outerHTML`, &html)); err != nil {
			return errors.New("54.4 unavailable")
		}
		if dialog = cgp.AffidavitDialogURL(html); dialog == "" {
			return errors.New("CDC did not offer the affidavit")
		}
		if dbody, err = s.Get(ctx, dialog); err != nil || cgp.ReadItems(dbody, []string{"pFlowStepId"})["pFlowStepId"] != "146" {
			return errors.New("146 did not open")
		}
	}
	rep.note("the affidavit holds the owner's word %v", holds(dbody))
	if !holds(dbody) {
		return errors.New("the affidavit does not hold the owner's text: not pressed")
	}
	if err := press("146", "146", dialog, "Submit", nil); err != nil {
		return err
	}
	if ok, err = open("the affidavit"); err != nil {
		return err
	} else if ok {
		return finish()
	}
	if err := press("54", "54.4", u54, "Proceed_mobile", map[string]string{"P54_ZAKAT_STATUS": cgp.ZakatReligionFor, "P54_ZAKAT_RELIGION": religion, "P54_CURRENT_STEP": "4"}); err != nil {
		return err
	}
	if err := press("55", "55.1", cgp.AdvanceURL("", cgp.FatcaPage, "p55", cnic, instance, "1"), "Next_FATCA", nil); err != nil {
		return err
	}
	if err := press("55", "55.2", cgp.AdvanceURL("", cgp.FatcaPage, "p55", cnic, instance, "2"), "Proceed_mobile", nil); err != nil {
		return err
	}
	if _, err = open("55.2"); err != nil {
		return err
	}
	return finish()
}

// probeSwitch is page 113's Save, once, on 9899 (owner, 2026-12-03; ERRATA 4l): Part 2's
// Normal to Sahulat, then, on the owner's go-ahead, back to Normal with the form not
// whole. A normal-to-Sahulat run needs "Submit Asset Class" open first, so that what
// closes it is known.
func probeSwitch(ctx context.Context, rc RuntimeConfig, s *liveBrowserSession, c probeCDC, idc cgp.IdentityContext, cnic, instance, last4, fp, from, to string, rep *ProbeReport) error {
	if last4 != "9899" || rep.Type != from || from == to {
		return fmt.Errorf("only 9899, and only from %s", from)
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing sent")
	}
	base, pages, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	rep.Pages = pages
	if rep.Hub, err = c.Hub(ctx); err != nil {
		return err
	}
	if to == cgp.AccountAsaan && (!rep.Hub.ForwardFound || rep.Hub.ForwardDisabled) {
		return errors.New("Submit Asset Class is not open: not switched")
	}
	if err := savePending(ctx, rc.Store, rc.TestAccountSealer, fp, base, nil); err != nil {
		return err
	}
	s.mu.Lock()
	s.guardOnce = map[string]bool{"113/Save": true}
	s.mu.Unlock()
	if err := switchTestAccountType(ctx, rc, s, cnic, instance, to); err != nil {
		return fmt.Errorf("switch: %v", err)
	}
	rep.note("switched: home shows %s", to)
	// What CDC kept. The readings' account type is the new one from here.
	after, err := c.Hub(ctx)
	if err != nil {
		return err
	}
	rep.Saved = map[string]*ProbeHubState{"after the switch": after}
	rep.note("page 56: %v", docDiff(rep.Hub, after))
	rep.note("sections: %v", after.Sections)
	now, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	rep.Changed = map[string]map[string][]string{"after the switch": {}}
	for k := range base {
		if d := probeDiff(base[k], now[k]); len(d) > 0 {
			rep.Changed["after the switch"][k] = d
		}
	}
	idc.AccountType = to
	rep.note("page 50 after: %s", page50Words(ctx, s, idc))
	return nil
}

// probeIssueDate sends 9899's own issue date, the one CDC's page 50 and 52.1 both show,
// with 50.1's Proceed_Biometric once, so that the owner can do the liveness check (owner,
// 2026-12-03). Nothing is pressed when the date is locked, the CNIC is verified, the two
// dates differ, or CDC does not draw that button.
func probeIssueDate(ctx context.Context, s *liveBrowserSession, c probeCDC, idc cgp.IdentityContext, last4 string, rep *ProbeReport) error {
	if last4 != "9899" || rep.Type != cgp.AccountNormal {
		return errors.New("only 9899 as Normal")
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing sent")
	}
	step := idc.WithStep(cgp.StepBiometric)
	html, err := s.Get(ctx, step.URL())
	if err != nil {
		return errors.New("50.1 unavailable")
	}
	v := cgp.ParseIdentityState(html)
	form, err := c.Read(ctx, "52.1", nil)
	if err != nil {
		return err
	}
	date := cgp.ToCGPDate(v.IssueDate)
	switch {
	case v.IssueDateLocked || isVerified(v.Biometric):
		return errors.New("the date is locked or the CNIC is verified: nothing pressed")
	case !reCGPDate.MatchString(date) || date != cgp.ToCGPDate(probeReading(form)["P52_UIN_DATE_OF_ISSUANCE"].Value):
		return errors.New("page 50's date and 52.1's are not the same: nothing pressed")
	case !strings.Contains(html, "Proceed_Biometric"):
		return errors.New("CDC does not draw Proceed_Biometric: nothing pressed")
	}
	s.mu.Lock()
	s.guardOnce = map[string]bool{"50/Proceed_Biometric": true}
	s.guardPages = map[string]bool{"50": true} // CDC checks the date with NADRA by its own request
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.guardPages = nil
		s.mu.Unlock()
	}()
	// The worker's own step 1 (cgp.ProceedStep1), by Submit itself: one press, one name.
	res, err := s.Submit(ctx, cgp.SubmitSpec{URL: step.URL(), PageID: "50", Request: "Proceed_Biometric",
		Items:         map[string]string{"P50_UIN": idc.CNIC, "P50_UIN_DATE_OF_ISSUE": date},
		FireChangeFor: []string{"P50_UIN_DATE_OF_ISSUE"}, ExpectRedirect: true, AwaitChangeRequests: true})
	if err != nil {
		return fmt.Errorf("50.1: %s", draftRefusal(err))
	}
	rep.note("50.1 Proceed_Biometric: CDC says %q, moved to step %q", maskAnswer(res.SuccessMessage), cgp.RedirectStep(res))
	return nil
}

// probeLivenessPress presses 50.1's "Perform Liveness Verification" (Proceed_Liveness)
// once, before the liveness check, to read CDC's answer (owner, in the chat, 2026-12-03).
func probeLivenessPress(ctx context.Context, s *liveBrowserSession, c probeCDC, idc cgp.IdentityContext, last4 string, rep *ProbeReport) error {
	if last4 != "9899" || rep.Type != cgp.AccountNormal {
		return errors.New("only 9899 as Normal")
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing pressed")
	}
	step := idc.WithStep(cgp.StepBiometric)
	html, err := s.Get(ctx, step.URL())
	if err != nil {
		return errors.New("50.1 unavailable")
	}
	v := cgp.ParseIdentityState(html)
	if !v.IssueDateLocked || isVerified(v.Biometric) || !strings.Contains(html, "Proceed_Liveness") {
		return errors.New("50.1 is not waiting for the liveness check with that button: nothing pressed")
	}
	s.mu.Lock()
	s.guardOnce = map[string]bool{"50/Proceed_Liveness": true}
	s.mu.Unlock()
	res, err := s.Submit(ctx, cgp.SubmitSpec{URL: step.URL(), PageID: "50", Request: "Proceed_Liveness", ExpectRedirect: true})
	mask := func(t string) string {
		t = regexp.MustCompile(`\d{4,}`).ReplaceAllString(maskAnswer(t), "#")
		return regexp.MustCompile(`(?i)((session|cs|token)=)[^&"'\s]+`).ReplaceAllString(t, "${1}x")
	}
	// What CDC answered, whichever way it answered.
	var ve *cgp.ValidationError
	if errors.As(err, &ve) {
		rep.note("CDC refused: %s", mask(strings.Join(ve.PortalErrors, "; ")))
	} else if err != nil {
		rep.note("no plain answer: %s", mask(err.Error()))
	}
	rep.note("ok %v, success %q, errors %q, moved to %s step %q", res.OK, mask(res.SuccessMessage), mask(strings.Join(res.Errors, "; ")), cgpShortURL(res.Redirect), cgp.RedirectStep(res))
	rep.note("raw answer: %s", mask(truncateRunes(res.Raw, 600)))
	s.mu.Lock()
	landed := s.landedText
	s.mu.Unlock()
	if landed != "" {
		rep.note("landed on page %s, buttons named: %v", cgp.ReadItems(landed, []string{"pFlowStepId"})["pFlowStepId"], regexp.MustCompile(`request:\s*'([A-Za-z_]+)'`).FindAllString(landed, 12))
		if m := regexp.MustCompile(`(?is)id="APEX_(SUCCESS|ERROR)_MESSAGE"[^>]*>(.{0,600})`).FindStringSubmatch(landed); m != nil {
			rep.note("message on it: %s", mask(strings.Join(strings.Fields(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(m[2], " ")), " ")))
		}
	}
	return nil
}

// probeSMS verifies 9899's mobile as the worker does, with owner Business and no declaration
// (#498; owner, in the chat, 2026-12-03: "Yes, send it"): the number CDC holds submitted by
// its change handler, "Verify Mobile Number", one "Generate OTP", then the code the owner
// writes to KYC_PROBE_CODE_FILE (read once, deleted, never logged) in the same session. Each
// press is armed once; a second code cannot be sent.
func probeSMS(ctx context.Context, s *liveBrowserSession, browser context.Context, c probeCDC, idc cgp.IdentityContext, last4 string, rep *ProbeReport) error {
	codeFile := os.Getenv("KYC_PROBE_CODE_FILE")
	if last4 != "9899" || rep.Type != cgp.AccountNormal || codeFile == "" {
		return errors.New("only 9899 as Normal, with a code file")
	}
	_ = os.Remove(codeFile) // an old code is never used
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing sent")
	}
	arm := func(presses ...string) {
		s.mu.Lock()
		s.guardOnce = map[string]bool{}
		for _, p := range presses {
			s.guardOnce["50/"+p] = true
		}
		s.guardPages = map[string]bool{"50": true}
		s.mu.Unlock()
	}
	defer func() {
		s.mu.Lock()
		s.guardOnce, s.guardPages = nil, nil
		s.mu.Unlock()
	}()
	f, at := cgp.IdentityFlow{S: s}, idc.WithStep(cgp.StepMobile)
	say := func(label string) (cgp.VerificationState, error) {
		v, e := f.ReadState(ctx, at)
		if e != nil {
			return v, errors.New("50.3 unavailable")
		}
		rep.note("%s: verified %v, generate_otp drawn %v, CDC says %q", label, isVerified(v.Mobile), v.OffersSMSSend, maskAnswer(v.MobileText))
		return v, nil
	}
	v, err := say("before")
	if err != nil {
		return err
	}
	if isVerified(v.Mobile) || v.MobileValue == "" || !isVerified(v.Biometric) {
		return errors.New("the mobile is verified, or CDC holds no number, or the liveness check is not done: nothing sent")
	}
	if _, err := s.navigateForPress(ctx, at.URL()); err != nil {
		return errors.New("50.3 unavailable")
	}
	var company string
	_ = chromedp.Run(browser, chromex.Evaluate(`(document.getElementById('P50_RELATIVE_NAME_COMPANY_NAME')||{}).value||''`, &company))
	if strings.TrimSpace(company) == "" {
		return errors.New("CDC holds no company name: nothing sent")
	}
	mobile, owner := v.MobileValue, "Business"
	if !v.OffersSMSSend {
		arm(guardChange)
		res, e := f.SubmitMobileNumber(ctx, at, mobile)
		rep.note("number submitted: page came back %v%s", res.OK, errText(e))
		if v, err = say("after the number"); err != nil {
			return err
		}
		if !isVerified(v.Mobile) && v.MobileByPMD() {
			arm("Proceed_Mobile_Verification")
			r, e := f.VerifyMobileByPMD(ctx, at, mobile, owner, "", company, false)
			rep.note("Verify Mobile Number (Business, no declaration): success %q errors %q%s", maskAnswer(r.SuccessMessage), maskAnswer(strings.Join(r.Errors, "; ")), maskAnswer(errText(e)))
			if v, err = say("after Verify Mobile Number"); err != nil {
				return err
			}
		}
	}
	if isVerified(v.Mobile) {
		rep.note("CDC verified the mobile with no code")
		return nil
	}
	if !v.OffersSMSSend {
		return errors.New("CDC does not draw Generate OTP: no code sent")
	}
	arm("SMS_OTP")
	if _, e := f.SendSMSOTP(ctx, at, mobile, owner, "", company, false); e != nil {
		rep.note("Generate OTP:%s", maskAnswer(errText(e)))
		return errors.New("Generate OTP was not confirmed; no second code is sent")
	}
	arm()
	rep.note("Generate OTP: CDC confirmed one code")
	fmt.Fprintln(os.Stderr, "PROBE: code sent, waiting")
	code := ""
	for start := time.Now(); time.Since(start) < 9*time.Minute && code == "" && ctx.Err() == nil; cgp.SleepCtx(ctx, time.Second) {
		if b, e := os.ReadFile(codeFile); e == nil {
			code = cgp.Digits(string(b))
		}
	}
	_ = os.Remove(codeFile)
	if len(code) < 4 || len(code) > 8 {
		return errors.New("no code came in time; nothing verified")
	}
	arm("Proceed_Mobile_Verification")
	_, e := f.VerifySMSOTP(ctx, at, mobile, code, owner, "", company, false)
	rep.note("code sent to CDC (Business, no declaration): accepted %v%s", e == nil, maskAnswer(errText(e)))
	_, err = say("after the code")
	return err
}

// drawsProceed: the page draws a button whose request is exactly "Proceed_mobile", which
// is 50.4's "Proceed to Next Step" (read live on 9899, 2026-12-03).
func drawsProceed(page string) bool {
	return reProceed.MatchString(html.UnescapeString(page))
}

var reProceed = regexp.MustCompile(`request\s*:\s*'Proceed_mobile'`)

// probeOpenForm (owner, in the chat, 2026-12-03: "Yes, reopen 9899"): page 50's "Proceed to
// Next Step" once, from 50.4 (never 50.1: a verified date sent again asked for the liveness
// check, CDC_PROTECTED G19), then the income put back as it was (J06) by one draft. Nothing
// on 54.4 or 55 is pressed.
func probeOpenForm(ctx context.Context, rc RuntimeConfig, s *liveBrowserSession, c probeCDC, idc cgp.IdentityContext, last4, fp string, rep *ProbeReport) error {
	const income, was = "P54_GROSS_ANNUAL_INCOME", "J06"
	if last4 != "9899" || rep.Type != cgp.AccountNormal {
		return errors.New("only 9899 as Normal")
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing sent")
	}
	at := idc.WithStep(cgp.StepIBAN)
	body, err := s.Get(ctx, at.URL())
	if err != nil {
		return errors.New("50.4 unavailable")
	}
	v := cgp.ParseIdentityState(body)
	if !isVerified(v.Biometric) || !isVerified(v.Email) || !isVerified(v.Mobile) || !isVerified(v.IBAN) || !drawsProceed(body) {
		return errors.New("page 50 is not whole, or does not draw Proceed to Next Step: nothing pressed")
	}
	base, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	if rep.Hub, err = c.Hub(ctx); err != nil {
		return err
	}
	if err := savePending(ctx, rc.Store, rc.TestAccountSealer, fp, base, nil); err != nil {
		return err
	}
	s.mu.Lock()
	s.guardOnce = map[string]bool{"50/Proceed_mobile": true}
	s.mu.Unlock()
	res, err := s.Submit(ctx, cgp.SubmitSpec{URL: at.URL(), PageID: "50", Request: "Proceed_mobile", ExpectRedirect: true})
	if err != nil {
		return fmt.Errorf("50.4 Proceed: %s", draftRefusal(err))
	}
	rep.note("50.4 Proceed: moved to %s, success %q", cgpShortURL(res.Redirect), maskAnswer(res.SuccessMessage))
	h, err := c.Hub(ctx)
	if err != nil {
		return err
	}
	rep.note("after Proceed: sections %v, Submit Asset Class open %v", h.Sections, h.ForwardFound && !h.ForwardDisabled)
	open := false
	for _, sec := range h.Sections {
		open = open || sec == "Related Information (other-details): disabled false"
	}
	if !open {
		return errors.New("CDC keeps Related Information closed: the income is not sent")
	}
	if err := c.Draft(ctx, "54.1", map[string]string{income: was}); err != nil {
		return fmt.Errorf("income draft refused: %v", err)
	}
	if h, err = c.Hub(ctx); err != nil {
		return err
	}
	rep.Saved = map[string]*ProbeHubState{"last": h}
	rep.note("after the income: Submit Asset Class open %v; page 56 %v", h.ForwardFound && !h.ForwardDisabled, docDiff(rep.Hub, h))
	now, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	rep.note("income is %s: %v", was, now["54.1"][income].Value == was)
	clean := now["54.1"][income].Value == was
	for k := range base {
		for _, id := range probeDifferent(base[k], now[k]) {
			if id != income {
				rep.note("answer differs: %s %s", k, id)
				clean = false
			}
		}
	}
	if !clean {
		return errors.New("an answer other than the income differs; the sealed copy is kept")
	}
	return clearPending(ctx, rc.Store, fp)
}

// probeFixForm (owner, in the chat, 2026-12-03: "make the fix"): 9899's 54.1 answers put
// back as they were before the switches (the sealed copy KYC_PROBE_COPY names), then 54.1,
// 54.3, 54.4, 55.1 and 55.2 pressed on once each, with CDC's own saved answers. It stops at
// the first answer that is not a plain move on, and when "Submit Asset Class" opens. The
// affidavit (146) is not pressed here.
func probeFixForm(ctx context.Context, rc RuntimeConfig, s *liveBrowserSession, c probeCDC, cnic, instance, last4, fp string, rep *ProbeReport) error {
	name := os.Getenv("KYC_PROBE_COPY")
	if last4 != "9899" || rep.Type != cgp.AccountNormal || name == "" {
		return errors.New("only 9899 as Normal, with a named copy")
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing sent")
	}
	old, _, err := loadPendingAt(ctx, rc.Store, rc.TestAccountSealer, probeKey(fp)+":"+name, fp)
	if err != nil {
		return err
	}
	if len(old["54.1"]) == 0 {
		return errors.New("that sealed copy is not there")
	}
	base, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	if rep.Hub, err = c.Hub(ctx); err != nil {
		return err
	}
	if err := savePending(ctx, rc.Store, rc.TestAccountSealer, fp, base, nil); err != nil {
		return err
	}
	for k := range old {
		for _, id := range probeDifferent(old[k], base[k]) {
			rep.note("differs from before the switches: %s %s", k, id)
		}
	}
	left, err := probeRestore(ctx, c, old, []string{"54.1"})
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return errors.New("54.1 is not as it was: " + strings.Join(left, ", "))
	}
	rep.note("54.1 is as it was before the switches")
	open := func(after string) (bool, error) {
		h, err := c.Hub(ctx)
		if err != nil {
			return false, err
		}
		rep.Saved = map[string]*ProbeHubState{"last": h}
		rep.note("after %s: Submit Asset Class open %v", after, h.ForwardFound && !h.ForwardDisabled)
		return h.ForwardFound && !h.ForwardDisabled, nil
	}
	done, err := open("the answers")
	if err != nil {
		return err
	}
	for _, p := range []struct {
		page, sub, path, prefix, request string
		items                            map[string]string
	}{
		{"54", "1", cgp.ProfessionPage, "p54", "Next_profession", nil},
		{"54", "3", cgp.ProfessionPage, "p54", "Next_nominee", nil},
		{"54", "4", cgp.ProfessionPage, "p54", "Proceed_mobile", map[string]string{"P54_CURRENT_STEP": "4"}},
		{"55", "1", cgp.FatcaPage, "p55", "Next_FATCA", nil},
		{"55", "2", cgp.FatcaPage, "p55", "Proceed_mobile", nil},
	} {
		if done {
			break
		}
		s.mu.Lock()
		s.guardOnce = map[string]bool{p.page + "/" + p.request: true}
		s.mu.Unlock()
		if _, err := s.Submit(ctx, cgp.SubmitSpec{URL: cgp.AdvanceURL("", p.path, p.prefix, cnic, instance, p.sub), PageID: p.page, Request: p.request, Items: p.items, ExpectRedirect: true}); err != nil {
			return fmt.Errorf("%s.%s %s: %s", p.page, p.sub, p.request, draftRefusal(err))
		}
		rep.note("%s.%s %s: moved on", p.page, p.sub, p.request)
		if done, err = open(p.page + "." + p.sub); err != nil {
			return err
		}
	}
	now, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	clean := true
	for k := range old {
		for _, id := range probeDifferent(old[k], now[k]) {
			rep.note("at the end, differs from before the switches: %s %s", k, id)
			clean = false
		}
	}
	if !clean {
		return errors.New("an answer differs; the sealed copy is kept")
	}
	rep.Restored = "equal"
	return clearPending(ctx, rc.Store, fp)
}

// probePage52 (owner, in the chat, 2026-12-03: "Yes, press page 52"): 52.1 Next_Personal and
// 52.2 Proceed_mobile once each on 9899, with CDC's own saved answers. 52.2's province is
// drawn by CDC's own background request, so page 52's requests may go there, and nothing is
// pressed unless the city and province are filled (a press with a blank one could save it
// blank). Stops when "Submit Asset Class" opens.
func probePage52(ctx context.Context, rc RuntimeConfig, s *liveBrowserSession, browser context.Context, c probeCDC, cnic, instance, last4, fp string, rep *ProbeReport) error {
	if last4 != "9899" || rep.Type != cgp.AccountNormal {
		return errors.New("only 9899 as Normal")
	}
	locked, err := c.Locked(ctx)
	if err != nil {
		return err
	}
	if locked {
		return errors.New("CDC shows a submitted or opened application; nothing pressed")
	}
	base, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	if rep.Hub, err = c.Hub(ctx); err != nil {
		return err
	}
	if !rep.Hub.ForwardDisabled {
		rep.note("Submit Asset Class is already open: nothing pressed")
		return nil
	}
	u2 := cgp.AdvanceURL("", cgp.PersonalPage, "p52", cnic, instance, "2")
	background := func(on bool) {
		s.mu.Lock()
		s.guardPages = nil
		if on {
			s.guardPages = map[string]bool{"52": true}
		}
		s.mu.Unlock()
	}
	defer background(false)
	address := func() (string, error) {
		background(true)
		defer background(false)
		if _, err := s.navigateForPress(ctx, u2); err != nil {
			return "", errors.New("52.2 unavailable")
		}
		s.awaitIdle(ctx)
		var out string
		err := chromedp.Run(browser, chromex.Evaluate(`(function(){return ['P52_CURRENT_MAILING_ADDRESS','P52_CURRENT_MAILING_CITY','P52_CURRENT_MAILING_PROVINCE','P52_CURRENT_MAILING_COUNTRY','P52_PERMANENT_ADDRESS','P52_PERMANENT_CITY'].map(function(n){var e=document.getElementById(n);return n+(!e?' absent':(String(e.value||'')?' filled':' blank'))}).join('; ')})()`, &out))
		return out, err
	}
	before, err := address()
	if err != nil {
		return err
	}
	rep.note("52.2 before: %s", before)
	if strings.Contains(before, "MAILING_PROVINCE blank") || strings.Contains(before, "MAILING_CITY blank") || strings.Contains(before, "MAILING_ADDRESS blank") {
		return errors.New("52.2 is not whole on the page: nothing pressed")
	}
	if err := savePending(ctx, rc.Store, rc.TestAccountSealer, fp, base, nil); err != nil {
		return err
	}
	press := func(sub, request string, items map[string]string, fire []string) (bool, error) {
		s.mu.Lock()
		s.guardOnce = map[string]bool{"52/" + request: true}
		s.mu.Unlock()
		if _, err := s.Submit(ctx, cgp.SubmitSpec{URL: cgp.AdvanceURL("", cgp.PersonalPage, "p52", cnic, instance, sub), PageID: "52", Request: request, Items: items, FireChangeFor: fire, AwaitChangeRequests: len(fire) > 0, ExpectRedirect: true}); err != nil {
			return false, fmt.Errorf("52.%s %s: %s", sub, request, draftRefusal(err))
		}
		h, err := c.Hub(ctx)
		if err != nil {
			return false, err
		}
		rep.Saved = map[string]*ProbeHubState{"last": h}
		rep.note("52.%s %s: moved on; Submit Asset Class open %v", sub, request, h.ForwardFound && !h.ForwardDisabled)
		return h.ForwardFound && !h.ForwardDisabled, nil
	}
	done, err := press("1", "Next_Personal", nil, nil)
	if err != nil {
		return err
	}
	if !done {
		// As the worker does (SubmitAddress): the step's own item, its change event first.
		background(true)
		_, err = press("2", "Proceed_mobile", map[string]string{"P52_CURRENT_STEP": "2"}, []string{"P52_CURRENT_STEP"})
		background(false)
		if err != nil {
			return err
		}
	}
	after, err := address()
	if err != nil {
		return err
	}
	rep.note("52.2 after: %s", after)
	now, _, err := probeReadAll(ctx, c)
	if err != nil {
		return err
	}
	clean := after == before
	for k := range base {
		for _, id := range probeDifferent(base[k], now[k]) {
			rep.note("answer differs: %s %s", k, id)
			clean = false
		}
	}
	if !clean {
		return errors.New("an answer differs; the sealed copy is kept")
	}
	rep.Restored = "equal"
	return clearPending(ctx, rc.Store, fp)
}

// page50Words is page 50's verifications as words, read by a plain GET (no scripts).
func page50Words(ctx context.Context, s *liveBrowserSession, c cgp.IdentityContext) string {
	out := []string{}
	for _, step := range []string{cgp.StepBiometric, cgp.StepIBAN} {
		html, err := s.Get(ctx, c.WithStep(step).URL())
		if err != nil {
			return "not read"
		}
		v := cgp.ParseIdentityState(html)
		out = append(out, fmt.Sprintf("50.%s: date_locked=%v biometric=%s email=%s mobile=%s iban=%s", step, v.IssueDateLocked, verdictWord(v.Biometric), verdictWord(v.Email), verdictWord(v.Mobile), verdictWord(v.IBAN)))
	}
	return strings.Join(out, " | ")
}
