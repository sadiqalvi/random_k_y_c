package custody

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type sent struct {
	to, code string
	count    int
}

func (s *sent) Send(_ context.Context, to, code string) error {
	s.to = to
	s.code = code
	s.count++
	return nil
}
func fixture(t *testing.T) (*Manager, *sent, store.Application, string, *time.Time) {
	t.Helper()
	now := time.Date(2026, 10, 23, 1, 0, 0, 0, time.UTC)
	mail := &sent{}
	m := &Manager{Repo: store.NewMemory(), Key: []byte(strings.Repeat("k", 32)), Mail: mail, Now: func() time.Time { return now }}
	app := store.Application{ID: "app", Tenant: "one", CNIC: "4210100000011"}
	token, e := m.Handoff(context.Background(), app)
	if e != nil {
		t.Fatal(e)
	}
	token, e = m.Exchange(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	return m, mail, app, token, &now
}
func TestVerifiedCrossPartnerReuseAndStaleRecovery(t *testing.T) {
	m, mail, a, token, now := fixture(t)
	ctx := context.Background()
	if _, e := m.Authorize(ctx, token); e == nil {
		t.Fatal("unverified allowed")
	}
	if e := m.Begin(ctx, token, "new", "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, token, mail.code, false); e == nil {
		t.Fatal("consent bypass")
	}
	if e := m.Verify(ctx, token, mail.code, true); e != nil {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, token, mail.code, true); e == nil {
		t.Fatal("OTP replay")
	}
	p, _ := m.Person(ctx, a.CNIC)
	if p.Email != "" {
		t.Fatal("OTP alone claimed identity")
	}
	if e := m.Prove(ctx, a); e != nil {
		t.Fatal(e)
	}
	p, _ = m.Person(ctx, a.CNIC)
	if p.Email != mail.to {
		t.Fatal("proof not retained")
	}
	a.ID = "other"
	a.Tenant = "two"
	h, _ := m.Handoff(ctx, a)
	other, _ := m.Exchange(ctx, h)
	*now = now.Add(time.Minute)
	// A replacement contact is refused and sent nothing (owner, 2026-10-29).
	if e := m.Begin(ctx, other, "returning", "attacker@example.test", ""); !errors.Is(e, ErrMismatch) || mail.count != 1 {
		t.Fatal("replacement contact accepted", e)
	}
	if e := m.Begin(ctx, other, "returning", "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Authorize(ctx, other); e == nil {
		t.Fatal("contact match alone allowed")
	}
	if e := m.Verify(ctx, other, mail.code, true); e != nil {
		t.Fatal(e)
	}
	v, e := m.Authorize(ctx, other)
	if e != nil || v.Tenant != "two" || v.AppID != "other" || v.Path != "returning" {
		t.Fatal("grant scope")
	}
	if e = m.Stale(ctx, a.CNIC); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Authorize(ctx, other); e == nil {
		t.Fatal("old session survived password change")
	}
	*now = now.Add(time.Minute)
	if e = m.Begin(ctx, other, "returning", "owner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	if e = m.Verify(ctx, other, mail.code, true); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Authorize(ctx, other); e != nil {
		t.Fatal("verified reconnection denied")
	}
	p, _ = m.Person(ctx, a.CNIC)
	if !p.Stale {
		t.Fatal("email OTP cleared stale password")
	}
	if e = m.Prove(ctx, a); e != nil {
		t.Fatal(e)
	}
	p, _ = m.Person(ctx, a.CNIC)
	if p.Stale {
		t.Fatal("CDC proof did not clear stale")
	}
}
func TestChallengeLimitsExpiryAndNoPlaintextCode(t *testing.T) {
	m, mail, _, token, now := fixture(t)
	ctx := context.Background()
	if e := m.Begin(ctx, token, "existing", "person@example.test", ""); e != nil {
		t.Fatal(e)
	}
	if e := m.Begin(ctx, token, "existing", "person@example.test", ""); !errors.Is(e, ErrLimited) {
		t.Fatal("resend gap missing")
	}
	var raw json.RawMessage
	m.Repo.ManagedUpdate(ctx, "custody", func(v *json.RawMessage) error { raw = append(raw, (*v)...); return nil })
	// Since the custody split (Stage 3) the code is kept in the person's row: read every row.
	for _, row := range m.Repo.(*store.Memory).CustodyRows() {
		raw = append(raw, row...)
	}
	if !strings.Contains(string(raw), `"Digest"`) {
		t.Fatal("the session with the code was not read, so this test proves nothing")
	}
	if strings.Contains(string(raw), `"`+mail.code+`"`) {
		t.Fatal("plaintext OTP persisted")
	}
	for i := 0; i < 5; i++ {
		if e := m.Verify(ctx, token, "wrong", true); e == nil {
			t.Fatal("wrong code accepted")
		}
	}
	if e := m.Verify(ctx, token, mail.code, true); e == nil {
		t.Fatal("attempt limit bypass")
	}
	*now = now.Add(11 * time.Minute)
	if _, e := m.Get(ctx, token); e == nil {
		t.Fatal("expired session accepted")
	}
}
func TestGenerationFenceAndPasswordPolicy(t *testing.T) {
	m, _, _, _, _ := fixture(t)
	var count atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			yes, e := m.ReserveGeneration(context.Background(), "one", "app")
			if e != nil {
				t.Error(e)
			}
			if yes {
				count.Add(1)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("concurrent password regeneration")
	}
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		pw, e := Password()
		if e != nil || cgp.ValidatePassword(pw) != nil || seen[pw] {
			t.Fatal("password policy or uniqueness")
		}
		seen[pw] = true
	}
}
func TestHandoffSingleUseAndBrokerBindings(t *testing.T) {
	m, _, a, _, _ := fixture(t)
	ctx := context.Background()
	h, _ := m.Handoff(ctx, a)
	if _, e := m.Exchange(ctx, h); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Exchange(ctx, h); e == nil {
		t.Fatal("handoff replay")
	}
	repo := store.NewMemory()
	list, e := BrokerList(ctx, repo)
	if e != nil || len(list) == 0 {
		t.Fatal("broker seed")
	}
	b := Broker{Broker: list[0].Broker, Enabled: false, Reason: "Temporarily pause onboarding"}
	if e = SaveBroker(ctx, repo, b); e != nil {
		t.Fatal(e)
	}
	b.IntermediaryID = "DIFFERENT123"
	if e = SaveBroker(ctx, repo, b); e == nil {
		t.Fatal("existing broker retargeted")
	}
	b.Code = "12345"
	if e = SaveBroker(ctx, repo, b); e != nil {
		t.Fatal(e)
	}
}

