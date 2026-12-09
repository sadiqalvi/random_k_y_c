package store

import (
	"context"
	"testing"
	"time"
)

// Owner, 2026-10-30: the submission's status and every remark are kept on the
// application, in memory and in Postgres (migration 0021).
func TestBrokerRequestAndCDCRemarksAreKeptMemory(t *testing.T) {
	checkBrokerRequest(t, NewMemory())
}

func TestBrokerRequestAndCDCRemarksAreKeptPostgres(t *testing.T) {
	checkBrokerRequest(t, cdcPostgresForTest(t))
}

func checkBrokerRequest(t *testing.T, st interface {
	Store
	BrokerRequestStore
}) {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, Application{Tenant: "t1", CNIC: "4210100000001", Status: "SUBMITTED"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 30, 17, 0, 0, 0, time.UTC)
	r := BrokerRequest{Status: "Rejected by Intermediary", Remarks: "Signature does not match", StatusDate: "30-OCT-2026", Reference: "2026-144599"}
	if err := st.RecordBrokerRequest(ctx, "t1", a.ID, r, at); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordCDCRemarks(ctx, "t1", a.ID, "Please re-upload the CNIC back", "29-OCT-2026"); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetApplication(ctx, "t1", a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BrokerRequestStatus != r.Status || got.BrokerRequestRemarks != r.Remarks || got.BrokerRequestStatusDate != r.StatusDate || got.BrokerRequestReference != r.Reference || got.BrokerRequestCheckedAt == nil || !got.BrokerRequestCheckedAt.Equal(at) {
		t.Fatalf("broker request: %+v", got)
	}
	if got.CDCRemarks != "Please re-upload the CNIC back" || got.CDCStatusDate != "29-OCT-2026" {
		t.Fatalf("CDC remarks: %q %q", got.CDCRemarks, got.CDCStatusDate)
	}
	// A later read without a reference keeps the known one.
	if err := st.RecordBrokerRequest(ctx, "t1", a.ID, BrokerRequest{Status: "Approved"}, at); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.GetApplication(ctx, "t1", a.ID); got.BrokerRequestReference != "2026-144599" || got.BrokerRequestRemarks != "" {
		t.Fatalf("second read: %+v", got)
	}
	if err := st.RecordBrokerRequest(ctx, "other", a.ID, r, at); err == nil {
		t.Fatal("another tenant's application was written")
	}
}
