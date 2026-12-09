package steps

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Test-account answers for the daily walk (owner, 2026-11-02). Some CDC pages
// appear only for applicants whose answers need them: the retirement proof (74)
// for a retired applicant, the FATCA W-9 (76) after any US-person Yes, the CZ-50
// form (81) for zakat non-deductible and the affidavit (82) for zakat not
// applicable (cgp.DocumentPages). The read-only walk can never reach them on an
// account that does not have those answers, so before the walk this saves them as
// a DRAFT on two of the owner's saved test accounts:
//
//	KYC_CDC_TEST_PROFILES=2509:retired,9899:business:2509
//
// Each entry is the last four digits of an active test account in the admin
// dashboard (the CNIC is never written in config), a profile below and,
// optionally, the last four digits of another active test account to save as the
// nominee (54.3; that account's details are read from its own CDC pages) and
// "normal", which first switches the account to CDC's Normal type on page 113
// (owner, 2026-11-06, switchTestAccountType):
//
//	KYC_CDC_TEST_PROFILES=2509:retired,9899:business:2509:normal
//
// Unset: off.
//
// Guards, because this is the one place the walk changes anything on CDC:
//   - only "Save As Draft" (cgp.SaveDraft): the page is saved, nothing advances,
//     no Next, Proceed, Submit or broker request is pressed; the one other save
//     is page 113's, and only for an entry that says "normal";
//   - only an account whose CDC home shows no submitted application, read just
//     before; afterwards home is read again and the owner is emailed if it shows
//     a submitted application;
//   - only the items listed here; every other item on the page is sent as CDC
//     drew it (answered-only), so earlier answers are left alone;
//   - the nominee account is only read (its tab refuses every POST), and its
//     details stay in memory: never logged or stored;
//   - any failure stops that account's profile, is logged, and the walk goes on.

// testProfileDraft is one Save As Draft: page, sub-step and the items set.
type testProfileDraft struct {
	Page, Step, Path, Prefix string
	Items                    map[string]string
}

// testProfiles are the owner's two paths (2026-11-02). Codes from
// reference/data: P013 retired, P002 business; zakat 6 non-deductible (shows a
// declaration date, cgp.ZakatDateShownFor), 7 not applicable (religion and affidavit
// instead, which stay as the owner entered them). FATCA: the
// US telephone flag is a US-person answer (76 appears for any Y) and, unlike
// P55_USA_PERSON, reveals no TIN or passport fields (cgp.FatcaItems).
var testProfiles = map[string]func(today string) []testProfileDraft{
	"retired": func(today string) []testProfileDraft {
		return []testProfileDraft{
			{"54", "1", cgp.ProfessionPage, "p54", map[string]string{"P54_SOURCE_EARNING_INCOME": "P013"}},
			// US person Yes brings page 76 (read 2026-11-07); the US telephone Yes
			// of 2026-11-02 does not, on either account type.
			{"55", "1", cgp.FatcaPage, "p55", map[string]string{"P55_USA_PERSON": "Y"}},
			{"54", "4", cgp.ZakatPage, "p54", map[string]string{"P54_ZAKAT_STATUS": "6", "P54_ZAKAT_DECLARATION_DATE": today}},
		}
	},
	"business": func(today string) []testProfileDraft {
		return []testProfileDraft{
			{"54", "1", cgp.ProfessionPage, "p54", map[string]string{"P54_SOURCE_EARNING_INCOME": "P002"}},
			// Back to No: an account can be read as retired (FATCA Yes) in between.
			{"55", "1", cgp.FatcaPage, "p55", map[string]string{"P55_USA_PERSON": "N"}},
			{"54", "4", cgp.ZakatPage, "p54", map[string]string{"P54_ZAKAT_STATUS": "7"}},
		}
	},
}

// testProfileSetting is one KYC_CDC_TEST_PROFILES entry: the profile, optionally
// the last four digits of the test account named as nominee, and optionally the
// CDC account type the test account is switched to first (cgp.AccountNormal).
type testProfileSetting struct {
	Profile, Nominee, AccountType string
}

