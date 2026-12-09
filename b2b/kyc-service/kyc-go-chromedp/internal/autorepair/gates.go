package autorepair

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"time"

	"encoding/json"
	"html"
	"regexp"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap/contracts"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/fakecdc"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
)

// The four gates (KYC overhaul 5.2, owner 2026-11-27). Every candidate map passes
// them in order before it is released or a ready (non-draft) pull request is
// opened; a repair stopped at a gate is held for the owner, and its draft record
// says which gate stopped it and why:
//
//	1 schema and guard  the candidate decodes, no protected page or action
//	                    (Submit_Update, 86's final submit, codes, passwords,
//	                    consent, the account type) differs from the base map, no
//	                    action of the hub (62) is added, removed or changed, the
//	                    v2 contracts (contracts.Baseline) still hold on it, and
//	                    no item a contract reads (P50_RAAST_CHECK,
//	                    P50_NADRA_VERIFIED_1, ...) is removed or reshaped
//	2 offline replay    the recorded CDC readings read clean on the candidate
//	                    (Replay, the old stage 1)
//	3 behaviour         fake-cdc drawn from the candidate, in this process on an
//	                    httptest server, read with the worker's own parser; the
//	                    drawn items compiled into the API's questions (journey),
//	                    every list with its options; on a form page (52, 54, 55)
//	                    every drawn button an action of the map, and the draft
//	                    and forward presses sent as wwv_flow.accept POSTs and
//	                    taken; a change touching a MODEL behaviour is held
//	4 live read         the read-only walk of a test account (LiveRead, the old
//	                    stage 2), where a test account can show the page
//
// Gate 3 never touches cgp.CDCBaseURL: the fake is reached only by this code's own
// client, on a loopback address the httptest server picks, so the double lock of
// E20 for applicant jobs is unchanged. It runs one at a time (proofSlot), under a
// timeout, with every page body capped, for the small VM.

// GateResult is one gate's verdict, kept on the repair (State.Gates).
type GateResult struct {
	Gate    int    `json:"gate"`
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Held    bool   `json:"held,omitempty"`    // stopped for the owner, not a failed proof
	Skipped bool   `json:"skipped,omitempty"` // not applicable (gate 4 only)
	Detail  string `json:"detail"`
}

const (
	gateSchema    = "schema and guard"
	gateReplay    = "offline replay"
	gateBehaviour = "fake-cdc behaviour"
	gateLive      = "live read-only confirmation"
)

// Gate 3's caps: one proof at a time, a minute in all, 4 MiB a page.
var (
	proofSlot    = make(chan struct{}, 1)
	proofTimeout = time.Minute
	proofMaxBody = int64(4 << 20)
)

