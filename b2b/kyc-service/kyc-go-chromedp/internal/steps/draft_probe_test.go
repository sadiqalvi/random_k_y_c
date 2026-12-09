package steps

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// fakeProbe is CDC for the rules: saved answers by step. Saving a new occupation drops
// the employer and lists the retirement proof, as CDC does.
type fakeProbe struct {
	saved       map[string]map[string]string
	drafts      []string
	locked      bool
	stuck       bool // the employer never comes back
	closesHub   bool
	failRestore bool
	cancel      context.CancelFunc
}

func newFakeProbe() *fakeProbe {
	f := &fakeProbe{saved: map[string]map[string]string{}}
	for _, p := range probeSteps {
		f.saved[p.Page+"."+p.Step] = map[string]string{"P" + p.Page + "_OTHER": "kept"}
	}
	f.saved["54.1"] = map[string]string{"P54_SOURCE_EARNING_INCOME": "P002", "P54_NAME_OF_EMPLOYER_BUSINESS": "Secret Trading", "P54_FUND_PROVIDER": ""}
	f.saved["54.4"] = map[string]string{"P54_ZAKAT_STATUS": "7"}
	return f
}
func (f *fakeProbe) Read(_ context.Context, step string, _ map[string]string) ([]cgp.PageSchemaItem, error) {
	var out []cgp.PageSchemaItem
	for id, v := range f.saved[step] {
		out = append(out, cgp.PageSchemaItem{ID: id, Kind: "text", Value: v, Visible: true})
	}
	return out, nil
}
func (f *fakeProbe) Draft(ctx context.Context, step string, items map[string]string, _ ...string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if f.failRestore && len(f.drafts) > 0 {
		return errors.New("CDC said no")
	}
	b, _ := json.Marshal(items)
	f.drafts = append(f.drafts, step+" "+string(b))
	for k, v := range items {
		f.saved[step][k] = v
	}
	if items["P54_SOURCE_EARNING_INCOME"] == "P013" {
		f.saved[step]["P54_NAME_OF_EMPLOYER_BUSINESS"] = ""
	}
	if f.stuck {
		f.saved["54.1"]["P54_NAME_OF_EMPLOYER_BUSINESS"] = ""
	}
	if f.cancel != nil {
		f.cancel()
	}
	return nil
}
func (f *fakeProbe) Hub(context.Context) (*ProbeHubState, error) {
	h := &ProbeHubState{ForwardFound: true, ForwardDisabled: f.closesHub && len(f.drafts) > 0}
	h.Docs = append(h.Docs, ProbeDoc{Page: "67", Label: "CNIC front", Required: true, Uploaded: true})
	if f.saved["54.1"]["P54_SOURCE_EARNING_INCOME"] == "P013" {
		h.Docs = append(h.Docs, ProbeDoc{Page: "74", Label: "Retirement", Required: true})
	}
	return h, nil
}
func (f *fakeProbe) Locked(context.Context) (bool, error) { return f.locked, nil }

