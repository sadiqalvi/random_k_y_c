// Package custody owns verified user sessions across partner tenants.
package custody

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"math/big"
	"net/mail"
	"strings"
	"time"
)

var ErrDenied = errors.New("verification unavailable or expired")

// Why Verify refused a code, for the person who holds the session (partner
// report H23, 2026-11-14: every refusal looked the same, so the app could not
// say "wrong code" or "ask for a new one"). Each is ErrDenied under errors.Is.
var (
	ErrWrongCode       = fmt.Errorf("%w: the code is not the one sent", ErrDenied)
	ErrCodeExpired     = fmt.Errorf("%w: no code is waiting; send a new one", ErrDenied)
	ErrAlreadyVerified = fmt.Errorf("%w: the email is already verified", ErrDenied)
)

// ErrEnded: the hosted session token is gone (expired). Only the partner's app
// can open a new one (Handoff), so the page says so instead of "a code will arrive".
var ErrEnded = errors.New("secure session ended")

// ErrMismatch: pyPSX holds this CNIC with another email or mobile, so no code is
// sent (owner, 2026-10-29: "check that the CNIC is not connected with that phone
// number and reject the email, saying the information did not match").
var ErrMismatch = errors.New("details do not match pyPSX's record for this CNIC")

// MismatchError is ErrMismatch with the record's contact masked, so the person
// can tell which email and number to use (owner, 2026-11-13: show the masked
// entry). KYC: the record is the contact on their CDC KYC application.
type MismatchError struct {
	Email, Mobile string // masked
	KYC           bool
}

func (e *MismatchError) Error() string { return ErrMismatch.Error() }
func (e *MismatchError) Unwrap() error { return ErrMismatch }

// MaskEmail shows the first letter and the domain: s•••@gmail.com.
func MaskEmail(email string) string {
	email = strings.TrimSpace(email)
	at := strings.LastIndexByte(email, '@')
	if at < 1 {
		return ""
	}
	return email[:1] + "•••" + email[at:]
}

// MaskMobile shows the first four and last three digits: 0306•••537.
func MaskMobile(mobile string) string {
	d := mobileDigits(mobile)
	if len(d) < 8 {
		return ""
	}
	return d[:4] + "•••" + d[len(d)-3:]
}

// A verified session stays open while it is used: each authorized request moves
// its end to idleLimit from now, up to absoluteLimit after the email check
// (2026-10-28: the fixed 15 minutes ended a session in the middle of the form).
const (
	idleLimit     = 30 * time.Minute
	absoluteLimit = 8 * time.Hour
)

// enrollmentLimit: how long an enrollment waits for CDC's proof.
const enrollmentLimit = 24 * time.Hour

// ErrNothingProven: CDC proved a password, but no verified email session of this
// application could be used, so the person was not marked proven.
var ErrNothingProven = errors.New("custody: nothing proven: no current verified email session for this application")

var ErrDelivery = errors.New("verification email could not be delivered")

var ErrLimited = errors.New("verification attempt limit reached; try later")

// SendLimitError preserves the original five-per-UTC-day and one-minute guards.
// Local test 2026-10-27 exhausted the daily quota; a fixed 60s reply caused futile retries.
type SendLimitError struct{ RetryAfterSeconds int }

func (e *SendLimitError) Error() string { return ErrLimited.Error() }
func (e *SendLimitError) Unwrap() error { return ErrLimited }

type Person struct {
	Email     string
	Mobile    string
	Version   int
	Stale     bool
	ProvenAt  time.Time
	RevokedAt time.Time
	// KYC: Email and Mobile are the ones on the person's CDC KYC application,
	// confirmed by CDC (its email code and an SMS code to a SIM registered to the
	// CNIC, or page 50 showing both verified), not the first pyPSX email step,
	// which a partner's app can fill (owner, 2026-11-13). Set by RecordKYCContact;
	// an email code or a CDC password alone never replaces it.
	KYC   bool      `json:",omitempty"`
	KYCAt time.Time `json:",omitempty"`
	// PendingEmail, PendingMobile: one channel CDC confirmed on page 50 (its email
	// or SMS code), kept until the other is confirmed too (RecordKYCChannel).
	PendingEmail  string `json:",omitempty"`
	PendingMobile string `json:",omitempty"`
}
type Session struct {
	ElementsHash                             string
	Stage, ReturnURL                         string
	Tenant, AppID, CNIC, Email, Mobile, Path string
	Expires                                  time.Time
	Verified, Consent, Used                  bool
	// PasswordOnly was removed on 2026-11-20 (owner, partner report H35): a stored
	// inbox shared by two people no longer limits a session (see Begin). Sessions
	// and remembered browsers saved with it read as ordinary sessions.
	VerifiedAt                          time.Time
	DeliveryAccepted, DeliveryUncertain bool
	Digest                              string
	Attempts                            int
	Version                             int
	// CNICMisses counts wrong CNICs typed on the hosted page's first screen
	// (ConfirmCNIC); at MaxCNICMisses the session is ended.
	CNICMisses int
}
type Limit struct {
	Day   string
	Count int
	Last  time.Time
}
type ActionLease struct {
	Token   string
	Expires time.Time
}
type State struct {
	Actions    map[string]ActionLease
	Enrollment map[string]Session
	People     map[string]Person
	Sessions   map[string]Session
	Limits     map[string]Limit
	Generated  map[string]bool
	// Devices: remembered browsers, by token hash (device.go, 2026-11-12).
	Devices map[string]Device
	// Vouched: per tenant:app, the verified session of a person who passed the email code
	// for that application; a partner's link opens it on any device (partner_trust.go,
	// owner 2026-12-10).
	Vouched map[string]Vouch `json:",omitempty"`
}
type Sender interface {
	Send(context.Context, string, string) error
}
type Manager struct {
	BeforeDelivery func(context.Context, string) // internal only; after durable send reservation
	Repo           store.ManagedRepository
	Key            []byte
	Mail           Sender
	Now            func() time.Time
	// Brand is the partner's published display name for its OTP emails ("" for none);
	// kyc-api sets it (Stage 3, Step 3a.5).
	Brand func(ctx context.Context, tenant string) string
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}
func (m *Manager) hash(s string) string {
	h := hmac.New(sha256.New, m.Key)
	h.Write([]byte(s))
	return hex.EncodeToString(h.Sum(nil))
}
func Token() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic("secure randomness unavailable")
	}
	return hex.EncodeToString(b)
}
func Password() (string, error) {
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789!@#$%"
	b := []byte("Aa12!xxxxxxxxxxx")
	for i := 5; i < len(b); i++ {
		n, e := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		if e != nil {
			return "", e
		}
		b[i] = chars[n.Int64()]
	}
	for i := len(b) - 1; i > 0; i-- {
		n, e := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if e != nil {
			return "", e
		}
		j := int(n.Int64())
		b[i], b[j] = b[j], b[i]
	}
	return string(b), nil
}

