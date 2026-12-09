package cgp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestZakatItems_DeductibleHidesDate(t *testing.T) {
	// Status 5 hides the declaration date — a date supplied must not be sent.
	items := ZakatItems(ZakatAnswers{Status: "5", DeclarationDate: "2026-08-08"})
	if items["P54_ZAKAT_STATUS"] != "5" {
		t.Errorf("status wrong: %v", items)
	}
	if _, ok := items["P54_ZAKAT_DECLARATION_DATE"]; ok {
		t.Error("status 5 hides the date; it must not be sent")
	}
}

func TestZakatItems_NonDeductibleSendsDate(t *testing.T) {
	items := ZakatItems(ZakatAnswers{Status: "6", DeclarationDate: "2026-08-08"})
	if items["P54_ZAKAT_DECLARATION_DATE"] != "08/08/2026" {
		t.Errorf("status 6 should send the date in CGP format: %v", items)
	}
}

func TestZakatItems_NoDateStillSendsStatus(t *testing.T) {
	items := ZakatItems(ZakatAnswers{Status: "7"})
	if items["P54_ZAKAT_STATUS"] != "7" {
		t.Errorf("status wrong: %v", items)
	}
	if _, ok := items["P54_ZAKAT_DECLARATION_DATE"]; ok {
		t.Error("no date supplied must not send the date item")
	}
}

func TestZakatItems_UnsetStatusEmitsNothing(t *testing.T) {
	// zakat.py::zakat_items — a draft of a not-yet-chosen status is legitimate;
	// blank status is omitted (answered_only), never sent as "".
	if items := ZakatItems(ZakatAnswers{Status: ""}); len(items) != 0 {
		t.Errorf("unset status must emit nothing, got %v", items)
	}
}

func TestZakatFlow_RefusesUnknownStatus(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := ZakatFlow{S: fs}
	_, err := flow.Submit(context.Background(), "42101", "S1", "", ZakatAnswers{Status: "9"})
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("want StepError for unknown status, got %v", err)
	}
	if len(fs.submits) != 0 {
		t.Error("must refuse before spending a submit")
	}
}

func TestZakatFlow_SubmitAdvancesStep4(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := ZakatFlow{S: fs}
	if _, err := flow.Submit(context.Background(), "42101", "S1", "", ZakatAnswers{Status: "5"}); err != nil {
		t.Fatal(err)
	}
	sp := fs.submits[0]
	if sp.Request != "Proceed_mobile" || sp.PageID != "54" {
		t.Errorf("bad submit: %+v", sp)
	}
	if sp.Items["P54_CURRENT_STEP"] != "4" {
		t.Errorf("P54_CURRENT_STEP must be 4, got %q", sp.Items["P54_CURRENT_STEP"])
	}
	if !strings.Contains(sp.URL, "p54_current_step=4") {
		t.Errorf("target url should name sub-step 4: %q", sp.URL)
	}
}

func TestZakatFlow_HonoursCallerURLOnlyForStep4(t *testing.T) {
	fs := &fakeFatcaSession{}
	flow := ZakatFlow{S: fs}
	// nominee redirect names step 3 -> must be rebuilt to step 4, not followed.
	_, _ = flow.Submit(context.Background(), "42101", "S1", "/x?p54_current_step=3", ZakatAnswers{Status: "5"})
	if strings.Contains(fs.submits[0].URL, "current_step=3") {
		t.Errorf("must not follow a step-3 URL for the step-4 submit: %q", fs.submits[0].URL)
	}
}

// Zakat not applicable (read live 2026-11-07): no date, the religion, and CDC's
// electronic affidavit before the page can go on. Accepting it is the person's own.
func TestZakatNotApplicableItems(t *testing.T) {
	items := ZakatItems(ZakatAnswers{Status: "7", DeclarationDate: "2026-11-07", Religion: " Christian "})
	if items["P54_ZAKAT_RELIGION"] != "Christian" {
		t.Fatalf("%v", items)
	}
	if _, sent := items["P54_ZAKAT_DECLARATION_DATE"]; sent {
		t.Fatal("status 7 hides the date: it must not be sent")
	}
	if _, sent := ZakatItems(ZakatAnswers{Status: "6", Religion: "x"})["P54_ZAKAT_RELIGION"]; sent {
		t.Fatal("status 6 has no religion")
	}
	if ZakatItems(ZakatAnswers{Status: "6", DeclarationDate: "2026-11-07"})["P54_ZAKAT_DECLARATION_DATE"] == "" {
		t.Fatal("status 6 keeps its date")
	}
	html := `<a href="javascript:apex.navigation.dialog('\u002Fcdc\u002Fcgp\u002Fr\u002Fcentralized-gateway-portal\u002Faffidavit-solemn-affirmation-form?session=1\u0026cs=x',{title:'A'})">here</a>`
	if u := AffidavitDialogURL(html); u == "" || !strings.HasPrefix(u, "/cdc/cgp/r/centralized-gateway-portal/affidavit-solemn-affirmation-form?") {
		t.Fatalf("dialog address %q", u)
	}
	if AffidavitDialogURL("<a>none</a>") != "" {
		t.Fatal("no link, no address")
	}
}

