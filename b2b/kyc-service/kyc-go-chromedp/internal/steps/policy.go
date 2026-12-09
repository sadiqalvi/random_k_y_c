package steps

import (
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

func policyPreparer(st store.Store, next func(context.Context, store.Job) (store.Job, error)) func(context.Context, store.Job) (store.Job, error) {
	return func(ctx context.Context, job store.Job) (store.Job, error) {
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return job, err
		}
		if policy.CheckType(app.AccountType) != nil || policy.CheckPayload(job.Payload) != nil {
			return job, worker.Terminal(policy.ErrAccountType.Error())
		}
		if next != nil {
			return next(ctx, job)
		}
		return job, nil
	}
}
