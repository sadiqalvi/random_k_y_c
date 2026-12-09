package custody

import (
	"context"
	"time"
)

// A remembered device (owner, 2026-11-12: "can we find a way to make sure that the
// user is the same, and then for them they are simply shown their respective page
// as soon as they come back"). After the email code, the browser keeps a random
// device token (an HttpOnly cookie) for that one application. On a later visit
// from the same browser (a new partner link, the same tab after the 30-minute
// idle limit, or the page opened again to see the status) the verified session
// is made again without the CNIC and the code. A new device still asks for both.
//
// What it does not change: the token names one partner's application only; the
// person's record moving on (Version, as after "details changed") ends it, as it
// ends a session (Authorize); it lasts deviceLimit from its last use; and
// ForgetDevice ends it ("Not you? Sign out on this device").
const deviceLimit = 30 * 24 * time.Hour

// Device is the verified session a device token restores (never the code).
type Device struct {
	Session Session
	Expires time.Time
}

func (s *State) devices(now time.Time) map[string]Device {
	if s.Devices == nil {
		s.Devices = map[string]Device{}
	}
	for k, d := range s.Devices {
		if now.After(d.Expires) {
			delete(s.Devices, k)
		}
	}
	return s.Devices
}

// RememberDevice records the verified session behind sessionToken and returns a
// new device token for the browser. One token per application per browser: a
// device token the browser already holds for this application is replaced.
func (m *Manager) RememberDevice(ctx context.Context, sessionToken, oldDevice string) (string, error) {
	t := Token()
	ok := false
	_, e := m.inToken(ctx, sessionToken, func(s *State) {
		v, found := s.Sessions[m.hash(sessionToken)]
		if !found || !v.Verified || !v.Consent {
			return
		}
		ds := s.devices(m.now())
		if old, had := ds[m.hash(oldDevice)]; had && old.Session.Tenant == v.Tenant && old.Session.AppID == v.AppID {
			delete(ds, m.hash(oldDevice))
		}
		v.Digest, v.Attempts, v.CNICMisses = "", 0, 0
		ds[m.hash(t)] = Device{Session: v, Expires: m.now().Add(deviceLimit)}
		ok = true
	})
	if e != nil {
		return "", e
	}
	if !ok {
		return "", ErrDenied
	}
	return t, nil
}

// restore makes the device's session verified again under sessionKey, when the
// device is for want (tenant:app) or want is "".
func (m *Manager) restore(s *State, device, sessionKey, want string) bool {
	ds := s.devices(m.now())
	d, ok := ds[m.hash(device)]
	if !ok || (want != "" && d.Session.Tenant+":"+d.Session.AppID != want) {
		return false
	}
	p := s.People[d.Session.CNIC]
	if d.Session.Version != p.Version {
		delete(ds, m.hash(device)) // the person's record moved on: the device is no proof any more
		return false
	}
	v := d.Session
	v.Path = d.Session.Path
	v.VerifiedAt = m.now()
	v.Expires = m.now().Add(idleLimit)
	s.Sessions[sessionKey] = v
	d.Expires = m.now().Add(deviceLimit)
	ds[m.hash(device)] = d
	return true
}

// VerifyOnDevice: the partner's new link (Exchange) opened in a browser that
// verified this same application before. The session becomes verified at once.
func (m *Manager) VerifyOnDevice(ctx context.Context, sessionToken, device string) bool {
	if device == "" {
		return false
	}
	ok := false
	_, _ = m.inToken(ctx, sessionToken, func(s *State) {
		k := m.hash(sessionToken)
		v, found := s.Sessions[k]
		if !found || v.Verified {
			return
		}
		ok = m.restore(s, device, k, v.Tenant+":"+v.AppID)
	})
	return ok
}

// ResumeDevice opens a new verified session for the device's application, for a
// browser whose session ended (idle limit) or that opens the page again to see
// where its application is. ErrDenied when the device is unknown or expired.
func (m *Manager) ResumeDevice(ctx context.Context, device string) (string, error) {
	if device == "" {
		return "", ErrDenied
	}
	t := Token()
	ok := false
	_, e := m.inDevice(ctx, device, func(s *State) { ok = m.restore(s, device, m.hash(t), "") })
	if e != nil {
		return "", e
	}
	if !ok {
		return "", ErrDenied
	}
	return t, nil
}

// ForgetDevice ends a device token ("Not you? Sign out on this device") and the
// session open with it.
func (m *Manager) ForgetDevice(ctx context.Context, device, sessionToken string) error {
	forget := func(s *State) {
		delete(s.devices(m.now()), m.hash(device))
		delete(s.Sessions, m.hash(sessionToken))
	}
	if _, err := m.inDevice(ctx, device, forget); err != nil {
		return err
	}
	// The session is in the device's row unless it was opened for another application.
	_, err := m.inToken(ctx, sessionToken, forget)
	return err
}

// ResumeDeviceFor is ResumeDevice for "Your own app" (owner, 2026-11-12: a partner
// cannot keep a user signed in past the idle limit, so pyPSX does it). The token
// must be for this tenant's application and for the same kind of client: one
// made inside pyPSX's secure fields (Elements, a pyPSX frame the partner cannot
// read) resumes only there, bound to the current Elements session; one made for
// a native app resumes only natively. Otherwise a native token, which the partner
// holds, could open the secure fields' plaintext, which their design forbids.
func (m *Manager) ResumeDeviceFor(ctx context.Context, device, tenant, app, elementsHash string) (string, error) {
	if device == "" {
		return "", ErrDenied
	}
	t := Token()
	ok := false
	_, e := m.inDevice(ctx, device, func(s *State) {
		d, found := s.devices(m.now())[m.hash(device)]
		if !found || (d.Session.ElementsHash == "") != (elementsHash == "") {
			return
		}
		k := m.hash(t)
		if ok = m.restore(s, device, k, tenant+":"+app); ok {
			v := s.Sessions[k]
			v.ElementsHash = elementsHash
			s.Sessions[k] = v
		}
	})
	if e != nil {
		return "", e
	}
	if !ok {
		return "", ErrDenied
	}
	return t, nil
}
