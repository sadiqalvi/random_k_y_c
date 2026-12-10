package custody

import (
	"context"
	"time"
)

// The person, not only the browser (owner, 2026-12-10: "remember the id, and not just the
// device, so if the user logs in from their phone, or switches browser they wont have to
// face [the sign-in]"; owner's choice: always, until details change). A remembered device
// (device.go) skips the CNIC and the email code only on a browser that passed them. Now a
// partner's link for an application whose person passed pyPSX's email code for that same
// application opens verified on any device: the partner's app, which made the link server
// to server for its signed-in user, vouches for the person.
//
// Scope: the same partner (tenant), the same application and the same CNIC. The person's
// record is shared by every partner, and another partner's application for the same CNIC
// still asks for the code before pyPSX reuses the CDC account (TestManagedHostedCustodyAnd-
// GeneratedPassword). A per-partner scope would let one user of a partner's app start a
// new application with someone else's CNIC and be let in.
//
// It ends when the person's details change (Stale, ReplaceProven: the version moves on), as
// a remembered device does; it does not expire with time.
//
// What this gives up: on a new device the partner's own sign-in is the only check, where
// the email code was a second one. pyPSX holds the person's CDC password, so the page can
// submit and correct on CDC.

// Vouch is the verified session of the application whose person passed the email code,
// kept per tenant:app, with when.
type Vouch struct {
	Session Session
	At      time.Time
}

func (s *State) vouched() map[string]Vouch {
	if s.Vouched == nil {
		s.Vouched = map[string]Vouch{}
	}
	return s.Vouched
}

// recordVouch keeps the verified session v for its application (Verify, after the code).
func (m *Manager) recordVouch(s *State, v Session) {
	if v.CNIC == "" || !v.Verified || !v.Consent {
		return
	}
	v.Digest, v.Attempts, v.CNICMisses, v.ReturnURL, v.Used = "", 0, 0, "", false
	s.vouched()[v.Tenant+":"+v.AppID] = Vouch{Session: v, At: m.now()}
}

// vouchFor is the application's vouch when it is still good, else one made from what
// pyPSX already held before vouches were kept (a remembered browser, an enrollment or an
// open verified session for this application at the person's current version).
func (m *Manager) vouchFor(s *State, tenant, app, cnic string) (Session, bool) {
	good := func(v Session) bool {
		return v.Tenant == tenant && v.AppID == app && v.CNIC == cnic && v.Verified && v.Consent &&
			v.Version == s.People[cnic].Version
	}
	if w, ok := s.Vouched[tenant+":"+app]; ok && good(w.Session) {
		return w.Session, true
	}
	for _, d := range s.devices(m.now()) {
		if good(d.Session) {
			m.recordVouch(s, d.Session)
			return d.Session, true
		}
	}
	if e, ok := s.Enrollment[tenant+":"+app]; ok && good(e) {
		m.recordVouch(s, e)
		return e, true
	}
	for _, v := range s.Sessions {
		if good(v) {
			m.recordVouch(s, v)
			return v, true
		}
	}
	return Session{}, false
}

// VerifyByPartner: the partner's new link (Exchange) for an application whose person passed
// pyPSX's email code for it before. The session becomes that verified session again, keeping
// the new link's return address. False when the session is unknown or already verified, the
// application has no CNIC, or there is no good vouch for this tenant, application and CNIC.
func (m *Manager) VerifyByPartner(ctx context.Context, sessionToken string) bool {
	ok := false
	_, _ = m.inToken(ctx, sessionToken, func(s *State) {
		k := m.hash(sessionToken)
		v, found := s.Sessions[k]
		if !found || v.Verified || v.CNIC == "" {
			return
		}
		w, vouched := m.vouchFor(s, v.Tenant, v.AppID, v.CNIC)
		if !vouched {
			return
		}
		w.ReturnURL = v.ReturnURL
		w.VerifiedAt = m.now()
		w.Expires = m.now().Add(idleLimit)
		s.Sessions[k] = w
		ok = true
	})
	return ok
}
