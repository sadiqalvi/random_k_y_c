package kycstate

import "testing"

// Phase A5 (2026-11-30): upload_documents is enabled exactly while form_open is, so
// a page that draws from the actions offers uploads during registration and
// identity too (form-first, F17), and none once CDC holds the application.
func TestUploadFollowsFormOpen(t *testing.T) {
	for _, in := range []Input{
		{Signals: Signals{EmailProved: true}}, // registration
		{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileDraft, Page50: Page50{Step1: GateNotStarted}}}, // identity
		{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileSubmitted}},                                    // submitted
		{Truth: CDCTruth{AuthReady: true, ProfileStatus: ProfileTBR}},                                          // corrections
	} {
		j := Evaluate(in)
		for _, a := range j.Actions {
			if a.Key == "upload_documents" && a.Enabled != j.FormOpen {
				t.Fatalf("stage %s: upload %v, form_open %v", j.Stage, a.Enabled, j.FormOpen)
			}
		}
	}
}
