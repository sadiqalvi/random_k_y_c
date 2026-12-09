package store

import (
	"context"
	"testing"
	"time"
)

func mkApp(t *testing.T, m *Memory, tenant string) Application {
	t.Helper()
	a, err := m.CreateApplication(context.Background(), Application{Tenant: tenant, CNIC: "4210100000011"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestJobResult_SetAndSurvivesComplete(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	j, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})

	// A handler records its success detail before returning nil...
	if err := m.SetJobResult(ctx, j.ID, `{"ok":true,"detail":"email OTP sent"}`); err != nil {
		t.Fatal(err)
	}
	// ...and CompleteJob must NOT wipe it (the poller reads result + COMPLETED).
	if err := m.CompleteJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetJob(ctx, "t1", a.ID, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != JobCompleted {
		t.Fatalf("status = %q, want COMPLETED", got.Status)
	}
	if got.Result != `{"ok":true,"detail":"email OTP sent"}` {
		t.Fatalf("result not preserved through complete: %q", got.Result)
	}
}

func TestGetJob_TenantAndApplicationScoped(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	j, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})

	if _, err := m.GetJob(ctx, "t2", a.ID, j.ID); err != ErrNotFound {
		t.Fatalf("cross-tenant GetJob: want ErrNotFound, got %v", err)
	}
	if _, err := m.GetJob(ctx, "t1", "other-app", j.ID); err != ErrNotFound {
		t.Fatalf("cross-application GetJob: want ErrNotFound, got %v", err)
	}
	if _, err := m.GetJob(ctx, "t1", a.ID, "nope"); err != ErrNotFound {
		t.Fatalf("unknown job GetJob: want ErrNotFound, got %v", err)
	}
	if got, err := m.GetJob(ctx, "t1", a.ID, j.ID); err != nil || got.ID != j.ID {
		t.Fatalf("in-scope GetJob failed: %+v %v", got, err)
	}
}

func TestSetJobResult_UnknownJob(t *testing.T) {
	if err := NewMemory().SetJobResult(context.Background(), "nope", "x"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound for unknown job, got %v", err)
	}
}

func TestQueue_ClaimIsSingleShot(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	if _, err := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"}); err != nil {
		t.Fatal(err)
	}
	// First worker claims it.
	j1, err := m.ClaimJob(ctx, "w1")
	if err != nil || j1 == nil {
		t.Fatalf("first claim should succeed: %v %v", j1, err)
	}
	if j1.Status != JobClaimed || j1.Attempts != 1 || j1.WorkerID != "w1" {
		t.Fatalf("bad claimed job: %+v", j1)
	}
	// Second worker gets nothing (no double-processing).
	j2, err := m.ClaimJob(ctx, "w2")
	if err != nil {
		t.Fatal(err)
	}
	if j2 != nil {
		t.Fatalf("second claim must be empty, got %+v", j2)
	}
}

func TestQueue_RetryBackoffThenReclaimable(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	j, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})
	claimed, _ := m.ClaimJob(ctx, "w1")
	// Non-terminal fail with a backoff into the future => not immediately reclaimable.
	if err := m.FailJob(ctx, claimed.ID, "transient", false, time.Hour); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.ClaimJob(ctx, "w2"); got != nil {
		t.Fatal("job in backoff must not be claimable yet")
	}
	// Force availability into the past and confirm it comes back as RETRY.
	m.mu.Lock()
	jj := m.jobs[j.ID]
	jj.AvailableAt = time.Now().Add(-time.Minute)
	m.jobs[j.ID] = jj
	m.mu.Unlock()
	again, _ := m.ClaimJob(ctx, "w2")
	if again == nil || again.Attempts != 2 {
		t.Fatalf("retry should be reclaimable with attempts=2: %+v", again)
	}
}

func TestQueue_TerminalFail(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	j, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})
	_, _ = m.ClaimJob(ctx, "w1")
	if err := m.FailJob(ctx, j.ID, "permanent", true, 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.ClaimJob(ctx, "w2"); got != nil {
		t.Fatal("a FAILED job must never be reclaimed")
	}
}

func TestQueue_RecoverStale(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	j, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})
	claimed, _ := m.ClaimJob(ctx, "w1")
	// Simulate the worker dying: age the claim.
	m.mu.Lock()
	jj := m.jobs[claimed.ID]
	jj.UpdatedAt = time.Now().Add(-2 * time.Minute)
	m.jobs[claimed.ID] = jj
	m.mu.Unlock()
	n, err := m.RecoverStaleJobs(ctx, time.Minute)
	if err != nil || n != 1 {
		t.Fatalf("recover = %d %v, want 1", n, err)
	}
	back, _ := m.ClaimJob(ctx, "w2")
	if back == nil || back.ID != j.ID {
		t.Fatalf("recovered job should be reclaimable: %+v", back)
	}
}

