package custody

import (
	"context"
	"errors"
	"testing"
)

// The local-testing switch (owner, 2026-12-05): any six digits pass as the pyPSX email code, but
// only with KYC_DEV_ACCEPT_ANY_CODE=on and a hosted page on this machine. On kyc.pypsx.com, with
// no origin, or with the switch off, a wrong code is refused as before.
func TestDevAcceptAnyCodeOnlyOnALocalStack(t *testing.T) {
	for _, c := range []struct {
		name, toggle, origin string
		anyCode              bool
	}{
		{"off", "", "http://localhost:18088", false},
		{"production origin", "on", "https://kyc.pypsx.com", false},
		{"no origin", "on", "", false},
		{"https on localhost", "on", "https://localhost:18088", false},
		{"local stack", "on", "http://localhost:18088", true},
		{"127.0.0.1", "on", "http://127.0.0.1:18088", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("KYC_DEV_ACCEPT_ANY_CODE", c.toggle)
			t.Setenv("KYC_HOSTED_ORIGIN", c.origin)
			if DevAcceptAnyCode() != c.anyCode {
				t.Fatalf("DevAcceptAnyCode() = %v", !c.anyCode)
			}
			m, mail, _, token, _ := fixture(t)
			ctx := context.Background()
			if e := m.Begin(ctx, token, "new", "owner@example.test", "03000000000"); e != nil {
				t.Fatal(e)
			}
			wrong := "000000"
			if mail.code == wrong {
				wrong = "111111"
			}
			if e := m.Verify(ctx, token, "12345", true); !errors.Is(e, ErrWrongCode) {
				t.Fatalf("five digits: %v", e)
			}
			e := m.Verify(ctx, token, wrong, true)
			if c.anyCode && e != nil {
				t.Fatalf("any six digits on a local stack: %v", e)
			}
			if !c.anyCode && !errors.Is(e, ErrWrongCode) {
				t.Fatalf("a wrong code was taken: %v", e)
			}
		})
	}
}
