package steps

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The sign-up walk (owner, 2026-11-06: "cnic, email, and phone number, then ...
// a password, and then the otp ... until and unless you enter all the required
// otp's you cannot submit your id and it is not saved by cdc"). The nightly walk
// reads page 63 only, so pages 65 and 66 were never compared with the map. This
// goes through them on a fresh test account:
//
//	page 63 (CNIC, email, mobile): Next
//	page 65 (password): Next, which makes CDC send both codes (CDC_PROTECTED P2)
//	page 66 (email code, SMS code, agreement): read, then stop
//
// It never enters a code and never presses Register or Resend OTP. Those two calls
// must not appear in this file (TestSignupWalkNeverRegisters).
//
// Read live 2026-11-06 on the owner's fresh CNIC: after 63 and 65 were pressed and
// both codes sent, pressing 63 again with the same CNIC was accepted and moved on
// to 65. So, as the owner said, CDC does not keep the ID until the codes are
// entered, and the CNIC stays usable for this walk.
//
// Each full run sends both codes to the account's own email and SIM, so it runs
// every KYC_CDC_SIGNUP_WALK_DAYS days (default 7, 0 is off). On the other nights
// only readSignupPages runs: pages 65 and 66 opened from their addresses in a tab
// that refuses every send, which presses nothing and sends no code (read live
// 2026-11-06: page 66 opened with its two code boxes, its tick and its buttons,
// and nothing was refused).

// SignupWalkResult is one run, for the admin dashboard: page ids and fixed words.
type SignupWalkResult struct {
	Reached       []string `json:"reached"`
	CodesSent     bool     `json:"codes_sent"`
	InProcess     bool     `json:"in_process,omitempty"`
	AlreadyExists bool     `json:"already_exists,omitempty"`
	// CodeBoxes: page 66 still has its two code boxes and the Register button.
	CodeBoxes bool `json:"code_boxes,omitempty"`
}

// signupWalkEvery is how often a fresh test account is walked.
func signupWalkEvery() time.Duration {
	days := 7
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("KYC_CDC_SIGNUP_WALK_DAYS"))); err == nil && v >= 0 {
		days = v
	}
	return time.Duration(days) * 24 * time.Hour
}

// signupWalkPassword makes one password that meets CDC's policy
// (CDC_PROTECTED F4: 8-16 characters, upper, lower, at least 2 digits, a symbol).
func signupWalkPassword() (string, error) {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	p := "Aa1!" + hex.EncodeToString(b) + "7"
	if err := cgp.ValidatePassword(p); err != nil {
		return "", err
	}
	return p, nil
}

// signupObserver records what the walk reads. Unlike the signed-in walk it lets
// the two presses through: BeforeWrite is the only difference.
type signupObserver struct {
	sink walkRecorder
}

// walkRecorder keeps a reading (store.CDCWalkStore).
type walkRecorder interface {
	RecordCDCWalkObservation(context.Context, cdcmap.Observation) error
}

func (o signupObserver) Observe(ctx context.Context, e cdcmap.Observation) error {
	if o.sink == nil {
		return nil
	}
	return o.sink.RecordCDCWalkObservation(ctx, e)
}
func (o signupObserver) BeforeWrite(context.Context, string) error { return nil }

