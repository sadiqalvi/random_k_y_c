package steps

import (
	"context"
	"errors"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
)

// Page50Contact is what page 50 shows about the email and mobile: whether CDC
// verified each and whether it drew its value. Never the values themselves.
type Page50Contact struct {
	EmailVerified, EmailShown, MobileVerified, MobileShown bool
}

// CheckPage50Contact signs in to one owner test account (by label) in a tab
// that refuses every send and reads page 50's sub-steps, like the nightly walk
// does (owner, 2026-11-13: "use test id 9899 to check the page read"). It
// answers whether an existing CDC account's registered email and mobile can be
// taken from page 50 for the contact of record (kyc_contact.go): no reading
// before 2026-11-13 kept the values.
func CheckPage50Contact(ctx context.Context, rc RuntimeConfig, label string) (Page50Contact, error) {
	var out Page50Contact
	if rc.Pool == nil {
		return out, errors.New("needs a browser pool")
	}
	ids, err := walkIdentities(ctx, rc, "")
	if err != nil {
		return out, err
	}
	var id *walkIdentity
	for i := range ids {
		if ids[i].Label == label {
			id = &ids[i]
		}
	}
	if id == nil || id.Password == "" {
		return out, errors.New("no signed-up test account with that label")
	}
	if err := rc.Pace.wait(ctx); err != nil {
		return out, err
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-page50-check", 10*time.Minute)
	if err != nil {
		return out, errors.New("browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 10*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	login, err := cgp.Login(browser, rc.Endpoints, cgp.Digits(id.CNIC), id.Password)
	if err != nil || !login.OK {
		if err == nil {
			lvlog("page 50 check: sign-in refused (%s): %s", label, login.Refusal)
		}
		return out, errWalkLogin
	}
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	if err := s.enableReadOnly(browser); err != nil {
		return out, errors.New("read-only protection unavailable")
	}
	instance := readProfileInstance(browser)
	vs := (cgp.IdentityFlow{S: s}).ReadStateAcrossSubSteps(ctx, cgp.IdentityContext{CNIC: cgp.Digits(id.CNIC), Instance: instance})
	out.EmailVerified, out.EmailShown = isVerified(vs.Email), vs.EmailValue != ""
	out.MobileVerified, out.MobileShown = isVerified(vs.Mobile), vs.MobileValue != ""
	return out, nil
}
