package steps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/fakecdc"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// fakeCDCProbe is the probe's view of fake-cdc over HTTP (probeCDC): page 56 and
// home go through the live probe's own parsers (hubState, cgp.ParseHome), form pages
// are read with cgp.DiscoverItems, and drafts are posted to wwv_flow.accept as CDC's
// page script posts them. fake-cdc draws no visibility, so every drawn item reads as
// shown. Every POST is held to draftGuard first, as the live probe's tab is
// (submit_guard.go).
type fakeCDCProbe struct {
	client        *http.Client
	base, session string
	posts         []string // page/request of every POST sent
}

var (
	reFakeRequest   = regexp.MustCompile(`apex\.submit\(\{request:'([^']+)'`)
	reFakeProtected = regexp.MustCompile(`"protected":"([^"]*)"`)
	reFakeGroup     = regexp.MustCompile(`<div id="([A-Z0-9_]+)" class="(radio|checkbox)_group">(.*?)</div>`)
	reFakeChoice    = regexp.MustCompile(`<input type="(?:radio|checkbox)" id="[^"]+" name="[^"]+" value="([^"]*)"( checked)?( disabled)?`)
)

// fakeItems: cgp.DiscoverItems, with a radio or tick group read as one item (its
// name, the checked value), as APEX reads it on CDC; its inputs (NAME_0, NAME_1) are
// not items of their own. Required is CDC's mark on the item's container
// (is-required), as the live reading takes it.
func fakeItems(body, prefix string) map[string]cgp.ItemSpec {
	found := cgp.DiscoverItems(body, prefix)
	text := html.UnescapeString(body)
	marked := func(name string) bool { return strings.Contains(text, `is-required" id="`+name+`_CONTAINER"`) }
	for id, spec := range found {
		spec.Required = spec.Required || marked(id)
		found[id] = spec
	}
	for _, g := range reFakeGroup.FindAllStringSubmatch(text, -1) {
		name := g[1]
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		spec := cgp.ItemSpec{ID: name, Kind: g[2], Required: marked(name)}
		var checked []string
		for i, c := range reFakeChoice.FindAllStringSubmatch(g[3], -1) {
			delete(found, fmt.Sprintf("%s_%d", name, i))
			if c[2] != "" {
				checked = append(checked, c[1])
			}
			spec.Readonly = spec.Readonly || c[3] != ""
		}
		spec.Value = strings.Join(checked, ":")
		found[name] = spec
	}
	return found
}

func (f *fakeCDCProbe) do(ctx context.Context, method, path string, form url.Values) (string, error) {
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, f.base+path, rd)
	if err != nil {
		return "", err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := f.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s %s: %d", method, path, res.StatusCode)
	}
	return string(b), err
}

func (f *fakeCDCProbe) Read(ctx context.Context, step string, _ map[string]string) ([]cgp.PageSchemaItem, error) {
	path, ok := fakecdc.ProofFormPath(step, f.session)
	if !ok {
		return nil, errors.New("unknown step")
	}
	body, err := f.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	page, _, _ := strings.Cut(step, ".")
	var out []cgp.PageSchemaItem
	for id, it := range fakeItems(body, "P"+page+"_") {
		out = append(out, cgp.PageSchemaItem{ID: id, Kind: it.Kind, Value: it.Value, Visible: true, Required: it.Required, Readonly: it.Readonly})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("page %s came back empty", step)
	}
	return out, nil
}

