// Package runlog reviews the run log (store.RunLog): every try of every job, for
// every person. Gemini reads what went wrong and explains it (owner, 2026-11-07: "use
// gemini to monitor their logs ... we will use every users to keep measuring and to
// keep testing", because CDC's form keeps changing). It changes nothing. The owner
// gets a digest by email when something failed; a quiet window costs no request.
package runlog

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/repair"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Store is what a review reads.
type Store interface {
	store.RunLog
	ReserveRepairRequest(ctx context.Context, provider string, at time.Time, limit int) (bool, error)
}

// DefaultEvery: four reviews a day keep the free Gemini budget nearly untouched.
const DefaultEvery = 6 * time.Hour

// Every is KYC_RUN_LOG_REVIEW_HOURS (default 6, 0 is off).
func Every() time.Duration {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("KYC_RUN_LOG_REVIEW_HOURS"))); err == nil && v >= 0 {
		return time.Duration(v) * time.Hour
	}
	return DefaultEvery
}

// Collect groups the tries that failed, are retrying or were held, by step,
// outcome, page and error. The entries' errors are masked already.
func Collect(events []store.JobEvent) (problems []repair.JobProblem, total int) {
	type key struct{ step, outcome, page, err string }
	groups := map[key]*repair.JobProblem{}
	apps := map[key]map[string]bool{}
	for _, e := range events {
		total++
		if e.Outcome == store.OutcomeCompleted {
			continue
		}
		k := key{e.Step, e.Outcome, e.WaitPage, e.Error}
		g := groups[k]
		if g == nil {
			g = &repair.JobProblem{Step: e.Step, Status: strings.ToUpper(e.Outcome), Page: e.WaitPage, Error: e.Error}
			groups[k] = g
			apps[k] = map[string]bool{}
		}
		g.Count++
		apps[k][e.ApplicationID] = true
		if e.Attempt > g.Attempts {
			g.Attempts = e.Attempt
		}
	}
	for k, g := range groups {
		g.People = len(apps[k])
		problems = append(problems, *g)
	}
	sort.Slice(problems, func(i, j int) bool {
		if problems[i].People != problems[j].People {
			return problems[i].People > problems[j].People
		}
		return problems[i].Step+problems[i].Error < problems[j].Step+problems[j].Error
	})
	for i := range problems {
		problems[i].ID = fmt.Sprintf("g%d", i+1)
	}
	return problems, total
}

// Digest is one review: the groups and, when the agent answered, its findings.
type Digest struct {
	From, To time.Time
	Tries    int
	Problems []repair.JobProblem
	Findings map[string]repair.JobFinding
	Note     string
}

// Review reads the window and asks the agent about at most 20 groups. Without a
// problem no request is made.
func Review(ctx context.Context, st Store, client *repair.Client, from, to time.Time, dailyLimit int) (Digest, error) {
	d := Digest{From: from, To: to, Findings: map[string]repair.JobFinding{}}
	events, err := st.JobEventsSince(ctx, from, 10000)
	if err != nil {
		return d, err
	}
	d.Problems, d.Tries = Collect(events)
	if len(d.Problems) == 0 || client == nil {
		return d, nil
	}
	ask := d.Problems
	if len(ask) > 20 {
		ask = ask[:20]
	}
	ok, err := st.ReserveRepairRequest(ctx, client.Provider, to, dailyLimit)
	if err != nil {
		return d, err
	}
	if !ok {
		d.Note = client.Provider + "'s daily request budget is used up; the groups are listed without its reading"
		return d, nil
	}
	findings, err := client.AssessJobs(ctx, ask)
	if err != nil {
		d.Note = client.Provider + " could not read them (" + err.Error() + "); the groups are listed without its reading"
		return d, nil
	}
	for _, f := range findings {
		d.Findings[f.ID] = f
	}
	return d, nil
}

// Text is the email.
func (d Digest) Text() (subject, body string) {
	urgent := 0
	for _, f := range d.Findings {
		if f.Urgent {
			urgent++
		}
	}
	subject = fmt.Sprintf("KYC runs: %d problem group(s)", len(d.Problems))
	if urgent > 0 {
		subject = fmt.Sprintf("KYC runs: %d urgent, %d problem group(s)", urgent, len(d.Problems))
	}
	var b strings.Builder
	pk := time.FixedZone("PKT", 5*3600)
	fmt.Fprintf(&b, "Job tries from %s to %s: %d. Problems, most applications first:\n\n", d.From.In(pk).Format("2 Jan 15:04"), d.To.In(pk).Format("2 Jan 15:04 PKT"), d.Tries)
	for _, p := range d.Problems {
		fmt.Fprintf(&b, "- %s, %s", p.Step, strings.ToLower(p.Status))
		if p.Page != "" {
			fmt.Fprintf(&b, " on CDC page %s", p.Page)
		}
		fmt.Fprintf(&b, ": %d tries, %d application(s), up to try %d.", p.Count, p.People, p.Attempts)
		if p.Error != "" {
			fmt.Fprintf(&b, " Error: %s", p.Error)
		}
		b.WriteString("\n")
		if f, ok := d.Findings[p.ID]; ok {
			mark := ""
			if f.Urgent {
				mark = " URGENT."
			}
			fmt.Fprintf(&b, "  Agent: %s.%s %s Next: %s\n", strings.ReplaceAll(f.Cause, "_", " "), mark, f.Summary, f.Next)
		}
	}
	if d.Note != "" {
		b.WriteString("\n" + d.Note + ".\n")
	}
	b.WriteString("\nThe agent reads step names, outcomes and masked errors only; it changed nothing. The whole log: GET /v1/internal/kyc/run-log.\n")
	return subject, b.String()
}

// Run reviews every every, from where the last review ended.
func Run(ctx context.Context, st Store, client *repair.Client, every time.Duration, dailyLimit int, notify func(ctx context.Context, subject, text string) error, logf func(string, ...any)) {
	from := time.Now().Add(-every)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			d, err := Review(ctx, st, client, from, now, dailyLimit)
			if err != nil {
				logf("run log review: %v", err)
				continue
			}
			from = now
			if len(d.Problems) == 0 {
				logf("run log review: %d tries, no problems", d.Tries)
				continue
			}
			subject, text := d.Text()
			logf("run log review: %s", subject)
			if notify != nil {
				if err := notify(ctx, subject, text); err != nil {
					logf("run log review: email not sent")
				}
			}
		}
	}
}
