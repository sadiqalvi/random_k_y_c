package cdcmap

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestCanonicalImmutableSnapshot(t *testing.T) {
	liveVersion := Baseline().Version()
	raw, err := pages.ReadFile("pages/50.json")
	if err != nil {
		t.Fatal(err)
	}
	a, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		t.Fatal(err)
	}
	b, err := Decode(compact.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if a.Version() != b.Version() || len(a.Version()) != 64 {
		t.Fatal("unstable content address")
	}
	p, _ := a.Page("50")
	p.Fields["email_address"] = Field{Name: "P50_NEW_EMAIL", Kind: "input"}
	p.Actions["send_email"] = Action{Request: "Changed", Redirect: true}
	original, _ := a.Page("50")
	if original.Fields["email_address"].Name != "P50_EMAIL_ADDRESS" || original.Actions["send_email"].Request != "EMAIL_OTP" {
		t.Fatal("accessor mutated snapshot")
	}
	changed, _ := json.Marshal(p)
	c, err := Decode(changed)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version() == a.Version() {
		t.Fatal("changed definition kept original version")
	}
	if Baseline().Version() != liveVersion {
		t.Fatal("candidate changed live baseline")
	}
}

func TestDocumentHubAndDialogAreDistinct(t *testing.T) {
	hub, ok := Baseline().Page("56")
	if !ok || hub.Path != "/cdc/cgp/r/centralized-gateway-portal/investor-documents" {
		t.Fatal("actual document hub missing")
	}
	// Since 2026-10-30 a dialog records its route (owner: every path is in the
	// map); its signed query stays CDC's, so it is never rebuilt (DynamicURL).
	dialog, ok := Baseline().Page("67")
	if !ok || !dialog.DynamicURL || dialog.Path == hub.Path || dialog.Path != "/cdc/cgp/r/centralized-gateway-portal/upload-cnic-front" || dialog.Fields["P67_FILE_NAME"].Kind != "input" {
		t.Fatal("signed upload dialog confused with hub")
	}
}

func TestRejectInvalidCandidates(t *testing.T) {
	raw, _ := pages.ReadFile("pages/50.json")
	for _, tc := range []struct {
		name string
		edit func(*Page)
	}{
		{"external URL", func(p *Page) { p.Path = "https://example.test/login" }},
		{"query values", func(p *Page) { p.Path += "?session=secret" }},
		{"wrong page field", func(p *Page) { p.Fields["email_address"] = Field{Name: "P66_OTP", Kind: "input"} }},
		{"duplicate field", func(p *Page) { p.Fields["duplicate"] = p.Fields["email_address"] }},
		{"no postcondition", func(p *Page) { p.Actions["send_email"] = Action{Request: "EMAIL_OTP"} }},
		{"ambiguous postcondition", func(p *Page) { p.Actions["send_email"] = Action{Request: "EMAIL_OTP", Success: "sent", Redirect: true} }},
		{"executable request", func(p *Page) { p.Actions["send_email"] = Action{Request: "alert(1)", Redirect: true} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p Page
			if err := json.Unmarshal(raw, &p); err != nil {
				t.Fatal(err)
			}
			tc.edit(&p)
			b, _ := json.Marshal(p)
			if _, err := Decode(b); err == nil {
				t.Fatal("invalid candidate accepted")
			}
		})
	}
	for _, b := range [][]byte{nil, append(append([]byte(nil), raw...), []byte(` {}`)...), []byte(`{"id":"50","unknown":true}`)} {
		if _, err := Decode(b); err == nil {
			t.Fatal("invalid JSON accepted")
		}
	}
	if _, err := Decode(raw, raw); err == nil {
		t.Fatal("duplicate page accepted")
	}
	if _, err := Decode(); err == nil {
		t.Fatal("empty map accepted")
	}
}