// The affidavit goes with the religion and needs nothing else from the person
// (owner, 2026-11-07); without a religion nothing is submitted, no render is spent.
func TestZakatAffidavitNeedsReligion(t *testing.T) {
	f := ZakatFlow{S: nil}
	for _, a := range []ZakatAnswers{{Status: "7"}, {Status: "7", Religion: "  "}} {
		if _, err := f.Submit(context.Background(), "4210100000000", "1", "", a); err == nil {
			t.Fatalf("%+v went on", a)
		}
	}
}

// affidavitSession is CDC's 54.4 and 146 for #519: what the affidavit shows is set apart
// from what was saved.
type affidavitSession struct {
	fakeFatcaSession
	dialog, shows, page string
	typed               string
}

func (s *affidavitSession) OpenAffidavit(_ context.Context, _, religion string) (string, string, error) {
	s.typed = religion
	return s.dialog, `<input id="pFlowStepId" value="` + s.page + `"><input type="hidden" id="P146_RELIGION" name="P146_RELIGION" value=""><p>I, CHRISTIANA ROAD, declare that I am a Non-Muslim (Religion: ` + s.shows + `) and</p>`, nil
}

func requests(specs []SubmitSpec) (out []string) {
	for _, s := range specs {
		out = append(out, s.PageID+"/"+s.Request)
	}
	return out
}

// Known-issues #519: the affidavit is submitted only when CDC's page shows the religion.
func TestAffidavitIsNeverSubmittedBlank(t *testing.T) {
	ok := &affidavitSession{dialog: "/a?x", shows: " Christianity ", page: "146"}
	if _, err := (ZakatFlow{S: ok}).Submit(context.Background(), "42101", "S1", "", ZakatAnswers{Status: "7", Religion: " Christianity"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(requests(ok.submits), " "); got != "54/Save_as_Draft_zakat 146/Submit 54/Proceed_mobile" || ok.typed != "Christianity" {
		t.Fatalf("sent %s, typed %q", got, ok.typed)
	}
	for name, s := range map[string]*affidavitSession{
		"blank":             {dialog: "/a?x", page: "146"},
		"another religion":  {dialog: "/a?x", shows: "Hinduism", page: "146"},
		"part of the word":  {dialog: "/a?x", shows: "Christian", page: "146"},
		"not the affidavit": {dialog: "/a?x", shows: "Christianity", page: "54"},
		"no link":           {page: "146", shows: "Christianity"},
	} {
		_, err := (ZakatFlow{S: s}).Submit(context.Background(), "42101", "S1", "", ZakatAnswers{Status: "7", Religion: "Christianity"})
		if got := strings.Join(requests(s.submits), " "); err == nil || got != "54/Save_as_Draft_zakat" {
			t.Errorf("%s: err %v, sent %s", name, err, got)
		}
	}
	// A session that cannot click the link submits nothing.
	plain := &fakeFatcaSession{}
	if _, err := (ZakatFlow{S: plain}).Submit(context.Background(), "42101", "S1", "", ZakatAnswers{Status: "7", Religion: "Christianity"}); err == nil || strings.Contains(strings.Join(requests(plain.submits), " "), "146/") {
		t.Errorf("no opener: %v %v", err, requests(plain.submits))
	}
	// Statuses 5 and 6 never open it.
	six := &affidavitSession{}
	if _, err := (ZakatFlow{S: six}).Submit(context.Background(), "42101", "S1", "", ZakatAnswers{Status: "6", DeclarationDate: "2026-12-03"}); err != nil || six.typed != "" {
		t.Errorf("status 6: %v", err)
	}
}
