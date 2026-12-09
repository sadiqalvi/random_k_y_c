package api

import "testing"

// The completion email may show only the CNIC's last four digits.
func TestLastFourCNIC(t *testing.T) {
	for in, want := range map[string]string{"42101-1234567-1": "*********5671", "4210112345671": "*********5671", "12": "", "": ""} {
		if got := lastFourCNIC(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}
