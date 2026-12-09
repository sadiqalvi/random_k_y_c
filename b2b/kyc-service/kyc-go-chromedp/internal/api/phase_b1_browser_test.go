package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Phase B1, Q4 (owner, 2026-11-30), in a real browser: the server's form model for an
// application whose CDC form was read (NADRA locked the date of birth, CDC fills the
// salutation and the permanent address) is drawn by the hosted page's own form code
// (renderForms' loop, control()). It draws no question nobody can change (the Elements
// frame's own rule, activeFields, was checked beside it until Step 2b, 2026-12-08), and the person's typed name survives
// NADRA's spelling.
func TestQ4HiddenFieldsInBothVariants(t *testing.T) {
	if os.Getenv("KYC_SKIP_CHROME_TESTS") == "1" {
		t.Skip("Chrome tests disabled")
	}
	s, st, a, _ := hostedFixture(t)
	ctx := context.Background()
	if err := st.SaveDraftSection(ctx, a.Tenant, a.ID, "personal", []byte(`{"details":{"full_name":"AHMAD KHAN"}}`)); err != nil {
		t.Fatal(err)
	}
	st.MergeAndStorePortalFacts(ctx, a.Tenant, a.ID, map[string]any{"nadra": map[string]any{
		"personal": map[string]any{"P52_FULL_NAME": "AHMED KHAAN", "P52_FATHER_HUSBAND_NAME": "MUHAMMAD ALEE", "P52_DATE_OF_BIRTH": "01/02/2000"},
		"readonly": map[string]any{"P52_DATE_OF_BIRTH": true}}})
	completedResult(t, st, a, map[string]any{"sub_step": "form_pages", "reader": 2, "pages": map[string][]cgp.PageSchemaItem{
		"52.2": {{ID: "P52_PERMANENT_ADDRESS", Visible: true, Kind: "display", Value: "HOUSE 1", Display: "HOUSE 1"}, {ID: "P52_PERMANENT_CITY", Visible: true, Kind: "display", Value: "KHI", Display: "KARACHI"},
			{ID: "P52_CURRENT_MAILING_ADDRESS", Visible: true, Required: true, Label: "Current Mailing Address"}, {ID: "P52_CURRENT_MAILING_CITY", Visible: true, Required: true, Label: "Current Mailing City"}}}})
	model, e := s.hostedFormModel(ctx, a.Tenant, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	hidden := map[string]bool{}
	for _, f := range model["forms"].([]hostedForm) {
		for _, x := range f.Fields {
			if x.Hidden && x.Label != "" {
				hidden[x.Label] = true
			}
		}
	}
	if len(hidden) == 0 {
		t.Fatal("nothing hidden in the model")
	}
	m, _ := json.Marshal(map[string]any{"forms": model["forms"]})
	controls := between(t, string(hostedJS), "function option(select, value, label) {", "async function renderForms() {")
	loop := between(t, string(hostedJS), "for (const f of formModel.forms || []) {\n    const name = f.section + '.' + f.group,", "// One page can hold several sections")
	script := `(()=>{const formModel=` + string(m) + `;const typedBefore={},sectionPanels={};const call=()=>null;
function node(tag,text){const n=document.createElement(tag);if(text!==undefined)n.textContent=text;return n}
` + controls + `
` + loop + `
const hosted={};for(const [name,panel] of Object.entries(sectionPanels))hosted[name]={labels:[...panel.querySelectorAll('label,.tick span')].map(l=>l.textContent.replace(/ \*$/,'')),values:[...panel.querySelectorAll('input')].map(i=>i.value)};
return JSON.stringify({hosted})})()`

	cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	tab, err := pool.Acquire(cctx, "q4-hidden", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.Release()
	var raw string
	if err := chromedp.Run(tab.Ctx, chromedp.Navigate("about:blank"), chromedp.Evaluate(script, &raw)); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Hosted map[string]struct{ Labels, Values []string } `json:"hosted"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	drawn := 0
	for name, p := range out.Hosted {
		for _, l := range p.Labels {
			drawn++
			if hidden[l] {
				t.Errorf("hosted %s draws a question nobody can change: %q", name, l)
			}
		}
	}
	if drawn == 0 {
		t.Fatalf("the hosted page drew nothing: %s", raw)
	}
	vals := strings.Join(out.Hosted["personal.details"].Values, "|")
	if !strings.Contains(vals, "AHMAD KHAN") || strings.Contains(vals, "AHMED KHAAN") || strings.Contains(vals, "MUHAMMAD ALEE") {
		t.Errorf("hosted personal values: %s (the typed name stays; NADRA's spelling fills nothing)", vals)
	}
	t.Logf("hidden %d questions; hosted drew %d; personal values %s", len(hidden), drawn, vals)
}
