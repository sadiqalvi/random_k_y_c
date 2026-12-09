package cgp

import (
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// Owner, 2026-10-30: "make sure the new paths and all path are a part of our
// map". Every CDC address the flow uses (page routes and dialog slugs) is a
// page address in the map, so a renamed one is seen as a change, and the map
// records page 62's read-only request view and its update button.
func TestEveryCDCAddressIsInTheMap(t *testing.T) {
	m := cdcmap.Baseline()
	pathOf := map[string]string{}
	for _, id := range m.PageIDs() {
		p, _ := m.Page(id)
		pathOf[id] = p.Path
	}
	routes := map[string]string{
		HomePath: "1", IdentityPage: "50", PersonalPage: "52", ProfessionPage: "54", FatcaPage: "55",
		HubPath: "56", BrokerTagPage: "62", Signup1: "63", Signup2: "65", Signup3: "66",
		ResetPasswordPage: "94", DefaultEndpoints().LoginPath: "9999", AccountTypePage: "113",
	}
	for slug, id := range SlugToPageID {
		routes["/cdc/cgp/r/centralized-gateway-portal/"+slug] = id
	}
	for route, id := range routes {
		if pathOf[id] != route {
			t.Errorf("page %s: map has %q, the flow uses %q", id, pathOf[id], route)
		}
	}

	p62, _ := m.Page("62")
	views := map[string]bool{}
	for _, c := range p62.Conditions {
		if c.Controller == cdcmap.RequestView {
			views[c.Choice] = len(c.Reveals) == 25
		}
	}
	if !views["recorded"] || !views["sent"] {
		t.Fatalf("page 62's request views: %v", views)
	}
	for _, name := range []string{"P62_CLIENT_CODE", "P62_STATUS", "P62_REJECT_REMARKS", "P62_STATUS_DATE", "P62_TRANSACTION_ID", "P62_CONSENT2", "P62_ACCEPTANCE2_1", "P62_INTDOC_1", "P62_INTDOC_1_1"} {
		if _, ok := p62.Fields[name]; !ok {
			t.Errorf("%s not in the map", name)
		}
	}
	update, ok := p62.Actions["Submit_Update"]
	if !ok || !cdcmap.ProtectedAction("62", "Submit_Update", update) {
		t.Fatal("Submit_Update must be in the map and protected (pyPSX never presses it)")
	}
	for id, path := range pathOf {
		if path != "" && !strings.HasPrefix(path, "/cdc/cgp/r/centralized-gateway-portal/") {
			t.Errorf("page %s: unexpected address %q", id, path)
		}
	}
}

// Owner, 2026-10-31: page 62 as the hub's "Submit Asset Class" opens it for an
// applicant not yet submitted is part of the map. The walk's reading (sub-step
// HubBrokerStep) matches it; a changed CDC list or a newly required item is a
// change; a changed broker list is not (CDC adds brokers).
func TestHubBrokerViewIsMapped(t *testing.T) {
	m := cdcmap.Baseline()
	p62, _ := m.Page("62")
	var controls []cdcmap.ObservedControl
	for name, f := range p62.Fields {
		v, ok := f.Variants[HubBrokerStep]
		if !ok {
			continue
		}
		digest := v.OptionsDigest
		if name == "P62_INTERMEDIARY_NAME" {
			digest = "1111111111111111111111111111111111111111111111111111111111111111"
		}
		controls = append(controls, cdcmap.ObservedControl{ID: name, Kind: v.Kind, Readonly: v.Readonly, Visible: v.Visible, OptionsDigest: digest})
	}
	if len(controls) != 11 {
		t.Fatalf("page 62's hub view has %d mapped controls, want 11", len(controls))
	}
	for _, hidden := range []string{"P62_STOCK_BROKER_LIST", "P62_CONSENT_HIDDENVALUE"} {
		if _, ok := p62.Fields[hidden]; !ok {
			t.Errorf("%s not in the map", hidden)
		}
	}
	reading := cdcmap.Observation{Version: m.Version(), Page: "62", Step: HubBrokerStep, Complete: true, Controls: controls}
	if got, err := cdcmap.Detect(m, reading); err != nil || len(got) != 0 {
		t.Fatalf("the walk's reading should match the map: %v %v", got, err)
	}
	changed := append([]cdcmap.ObservedControl(nil), controls...)
	for i := range changed {
		switch changed[i].ID {
		case "P62_ASSET_CLASS":
			changed[i].OptionsDigest = "2222222222222222222222222222222222222222222222222222222222222222"
		case "P62_CONSENT":
			changed[i].Required = true
		}
	}
	reading.Controls = changed
	got, _ := cdcmap.Detect(m, reading)
	kinds := map[string]string{}
	for _, c := range got {
		kinds[c.Control] = c.Kind
	}
	if kinds["P62_ASSET_CLASS"] != "options_changed" || kinds["P62_CONSENT"] != "required_changed" || len(got) != 2 {
		t.Fatalf("changes: %v", got)
	}
}
