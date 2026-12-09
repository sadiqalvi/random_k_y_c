// The per-application metadata kept under the managed-state key "partner-ui:<tenant>:<id>":
// the sign-up terms and CDC consents the hosted page reads (hosted_consent.go), and
// Enabled, which marks an application started in the retired sealed mode so its views
// stay masked. Moved out of partner_flow.go in HOSTED_ROADMAP Step 2a (2026-12-08); the
// key keeps its old name because stored rows use it.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type uiAcceptance struct {
	Version, Page string
	Expires       time.Time
}

type uiMeta struct {
	Enabled       bool `json:"enabled"`
	Email, Mobile string
	// The person ticked "I agree to the Terms and Conditions" on the partner's sign-up page (owner,
	// 2026-10-27): pyPSX's terms cover keeping the CDC sign-in, so this is the retention consent too.
	TermsVersion    string     `json:"terms_version,omitempty"`
	TermsAcceptedAt *time.Time `json:"terms_accepted_at,omitempty"`
	// CDCConsents are the CDC text versions linked when the combined tick was given
	// (bundledTermsVersion): page -> version. A page missing here asks on its own.
	CDCConsents map[string]string       `json:"cdc_consents,omitempty"`
	Origins     []string                `json:"origins,omitempty"`
	Acceptances map[string]uiAcceptance `json:"acceptances,omitempty"`
}

func (s *Server) uiMetadata(ctx context.Context, tenant, id string, change func(*uiMeta) error) (uiMeta, error) {
	var out uiMeta
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		return out, errors.New("repository unavailable")
	}
	if change == nil { // a read writes nothing (managed_read.go, P2-3)
		raw, e := s.managedRead(ctx, "partner-ui:"+tenant+":"+id)
		if e == nil {
			e = json.Unmarshal(raw, &out)
		}
		return out, e
	}
	e := repo.ManagedUpdate(ctx, "partner-ui:"+tenant+":"+id, func(raw *json.RawMessage) error {
		if e := json.Unmarshal(*raw, &out); e != nil {
			return e
		}
		if change != nil {
			if e := change(&out); e != nil {
				return e
			}
			b, e := json.Marshal(out)
			*raw = b
			return e
		}
		return nil
	})
	return out, e
}
func (s *Server) isSealed(ctx context.Context, tenant, id string) bool {
	m, e := s.uiMetadata(ctx, tenant, id, nil)
	return e != nil || m.Enabled
}
