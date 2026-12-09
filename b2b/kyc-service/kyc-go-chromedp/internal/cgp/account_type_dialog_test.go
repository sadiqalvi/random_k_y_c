package cgp

import "testing"

// The daily walk opens page 113 from the address on the page it just read.
func TestAccountTypeDialogURL(t *testing.T) {
	page := `<button onclick="apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/upload-cnic-front?cs=1')">x</button>` +
		`<button onclick="apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/cgp-account-type?session=1&dialogCs=abc')">Account Type</button>`
	if got := AccountTypeDialogURL(page); got != "/cdc/cgp/r/centralized-gateway-portal/cgp-account-type?session=1&dialogCs=abc" {
		t.Fatalf("got %q", got)
	}
	if got := AccountTypeDialogURL(`<p>no button</p>`); got != "" {
		t.Fatalf("no button: got %q", got)
	}
}
