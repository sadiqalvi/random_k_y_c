package custody

import "context"

// The person, not only the browser (owner, 2026-12-10: "remember the id, and not just the
// device, so if the user logs in from their phone, or switches browser they wont have to
// face [the sign-in]"; owner's choice: always, until details change). A remembered device
// (device.go) skips the CNIC and the email code only on a browser that passed them. Now a
// partner's link for an application whose person pyPSX has already proven (an email code
// passed, ProvenAt) opens verified on any device: the partner's app, which made the link
// server to server for its signed-in user, vouches for the person. It ends when the
// person's details change (Version, Stale) or their proof is revoked, as a device does;
// it does not expire with time.
//
// What this gives up: on a new device the partner's own sign-in is the only check, where
// the email code was a second one. pyPSX holds the person's CDC password, so the page can
// submit and correct on CDC.

// VerifyByPartner: the partner's new link (Exchange) for a person who passed pyPSX's email
// code before (proven, or a verified enrollment for this application). The
// session becomes verified at once, with the person's contact and version. False when
// the session is unknown or already verified, the application has no CNIC yet, or the
// person was never proven, is stale or revoked.
func (m *Manager) VerifyByPartner(ctx context.Context, sessionToken string) bool {
	ok := false
	_, _ = m.inToken(ctx, sessionToken, func(s *State) {
		k := m.hash(sessionToken)
		v, found := s.Sessions[k]
		if !found || v.Verified || v.CNIC == "" {
			return
		}
		p := s.People[v.CNIC]
		email, mobile, vouched := p.Email, p.Mobile, partnerVouches(p)
		if !vouched {
			// The code passed for this application but the worker has not recorded the
			// proof yet (promote, at CDC's codes): its verified enrollment counts.
			for _, e := range s.Enrollment {
				if e.Tenant == v.Tenant && e.AppID == v.AppID && e.Verified && e.Consent && e.Version == p.Version && e.Email != "" && !p.Stale {
					email, mobile, vouched = e.Email, e.Mobile, true
					break
				}
			}
		}
		if !vouched {
			return
		}
		v.Verified, v.Consent = true, true
		v.Email, v.Mobile, v.Version = email, mobile, p.Version
		v.VerifiedAt = m.now()
		v.Expires = m.now().Add(idleLimit)
		v.Digest, v.Attempts, v.CNICMisses = "", 0, 0
		s.Sessions[k] = v
		ok = true
	})
	return ok
}

// partnerVouches: the person passed pyPSX's email code, and nothing since has made that
// proof stale or revoked it.
func partnerVouches(p Person) bool {
	if p.ProvenAt.IsZero() || p.Stale || p.Email == "" {
		return false
	}
	return p.RevokedAt.IsZero() || p.RevokedAt.Before(p.ProvenAt)
}
