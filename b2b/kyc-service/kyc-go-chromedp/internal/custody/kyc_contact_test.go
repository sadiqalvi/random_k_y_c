package custody

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Owner, 2026-11-13: the email and mobile on the CDC KYC application, once CDC
// confirmed them, are the contact of record. A partner can fill the first pyPSX
// email step; it cannot replace this, and a returning user is told which
// (masked) contact to use.
func TestKYCContactIsTheContactOfRecord(t *testing.T) {
	m, mail, a, token, now := fixture(t)
	ctx := context.Background()
	// First visit: the partner's app filled the first email step.
	if e := m.Begin(ctx, token, "new", "partner@example.test", "03000000000"); e != nil {
		t.Fatal(e)
	}
	if e := m.Verify(ctx, token, mail.code, true); e != nil {
		t.Fatal(e)
	}
	// CDC registration accepted both codes for the applicant's own contact.
	changed, e := m.RecordKYCContact(ctx, a.CNIC, " Own@Example.test ", "+92 300 1112223")
	if e != nil || !changed {
		t.Fatal("KYC contact not recorded", e)
	}
	before, _ := m.Person(ctx, a.CNIC)
	if before.Email != "own@example.test" || before.Mobile != "03001112223" || !before.KYC {
		t.Fatalf("record %+v", before)
	}
	// The CDC password proof that follows keeps the KYC contact and still proves.
	if e := m.Prove(ctx, a); e != nil {
		t.Fatal(e)
	}
	p, _ := m.Person(ctx, a.CNIC)
	if p.Email != "own@example.test" || p.Mobile != "03001112223" || p.ProvenAt.IsZero() || p.Version != before.Version {
		t.Fatalf("proof replaced the KYC contact or did not prove: %+v", p)
	}
	if email, mobile := m.Contact(ctx, a.Tenant, a.ID, a.CNIC); email != "own@example.test" || mobile != "03001112223" {
		t.Fatal("KYC and broker emails would not go to the KYC contact", email, mobile)
	}
	// Coming back with the partner's email: refused, nothing sent, the KYC
	// contact named masked.
	again, e := m.Handoff(ctx, a)
	if e != nil {
		t.Fatal(e)
	}
	if again, e = m.Exchange(ctx, again); e != nil {
		t.Fatal(e)
	}
	sentBefore := mail.count
	e = m.Begin(ctx, again, "existing", "partner@example.test", "03000000000")
	var me *MismatchError
	if !errors.Is(e, ErrMismatch) || !errors.As(e, &me) || !me.KYC || me.Email != "o•••@example.test" || me.Mobile != "0300•••223" || mail.count != sentBefore {
		t.Fatalf("mismatch %v %+v sent=%d", e, me, mail.count-sentBefore)
	}
	// With the KYC contact: the code goes to it (after the one-a-minute gap).
	*now = now.Add(2 * time.Minute)
	if e := m.Begin(ctx, again, "existing", "own@example.test", "0300-1112223"); e != nil || mail.to != "own@example.test" {
		t.Fatal("KYC contact refused", e, mail.to)
	}
}

// Page 50: CDC confirms the email and the SIM one at a time (its email code, its
// SMS code, or verifying them itself after step 1). Both together become the
// contact of record; afterwards a newly confirmed channel replaces that one.
func TestKYCChannelsBecomeTheContactTogether(t *testing.T) {
	m, _, a, _, _ := fixture(t)
	ctx := context.Background()
	if changed, e := m.RecordKYCChannel(ctx, a.CNIC, "email", "own@example.test"); e != nil || changed {
		t.Fatal("one channel must wait for the other", changed, e)
	}
	if p, _ := m.Person(ctx, a.CNIC); p.KYC || p.Email != "" {
		t.Fatalf("half a contact became the record: %+v", p)
	}
	if changed, e := m.RecordKYCChannel(ctx, a.CNIC, "mobile", "03001112223"); e != nil || !changed {
		t.Fatal("both channels did not become the record", e)
	}
	p, _ := m.Person(ctx, a.CNIC)
	if !p.KYC || p.Email != "own@example.test" || p.Mobile != "03001112223" || p.PendingEmail != "" || p.PendingMobile != "" {
		t.Fatalf("record %+v", p)
	}
	if changed, e := m.RecordKYCChannel(ctx, a.CNIC, "mobile", "03009998887"); e != nil || !changed {
		t.Fatal("a newly confirmed mobile did not replace the old one", e)
	}
	if p, _ = m.Person(ctx, a.CNIC); p.Mobile != "03009998887" || p.Email != "own@example.test" {
		t.Fatalf("record %+v", p)
	}
	if _, e := m.RecordKYCChannel(ctx, a.CNIC, "mobile", "12345"); e == nil {
		t.Fatal("not a Pakistani mobile number")
	}
	if _, e := m.RecordKYCChannel(ctx, a.CNIC, "email", "not an email"); e == nil {
		t.Fatal("not an email")
	}
}

func TestValidKYCContact(t *testing.T) {
	for _, c := range []struct {
		email, mobile, wantEmail, wantMobile string
		ok                                   bool
	}{
		{"Own@Example.test", "03001112223", "own@example.test", "03001112223", true},
		{"own@example.test", "+923001112223", "own@example.test", "03001112223", true},
		{"own@example.test", "0300 111 2223", "own@example.test", "03001112223", true},
		{"own@example.test", "030011122233", "", "", false}, // 12 digits
		{"own@example.test", "04211112223", "", "", false},  // a landline
		{"Own <own@example.test>", "03001112223", "", "", false},
		{"", "03001112223", "", "", false},
	} {
		e, m, ok := ValidKYCContact(c.email, c.mobile)
		if ok != c.ok || e != c.wantEmail || m != c.wantMobile {
			t.Errorf("%q %q: %q %q %v", c.email, c.mobile, e, m, ok)
		}
	}
	if MaskEmail("sadiq@gmail.com") != "s•••@gmail.com" || MaskMobile("03062486537") != "0306•••537" {
		t.Fatal(MaskEmail("sadiq@gmail.com"), MaskMobile("03062486537"))
	}
}