// parseTestProfiles reads KYC_CDC_TEST_PROFILES, entries
// <last four>:<profile>[:<nominee's last four>][:normal], into last four ->
// setting. A bad entry turns the whole setting off: a typo must not write to the
// wrong account.
func parseTestProfiles(raw string) (map[string]testProfileSetting, error) {
	out := map[string]testProfileSetting{}
	four := func(v string) bool { return len(v) == 4 && len(cgp.Digits(v)) == 4 }
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		f := strings.Split(part, ":")
		for k := range f {
			f[k] = strings.TrimSpace(f[k])
		}
		bad := fmt.Errorf("KYC_CDC_TEST_PROFILES entry %q is not <last four>:<%s>[:<nominee's last four>][:normal]", part, strings.Join(testProfileNames(), "|"))
		if len(f) < 2 || len(f) > 4 || !four(f[0]) || testProfiles[f[1]] == nil {
			return nil, bad
		}
		set := testProfileSetting{Profile: f[1]}
		for _, extra := range f[2:] {
			switch {
			case four(extra) && extra != f[0] && set.Nominee == "":
				set.Nominee = extra
			case extra == "normal" && set.AccountType == "":
				set.AccountType = cgp.AccountNormal
			default:
				return nil, bad
			}
		}
		if _, dup := out[f[0]]; dup {
			return nil, fmt.Errorf("KYC_CDC_TEST_PROFILES names %s twice", f[0])
		}
		out[f[0]] = set
	}
	return out, nil
}

func testProfileNames() []string { return []string{"business", "retired"} }

func lastFour(cnic string) string {
	d := cgp.Digits(cnic)
	if len(d) < 4 {
		return ""
	}
	return d[len(d)-4:]
}

// testProfileFor is the setting for this account; Profile "" when none.
func testProfileFor(id walkIdentity) testProfileSetting {
	raw := os.Getenv("KYC_CDC_TEST_PROFILES")
	if raw == "" {
		return testProfileSetting{}
	}
	profiles, err := parseTestProfiles(raw)
	if err != nil {
		lvlog("CDC test profiles off: %v", err)
		return testProfileSetting{}
	}
	return profiles[lastFour(id.CNIC)]
}

// testSignIn opens a tab signed in to CDC as id and finds the APEX session.
// The caller must call done, also after an error.
func testSignIn(ctx context.Context, rc RuntimeConfig, id walkIdentity, tabName string) (s *liveBrowserSession, browser context.Context, home, instance string, done func(), err error) {
	return testSignInFor(ctx, rc, id, tabName, 10*time.Minute)
}

// testSignInFor is testSignIn with the browser's life given: past it the window is gone, and
// nothing more can be sent or put back in it (the draft probe, 2026-12-08: draft_probe.go
// probeBrowserLife).
func testSignInFor(ctx context.Context, rc RuntimeConfig, id walkIdentity, tabName string, life time.Duration) (s *liveBrowserSession, browser context.Context, home, instance string, done func(), err error) {
	done = func() {}
	if err = rc.Pace.wait(ctx); err != nil {
		return
	}
	tab, aerr := rc.Pool.Acquire(ctx, tabName, life)
	if aerr != nil {
		err = errors.New("browser unavailable")
		return
	}
	b, cancel := context.WithTimeout(tab.Ctx, life)
	stop := context.AfterFunc(ctx, cancel)
	done = func() { stop(); cancel(); tab.Release() }
	login, lerr := cgp.Login(b, rc.Endpoints, cgp.Digits(id.CNIC), id.Password)
	if lerr != nil || !login.OK {
		err = errors.New("sign-in unavailable")
		return
	}
	if home, err = cgp.ReadHomeHTML(b, 20*time.Second); err != nil {
		err = errors.New("home unavailable")
		return
	}
	instance = instanceFromHome(home)
	if instance == "" {
		if st, perr := cgp.ParseHome(home, ""); perr == nil {
			instance = st.Instance
		}
	}
	if instance == "" {
		err = errors.New("CDC session not found on home")
		return
	}
	return newLiveSession(b, rc.Endpoints.BaseURL, rc.Pace), b, home, instance, done, nil
}

var reCGPDate = regexp.MustCompile(`^\d{2}/\d{2}/\d{4}$`)

