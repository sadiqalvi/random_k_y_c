package steps

import (
	"context"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"testing"
)

func TestSignupReusesOnlyUntouchedWarmWindow(t *testing.T) {
	ctx := context.Background()
	prov := newFakeSignupProvider(&fakeSignupSession{})
	key := "synthetic-warm"
	warm, e := prov.Begin(ctx, key, "")
	if e != nil {
		t.Fatal(e)
	}
	defer prov.Close(key)
	got, e := beginSignupIdentity(ctx, prov, key, "")
	if e != nil || got != warm {
		t.Fatal("discarded public warm session")
	}
	warm.Save(cgp.SignupContext{CNIC: "0000000000000"})
	got, e = beginSignupIdentity(ctx, prov, key, "")
	if e != nil || got == warm {
		t.Fatal("reused a half-filled registration instead of preserving restart guard")
	}
}

func TestSignupPreparationNeverSubmitsOrAdvancesCDC(t *testing.T) {
	st := store.NewMemory()
	job := seedApp(t, st)
	job.Step = "signup"
	job.Payload = []byte(`{"sub_step":"prepare_identity","email":"synthetic@example.test","mobile":"03000000000"}`)
	session := &fakeSignupSession{}
	prov := newFakeSignupProvider(session)
	defer prov.Close(SessionKey(job.Tenant, "4210100000011"))
	if err := Signup(prov, st, "")(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if session.prepared != 1 || len(session.submits) != 0 {
		t.Fatal("preparation must not submit to CDC")
	}
	app, _ := st.GetApplication(context.Background(), job.Tenant, job.ApplicationID)
	if app.CurrentPage != "" {
		t.Fatal("preparation marked an unverified CDC step complete")
	}
}

func TestBackgroundSignupStopsAtCodesAndHonorsContactCancellation(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{false: "codes_only", true: "changed_contact"}[cancel], func(t *testing.T) {
			ctx := context.Background()
			st := store.NewMemory()
			job := seedApp(t, st)
			job.Step = "signup"
			manager := &custody.Manager{Repo: st}
			g, _, e := manager.BackgroundStart(ctx, job.Tenant, job.ApplicationID, "synthetic@example.test", "03000000000")
			if e != nil {
				t.Fatal(e)
			}
			job.Payload, _ = json.Marshal(map[string]any{"sub_step": "start", "email": g.Email, "mobile": g.Mobile, "password": "TestPass@CDC12", "background_registration": g.ID})
			session := &fakeSignupSession{results: []cgp.SubmitResult{
				{OK: true, Redirect: "/cdc/cgp/r/centralized-gateway-portal/signup-2", NextQuery: map[string]string{"p65_user": "4210100000011", "session": "SYNTHETIC"}},
				{OK: true, Redirect: "/cdc/cgp/r/centralized-gateway-portal/signup-3", NextQuery: map[string]string{"p66_user": "4210100000011", "session": "SYNTHETIC", "66pxid": "SYNTHETIC"}},
			}}
			if cancel {
				session.beforeSubmit = func(n int) {
					if n == 0 {
						if e := manager.BackgroundContactChange(ctx, job.Tenant, job.ApplicationID, "new", "changed@example.test", ""); e != nil {
							t.Fatal(e)
						}
					}
				}
			}
			prov := newFakeSignupProvider(session)
			defer prov.Close(SessionKey(job.Tenant, "4210100000011"))
			e = Signup(prov, st, "")(ctx, job)
			app, _ := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
			if cancel {
				if !isTerminal(e) || len(session.submits) != 1 || app.CurrentPage == progressSignupAwaitingOTP {
					t.Fatal("cancelled job submitted a password")
				}
			} else {
				if e != nil || len(session.submits) != 2 || app.CurrentPage != progressSignupAwaitingOTP || app.CDCAccountExists() {
					t.Fatal("background job must stop at OTP", e)
				}
				if e = manager.BackgroundContactChange(ctx, job.Tenant, job.ApplicationID, "new", "changed@example.test", ""); e != custody.ErrBackgroundLocked {
					t.Fatal("pending registration was unlocked")
				}
				session.results = append(session.results, cgp.SubmitResult{OK: true, Redirect: "/cdc/cgp/r/centralized-gateway-portal/login"})
				job.Payload = []byte(`{"sub_step":"register","email_otp":"123456","sms_otp":"654321"}`)
				if e = Signup(prov, st, "")(ctx, job); e != nil {
					t.Fatal("controlled code completion", e)
				}
				if e = manager.BackgroundContactChange(ctx, job.Tenant, job.ApplicationID, "existing", g.Email, g.Mobile); e != nil {
					t.Fatal("completed registration blocked future verification", e)
				}

			}
		})
	}
}
