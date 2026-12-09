package journey

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"strings"
)

var ErrMappingRequired = errors.New("portal requirements changed; additional answers or uploads need an approved mapping before submission")

// ErrUnanswered: a personal question on a page the agent mapped (AgentQuestions)
// has no answer yet. Owner, 2026-11-08: such a question is brought to the
// applicant; the application is not sent to CDC without it.
var ErrUnanswered = errors.New("answer the other questions first")

// Gate is shared by named API submit and the worker, so generic/old queued jobs
// cannot silently bypass new requirements. Removed or satisfied fields do not
// leave permanent blockers merely because an older answer is retained in draft.
func Gate(ctx context.Context, st store.Store, tenant, id string) error {
	jobs, e := st.ListJobs(ctx, tenant, id)
	if e != nil {
		return e
	}
	store.NewestJobs(jobs)
	latest := map[string]Snapshot{}
	for _, job := range jobs {
		if job.Status != store.JobCompleted {
			continue
		}
		var r struct {
			Requirements *Snapshot `json:"requirements"`
		}
		if json.Unmarshal([]byte(job.Result), &r) != nil || r.Requirements == nil {
			continue
		}
		if _, ok := latest[r.Requirements.Source]; !ok {
			latest[r.Requirements.Source] = *r.Requirements
		}
	}
	for _, snapshot := range latest {
		for _, field := range snapshot.Items {
			if field.Review || (field.Required && field.NeedsInput && !field.MappingKnown) {
				return ErrMappingRequired
			}
		}
	}
	draft, e := st.GetDraft(ctx, tenant, id)
	if e != nil && !errors.Is(e, store.ErrNotFound) {
		return e
	}
	// Questions on pages the agent mapped (the map in ctx: the worker's pinned
	// map, or the API's active one). Their mapping is known; each required one
	// must be answered, with the current version of its page's questions.
	for _, snap := range AgentQuestions(cdcmap.FromContext(ctx)) {
		var saved struct {
			Version string            `json:"version"`
			Answers map[string]string `json:"answers"`
		}
		_ = json.Unmarshal(draft.Sections["observed:"+snap.Source], &saved)
		for _, field := range snap.Items {
			if field.Required && (saved.Version != snap.Version || strings.TrimSpace(saved.Answers[field.ID]) == "") {
				return fmt.Errorf("%w: %s", ErrUnanswered, field.Label)
			}
		}
	}
	for name, raw := range draft.Sections {
		if !strings.HasPrefix(name, "observed:") || strings.HasPrefix(name, "observed:agent:") {
			continue
		}
		var saved struct {
			Answers map[string]string `json:"answers"`
		}
		if json.Unmarshal(raw, &saved) != nil {
			return ErrMappingRequired
		}
		snapshot, found := latest[strings.TrimPrefix(name, "observed:")]
		if !found {
			return ErrMappingRequired
		}
		for _, field := range snapshot.Items {
			// A field with a known writer (MappingKnown: the ASN reference, e.g.
			// P52_CURRENT_MAILING_CITY) is sent by its own section, so an old
			// observed answer for it is not a blocker (2026-10-29: a 52.2 answer saved
			// before the form model held every submit here). Unknown fields still are.
			if field.MappingKnown && !field.Review {
				continue
			}
			if _, answered := saved.Answers[field.ID]; answered && (field.NeedsInput || field.Review) {
				return ErrMappingRequired
			}
		}
	}
	return nil
}
