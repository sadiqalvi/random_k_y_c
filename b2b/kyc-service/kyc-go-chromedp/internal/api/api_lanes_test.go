package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Creating an application twice for the same CNIC returns the SAME application —
// never a second one that would run a second job lane against one CDC session.
func TestCreateApplication_IdempotentPerCNIC(t *testing.T) {
	h := newTestServer()
	rec1 := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"42101-0000001-1"}`, "good", "s3cret")
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first create = %d %s", rec1.Code, rec1.Body.String())
	}
	rec2 := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	if rec2.Code != http.StatusOK {
		t.Fatalf("repeat create should return the existing application (200), got %d %s", rec2.Code, rec2.Body.String())
	}
	var a1, a2 store.Application
	_ = json.Unmarshal(rec1.Body.Bytes(), &a1)
	_ = json.Unmarshal(rec2.Body.Bytes(), &a2)
	if a1.ID == "" || a1.ID != a2.ID {
		t.Fatalf("same CNIC must map to one application: %q vs %q", a1.ID, a2.ID)
	}
}

// An oversized step body is refused, never truncated into a garbage job.
func TestEnqueue_OversizedBodyIs413(t *testing.T) {
	h := newTestServer()
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app store.Application
	_ = json.Unmarshal(rec.Body.Bytes(), &app)
	big := `{"file_base64":"` + strings.Repeat("A", maxStepBody) + `"}`
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/documents/cnic_front/upload", big, "good", "s3cret")
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("want 413, got %d", rec.Code)
	}
	// A normal multi-megabyte upload (well above the old 1 MiB cap) is accepted whole.
	mid := `{"file_base64":"` + strings.Repeat("A", 3<<20) + `"}`
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/documents/cnic_front/upload", mid, "good", "s3cret")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("3 MB upload should be accepted, got %d %s", rec.Code, rec.Body.String())
	}
}