func (f *fakeCDCProbe) Draft(ctx context.Context, step string, items map[string]string, _ ...string) error {
	path, _ := fakecdc.ProofFormPath(step, f.session)
	body, err := f.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	page, _, _ := strings.Cut(step, ".")
	text := html.UnescapeString(body)
	request := ""
	for _, m := range reFakeRequest.FindAllStringSubmatch(text, -1) {
		if draftGuard.allows(page, m[1]) {
			request = m[1]
		}
	}
	if request == "" {
		return errors.New("no Save As Draft the guard allows is drawn on " + step)
	}
	found := fakeItems(body, "P"+page+"_")
	for id := range items {
		if _, drawn := found[id]; !drawn {
			return errors.New(id + " is not drawn on " + step)
		}
	}
	ids := make([]string, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var list []map[string]string
	for _, id := range ids {
		v := found[id].Value
		if nv, ok := items[id]; ok {
			v = nv
		}
		list = append(list, map[string]string{"n": id, "v": v})
	}
	prot := ""
	if m := reFakeProtected.FindStringSubmatch(text); m != nil {
		prot = m[1]
	}
	pj, _ := json.Marshal(map[string]any{"pageItems": map[string]any{"itemsToSubmit": list, "protected": prot}})
	read := cgp.ReadItems(body, []string{"pPageSubmissionId", "pInstance"})
	f.posts = append(f.posts, page+"/"+request)
	answer, err := f.do(ctx, http.MethodPost, "/cdc/wwv_flow.accept", url.Values{"p_flow_id": {"101"}, "p_flow_step_id": {page}, "p_instance": {read["pInstance"]},
		"p_request": {request}, "p_page_submission_id": {read["pPageSubmissionId"]}, "p_json": {string(pj)}})
	if err != nil {
		return err
	}
	res, err := cgp.ParseResponse(answer)
	if err != nil {
		return err
	}
	if len(res.Errors) > 0 {
		return errors.New(strings.Join(res.Errors, "; "))
	}
	return nil
}

func (f *fakeCDCProbe) Hub(ctx context.Context) (*ProbeHubState, error) {
	body, err := f.do(ctx, http.MethodGet, cgp.HubPath+"?session="+f.session, nil)
	if err != nil {
		return nil, err
	}
	return hubState(body)
}

func (f *fakeCDCProbe) Locked(ctx context.Context) (bool, error) {
	body, err := f.do(ctx, http.MethodGet, cgp.HomeURL(f.session), nil)
	if err != nil {
		return true, err
	}
	st, err := cgp.ParseHome(body, "")
	if err != nil {
		return true, err
	}
	return st.LockedForTests(), nil
}

// fakeCDCForProbe starts fake-cdc with the shipped map and a signed-in Sahulat
// account (page 50 done, nothing on the form), with the scenario set.
func fakeCDCForProbe(t *testing.T, sc fakecdc.Scenario) (*fakeCDCProbe, func() []fakecdc.Event) {
	t.Helper()
	fake := fakecdc.NewForMap(nil, cdcmap.Baseline())
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	sid := fake.ProofSignIn(cgp.AccountAsaan)
	sc.CNIC = "9000000000001" // ProofSignIn's Sahulat account
	raw, _ := json.Marshal(sc)
	res, err := srv.Client().Post(srv.URL+"/_admin/scenario", "application/json", bytes.NewReader(raw))
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("scenario: %v", err)
	}
	res.Body.Close()
	f := &fakeCDCProbe{client: srv.Client(), base: srv.URL, session: sid}
	events := func() []fakecdc.Event {
		res, err := srv.Client().Get(srv.URL + "/_admin/events")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out []fakecdc.Event
		_ = json.NewDecoder(res.Body).Decode(&out)
		return out
	}
	return f, events
}

// probeOnCDC stands in for DraftProbe after its sign-in: the same dispatch of the
// probe and restore modes, on c, with the account's checks DraftProbe makes before.
func probeOnCDC(c probeCDC, fp string, calls *int) func(context.Context, RuntimeConfig, string, string, string, []ProbeTrigger) (*ProbeReport, error) {
	return func(ctx context.Context, rc RuntimeConfig, _ string, last4, mode string, triggers []ProbeTrigger) (*ProbeReport, error) {
		*calls++
		rep := &ProbeReport{Account: last4, Type: cgp.AccountAsaan, At: time.Now().UTC()}
		if !probeAutomatedRun(ctx) {
			return rep, errors.New("the weekly run is not marked automated")
		}
		if err := automatedRefusal(last4, mode); err != nil {
			return rep, err
		}
		switch mode {
		case "probe":
			return rep, runProbe(ctx, rc.Store, rc.TestAccountSealer, c, last4, fp, triggers, rep)
		case "restore":
			base, steps, err := loadPending(ctx, rc.Store, rc.TestAccountSealer, fp)
			if err != nil {
				return rep, err
			}
			if base == nil {
				rep.Restored = "nothing pending"
				return rep, nil
			}
			return rep, probeFinish(ctx, rc.Store, c, fp, base, steps, rep)
		}
		return rep, errors.New("mode " + mode)
	}
}

