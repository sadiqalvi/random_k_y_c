// ops-hold is pyPSX's team's tool for submissions held for pyPSX (internal/opshold; owner,
// 2026-12-14, D5): a submission whose stop is pyPSX's to fix is held instead of failing, the
// person and the partner read "Sending to CDC", and the team replays it after the fix. Run it
// inside kyc-worker, which has DATABASE_URL:
//
//	sudo docker exec kyc-worker ops-hold list
//	sudo docker exec kyc-worker ops-hold show <job id>
//	sudo docker exec kyc-worker ops-hold replay <job id> --by <name> --why "<the fix>" [--same-build]
//	sudo docker exec kyc-worker ops-hold replay --signature '<signature>' --by <name> --why "<the fix>"
//	sudo docker exec kyc-worker ops-hold release <job id> --to-person --by <name> --why "<reason>"
//	sudo docker exec kyc-worker ops-hold breaker-status
//	sudo docker exec kyc-worker ops-hold breaker-clear --by <name> --why "<the fix>"
//
// A replay reads CDC's home first and never submits twice (D9); kyc-worker finishes it within
// a minute. Every change goes to the ops audit with --by and --why. It runs no migration (F28),
// prints no CNIC, name or answer, and masks digits and emails in error texts. --json prints the
// same as the internal routes answer (/v1/internal/kyc/ops/*).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/opshold"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

