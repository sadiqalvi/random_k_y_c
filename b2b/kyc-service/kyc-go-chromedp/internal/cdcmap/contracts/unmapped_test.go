package contracts

import "testing"

// The eight actions the map does not hold (cdc-map-v2-state-contract.md §2) and
// page 87 have contracts defined in reviewed Go (source go). Documenting them
// changes no live behaviour.
var unmapped = [][2]string{
	{"9999", "LOGIN"}, {"1", "create_profile"}, {"139", "start"},
	{"56", "upload_attach"}, {"56", "upload_commit"}, {"56", "upload_delete"},
	{"56", "Save_as_Draft"}, {"56", "submit_asset_class"},
}

func TestUnmappedActionsHaveContracts(t *testing.T) {
	for _, pa := range unmapped {
		a, ok := Baseline().Action(pa[0], pa[1])
		if !ok || a.Source != SourceGo || a.GoRef == "" {
			t.Errorf("%s/%s: %+v", pa[0], pa[1], a)
		}
	}
	f, ok := Baseline().File("87")
	if !ok || !f.OffMap || f.Path != "/cdc/cgp/r/centralized-gateway-portal/congratulation" {
		t.Fatalf("page 87: %+v", f)
	}
	c := f.Actions["congratulation"].Proof[Normal].AllOf[0]
	if c.Mode != ModeHomeRowStatus || !c.RequireTransactionID {
		t.Fatalf("page 87's proof: %+v", c)
	}
	if a, _ := Baseline().Action("56", "submit_asset_class"); a.Label != "Submit Asset Class" || a.Request != "" {
		t.Fatalf("the hub's button has no request of its own: %+v", a)
	}
}
