package steps

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Resume reads home, decides the furthest open page, and returns discrepancies +
// application-row status (Wave 3 / flow/resume.py ResumeNavigator.resume).
type resumePayload struct {
	Password    string `json:"password"`
	PreferPage  string `json:"prefer_page,omitempty"`
	PreferPage2 string `json:"prefer,omitempty"`
}

// Resume returns the resume/hub-read handler.
func Resume(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p resumePayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.PreferPage == "" {
			p.PreferPage = p.PreferPage2
		}
		if p.Password == "" {
			return worker.Terminal("resume: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("resume: application not found")
		}
		sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("resume: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()

		homeURL := cgp.HomePath
		if instance != "" {
			homeURL += "?session=" + instance
		}
		html, err := cgp.MapGet(ctx, sess, homeURL)
		if err != nil {
			return classify(err)
		}
		state, err := cgp.ParseHome(html, instance)
		if err != nil {
			return classify(err)
		}
		// What CDC already has for this person decides the pages (2026-10-29: a
		// signed-in account with a submitted profile and CDC corrections, and a
		// Normal account, were both walked through the form from its start).
		recordCDC(ctx, st, job.Tenant, job.ApplicationID, state)
		log.Printf("[resume %s] home: %s", job.ApplicationID, homeShape(state))
		// opened_here: CDC shows an approved account ("Account Opened") with this
		// broker; approved: with any broker (2026-10-29: an account opened with
		// Alpha in August was walked to the form, as approved is not "submitted").
		openedHere, approved := false, false
		for _, a := range brokerHome(state, app).Applications {
			openedHere = openedHere || a.IsApproved()
		}
		for _, a := range state.Applications {
			approved = approved || a.IsApproved()
		}
		_, _ = st.MergeAndStorePortalFacts(ctx, job.Tenant, job.ApplicationID, map[string]any{"cdc_profile": map[string]any{
			"account_type": state.AccountType, "submitted": state.HasSubmittedApplication(),
			"corrections": state.HasDiscrepancy() || anyTBR(state), "opened_here": openedHere && app.BrokerCode != "", "approved": approved,
			// #510 (Phase B1): another broker's application, pending or opened, and none
			// with this one (otherBroker); "" otherwise.
			"elsewhere": otherBroker(state, app),
			"read_at":   time.Now().UTC().Format(time.RFC3339),
		}})
		// Only this broker's submitted application marks this one submitted (#510, Phase
		// B1): another broker's pending row is not this application's submission.
		if brokerHome(state, app).HasSubmittedApplication() && app.Status == string(ledger.InProgress) {
			_, _ = st.TransitionStatus(ctx, job.Tenant, job.ApplicationID, ledger.Submitted)
		}
		target, err := cgp.DecideResume(state, p.PreferPage)
		if err != nil {
			return classify(err)
		}
		apps := make([]map[string]any, 0, len(state.Applications))
		for _, a := range state.Applications {
			apps = append(apps, map[string]any{
				"tran_id": a.TranID, "element_id": a.ElementID, "element_name": a.ElementName,
				"status": a.Status, "status_date": a.StatusDate, "account_number": a.AccountNumber,
				"remarks": a.Remarks, "action_url": a.ActionURL,
				"is_submitted": a.IsSubmitted(), "is_approved": a.IsApproved(), "is_tbr": a.IsTBR(),
			})
		}
		result, _ := json.Marshal(map[string]any{
			"ok": true, "sub_step": "resume",
			"resume_page": target, "resume_url": state.Links[target],
			"furthest_open_page": state.FurthestOpenPage(),
			"instance":           state.Instance, "uin": state.UIN,
			"links": state.Links, "applications": apps,
			"profile_drafts":            state.ProfileDrafts,
			"discrepancy_check":         state.DiscrepancyCheck,
			"discrepancies":             state.Discrepancies,
			"has_discrepancy":           state.HasDiscrepancy(),
			"has_submitted_application": state.HasSubmittedApplication(),
			"has_draft_profile":         state.HasDraftProfile(),
			"account_type":              state.AccountType,
		})
		setJobResult(ctx, st, job.ID, string(result))
		return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "resume:"+target)
	}
}

// preferInstance picks the APEX `session` instance to address pages with: the live
// window's own (it is what the browser's cookie belongs to) over one echoed back by
// the client, which goes stale whenever the window is re-logged-in. Python always
// used the live window's state.instance.
func preferInstance(live, fromPayload string) string {
	if live != "" {
		return live
	}
	return fromPayload
}

// openWarm leases the applicant's warm session (exclusive for the rest of the job;
// defer the returned release). Providers without a warm window fall back to Open.
func openWarm(ctx context.Context, prov IdentitySessionProvider, cnic, password string) (cgp.IdentitySession, string, func(), error) {
	if wp, ok := prov.(WarmSessionProvider); ok {
		return wp.GetOrOpen(ctx, cnic, password)
	}
	sess, release, err := prov.Open(ctx, cnic, password)
	return sess, "", release, err
}

// HomeLane is the home-hub read lane (resume point, discrepancies, applications).
func HomeLane(d Deps) worker.Lane {
	return worker.Lane{
		Name: "home-resume", Page: "home (resume / discrepancies)",
		Handlers:   map[string]worker.Handler{"resume": Resume(d.Identity, d.Store)},
		Workers:    2,
		JobTimeout: formLaneTimeout,
	}
}