func TestConsentSurvivesBrowserExpiryUntilCDCProof(t *testing.T) {
	m, mail, a, token, now := fixture(t)
	ctx := context.Background()
	if e := m.Begin(ctx, token, "new", "owner@example.test", ""); e != nil {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, token, mail.code, true); e != nil {
		t.Fatal(e)
	}
	*now = now.Add(idleLimit + time.Minute) // idle past the limit
	if _, e := m.Authorize(ctx, token); e == nil {
		t.Fatal("expired browser allowed")
	}
	if e := m.Prove(ctx, a); e != nil {
		t.Fatal(e)
	}
	p, _ := m.Person(ctx, a.CNIC)
	if p.Email != "owner@example.test" {
		t.Fatal("lost verified contact while CDC job completed")
	}
}

func TestPasswordSubmissionLimit(t *testing.T) {
	m, _, a, _, now := fixture(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if e := m.AttemptPassword(ctx, a.CNIC); e != nil {
			t.Fatal(e)
		}
	}
	if e := m.AttemptPassword(ctx, a.CNIC); e != ErrLimited {
		t.Fatal("password guessing unbounded")
	}
	*now = now.Add(15 * time.Minute)
	if e := m.AttemptPassword(ctx, a.CNIC); e != nil {
		t.Fatal("password limit did not expire")
	}
}

