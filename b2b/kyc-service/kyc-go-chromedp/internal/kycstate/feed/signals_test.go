package feed

import (
	"context"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type fakeCreds bool

func (f fakeCreds) RetainedCredentialAvailable(context.Context, string) (bool, error) {
	return bool(f), nil
}

func finished(t *testing.T, st *store.Memory, app store.Application, step, result string) store.Job {
	t.Helper()
	ctx := context.Background()
	j, _ := st.EnqueueJob(ctx, store.Job{Tenant: app.Tenant, ApplicationID: app.ID, Step: step})
	if err := st.SetJobResult(ctx, j.ID, result); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	j, _ = st.GetJob(ctx, app.Tenant, app.ID, j.ID)
	return j
}

// F14: the registration's signals come from the database only, so the API (which
// used to add the sign-in's own) and the worker (which had none) evaluate one input.
func TestSignalsFromTheDatabase(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	app, _ := st.CreateApplication(ctx, store.Application{ID: "a1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", AccountType: "ASN"})
	now := time.Now()

	if s := Signals(ctx, st, app, now); s != (kycstate.Signals{}) {
		t.Fatalf("a new application has no signal: %+v", s)
	}
	_ = st.UpdateProgress(ctx, "t1", "a1", "signup:awaiting_otp")
	app, _ = st.GetApplication(ctx, "t1", "a1")
	if s := Signals(ctx, st, app, now); !s.RegistrationCodesSent || s.CDCAccountExists {
		t.Fatalf("codes sent: %+v", s)
	}

	// H31: CDC answered "User Already Exist" at 63.
	finished(t, st, app, "signup", `{"ok":false,"next":"existing_account"}`)
	if s := Signals(ctx, st, app, now); !s.CDCAnsweredExisting {
		t.Fatalf("H31: %+v", s)
	}
	// H28: a fresh reset is pending; the same reset half an hour later is not.
	j := finished(t, st, app, "password_reset", `{"ok":true,"next":"reset"}`)
	if s := Signals(ctx, st, app, j.UpdatedAt.Add(time.Minute)); !s.ResetPending || s.CDCAnsweredExisting {
		t.Fatalf("H28 fresh (and the newest flow job wins): %+v", s)
	}
	if s := Signals(ctx, st, app, j.UpdatedAt.Add(StaleResetAfter+time.Minute)); s.ResetPending {
		t.Fatalf("H28 stale: %+v", s)
	}
	// A home read queued: checking, the route goes on (home_read_pending closed).
	if _, err := st.EnqueueJob(ctx, store.Job{Tenant: "t1", ApplicationID: "a1", Step: "resume"}); err != nil {
		t.Fatal(err)
	}
	s := Signals(ctx, st, app, j.UpdatedAt.Add(time.Minute))
	if !s.CheckingCDC {
		t.Fatalf("home read queued: %+v", s)
	}
	j2 := kycstate.Evaluate(kycstate.Input{Signals: kycstate.Signals{EmailProved: true, CDCAccountExists: true, CheckingCDC: true}})
	// Phase B1: sign_in is the drawer's step; next is the form.
	if j2.Drawer.Step != "sign_in" || j2.Next != "personal" || j2.Action != "continue" || !j2.CheckingCDC {
		t.Fatalf("a queued home read must not stop the route: step %s next %s action %s checking %v", j2.Drawer.Step, j2.Next, j2.Action, j2.CheckingCDC)
	}
}

// The kept sign-in reads the same reader in both processes (SetSources).
func TestReuseNeedsTheSharedReader(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	app, _ := st.CreateApplication(ctx, store.Application{ID: "a1", Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS"})
	SetSources(Sources{Credentials: fakeCreds(true)})
	defer SetSources(Sources{})
	// No proven person in custody: no reuse, whatever the vault holds.
	if s := Signals(ctx, st, app, time.Now()); s.ReuseAvailable {
		t.Fatalf("reuse without a proven person: %+v", s)
	}
}