// inToken runs fn on the row of token's session. found is false when no row holds it, and
// then fn does not run: each caller's "no such session" answer stands.
func (m *Manager) inToken(ctx context.Context, token string, fn func(*State)) (found bool, err error) {
	shard, err := m.tokenShard(ctx, token)
	if err != nil || shard == "" {
		return false, err
	}
	return true, m.updateShard(ctx, shard, fn)
}

// inDevice is inToken for a remembered device.
func (m *Manager) inDevice(ctx context.Context, device string, fn func(*State)) (found bool, err error) {
	shard, err := m.deviceShard(ctx, device)
	if err != nil || shard == "" {
		return false, err
	}
	return true, m.updateShard(ctx, shard, fn)
}

// inApp is inToken for the row of an application's sessions.
func (m *Manager) inApp(ctx context.Context, tenant, app string, fn func(*State)) (found bool, err error) {
	shard, err := m.appLookup(ctx, tenant, app)
	if err != nil || shard == "" {
		return false, err
	}
	return true, m.updateShard(ctx, shard, fn)
}

func (m *Manager) Handoff(ctx context.Context, a store.Application) (string, error) {
	return m.HandoffReturn(ctx, a, "")
}

// HandoffReturn is Handoff with the partner's registered return address (checked by
// the caller), kept on the session so the hosted page can send the person back
// (owner D8, 2026-11-29). It is not the review stage's return.
func (m *Manager) HandoffReturn(ctx context.Context, a store.Application, returnURL string) (string, error) {
	t := Token()
	e := m.updateShard(ctx, m.personShard(a.CNIC, a.Tenant, a.ID), func(s *State) {
		s.Sessions[m.hash(t)] = Session{Tenant: a.Tenant, AppID: a.ID, CNIC: a.CNIC, Path: "handoff", Expires: m.now().Add(10 * time.Minute), ReturnURL: returnURL}
	})
	return t, e
}

// Exchange consumes the partner-visible token. The replacement cookie never
// appears in partner responses, URLs, local storage or referrers.
func (m *Manager) Exchange(ctx context.Context, token string) (string, error) {
	out := Token()
	ok := false
	_, e := m.inToken(ctx, token, func(s *State) {
		v, found := s.Sessions[m.hash(token)]
		if !found || (v.Path != "handoff" && !strings.HasPrefix(v.Path, "review_handoff:")) {
			return
		}
		delete(s.Sessions, m.hash(token))
		if strings.HasPrefix(v.Path, "review_handoff:") {
			v.Path = strings.TrimPrefix(v.Path, "review_handoff:")
		} else {
			v.Path = "entry"
		}
		s.Sessions[m.hash(out)] = v
		ok = true
	})
	if e != nil {
		return "", e
	}
	if !ok {
		return "", ErrDenied
	}
	return out, nil
}

// ErrCNIC: the CNIC typed on the hosted page is not the one the partner's app
// started the application with. No code is sent.
var ErrCNIC = errors.New("CNIC does not match the application")

// MaxCNICMisses wrong CNICs end the hosted session; the partner's app must open a
// new one (owner, 2026-11-07: "make sure only that cnic is accepted").
const MaxCNICMisses = 3

// ConfirmCNIC checks the CNIC the person types on the hosted page against the
// application's, which only the partner's app (its org key) can set
// (POST /v1/kyc/applications, then Handoff). Owner, 2026-11-07: "i dont want random
// people coming onto this website and entering their information". The handoff
// link already admits only someone the partner sent; this also stops a forwarded
// or leaked link being used by anyone who does not know the person's CNIC. After
// MaxCNICMisses wrong answers the session is deleted (ErrEnded).
func (m *Manager) ConfirmCNIC(ctx context.Context, token, cnic string) error {
	typed := onlyDigits(cnic)
	out := ErrEnded // no row holds the session: it ended
	_, e := m.inToken(ctx, token, func(s *State) {
		out = nil
		k := m.hash(token)
		v, ok := s.Sessions[k]
		if !ok {
			out = ErrEnded
			return
		}
		if len(typed) == 13 && subtle.ConstantTimeCompare([]byte(typed), []byte(onlyDigits(v.CNIC))) == 1 {
			return
		}
		v.CNICMisses++
		if v.CNICMisses >= MaxCNICMisses {
			delete(s.Sessions, k)
			out = ErrEnded
			return
		}
		s.Sessions[k] = v
		out = ErrCNIC
	})
	if e != nil {
		return e
	}
	return out
}

