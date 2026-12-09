package reference

import (
	"strings"
	"testing"
)

// Phase B1 (Q4): the salutation is CDC's and is not known before CDC's form read, so
// the family-SIM declaration names the applicant without a title, never a guessed one,
// and is complete (journey 10b). With CDC's salutation it carries it as before.
func TestMobileDeclarationWithoutATitle(t *testing.T) {
	a := map[string]any{"full_name": "AHMAD KHAN", "cnic": "4210100000011", "mobile": "03001234567", "mobile_belongs_to": "Father", "relative_cnic": "4210177777779", "relative_name": "A FATHER"}
	d, err := RenderDeclaration(DeclMobileNumber, a, "NOR")
	if err != nil || d == nil || d["complete"] != true {
		t.Fatalf("untitled: %v %v", d, err)
	}
	text := d["text"].(string)
	if !strings.Contains(text, "I, AHMAD KHAN, resident") || strings.Contains(text, "{applicant_title}") || strings.Contains(text, Blank) {
		t.Fatalf("untitled text: %s", text)
	}
	a["salutation"] = "MR"
	d, _ = RenderDeclaration(DeclMobileNumber, a, "NOR")
	if !strings.Contains(d["text"].(string), "I, MR AHMAD KHAN, resident") {
		t.Fatalf("titled text: %s", d["text"])
	}
}