// walkSignup goes through sign-up on a fresh account up to the codes page.
func walkSignup(ctx context.Context, rc RuntimeConfig, sink walkRecorder, snapshot *cdcmap.Snapshot, cnic, email, mobile, password string) (SignupWalkResult, error) {
	res := SignupWalkResult{Reached: []string{}}
	if len(cgp.Digits(cnic)) != 13 || email == "" || mobile == "" {
		return res, errors.New("a fresh test account needs its CNIC, email and mobile")
	}
	// A CNIC with no CDC account has no password yet (owner, 2026-10-30). Page 65
	// needs one that meets CDC's policy; it is never kept, because the walk never
	// finishes a registration that could use it.
	if password == "" {
		var err error
		if password, err = signupWalkPassword(); err != nil {
			return res, errors.New("password unavailable")
		}
	}
	if rc.Pool == nil {
		return res, errors.New("CDC walk needs a browser pool")
	}
	if err := rc.Pace.wait(ctx); err != nil {
		return res, err
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-signup-walk", 10*time.Minute)
	if err != nil {
		return res, errors.New("CDC walk browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 10*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()

	work := cdcmap.WithObserver(cdcmap.WithSnapshot(ctx, snapshot), signupObserver{sink: sink})
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	flow := cgp.SignupFlow{S: s}
	sc := cgp.SignupContext{CNIC: cgp.Digits(cnic), Email: email, Mobile: mobile, IntermediaryCode: rc.Endpoints.Intermediary}

	next, err := flow.SubmitIdentity(work, sc)
	switch {
	case userExists(err):
		res.AlreadyExists = true
		return res, nil
	case registrationPending(err):
		// CDC still holds an earlier run's registration: no codes are sent again.
		res.InProcess = true
		res.Reached = append(res.Reached, "63")
		sc.Reopened = true
	case err != nil:
		return res, errors.New("page 63 refused: " + draftRefusal(err))
	default:
		res.Reached = append(res.Reached, "63", "65")
		if next, err = flow.SubmitPassword(work, next, password); err != nil {
			return res, errors.New("page 65 refused: " + draftRefusal(err))
		}
		res.CodesSent = true
		sc = next
	}

	// From here on the tab refuses every send, so nothing on page 66 can go out.
	if err := s.enableReadOnly(browser); err != nil {
		return res, errors.New("read-only protection unavailable")
	}
	if _, err := s.Get(work, sc.RegistrationURL()); err != nil {
		return res, errors.New("page 66 unavailable")
	}
	if err := s.captureCDCPage(work, browser, cgp.SubmitSpec{PageID: "66", URL: sc.RegistrationURL()}, false); err != nil {
		return res, err
	}
	res.Reached = append(res.Reached, "66")
	var boxes bool
	if err := chromedp.Run(browser, chromex.Evaluate(`!!document.getElementById('P66_OTP')&&!!document.getElementById('P66_OTP_SMS')`, &boxes)); err == nil {
		res.CodeBoxes = boxes
	}
	return res, nil
}

// codesSentWithin reports a full run within the last d, from the account's last
// result. Nights that only read do not write one.
func codesSentWithin(a store.CDCTestAccount, d time.Duration) bool {
	return a.LastWalkAt != nil && time.Since(*a.LastWalkAt) < d
}

// readSignupPages reads pages 65 and 66 from their addresses, read-only, with no
// press and no code sent.
func readSignupPages(ctx context.Context, rc RuntimeConfig, sink walkRecorder, snapshot *cdcmap.Snapshot, cnic, email, mobile string) ([]string, error) {
	reached := []string{}
	if rc.Pool == nil {
		return reached, errors.New("CDC walk needs a browser pool")
	}
	if err := rc.Pace.wait(ctx); err != nil {
		return reached, err
	}
	tab, err := rc.Pool.Acquire(ctx, "cdc-signup-read", 5*time.Minute)
	if err != nil {
		return reached, errors.New("CDC walk browser unavailable")
	}
	defer tab.Release()
	browser, cancel := context.WithTimeout(tab.Ctx, 5*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	work := cdcmap.WithObserver(cdcmap.WithSnapshot(ctx, snapshot), signupObserver{sink: sink})
	s := newLiveSession(browser, rc.Endpoints.BaseURL, rc.Pace)
	if err := s.enableReadOnly(browser); err != nil {
		return reached, errors.New("read-only protection unavailable")
	}
	sc := cgp.SignupContext{CNIC: cgp.Digits(cnic), Email: email, Mobile: mobile, IntermediaryCode: rc.Endpoints.Intermediary, Reopened: true}
	for _, p := range []struct{ id, url string }{{"65", sc.PasswordURL()}, {"66", sc.RegistrationURL()}} {
		body, err := s.Get(work, p.url)
		if err != nil {
			return reached, errors.New("page " + p.id + " unavailable")
		}
		// CDC sends it elsewhere when it will not draw the page for this CNIC:
		// not a reading of this page.
		if actual := cgp.ReadItems(body, []string{"pFlowStepId"})["pFlowStepId"]; actual != p.id {
			lvlog("CDC sign-up read: page %s opened page %s", p.id, actual)
			continue
		}
		if err := s.captureCDCPage(work, browser, cgp.SubmitSpec{PageID: p.id, URL: p.url}, false); err != nil {
			return reached, err
		}
		reached = append(reached, p.id)
	}
	return reached, nil
}

// walkFreshAccounts runs the sign-up walk for each active fresh test account that
// is due, and reads the sign-up pages for the others. Its own failure is logged and never stops the signed-in walk.
func walkFreshAccounts(ctx context.Context, rc RuntimeConfig, sink store.CDCWalkStore, snapshot *cdcmap.Snapshot, force bool) []WalkReport {
	ts, ok := rc.Store.(store.CDCTestAccountStore)
	every := signupWalkEvery()
	if !ok || rc.TestAccountSealer == nil {
		return nil
	}
	accounts, err := ts.CDCTestAccounts(ctx)
	if err != nil {
		lvlog("CDC sign-up walk: test accounts unavailable")
		return nil
	}
	var reports []WalkReport
	for _, a := range accounts {
		if !a.Active || a.Stage != store.StageFresh || len(a.Sealed) == 0 {
			continue
		}
		cnic, password, _, err := store.OpenTestAccount(ctx, rc.TestAccountSealer, a)
		if err != nil {
			lvlog("CDC sign-up walk: %s unreadable", a.Label)
			continue
		}
		email, mobile, err := store.OpenTestAccountContact(ctx, rc.TestAccountSealer, a)
		if err != nil {
			lvlog("CDC sign-up walk: %s unreadable", a.Label)
			continue
		}
		if email == "" || mobile == "" {
			lvlog("CDC sign-up walk: %s has no email or mobile; add them on the admin page", a.Label)
			continue
		}
		// The full run is due by the last time codes were sent, not the last read.
		due := force || (every > 0 && !codesSentWithin(a, every-time.Hour))
		if !due {
			if pages, err := readSignupPages(ctx, rc, sink, snapshot, cnic, email, mobile); err != nil {
				lvlog("CDC sign-up read (%s): %v", a.Label, err)
			} else {
				lvlog("CDC sign-up read (%s): pages %s", a.Label, strings.Join(pages, ","))
			}
			continue
		}
		res, err := walkSignup(ctx, rc, sink, snapshot, cnic, email, mobile, password)
		out := map[string]any{"ok": err == nil, "map": snapshot.Version(), "pages": res.Reached, "changes": []walkChange{}, "signup": res}
		if err != nil {
			out["error"] = err.Error()
			lvlog("CDC sign-up walk (%s): %v", a.Label, err)
		}
		raw, _ := json.Marshal(out)
		if rerr := ts.RecordCDCTestAccountWalk(ctx, a.Fingerprint, raw, time.Now()); rerr != nil {
			lvlog("CDC sign-up walk result not recorded")
		}
		if res.AlreadyExists {
			alertOwner(ctx, "CDC test account "+a.Label+" now has a CDC account",
				"The sign-up walk uses "+a.Label+" as a CNIC with no CDC account, and CDC answered that the user already exists. The walk never enters codes or presses Register, so someone registered it. Give the walk a new fresh CNIC on the admin page.")
		}
		reports = append(reports, WalkReport{Label: a.Label, Forward: "signup:" + strings.Join(res.Reached, ">")})
	}
	return reports
}
