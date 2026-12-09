package steps

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// The whole map, tested (owner, 2026-11-07: "test everything, every page, of the
// map so that we can see it"). The same read-only reads as the nightly walk, with no
// database and no repair, against the map in this build. Page ids, item counts,
// labels of test accounts and change kinds only: never a CNIC, a value or a session.

// MapTestAccount is one account to read.
type MapTestAccount struct {
	CNIC, Password, Label string
}

// MapTestFresh is the fresh CNIC for the read of pages 65 and 66. Nothing is pressed.
type MapTestFresh struct {
	CNIC, Email, Mobile string
}

// MapTestRead is one page read.
type MapTestRead struct {
	Page    string          `json:"page"`
	Step    string          `json:"step,omitempty"`
	Account string          `json:"account"`
	Type    string          `json:"type"`
	Items   int             `json:"items"`
	Shown   int             `json:"shown"`
	Changes []cdcmap.Change `json:"changes"`
	// Controls and Documents: structure only, for the JSON beside the report
	// (cdcmap/normal_reads.json is cut from a read of the Normal account).
	Controls  []cdcmap.ObservedControl  `json:"controls,omitempty"`
	Documents []cdcmap.ObservedDocument `json:"documents,omitempty"`
}

// MapTestReport is the run.
type MapTestReport struct {
	Version  string        `json:"map_version"`
	At       time.Time     `json:"at"`
	Reads    []MapTestRead `json:"reads"`
	Accounts []string      `json:"accounts"`
	Failures []string      `json:"failures,omitempty"`
	// Forward is what the hub's "Submit Asset Class" did, read-only, per account.
	Forward map[string]string `json:"forward,omitempty"`
}

type mapTestObserver struct {
	mu      *sync.Mutex
	snap    *cdcmap.Snapshot
	account string
	report  *MapTestReport
}

