package steps

import (
	"context"
	"encoding/json"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// BrokerTag drives page 62 (flow/broker_tag) — asset class, intermediary, risk answers.
func BrokerTag(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p brokerTagPayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.Password == "" {
			return worker.Terminal("broker_tag: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		// Hosted direct broker jobs share the runner's changed-requirement fence.
		if p.ConsentVersion != "" {
			if e := journey.Gate(ctx, st, job.Tenant, job.ApplicationID); e != nil {
				return worker.Terminal("broker_tag: CDC requirements need approved mapping")
			}
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("broker_tag: application not found")
		}
		if BrokerHeld(app.CNIC) { // a held test identity (hold.go)
			detail := brokerHeldDetail
			if Held(app.CNIC) {
				detail = heldDetail
			}
			setJobResult(ctx, st, job.ID, mustJSON(map[string]any{"ok": false, "sub_step": "broker_tag", "held": true, "detail": detail}))
			return worker.Terminal("broker_tag: " + detail)
		}
		sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("broker_tag: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()

		homeURL := cgp.HomePath
		if instance != "" {
			homeURL += "?session=" + instance
		}
		homeHTML, err := cgp.MapGet(ctx, sess, homeURL)
		if err != nil {
			return classify(err)
		}
		state, err := cgp.ParseHome(homeHTML, instance)
		if err != nil {
			return classify(err)
		}
		answers := p.Answers
		if app.BrokerCode != "" {
			broker, ok := reference.BrokerByCode(app.BrokerCode)
			if !ok {
				return worker.Terminal("broker_tag: broker is not configured")
			}
			if answers.BrokerCode != "" && answers.BrokerCode != broker.Code {
				return worker.Terminal("broker_tag: broker does not match application")
			}
			if answers.IntermediaryCode != "" && answers.IntermediaryCode != broker.IntermediaryID {
				return worker.Terminal("broker_tag: intermediary does not match application")
			}
			answers.BrokerCode = broker.Code
			answers.IntermediaryCode = broker.IntermediaryID
		}
		if answers.AssetClass == "" {
			answers.AssetClass = "SM"
		}
		if answers.IntermediaryCategory == "" {
			answers.IntermediaryCategory = "CS"
		}
		if answers.AccountType == "" {
			answers.AccountType = app.AccountType
		}
		if !p.docsExplicit && !answers.IntermediaryDocsAccepted {
			answers.IntermediaryDocsAccepted = true // Python default
		}
		if !answers.ConsentShareProfile || !answers.TermsAccepted {
			return worker.Terminal("broker_tag: consent and terms_accepted are required")
		}
		if p.ConsentVersion != "" {
			url := state.Links["62"]
			if url == "" {
				return worker.Terminal("CDC has not offered the broker consent page; review required")
			}
			if e := verifyConsentVersion(ctx, sess, url, "62", p.ConsentVersion); e != nil {
				return e
			}
		}
		if _, err := (cgp.BrokerTagFlow{S: sess}).Submit(ctx, app.CNIC, state.Instance, answers); err != nil {
			return classify(err)
		}
		_ = st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "62")
		setJobResult(ctx, st, job.ID, okResult("broker_tag", "broker tagging submitted"))
		return nil
	}
}

type brokerTagPayload struct {
	Password       string               `json:"password"`
	ConsentVersion string               `json:"consent_version,omitempty"`
	Answers        cgp.BrokerTagAnswers `json:"answers"`
	SubStep        string               `json:"sub_step,omitempty"`
	// docsExplicit is set when unmarshalling detects intermediary_docs_accepted.
	docsExplicit bool
}

func (p *brokerTagPayload) UnmarshalJSON(data []byte) error {
	type alias struct {
		ConsentVersion string          `json:"consent_version"`
		Password       string          `json:"password"`
		Answers        json.RawMessage `json:"answers"`
		SubStep        string          `json:"sub_step"`
	}
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	p.Password, p.SubStep = a.Password, a.SubStep
	p.ConsentVersion = a.ConsentVersion
	if len(a.Answers) > 0 {
		_ = json.Unmarshal(a.Answers, &p.Answers)
		var probe map[string]json.RawMessage
		if json.Unmarshal(a.Answers, &probe) == nil {
			if _, ok := probe["intermediary_docs_accepted"]; ok {
				p.docsExplicit = true
			}
		}
	}
	return nil
}

// BrokerTagLane is page 62's lane (broker tagging after submit).
func BrokerTagLane(d Deps) worker.Lane {
	return formLane("page-62-broker-tag", "page 62 (broker tag)", "broker_tag", BrokerTag(d.Identity, d.Store))
}
