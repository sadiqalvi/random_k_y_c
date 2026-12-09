package api

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The journey's parity (rehearsal of 2026-12-03 on 162bccff, next:resume->personal). The
// worker writes CDC's truth, then finishes its job: in between, Evaluate has the new truth
// and the old path still routes by the job before. Both are right, a moment apart.
//
// So an unexplained difference seen while a job of the application runs, or while its
// records change, is compared again, with fresh answers, once nothing moves. Nothing is
// dropped: what is logged is the settled comparison, and one that does not settle in
// paritySettle is logged as it is, unexplained. While it waits a "parity-held" line is
// there without its "parity-settled" line; scripts/rehearse.sh fails on one left over.

var (
	paritySettle = 90 * time.Second
	parityEvery  = 500 * time.Millisecond
)

func (s *Server) journeyParity(ctx context.Context, a store.Application, out map[string]any) {
	if !stateParityOn() {
		return
	}
	first := s.safeCompare(ctx, a, out)
	if !first.ok {
		return
	}
	if first.unknown == 0 {
		first.log(a.ID, "journey")
		return
	}
	// The answer was built a moment ago: is the difference still there, with nothing moving?
	if c, settled := s.compareSettled(ctx, a); settled {
		c.log(a.ID, "journey")
		return
	}
	if _, waiting := s.parityHeld.LoadOrStore(a.ID, true); waiting {
		return // its comparison is on the way
	}
	log.Printf("[state] parity-held application=%s: a job runs or the records move", a.ID)
	bg := context.WithoutCancel(ctx)
	go func() {
		defer s.parityHeld.Delete(a.ID)
		defer func() {
			if r := recover(); r != nil { // no "parity-settled" line: the rehearsal fails on it
				log.Printf("[state] held comparison application=%s panicked: %v", a.ID, r)
			}
		}()
		wait, cancel := context.WithTimeout(bg, paritySettle+30*time.Second)
		defer cancel()
		last := first
		for end := time.Now().Add(paritySettle); time.Now().Before(end); {
			time.Sleep(parityEvery)
			c, settled := s.compareSettled(wait, a)
			if c.ok {
				last = c
			}
			if settled {
				break
			}
		}
		last.log(a.ID, "journey")
		s.parityHeld.Delete(a.ID)
		log.Printf("[state] parity-settled application=%s", a.ID)
	}()
}

// compareSettled builds the old answer again and compares it. settled: no job of the
// application runs, and its records were the same before and after.
func (s *Server) compareSettled(ctx context.Context, a store.Application) (parityResult, bool) {
	before, active, err := s.parityMark(ctx, a)
	if err != nil {
		return parityResult{}, false
	}
	app, err := s.st.GetApplication(ctx, a.Tenant, a.ID)
	if err != nil {
		return parityResult{}, false
	}
	out, err := s.journeyFor(ctx, a.Tenant, app)
	if err != nil {
		return parityResult{}, false
	}
	c := s.safeCompare(ctx, app, out)
	after, activeNow, err := s.parityMark(ctx, a)
	return c, c.ok && err == nil && !active && !activeNow && before == after
}

// parityMark is what both answers are built from, as one string, and whether a job runs.
func (s *Server) parityMark(ctx context.Context, a store.Application) (string, bool, error) {
	app, err := s.st.GetApplication(ctx, a.Tenant, a.ID)
	if err != nil {
		return "", false, err
	}
	jobs, err := s.st.ListJobs(ctx, a.Tenant, a.ID)
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%v|%v", app.CurrentPage, app.Status, app.CredentialLinkedAt, app.AccountType)
	if ss, ok := s.st.(store.ApplicationStates); ok {
		if row, err := ss.GetApplicationState(ctx, a.Tenant, a.ID); err == nil {
			fmt.Fprintf(&b, "|%d", row.StateVersion)
		}
	}
	active := false
	for _, j := range jobs {
		active = active || activeJob(j.Status)
		fmt.Fprintf(&b, "|%s %s %d", j.ID, j.Status, j.UpdatedAt.UnixNano())
	}
	return b.String(), active, nil
}

// safeCompare: the shadow never breaks an answer.
func (s *Server) safeCompare(ctx context.Context, a store.Application, out map[string]any) (c parityResult) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[state] parity application=%s source=journey panicked: %v", a.ID, r)
			c = parityResult{}
		}
	}()
	return s.compareParity(ctx, a, "journey", out, nil)
}
