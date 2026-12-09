package custody

import (
	"context"
	"errors"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The one-time repair of people #518 left unproven (owner, 2026-12-03; cmd/custody-repair).
// An operator's tool only: kyc-api and kyc-worker never look a device up by application.

// ProofCheck is what custody says about one application's proof, as yes or no.
type ProofCheck struct {
	PersonKnown bool `json:"person_known"` // CDC's contact of record is there (RecordKYCContact)
	NotStale    bool `json:"not_stale"`
	NotProven   bool `json:"not_proven"`
	Device      bool `json:"device"` // a remembered browser of this application, verified, consented, at the person's version
}

func (c ProofCheck) OK() bool { return c.PersonKnown && c.NotStale && c.NotProven && c.Device }

func (m *Manager) proofCheck(s *State, app store.Application) (ProofCheck, Session) {
	p, known := s.People[app.CNIC]
	c := ProofCheck{PersonKnown: known && p.KYC, NotStale: known && !p.Stale, NotProven: known && p.ProvenAt.IsZero()}
	var best Device
	for _, d := range s.Devices {
		v := d.Session
		if v.Tenant == app.Tenant && v.AppID == app.ID && v.CNIC == app.CNIC && v.Path == "new" && v.Verified && v.Consent &&
			v.Version == p.Version && d.Expires.After(m.now()) && d.Expires.After(best.Expires) {
			best, c.Device = d, true
		}
	}
	return c, best.Session
}

// PreviewProof reads only: it takes no lock and writes no row.
func (m *Manager) PreviewProof(ctx context.Context, app store.Application) (ProofCheck, error) {
	if _, ok := m.Repo.(store.ManagedReader); !ok {
		return ProofCheck{}, errors.New("custody: this store cannot be read without writing")
	}
	s, e := m.readShard(ctx, m.personShard(app.CNIC, app.Tenant, app.ID))
	if e != nil {
		return ProofCheck{}, e
	}
	c, _ := m.proofCheck(&s, app)
	return c, nil
}

// RepairProof checks again under the lock and, only when every check holds, proves the
// person as Prove does. done false: nothing about the person was changed.
func (m *Manager) RepairProof(ctx context.Context, app store.Application) (c ProofCheck, done bool, err error) {
	err = m.updateShard(ctx, m.personShard(app.CNIC, app.Tenant, app.ID), func(s *State) {
		var v Session
		if c, v = m.proofCheck(s, app); c.OK() {
			m.enroll(s, v)
			done = m.promote(s, app)
		}
	})
	return c, done, err
}
