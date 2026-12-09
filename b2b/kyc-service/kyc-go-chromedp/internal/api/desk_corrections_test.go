package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-12-09: an application CDC asks to correct waits for its corrections before
// any broker's desk gets it. b4931fa1 reached Alpha Capital's desk at 18:06 PKT, and its
// applicant got "We've received your account opening request", while CDC's home listed
// a father's-name correction beside "Approval Pending at Intermediary".
func TestCorrectionsKeepAnApplicationOffTheDesk(t *testing.T) {
	notes := json.RawMessage(`[{"section":"Personal Information","field_name":"Father's/Husband's Name","note":"Pls write correct name as per cnic"}]`)
	for _, c := range []struct {
		ledger, cdc string
		disc        json.RawMessage
		key         string
	}{
		{"SUBMITTED", "Approval Pending at Intermediary", notes, "action_required"},
		{"SUBMITTED", "TBR", nil, "action_required"},
		{"SUBMITTED", "Approval Pending at Intermediary", nil, "under_review"},
		{"COMPLETED", "Approved", notes, "approved"},
	} {
		a := store.Application{Status: c.ledger, CDCStatus: c.cdc, Discrepancies: c.disc, CurrentPage: "status:under_review"}
		if key, _ := stageOf(a); key != c.key {
			t.Errorf("%s / %q / notes %v: stage %s, want %s", c.ledger, c.cdc, c.disc != nil, key, c.key)
		}
	}
	// Through the list the desk reads.
	srv, st := newDeskServer(t)
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, store.Application{Tenant: "t1", CNIC: "4210100000011", BrokerCode: "00208", Status: "SUBMITTED"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.UpdateProgress(ctx, "t1", a.ID, "declaration:complete")
	if err := st.RecordCDCStatus(ctx, "t1", a.ID, "Approval Pending at Intermediary", "2026-158010", notes, a.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if got := deskList(t, srv); len(got) != 0 {
		t.Fatalf("listed with CDC's correction open: %+v", got)
	}
	if err := st.RecordCDCStatus(ctx, "t1", a.ID, "Approval Pending at Intermediary", "2026-158010", nil, a.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if got := deskList(t, srv); len(got) != 1 || got[0].ApplicationID != a.ID || got[0].Stage != "under_review" {
		t.Fatalf("after the correction cleared: %+v", got)
	}
}

func newDeskServer(t *testing.T) (*Server, store.Store) {
	t.Helper()
	st := store.NewMemory()
	return New(st, keyAuth{}), st
}

func deskList(t *testing.T, srv *Server) []SubmittedApplicant {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.internalSubmitted(rec, httptest.NewRequest("GET", "/v1/internal/kyc/submitted", nil))
	var body struct {
		Applicants []SubmittedApplicant `json:"applicants"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Applicants
}
