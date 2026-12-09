package contracts

import (
	"sort"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// ProofItemMissing is the nightly walk's finding for an item a proof reads that a
// complete reading of its sub-step did not draw (kyc-nightly-runs.md gap 1,
// overhaul 1.9). It holds nobody and wakes no repair agent: it is in the account's
// night on the admin page and in the worker's log. A page can match the map and
// still lose the flag that says a step worked (P50_RAAST_CHECK renamed, say).
const ProofItemMissing = "proof_item_missing"

// ExpectedItems are the items the contracts read on page's sub-step step for an
// account type: each item_value check's item and its hard-failure items.
func (s *Set) ExpectedItems(page, step, account string) []string {
	account = AccountOf(account)
	seen := map[string]bool{}
	for _, id := range s.Pages() {
		for _, a := range s.files[id].Actions {
			p, ok := a.Proof[account]
			if !ok {
				continue
			}
			for _, c := range p.AllOf {
				if c.Mode != ModeItemValue || c.ReadPage != page || c.ReadStep != step {
					continue
				}
				seen[c.Item] = true
				for _, it := range c.HardFailureItems {
					seen[it] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for it := range seen {
		out = append(out, it)
	}
	sort.Strings(out)
	return out
}

// MissingProofItems lists the expected items a walk reading did not draw. Only a
// complete first render counts; a submitted application's reading (drawn
// read-only, ERRATA D2) and a render after a refused press say nothing.
func (s *Set) MissingProofItems(o cdcmap.Observation) []string {
	if !o.Complete || o.Submitted || o.After != "" || o.Step == "" {
		return nil
	}
	drawn := map[string]bool{}
	for _, c := range o.Controls {
		drawn[c.ID] = true
	}
	var out []string
	for _, it := range s.ExpectedItems(o.Page, o.Step, o.AccountType) {
		if !drawn[it] {
			out = append(out, it)
		}
	}
	return out
}