// probeStores: Memory always, Postgres (a schema of its own) when
// KYC_TEST_DATABASE_URL is set, as the store tests.
func probeStores(t *testing.T) map[string]func(*testing.T) store.Store {
	out := map[string]func(*testing.T) store.Store{"memory": func(*testing.T) store.Store { return store.NewMemory() }}
	if dsn := os.Getenv("KYC_TEST_DATABASE_URL"); dsn != "" {
		out["postgres"] = func(t *testing.T) store.Store { return probePostgres(t, dsn) }
	}
	return out
}

func probePostgres(t *testing.T, dsn string) store.Store {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	t.Cleanup(func() { admin.Close(context.Background()) })
	schema := "probe_test_" + store.NewID()
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	p, err := store.NewPostgres(ctx, u.String())
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.Close()
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	return p
}

// weeklyHarness replaces the CDC visit and the account lookup, and catches the
// owner's emails.
type weeklyHarness struct {
	subjects, texts []string
	calls           int
}

func newWeeklyHarness(t *testing.T, c probeCDC, fp string) *weeklyHarness {
	t.Helper()
	h := &weeklyHarness{}
	oldFn, oldID := weeklyProbeFn, weeklyIdentityFn
	t.Cleanup(func() { weeklyProbeFn, weeklyIdentityFn = oldFn, oldID; SetOwnerAlert(nil) })
	weeklyProbeFn = probeOnCDC(c, fp, &h.calls)
	weeklyIdentityFn = func(context.Context, RuntimeConfig, string, string) (string, error) { return fp, nil }
	SetOwnerAlert(func(_ context.Context, subject, text string) error {
		h.subjects, h.texts = append(h.subjects, subject), append(h.texts, text)
		return nil
	})
	return h
}

// tuesday11 is inside the default slot (Tue 11:00 Karachi): 2026-12-08 11:05 PKT.
var tuesday11 = time.Date(2026, 12, 8, 6, 5, 0, 0, time.UTC)

