package steps

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

func hubOf(docs ...ProbeDoc) *ProbeHubState { return &ProbeHubState{Docs: docs, ForwardFound: true} }

func req(page string) ProbeDoc { return ProbeDoc{Page: page, Label: "doc " + page, Required: true} }
func opt(page string) ProbeDoc { return ProbeDoc{Page: page, Label: "doc " + page} }

// driftReport: 2009 as read on 2026-12-03 (ERRATA L12, L13): 67 and 69 required, 70
// optional (the map says required: the walk's, not the probe's), 79 and 80 optional.
func driftReport(trigger string, after *ProbeHubState, before, afterFields map[string][]ProbeField) *ProbeReport {
	base := []ProbeDoc{req("67"), req("69"), opt("70"), opt("79"), opt("80")}
	return &ProbeReport{Type: cgp.AccountAsaan, Hub: hubOf(base...), Pages: before,
		Saved: map[string]*ProbeHubState{trigger: after}, After: map[string]map[string][]ProbeField{trigger: afterFields}}
}

func with(h *ProbeHubState, docs ...ProbeDoc) *ProbeHubState {
	out := hubOf(append(append([]ProbeDoc(nil), h.Docs...), docs...)...)
	return out
}

func zakatPage(status string, date ProbeField) map[string][]ProbeField {
	return map[string][]ProbeField{"54.4": {{ID: "P54_ZAKAT_STATUS", Kind: "select", Visible: true, Required: true, Filled: status != "", Code: status}, date}}
}

var shownDate = ProbeField{ID: "P54_ZAKAT_DECLARATION_DATE", Kind: "text", Visible: true, Required: true}

