package steps

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/fakecdc"
)

// windowProbe is fake-cdc behind a browser with an end, as liveProbe is live.
type windowProbe struct {
	*fakeCDCProbe
	end time.Time
}

func (w windowProbe) left() (time.Duration, bool) { return time.Until(w.end), true }

// First live weekly run (2009, 2026-12-08 00:52 PKT): the sign-in's 10-minute window ended
// after the fifth draft and before its restore (NOT RESTORED). Now a draft starts only with
// probeDraftReserve of the window left, so its restore runs in the same window: with less,
// the run stops before the draft, nothing is sent and no sealed copy is kept; with enough,
// every draft is sent and put back.
func TestProbeStopsBeforeADraftItCannotPutBack(t *testing.T) {
	triggers := []ProbeTrigger{trig(t, "zakat:6"), trig(t, "occupation:P002")}
	for storeName, open := range probeStores(t) {
		t.Run(storeName+"/too little left", func(t *testing.T) {
			ctx := context.Background()
			st, sealer := open(t), probeSealer(t)
			f, _ := fakeCDCForProbe(t, fakecdc.Scenario{})
			seedProbeAnswers(t, f)
			c := windowProbe{f, time.Now().Add(probeDraftReserve - time.Second)}
			rep := &ProbeReport{}
			err := runProbe(ctx, st, sealer, c, "2009", "fp2009", triggers, rep)
			if !errors.Is(err, errProbeOutOfTime) || errors.Is(err, errProbeNotRestored) {
				t.Fatalf("err %v, want out of time and nothing to restore", err)
			}
			if len(f.posts) != 0 {
				t.Fatalf("sent with too little time to put it back: %v", f.posts)
			}
			if base, _, e := loadPending(ctx, st, sealer, "fp2009"); e != nil || base != nil {
				t.Fatalf("a sealed copy kept for a draft never sent: %v %v", base != nil, e)
			}
			if !strings.Contains(strings.Join(rep.Notes, "\n"), "stopped before P54_ZAKAT_STATUS=6") {
				t.Fatalf("notes: %v", rep.Notes)
			}
		})
		t.Run(storeName+"/enough left", func(t *testing.T) {
			ctx := context.Background()
			st, sealer := open(t), probeSealer(t)
			f, _ := fakeCDCForProbe(t, fakecdc.Scenario{})
			seedProbeAnswers(t, f)
			c := windowProbe{f, time.Now().Add(probeBrowserLife)}
			rep := &ProbeReport{}
			if err := runProbe(ctx, st, sealer, c, "2009", "fp2009", triggers, rep); err != nil {
				t.Fatal(err)
			}
			if rep.Restored != "equal" || len(rep.Changed) != 2 {
				t.Fatalf("restored %q, %d triggers sent", rep.Restored, len(rep.Changed))
			}
		})
	}
}

