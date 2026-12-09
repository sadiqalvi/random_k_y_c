package api

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"
)

// plainRef is what never reaches a person (partner report #9, owner 2026-11-30): an
// issue number, the errata, a CDC page number or a CDC item id.
var plainRef = regexp.MustCompile(`#\d+|ERRATA|(?i:\bpage \d+)|\bP\d+_`)

var plainShownKeys = map[string]bool{"reason": true, "message": true, "detail": true, "label": true, "note": true, "text": true, "hint": true,
	"status_message": true, "instructions": true, "required_label": true, "optional_label": true, "title": true, "heading": true,
	"paragraphs": true, "checkbox_label": true, "confirm": true, "words": true, "error": true}

func plainLeaks(raw []byte) []string {
	var doc any
	_ = json.Unmarshal(raw, &doc)
	var out []string
	var walk func(x any, shown bool, path string)
	walk = func(x any, shown bool, path string) {
		switch t := x.(type) {
		case map[string]any:
			for k, v := range t {
				walk(v, shown || plainShownKeys[k], path+"."+k)
			}
		case []any:
			for _, v := range t {
				walk(v, shown, path+"[]")
			}
		case string:
			if shown && plainRef.MatchString(t) {
				out = append(out, path+": "+t)
			}
		}
	}
	walk(doc, false, "")
	return out
}

// The answers a partner's app, Elements and the hosted page read say nothing a
// person cannot read: before and after the email code, with CDC's corrections.
func TestAPIAnswersArePlainWords(t *testing.T) {
	f := newUIFixture(t)
	ctx := context.Background()
	check := func(what string, raw []byte) {
		t.Helper()
		if leaks := plainLeaks(raw); len(leaks) > 0 {
			t.Errorf("%s: %v", what, leaks)
		}
	}
	read := func(stage string) {
		t.Helper()
		app, _ := json.Marshal(f.application())
		check(stage+" the masked application", app)
		journey, _ := json.Marshal(f.journey())
		check(stage+" the masked journey", journey)
		rec := do(t, f.h, "GET", "/v1/kyc/applications/"+f.app.ID+"/errors", "", "good", "s3cret")
		check(stage+" GET errors", rec.Body.Bytes())
		model, err := f.s.hostedFormModel(ctx, "t1", f.app.ID)
		if err == nil {
			raw, _ := json.Marshal(model)
			check(stage+" forms model", raw)
		}
	}
	read("new")
	f.verify("existing")
	read("signed in")
	// CDC asked for corrections, and its type differs from the one on record.
	disc := json.RawMessage(`[{"section":"Documents","field_name":"CNIC Back","note":"blurry image"}]`)
	if err := f.s.st.RecordCDCStatus(ctx, "t1", f.app.ID, "TBR", "TRAN-1", disc, time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = f.s.st.UpdateProgress(ctx, "t1", f.app.ID, "resume:home")
	read("corrections")
}
