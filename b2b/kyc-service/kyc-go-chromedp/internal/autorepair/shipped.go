package autorepair

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// ReleaseShipped makes the CDC map shipped with this build active, with the
// agent's released fixes on top, at worker start.
//
// Why (2026-11-08): the deploy of 2026-11-07 stored the new map (pages 71, 72,
// 146, the religion question) but kept the old one active; only cdcmap-release
// activates a map, and the runbook did not run it. The 04:00 walk then read
// those pages as new and the agents held them for the owner, on every test
// account, in pairs. Now no deploy needs a person for this.
//
//  1. The candidate is the shipped map plus every fix the agent released since
//     (each op applied again; one already in the code is skipped). An agent
//     fix is never lost by a deploy.
//  2. Every page the candidate changes against the active map is compared with
//     CDC's latest readings of it (per account type). A reading may not differ
//     from the candidate in any way it did not already differ from the active
//     map. A page with no reading may only add (cdcmap.AdditiveOnly), or be new.
//  3. Open changes on pages whose latest readings now match the candidate are
//     resolved; the rest carry over to the new version (store.ReleaseCDCRepair).
//
// It never contacts CDC. It returns what it did, for the log and the owner.
func ReleaseShipped(ctx context.Context, st Store, shipped *cdcmap.Snapshot) (string, error) {
	if st == nil || shipped == nil {
		return "", errors.New("shipped map release needs the store and the map")
	}
	active, _, err := st.ActiveCDCRelease(ctx)
	if err != nil {
		return "", err
	}
	if active == shipped.Version() {
		return "", nil
	}
	current, err := st.LoadCDCMap(ctx, active)
	if err != nil {
		return "", fmt.Errorf("active map %.12s: %w", active, err)
	}
	candidate, carried := shipped, 0
	repairs, err := st.ListCDCRepairs(ctx, 500)
	if err != nil {
		return "", err
	}
	sort.Slice(repairs, func(i, j int) bool {
		a, b := repairs[i].ReleasedAt, repairs[j].ReleasedAt
		return a != nil && b != nil && a.Before(*b)
	})
	for _, rep := range repairs {
		if rep.Status != store.RepairReleased || len(rep.Patch) == 0 {
			continue
		}
		var p cdcmap.Patch
		if json.Unmarshal(rep.Patch, &p) != nil {
			continue
		}
		for _, op := range p.Ops {
			next, _, err := cdcmap.Apply(candidate, cdcmap.Patch{Base: candidate.Version(), Ops: []cdcmap.Op{op}})
			if err == nil {
				candidate = next
				carried++
			}
		}
	}
	if candidate.Version() == active {
		return "", nil
	}
	mapFor := func(v string) *cdcmap.Snapshot {
		s, err := st.LoadCDCMap(ctx, v)
		if err != nil {
			return nil
		}
		return s
	}
	var changed, fixed []string
	open := map[string]bool{}
	if events, err := st.OpenCDCChanges(ctx); err == nil {
		for _, e := range events {
			open[e.Page] = true
		}
	}
	ids := map[string]bool{}
	for _, id := range candidate.PageIDs() {
		ids[id] = true
	}
	for _, id := range current.PageIDs() {
		ids[id] = true
	}
	pages := make([]string, 0, len(ids))
	for id := range ids {
		pages = append(pages, id)
	}
	sort.Strings(pages)
	verify := func(ctx context.Context, s *cdcmap.Snapshot) error {
		changed, fixed = nil, nil
		for _, id := range pages {
			before, inOld := current.Page(id)
			after, inNew := s.Page(id)
			differs := inOld != inNew || !reflect.DeepEqual(before, after)
			if !differs && !open[id] {
				continue
			}
			if differs {
				changed = append(changed, id)
			}
			readings, err := st.LatestCDCObservations(ctx, id, 20)
			if err != nil {
				return err
			}
			latest := map[string]cdcmap.Observation{} // per account type, newest first
			for _, o := range readings {
				// Not a submitted application's read-only drawing: it would stand in
				// for the editable page's newest reading (known-issues #465).
				if _, seen := latest[o.AccountType]; o.Complete && !seen && !o.Submitted {
					latest[o.AccountType] = o
				}
			}
			if len(latest) == 0 {
				if differs && inOld && inNew && !cdcmap.AdditiveOnly(before, after) {
					return fmt.Errorf("page %s changes and CDC has no recorded reading of it", id)
				}
				continue
			}
			matches := true
			for _, o := range latest {
				was, _ := cdcmap.Detect(current, retarget(o, mapFor(o.Version), current))
				now, err := cdcmap.Detect(s, retarget(o, mapFor(o.Version), s))
				if err != nil {
					return fmt.Errorf("page %s: %w", id, err)
				}
				known := map[cdcmap.Change]bool{}
				for _, c := range was {
					known[c] = true
				}
				for _, c := range now {
					if !known[c] {
						return fmt.Errorf("page %s: CDC's latest reading differs from the new map (%s %s) where it did not differ from the active one", id, c.Kind, c.Control)
					}
				}
				matches = matches && len(now) == 0
			}
			if matches && open[id] {
				fixed = append(fixed, id)
			}
		}
		return nil
	}
	if err := verify(ctx, candidate); err != nil {
		return "", fmt.Errorf("the shipped map %.12s was not released, %.12s stays active: %w", candidate.Version(), active, err)
	}
	if err := st.SaveProvenCDCMap(ctx, candidate, verify); err != nil {
		return "", err
	}
	if err := st.ReleaseCDCRepair(ctx, active, candidate, fixed); err != nil {
		return "", err
	}
	return fmt.Sprintf("released the shipped CDC map: %.12s -> %.12s (%d agent fix op(s) kept); pages changed: %s; open changes resolved on: %s",
		active, candidate.Version(), carried, strings.Join(changed, ", "), strings.Join(fixed, ", ")), nil
}