// SchemaGuardGate is gate 1.
func SchemaGuardGate(base, candidate *cdcmap.Snapshot) GateResult {
	g := GateResult{Gate: 1, Name: gateSchema}
	if candidate == nil {
		g.Detail = "no candidate map"
		return g
	}
	for _, id := range candidate.PageIDs() {
		raw, _ := candidate.PageJSON(id)
		if _, err := cdcmap.Decode(raw); err != nil {
			g.Detail = "page " + id + " of the candidate does not decode: " + err.Error()
			return g
		}
	}
	for _, id := range unionIDs(base, candidate) {
		bp, bok := base.Page(id)
		cp, cok := candidate.Page(id)
		if cdcmap.ProtectedPage(id) {
			b, _ := base.PageJSON(id)
			c, _ := candidate.PageJSON(id)
			if bok != cok || !bytes.Equal(b, c) {
				g.Held, g.Detail = true, "the candidate changes protected page "+id+" (CDC_PROTECTED.md section 7)"
				return g
			}
			continue
		}
		keys := map[string]bool{}
		for k := range bp.Actions {
			keys[k] = true
		}
		for k := range cp.Actions {
			keys[k] = true
		}
		for k := range keys {
			ba, inB := bp.Actions[k]
			ca, inC := cp.Actions[k]
			if why, ok := ownerOnlyActions[id]; ok && (inB != inC || fmt.Sprintf("%+v", ba) != fmt.Sprintf("%+v", ca)) {
				g.Held, g.Detail = true, "the candidate adds, removes or changes action "+id+"/"+k+" on "+why+": held for the owner"
				return g
			}
			switch {
			case inB && cdcmap.ProtectedAction(id, k, ba):
				// A protected action the map already has (86's final submit, 62's
				// Submit_Update, the code and consent presses) stays exactly as it is.
				if !inC || fmt.Sprintf("%+v", ba) != fmt.Sprintf("%+v", ca) {
					g.Held, g.Detail = true, "the candidate changes protected action "+id+"/"+k+" (final submit, Submit_Update, codes: CDC_PROTECTED.md section 7)"
					return g
				}
			case !inB && inC && (cdcmap.ProtectedName(k) || cdcmap.ProtectedName(ca.Request) || strings.EqualFold(ca.Request, "Submit_Update")):
				// A new action that sends a code, a password, consent or Submit_Update.
				// (A new agent dialog's own forward button, Submit, is the dialog's and
				// was checked by the guard and the map; it is not 86's final submit.)
				g.Held, g.Detail = true, "the candidate adds protected action "+id+"/"+k+" (codes, passwords, consent, Submit_Update: CDC_PROTECTED.md section 7)"
				return g
			}
		}
		for name, f := range cp.Fields {
			if bf, ok := bp.Fields[name]; cdcmap.ProtectedField(id, f.Name) && (!ok || fmt.Sprintf("%+v", bf) != fmt.Sprintf("%+v", f)) {
				g.Held, g.Detail = true, "the candidate changes protected item "+f.Name+" on page "+id
				return g
			}
		}
	}
	if why := contractHold(base, candidate); why != "" {
		g.Held, g.Detail = true, why
		return g
	}
	g.Passed, g.Detail = true, "the candidate decodes, leaves every protected page, action and item as it was, and keeps every v2 contract and proof item"
	return g
}

// ownerOnlyActions are pages whose actions the agent never adds, removes or
// changes, though the page's items may be repaired: the hub's request view,
// where Submit_Update is drawn on an opened account (E5, #258). Owner, Gate 6b:
// any action change on 62 is held, like the protected pages.
var ownerOnlyActions = map[string]string{"62": "the hub (Submit_Update, E5)"}

// contractHold says why a candidate breaks the v2 contracts ("" when it does
// not): a CheckAgainst problem the base map does not have, or an item a contract
// reads that the candidate removes or reshapes. Either is held for the owner,
// never released: a proof item changes only with a reviewed contract change.
func contractHold(base, candidate *cdcmap.Snapshot) string {
	set := contracts.Baseline()
	known := map[string]bool{}
	for _, p := range set.Problems(base) {
		known[p] = true
	}
	for _, p := range set.Problems(candidate) {
		if !known[p] {
			return "the candidate breaks a v2 contract: " + p
		}
	}
	for _, page := range sortedKeysOf(set.ProofItems()) {
		bp, bok := base.Page(page)
		cp, cok := candidate.Page(page)
		if !bok {
			continue // off the map (87): nothing for the map to change
		}
		if !cok {
			return "the candidate removes page " + page + ", which the v2 contracts read"
		}
		for _, item := range set.ProofItems()[page] {
			bf, inB := fieldNamed(bp, item)
			cf, inC := fieldNamed(cp, item)
			switch {
			case inB && !inC:
				return "the candidate removes v2 proof item " + item + " on page " + page
			case inB && fmt.Sprintf("%+v", bf) != fmt.Sprintf("%+v", cf):
				return "the candidate changes v2 proof item " + item + " on page " + page
			}
		}
	}
	return ""
}

func fieldNamed(p cdcmap.Page, name string) (cdcmap.Field, bool) {
	for _, f := range p.Fields {
		if f.Name == name {
			return f, true
		}
		for _, a := range f.Aliases {
			if a == name {
				return f, true
			}
		}
	}
	return cdcmap.Field{}, false
}