// testNominee reads the nominee account's own details from its saved CDC pages
// (52.1: name, gender, CNIC dates; 50: mobile), read-only, in memory only: none
// of it is logged or stored (owner, 2026-11-02: 9899 names 2509 as nominee).
// The relation is a stand-in, brother or sister by gender: the two test
// identities are not related.
func testNominee(ctx context.Context, rc RuntimeConfig, snapshot *cdcmap.Snapshot, nom walkIdentity) (*cgp.NomineeAnswers, error) {
	s, browser, _, instance, done, err := testSignIn(ctx, rc, nom, "cdc-test-nominee")
	defer done()
	if err != nil {
		return nil, err
	}
	if err := s.enableReadOnly(browser); err != nil {
		return nil, errors.New("read-only protection unavailable")
	}
	work := cdcmap.WithSnapshot(ctx, snapshot)
	cnic := cgp.Digits(nom.CNIC)
	read := func(path, prefix, step string) map[string]any {
		body, err := s.Get(work, cgp.SavedDraftPageURL(path, prefix, cnic, instance, step))
		if err != nil {
			return nil
		}
		values, _ := cgp.ExtractSavedDraft(body, prefix)
		return values
	}
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return strings.TrimSpace(v) }
	personal := read(cgp.PersonalPage, "p52", "1")
	a := &cgp.NomineeAnswers{Name: str(personal, "full_name"), CNICOrPassport: cnic, DocType: "CNIC", IssueDate: str(personal, "cnic_issue_date")}
	for _, step := range []string{"3", "2", "4"} {
		if m := str(read(cgp.IdentityPage, "p50", step), "mobile"); m != "" {
			a.ContactNo = m
			break
		}
	}
	switch str(personal, "gender") {
	case "M":
		a.Relation = "BROTHER"
	case "F":
		a.Relation = "SISTER"
	}
	expiry := cgp.ToCGPDate(str(personal, "cnic_expiry_date"))
	lifetime := !reCGPDate.MatchString(expiry)
	a.Lifetime = &lifetime
	if !lifetime {
		a.ExpiryDate = expiry
	}
	if a.Name == "" || a.IssueDate == "" || a.Relation == "" || a.ContactNo == "" {
		return nil, errors.New("nominee details incomplete on CDC")
	}
	return a, nil
}

// draftRefusal is why CDC refused a draft, in CDC's words with digits and emails
// masked, for the walk's log.
func draftRefusal(err error) string {
	var ve *cgp.ValidationError
	if errors.As(err, &ve) {
		return cdcmap.MaskText(strings.Join(ve.PortalErrors, "; "))
	}
	return cdcmap.MaskText(err.Error())
}

// switchTestAccountType changes a test account's type on page 113 (owner,
// 2026-11-06: 9899 becomes a Normal account). This one press is a real save on
// CDC, so it runs only here: on an account the owner listed, that CDC's home shows
// as not submitted (checked by the caller), and home must then show the new type.
func switchTestAccountType(ctx context.Context, rc RuntimeConfig, s *liveBrowserSession, cnic, instance, want string) error {
	base, err := url.Parse(rc.Endpoints.BaseURL)
	if err != nil {
		return errors.New("invalid CDC address")
	}
	ref, err := url.Parse(cgp.AdvanceURL("", cgp.PersonalPage, "p52", cnic, instance, "1"))
	if err != nil {
		return errors.New("invalid page address")
	}
	if _, err := s.navigateForPress(ctx, base.ResolveReference(ref).String()); err != nil {
		return errors.New("page 52 unavailable")
	}
	dialog, err := s.accountTypeDialogByPress(ctx)
	if err != nil {
		return err
	}
	if dialog == "" {
		return errors.New("CDC shows no Account Type button")
	}
	if _, err := (cgp.AccountTypeFlow{S: s}).Submit(ctx, cnic, instance, cgp.AccountTypeAnswers{AccountType: want}, "52", dialog); err != nil {
		return err
	}
	ref, err = url.Parse(cgp.HomeURL(instance))
	if err != nil {
		return errors.New("invalid home address")
	}
	body, err := s.Get(ctx, base.ResolveReference(ref).String())
	if err != nil {
		return errors.New("home unavailable")
	}
	after, err := cgp.ParseHome(body, "")
	if err != nil {
		return errors.New("home not understood")
	}
	if !strings.EqualFold(after.AccountType, want) {
		return fmt.Errorf("home still shows %s", after.AccountType)
	}
	return nil
}