func (o mapTestObserver) Observe(_ context.Context, e cdcmap.Observation) error {
	changes, err := cdcmap.Detect(o.snap, e)
	if err != nil {
		return err
	}
	shown := 0
	for _, c := range e.Controls {
		if c.Visible {
			shown++
		}
	}
	kind := "Sahulat"
	switch e.AccountType {
	case cdcmap.AccountNormal:
		kind = "Normal"
	case "":
		kind = "-"
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.report.Reads = append(o.report.Reads, MapTestRead{Page: e.Page, Step: e.Step, Account: o.account, Type: kind, Items: len(e.Controls), Shown: shown, Changes: changes, Controls: e.Controls, Documents: e.Documents})
	return nil
}
func (o mapTestObserver) BeforeWrite(context.Context, string) error {
	return fmt.Errorf("the map test writes nothing")
}
func (o mapTestObserver) RecordCDCWalkObservation(ctx context.Context, e cdcmap.Observation) error {
	return o.Observe(ctx, e)
}

// RunMapTest reads every page each account can reach, the public pages and, with a
// fresh CNIC, pages 65 and 66. An account that fails is reported and the rest go on.
func RunMapTest(ctx context.Context, rc RuntimeConfig, accounts []MapTestAccount, fresh *MapTestFresh) *MapTestReport {
	snap := cdcmap.Baseline()
	var mu sync.Mutex
	report := &MapTestReport{Version: snap.Version(), At: time.Now().UTC()}
	public := mapTestObserver{mu: &mu, snap: snap, account: "public", report: report}
	walkPublicPages(cdcmap.WithObserver(cdcmap.WithSnapshot(ctx, snap), public), rc)
	if fresh != nil {
		obs := mapTestObserver{mu: &mu, snap: snap, account: "fresh", report: report}
		if _, err := readSignupPages(ctx, rc, obs, snap, fresh.CNIC, fresh.Email, fresh.Mobile); err != nil {
			report.Failures = append(report.Failures, "fresh: "+err.Error())
		}
	}
	for i, a := range accounts {
		report.Accounts = append(report.Accounts, a.Label)
		obs := mapTestObserver{mu: &mu, snap: snap, account: a.Label, report: report}
		caller := cdcmap.WithObserver(cdcmap.WithSnapshot(ctx, snap), obs)
		res, err := walkRegisteredIdentity(caller, rc, walkIdentity{CNIC: a.CNIC, Password: a.Password, Label: a.Label}, i)
		if err != nil {
			report.Failures = append(report.Failures, a.Label+": "+err.Error())
		}
		if res.Forward.Kind != "" {
			if report.Forward == nil {
				report.Forward = map[string]string{}
			}
			report.Forward[a.Label] = strings.TrimSpace(fmt.Sprint(res.Forward.Kind) + " " + res.Forward.Landed + " " + strings.Join(res.Forward.Messages, "; "))
		}
		if len(res.Forward.Blocked) > 0 {
			report.Failures = append(report.Failures, a.Label+": the hub's forward press tried to send: "+strings.Join(res.Forward.Blocked, ", "))
		}
	}
	return report
}

func pageLess(a, b string) bool {
	x, _ := strconv.Atoi(strings.SplitN(a, ".", 2)[0])
	y, _ := strconv.Atoi(strings.SplitN(b, ".", 2)[0])
	if x != y {
		return x < y
	}
	return a < b
}

// Markdown is the report: one row per step of every page in the map, read or not.
func (r *MapTestReport) Markdown() string {
	snap := cdcmap.Baseline()
	type row struct {
		accounts map[string]bool
		changes  map[string]bool
		items    int
		shown    int
	}
	rows := map[string]*row{}
	for _, read := range r.Reads {
		key := read.Page
		if read.Step != "" {
			key = read.Step
		}
		x := rows[key]
		if x == nil {
			x = &row{accounts: map[string]bool{}, changes: map[string]bool{}}
			rows[key] = x
		}
		who := read.Account
		if read.Type != "-" {
			who += " (" + read.Type + ")"
		}
		x.accounts[who] = true
		if read.Items > x.items {
			x.items, x.shown = read.Items, read.Shown
		}
		for _, c := range read.Changes {
			x.changes[strings.TrimSpace(c.Kind+" "+c.Control)] = true
		}
	}
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return pageLess(keys[i], keys[j]) })
	var b strings.Builder
	fmt.Fprintf(&b, "Map `%.12s`, read %s. Read only; nothing was sent to CDC.\n\n", r.Version, r.At.In(pakistanTime()).Format("2006-01-02 15:04 PKT"))
	b.WriteString("| Page or step | Address | Read on | Items (shown) | Against the map |\n|---|---|---|---|---|\n")
	clean, differ := 0, 0
	readPages := map[string]bool{}
	for _, k := range keys {
		x := rows[k]
		page := strings.SplitN(k, ".", 2)[0]
		readPages[page] = true
		p, _ := snap.Page(page)
		addr := p.Path[strings.LastIndex(p.Path, "/")+1:]
		who := make([]string, 0, len(x.accounts))
		for a := range x.accounts {
			who = append(who, a)
		}
		sort.Strings(who)
		state := "matches"
		if len(x.changes) > 0 {
			var list []string
			for c := range x.changes {
				list = append(list, c)
			}
			sort.Strings(list)
			state = "**differs:** " + strings.Join(list, "; ")
			differ++
		} else {
			clean++
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %d (%d) | %s |\n", k, addr, strings.Join(who, ", "), x.items, x.shown, state)
	}
	var unread []string
	for _, id := range snap.PageIDs() {
		if !readPages[id] {
			unread = append(unread, id)
		}
	}
	sort.Slice(unread, func(i, j int) bool { return pageLess(unread[i], unread[j]) })
	fmt.Fprintf(&b, "\n%d of %d map pages read; %d pages and steps match, %d differ.\n", len(readPages), len(snap.PageIDs()), clean, differ)
	if len(unread) > 0 {
		b.WriteString("\n## Not read\n\n| Page | Address | Why |\n|---|---|---|\n")
		for _, id := range unread {
			p, _ := snap.Page(id)
			why := cdcmap.WalkCannotRead[id]
			if why == "" {
				why = "no test account reached it"
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", id, p.Path[strings.LastIndex(p.Path, "/")+1:], why)
		}
	}
	if len(r.Failures) > 0 {
		b.WriteString("\n## Failures\n\n")
		for _, f := range r.Failures {
			b.WriteString("- " + f + "\n")
		}
	}
	return b.String()
}
