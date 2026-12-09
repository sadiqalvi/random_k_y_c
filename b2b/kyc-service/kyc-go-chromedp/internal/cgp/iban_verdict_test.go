package cgp

import (
	"strings"
	"testing"
)

// Read live 2026-11-22 on 10bcfca1 (known-issues #453): CDC's IBAN status was words
// with no image, so the verdict read as unknown and the IBAN step took CDC's moving
// on for success. "not been verified" is not verified.
func TestIBANVerdictFromText(t *testing.T) {
	for text, want := range map[string]string{
		"IBAN has not been verified. Please input correct IBAN in 'Identity Verification' section or contact CDCPL at Toll-Free number 0800-0": "false",
		"IBAN Verified Successfully": "true",
		"":                           "nil",
	} {
		got := "nil"
		if v := IBANVerdictFromText(text); v != nil {
			got = map[bool]string{true: "true", false: "false"}[*v]
		}
		if got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
}

// The page as CDC drew it: the verdict from the status box's words.
func TestParseIdentityStateReadsTheIBANWords(t *testing.T) {
	vs := ParseIdentityState(`<textarea id="P50_IBAN_STATUS_NON_VER">IBAN has not been verified. Please input correct IBAN</textarea>`)
	if vs.IBAN == nil || *vs.IBAN {
		t.Fatalf("IBAN verdict %v, want not verified", vs.IBAN)
	}
}

// The hub's forward button as CDC drew it on 10bcfca1 (2026-11-22: disabled;
// 2026-11-23: enabled after page 50.4 was pressed again; known-issues #453).
func TestHubForwardState(t *testing.T) {
	disabled := `<button class="t-Button t-Button--icon js-ignoreChange t-Button--hot" disabled="" type="button" id="Button2"><span class="t-Icon fa fa-mail-forward" aria-hidden="true"></span><span class="t-Button-label">Submit Asset Class</span></button>`
	enabled := `<button class="t-Button t-Button--hot" type="button" id="Button2"><span class="t-Button-label">Submit Asset Class</span></button>`
	if f, d := HubForwardState(`<button id="Button2"><span class="t-Button-label">Save As Draft</span></button>` + disabled); !f || !d {
		t.Fatalf("disabled: found %v disabled %v", f, d)
	}
	if f, d := HubForwardState(enabled); !f || d {
		t.Fatalf("enabled: found %v disabled %v", f, d)
	}
	if f, _ := HubForwardState(`<button>Save As Draft</button>`); f {
		t.Fatal("absent read as found")
	}
}

// Page 50.4's IBAN items as CDC drew them on 2026-11-23 (IBANs replaced). Verified:
// test account 2009 after CDC's later check; not verified: application 10bcfca1.
const (
	page504Verified = `<input type="hidden" id="P50_IBAN_DISABLE_CHECK" value="disabled"><input type="hidden" id="P50_RAAST_CHECK" value="Y">` +
		`<input type="hidden" id="P50_RAAST_VERIFIED1" value="cgp/r/101/files/static/v692/tick_green.png">` +
		`<input type="text" id="P50_IBAN" value="PK00BAHL0000000000000001">` +
		`<textarea name="P50_IBAN_STATUS" id="P50_IBAN_STATUS" disabled="">Your IBAN has been verified successfully.
 Click "Proceed to Next Step" to proceed.</textarea>` +
		`<textarea name="P50_IBAN_STATUS_NON_VER" id="P50_IBAN_STATUS_NON_VER" disabled="">Your IBAN has been verified successfully.
 Click "Proceed to Next Step" to proceed.</textarea>`
	page504NotVerified = `<input type="hidden" id="P50_IBAN_DISABLE_CHECK" value="enabled"><input type="hidden" id="P50_RAAST_CHECK" value="N">` +
		`<input type="hidden" id="P50_RAAST_VERIFIED1" value="cgp/r/101/files/static/v692/not_verified.png">` +
		`<input type="text" id="P50_IBAN" value="PK00MEZN0000000000000002">` +
		`<textarea id="P50_IBAN_STATUS">IBAN has not been verified. Please input correct IBAN in 'Identity Verification' section or contact CDCPL at Toll-Free number 0800-0.</textarea>` +
		`<textarea id="P50_IBAN_STATUS_NON_VER">IBAN has not been verified. Please input correct IBAN in 'Identity Verification' section or contact CDCPL at Toll-Free number 0800-0.</textarea>`
)

// The owner's screenshot of 2009 (2026-11-23): "Your IBAN has been verified
// successfully." with a tick. Every signal on the page says so, and the log line
// names them all.
func TestPage504AsCDCDrewIt(t *testing.T) {
	v := ParseIdentityState(page504Verified)
	if v.IBAN == nil || !*v.IBAN || v.IBANSignals != "flag=Y image=tick_green.png words=verified box=locked" || !strings.HasPrefix(v.IBANText, "Your IBAN has been verified successfully.") {
		t.Fatalf("verified page: %v %q %q", v.IBAN, v.IBANSignals, v.IBANText)
	}
	n := ParseIdentityState(page504NotVerified)
	if n.IBAN == nil || *n.IBAN || n.IBANSignals != "flag=N image=not_verified.png words=not_verified box=open" {
		t.Fatalf("not verified page: %v %q", n.IBAN, n.IBANSignals)
	}
	if strings.Contains(v.IBANSignals+n.IBANSignals, "PK") {
		t.Fatal("the IBAN is in the signals")
	}
}

// CDC's flag decides when the signals disagree, as for the other channels.
func TestRAASTFlagWins(t *testing.T) {
	page := strings.Replace(page504NotVerified, `id="P50_RAAST_CHECK" value="N"`, `id="P50_RAAST_CHECK" value="Y"`, 1)
	if v := ParseIdentityState(page); v.IBAN == nil || !*v.IBAN || !strings.HasPrefix(v.IBANSignals, "flag=Y image=not_verified.png") {
		t.Fatalf("flag Y with a not-verified image: %v %q", v.IBAN, v.IBANSignals)
	}
	// No flag: as before, the image.
	page = strings.Replace(page504Verified, `<input type="hidden" id="P50_RAAST_CHECK" value="Y">`, "", 1)
	if v := ParseIdentityState(page); v.IBAN == nil || !*v.IBAN || !strings.HasPrefix(v.IBANSignals, "flag=- image=tick_green.png") {
		t.Fatalf("no flag: %v %q", v.IBAN, v.IBANSignals)
	}
}