// BindCNIC gives a session opened for an application without a CNIC (option (a), owner
// 2026-12-05: the partner's app left it out, so the person types it once, on the hosted page)
// its CNIC and the application it now belongs to: the same id for a new application, or the
// application this partner already had for that person (the caller decides, store.UnboundStore).
// The session moves from the application's row to the person's, as if it had been opened with
// the CNIC: it is taken out of the old row first (which drops its link), then put in the new
// one (which links it), so the link never names the old row after. A session that already has
// a CNIC is left alone: nil for the same CNIC, ErrCNIC for another. ErrEnded when it is gone.
var errBound = errors.New("session already has this CNIC")

func (m *Manager) BindCNIC(ctx context.Context, token, tenant, app, cnic string) error {
	typed := onlyDigits(cnic)
	if len(typed) != 13 {
		return ErrCNIC
	}
	k := m.hash(token)
	var v Session
	out := ErrEnded // no row holds the session
	if _, e := m.inToken(ctx, token, func(s *State) {
		cur, ok := s.Sessions[k]
		switch {
		case !ok:
			out = ErrEnded
		case cur.CNIC != "" && subtle.ConstantTimeCompare([]byte(typed), []byte(onlyDigits(cur.CNIC))) == 1:
			out = errBound // already this CNIC's
		case cur.CNIC != "":
			out = ErrCNIC
		default:
			v, out = cur, nil
			delete(s.Sessions, k)
		}
	}); e != nil {
		return e
	}
	if out == errBound {
		return nil
	}
	if out != nil {
		return out
	}
	v.CNIC, v.Tenant, v.AppID = typed, tenant, app
	return m.updateShard(ctx, m.personShard(typed, tenant, app), func(s *State) { s.Sessions[k] = v })
}

// onlyDigits drops dashes and spaces (42101-1234567-1 and 4210112345671 are one CNIC).
func onlyDigits(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b = append(b, s[i])
		}
	}
	return string(b)
}

func (m *Manager) Get(ctx context.Context, token string) (Session, error) {
	var v Session
	ok := false
	_, e := m.inToken(ctx, token, func(s *State) { v, ok = s.Sessions[m.hash(token)] })
	if e != nil {
		return v, e
	}
	if !ok {
		return v, ErrDenied
	}
	return v, nil
}

// sameMobile compares Pakistani mobile numbers however they were typed
// (03001234567, +923001234567, 923001234567).
func sameMobile(a, b string) bool {
	return mobileDigits(a) == mobileDigits(b)
}

// mobileDigits is a Pakistani mobile number as 03001234567.
func mobileDigits(s string) string {
	out := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			out = append(out, s[i])
		}
	}
	d := string(out)
	if strings.HasPrefix(d, "92") && len(d) == 12 {
		d = "0" + d[2:]
	}
	return d
}

// ValidKYCContact checks an email and a Pakistani mobile number the applicant
// typed for their CDC KYC application, and returns them as stored: the email
// lower case, the mobile as 03001234567.
func ValidKYCContact(email, mobile string) (string, string, bool) {
	e, okE := kycEmail(email)
	m, okM := kycMobile(mobile)
	if !okE || !okM {
		return "", "", false
	}
	return e, m, true
}

// ValidKYCEmail and ValidKYCMobile check one channel the same way.
func ValidKYCEmail(email string) (string, bool)   { return kycEmail(email) }
func ValidKYCMobile(mobile string) (string, bool) { return kycMobile(mobile) }

func kycEmail(email string) (string, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	a, e := mail.ParseAddress(email)
	if e != nil || a.Address != email || len(email) > 254 {
		return "", false
	}
	return email, true
}

func kycMobile(mobile string) (string, bool) {
	m := mobileDigits(mobile)
	if len(m) != 11 || !strings.HasPrefix(m, "03") {
		return "", false
	}
	return m, true
}

// RecordKYCContact makes the email and mobile on the person's CDC KYC
// application their contact of record (owner, 2026-11-13): returning users
// must use them, and the KYC and broker emails (Contact) go to them. Called
// only after CDC confirmed both: Register on page 66 with both codes, or page
// 50 showing both verified with their values. It keeps Version, so open
// sessions stay signed in. changed reports a different contact than before.
func (m *Manager) RecordKYCContact(ctx context.Context, cnic, email, mobile string) (changed bool, err error) {
	email, mobile, ok := ValidKYCContact(email, mobile)
	if !ok || cnic == "" {
		return false, errors.New("custody: not a KYC email and mobile")
	}
	err = m.updateShard(ctx, m.personShard(cnic, "", ""), func(s *State) {
		if s.People == nil {
			s.People = map[string]Person{}
		}
		p := s.People[cnic]
		changed = !p.KYC || p.Email != email || !sameMobile(p.Mobile, mobile)
		p.Email, p.Mobile, p.KYC = email, mobile, true
		p.PendingEmail, p.PendingMobile = "", ""
		if changed {
			p.KYCAt = m.now()
		}
		s.People[cnic] = p
	})
	return changed, err
}