// The window the probe signs in with outlives the weekly set with a reserve for each draft,
// is the one runProbe measures, and the other test-account sign-ins keep their 10 minutes.
func TestDraftProbeWindowOutlivesTheWeeklySet(t *testing.T) {
	if need := probeDraftReserve * time.Duration(len(weeklyProbeTriggers)+1); probeBrowserLife < need {
		t.Fatalf("probeBrowserLife %s < %s: the weekly set would stop short", probeBrowserLife, need)
	}
	if probeBrowserLife > weeklyProbeBudget {
		t.Fatalf("probeBrowserLife %s > the weekly budget %s", probeBrowserLife, weeklyProbeBudget)
	}
	var _ probeWindow = liveProbe{}
	b, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if left, ok := (liveProbe{s: &liveBrowserSession{ctx: b}}).left(); !ok || left < 19*time.Minute || left > 20*time.Minute {
		t.Fatalf("liveProbe.left: %s %v", left, ok)
	}
	if _, ok := (liveProbe{s: &liveBrowserSession{ctx: context.Background()}}).left(); ok {
		t.Fatal("a window with no end has an end")
	}
	src := func(name string) string {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	probe := src("draft_probe.go")
	for _, want := range []string{"if mode == \"probe\" {\n\t\tlife = probeBrowserLife", `testSignInFor(ctx, rc, id, "cdc-draft-probe", life)`} {
		if !strings.Contains(probe, want) {
			t.Fatalf("draft_probe.go lacks %q", want)
		}
	}
	signin := src("cdc_test_profiles.go")
	for _, want := range []string{"return testSignInFor(ctx, rc, id, tabName, 10*time.Minute)", "rc.Pool.Acquire(ctx, tabName, life)", "context.WithTimeout(tab.Ctx, life)"} {
		if !strings.Contains(signin, want) {
			t.Fatalf("cdc_test_profiles.go lacks %q", want)
		}
	}
}

// CDC's notice text (Kind display) newly shown is no drift: live on 2026-12-08 every trigger
// showed one (P54_NOM_LABEL, P54_ZAKAT_LABEL_NON_DEDUCT, P54_ZAKAT_LABEL_NOT_APP,
// P55_FATCA_LABEL). A question the map does not know still is.
func TestProbeDriftSkipsCDCNoticeText(t *testing.T) {
	base := hubOf(req("67"), req("69"), opt("70"), opt("79"), opt("80"))
	label := ProbeField{ID: "P54_ZAKAT_LABEL_NON_DEDUCT", Kind: "display", Visible: true, Readonly: true}
	rep := driftReport("P54_ZAKAT_STATUS=6", with(base, req("81")), zakatPage("5", shownDate),
		map[string][]ProbeField{"54.4": append(zakatPage("6", shownDate)["54.4"], label)})
	if d := probeDrift(cdcmap.Baseline(), rep, []ProbeTrigger{trig(t, "zakat:6")}); len(d) != 0 {
		t.Fatalf("notice text reported as drift: %v", d)
	}
	question := ProbeField{ID: "P54_ZAKAT_NEW_PROOF", Kind: "text", Visible: true}
	rep = driftReport("P54_ZAKAT_STATUS=6", with(base, req("81")), zakatPage("5", shownDate),
		map[string][]ProbeField{"54.4": append(zakatPage("6", shownDate)["54.4"], label, question)})
	d := probeDrift(cdcmap.Baseline(), rep, []ProbeTrigger{trig(t, "zakat:6")})
	if len(d) != 1 || d[0].Item != "P54_ZAKAT_NEW_PROOF" || d[0].Kind != DriftUnknownItem {
		t.Fatalf("drift %v, want the new question only", d)
	}
}

// flakyProbe fails its next reads as a dropped network does (net::ERR_NAME_NOT_RESOLVED).
type flakyProbe struct {
	*fakeCDCProbe
	fails *int
}

func (f flakyProbe) Read(ctx context.Context, step string, set map[string]string) ([]cgp.PageSchemaItem, error) {
	if *f.fails > 0 {
		*f.fails--
		return nil, errors.New("navigate: page load error net::ERR_NAME_NOT_RESOLVED")
	}
	return f.fakeCDCProbe.Read(ctx, step, set)
}

// First live run, 2026-12-08 09:32 PKT: the network changed during the reads after a draft and
// the restore failed at once. Now it is tried again: two failed reads, then the draft is put
// back, read equal and the sealed copy cleared; a network that never comes back still ends
// NOT RESTORED after probeRestoreTries, the sealed copy kept for -mode restore or the worker's start.
func TestProbeRestoreTriesAgainAfterANetworkDrop(t *testing.T) {
	old := probeRestoreWait
	probeRestoreWait = 0
	t.Cleanup(func() { probeRestoreWait = old })
	for storeName, open := range probeStores(t) {
		for _, c := range []struct {
			name  string
			fails int
			ok    bool
		}{{"back after two failed reads", 2, true}, {"never back", 1000, false}} {
			t.Run(storeName+"/"+c.name, func(t *testing.T) {
				ctx := context.Background()
				st, sealer := open(t), probeSealer(t)
				f, _ := fakeCDCForProbe(t, fakecdc.Scenario{})
				seedProbeAnswers(t, f)
				base, _, err := probeReadAll(ctx, f)
				if err != nil {
					t.Fatal(err)
				}
				if err := savePending(ctx, st, sealer, "fp2009", base, []string{"54.4"}); err != nil {
					t.Fatal(err)
				}
				if err := f.Draft(ctx, "54.4", map[string]string{"P54_ZAKAT_STATUS": "6"}); err != nil {
					t.Fatal(err)
				}
				fails := c.fails
				rep := &ProbeReport{}
				err = probeFinish(ctx, st, flakyProbe{f, &fails}, "fp2009", base, []string{"54.4"}, rep)
				kept, _, lerr := loadPending(ctx, st, sealer, "fp2009")
				if lerr != nil {
					t.Fatal(lerr)
				}
				notes := strings.Join(rep.Notes, "\n")
				if c.ok {
					now, _, rerr := probeReadAll(ctx, f)
					if err != nil || rerr != nil || rep.Restored != "equal" || kept != nil || len(probeDifferent(base["54.4"], now["54.4"])) > 0 {
						t.Fatalf("err %v, restored %q, kept %v, notes %s", err, rep.Restored, kept != nil, notes)
					}
					if !strings.Contains(notes, "restore try 1 of 4") || !strings.Contains(notes, "restore try 2 of 4") || strings.Contains(notes, "restore try 3") {
						t.Fatalf("notes: %s", notes)
					}
					return
				}
				if !errors.Is(err, errProbeNotRestored) || rep.Restored != "failed" || kept == nil || strings.Count(notes, "restore try") != probeRestoreTries-1 {
					t.Fatalf("err %v, restored %q, kept %v, notes %s", err, rep.Restored, kept != nil, notes)
				}
			})
		}
	}
}

// Two fund providers for one occupation are two triggers in a report, not one.
func TestProbeFundTriggersHaveTheirOwnNames(t *testing.T) {
	a, b := trig(t, "occupation:P015+FATHER"), trig(t, "occupation:P015+MOTHER")
	if a.name() == b.name() || a.name() != "P54_SOURCE_EARNING_INCOME=P015+fund=FATHER" || trig(t, "occupation:P015").name() != "P54_SOURCE_EARNING_INCOME=P015" {
		t.Fatalf("names %q %q", a.name(), b.name())
	}
}
