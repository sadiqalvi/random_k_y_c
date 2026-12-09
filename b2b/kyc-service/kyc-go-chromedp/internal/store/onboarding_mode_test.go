package store

import (
	"context"
	"testing"
)

// F21 (migration 0028): the mode is recorded at create and moves on; a sealed or
// hosted application never goes back to plain; a row created before 0028 reads "".
func testOnboardingModes(t *testing.T, st interface {
	Store
	OnboardingModes
}) {
	t.Helper()
	ctx := context.Background()
	a, err := st.CreateApplication(ctx, Application{Tenant: "t1", CNIC: "4210100000011", Status: "IN_PROGRESS", OnboardingMode: ModePlain})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetApplication(ctx, "t1", a.ID); got.OnboardingMode != ModePlain {
		t.Fatalf("at create: %q", got.OnboardingMode)
	}
	_ = st.SetOnboardingMode(ctx, "t1", a.ID, ModeHosted)
	_ = st.SetOnboardingMode(ctx, "t1", a.ID, ModePlain) // never back to plain
	_ = st.SetOnboardingMode(ctx, "t1", a.ID, "bogus")   // ignored
	if got, _ := st.GetApplication(ctx, "t1", a.ID); got.OnboardingMode != ModeHosted {
		t.Fatalf("after the handoff: %q", got.OnboardingMode)
	}
	old, _ := st.CreateApplication(ctx, Application{Tenant: "t1", CNIC: "4210100000012", Status: "IN_PROGRESS"})
	if got, _ := st.GetApplication(ctx, "t1", old.ID); got.OnboardingMode != "" {
		t.Fatalf("not recorded: %q", got.OnboardingMode)
	}
	if err := st.SetOnboardingMode(ctx, "t2", a.ID, ModeSealed); err == nil {
		t.Fatal("another tenant's application")
	}
}

func TestOnboardingModesMemory(t *testing.T) { testOnboardingModes(t, NewMemory()) }

func TestOnboardingModesPostgres(t *testing.T) {
	dsn := emptySchemaDSN(t)
	p, err := NewPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	testOnboardingModes(t, p)
	// The check constraint refuses an unknown word written by hand.
	if _, err := p.pool.Exec(context.Background(), `UPDATE kyc_applications SET onboarding_mode='other'`); err == nil {
		t.Fatal("the constraint let an unknown mode in")
	}
}