// testDraftsAllowed: drafts and the account type are saved only on a test account
// CDC holds no submitted, approved or opened application for.
func testDraftsAllowed(home cgp.ResumeState) error {
	if home.LockedForTests() {
		return errors.New("CDC shows a submitted or opened application; nothing saved")
	}
	return nil
}

// applyTestProfile saves one account's profile as drafts (see the file header).
// ctx must not carry the walk's observer: its BeforeWrite refuses every write.
// ids are the walk's accounts, where the nominee account is found.
func applyTestProfile(ctx context.Context, rc RuntimeConfig, snapshot *cdcmap.Snapshot, id walkIdentity, index int, set testProfileSetting, ids []walkIdentity) error {
	build := testProfiles[set.Profile]
	if build == nil {
		return errors.New("unknown test profile")
	}
	label := walkLabel(id, index)
	drafts := build(cgp.ToCGPDate(time.Now().In(pakistanTime()).Format("2006-01-02")))
	if set.Nominee != "" {
		var nom *walkIdentity
		for k := range ids {
			if lastFour(ids[k].CNIC) == set.Nominee {
				nom = &ids[k]
			}
		}
		if nom == nil {
			return errors.New("nominee account is not an active test account")
		}
		a, err := testNominee(ctx, rc, snapshot, *nom)
		if err != nil {
			return fmt.Errorf("nominee: %v", err)
		}
		drafts = append(drafts, testProfileDraft{"54", "3", cgp.NomineePage, "p54", cgp.NomineeItems(a)})
	}
	s, _, home, instance, done, err := testSignIn(ctx, rc, id, fmt.Sprintf("cdc-test-profile-%d", index))
	defer done()
	if err != nil {
		return err
	}
	state, err := cgp.ParseHome(home, "")
	if err != nil {
		return errors.New("home not understood")
	}
	if err := testDraftsAllowed(state); err != nil {
		return err
	}
	work := cdcmap.WithSnapshot(ctx, snapshot)
	cnic := cgp.Digits(id.CNIC)
	if set.AccountType != "" && !strings.EqualFold(state.AccountType, set.AccountType) {
		// A Normal account's page 50 asks for the liveness check and the mobile again
		// (NORMAL_ACCOUNT.md), so these flags move because of this save.
		expectFlag(ctx, rc.Store, responseAccount{Fingerprint: store.TestIdentityFingerprint(id.CNIC), Label: label}, "biometric", "mobile", "iban")
		if err := switchTestAccountType(work, rc, s, cnic, instance, set.AccountType); err != nil {
			return fmt.Errorf("account type: %v", err)
		}
		lvlog("CDC test profile %s (%s): account type now %s", set.Profile, label, set.AccountType)
	}
	for _, d := range drafts {
		pageURL := cgp.AdvanceURL("", d.Path, d.Prefix, cnic, instance, d.Step)
		if _, err := s.Get(work, pageURL); err != nil {
			return fmt.Errorf("page %s.%s unavailable", d.Page, d.Step)
		}
		if _, err := cgp.SaveDraft(work, s, pageURL, d.Page, d.Step, d.Items); err != nil {
			return fmt.Errorf("draft %s.%s not saved: %s", d.Page, d.Step, draftRefusal(err))
		}
		lvlog("CDC test profile %s (%s): draft %s.%s saved", set.Profile, label, d.Page, d.Step)
	}
	if ref, err := url.Parse(cgp.HomeURL(instance)); err == nil {
		base, _ := url.Parse(rc.Endpoints.BaseURL)
		if body, err := s.Get(work, base.ResolveReference(ref).String()); err == nil {
			if after, err := cgp.ParseHome(body, ""); err == nil && after.HasSubmittedApplication() {
				alertOwner(ctx, "CDC test account "+label+" shows a submitted application",
					"The daily test-profile drafts ("+set.Profile+") were saved on "+label+" and CDC's home now shows a submitted application. Only Save As Draft was pressed. Check the account on CDC.")
			}
		}
	}
	return nil
}