// The drift rules (draft_probe_drift.go), each on a report shaped like the probe's.
func TestProbeDriftRules(t *testing.T) {
	base := hubOf(req("67"), req("69"), opt("70"), opt("79"), opt("80"))
	zakat6 := []ProbeTrigger{trig(t, "zakat:6")}
	for _, c := range []struct {
		name  string
		rep   *ProbeReport
		trigs []ProbeTrigger
		want  []string
	}{
		{"as the map says: 81 required, the date shown and required", driftReport("P54_ZAKAT_STATUS=6", with(base, req("81")), zakatPage("5", shownDate), zakatPage("6", shownDate)), zakat6, nil},
		{"a document the map does not ask", driftReport("P54_ZAKAT_STATUS=6", with(base, req("81"), req("76")), zakatPage("5", shownDate), zakatPage("6", shownDate)), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: page 56 document 76: CDC absent -> required, the map absent -> absent"}},
		{"a document the map asks and CDC does not", driftReport("P54_ZAKAT_STATUS=6", base, zakatPage("5", shownDate), zakatPage("6", shownDate)), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: page 56 document 81: CDC absent -> absent, the map absent -> required"}},
		{"optional where the map says required", driftReport("P54_ZAKAT_STATUS=6", with(base, opt("81")), zakatPage("5", shownDate), zakatPage("6", shownDate)), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: page 56 document 81: CDC absent -> optional, the map absent -> required"}},
		{"a row the map has no rule for", driftReport("P54_ZAKAT_STATUS=6", with(base, req("81"), req("121")), zakatPage("5", shownDate), zakatPage("6", shownDate)), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: page 56 document 121: CDC absent -> required, the map absent -> absent"}},
		{"the date not drawn", driftReport("P54_ZAKAT_STATUS=6", with(base, req("81")), zakatPage("5", shownDate), map[string][]ProbeField{"54.4": {{ID: "P54_ZAKAT_STATUS", Visible: true, Required: true, Filled: true, Code: "6"}}}), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: 54.4 P54_ZAKAT_DECLARATION_DATE (condition_not_drawn): CDC not drawn, the map shown"}},
		{"the date hidden", driftReport("P54_ZAKAT_STATUS=6", with(base, req("81")), zakatPage("5", shownDate), zakatPage("6", ProbeField{ID: "P54_ZAKAT_DECLARATION_DATE", Required: true})), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: 54.4 P54_ZAKAT_DECLARATION_DATE (condition_not_shown): CDC hidden, the map shown"}},
		{"the date not required", driftReport("P54_ZAKAT_STATUS=6", with(base, req("81")), zakatPage("5", shownDate), zakatPage("6", ProbeField{ID: "P54_ZAKAT_DECLARATION_DATE", Visible: true})), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: 54.4 P54_ZAKAT_DECLARATION_DATE (condition_not_required): CDC optional, the map required"}},
		{"a new item shown", driftReport("P54_ZAKAT_STATUS=6", with(base, req("81")), zakatPage("5", shownDate),
			map[string][]ProbeField{"54.4": append(zakatPage("6", shownDate)["54.4"], ProbeField{ID: "P54_ZAKAT_NEW_PROOF", Visible: true})}), zakat6,
			[]string{"P54_ZAKAT_STATUS=6: 54.4 P54_ZAKAT_NEW_PROOF (item_unknown): CDC shown, the map not in the map"}},
		{"a known item newly shown is no drift (the religion on zakat 7)", driftReport("P54_ZAKAT_STATUS=7", with(base, req("82")), zakatPage("5", shownDate),
			map[string][]ProbeField{"54.4": append(zakatPage("7", shownDate)["54.4"], ProbeField{ID: "P54_ZAKAT_RELIGION", Visible: true})}), []ProbeTrigger{trig(t, "zakat:7")}, nil},
		{"FATCA: 76 on a US person", driftReport("P55_USA_PERSON=Y", with(base, req("76")),
			map[string][]ProbeField{"55.1": {{ID: "P55_USA_PERSON", Visible: true, Filled: true, Code: "N"}}},
			map[string][]ProbeField{"55.1": {{ID: "P55_USA_PERSON", Visible: true, Filled: true, Code: "Y"}, {ID: "P55_USA_ADDRESS", Visible: true}, {ID: "P55_USA_BIRTH", Visible: true}, {ID: "P55_USA_MAIL_ADDRESS", Visible: true},
				{ID: "P55_USA_PASSPORT_NUMBER", Visible: true}, {ID: "P55_USA_TELEPHONE_NUMBER", Visible: true}, {ID: "P55_USA_TIN", Visible: true}}}), []ProbeTrigger{trig(t, "fatca:Y")}, nil},
		{"a nominee by its relation alone (ERRATA L12)", driftReport("P54_NOMINEE=BROTHER", with(base, req("71"), req("72")),
			map[string][]ProbeField{"54.3": {{ID: "P54_NOMINEE", Visible: true}}},
			map[string][]ProbeField{"54.3": {{ID: "P54_NOMINEE", Visible: true, Filled: true, Code: "BROTHER"}, {ID: "P54_NOMINEE_NAME", Visible: true}}}), []ProbeTrigger{trig(t, "nominee:BROTHER")}, nil},
		{"Business on Sahulat: nothing (L12)", driftReport("P54_SOURCE_EARNING_INCOME=P002", base,
			map[string][]ProbeField{"54.1": {{ID: "P54_SOURCE_EARNING_INCOME", Visible: true, Filled: true, Code: "P013"}}},
			map[string][]ProbeField{"54.1": {{ID: "P54_SOURCE_EARNING_INCOME", Visible: true, Filled: true, Code: "P002"}, {ID: "P54_NAME_OF_EMPLOYER_BUSINESS", Visible: true}}}), []ProbeTrigger{trig(t, "occupation:P002")}, nil},
		{"a refused draft", &ProbeReport{Refused: []string{"P54_ZAKAT_STATUS=6"}}, zakat6, []string{"P54_ZAKAT_STATUS=6: CDC refused the Save As Draft on 54.4"}},
		{"not sent (already the answer)", &ProbeReport{Hub: base}, zakat6, nil},
	} {
		var got []string
		for _, d := range probeDrift(cdcmap.Baseline(), c.rep, c.trigs) {
			got = append(got, d.String())
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// Drift and its email carry structure and CDC's codes, never a typed value: the
// report's fields keep codes only for the items probed (probeCodeItems).
func TestProbeDriftCarriesNoTypedValue(t *testing.T) {
	items := []cgp.PageSchemaItem{{ID: "P54_ZAKAT_STATUS", Value: "6", Visible: true, Required: true}, {ID: "P54_ZAKAT_DECLARATION_DATE", Value: "01/02/2026", Visible: true, Required: true},
		{ID: "P54_ZAKAT_SECRET_NOTE", Value: "Secret Trading", Visible: true}}
	rep := driftReport("P54_ZAKAT_STATUS=6", hubOf(req("67"), req("69"), opt("70"), opt("79"), opt("80"), req("81"), req("76")),
		zakatPage("5", shownDate), map[string][]ProbeField{"54.4": probeFields(items)})
	rep.Drift = probeDrift(cdcmap.Baseline(), rep, []ProbeTrigger{trig(t, "zakat:6")})
	res := weeklyOutcome(rep, nil)
	raw, _ := json.Marshal(rep)
	for _, s := range []string{string(raw), res.Text, strings.Join(res.Drift, " ")} {
		if strings.Contains(s, "Secret") || strings.Contains(s, "01/02/2026") {
			t.Fatalf("a typed value: %s", s)
		}
	}
	if len(res.Drift) != 2 || res.Status != "DRIFT" || !strings.Contains(res.Text, "P54_ZAKAT_SECRET_NOTE (item_unknown)") {
		t.Fatalf("%+v", res)
	}
}

// Every answer page 56's rules read is read by the probe, or named as not moved by a
// draft: a rule on a new answer fails here until the probe maps it.
func TestProbeDriftReadsEveryDocumentConditionKey(t *testing.T) {
	mapped := map[string]bool{probeNomineeKey: true}
	for _, k := range probeAnswerItems {
		mapped[k] = true
	}
	for _, k := range reference.DocumentConditionKeys() {
		if !mapped[k] && !probeUnreadKeys[k] {
			t.Errorf("page 56's rules read %s; the probe does not", k)
		}
	}
	for item := range probeAnswerItems {
		if item != "P54_OTHER_SOURCE_EARNING_INCOME" && !probeCodeItems[item] {
			t.Errorf("%s keeps no code in a report", item)
		}
	}
}