func sortedKeysOf(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func unionIDs(a, b *cdcmap.Snapshot) []string {
	seen := map[string]bool{}
	for _, s := range []*cdcmap.Snapshot{a, b} {
		for _, id := range s.PageIDs() {
			seen[id] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// changedItems are the CDC items whose shape differs between base and candidate on page.
func changedItems(base, candidate *cdcmap.Snapshot, page string) []string {
	bp, _ := base.Page(page)
	cp, _ := candidate.Page(page)
	var out []string
	for key, f := range cp.Fields {
		if bf, ok := bp.Fields[key]; !ok || fmt.Sprintf("%+v", bf) != fmt.Sprintf("%+v", f) {
			out = append(out, f.Name)
		}
	}
	for key, f := range bp.Fields {
		if _, ok := cp.Fields[key]; !ok {
			out = append(out, f.Name)
		}
	}
	sort.Strings(out)
	return out
}

// BehaviourGate is gate 3. fake-cdc is drawn twice in this process, from the base
// map and from the candidate, on httptest servers; every sub-step of the changed
// page for the account type is fetched over HTTP and read with cgp's own parser.
// The candidate fails on any reading problem its page has that the base page drawn
// the same way does not (an item the parser cannot find, a lock read otherwise
// than mapped, the reading showing a blocking change against the map), so a quirk
// shared by both drawings is not blamed on the repair. A change resting on a MODEL
// behaviour of the fake is held for the owner.
func BehaviourGate(ctx context.Context, base, candidate *cdcmap.Snapshot, page, account string) GateResult {
	g := GateResult{Gate: 3, Name: gateBehaviour}
	if why, model := fakecdc.ModelFor(page, changedItems(base, candidate, page)); model {
		g.Held, g.Detail = true, "held for the owner: the change rests on a fake-cdc MODEL ("+why+"); a proof against a guess is no proof"
		return g
	}
	if _, ok := candidate.Page(page); !ok {
		g.Detail = "the candidate has no page " + page
		return g
	}
	ctx, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	select {
	case proofSlot <- struct{}{}:
		defer func() { <-proofSlot }()
	case <-ctx.Done():
		g.Detail = "another behaviour proof was running for the whole timeout"
		return g
	}
	was, _, err := readIssues(ctx, base, page, account)
	if err != nil {
		g.Detail = err.Error()
		return g
	}
	now, checked, err := readIssues(ctx, candidate, page, account)
	if err != nil {
		g.Detail = err.Error()
		return g
	}
	known := map[string]bool{}
	for _, w := range was {
		known[w] = true
	}
	for _, issue := range now {
		if !known[issue] {
			g.Detail = issue
			return g
		}
	}
	g.Passed = true
	g.Detail = fmt.Sprintf("fake-cdc drawn from the candidate (%s): the worker's parser reads its %d items as on the base map, no new problem (in process, no CDC)", account, checked)
	return g
}

// readIssues draws page from snap in an in-process fake and lists what the worker's
// parser reads differently from snap's own map.
func readIssues(ctx context.Context, snap *cdcmap.Snapshot, page, account string) (issues []string, checked int, err error) {
	p, ok := snap.Page(page)
	if !ok {
		return []string{"no page " + page}, 0, nil
	}
	fake := fakecdc.NewForMap(nil, snap)
	mux := http.NewServeMux()
	mux.Handle("/proof/", fake.ProofHandler())
	mux.Handle("/", fake)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := &http.Client{Timeout: proofTimeout}
	session := ""
	for _, step := range pageSteps(p, account) {
		q := url.Values{"step": {step}, "account": {account}}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/proof/"+url.PathEscape(page)+"?"+q.Encode(), nil)
		res, err := client.Do(req)
		if err != nil {
			return nil, 0, fmt.Errorf("fake-cdc did not answer for %s: %w", stepName(page, step), err)
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, proofMaxBody))
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("fake-cdc answered %d for %s", res.StatusCode, stepName(page, step))
		}
		html := string(body)
		if got := cgp.ReadItems(html, []string{"pFlowStepId"})["pFlowStepId"]; got != page {
			issues = append(issues, "the drawn "+stepName(page, step)+" says it is page "+got)
			continue
		}
		found := cgp.DiscoverItems(html, "P"+page+"_")
		for _, f := range p.Fields {
			c, ok := f.Variants[cdcmap.VariantKey(account, step)]
			if !ok && account == cdcmap.AccountNormal {
				c, ok = f.Variants[step]
			}
			if !ok || !c.Visible || c.Kind == "hidden" || c.Kind == "state" || c.Kind == "display" || c.Kind == "image" {
				continue
			}
			checked++
			it, seen := found[f.Name]
			if !seen && (c.Kind == "radio" || c.Kind == "checkbox") {
				// APEX draws a group as <name>_0, <name>_1…; the live walk reads it by
				// its container in the rendered page.
				for id := range found {
					if strings.HasPrefix(id, f.Name+"_") {
						seen = true
						break
					}
				}
				if !seen {
					issues = append(issues, "the worker's parser finds no member of group "+f.Name+" on "+stepName(page, step))
				}
				continue
			}
			if !seen {
				issues = append(issues, "the worker's parser does not find "+f.Name+" on "+stepName(page, step))
				continue
			}
			// The lock is compared; requiredness is not: a fetched page carries no
			// reliable required marker for this parser (cgp/read_observation.go), and
			// the live walk (gate 4) reads it from the rendered page.
			if it.Readonly != c.Readonly {
				issues = append(issues, fmt.Sprintf("the worker reads %s on %s as locked=%v, mapped locked=%v", f.Name, stepName(page, step), it.Readonly, c.Readonly))
			}
		}
		issues = append(issues, compileIssues(snap, p, page, step, account, found)...)
		if _, ok := fakecdc.ProofFormPath(step, ""); ok && !cdcmap.ProtectedPage(page) {
			if session == "" {
				session = fake.ProofSignIn(account)
			}
			issues = append(issues, pressIssues(ctx, client, srv.URL, p, page, step, session)...)
		}
		o := cdcmap.Observation{Version: snap.Version(), Page: page, Step: step, AccountType: account}
		for _, it := range found {
			o.Controls = append(o.Controls, cdcmap.ObservedControl{ID: it.ID, Kind: it.Kind, Required: it.Required, Readonly: it.Readonly})
		}
		sort.Slice(o.Controls, func(i, k int) bool { return o.Controls[i].ID < o.Controls[k].ID })
		if changes, err := cdcmap.Detect(snap, o); err == nil && cdcmap.AnyBlocking(changes) {
			issues = append(issues, "the drawn "+stepName(page, step)+" reads as a blocking change: "+describe(changes))
		}
	}
	sort.Strings(issues)
	return issues, checked, nil
}

// compileIssues compiles the drawn step into the questions the API asks
// (journey.Fields, the same projection kyc-api serves) with snap as the map, and
// lists every visible list the person must answer that compiles with no options:
// a broken options_source or options_digest leaves fake-cdc nothing to draw, and
// the person nothing to choose.
func compileIssues(snap *cdcmap.Snapshot, p cdcmap.Page, page, step, account string, found map[string]cgp.ItemSpec) []string {
	var schema []cgp.PageSchemaItem
	for _, f := range p.Fields {
		c, ok := f.Variants[cdcmap.VariantKey(account, step)]
		if !ok && account == cdcmap.AccountNormal {
			c, ok = f.Variants[step]
		}
		it, seen := found[f.Name]
		if !ok || !seen || !c.Visible || c.Kind != "select" {
			continue
		}
		item := cgp.PageSchemaItem{ID: it.ID, Kind: "select", Value: it.Value, Visible: true, Readonly: it.Readonly, Required: c.Required}
		for _, o := range it.Options {
			if len(cdcmap.RealOptions([]string{o[0]})) == 1 {
				item.Options = append(item.Options, cgp.PageSchemaOption{Code: o[0], Label: o[1]})
			}
		}
		schema = append(schema, item)
	}
	var out []string
	for _, r := range journey.Fields("cdc:"+page, schema, snap).Items {
		if r.Kind == "select" && !r.Readonly && len(r.Options) == 0 {
			out = append(out, "list "+r.ID+" on "+stepName(page, step)+" compiles with no options (its option source)")
		}
	}
	return out
}

var reButtonRequest = regexp.MustCompile(`apex\.submit\(\{request:'([^']+)'`)
var reProtected = regexp.MustCompile(`"protected":"([^"]*)"`)

// pressIssues presses the drawn step's draft and forward buttons on fake-cdc
// over HTTP, as the page script does (POST /cdc/wwv_flow.accept with p_json),
// and lists what goes wrong: a button CDC draws that the map has no action for
// (the worker would press a request CDC does not have), no draft or forward
// button, or a press fake-cdc refuses or does not send anywhere. Every list is
// sent with its first real option, so a list with no options is refused too.
func pressIssues(ctx context.Context, client *http.Client, base string, p cdcmap.Page, page, step, session string) []string {
	path, _ := fakecdc.ProofFormPath(step, session)
	var issues []string
	for i, kind := range []string{"draft", "forward"} {
		body, err := fetch(ctx, client, http.MethodGet, base+path, nil)
		if err != nil {
			return append(issues, err.Error()+" ("+stepName(page, step)+")")
		}
		text := html.UnescapeString(body)
		var drawn []string
		for _, m := range reButtonRequest.FindAllStringSubmatch(text, -1) {
			drawn = append(drawn, m[1])
		}
		if i == 0 {
			for _, req := range drawn {
				if !mapHasRequest(p, req) {
					issues = append(issues, "CDC's button "+req+" on "+stepName(page, step)+" has no action in the map")
				}
			}
		}
		req := ""
		for _, d := range drawn {
			if isDraft := strings.Contains(strings.ToLower(d), "draft"); isDraft == (kind == "draft") && mapHasRequest(p, d) {
				req = d
				break
			}
		}
		if req == "" {
			issues = append(issues, "no "+kind+" action of the map is drawn on "+stepName(page, step))
			continue
		}
		var items []map[string]string
		found := cgp.DiscoverItems(body, "P"+page+"_")
		ids := make([]string, 0, len(found))
		for id := range found {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			it := found[id]
			v := it.Value
			if it.Kind == "select" && v == "" {
				if real := cdcmap.RealOptions(it.OptionValues()); len(real) > 0 {
					v = real[0]
				}
			}
			items = append(items, map[string]string{"n": id, "v": v})
		}
		prot := ""
		if m := reProtected.FindStringSubmatch(text); m != nil {
			prot = m[1]
		}
		read := cgp.ReadItems(body, []string{"pPageSubmissionId", "pInstance"})
		items = withPageLookups(ctx, client, base, page, read["pInstance"], text, items)
		pj, _ := json.Marshal(map[string]any{"pageItems": map[string]any{"itemsToSubmit": items, "protected": prot}})
		form := url.Values{"p_flow_id": {"101"}, "p_flow_step_id": {page}, "p_instance": {read["pInstance"]}, "p_request": {req},
			"p_page_submission_id": {read["pPageSubmissionId"]}, "p_json": {string(pj)}}
		answer, err := fetch(ctx, client, http.MethodPost, base+"/cdc/wwv_flow.accept", form)
		if err != nil {
			return append(issues, err.Error()+" ("+req+" on "+stepName(page, step)+")")
		}
		res, err := cgp.ParseResponse(answer)
		switch {
		case err != nil:
			issues = append(issues, "fake-cdc's answer to "+req+" on "+stepName(page, step)+": "+err.Error())
		case len(res.Errors) > 0:
			issues = append(issues, "fake-cdc refused "+req+" on "+stepName(page, step)+": "+strings.Join(res.Errors, "; "))
		case res.RedirectURL == "":
			issues = append(issues, "fake-cdc took "+req+" on "+stepName(page, step)+" but sent nowhere")
		}
	}
	return issues
}

var reFakeContext = regexp.MustCompile(`window\.__fake=(\{.*?\});</script>`)

// withPageLookups runs the lookups fake-cdc's page declares for the items sent
// (window.__fake.das, kind "ajax"), as the page script does on a change, and sends
// what they fill. 52.2's city fills the hidden province code, and fake-cdc refuses
// Next without it, as CDC does (2026-12-09, known-issues #525): a press of
// discovered values alone, with no lookup, was refused. A lookup that fails adds
// nothing; the press then shows what fake-cdc says.
func withPageLookups(ctx context.Context, client *http.Client, base, page, instance, text string, items []map[string]string) []map[string]string {
	m := reFakeContext.FindStringSubmatch(text)
	if m == nil {
		return items
	}
	var fc struct {
		DAs []struct {
			Item    string `json:"item"`
			Kind    string `json:"kind"`
			Process string `json:"process"`
		} `json:"das"`
	}
	if json.Unmarshal([]byte(m[1]), &fc) != nil {
		return items
	}
	at := map[string]int{}
	for i, it := range items {
		at[it["n"]] = i
	}
	for _, da := range fc.DAs {
		i, sent := at[da.Item]
		if da.Kind != "ajax" || !sent || items[i]["v"] == "" {
			continue
		}
		form := url.Values{"p_flow_id": {"101"}, "p_flow_step_id": {page}, "p_instance": {instance},
			"p_request": {"APPLICATION_PROCESS=" + da.Process}, "p_arg_names": {da.Item}, "p_arg_values": {items[i]["v"]}}
		answer, err := fetch(ctx, client, http.MethodPost, base+"/cdc/wwv_flow.ajax", form)
		if err != nil {
			continue
		}
		var res struct {
			Item []struct {
				ID    string `json:"id"`
				Value string `json:"value"`
			} `json:"item"`
		}
		if json.Unmarshal([]byte(answer), &res) != nil {
			continue
		}
		for _, it := range res.Item {
			if j, ok := at[it.ID]; ok {
				items[j]["v"] = it.Value
			} else {
				at[it.ID] = len(items)
				items = append(items, map[string]string{"n": it.ID, "v": it.Value})
			}
		}
	}
	return items
}

func mapHasRequest(p cdcmap.Page, req string) bool {
	for _, a := range p.Actions {
		if a.Request == req {
			return true
		}
		for _, alt := range a.Alternatives {
			if alt == req {
				return true
			}
		}
	}
	return false
}

// fetch is one capped request to the in-process fake (form is a POST's body).
func fetch(ctx context.Context, client *http.Client, method, u string, form url.Values) (string, error) {
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequestWithContext(ctx, method, u, rd)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	}
	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fake-cdc did not answer: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, proofMaxBody))
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fake-cdc answered %d", res.StatusCode)
	}
	return string(body), nil
}

