package auth

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/pypsx/kyc-go-chromedp/internal/api"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type fakeLookup struct {
	byPrefix map[string]*store.APIKey
	err      error
	touched  []string
}

func (f *fakeLookup) GetAPIKeyByPrefix(_ context.Context, prefix string) (*store.APIKey, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.byPrefix[prefix], nil // nil when absent
}

func (f *fakeLookup) TouchAPIKey(_ context.Context, id string) { f.touched = append(f.touched, id) }

func mustHash(t *testing.T, s string) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte(s), bcrypt.MinCost) // MinCost: fast tests
	if err != nil {
		t.Fatal(err)
	}
	return string(h)
}

func TestAuthenticate_Success_TenantAndScopes(t *testing.T) {
	f := &fakeLookup{byPrefix: map[string]*store.APIKey{
		"PK_ABC": {ID: "k1", PartnerID: "partner-9", KeyHash: mustHash(t, "s3cret"), Scopes: []string{"kyc:write"}},
	}}
	a := New(f)

	// header casing/whitespace is normalized like the Broker API.
	p, err := a.Authenticate("  pk_abc ", " s3cret ")
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if p.Tenant != "PARTNER-9" {
		t.Errorf("tenant = %q, want PARTNER-9", p.Tenant)
	}
	got := append([]string(nil), p.Scopes...)
	sort.Strings(got)
	if want := []string{"kyc:read", "kyc:write"}; !reflect.DeepEqual(got, want) {
		t.Errorf("scopes = %v, want %v (write implies read)", got, want)
	}
	if len(f.touched) != 1 || f.touched[0] != "k1" {
		t.Errorf("expected TouchKey(k1), got %v", f.touched)
	}
}

func TestAuthenticate_AdminScopeIsSuperuser(t *testing.T) {
	f := &fakeLookup{byPrefix: map[string]*store.APIKey{
		"PK_ADM": {ID: "k", PartnerID: "p", KeyHash: mustHash(t, "pw"), Scopes: []string{"admin"}},
	}}
	p, err := New(f).Authenticate("PK_ADM", "pw")
	if err != nil {
		t.Fatal(err)
	}
	got := append([]string(nil), p.Scopes...)
	sort.Strings(got)
	if want := []string{"kyc:admin", "kyc:read", "kyc:write"}; !reflect.DeepEqual(got, want) {
		t.Errorf("scopes = %v, want all kyc scopes", got)
	}
}

func TestAuthenticate_BadSecret(t *testing.T) {
	f := &fakeLookup{byPrefix: map[string]*store.APIKey{
		"PK_ABC": {ID: "k", PartnerID: "p", KeyHash: mustHash(t, "right"), Scopes: []string{"kyc:read"}},
	}}
	if _, err := New(f).Authenticate("PK_ABC", "wrong"); !errors.Is(err, api.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
}

func TestAuthenticate_UnknownKey(t *testing.T) {
	f := &fakeLookup{byPrefix: map[string]*store.APIKey{}}
	if _, err := New(f).Authenticate("PK_NOPE", "x"); !errors.Is(err, api.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
}

func TestAuthenticate_TradingOnlyKeyHasNoKYCAccess(t *testing.T) {
	f := &fakeLookup{byPrefix: map[string]*store.APIKey{
		"PK_TRD": {ID: "k", PartnerID: "p", KeyHash: mustHash(t, "pw"), Scopes: []string{"trading:read", "market:read"}},
	}}
	if _, err := New(f).Authenticate("PK_TRD", "pw"); !errors.Is(err, api.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized (no kyc scope)", err)
	}
}

func TestAuthenticate_MissingCreds(t *testing.T) {
	a := New(&fakeLookup{byPrefix: map[string]*store.APIKey{}})
	for _, tc := range []struct{ id, sec string }{{"", "x"}, {"x", ""}, {"", ""}} {
		if _, err := a.Authenticate(tc.id, tc.sec); !errors.Is(err, api.ErrUnauthorized) {
			t.Errorf("Authenticate(%q,%q) err = %v, want ErrUnauthorized", tc.id, tc.sec, err)
		}
	}
}

func TestAuthenticate_LookupErrorPropagates(t *testing.T) {
	boom := errors.New("db down")
	f := &fakeLookup{err: boom}
	if _, err := New(f).Authenticate("PK_ABC", "pw"); !errors.Is(err, boom) {
		t.Errorf("err = %v, want db-down passthrough", err)
	}
}

func TestMapScopes(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"*"}, []string{"kyc:admin", "kyc:read", "kyc:write"}},
		{[]string{"kyc"}, []string{"kyc:admin", "kyc:read", "kyc:write"}},
		{[]string{"kyc:read"}, []string{"kyc:read"}},
		{[]string{"kyc:admin"}, []string{"kyc:admin", "kyc:read"}},
		{[]string{"trading:read"}, nil},
	}
	for _, c := range cases {
		got := MapScopes(c.in)
		sort.Strings(got)
		w := append([]string(nil), c.want...)
		sort.Strings(w)
		if !reflect.DeepEqual(got, w) {
			t.Errorf("MapScopes(%v) = %v, want %v", c.in, got, w)
		}
	}
}
