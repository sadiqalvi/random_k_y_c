package steps

import "testing"

// CDC's words are logged on every page, never the applicant's data in them.
func TestMaskAnswerHidesPersonalData(t *testing.T) {
	in := "Date of Issuance does not match for 4210100000011; SMS sent to 03001234567, email person@example.test"
	want := "Date of Issuance does not match for #; SMS sent to #, email #"
	if got := maskAnswer(in); got != want {
		t.Fatalf("got %q", got)
	}
}