// pageSteps are the sub-steps the page has for account ("" when it has none).
func pageSteps(p cdcmap.Page, account string) []string {
	seen := map[string]bool{}
	for _, f := range p.Fields {
		for key := range f.Variants {
			if strings.HasPrefix(key, "NOR:") && account != cdcmap.AccountNormal {
				continue
			}
			seen[cdcmap.PlainStep(key)] = true
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

func stepName(page, step string) string {
	if step == "" {
		return "page " + page
	}
	return "step " + step
}

// gatesBlock says why the recorded gates do not allow a release ("" when they do):
// gates 1 to 3 passed, and gate 4 passed or not applicable.
func gatesBlock(gs []GateResult) string {
	seen := map[int]GateResult{}
	for _, g := range gs {
		seen[g.Gate] = g
	}
	for n := 1; n <= 4; n++ {
		g, ok := seen[n]
		switch {
		case !ok:
			return fmt.Sprintf("gate %d did not run: nothing is released without the four gates", n)
		case g.Passed:
		case n == 4 && g.Skipped:
		default:
			return fmt.Sprintf("gate %d (%s) did not pass: %s", n, g.Name, g.Detail)
		}
	}
	return ""
}

// proofAccount is the account type gate 3 draws the page for: the evidence's.
func proofAccount(evidence []Evidence) string {
	if needsAccount(evidence) == cdcmap.AccountNormal {
		return cdcmap.AccountNormal
	}
	return "ASN"
}

// offlineGates runs gates 1 to 3 for a candidate the guard already holds for the
// owner, so the draft says what they found. It changes no status.
func (r *Runner) offlineGates(ctx context.Context, base, candidate *cdcmap.Snapshot, page string, evidence []Evidence, readings []cdcmap.Observation, mapFor func(string) *cdcmap.Snapshot) []GateResult {
	g1 := SchemaGuardGate(base, candidate)
	out := []GateResult{g1}
	if !g1.Passed {
		return out
	}
	rp := Replay(base, candidate, page, evidence, readings, mapFor)
	out = append(out, GateResult{Gate: 2, Name: gateReplay, Passed: rp.Passed, Detail: rp.Detail})
	if !rp.Passed {
		return out
	}
	return append(out, BehaviourGate(ctx, base, candidate, page, proofAccount(evidence)))
}
