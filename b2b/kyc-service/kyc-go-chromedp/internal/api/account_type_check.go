package api

import (
	"bytes"
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"io"
	"net/http"

	"github.com/pypsx/kyc-go-chromedp/internal/policy"
)

// knownAccountTypes refuses an account type other than ASN or NOR anywhere in a
// request (PYPSX-2422); which type an application has is set at create.
func knownAccountTypes(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := policy.CheckType(r.URL.Query().Get("account_type")); err != nil {
			writeErr(w, 422, "PYPSX-2422", err.Error())
			return
		}
		if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodDelete {
			raw, err := readRawBody(r)
			if err != nil {
				writeErr(w, 413, "PYPSX-2402", "request body too large (max 25 MB)")
				return
			}
			if err := policy.CheckPayload(raw); err != nil {
				writeErr(w, 422, "PYPSX-2422", err.Error())
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		next.ServeHTTP(w, r)
	})
}

// chooseAccountType records the person's choice (Sahulat or Normal; owner,
// 2026-11-12) on an application nothing has been done for on CDC yet. Once CDC
// work has started the type stays: CDC's own decides (steps.recordGate) and its
// page 113 cannot switch an existing account (known-issues #312). "" keeps the type.
func (s *Server) chooseAccountType(ctx context.Context, tenant, id, raw string) error {
	want, err := policy.Normalize(raw)
	if err != nil || want == "" {
		return err
	}
	app, err := s.st.GetApplication(ctx, tenant, id)
	if err != nil {
		return err
	}
	if want == policy.Of(app.AccountType) || app.Status != "IN_PROGRESS" || app.CurrentPage != "" {
		return nil
	}
	if err := s.st.SetAccountType(ctx, tenant, id, want); err != nil {
		return err
	}
	s.refreshEvaluation(ctx, tenant, id)
	return nil
}

// accountLabel is the type as the dashboards and partners show it.
func accountLabel(t string) string {
	switch t {
	case policy.Normal:
		return "Normal"
	case policy.Sahulat:
		return "Asaan (Sahulat)"
	}
	return "Not chosen yet"
}

// accountTypeLocked: work on CDC has begun, so CDC holds the type (the rule
// chooseAccountType keeps a type by).
func accountTypeLocked(a store.Application) bool {
	return a.Status != "IN_PROGRESS" || a.CurrentPage != ""
}