// RecordKYCChannel keeps one channel CDC confirmed on page 50 ("email" after
// CDC's email code, "mobile" after its SMS code). Once both are confirmed they
// become the contact of record; for a person whose record is already the KYC
// contact, a newly confirmed channel replaces that channel. changed is as in
// RecordKYCContact.
func (m *Manager) RecordKYCChannel(ctx context.Context, cnic, channel, value string) (changed bool, err error) {
	var email, mobile string
	switch channel {
	case "email":
		email, _ = kycEmail(value)
	case "mobile":
		mobile, _ = kycMobile(value)
	}
	if (email == "" && mobile == "") || cnic == "" {
		return false, errors.New("custody: not a KYC " + channel)
	}
	err = m.updateShard(ctx, m.personShard(cnic, "", ""), func(s *State) {
		if s.People == nil {
			s.People = map[string]Person{}
		}
		p := s.People[cnic]
		switch {
		case p.KYC && email != "":
			changed, p.Email = p.Email != email, email
		case p.KYC:
			changed, p.Mobile = !sameMobile(p.Mobile, mobile), mobile
		case email != "":
			p.PendingEmail = email
		default:
			p.PendingMobile = mobile
		}
		if !p.KYC && p.PendingEmail != "" && p.PendingMobile != "" {
			p.Email, p.Mobile, p.KYC = p.PendingEmail, p.PendingMobile, true
			p.PendingEmail, p.PendingMobile = "", ""
			changed = true
		}
		if changed {
			p.KYCAt = m.now()
		}
		s.People[cnic] = p
	})
	return changed, err
}

// Begin sends the pyPSX email code. Two paths (owner, 2026-10-28): new to CDC,
// or already has a CDC account ("returning" is the older name for the second).
// Four separate paths (owner, 2026-10-29):
//   - new to CDC: the code goes to the email typed (path "new");
//   - a CNIC pyPSX holds, email and mobile match: the code goes to that email
//     and the saved sign-in is used after it (path "returning");
//   - a CNIC pyPSX holds, email or mobile differ: refused with ErrMismatch, no
//     code sent (this says the CNIC is known to pyPSX: the owner's decision,
//     replacing the generic answer of 2026-10-23);
//   - a CNIC pyPSX does not hold: the code goes to the email typed, then the CDC
//     password or recovery (path "existing").
//
// The CNIC, email and mobile all matching is enough, also when the same inbox is
// stored for another CNIC (owner, 2026-11-20, partner report H35). Until then
// such a session was "password only" (owner, 2026-10-23): the email code proves
// only the inbox, which two people sharing it can both read, so only the CDC
// password told them apart. The owner accepted that risk: people sharing an
// inbox (a family) may see each other's account details. A code is still never
// sent to a replacement address (owner, 2026-10-23).
func (m *Manager) Begin(ctx context.Context, token, path, email, mobile string) error {
	if path != "new" && path != "existing" && path != "returning" {
		return ErrDenied
	}
	email = strings.ToLower(strings.TrimSpace(email))
	a, e := mail.ParseAddress(email)
	if e != nil || a.Address != email {
		return ErrDenied
	}
	v, e := m.Get(ctx, token)
	if errors.Is(e, ErrDenied) {
		return ErrEnded
	}
	if e != nil || v.Path == "handoff" {
		return ErrDenied
	}
	if e = m.BackgroundContactChange(ctx, v.Tenant, v.AppID, path, email, mobile); e != nil {
		return e
	}
	n, e := rand.Int(rand.Reader, big.NewInt(1000000))
	if e != nil {
		return e
	}
	code := fmt.Sprintf("%06d", n.Int64())
	target := ""
	out := ErrDenied
	_, e = m.inToken(ctx, token, func(s *State) {
		k := m.hash(token)
		v, ok := s.Sessions[k]
		if !ok || v.Path == "handoff" {
			return
		}
		person := s.People[v.CNIC]
		// Owner 2026-10-23: never send a returning customer's code to a supplied replacement.
		if person.Email != "" {
			if email != person.Email || (person.Mobile != "" && !sameMobile(mobile, person.Mobile)) {
				// Nothing sent, nothing counted; the record's contact, masked
				// (owner, 2026-11-13).
				out = &MismatchError{Email: MaskEmail(person.Email), Mobile: MaskMobile(person.Mobile), KYC: person.KYC}
				return
			}
			target = person.Email
			path = "returning"
		} else {
			target = email
			if path == "returning" {
				path = "existing"
			}
		}
		l := s.Limits[v.CNIC]
		day := m.now().Format("2006-01-02")
		if l.Day != day {
			l = Limit{Day: day}
		}
		if l.Count >= 5 || m.now().Sub(l.Last) < time.Minute {
			retryAt := l.Last.Add(time.Minute)
			if l.Count >= 5 {
				retryAt = m.now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
			}
			out = &SendLimitError{RetryAfterSeconds: int((retryAt.Sub(m.now()) + time.Second - 1) / time.Second)}
			return
		}
		l.Count++
		l.Last = m.now()
		s.Limits[v.CNIC] = l
		v.Email = target
		v.Mobile = mobile
		v.Path = path
		v.DeliveryAccepted, v.DeliveryUncertain = false, false
		v.Digest = m.hash(k + ":" + code)
		v.Attempts = 0
		v.Verified = false
		v.Consent = false
		v.Expires = m.now().Add(10 * time.Minute)
		v.Version = person.Version
		s.Sessions[k] = v
		out = nil
	})
	if e != nil {
		return e
	}
	if out != nil {
		return out
	}
	if m.Mail == nil {
		return ErrDenied
	}
	if m.BeforeDelivery != nil {
		m.BeforeDelivery(ctx, token)
	}
	var sendErr error
	partner := ""
	if m.Brand != nil {
		partner = m.Brand(ctx, v.Tenant)
	}
	if bs, ok := m.Mail.(BrandedSender); ok && partner != "" {
		sendErr = bs.SendBranded(ctx, target, code, partner)
	} else {
		sendErr = m.Mail.Send(ctx, target, code)
	}
	// The original reservation protects against send bursts. Preserve its quota
	// even on failure, but never leave an unsent code looking like a sent one.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, recordErr := m.inToken(recordCtx, token, func(s *State) {
		k := m.hash(token)
		v, ok := s.Sessions[k]
		if !ok || v.Digest != m.hash(k+":"+code) {
			return
		}
		v.DeliveryAccepted = sendErr == nil
		v.DeliveryUncertain = errors.Is(sendErr, ErrDeliveryUncertain)
		if sendErr != nil && !v.DeliveryUncertain {
			v.Digest = ""
		}
		s.Sessions[k] = v
	})
	if sendErr != nil {
		return ErrDelivery
	}
	return recordErr
}
func (m *Manager) Verify(ctx context.Context, token, code string, consent bool) error {
	out := ErrCodeExpired // no row holds the session: no code is waiting
	_, e := m.inToken(ctx, token, func(s *State) {
		out = ErrDenied
		k := m.hash(token)
		v, ok := s.Sessions[k]
		switch {
		case ok && v.Verified && v.Digest == "":
			out = ErrAlreadyVerified
			return
		case !ok || (!v.DeliveryAccepted && !v.DeliveryUncertain) || v.Digest == "" || v.Attempts >= 5:
			out = ErrCodeExpired // five wrong tries also end the code
			return
		case !consent:
			return
		}
		v.Attempts++
		out = ErrWrongCode
		// DevAcceptAnyCode: a laptop's local stack only (devcode.go); a code was still sent.
		if hmac.Equal([]byte(v.Digest), []byte(m.hash(k+":"+code))) || (DevAcceptAnyCode() && sixDigits(code)) {
			v.Verified = true
			v.Consent = true
			v.Digest = ""
			v.VerifiedAt = m.now()
			v.Expires = m.now().Add(idleLimit)
			enroll := v
			enroll.Expires = m.now().Add(enrollmentLimit)
			s.Enrollment[v.Tenant+":"+v.AppID] = enroll
			m.recordVouch(s, v) // a partner's link opens it on any device (partner_trust.go)
			out = nil
		}
		s.Sessions[k] = v
	})
	if e != nil {
		return e
	}
	return out
}