const usage = `ops-hold: submissions held for pyPSX (docs/OPS_HOLD.md)

  ops-hold list [--json]
  ops-hold show <job> [--json]
  ops-hold replay <job> --by <name> --why "<the fix>" [--same-build]
  ops-hold replay --signature '<signature>' --by <name> --why "<the fix>" [--same-build]
  ops-hold release <job> --to-person --by <name> --why "<reason>"
  ops-hold breaker-status [--json]
  ops-hold breaker-clear --by <name> --why "<the fix>"
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "ops-hold: DATABASE_URL is not set (run it inside kyc-worker)")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pg, err := store.OpenPostgres(ctx, dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ops-hold: the database could not be opened") // the error may name the DSN
		os.Exit(1)
	}
	defer pg.Close()
	if err := run(ctx, pg, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ops-hold:", err)
		os.Exit(1)
	}
}

// run is the tool without the process: the command line against a store, to out.
func run(ctx context.Context, st store.Store, args []string, out io.Writer) error {
	cmd, rest := args[0], args[1:]
	job := ""
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		job, rest = rest[0], rest[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	by := fs.String("by", "", "who you are (goes to the audit)")
	why := fs.String("why", "", "why (goes to the audit)")
	asJSON := fs.Bool("json", false, "print JSON")
	sameBuild := fs.Bool("same-build", false, "replay on the build the job was held on (say why)")
	toPerson := fs.Bool("to-person", false, "release: hand the job back to the person as a failure")
	signature := fs.String("signature", "", "replay every job held now with this signature")
	if err := fs.Parse(rest); err != nil {
		return fmt.Errorf("%v\n%s", err, usage)
	}
	if job == "" && fs.NArg() > 0 {
		job = fs.Arg(0)
	}
	svc := opshold.Service{Store: st}
	switch cmd {
	case "list":
		list, err := svc.List(ctx)
		if err != nil {
			return err
		}
		b, _ := opshold.Breaker(ctx, st)
		if *asJSON {
			return printJSON(out, map[string]any{"holds": list, "breaker": b})
		}
		printBreakerLine(out, b)
		if len(list) == 0 {
			fmt.Fprintln(out, "No submission is held for pyPSX.")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "JOB\tAPPLICATION\tPARTNER\tFAULT\tPAGE\tFIELD\tAGE\tTRIES\tNEXT\tERROR")
		for _, h := range list {
			next := "-"
			switch {
			case h.ReplayRequestedAt != nil:
				next = "replay asked (" + h.ReplayBy + ")"
			case h.RetryAt != nil:
				next = "auto retry " + h.RetryAt.UTC().Format("15:04") + " UTC"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", h.JobID, short(h.ApplicationID), h.Tenant, h.Fault,
				dash(h.Page), dash(h.Field), h.Age, h.Attempts, next, clip(h.Reason, 90))
		}
		return tw.Flush()
	case "show":
		if job == "" {
			return errors.New("show needs a job id")
		}
		v, audit, err := svc.Show(ctx, job)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out, map[string]any{"hold": v, "audit": audit})
		}
		fmt.Fprintf(out, "job %s (%s), application %s, partner %s, broker %s\n", v.JobID, v.Status, v.ApplicationID, v.Tenant, dash(v.BrokerCode))
		fmt.Fprintf(out, "fault %s, signature %s, page %s, field %s\n", v.Fault, v.Signature, dash(v.Page), dash(v.Field))
		fmt.Fprintf(out, "held %s UTC (%s ago), tries %d, build %s\n", v.HeldAt.UTC().Format("2006-01-02 15:04"), v.Age, v.Attempts, dash(v.Build))
		if v.RetryAt != nil {
			fmt.Fprintf(out, "next automatic try %s UTC\n", v.RetryAt.UTC().Format("2006-01-02 15:04"))
		}
		if v.ReplayRequestedAt != nil {
			fmt.Fprintf(out, "replay asked %s UTC by %s: %s (CDC read: job %s)\n", v.ReplayRequestedAt.UTC().Format("2006-01-02 15:04"), v.ReplayBy, v.ReplayNote, v.ReplayCheckJob)
		}
		fmt.Fprintf(out, "error: %s\n\naudit (newest first):\n", dash(v.Reason))
		for _, a := range audit {
			fmt.Fprintf(out, "  %s  %-20s %-12s %s%s\n", a.At.UTC().Format("2006-01-02 15:04:05"), a.Action, dash(a.Operator), a.Note, cont(a.ContinuationJobID))
		}
		return nil
	case "replay":
		if *signature != "" {
			res, err := svc.ReplaySignature(ctx, *signature, *by, *why, *sameBuild)
			for _, r := range res {
				fmt.Fprintf(out, "replay asked: job %s (CDC's home read first: job %s)\n", r.JobID, r.CheckJobID)
			}
			if err == nil && len(res) == 0 {
				fmt.Fprintln(out, "No held job with that signature is waiting for a replay.")
			}
			return err
		}
		if job == "" {
			return errors.New("replay needs a job id or --signature")
		}
		r, err := svc.Replay(ctx, job, *by, *why, *sameBuild)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "replay asked: job %s. CDC's home is read first (job %s); kyc-worker then sends it again or closes it within a minute. Follow it: ops-hold show %s\n", r.JobID, r.CheckJobID, r.JobID)
		return nil
	case "release":
		if job == "" || !*toPerson {
			return errors.New("release needs a job id and --to-person (it hands the job back to the person as a failure)")
		}
		if err := svc.Release(ctx, job, *by, *why); err != nil {
			return err
		}
		fmt.Fprintf(out, "released: job %s failed to the person (\"not sent: submit again\"; the partner gets action_required)\n", job)
		return nil
	case "breaker-status":
		b, err := opshold.Breaker(ctx, st)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out, b)
		}
		printBreakerLine(out, b)
		return nil
	case "breaker-clear":
		b, err := svc.ClearBreaker(ctx, *by, *why)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "breaker cleared by %s at %s UTC: the submission lane claims again. Replay the held jobs: ops-hold replay --signature '%s' --by %s --why \"%s\"\n",
			b.ClearedBy, b.ClearedAt.UTC().Format("2006-01-02 15:04"), b.Signature, b.ClearedBy, b.ClearNote)
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, usage)
}

func printBreakerLine(out io.Writer, b opshold.BreakerState) {
	if b.Tripped {
		fmt.Fprintf(out, "BREAKER TRIPPED %s UTC on %s: the submission lane claims nothing (other lanes run). %d later hold(s) folded into it. Clear after the fix: ops-hold breaker-clear --by <name> --why \"<the fix>\"\n\n",
			b.TrippedAt.UTC().Format("2006-01-02 15:04"), b.Signature, b.Suppressed)
		return
	}
	fmt.Fprintln(out, "Breaker: not tripped (the submission lane runs).")
}

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cont(id string) string {
	if id == "" {
		return ""
	}
	return " -> job " + id
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
