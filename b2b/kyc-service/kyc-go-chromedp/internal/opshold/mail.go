package opshold

import (
	"fmt"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The team's emails. No CNIC, name, answer, email address or CDC text: ids, fixed words,
// pyPSX's question keys, and the job's own error with digits and emails masked (Mask).

// cli is how the emails name the commands (DEPLOY_SINGAPORE.md, "Held submissions").
const cli = "sudo docker exec kyc-worker ops-hold"

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func holdLine(b *strings.Builder, h store.OpsHold, now time.Time) {
	fmt.Fprintf(b, "- job %s, application %s (partner %s, broker %s)\n", h.JobID, short(h.ApplicationID), h.Tenant, h.BrokerCode)
	fmt.Fprintf(b, "  fault %s at %s%s, held %s ago (since %s UTC), try %d\n", h.Fault, firstNonEmpty(h.Page, "submission"),
		fieldPart(h.Field), now.Sub(h.HeldAt).Round(time.Minute), h.HeldAt.UTC().Format("2006-01-02 15:04"), h.Attempts)
	if h.RetryAt != nil {
		fmt.Fprintf(b, "  next automatic try %s UTC (CDC did not answer; tried every 30 minutes for 24 hours)\n", h.RetryAt.UTC().Format("2006-01-02 15:04"))
	}
	if r := strings.TrimSpace(Mask(h.Reason)); r != "" {
		if len(r) > 300 {
			r = r[:300] + "..."
		}
		fmt.Fprintf(b, "  error: %s\n", r)
	}
}

func fieldPart(f string) string {
	if f == "" {
		return ""
	}
	return ", question " + f
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

const calm = "The person and the partner see \"Sending to CDC\" (status submitting). No rejection, failure or action-required webhook was sent, and nothing went to the partner's error log.\n"

func holdMail(h store.OpsHold, now time.Time) (string, string) {
	subject := fmt.Sprintf("pyPSX KYC: submission held for pyPSX (%s, %s)", short(h.ApplicationID), h.Fault)
	var b strings.Builder
	b.WriteString("A submission stopped for a reason that is pyPSX's to fix, so it is held instead of failing.\n\n")
	holdLine(&b, h, now)
	b.WriteString("\n" + calm)
	b.WriteString("\nWhat to do:\n")
	fmt.Fprintf(&b, "1. Look: %s show %s\n", cli, h.JobID)
	b.WriteString("2. Fix the cause (code, CDC map or worker) and deploy it.\n")
	fmt.Fprintf(&b, "3. Replay: %s replay %s --by <your name> --why \"<the fix>\"\n", cli, h.JobID)
	b.WriteString("   It reads CDC's home first and never submits twice.\n")
	fmt.Fprintf(&b, "If the person must act after all: %s release %s --to-person --by <your name> --why \"<reason>\"\n", cli, h.JobID)
	b.WriteString("\nReminder after 4 hours; escalation after 24 hours and every day after. A hold is never handed back to the person by itself.\n")
	return subject, b.String()
}

func breakerMail(s BreakerState, list []store.OpsHold, now time.Time) (string, string) {
	subject := fmt.Sprintf("pyPSX KYC: submissions paused (%d holds of %s in %d minutes)", len(s.Jobs), s.Signature, int(BreakerWindow/time.Minute))
	var b strings.Builder
	fmt.Fprintf(&b, "%d or more submissions were held for the same cause within %d minutes, so kyc-worker's submission lane is paused: it sends nothing to CDC until a person clears it. Every other lane (status scans, sign-in, identity, sign-up, the form pages) keeps running.\n\n",
		BreakerCount, int(BreakerWindow/time.Minute))
	fmt.Fprintf(&b, "Signature: %s\nTripped: %s UTC\n\nHeld now:\n", s.Signature, s.TrippedAt.UTC().Format("2006-01-02 15:04"))
	for _, h := range list {
		holdLine(&b, h, now)
	}
	b.WriteString("\n" + calm)
	b.WriteString("Submissions queued while paused also read as being sent; they run once the lane is cleared. Further holds are not emailed one by one while it stays paused: they are in the list, and in the 4-hour reminder.\n")
	b.WriteString("\nOnce the fix is live:\n")
	fmt.Fprintf(&b, "1. %s breaker-status\n", cli)
	fmt.Fprintf(&b, "2. %s breaker-clear --by <your name> --why \"<the fix>\"\n", cli)
	fmt.Fprintf(&b, "3. %s replay --signature '%s' --by <your name> --why \"<the fix>\"\n", cli, s.Signature)
	return subject, b.String()
}

func digestMail(list []store.OpsHold, now time.Time, escalation bool) (string, string) {
	subject := fmt.Sprintf("pyPSX KYC: %d held submission(s) waiting over 4 hours", len(list))
	head := "These submissions have been held for pyPSX for over 4 hours:\n\n"
	if escalation {
		subject = fmt.Sprintf("pyPSX KYC: ESCALATION, %d held submission(s) waiting over 24 hours", len(list))
		head = "These submissions have been held for pyPSX for over 24 hours. This email comes again every 24 hours while they stay held; pyPSX never hands a hold back to the person by itself.\n\n"
	}
	var b strings.Builder
	b.WriteString(head)
	for _, h := range list {
		holdLine(&b, h, now)
	}
	b.WriteString("\n" + calm)
	fmt.Fprintf(&b, "\nList: %s list\nReplay after the fix: %s replay <job> --by <your name> --why \"<the fix>\"\nHand back to the person: %s release <job> --to-person --by <your name> --why \"<reason>\"\n", cli, cli, cli)
	return subject, b.String()
}

func replayCheckMail(h store.OpsHold, check store.Job) (string, string) {
	subject := fmt.Sprintf("pyPSX KYC: replay of %s stopped, CDC's home not read", short(h.ApplicationID))
	var b strings.Builder
	fmt.Fprintf(&b, "The replay %s asked for reads CDC's home first. That read did not finish (job %s, %s), so nothing was sent and the submission is still held.\n\n",
		firstNonEmpty(h.ReplayBy, "someone"), check.ID, check.Status)
	if e := strings.TrimSpace(Mask(check.LastError)); e != "" {
		fmt.Fprintf(&b, "Error: %s\n\n", e)
	}
	fmt.Fprintf(&b, "Try again: %s replay %s --by <your name> --why \"<the fix>\"\n", cli, h.JobID)
	return subject, b.String()
}

func outageMail(j store.Job, w WorkerState, now time.Time) (string, string) {
	subject := "pyPSX KYC: submissions waiting, no live worker"
	var b strings.Builder
	fmt.Fprintf(&b, "A submission has waited %s for a worker (job %s, application %s, waiting since %s UTC), and kyc-worker's heartbeat is ",
		now.Sub(j.AvailableAt).Round(time.Minute), j.ID, short(j.ApplicationID), j.AvailableAt.UTC().Format("2006-01-02 15:04"))
	if w.BeatAt.IsZero() {
		b.WriteString("missing.\n")
	} else {
		fmt.Fprintf(&b, "%s old (last %s UTC).\n", now.Sub(w.BeatAt).Round(time.Second), w.BeatAt.UTC().Format("2006-01-02 15:04:05"))
	}
	b.WriteString("\nThe person and the partner see \"Sending to CDC\"; nothing failed. Check kyc-worker: sudo docker ps --filter name=kyc-worker; sudo docker logs --tail 50 kyc-worker\n")
	b.WriteString("This is told once per outage; another email says when submissions move again.\n")
	return subject, b.String()
}

func recoveredMail(s watchdogState, now time.Time) (string, string) {
	return "pyPSX KYC: worker back, submissions moving again",
		fmt.Sprintf("kyc-worker is live again and no submission has waited %d minutes or more. The outage was told at %s UTC (waiting since %s UTC); it is over at %s UTC.\n",
			int(WatchdogAfter/time.Minute), s.AlertedAt.UTC().Format("2006-01-02 15:04"), s.Since.UTC().Format("2006-01-02 15:04"), now.UTC().Format("2006-01-02 15:04"))
}
