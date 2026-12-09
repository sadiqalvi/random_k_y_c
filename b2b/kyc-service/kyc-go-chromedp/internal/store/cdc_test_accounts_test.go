package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

// fakeSealer stands in for the vault: it binds the sealed bytes to the AAD.
type fakeSealer struct{}

func (fakeSealer) Seal(_ context.Context, aad, plain []byte) ([]byte, error) {
	out := append(append([]byte{}, aad...), 0xff)
	for _, b := range plain {
		out = append(out, b^0x5a)
	}
	return out, nil
}
func (fakeSealer) Open(_ context.Context, aad, sealed []byte) ([]byte, error) {
	if !bytes.HasPrefix(sealed, append(append([]byte{}, aad...), 0xff)) {
		return nil, errors.New("wrong account")
	}
	var out []byte
	for _, b := range sealed[len(aad)+1:] {
		out = append(out, b^0x5a)
	}
	return out, nil
}

// Owner, 2026-10-31: the admin dashboard lists the test accounts with their
// full CNIC and adds new ones (CNIC and password); at most ten are walked a
// night (five until 2026-11-23); nothing is deleted, an account is paused instead.
func TestCDCTestAccountsMemory(t *testing.T) { checkTestAccounts(t, NewMemory()) }

func TestCDCTestAccountsPostgres(t *testing.T) { checkTestAccounts(t, cdcPostgresForTest(t)) }

func checkTestAccounts(t *testing.T, st CDCTestAccountStore) {
	ctx := context.Background()
	var s fakeSealer
	fp, sealed, err := SealTestAccount(ctx, s, "42101-0000000-1", "secret-1")
	if err != nil || fp != TestIdentityFingerprint("4210100000001") || bytes.Contains(sealed, []byte("secret-1")) {
		t.Fatalf("seal: %v", err)
	}
	if err := st.SaveCDCTestAccount(ctx, CDCTestAccount{Fingerprint: fp, Label: "form-saved", Stage: StageFormSaved, Purpose: "hub and broker page", AddedBy: "owner@example.test", Sealed: sealed, Active: true}); err != nil {
		t.Fatal(err)
	}
	list, err := st.CDCTestAccounts(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	cnic, password, ok, err := OpenTestAccount(ctx, s, list[0])
	if err != nil || !ok || cnic != "4210100000001" || password != "secret-1" || list[0].Purpose != "hub and broker page" {
		t.Fatalf("open %q %q %v %v", cnic, password, ok, err)
	}
	// An update without credentials keeps the saved ones.
	if err := st.SaveCDCTestAccount(ctx, CDCTestAccount{Fingerprint: fp, Label: "form-saved", Stage: StageSubmitted, Purpose: "now submitted", Active: true}); err != nil {
		t.Fatal(err)
	}
	list, _ = st.CDCTestAccounts(ctx)
	if _, password, _, _ := OpenTestAccount(ctx, s, list[0]); password != "secret-1" || list[0].Stage != StageSubmitted || list[0].AddedBy != "owner@example.test" {
		t.Fatalf("update lost data: %+v", list[0])
	}
	// MaxActiveTestAccounts walked at most (ten since 2026-11-23).
	for i := 2; i <= MaxActiveTestAccounts; i++ {
		fpi, sealedi, _ := SealTestAccount(ctx, s, fmt.Sprintf("42101000%03d01", i), "p")
		if err := st.SaveCDCTestAccount(ctx, CDCTestAccount{Fingerprint: fpi, Label: fmt.Sprintf("id-%d", i), Stage: StageRegistered, Sealed: sealedi, Active: true}); err != nil {
			t.Fatal(err)
		}
	}
	fp6, sealed6, _ := SealTestAccount(ctx, s, fmt.Sprintf("42101000%03d01", MaxActiveTestAccounts+1), "p")
	if err := st.SaveCDCTestAccount(ctx, CDCTestAccount{Fingerprint: fp6, Label: "id-6", Stage: StageRegistered, Sealed: sealed6, Active: true}); !errors.Is(err, ErrTooManyTestAccounts) {
		t.Fatalf("active account over the limit: %v", err)
	}
	if err := st.SaveCDCTestAccount(ctx, CDCTestAccount{Fingerprint: fp6, Label: "id-6", Stage: StageRegistered, Sealed: sealed6, Active: false}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetCDCTestAccountActive(ctx, fp6, true); !errors.Is(err, ErrTooManyTestAccounts) {
		t.Fatalf("resume over the limit: %v", err)
	}
	if err := st.SetCDCTestAccountActive(ctx, fp, false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetCDCTestAccountActive(ctx, fp6, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetCDCTestAccountActive(ctx, "missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	// The night's result is kept on the account.
	report, _ := json.Marshal(map[string]any{"ok": true, "pages": []string{"1", "56", "62.1"}})
	at := time.Date(2026, 10, 31, 23, 0, 0, 0, time.UTC)
	if err := st.RecordCDCTestAccountWalk(ctx, fp6, report, at); err != nil {
		t.Fatal(err)
	}
	list, _ = st.CDCTestAccounts(ctx)
	if len(list) != MaxActiveTestAccounts+1 {
		t.Fatalf("nothing is deleted: %d accounts", len(list))
	}
	for _, a := range list {
		if a.Fingerprint == fp6 && (a.LastWalkAt == nil || !a.LastWalkAt.Equal(at) || !bytes.Contains(a.LastWalk, []byte("62.1"))) {
			t.Fatalf("walk result: %+v", a)
		}
	}
	// Another account's sealed bytes do not open under this fingerprint.
	other := list[0]
	other.Fingerprint = "x"
	if _, _, _, err := OpenTestAccount(ctx, s, other); err == nil {
		t.Fatal("sealed credentials must be bound to their account")
	}
	// Ten are walked, and a fresh account still saves and resumes active: it never
	// signs in, so it is not one of the ten (2026-11-12, it was saved paused).
	fpF, sealedF, _ := SealFreshTestAccount(ctx, s, "4210100000701", "", "owner@example.test", "03001234567")
	if err := st.SaveCDCTestAccount(ctx, CDCTestAccount{Fingerprint: fpF, Label: "fresh-signup", Stage: StageFresh, Sealed: sealedF, Active: true}); err != nil {
		t.Fatalf("fresh account beside five walked: %v", err)
	}
	if err := st.SetCDCTestAccountActive(ctx, fpF, false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetCDCTestAccountActive(ctx, fpF, true); err != nil {
		t.Fatalf("fresh account resumed beside five walked: %v", err)
	}
}

// A fresh account is not one of the five signed in each night, and its email and
// mobile stay sealed (owner, 2026-11-06: the sign-up walk).
func TestFreshTestAccountContact(t *testing.T) {
	ctx := context.Background()
	s := fakeSealer{}
	fp, sealed, err := SealFreshTestAccount(ctx, s, "4210100000011", "", "owner@example.test", "03001234567")
	if err != nil {
		t.Fatal(err)
	}
	a := CDCTestAccount{Fingerprint: fp, Label: "fresh", Stage: StageFresh, Sealed: sealed, Active: true}
	email, mobile, err := OpenTestAccountContact(ctx, s, a)
	if err != nil || email != "owner@example.test" || mobile != "03001234567" {
		t.Fatalf("%q %q %v", email, mobile, err)
	}
	if n := walked([]CDCTestAccount{a}, ""); n != 0 {
		t.Fatalf("a fresh account counted as walked: %d", n)
	}
}
