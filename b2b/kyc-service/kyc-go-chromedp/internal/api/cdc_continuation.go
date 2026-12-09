package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Keep the existing polling URL usable after a CDC hold. Only successors bound
// to this exact tenant/application/job may be followed; ordinary coalescing keeps
// its existing SUPERSEDED semantics.
func (s *Server) cdcContinuation(ctx context.Context, j store.Job) (store.Job, error) {
	original := j.ID
	seen := map[string]bool{}
	for hops := 0; hops < 32; hops++ {
		if j.Status != store.JobSuperseded {
			j.ID = original
			return j, nil
		}
		var result struct {
			Next string `json:"next"`
			Job  string `json:"continuation_job_id"`
		}
		if json.Unmarshal([]byte(j.Result), &result) != nil || result.Job == "" || result.Next != "continuing" {
			j.ID = original
			return j, nil
		}
		if seen[result.Job] {
			return store.Job{}, errors.New("CDC continuation cycle")
		}
		seen[result.Job] = true
		next, err := s.st.GetJob(ctx, j.Tenant, j.ApplicationID, result.Job)
		if err != nil {
			return store.Job{}, err
		}
		if next.CDCContinuationOf != j.ID {
			return store.Job{}, errors.New("invalid CDC continuation")
		}
		j = next
	}
	return store.Job{}, errors.New("CDC continuation limit exceeded")
}