func TestTenantIsolation_Store(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	a := mkApp(t, m, "t1")
	if _, err := m.GetApplication(ctx, "t2", a.ID); err != ErrNotFound {
		t.Fatalf("cross-tenant get must be ErrNotFound, got %v", err)
	}
}

func TestMemory_APIKeyRoundtrip(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	k, err := m.CreateAPIKey(ctx, APIKey{Prefix: "KYC_A", PartnerID: "P1", KeyHash: "h", Scopes: []string{"kyc:read"}, Environment: "sandbox", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	if k.ID == "" {
		t.Fatal("expected generated id")
	}
	got, err := m.GetAPIKeyByPrefix(ctx, "KYC_A")
	if err != nil || got == nil {
		t.Fatalf("lookup: %v %v", got, err)
	}
	if got.PartnerID != "P1" || got.KeyHash != "h" {
		t.Fatalf("bad row: %+v", got)
	}
	// duplicate prefix -> conflict
	if _, err := m.CreateAPIKey(ctx, APIKey{Prefix: "KYC_A", PartnerID: "P2", KeyHash: "x", IsActive: true}); err != ErrConflict {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	// unknown prefix -> nil,nil
	if got, err := m.GetAPIKeyByPrefix(ctx, "NOPE"); got != nil || err != nil {
		t.Fatalf("unknown: want nil,nil got %v %v", got, err)
	}
	// inactive -> not returned
	_, _ = m.CreateAPIKey(ctx, APIKey{Prefix: "KYC_OFF", PartnerID: "P3", KeyHash: "h", IsActive: false})
	if got, _ := m.GetAPIKeyByPrefix(ctx, "KYC_OFF"); got != nil {
		t.Fatalf("inactive key should not be returned, got %+v", got)
	}
}

func TestQueue_CoalescesOlderSameStep(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	a := mkApp(t, m, "t1")
	old, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "personal", Payload: []byte(`{"v":1}`)})
	newer, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "personal", Payload: []byte(`{"v":2}`)})

	jobs, _ := m.ListJobs(ctx, "t1", a.ID)
	byID := map[string]Job{}
	for _, j := range jobs {
		byID[j.ID] = j
	}
	if byID[old.ID].Status != JobSuperseded {
		t.Fatalf("older job should be SUPERSEDED, got %s", byID[old.ID].Status)
	}
	if byID[newer.ID].Status != JobPending {
		t.Fatalf("newer job should be PENDING, got %s", byID[newer.ID].Status)
	}
	// The claim must pick the newer (only runnable) one.
	claimed, _ := m.ClaimJob(ctx, "w1")
	if claimed == nil || claimed.ID != newer.ID {
		t.Fatalf("claim should pick the newest snapshot, got %+v", claimed)
	}
}

func TestQueue_DifferentStepsNotCoalesced(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	a := mkApp(t, m, "t1")
	j1, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "personal"})
	_, _ = m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "profession"})
	jobs, _ := m.ListJobs(ctx, "t1", a.ID)
	for _, j := range jobs {
		if j.Status != JobPending {
			t.Fatalf("distinct steps must not coalesce; %s = %s", j.Step, j.Status)
		}
	}
	_ = j1
}

func TestQueue_SerializesPerApplication(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	a := mkApp(t, m, "t1")
	// Two DIFFERENT steps for one application; both runnable.
	_, _ = m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "personal"})
	_, _ = m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "profession"})
	first, _ := m.ClaimJob(ctx, "w1")
	if first == nil {
		t.Fatal("expected to claim the first job")
	}
	// While the first is CLAIMED (in flight), a second worker must NOT claim the
	// other job for the SAME application — one CGP session, one submit at a time.
	second, _ := m.ClaimJob(ctx, "w2")
	if second != nil {
		t.Fatalf("must not claim a second job for an application already in flight, got %+v", second)
	}
	// Once the first completes, the other becomes claimable.
	_ = m.CompleteJob(ctx, first.ID)
	next, _ := m.ClaimJob(ctx, "w2")
	if next == nil {
		t.Fatal("after the first completes, the next job for the application should be claimable")
	}
}

func TestQueue_SeparateApplicationsRunConcurrently(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	a := mkApp(t, m, "t1")
	b, _ := m.CreateApplication(ctx, Application{Tenant: "t1", CNIC: "4210156297009"})
	_, _ = m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "personal"})
	_, _ = m.EnqueueJob(ctx, Job{ApplicationID: b.ID, Tenant: "t1", Step: "personal"})
	c1, _ := m.ClaimJob(ctx, "w1")
	c2, _ := m.ClaimJob(ctx, "w2")
	if c1 == nil || c2 == nil || c1.ApplicationID == c2.ApplicationID {
		t.Fatalf("distinct applications must run concurrently, got %v / %v", c1, c2)
	}
}

