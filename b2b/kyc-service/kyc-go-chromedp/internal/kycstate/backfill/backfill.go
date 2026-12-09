// Package backfill seeds the canonical state for applications made before
// migration 0027 (KYC overhaul 2.5). It never contacts CDC and never writes
// cdc_truth: a row starts empty and only kyc-worker fills it, from a CDC read. It
// adds the state row (with the type on record) and a first proof for each file
// saved before 0027, its digest read from the sealed bytes. Run twice, the second
// run changes nothing.
package backfill

import (
	"context"
	"errors"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Report counts what one run did (or, dry, would do). No identifiers are in it.
type Report struct {
	Candidates int  `json:"candidates"`
	Rows       int  `json:"rows_created"`
	Proofs     int  `json:"proofs_added"`
	Unreadable int  `json:"documents_unreadable"` // sealed bytes that could not be opened (no vault key)
	DryRun     bool `json:"dry_run"`
	MoreToDo   bool `json:"more_to_do"` // the limit was reached
	Errors     int  `json:"errors"`
}

// Run seeds up to limit applications. dry counts and writes nothing.
func Run(ctx context.Context, st store.Store, limit int, dry bool) (Report, error) {
	ss, ok := st.(store.ApplicationStates)
	if !ok {
		return Report{}, errors.New("this store keeps no canonical state")
	}
	apps, err := ss.BackfillCandidates(ctx, limit)
	if err != nil {
		return Report{}, err
	}
	r := Report{Candidates: len(apps), DryRun: dry, MoreToDo: limit > 0 && len(apps) == limit}
	for _, a := range apps {
		if _, err := ss.GetApplicationState(ctx, a.Tenant, a.ID); errors.Is(err, store.ErrNotFound) {
			if dry {
				r.Rows++
			} else if created, err := ss.EnsureApplicationState(ctx, a.Tenant, a.ID, a.AccountType, store.ActorBackfill); err != nil {
				r.Errors++
			} else if created {
				r.Rows++
			}
		}
		have := map[string]bool{}
		if proofs, err := ss.ListDocumentProofs(ctx, a.Tenant, a.ID, true); err == nil {
			for _, p := range proofs {
				have[p.Kind] = true
			}
		}
		docs, err := st.ListDraftDocuments(ctx, a.Tenant, a.ID, false)
		if err != nil {
			r.Errors++
			continue
		}
		var todo []store.DraftDocument
		for _, d := range docs {
			if !have[d.Kind] {
				todo = append(todo, d)
			}
		}
		if len(todo) == 0 {
			continue
		}
		if dry {
			r.Proofs += len(todo)
			continue
		}
		// The digest needs the file: read once with its data (opened with the vault
		// key). Unreadable bytes still get a proof, without a digest.
		digests := map[string]string{}
		if full, err := st.ListDraftDocuments(ctx, a.Tenant, a.ID, true); err == nil {
			for _, f := range full {
				digests[f.Kind] = store.FileDigest(f.Data)
			}
		} else {
			r.Unreadable += len(todo)
		}
		for _, d := range todo {
			added, err := ss.BackfillDocumentProof(ctx, a.Tenant, a.ID, d, digests[d.Kind], nil)
			if err != nil {
				r.Errors++
			} else if added {
				r.Proofs++
			}
		}
	}
	return r, nil
}
