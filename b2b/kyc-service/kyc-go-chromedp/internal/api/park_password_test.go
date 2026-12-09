package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// A password sent with a step is sealed into the vault and never stored in the
// job; the job only carries the password_parked marker.
func TestStep_PasswordIsParkedNotStoredInJob(t *testing.T) {
	fs := newFakeStasher()
	h, st := newVaultServer(fs)
	rec := do(t, h, "POST", "/v1/kyc/applications", `{"cnic":"4210100000011"}`, "good", "s3cret")
	var app struct{ ID string }
	_ = json.Unmarshal(rec.Body.Bytes(), &app)

	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/identity",
		`{"password":"hunter2","sub_step":"read_state"}`, "good", "s3cret")
	if rec.Code != 202 {
		t.Fatalf("enqueue: %d %s", rec.Code, rec.Body)
	}
	if fs.stashed[app.ID] != "hunter2" {
		t.Fatalf("password not parked: %v", fs.stashed)
	}
	jobs, _ := st.ListJobs(context.Background(), "t1", app.ID)
	if len(jobs) != 1 || strings.Contains(string(jobs[0].Payload), "hunter2") ||
		!strings.Contains(string(jobs[0].Payload), `"password_parked":true`) ||
		!strings.Contains(string(jobs[0].Payload), `"sub_step":"read_state"`) {
		t.Fatalf("job payload: %+v", jobs)
	}

	// A failing vault refuses the request rather than storing the password.
	fs.failNext = true
	rec = do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/steps/identity", `{"password":"x"}`, "good", "s3cret")
	if rec.Code != 500 {
		t.Fatalf("vault failure must refuse, got %d", rec.Code)
	}
}
