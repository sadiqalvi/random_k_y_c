package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
)

//go:embed migrations/0022_cdc_test_accounts.sql
var testAccountsSQL string

// CDCTestAccount is one CDC test account as the admin dashboard manages it
// (owner, 2026-10-31). Sealed holds the CNIC and the CDC password, encrypted
// with the vault key; only OpenTestAccount reads it (the nightly walk, a repair
// proof, a status check of the owner's own test application, and the admin
// list, which shows the full CNIC to the owner). LastWalk is the last night's
// result: page ids, outcome codes and counts, never a value.
type CDCTestAccount struct {
	Fingerprint string          `json:"fingerprint"`
	Label       string          `json:"label"`
	Stage       string          `json:"stage"`
	Purpose     string          `json:"purpose"`
	AddedBy     string          `json:"added_by,omitempty"`
	Sealed      []byte          `json:"-"`
	Active      bool            `json:"active"`
	SignupUsed  bool            `json:"signup_used"`
	Uses        int             `json:"uses"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	LastWalkAt  *time.Time      `json:"last_walk_at,omitempty"`
	LastWalk    json.RawMessage `json:"last_walk,omitempty"`
}

// MaxActiveTestAccounts is the walk's limit (steps.ReadOnlyCDCWalk): CDC sign-ins
// a night, paced, so the test accounts never look like a crowd. Five until
// 2026-11-23; ten since (owner: "raise the 5 account limit to 10", for the
// response checks on more stages). The walk's budget grew with it (cdc_walk.go).
const MaxActiveTestAccounts = 10

// ErrTooManyTestAccounts: an eleventh account would be walked; pause one first.
var ErrTooManyTestAccounts = errors.New("ten test accounts are already walked each night; pause one first")

// CDCTestAccountStore keeps the accounts. Save inserts or updates by
// fingerprint; a nil Sealed keeps the credentials already saved. Nothing is
// ever deleted: an account is paused (Active false) instead.
type CDCTestAccountStore interface {
	SaveCDCTestAccount(ctx context.Context, a CDCTestAccount) error
	CDCTestAccounts(ctx context.Context) ([]CDCTestAccount, error)
	SetCDCTestAccountActive(ctx context.Context, fingerprint string, active bool) error
	RecordCDCTestAccountWalk(ctx context.Context, fingerprint string, report json.RawMessage, at time.Time) error
}

// PausedTestAccounts is the labels of the test accounts the owner paused, by fingerprint
// (known-issues #558). A store without test accounts has none.
func PausedTestAccounts(ctx context.Context, st any) (map[string]string, error) {
	ts, ok := st.(CDCTestAccountStore)
	if !ok {
		return nil, nil
	}
	accounts, err := ts.CDCTestAccounts(ctx)
	if err != nil {
		return nil, err
	}
	paused := map[string]string{}
	for _, a := range accounts {
		if !a.Active {
			paused[a.Fingerprint] = a.Label
		}
	}
	return paused, nil
}

type testAccountSecret struct {
	CNIC     string `json:"cnic"`
	Password string `json:"password,omitempty"`
	// Email and Mobile: only a fresh account has them, for the sign-up walk's
	// page 63 (owner, 2026-11-06). Its own email and the SIM registered to it.
	Email  string `json:"email,omitempty"`
	Mobile string `json:"mobile,omitempty"`
	// OwnIBAN and OtherIBAN: the IBAN pair the nightly response checks send on
	// page 50.4 (owner, 2026-11-23: one that belongs to the CNIC, one that does
	// not; a generated one is added each night). The own one is sent last, so the
	// account ends each night with it.
	OwnIBAN   string `json:"own_iban,omitempty"`
	OtherIBAN string `json:"other_iban,omitempty"`
}

func testAccountAAD(fingerprint string) []byte {
	return []byte("cdc-test-account\x00" + fingerprint)
}

// SealTestAccount seals a CNIC and its CDC password (empty for an account that
// has not signed up on CDC) under the account's fingerprint.
func SealTestAccount(ctx context.Context, s DocumentSealer, cnic, password string) (fingerprint string, sealed []byte, err error) {
	return SealFreshTestAccount(ctx, s, cnic, password, "", "")
}

// SealFreshTestAccount also seals the email and mobile the sign-up walk sends.
func SealFreshTestAccount(ctx context.Context, s DocumentSealer, cnic, password, email, mobile string) (fingerprint string, sealed []byte, err error) {
	if s == nil {
		return "", nil, errors.New("test accounts need the vault key (KYC_VAULT_KEY)")
	}
	digits := digitsOnly(cnic)
	if len(digits) != 13 {
		return "", nil, errors.New("cnic must be 13 digits")
	}
	fingerprint = TestIdentityFingerprint(digits)
	plain, _ := json.Marshal(testAccountSecret{CNIC: digits, Password: password, Email: strings.TrimSpace(email), Mobile: strings.TrimSpace(mobile)})
	sealed, err = s.Seal(ctx, testAccountAAD(fingerprint), plain)
	for i := range plain {
		plain[i] = 0
	}
	return fingerprint, sealed, err
}

// OpenTestAccount reads an account's CNIC and password. ok is false for an
// account with no sealed credentials (one the walk's file created).
func OpenTestAccount(ctx context.Context, s DocumentSealer, a CDCTestAccount) (cnic, password string, ok bool, err error) {
	if len(a.Sealed) == 0 {
		return "", "", false, nil
	}
	if s == nil {
		return "", "", false, errors.New("test accounts need the vault key (KYC_VAULT_KEY)")
	}
	plain, err := s.Open(ctx, testAccountAAD(a.Fingerprint), a.Sealed)
	if err != nil {
		return "", "", false, err
	}
	var sec testAccountSecret
	err = json.Unmarshal(plain, &sec)
	for i := range plain {
		plain[i] = 0
	}
	if err != nil || len(sec.CNIC) != 13 {
		return "", "", false, errors.New("test account credentials unreadable")
	}
	return sec.CNIC, sec.Password, true, nil
}

// OpenTestAccountContact reads a fresh account's email and mobile.
func OpenTestAccountContact(ctx context.Context, s DocumentSealer, a CDCTestAccount) (email, mobile string, err error) {
	if len(a.Sealed) == 0 {
		return "", "", nil
	}
	if s == nil {
		return "", "", errors.New("test accounts need the vault key (KYC_VAULT_KEY)")
	}
	plain, err := s.Open(ctx, testAccountAAD(a.Fingerprint), a.Sealed)
	if err != nil {
		return "", "", err
	}
	var sec testAccountSecret
	err = json.Unmarshal(plain, &sec)
	for i := range plain {
		plain[i] = 0
	}
	if err != nil {
		return "", "", errors.New("test account credentials unreadable")
	}
	return sec.Email, sec.Mobile, nil
}

func digitsOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// walked counts the accounts the walk signs in as: active, with sealed
// credentials. A fresh account cannot sign in, so it is not one of the ten.
func walked(accounts []CDCTestAccount, except string) int {
	n := 0
	for _, a := range accounts {
		if a.Active && len(a.Sealed) > 0 && a.Stage != StageFresh && a.Fingerprint != except {
			n++
		}
	}
	return n
}

func (m *Memory) SaveCDCTestAccount(_ context.Context, a CDCTestAccount) error {
	if a.Fingerprint == "" || !ValidStage(a.Stage) {
		return errors.New("invalid CDC test account")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	if state.accounts == nil {
		state.accounts = map[string]CDCTestAccount{}
	}
	old, exists := state.accounts[a.Fingerprint]
	if a.Sealed == nil {
		a.Sealed = old.Sealed
	}
	if a.Active && a.Stage != StageFresh && len(a.Sealed) > 0 && walked(memoryAccounts(state), a.Fingerprint) >= MaxActiveTestAccounts {
		return ErrTooManyTestAccounts
	}
	now := m.now()
	a.CreatedAt, a.UpdatedAt = now, now
	if exists {
		a.CreatedAt, a.LastWalk, a.LastWalkAt = old.CreatedAt, old.LastWalk, old.LastWalkAt
		if a.AddedBy == "" {
			a.AddedBy = old.AddedBy
		}
	}
	state.accounts[a.Fingerprint] = a
	id := state.identities[a.Fingerprint]
	id.Fingerprint, id.Label, id.Stage = a.Fingerprint, a.Label, a.Stage
	state.identities[a.Fingerprint] = id
	return nil
}

// memoryAccounts is every account: the managed ones and the ledger rows the
// walk's file created (no credentials), like the Postgres table.
func memoryAccounts(state *memoryRepairs) []CDCTestAccount {
	out := []CDCTestAccount{}
	for fp, id := range state.identities {
		a, ok := state.accounts[fp]
		if !ok {
			a = CDCTestAccount{Fingerprint: fp, Active: true}
		}
		a.Label, a.Stage, a.SignupUsed, a.Uses = id.Label, id.Stage, id.SignupUsed, len(id.Uses)
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func (m *Memory) CDCTestAccounts(context.Context) ([]CDCTestAccount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return memoryAccounts(m.repairsLocked()), nil
}

func (m *Memory) SetCDCTestAccountActive(_ context.Context, fingerprint string, active bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	if _, ok := state.identities[fingerprint]; !ok {
		return ErrNotFound
	}
	if state.accounts == nil {
		state.accounts = map[string]CDCTestAccount{}
	}
	a, ok := state.accounts[fingerprint]
	if !ok {
		a = CDCTestAccount{Fingerprint: fingerprint}
	}
	if active && a.Stage != StageFresh && len(a.Sealed) > 0 && walked(memoryAccounts(state), fingerprint) >= MaxActiveTestAccounts {
		return ErrTooManyTestAccounts
	}
	a.Active, a.UpdatedAt = active, m.now()
	state.accounts[fingerprint] = a
	return nil
}

func (m *Memory) RecordCDCTestAccountWalk(_ context.Context, fingerprint string, report json.RawMessage, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.repairsLocked()
	if _, ok := state.identities[fingerprint]; !ok {
		return ErrNotFound
	}
	if state.accounts == nil {
		state.accounts = map[string]CDCTestAccount{}
	}
	a, ok := state.accounts[fingerprint]
	if !ok {
		a = CDCTestAccount{Fingerprint: fingerprint, Active: true}
	}
	t := at
	a.LastWalk, a.LastWalkAt = append(json.RawMessage(nil), report...), &t
	state.accounts[fingerprint] = a
	return nil
}

// TestAccountDetails is everything sealed for one test account but its CNIC.
type TestAccountDetails struct {
	Password  string
	Email     string
	Mobile    string
	OwnIBAN   string
	OtherIBAN string
}

// OpenTestAccountDetails reads every sealed detail. ok is false when nothing is
// sealed (an account the walk's file created).
func OpenTestAccountDetails(ctx context.Context, s DocumentSealer, a CDCTestAccount) (cnic string, d TestAccountDetails, ok bool, err error) {
	if len(a.Sealed) == 0 {
		return "", d, false, nil
	}
	if s == nil {
		return "", d, false, errors.New("test accounts need the vault key (KYC_VAULT_KEY)")
	}
	plain, err := s.Open(ctx, testAccountAAD(a.Fingerprint), a.Sealed)
	if err != nil {
		return "", d, false, err
	}
	var sec testAccountSecret
	err = json.Unmarshal(plain, &sec)
	for i := range plain {
		plain[i] = 0
	}
	if err != nil || len(sec.CNIC) != 13 {
		return "", d, false, errors.New("test account credentials unreadable")
	}
	return sec.CNIC, TestAccountDetails{Password: sec.Password, Email: sec.Email, Mobile: sec.Mobile, OwnIBAN: sec.OwnIBAN, OtherIBAN: sec.OtherIBAN}, true, nil
}

// SealTestAccountDetails seals a CNIC and its details. A field left empty in d
// keeps what was sealed before (previous may be nil), so saving a password no
// longer drops a fresh account's email and mobile, and saving the IBANs keeps the
// password (owner, 2026-11-23). Clear says which fields to empty on purpose.
func SealTestAccountDetails(ctx context.Context, s DocumentSealer, cnic string, d TestAccountDetails, previous *TestAccountDetails, clear map[string]bool) (fingerprint string, sealed []byte, err error) {
	if previous != nil {
		keep := func(now *string, before, name string) {
			if *now == "" && !clear[name] {
				*now = before
			}
		}
		keep(&d.Password, previous.Password, "password")
		keep(&d.Email, previous.Email, "email")
		keep(&d.Mobile, previous.Mobile, "mobile")
		keep(&d.OwnIBAN, previous.OwnIBAN, "own_iban")
		keep(&d.OtherIBAN, previous.OtherIBAN, "other_iban")
	}
	if s == nil {
		return "", nil, errors.New("test accounts need the vault key (KYC_VAULT_KEY)")
	}
	digits := digitsOnly(cnic)
	if len(digits) != 13 {
		return "", nil, errors.New("cnic must be 13 digits")
	}
	fingerprint = TestIdentityFingerprint(digits)
	plain, _ := json.Marshal(testAccountSecret{CNIC: digits, Password: d.Password, Email: strings.TrimSpace(d.Email), Mobile: strings.TrimSpace(d.Mobile),
		OwnIBAN: strings.TrimSpace(d.OwnIBAN), OtherIBAN: strings.TrimSpace(d.OtherIBAN)})
	sealed, err = s.Seal(ctx, testAccountAAD(fingerprint), plain)
	for i := range plain {
		plain[i] = 0
	}
	return fingerprint, sealed, err
}
