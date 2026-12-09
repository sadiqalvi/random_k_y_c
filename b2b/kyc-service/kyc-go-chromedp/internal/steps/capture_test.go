package steps

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// A CDC status none of pyPSX's words match is marked in the home line, never
// silently read as submitted or not (2026-10-30, account switched to Sahulat
// after a submit with wrong documents).
func TestHomeShapeMarksUnrecognisedStatus(t *testing.T) {
	line := homeShape(cgp.ResumeState{AccountType: "ASN", DiscrepancyCheck: true,
		Applications:  []cgp.ApplicationRow{{ElementName: "ALPHA", Status: "Returned to Investor", TranID: "123"}, {ElementName: "B", Status: "TBR"}},
		Discrepancies: []cgp.Discrepancy{{Section: "Documents", Note: "reviewer note"}},
		Links:         map[string]string{"56": "x", "52": "y"}})
	for _, want := range []string{`ALPHA:"Returned to Investor":unrecognised`, `B:"TBR":tbr+submitted`, "discrepancy_flag=true", "discrepancies=1", "sections=Documents", "links=52,56"} {
		if !strings.Contains(line, want) {
			t.Errorf("home line %q lacks %q", line, want)
		}
	}
	if strings.Contains(line, "reviewer note") || strings.Contains(line, "123") {
		t.Fatalf("home line carries a note or reference: %s", line)
	}
}

func TestReplaceHeld(t *testing.T) {
	at := time.Date(2026, 10, 30, 10, 0, 0, 0, time.UTC)
	d := store.DraftDocument{Kind: "cnic_front", Filename: "front.jpg", UpdatedAt: at}
	same := map[string]sentDocument{"cnic_front": {SavedAt: at.Format(time.RFC3339Nano)}}
	older := map[string]sentDocument{"cnic_front": {SavedAt: at.Add(-time.Hour).Format(time.RFC3339Nano)}}
	for _, c := range []struct {
		name string
		sent map[string]sentDocument
		row  cgp.DocumentRow
		want bool
	}{
		{"retry: pyPSX sent this file", same, cgp.DocumentRow{FileName: "renamed.jpg"}, false},
		{"a newer file was uploaded", older, cgp.DocumentRow{FileName: "front.jpg"}, true},
		{"CDC holds a file from elsewhere", nil, cgp.DocumentRow{FileName: "old-normal.pdf"}, true},
		{"no record, same name", nil, cgp.DocumentRow{FileName: "front.jpg"}, false},
		{"no record, no name", nil, cgp.DocumentRow{}, false},
	} {
		if got, why := replaceHeld(d, c.sent, c.row); got != c.want {
			t.Errorf("%s: replace=%v (%s)", c.name, got, why)
		}
	}
}

// sentViewCDC is page 62 showing a broker request already sent (#258).
type sentViewCDC struct{ newOrderCDC }

func (f sentViewCDC) ReadPageSchema(context.Context, string, string, map[string]string) ([]cgp.PageSchemaItem, error) {
	return []cgp.PageSchemaItem{{ID: "P62_CONSENT2", Kind: "checkbox", Readonly: true}, {ID: "P62_INTDOC_1", Kind: "checkbox", Readonly: true}}, nil
}

func TestSubmission_SentRequestViewPressesNothing(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	if _, err := st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"}); err != nil {
		t.Fatal(err)
	}
	completeDraft(t, st)
	_ = st.SaveDraftSection(ctx, "t1", "app1", "personal", json.RawMessage(`{"details":{"full_name":"A","father_husband_name":"B","date_of_birth":"01/01/2000","gender":"F"},"address":{"permanent_address":"H 1","permanent_city":"0133","mailing_differs":false}}`))
	cdc := sentViewCDC{newOrderCDC{newFakeCDC("67", "69", "70", "73")}}
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	_ = Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j)
	if strings.Contains(cdc.callOrder(), "submit_profile") {
		t.Fatalf("pressed Submit Profile on a sent request: %s", cdc.callOrder())
	}
	if got, _ := st.GetJob(ctx, "t1", "app1", j.ID); !strings.Contains(got.Result, "#258") {
		t.Fatalf("result = %s", got.Result)
	}
}

// rejectingCDC never takes an upload (2026-10-30: a CNIC back PDF, eight times).
type rejectingCDC struct{ *fakeCDC }