func TestActionLeaseFencesCredentialWrites(t *testing.T) {
	m, _, a, _, now := fixture(t)
	ctx := context.Background()
	first, e := m.AcquireAction(ctx, a.Tenant, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.AcquireAction(ctx, a.Tenant, a.ID); e != ErrLimited {
		t.Fatal("concurrent vault write allowed")
	}
	m.ReleaseAction(ctx, a.Tenant, a.ID, "wrong-token")
	if _, e = m.AcquireAction(ctx, a.Tenant, a.ID); e != ErrLimited {
		t.Fatal("unowned lease released")
	}
	*now = now.Add(31 * time.Second)
	next, e := m.AcquireAction(ctx, a.Tenant, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	m.ReleaseAction(ctx, a.Tenant, a.ID, first)
	if _, e = m.AcquireAction(ctx, a.Tenant, a.ID); e != ErrLimited {
		t.Fatal("stale lease released replacement")
	}
	m.ReleaseAction(ctx, a.Tenant, a.ID, next)
	if _, e = m.AcquireAction(ctx, a.Tenant, a.ID); e != nil {
		t.Fatal(e)
	}
}

// An inbox stored for two CNICs: the CNIC, email and mobile matching is enough,
// as for anyone else (owner, 2026-11-20, partner report H35; it was password-only
// from 2026-10-23). The other CNIC's mobile is still refused.
func TestSharedInboxMatchingDetailsIsReturning(t *testing.T) {
	m, mail, a, token, now := fixture(t)
	ctx := context.Background()
	m.update(ctx, func(s *State) {
		s.People[a.CNIC] = Person{Email: "family@example.test", Mobile: "03001111111"}
		s.People["4210100000012"] = Person{Email: "family@example.test", Mobile: "03002222222"}
	})
	if e := m.Begin(ctx, token, "existing", "family@example.test", "03002222222"); !errors.Is(e, ErrMismatch) || mail.count != 0 {
		t.Fatal("the other CNIC's mobile was accepted", e)
	}
	*now = now.Add(time.Minute)
	if e := m.Begin(ctx, token, "existing", "family@example.test", "03001111111"); e != nil || mail.to != "family@example.test" {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, token, mail.code, true); e != nil {
		t.Fatal(e)
	}
	if v, e := m.Authorize(ctx, token); e != nil || v.Path != "returning" {
		t.Fatal("shared inbox with matching details is not returning", e, v.Path)
	}
}

func TestProvenReplacementRevokesOtherGrants(t *testing.T) {
	m, mail, a, token, now := fixture(t)
	ctx := context.Background()
	m.Begin(ctx, token, "new", "owner@example.test", "")
	m.Verify(ctx, token, mail.code, true)
	m.Prove(ctx, a)
	other := a
	other.ID = "other"
	other.Tenant = "other"
	h, _ := m.Handoff(ctx, other)
	second, _ := m.Exchange(ctx, h)
	*now = now.Add(time.Minute)
	m.Begin(ctx, second, "returning", "owner@example.test", "")
	m.Verify(ctx, second, mail.code, true)
	if e := m.ReplaceProven(ctx, a.CNIC, other.Tenant, other.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Authorize(ctx, token); e == nil {
		t.Fatal("old partner grant survived replacement")
	}
	if _, e := m.Authorize(ctx, second); e != nil {
		t.Fatal("current proof session lost")
	}
	p, _ := m.Person(ctx, a.CNIC)
	if !p.Stale {
		t.Fatal("replacement available before vault promotion")
	}
	m.Prove(ctx, other)
	p, _ = m.Person(ctx, a.CNIC)
	if p.Stale || p.Version != 1 {
		t.Fatal("replacement not promoted")
	}
}

// Matching email and mobile is the person pyPSX registered; anything else is
// refused before a code is sent (owner, 2026-10-29).
func TestKnownPersonMatchesEmailAndMobile(t *testing.T) {
	m, mail, a, token, now := fixture(t)
	ctx := context.Background()
	m.update(ctx, func(s *State) { s.People[a.CNIC] = Person{Email: "owner@example.test", Mobile: "03001234567"} })
	if e := m.Begin(ctx, token, "existing", "owner@example.test", "+923001234567"); e != nil || mail.to != "owner@example.test" {
		t.Fatal(e)
	}
	m.Verify(ctx, token, mail.code, true)
	if v, _ := m.Authorize(ctx, token); v.Path != "returning" {
		t.Fatal("registered person asked for a password", v.Path)
	}
	*now = now.Add(time.Minute)
	sent := mail.count
	for _, c := range [][2]string{{"owner@example.test", "03119999999"}, {"new@example.test", "03001234567"}, {"owner@example.test", ""}} {
		if e := m.Begin(ctx, token, "existing", c[0], c[1]); !errors.Is(e, ErrMismatch) {
			t.Fatalf("%v: %v, want ErrMismatch", c, e)
		}
	}
	if mail.count != sent {
		t.Fatal("a code was sent for details that do not match")
	}
}

// In use, a session stays open (2026-10-28: it ended mid-form after 15 minutes);
// a gone session says so instead of pretending to send a code.
func TestSessionStaysOpenWhileUsed(t *testing.T) {
	m, mail, _, token, now := fixture(t)
	ctx := context.Background()
	m.Begin(ctx, token, "new", "owner@example.test", "")
	m.Verify(ctx, token, mail.code, true)
	for i := 0; i < 4; i++ { // an hour and a half of steady use
		*now = now.Add(20 * time.Minute)
		if _, e := m.Authorize(ctx, token); e != nil {
			t.Fatalf("session closed while in use, after %d minutes", 20*(i+1))
		}
	}
	*now = now.Add(absoluteLimit)
	if _, e := m.Authorize(ctx, token); e == nil {
		t.Fatal("session outlived the absolute limit")
	}
	if e := m.Begin(ctx, token, "new", "owner@example.test", ""); !errors.Is(e, ErrEnded) {
		t.Fatalf("ended session: %v, want ErrEnded", e)
	}
}

// The hosted page's CNIC must be the application's; three misses end the session
// (owner, 2026-11-07).
func TestConfirmCNIC(t *testing.T) {
	m, _, a, token, _ := fixture(t)
	ctx := context.Background()
	if e := m.ConfirmCNIC(ctx, token, a.CNIC[:5]+"-"+a.CNIC[5:12]+"-"+a.CNIC[12:]); e != nil {
		t.Fatalf("right CNIC with dashes: %v", e)
	}
	if e := m.ConfirmCNIC(ctx, token, "4210100000012"); !errors.Is(e, ErrCNIC) {
		t.Fatalf("wrong CNIC: %v", e)
	}
	if e := m.ConfirmCNIC(ctx, token, a.CNIC[:12]); !errors.Is(e, ErrCNIC) {
		t.Fatalf("short CNIC: %v", e)
	}
	if e := m.ConfirmCNIC(ctx, token, "0000000000000"); !errors.Is(e, ErrEnded) {
		t.Fatalf("third miss: %v", e)
	}
	if _, e := m.Get(ctx, token); e == nil {
		t.Fatal("session kept after three misses")
	}
	if e := m.ConfirmCNIC(ctx, "invented", a.CNIC); !errors.Is(e, ErrEnded) {
		t.Fatalf("no session: %v", e)
	}
}