// Contact is the applicant's verified email and mobile: the person's proven
// contact, else this application's enrollment (24 h). For the broker's
// account-opening request after submission (owner, 2026-10-25). Read only.
func (m *Manager) Contact(ctx context.Context, tenant, app, cnic string) (email, mobile string) {
	_ = m.updateShard(ctx, m.personShard(cnic, tenant, app), func(s *State) {
		if p, ok := s.People[cnic]; ok && p.Email != "" {
			email, mobile = p.Email, p.Mobile
			return
		}
		if v, ok := s.Enrollment[tenant+":"+app]; ok && v.Verified {
			email, mobile = v.Email, v.Mobile
		}
	})
	return email, mobile
}

// Enrolled is the application's enrollment after a verified email (path chosen,
// verified, consent; kept 24 h), for the admin's progress view. Read only.
func (m *Manager) Enrolled(ctx context.Context, tenant, app string) (Session, bool) {
	var v Session
	ok := false
	if _, e := m.inApp(ctx, tenant, app, func(s *State) { v, ok = s.Enrollment[tenant+":"+app] }); e != nil {
		return Session{}, false
	}
	return v, ok
}
func (m *Manager) Authorize(ctx context.Context, token string) (Session, error) {
	v, e := m.Get(ctx, token)
	if e != nil || !v.Verified || !v.Consent {
		return v, ErrDenied
	}
	var p Person
	e = m.updateShard(ctx, m.personShard(v.CNIC, v.Tenant, v.AppID), func(s *State) { p = s.People[v.CNIC] })
	if e != nil {
		return v, e
	}
	if v.Version != p.Version {
		return v, ErrDenied
	}
	// Still in use: keep it open (idleLimit), never past absoluteLimit.
	if m.now().Sub(v.VerifiedAt) < absoluteLimit {
		_, _ = m.inToken(ctx, token, func(s *State) {
			k := m.hash(token)
			if cur, ok := s.Sessions[k]; ok && cur.Verified {
				if cur.VerifiedAt.IsZero() {
					cur.VerifiedAt = m.now()
				}
				cur.Expires = m.now().Add(idleLimit)
				s.Sessions[k] = cur
				v = cur
			}
		})
	}
	return v, nil
}

// Prove is invoked only after real CDC authentication/registration proof. An email
// OTP alone must never replace an established person's contact or credential.
//
// It needs this application's enrollment (a verified email session, kept current by
// Verify and RefreshEnrollment). With none it changes nothing and says so
// (ErrNothingProven), unless the person is proven already, which is what a later CDC
// step of the same person finds. Until 2026-12-03 it answered nil either way: a CDC
// account made more than 24 hours after the email code was never proven, and the
// person was asked for a password they never made (#518, 7e80b24e).
func (m *Manager) Prove(ctx context.Context, app store.Application) error {
	out := ErrNothingProven
	if e := m.updateShard(ctx, m.personShard(app.CNIC, app.Tenant, app.ID), func(s *State) {
		p := s.People[app.CNIC]
		if m.promote(s, app) || (!p.ProvenAt.IsZero() && !p.Stale) {
			out = nil
		}
	}); e != nil {
		return e
	}
	return out
}