// TestQueue_IdentityPendingClaimableWithoutInFlight is the regression for the
// demo "timed out waiting for identity (PENDING)" failure: an enqueued identity
// job must be claimable whenever no other job for that application is CLAIMED.
// If this ever fails, the worker will leave partners polling PENDING until their
// client timeout (typically 90s) even though Chrome never started.
func TestQueue_IdentityPendingClaimableWithoutInFlight(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	a := mkApp(t, m, "t1")

	j, err := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity",
		Payload: []byte(`{"sub_step":"read_state","password":"x"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != JobPending {
		t.Fatalf("enqueued status = %s, want PENDING", j.Status)
	}

	// No CLAIMED job for this app → must be claimable immediately.
	claimed, err := m.ClaimJob(ctx, "w1")
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil {
		t.Fatal("identity job must be claimable when nothing else is CLAIMED for the app")
	}
	if claimed.ID != j.ID || claimed.Status != JobClaimed {
		t.Fatalf("claimed %+v, want id=%s CLAIMED", claimed, j.ID)
	}

	// A second identity job (e.g. email_send) must stay PENDING while the first
	// is actively CLAIMED — that is correct serialisation.
	j2, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity",
		Payload: []byte(`{"sub_step":"email_send","password":"x","email":"a@b.c"}`)})
	if blocked, _ := m.ClaimJob(ctx, "w2"); blocked != nil {
		t.Fatalf("must not claim while sibling is CLAIMED, got %+v", blocked)
	}

	// A stuck CLAIMED job (crashed worker, no claim-heartbeat) must be reaped so
	// the waiting PENDING job becomes claimable — otherwise the partner sees
	// PENDING for the full client timeout.
	m.mu.Lock()
	jj := m.jobs[claimed.ID]
	jj.UpdatedAt = time.Now().Add(-30 * time.Second)
	m.jobs[claimed.ID] = jj
	m.mu.Unlock()
	n, err := m.RecoverStaleJobs(ctx, 25*time.Second)
	if err != nil || n != 1 {
		t.Fatalf("recover stale = %d %v, want 1", n, err)
	}
	next, _ := m.ClaimJob(ctx, "w2")
	if next == nil {
		t.Fatal("after reaping a stuck CLAIMED job, a PENDING identity job must be claimable")
	}
	// Oldest runnable wins: the recovered job (now RETRY) is older than j2.
	if next.ID != claimed.ID && next.ID != j2.ID {
		t.Fatalf("unexpected claim %+v", next)
	}
}

func TestQueue_TouchClaimedJob_RefreshesUpdatedAt(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	a := mkApp(t, m, "t1")
	j, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity"})
	claimed, _ := m.ClaimJob(ctx, "w1")
	m.mu.Lock()
	old := m.jobs[claimed.ID].UpdatedAt
	m.jobs[claimed.ID] = func() Job {
		jj := m.jobs[claimed.ID]
		jj.UpdatedAt = old.Add(-time.Minute)
		return jj
	}()
	m.mu.Unlock()
	if err := m.TouchClaimedJob(ctx, claimed.ID); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	got := m.jobs[j.ID].UpdatedAt
	m.mu.Unlock()
	if !got.After(old.Add(-time.Minute)) {
		t.Fatalf("TouchClaimedJob did not refresh updated_at: %v", got)
	}
	// Touching a non-CLAIMED / missing id is a no-op.
	_ = m.CompleteJob(ctx, j.ID)
	if err := m.TouchClaimedJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.TouchClaimedJob(ctx, "missing"); err != nil {
		t.Fatal(err)
	}
}

// A step's sub-steps are a sequence, not re-edits: signup's details, then its
// password, queued a second apart, must both run (in order).
func TestQueue_DifferentSubStepsAreNotCoalesced(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	a := mkApp(t, m, "t1")
	details, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "signup", Payload: []byte(`{"sub_step":"submit_identity"}`)})
	pw, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "signup", Payload: []byte(`{"sub_step":"submit_password"}`)})
	docA, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "documents", Payload: []byte(`{"sub_step":"upload","kind":"cnic_front"}`)})
	docB, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "documents", Payload: []byte(`{"sub_step":"upload","kind":"cnic_back"}`)})
	send1, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity", Payload: []byte(`{"sub_step":"email_send","email":"a@b.c"}`)})
	send2, _ := m.EnqueueJob(ctx, Job{ApplicationID: a.ID, Tenant: "t1", Step: "identity", Payload: []byte(`{"sub_step":"email_send","email":"x@b.c"}`)})
	jobs, _ := m.ListJobs(ctx, "t1", a.ID)
	st := map[string]string{}
	for _, j := range jobs {
		st[j.ID] = j.Status
	}
	for _, id := range []string{details.ID, pw.ID, docA.ID, docB.ID, send2.ID} {
		if st[id] != JobPending {
			t.Fatalf("job %s should stay PENDING, got %s", id, st[id])
		}
	}
	if st[send1.ID] != JobSuperseded {
		t.Fatalf("a repeated email_send should still supersede the older one, got %s", st[send1.ID])
	}
	c, _ := m.ClaimJobFor(ctx, "w", nil)
	if c == nil || c.ID != details.ID {
		t.Fatalf("details must run first, got %+v", c)
	}
}
