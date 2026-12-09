package steps

import (
	"testing"
	"time"
)

func TestAcceptLiveValue(t *testing.T) {
	grace := 3 * time.Second
	cases := []struct {
		name    string
		val     string
		active  int
		elapsed time.Duration
		want    bool
	}{
		{"empty", "", 0, 0, false},
		{"whitespace", "  ", 0, 0, false},
		{"idle_filled", "MEEZAN BANK", 0, 100 * time.Millisecond, true},
		{"busy_before_grace", "MEEZAN BANK", 1, 500 * time.Millisecond, false},
		{"busy_after_grace", "MEEZAN BANK", 2, 3 * time.Second, true},
		{"idle_empty_after_grace", "", 0, 5 * time.Second, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := acceptLiveValue(tc.val, tc.active, tc.elapsed, grace)
			if got != tc.want {
				t.Fatalf("acceptLiveValue(%q, %d, %v) = %v, want %v", tc.val, tc.active, tc.elapsed, got, tc.want)
			}
		})
	}
}

func TestParsePageSchemaJSON(t *testing.T) {
	raw := []byte(`[
		{"id":"P52_CITY","kind":"select","value":"0133","options":[{"code":"0133","label":"Karachi"}],
		 "visible":true,"readonly":false,"required":true,"label":"City","max_length":null},
		{"id":"P55_USA_PERSON","kind":"radio","value":"N","options":[
		   {"code":"Y","label":"Yes"},{"code":"N","label":"No"}],
		 "visible":true,"readonly":false,"required":true,"label":"US Person","max_length":null}
	]`)
	items, err := parsePageSchemaJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].ID != "P52_CITY" || items[0].Kind != "select" || !items[0].Required {
		t.Fatalf("city item: %+v", items[0])
	}
	if len(items[0].Options) != 1 || items[0].Options[0].Code != "0133" {
		t.Fatalf("city options: %+v", items[0].Options)
	}
	if items[1].Kind != "radio" || items[1].Value != "N" {
		t.Fatalf("radio item: %+v", items[1])
	}
}

func TestParsePageSchemaJSON_Empty(t *testing.T) {
	items, err := parsePageSchemaJSON(nil)
	if err != nil || items != nil {
		t.Fatalf("nil raw: items=%v err=%v", items, err)
	}
	items, err = parsePageSchemaJSON([]byte("null"))
	if err != nil || items != nil {
		t.Fatalf("null raw: items=%v err=%v", items, err)
	}
}

func TestParsePagePromptsJSON(t *testing.T) {
	raw := []byte(`{
		"P54_STUDENT_LABEL": {"present":true,"visible":true,"text":"Submit Student Card"},
		"P54_RETIRED_LABEL": null
	}`)
	out, err := parsePagePromptsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if out["P54_STUDENT_LABEL"] == nil || !out["P54_STUDENT_LABEL"].Visible {
		t.Fatalf("student: %+v", out["P54_STUDENT_LABEL"])
	}
	if out["P54_STUDENT_LABEL"].Text != "Submit Student Card" {
		t.Fatalf("text: %q", out["P54_STUDENT_LABEL"].Text)
	}
	if out["P54_RETIRED_LABEL"] != nil {
		t.Fatalf("absent id must be nil, got %+v", out["P54_RETIRED_LABEL"])
	}
}

func TestParseDomDiagnosticsJSON(t *testing.T) {
	raw := []byte(`{
		"P54_FUND_PROV_LABEL": {
			"present": true,
			"tag": "span",
			"type": null,
			"own_text": "Provide fund provider letter",
			"self_offset_parent_null": false,
			"prompt_js_verdict": true,
			"hidden_by": null,
			"chain": [{"tag":"span","id":"P54_FUND_PROV_LABEL","display":"block","visibility":"visible","opacity":"1","hidden_attr":false,"offset_parent_null":false,"rects":1}]
		},
		"P54_MISSING": {"present": false}
	}`)
	out, err := parseDomDiagnosticsJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	d := out["P54_FUND_PROV_LABEL"]
	if !d.Present || d.Tag != "span" || !d.PromptJSVerdict {
		t.Fatalf("fund: %+v", d)
	}
	if len(d.Chain) != 1 || d.Chain[0].Tag != "span" {
		t.Fatalf("chain: %+v", d.Chain)
	}
	if out["P54_MISSING"].Present {
		t.Fatal("missing id should be present=false")
	}
}