// promote makes the person proven from app's enrollment and uses the enrollment up.
// false: there is none that may.
func (m *Manager) promote(s *State, app store.Application) bool {
	done := false
	for key, v := range s.Enrollment {
		if v.Tenant != app.Tenant || v.AppID != app.ID || !v.Verified || !v.Consent {
			continue
		}
		p := s.People[app.CNIC]
		if v.Version != p.Version {
			continue
		}
		// An email code alone never replaces a stored email. With a KYC
		// contact (below) nothing is replaced, so the proof stands even when
		// the first email step used another address.
		if !p.KYC && p.Email != "" && p.Email != v.Email {
			continue
		}
		// The contact on the person's CDC KYC application stays: neither an
		// email code nor the CDC password replaces it (owner, 2026-11-13).
		if !p.KYC {
			p.Email = v.Email
			if v.Mobile != "" {
				p.Mobile = v.Mobile
			}
		}
		p.Stale = false
		p.ProvenAt = m.now()
		s.People[app.CNIC] = p
		delete(s.Enrollment, key)
		done = true
	}
	return done
}

// RefreshEnrollment keeps the enrollment of a signed-in person current, so CDC's proof
// (Prove, in kyc-worker, with no session of its own) finds it. Owner, 2026-12-02 (H4,
// #518): a verified 30-day device session counts as proof once CDC accepts both codes.
// The enrollment lasted 24 hours from the email code, the device 30 days.
//
// v is the session Authorize just answered (kyc-api only). The same session must still
// be open, verified, consented and at the person's version, all under the one lock: a
// session ended meanwhile (Stale, a sign-out) refreshes nothing. The time of the email
// code is never moved (AppSignIn.ProvedAt, H28): a device session proves no code.
func (m *Manager) RefreshEnrollment(ctx context.Context, v Session) error {
	out := ErrDenied
	if e := m.updateShard(ctx, m.personShard(v.CNIC, v.Tenant, v.AppID), func(s *State) {
		for _, cur := range s.Sessions {
			if cur.Tenant != v.Tenant || cur.AppID != v.AppID || cur.CNIC != v.CNIC || !cur.Verified || !cur.Consent ||
				cur.Version != v.Version || cur.Version != s.People[v.CNIC].Version || !cur.VerifiedAt.Equal(v.VerifiedAt) {
				continue
			}
			m.enroll(s, cur)
			out = nil
			return
		}
	}); e != nil {
		return e
	}
	return out
}

// enroll writes v as its application's enrollment for 24 hours, keeping the time of the
// email code the enrollment had.
func (m *Manager) enroll(s *State, v Session) {
	key := v.Tenant + ":" + v.AppID
	v.VerifiedAt = s.Enrollment[key].VerifiedAt
	v.Digest, v.Attempts, v.CNICMisses = "", 0, 0
	v.Expires = m.now().Add(enrollmentLimit)
	s.Enrollment[key] = v
}

func (m *Manager) Person(ctx context.Context, cnic string) (Person, error) {
	var p Person
	e := m.updateShard(ctx, m.personShard(cnic, "", ""), func(s *State) { p = s.People[cnic] })
	return p, e
}
func (m *Manager) Stale(ctx context.Context, cnic string) error {
	return m.updateShard(ctx, m.personShard(cnic, "", ""), func(s *State) {
		p := s.People[cnic]
		p.Stale = true
		p.Version++
		p.RevokedAt = m.now()
		for k, v := range s.Enrollment {
			if v.CNIC == cnic {
				delete(s.Enrollment, k)
			}
		}
		s.People[cnic] = p
		for k, v := range s.Sessions {
			if v.CNIC == cnic {
				v.Verified = false
				s.Sessions[k] = v
			}
		}
	})
}

// ReserveGeneration fences concurrent password requests across hosted sessions
// and replicas. A crash before vault write fails closed; support must recover it.
func (m *Manager) ReserveGeneration(ctx context.Context, tenant, app string) (bool, error) {
	yes := false
	e := m.updateShard(ctx, m.appShard(tenant, app), func(s *State) {
		if s.Generated == nil {
			s.Generated = map[string]bool{}
		}
		k := tenant + ":" + app
		if !s.Generated[k] {
			s.Generated[k] = true
			yes = true
		}
	})
	return yes, e
}

func (m *Manager) Existing(ctx context.Context, tenant, app string) error {
	_, err := m.inApp(ctx, tenant, app, func(s *State) {
		for k, v := range s.Sessions {
			if v.Tenant == tenant && v.AppID == app {
				v.Path = "existing"
				s.Sessions[k] = v
			}
		}
		// The enrollment and a remembered browser keep a copy of the session: left
		// on "new", a resume brought registration back for a CNIC CDC already
		// has (partner report H31, 2026-11-18).
		if v, ok := s.Enrollment[tenant+":"+app]; ok {
			v.Path = "existing"
			s.Enrollment[tenant+":"+app] = v
		}
		ds := s.devices(m.now())
		for k, d := range ds {
			if d.Session.Tenant == tenant && d.Session.AppID == app {
				d.Session.Path = "existing"
				ds[k] = d
			}
		}
	})
	return err
}