func (f rejectingCDC) Upload(_ context.Context, _ string, spec cgp.UploadSpec) (cgp.SubmitResult, error) {
	return cgp.SubmitResult{}, fmt.Errorf("the upload commit for %q on page 69 never fired", spec.Filename)
}

// The first failed upload is retried (it can be a passing fault); the same
// failure on the next attempt stops for a person instead of looping.
func TestSubmission_RepeatedUploadFailureStops(t *testing.T) {
	defer func(d time.Duration) { hubRecheckDelay = d }(hubRecheckDelay)
	hubRecheckDelay = time.Millisecond
	for _, c := range []struct {
		attempts int
		terminal bool
	}{{1, false}, {2, true}} {
		st := newIDStore(t)
		completeDraft(t, st)
		cdc := newFakeCDC("67", "69", "70", "73")
		j, err := st.EnqueueJob(context.Background(), store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
		if err != nil {
			t.Fatal(err)
		}
		j.Attempts = c.attempts
		err = Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{rejectingCDC{cdc}}, instance: "1"}, st, cdc.handlers())(context.Background(), j)
		if err == nil || worker.IsTerminal(err) != c.terminal {
			t.Fatalf("attempt %d: err=%v terminal=%v", c.attempts, err, err != nil && worker.IsTerminal(err))
		}
		if strings.Contains(cdc.callOrder(), "declaration") {
			t.Fatalf("attempt %d submitted without the document: %s", c.attempts, cdc.callOrder())
		}
	}
}

// A saved CNIC that is not PNG or JPEG stops before CDC's copy is deleted
// (2026-10-30: a PDF CNIC back was refused after CDC's file had been deleted).
func TestSubmission_PDFCNICStopsBeforeDelete(t *testing.T) {
	st := newIDStore(t)
	completeDraft(t, st)
	ctx := context.Background()
	_ = st.SaveDraftDocument(ctx, "t1", "app1", store.DraftDocument{Kind: "cnic_back", Filename: "back.pdf", ContentType: "application/pdf", Data: []byte("%PDF-1.4")})
	cdc := newFakeCDC("67", "69", "70", "73")
	cdc.uploaded["69"] = true
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(strings.Replace(submitBody, "{", `{"mode":"resolve",`, 1))})
	err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j)
	if err == nil || !worker.IsTerminal(err) || !strings.Contains(err.Error(), "PNG or JPEG") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(cdc.callOrder(), "upload") || !cdc.uploaded["69"] {
		t.Fatalf("CDC's copy touched: %s", cdc.callOrder())
	}
}


// recordedViewCDC: page 62 shows the broker request recorded, and its "Submit
// Profile" opens the declaration (2026-10-30 21:13 live, the owner's account).
type recordedViewCDC struct{ sentViewCDC }

func (f recordedViewCDC) Get(ctx context.Context, url string) (string, error) {
	if strings.Contains(url, "cgp-asset-class") {
		return `<html><button id="Button1S" onclick="javascript:apex.navigation.dialog('/cdc/cgp/r/centralized-gateway-portal/info?session=1&dialogCs=x',{title:'Declaration'})">Submit Profile</button></html>`, nil
	}
	return f.sentViewCDC.Get(ctx, url)
}

func TestSubmission_RecordedRequestSendsDeclaration(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	_, _ = st.CreateApplication(ctx, store.Application{ID: "app1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", BrokerCode: "00208"})
	completeDraft(t, st)
	_ = st.SaveDraftSection(ctx, "t1", "app1", "personal", json.RawMessage(`{"details":{"full_name":"A","father_husband_name":"B","date_of_birth":"01/01/2000","gender":"F"},"address":{"permanent_address":"H 1","permanent_city":"0133","mailing_differs":false}}`))
	cdc := recordedViewCDC{sentViewCDC{newOrderCDC{newFakeCDC("67", "69", "70", "73")}}}
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "app1", Step: SubmissionStep, Payload: []byte(submitBody)})
	if err := Submission(&fakeWarmProvider{sessions: []cgp.IdentitySession{cdc}, instance: "1"}, st, cdc.handlers())(ctx, j); err != nil {
		t.Fatal(err)
	}
	order := cdc.callOrder()
	if strings.Contains(order, "submit_profile") || !strings.Contains(order, "declaration") {
		t.Fatalf("calls = %s", order)
	}
	if dialog, _ := cdc.payloads["declaration"]["dialog_url"].(string); !strings.Contains(dialog, "centralized-gateway-portal/info") {
		t.Fatalf("declaration dialog = %v", cdc.payloads["declaration"])
	}
}
