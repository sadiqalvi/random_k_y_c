package steps

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// walkNight stands in for CDC: the walk of three test accounts (a, b, c), each
// answering with its error. It never opens a browser or contacts CDC.
type walkNight struct {
	walked, checked []string
	portalUp        bool
	rc              RuntimeConfig
	file            string
}

func newWalkNight(t *testing.T, errs map[string]error) *walkNight {
	t.Helper()
	n := &walkNight{portalUp: true, file: filepath.Join(t.TempDir(), "ids.json")}
	raw, _ := json.Marshal(map[string]any{"test_ids": []walkIdentity{
		{CNIC: "0000000000001", Password: "x", Label: "a"}, {CNIC: "0000000000002", Password: "x", Label: "b"}, {CNIC: "0000000000003", Password: "x", Label: "c"},
	}})
	if err := os.WriteFile(n.file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	pool := browser.NewPool(1, browser.Config{Headless: true}) // never acquired: no Chrome starts
	t.Cleanup(pool.Close)
	n.rc = RuntimeConfig{Store: store.NewMemory(), Pool: pool}
	oldWalk, oldCheck, oldPortal, oldTimeout := walkIdentityFn, checkResponsesFn, portalUpFn, walkAccountTimeout
	t.Cleanup(func() {
		walkIdentityFn, checkResponsesFn, portalUpFn, walkAccountTimeout = oldWalk, oldCheck, oldPortal, oldTimeout
	})
	walkIdentityFn = func(ctx context.Context, _ RuntimeConfig, id walkIdentity, _ int) (walkResult, error) {
		n.walked = append(n.walked, id.Label)
		return walkResult{AccountType: "ASN"}, errs[id.Label]
	}
	checkResponsesFn = func(_ context.Context, _ RuntimeConfig, id walkIdentity, _ int, _ string, _ *responseNight) error {
		n.checked = append(n.checked, id.Label)
		return nil
	}
	portalUpFn = func(context.Context, RuntimeConfig) bool { return n.portalUp }
	return n
}

// all is every account, as a list to walk: without the public pages and sign-up,
// which need a browser.
func (n *walkNight) all() map[string]bool {
	out := map[string]bool{}
	for _, c := range []string{"0000000000001", "0000000000002", "0000000000003"} {
		out[store.TestIdentityFingerprint(c)] = true
	}
	return out
}

// Gap 2 (owner, 2026-11-24): an account whose walk fails after its sign-in is
// skipped; the accounts after it are walked and get their response checks.
func TestOneAccountsFailureDoesNotEndTheNight(t *testing.T) {
	for _, failure := range []error{errors.New("CDC walk page unavailable"), errors.New("CDC walk session expired"), errWalkLogin} {
		n := newWalkNight(t, map[string]error{"b": failure})
		reports, out, err := walkAccounts(withResponseChecks(context.Background()), n.rc, n.file, n.all())
		if err != nil || out.PortalDown {
			t.Fatalf("%v ended the night: %v %+v", failure, err, out)
		}
		if !reflect.DeepEqual(n.walked, []string{"a", "b", "c"}) || !reflect.DeepEqual(n.checked, []string{"a", "c"}) {
			t.Fatalf("%v: walked %v, checked %v", failure, n.walked, n.checked)
		}
		want := []walkIdentityRef{{Fingerprint: store.TestIdentityFingerprint("0000000000002"), Label: "b", LoginFailed: errors.Is(failure, errWalkLogin)}}
		if len(reports) != 2 || !reflect.DeepEqual(out.Skipped, want) {
			t.Fatalf("%v: reports %v, skipped %+v", failure, reports, out.Skipped)
		}
	}
}

// CDC down is still not an account's problem: the walk stops and runs again later.
func TestWalkStopsWhenCDCIsDown(t *testing.T) {
	for _, failure := range []error{errors.New("CDC walk page unavailable"), errWalkLogin} {
		n := newWalkNight(t, map[string]error{"b": failure})
		n.portalUp = false
		_, out, err := walkAccounts(context.Background(), n.rc, n.file, n.all())
		if err == nil || !out.PortalDown || len(out.Skipped) != 0 || !reflect.DeepEqual(n.walked, []string{"a", "b"}) {
			t.Fatalf("%v: %v %+v walked %v", failure, err, out, n.walked)
		}
	}
}

// The night's own time used up is not an account's failure: the walk ends, and
// nobody is blamed or tried again for it.
func TestWalkEndsWithTheNight(t *testing.T) {
	n := newWalkNight(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	walkIdentityFn = func(context.Context, RuntimeConfig, walkIdentity, int) (walkResult, error) {
		n.walked = append(n.walked, "x")
		cancel()
		return walkResult{}, errors.New("CDC walk page unavailable")
	}
	_, out, err := walkAccounts(ctx, n.rc, n.file, n.all())
	if err == nil || out.PortalDown || len(out.Skipped) != 0 || len(n.walked) != 1 {
		t.Fatalf("%v %+v walked %v", err, out, n.walked)
	}
}

// An account that uses up its own time is skipped; the next one gets its own.
func TestWalkGivesEachAccountItsOwnTime(t *testing.T) {
	n := newWalkNight(t, nil)
	walkAccountTimeout = 20 * time.Millisecond
	walkIdentityFn = func(ctx context.Context, _ RuntimeConfig, id walkIdentity, _ int) (walkResult, error) {
		n.walked = append(n.walked, id.Label)
		if ctx.Err() != nil {
			t.Errorf("%s started with no time left", id.Label)
		}
		if id.Label == "a" {
			<-ctx.Done()
			return walkResult{}, errors.New("CDC walk page unavailable")
		}
		return walkResult{}, nil
	}
	_, out, err := walkAccounts(context.Background(), n.rc, n.file, n.all())
	if err != nil || len(out.Skipped) != 1 || out.Skipped[0].Label != "a" || len(n.walked) != 3 {
		t.Fatalf("%v %+v walked %v", err, out, n.walked)
	}
}

// The night after such a failure is COMPLETED, the account has one try booked four
// hours later (never in DeepSeek's peak), and a second failure tells the owner
// what happened, which is not its password.
func TestSkippedAccountIsTriedOnceThenTheOwnerIsTold(t *testing.T) {
	n := newWalkNight(t, map[string]error{"b": errors.New("CDC walk page unavailable")})
	var subjects, texts []string
	SetOwnerAlert(func(_ context.Context, subject, text string) error {
		subjects, texts = append(subjects, subject), append(texts, text)
		return nil
	})
	t.Cleanup(func() { SetOwnerAlert(nil) })
	old := walkAccountsFn
	t.Cleanup(func() { walkAccountsFn = old })
	walkAccountsFn = func(ctx context.Context, rc RuntimeConfig, path string, only map[string]bool) ([]WalkReport, walkOutcome, error) {
		if only == nil {
			only = n.all()
		}
		return walkAccounts(ctx, rc, path, only)
	}
	repo := n.rc.Store.(store.ManagedRepository)
	state := func() (s store.CDCWalkState) {
		_ = repo.ManagedUpdate(context.Background(), "cdc:readonly-walk", func(raw *json.RawMessage) error { return json.Unmarshal(*raw, &s) })
		return s
	}
	now := time.Date(2026, 11, 23, 23, 1, 0, 0, time.UTC) // 04:01 in Karachi, 2026-11-24
	dailyWalkTick(context.Background(), n.rc, repo, n.file, now)
	fp := store.TestIdentityFingerprint("0000000000002")
	s := state()
	if s.Status != "COMPLETED" || len(s.Skipped) != 1 || !s.Skipped[fp].After(now.Add(4*time.Hour-time.Minute)) || len(subjects) != 0 {
		t.Fatalf("after the night: %+v, alerts %v", s, subjects)
	}
	n.walked = nil
	dailyWalkTick(context.Background(), n.rc, repo, n.file, s.Skipped[fp])
	if !reflect.DeepEqual(n.walked, []string{"b"}) {
		t.Fatalf("the later try walked %v, want b alone", n.walked)
	}
	if s = state(); len(s.Skipped) != 0 || s.SkipTries[fp] != 2 {
		t.Fatalf("after the later try: %+v", s)
	}
	if len(subjects) != 1 || !strings.Contains(subjects[0], "could not be walked") || strings.Contains(texts[0], "password") {
		t.Fatalf("alert: %v %v", subjects, texts)
	}
}

// The account's saved night says which kind of failure it was.
func TestWalkResultSaysPartialError(t *testing.T) {
	for want, err := range map[string]error{"PARTIAL_ERROR": errors.New("CDC walk page unavailable"), "LOGIN_FAILED": errWalkLogin, "": nil} {
		var out map[string]any
		_ = json.Unmarshal(walkResultJSON("v1", &walkTally{}, walkResult{}, err), &out)
		if got, _ := out["status"].(string); got != want {
			t.Errorf("%v: status %q, want %q", err, got, want)
		}
	}
}