// AppSignIn is where one application's pyPSX sign-in stands, without any value:
// the path chosen at the email step, whether a signed-in session is open now or a
// remembered browser can open one without the code, and when the email was last
// proved with a code. For the partner's journey (partner report H26, H28, H32,
// 2026-11-18: the journey could not tell an existing-account path from a new one,
// nor a person who still needs the email code from one who does not).
type AppSignIn struct {
	Path     string
	Verified bool      // a signed-in session is open, or a remembered browser resumes one
	ProvedAt time.Time // the last email code for this application (24 h)
}

// SignIn reads AppSignIn for one application. Read only.
func (m *Manager) SignIn(ctx context.Context, tenant, app string) AppSignIn {
	var out AppSignIn
	var newest time.Time
	_, _ = m.inApp(ctx, tenant, app, func(s *State) {
		chosen := func(v Session) bool {
			return v.Tenant == tenant && v.AppID == app && (v.Path == "new" || v.Path == "existing" || v.Path == "returning")
		}
		for _, v := range s.Sessions {
			if !chosen(v) {
				continue
			}
			live := v.Verified && v.Consent && v.Version == s.People[v.CNIC].Version
			if (live && (!out.Verified || v.VerifiedAt.After(newest))) || (!live && !out.Verified && out.Path == "") {
				out.Path = v.Path
				if live {
					out.Verified, newest = true, v.VerifiedAt
				}
			}
		}
		for _, d := range s.devices(m.now()) {
			if !out.Verified && chosen(d.Session) && d.Session.Version == s.People[d.Session.CNIC].Version {
				out.Path, out.Verified = d.Session.Path, true
			}
		}
		if v, ok := s.Enrollment[tenant+":"+app]; ok && v.Verified {
			out.ProvedAt = v.VerifiedAt
			if out.Path == "" {
				out.Path = v.Path
			}
		}
	})
	return out
}

// Bound fresh password/recovery submissions even after email verification. A
// verified contact is not permission to guess CDC passwords at worker speed.
func (m *Manager) AttemptPassword(ctx context.Context, cnic string) error {
	out := ErrLimited
	e := m.updateShard(ctx, m.personShard(cnic, "", ""), func(s *State) {
		key := "password:" + cnic
		l := s.Limits[key]
		if m.now().Sub(l.Last) >= 15*time.Minute {
			l.Count = 0
		}
		if l.Count >= 5 {
			return
		}
		l.Count++
		l.Last = m.now()
		s.Limits[key] = l
		out = nil
	})
	if e != nil {
		return e
	}
	return out
}

// Serialize the short API vault-write/enqueue interval across replicas. The job
// claim fence handles execution; this lease prevents a second request replacing
// the parked credential between the first request's active-job check and enqueue.
func (m *Manager) AcquireAction(ctx context.Context, tenant, app string) (string, error) {
	token := Token()
	ok := false
	e := m.updateShard(ctx, m.appShard(tenant, app), func(s *State) {
		if s.Actions == nil {
			s.Actions = map[string]ActionLease{}
		}
		key := tenant + ":" + app
		l := s.Actions[key]
		if m.now().Before(l.Expires) {
			return
		}
		s.Actions[key] = ActionLease{Token: token, Expires: m.now().Add(30 * time.Second)}
		ok = true
	})
	if e != nil {
		return "", e
	}
	if !ok {
		return "", ErrLimited
	}
	return token, nil
}
func (m *Manager) ReleaseAction(ctx context.Context, tenant, app, token string) error {
	return m.updateShard(ctx, m.appShard(tenant, app), func(s *State) {
		key := tenant + ":" + app
		if s.Actions[key].Token == token {
			delete(s.Actions, key)
		}
	})
}

// A freshly proved replacement also revokes old grants when the old password
// was never rejected first (for example, a user reconnects after changing it).
// Preserve only this application's current verified enrollment for promotion.
func (m *Manager) ReplaceProven(ctx context.Context, cnic, tenant, app string) error {
	return m.updateShard(ctx, m.personShard(cnic, tenant, app), func(s *State) {
		p := s.People[cnic]
		if p.Email == "" {
			return
		}
		was := p.Version
		p.Version++
		p.Stale = true
		p.RevokedAt = m.now()
		s.People[cnic] = p
		// This application's remembered browsers are a copy of its session
		// (Existing, H31), so they move with it. Left on the old version, the new
		// password signed the person out in every browser that remembered them,
		// and the next resume deleted the device (partner report H34, 2026-11-19).
		// Only devices valid until now: an older one stays ended.
		ds := s.devices(m.now())
		for k, d := range ds {
			if d.Session.CNIC == cnic && d.Session.Tenant == tenant && d.Session.AppID == app && d.Session.Version == was {
				d.Session.Version = p.Version
				ds[k] = d
			}
		}
		for k, v := range s.Sessions {
			if v.CNIC != cnic {
				continue
			}
			if v.Tenant == tenant && v.AppID == app && v.Verified {
				v.Version = p.Version
			} else {
				v.Verified = false
			}
			s.Sessions[k] = v
		}
		for k, v := range s.Enrollment {
			if v.CNIC != cnic {
				continue
			}
			if v.Tenant == tenant && v.AppID == app {
				v.Version = p.Version
				s.Enrollment[k] = v
			} else {
				delete(s.Enrollment, k)
			}
		}
		// This application's vouch moves with its devices; every other one ends.
		if w, ok := s.Vouched[tenant+":"+app]; ok && w.Session.CNIC == cnic && w.Session.Version == was {
			w.Session.Version = p.Version
			s.Vouched[tenant+":"+app] = w
		}
	})
}