func mustSlot(t *testing.T) store.DraftProbeSlot {
	t.Helper()
	s, err := WeeklyProbeSlot(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// seedProbeAnswers saves answers on the fake account first, so the restore has
// something to put back: retired, zakat deductible, not a US person.
func seedProbeAnswers(t *testing.T, f *fakeCDCProbe) {
	t.Helper()
	for step, items := range map[string]map[string]string{"54.1": {"P54_SOURCE_EARNING_INCOME": "P013"}, "54.4": {"P54_ZAKAT_STATUS": "5"}, "55.1": {"P55_USA_PERSON": "N"}} {
		if err := f.Draft(context.Background(), step, items); err != nil {
			t.Fatalf("seed %s: %v", step, err)
		}
	}
	f.posts = nil
}

// Phase B2 deliverable 2 (2026-12-07): the weekly run on fake-cdc, from the worker's
// tick. With CDC as the map says, nothing differs and nobody is emailed; with page 56
// changed (fake-cdc lists FATCA's W-9, 76, as required on zakat 6), the drift is found,
// logged in the record and emailed. Either way every draft is put back and read equal,
// the sealed copy is cleared, and only Save As Draft on pages 54 and 55 reached CDC.
func TestWeeklyProbeOnFakeCDCFindsPage56DriftAndRestores(t *testing.T) {
	cases := []struct {
		name  string
		drift []fakecdc.DocDrift
		want  []string
	}{
		{"as the map says", nil, nil},
		{"page 56 changed", []fakecdc.DocDrift{{Item: "P54_ZAKAT_STATUS", Value: "6", Page: "76", Need: "required"}},
			[]string{"P54_ZAKAT_STATUS=6: page 56 document 76: CDC absent -> required, the map absent -> absent"}},
	}
	for storeName, open := range probeStores(t) {
		for _, c := range cases {
			t.Run(storeName+"/"+c.name, func(t *testing.T) {
				ctx := context.Background()
				st := open(t)
				repo := st.(store.ManagedRepository)
				f, events := fakeCDCForProbe(t, fakecdc.Scenario{DocDrift: c.drift})
				seedProbeAnswers(t, f)
				before, _, err := probeReadAll(ctx, f)
				if err != nil {
					t.Fatal(err)
				}
				hubBefore, err := f.Hub(ctx)
				if err != nil {
					t.Fatal(err)
				}
				seen := len(events())
				h := newWeeklyHarness(t, f, "fp2009")
				rc := RuntimeConfig{Store: st, TestAccountSealer: probeSealer(t)}

				weeklyProbeTick(ctx, rc, repo, "", mustSlot(t), tuesday11)

				rec, err := store.LoadCDCDraftProbe(ctx, repo)
				if err != nil {
					t.Fatal(err)
				}
				wantStatus := store.DraftProbeCompleted
				if len(c.want) > 0 {
					wantStatus = store.DraftProbeDrift
				}
				if h.calls != 1 || rec.Status != wantStatus || rec.Restored != "equal" || rec.Paused != "" || rec.Week != "2026-W50" {
					t.Fatalf("record %+v after %d calls", rec, h.calls)
				}
				if strings.Join(rec.Drift, "\n") != strings.Join(c.want, "\n") {
					t.Fatalf("drift:\n%s\nwant:\n%s", strings.Join(rec.Drift, "\n"), strings.Join(c.want, "\n"))
				}
				switch {
				case len(c.want) == 0 && len(h.subjects) != 0:
					t.Fatalf("emailed with nothing to say: %v", h.subjects)
				case len(c.want) > 0 && (len(h.subjects) != 1 || !strings.Contains(h.subjects[0], "differ from the map") || !strings.Contains(h.texts[0], c.want[0])):
					t.Fatalf("the owner's email: %v %v", h.subjects, h.texts)
				}
				for _, text := range h.texts {
					if strings.Contains(text, "9000000000001") || strings.Contains(text, "fp2009") {
						t.Fatalf("an identifier reached the email: %s", text)
					}
				}
				// Put back: every reading and page 56 as before; no sealed copy kept.
				after, _, err := probeReadAll(ctx, f)
				if err != nil {
					t.Fatal(err)
				}
				for k := range before {
					if d := probeDifferent(before[k], after[k]); len(d) > 0 {
						t.Fatalf("%s not restored: %v", k, d)
					}
				}
				if before["54.4"]["P54_ZAKAT_STATUS"].Value != "5" {
					t.Fatal("the seed did not take")
				}
				hubAfter, _ := f.Hub(ctx)
				if d := docDiff(hubBefore, hubAfter); len(d) > 0 {
					t.Fatalf("page 56 not restored: %v", d)
				}
				if probeSealedKept(ctx, st, "fp2009") || probeHolds(ctx, st, "fp2009", tuesday11.Add(time.Hour)) != "" {
					t.Fatal("the account is still held")
				}
				// Only Save As Draft on 54 and 55 reached fake-cdc.
				for _, p := range f.posts {
					page, req, _ := strings.Cut(p, "/")
					if !weeklyProbePages[page] || !strings.HasPrefix(req, "Save_as_Draft") {
						t.Fatalf("sent %s", p)
					}
				}
				drafts := 0
				for _, e := range events()[seen:] {
					if e.Kind == "get" {
						continue
					}
					if e.Kind != "accept" || !strings.HasPrefix(e.Outcome, "draft_") || !weeklyProbePages[e.Page] {
						t.Fatalf("fake-cdc saw %+v", e)
					}
					drafts++
				}
				if drafts == 0 || drafts != len(f.posts) {
					t.Fatalf("%d drafts on fake-cdc, %d sent", drafts, len(f.posts))
				}
				// Once a week: the next minutes and hours of the slot start nothing.
				weeklyProbeTick(ctx, rc, repo, "", mustSlot(t), tuesday11.Add(time.Hour))
				if h.calls != 1 {
					t.Fatal("a second run in the same week")
				}
			})
		}
	}
}