func probeSealer(t *testing.T) store.DocumentSealer {
	t.Helper()
	kms, err := vault.NewLocalKMS(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	return vault.NewBlobSealer(kms)
}

func trig(t *testing.T, raw string) ProbeTrigger {
	t.Helper()
	x, err := ParseProbeTrigger(raw)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestDraftProbeRestoresAndClears(t *testing.T) {
	st, f, rep := store.NewMemory(), newFakeProbe(), &ProbeReport{}
	if err := runProbe(context.Background(), st, probeSealer(t), f, "2009", "fp", []ProbeTrigger{trig(t, "occupation:P013")}, rep); err != nil {
		t.Fatal(err)
	}
	if f.saved["54.1"]["P54_SOURCE_EARNING_INCOME"] != "P002" || f.saved["54.1"]["P54_NAME_OF_EMPLOYER_BUSINESS"] != "Secret Trading" {
		t.Fatalf("not restored: %v", f.saved["54.1"])
	}
	if rep.Restored != "equal" || len(rep.Saved["P54_SOURCE_EARNING_INCOME=P013"].Docs) != 2 {
		t.Fatalf("report %+v", rep)
	}
	if b, _, err := loadPending(context.Background(), st, probeSealer(t), "fp"); err != nil || b != nil {
		t.Fatalf("pending left: %v %v", b, err)
	}
	if raw, _ := json.Marshal(rep); strings.Contains(string(raw), "Secret Trading") || strings.Contains(string(raw), "kept") {
		t.Fatalf("a typed value reached the report: %s", raw)
	}
}

func TestDraftProbeCancelledRunStillRestores(t *testing.T) {
	st, f, rep := store.NewMemory(), newFakeProbe(), &ProbeReport{}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	_ = runProbe(ctx, st, probeSealer(t), f, "2009", "fp", []ProbeTrigger{trig(t, "occupation:P013")}, rep)
	if f.saved["54.1"]["P54_SOURCE_EARNING_INCOME"] != "P002" || rep.Restored != "equal" {
		t.Fatalf("a cancelled run left %v (%s)", f.saved["54.1"], rep.Restored)
	}
}

func TestDraftProbeKeepsThePendingRecordWhenNotRestored(t *testing.T) {
	for name, set := range map[string]func(*fakeProbe){"differs": func(f *fakeProbe) { f.stuck = true }, "refused": func(f *fakeProbe) { f.failRestore = true }} {
		st, f, rep := store.NewMemory(), newFakeProbe(), &ProbeReport{}
		set(f)
		tr := []ProbeTrigger{trig(t, "occupation:P013"), trig(t, "fatca:Y")}
		err := runProbe(context.Background(), st, probeSealer(t), f, "2009", "fp", tr, rep)
		if err == nil || !strings.Contains(err.Error(), "NOT RESTORED") {
			t.Fatalf("%s: %v", name, err)
		}
		base, steps, err := loadPending(context.Background(), st, probeSealer(t), "fp")
		if err != nil || base["54.1"]["P54_NAME_OF_EMPLOYER_BUSINESS"].Value != "Secret Trading" || len(steps) != 1 {
			t.Fatalf("%s: the old answers are lost: %v", name, err)
		}
		// Sealed: the database never holds them in the clear.
		_ = st.ManagedUpdate(context.Background(), probeKey("fp"), func(r *json.RawMessage) error {
			if strings.Contains(string(*r), "Secret") {
				t.Fatalf("%s: the record is not sealed", name)
			}
			return nil
		})
		// And nothing new starts.
		if err := runProbe(context.Background(), st, probeSealer(t), newFakeProbe(), "2009", "fp", tr, &ProbeReport{}); err == nil || !strings.Contains(err.Error(), "not restored yet") {
			t.Fatalf("%s: a new probe started: %v", name, err)
		}
	}
}

func TestDraftProbeRefusals(t *testing.T) {
	ctx := context.Background()
	f := newFakeProbe()
	f.locked = true
	if err := runProbe(ctx, store.NewMemory(), probeSealer(t), f, "2009", "fp", []ProbeTrigger{trig(t, "occupation:P013")}, &ProbeReport{}); err == nil || len(f.drafts) != 0 {
		t.Fatal("a submitted account was written")
	}
	f = newFakeProbe()
	if err := runProbe(ctx, store.NewMemory(), probeSealer(t), f, "9899", "fp", []ProbeTrigger{trig(t, "zakat:6")}, &ProbeReport{}); err == nil || len(f.drafts) != 0 {
		t.Fatal("zakat was probed on 9899")
	}
	f = newFakeProbe()
	if err := runProbe(ctx, store.NewMemory(), nil, f, "2009", "fp", []ProbeTrigger{trig(t, "occupation:P013")}, &ProbeReport{}); err == nil || len(f.drafts) != 0 {
		t.Fatal("wrote without a sealer")
	}
	f = newFakeProbe()
	f.closesHub = true
	if err := runProbe(ctx, store.NewMemory(), probeSealer(t), f, "2009", "fp", []ProbeTrigger{trig(t, "occupation:P013"), trig(t, "fatca:Y")}, &ProbeReport{}); err == nil || strings.Contains(strings.Join(f.drafts, " "), "P55_USA_PERSON") {
		t.Fatalf("the run went on after Submit Asset Class closed: %v", err)
	}
	t.Setenv("KYC_CDC_DRAFT_PROBE_CLOSED", "continue")
	f = newFakeProbe()
	f.closesHub = true
	if err := runProbe(ctx, store.NewMemory(), probeSealer(t), f, "9899", "fp", []ProbeTrigger{trig(t, "occupation:P013"), trig(t, "occupation:P015+FATHER")}, &ProbeReport{}); err != nil || f.saved["54.1"]["P54_SOURCE_EARNING_INCOME"] != "P002" || f.saved["54.1"]["P54_FUND_PROVIDER"] != "" {
		t.Fatalf("continue past a closed button: %v %v", err, f.saved["54.1"])
	}
	for _, bad := range []string{"", "zakat:6+FATHER", "P013", "occupation:", "password:x", "occupation:P013;drop"} {
		if _, err := ParseProbeTrigger(bad); err == nil {
			t.Errorf("trigger %q taken", bad)
		}
	}
	t.Setenv("KYC_CDC_DRAFT_PROBE", "")
	if _, err := DraftProbe(ctx, RuntimeConfig{}, "", "2009", "read", nil); err == nil {
		t.Error("on by default")
	}
	t.Setenv("KYC_CDC_DRAFT_PROBE", "on")
	if _, err := DraftProbe(ctx, RuntimeConfig{}, "", "2509", "read", nil); err == nil || !strings.Contains(err.Error(), "only 2009 and 9899") {
		t.Errorf("another account: %v", err)
	}
}

func TestDraftGuard(t *testing.T) {
	for _, d := range [][2]string{{"54", "Next_profession"}, {"54", "Proceed_mobile"}, {"55", "Proceed_mobile_FATCA"}, {"62", "Submit"}, {"62", "Draft"}, {"62", "Submit_Update"}, {"86", "Update"}, {"86", "Submit"}, {"113", "Save"}, {"50", "Save_as_Draft"}, {"54", ""}, {"52", "Save_as_Draft_fatca"}} {
		if draftGuard.allows(d[0], d[1]) {
			t.Errorf("guard allows %v", d)
		}
	}
	for p, rs := range draftGuard {
		for r := range rs {
			if !draftGuard.allows(p, r) {
				t.Errorf("guard refuses its own %s %s", p, r)
			}
		}
	}
	// Never allowed, even when listed.
	if (submitGuard{"86": {"Update": true}, "62": {"Submit": true}}).allows("86", "Update") {
		t.Error("a listed submit is allowed")
	}
	s := &liveBrowserSession{guard: draftGuard}
	form := func(page, req string) captured {
		return captured{ContentType: "application/x-www-form-urlencoded", Body: url.Values{"p_flow_step_id": {page}, "p_request": {req}}.Encode()}
	}
	if pass, err := s.guardBody(form("54", "Save_as_Draft_zakat"), cgp.SubmitSpec{}); err != nil || !s.guardPass {
		t.Fatal(err)
	} else if pass(); s.guardPass {
		t.Fatal("the pass stays open")
	}
	for name, c := range map[string]captured{"submit in the page's body": form("62", "Submit"), "no body": {}, "json": {ContentType: "application/json", Body: "{}"},
		"two requests": {ContentType: "application/x-www-form-urlencoded", Body: "p_flow_step_id=54&p_request=Save_as_Draft_zakat&p_request=Submit"}} {
		if _, err := s.guardBody(c, cgp.SubmitSpec{}); err == nil {
			t.Errorf("%s was let through", name)
		}
	}
	mp := captured{ContentType: "multipart/form-data; boundary=X", Body: "--X\r\nContent-Disposition: form-data; name=\"p_flow_step_id\"\r\n\r\n55\r\n--X\r\nContent-Disposition: form-data; name=\"p_request\"\r\n\r\nSave_as_Draft_fatca\r\n--X--\r\n"}
	if _, err := s.guardBody(mp, cgp.SubmitSpec{}); err != nil {
		t.Error(err)
	}
	bg := func(page, req string) bool {
		return backgroundAllowed(map[string]bool{"54": true}, "application/x-www-form-urlencoded", url.Values{"p_flow_step_id": {page}, "p_request": {req}}.Encode())
	}
	if !bg("54", "PLUGIN=abc") || bg("50", "PLUGIN=abc") || bg("54", "Submit") || backgroundAllowed(map[string]bool{"54": true}, "", "") {
		t.Error("the background rule")
	}
	// A once-press goes once, and no other.
	s.guardOnce = map[string]bool{"55/Next_FATCA": true}
	if s.guardSpec(cgp.SubmitSpec{PageID: "55", Request: "Next_FATCA"}) != nil || s.guardSpec(cgp.SubmitSpec{PageID: "55", Request: "Proceed"}) == nil {
		t.Error("the once-press rule")
	}
	if pass, err := s.guardBody(form("55", "Next_FATCA"), cgp.SubmitSpec{}); err != nil {
		t.Error(err)
	} else {
		pass()
	}
	if _, err := s.guardBody(form("55", "Next_FATCA"), cgp.SubmitSpec{}); err == nil {
		t.Error("a once-press went twice")
	}
	t.Setenv("KYC_PROBE_RELIGION", "")
	if probeReligion(context.Background(), RuntimeConfig{}, s, newFakeProbe(), "", "", "9899", "fp", &ProbeReport{Type: cgp.AccountNormal}) == nil {
		t.Error("a religion was made up")
	}
	t.Setenv("KYC_PROBE_RELIGION", "X")
	if probeReligion(context.Background(), RuntimeConfig{}, s, newFakeProbe(), "", "", "2009", "fp", &ProbeReport{Type: cgp.AccountAsaan}) == nil {
		t.Error("another account's religion may be written")
	}
	for _, x := range [][2]string{{"2009", cgp.AccountNormal}, {"9899", cgp.AccountAsaan}} {
		if probeSwitch(context.Background(), RuntimeConfig{}, s, newFakeProbe(), cgp.IdentityContext{}, "", "", x[0], "fp", cgp.AccountNormal, cgp.AccountAsaan, &ProbeReport{Type: x[1]}) == nil {
			t.Errorf("%v may be switched", x)
		}
	}
	if probeIssueDate(context.Background(), s, newFakeProbe(), cgp.IdentityContext{}, "2009", &ProbeReport{Type: cgp.AccountNormal}) == nil {
		t.Error("another account's date may be sent")
	}
	for page, want := range map[string]bool{`<b onclick="apex.submit({request:'Proceed_mobile',validate:true});">`: true, `request:&#x27;Proceed_mobile&#x27;`: true, `request:'Proceed_Biometric'`: false, `request:'Proceed'`: false, `request:'Proceed_mobile_1'`: false} {
		if drawsProceed(page) != want {
			t.Errorf("drawsProceed(%s)", page)
		}
	}
	if probeOpenForm(context.Background(), RuntimeConfig{}, s, newFakeProbe(), cgp.IdentityContext{}, "2009", "fp", &ProbeReport{Type: cgp.AccountNormal}) == nil {
		t.Error("another account's form may be opened")
	}
	if probePage52(context.Background(), RuntimeConfig{}, s, context.Background(), newFakeProbe(), "", "", "2009", "fp", &ProbeReport{Type: cgp.AccountNormal}) == nil {
		t.Error("another account's page 52 may be pressed")
	}
	t.Setenv("KYC_PROBE_COPY", "kept")
	if probeFixForm(context.Background(), RuntimeConfig{}, s, newFakeProbe(), "", "", "2009", "fp", &ProbeReport{Type: cgp.AccountNormal}) == nil {
		t.Error("another account's form may be pressed on")
	}
	if fp := newFakeProbe(); probeFixForm(context.Background(), RuntimeConfig{Store: store.NewMemory(), TestAccountSealer: probeSealer(t)}, s, fp, "", "", "9899", "fp", &ProbeReport{Type: cgp.AccountNormal}) == nil || len(fp.drafts) != 0 {
		t.Error("written with no sealed copy to go back to")
	}
	t.Setenv("KYC_PROBE_CODE_FILE", "")
	if probeSMS(context.Background(), s, context.Background(), newFakeProbe(), cgp.IdentityContext{}, "9899", &ProbeReport{Type: cgp.AccountNormal}) == nil {
		t.Error("a code was sent with nowhere to take it")
	}
	s.guardOnce = map[string]bool{"50/SMS_OTP": true}
	if s.guardSpec(cgp.SubmitSpec{PageID: "50", ChangeOnly: true}) == nil || s.guardSpec(cgp.SubmitSpec{PageID: "50", Request: "SMS_OTP"}) != nil {
		t.Error("the change or the one code")
	}
	if probeReopen(context.Background(), s, newFakeProbe(), "", "", "2009", cgp.AccountAsaan, &ProbeReport{}) == nil {
		t.Error("another account may be reopened")
	}
	for _, spec := range []cgp.SubmitSpec{{PageID: "54", Request: "Proceed_mobile"}, {PageID: "54", Request: "Save_as_Draft_zakat", ClickLabel: "Submit Asset Class"}, {PageID: "54", Request: "Save_as_Draft_zakat", RequestAlternatives: []string{"Proceed_mobile"}}} {
		if s.guardSpec(spec) == nil {
			t.Errorf("spec %+v allowed", spec)
		}
	}
}