// Prepare records public contact/path metadata without sending a code. Changes
// invalidate verification; it never changes an already verified person identity.
func (m *Manager) Prepare(ctx context.Context, token, tenant, app, path, email, mobile string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	v, err := m.Get(ctx, token)
	if err != nil || v.Tenant != tenant || v.AppID != app || v.Path == "handoff" || v.Verified {
		return ErrDenied
	}
	if e := m.BackgroundContactChange(ctx, tenant, app, path, email, mobile); e != nil {
		return e
	}
	out := ErrDenied
	_, e := m.inToken(ctx, token, func(s *State) {
		k := m.hash(token)
		v, ok := s.Sessions[k]
		if !ok || v.Tenant != tenant || v.AppID != app || v.Path == "handoff" || v.Verified {
			return
		}
		changed := (path != "" && path != v.Path) || (email != "" && strings.ToLower(strings.TrimSpace(email)) != v.Email) || (mobile != "" && mobile != v.Mobile)
		if changed {
			v.Digest = ""
			v.DeliveryAccepted, v.DeliveryUncertain = false, false
			v.Attempts = 0
		} // A code must not verify a different contact/path.
		if path != "" {
			if path != "new" && path != "existing" && path != "returning" {
				return
			}
			v.Path = path
		}
		if email != "" {
			v.Email = strings.ToLower(strings.TrimSpace(email))
		}
		if mobile != "" {
			v.Mobile = mobile
		}
		s.Sessions[k] = v
		out = nil
	})
	if e != nil {
		return e
	}
	return out
}

// ReviewHandoff issues a one-use transfer retaining only this verified scope.
// Exchange consumes it and puts its replacement in the hosted HttpOnly cookie.
func (m *Manager) ReviewHandoff(ctx context.Context, token, tenant, app, returnURL string) (string, error) {
	v, e := m.Authorize(ctx, token)
	if e != nil || v.Tenant != tenant || v.AppID != app {
		return "", ErrDenied
	}
	out := Token()
	e = m.updateShard(ctx, m.personShard(v.CNIC, v.Tenant, v.AppID), func(s *State) {
		v.Expires = minTime(v.Expires, m.now().Add(10*time.Minute))
		v.Stage = "review"
		v.ReturnURL = returnURL
		v.Path = "review_handoff:" + v.Path
		s.Sessions[m.hash(out)] = v
	})
	return out, e
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func (m *Manager) StartReview(ctx context.Context, a store.Application, returnURL string) (string, error) {
	token, e := m.Handoff(ctx, a)
	if e != nil {
		return "", e
	}
	e = m.updateShard(ctx, m.personShard(a.CNIC, a.Tenant, a.ID), func(s *State) {
		k := m.hash(token)
		v := s.Sessions[k]
		v.Stage = "review"
		v.ReturnURL = returnURL
		s.Sessions[k] = v
	})
	return token, e
}

// BindElements is set only when pyPSX creates a browser-owned session. A native
// partner-visible bearer cannot be promoted to the plaintext frame transport.
func (m *Manager) BindElements(ctx context.Context, token, hash string) error {
	out := ErrDenied
	_, e := m.inToken(ctx, token, func(s *State) {
		k := m.hash(token)
		v, ok := s.Sessions[k]
		if !ok || v.Verified || v.ElementsHash != "" || hash == "" {
			return
		}
		v.ElementsHash = hash
		s.Sessions[k] = v
		out = nil
	})
	if e != nil {
		return e
	}
	return out
}

func (m *Manager) RebindElements(ctx context.Context, token, oldHash, newHash string) error {
	if _, e := m.Authorize(ctx, token); e != nil {
		return e
	}
	out := ErrDenied
	_, e := m.inToken(ctx, token, func(s *State) {
		k := m.hash(token)
		v, ok := s.Sessions[k]
		if !ok || oldHash == "" || newHash == "" || v.ElementsHash != oldHash {
			return
		}
		v.ElementsHash = newHash
		s.Sessions[k] = v
		out = nil
	})
	if e != nil {
		return e
	}
	return out
}

// FreshFlow retires this application's previous bearer when a verified or
// expired session explicitly starts verification again. Unverified resends use
// the existing challenge so rate limiting does not invalidate a valid code.
func (m *Manager) FreshFlow(ctx context.Context, a store.Application, previous, elementHash string) (string, error) {
	token := Token()
	out := ErrDenied
	shard := m.personShard(a.CNIC, a.Tenant, a.ID)
	// The previous session of another application is in another row: refused, as when it
	// was in this one.
	if prev, err := m.tokenShard(ctx, previous); err != nil {
		return "", err
	} else if prev != "" && prev != shard {
		if _, err := m.inToken(ctx, previous, func(s *State) {
			if old, ok := s.Sessions[m.hash(previous)]; ok && (old.Tenant != a.Tenant || old.AppID != a.ID) {
				shard = ""
			}
		}); err != nil {
			return "", err
		}
		if shard == "" {
			return "", ErrDenied
		}
	}
	e := m.updateShard(ctx, shard, func(s *State) {
		if old, ok := s.Sessions[m.hash(previous)]; ok {
			if old.Tenant != a.Tenant || old.AppID != a.ID {
				return
			}
			delete(s.Sessions, m.hash(previous))
		}
		s.Sessions[m.hash(token)] = Session{Tenant: a.Tenant, AppID: a.ID, CNIC: a.CNIC, Path: "entry", ElementsHash: elementHash, Expires: m.now().Add(10 * time.Minute)}
		out = nil
	})
	if e != nil {
		return "", e
	}
	return token, out
}
