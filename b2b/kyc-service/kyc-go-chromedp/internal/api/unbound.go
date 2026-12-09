package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/webhooks"
)

// Option (a), the CNIC typed once (owner, 2026-12-05). A hosted KYC key may leave cnic out of
// POST /v1/kyc/applications: the partner's "Open account" opens pyPSX's page at once and the
// person types the CNIC there, once (it was typed in the partner's app and again on the page,
// ConfirmCNIC). Until then the application is a store.UnboundApplication: kept apart from
// kyc_applications, so no job, custody person, webhook or admin count sees it.
//
// When the CNIC is typed (bindUnbound):
//   - a new person: the application is made with the same id, and everything goes on as for
//     an application made with a CNIC (kyc.application.created comes now, not before);
//   - a person this partner already has an application for at this broker: nothing new is
//     made. The id the partner holds becomes an alias of that application: every partner route
//     under it answers for the resolved one, GET adds resolved_application_id, the page tells
//     an embedding page application_id, and kyc.application.linked is sent for the old id.
//
// What a leaked link can do changes: with the partner's CNIC it needed that CNIC (ConfirmCNIC);
// without one, whoever opens it may type theirs. The link is still one-time, 10 minutes, made
// only by the partner's server, and a known person still needs the email code sent to the
// contact pyPSX holds (custody.Begin). Owner's choice, 2026-12-05.

// unboundStatus is the status of an application waiting for its CNIC.
const unboundStatus = "AWAITING_CNIC"

// externalUserID: the partner's own user id, never a person's details (no @, no spaces).
var externalUserID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

func (s *Server) unboundStore() (store.UnboundStore, bool) {
	us, ok := s.st.(store.UnboundStore)
	return us, ok
}

// unboundView is an application without a CNIC as a partner reads it: the fields an
// application has, a status of its own and no CNIC.
func unboundView(u store.UnboundApplication, external string) map[string]any {
	out := map[string]any{
		"id": u.ID, "cnic": "", "status": unboundStatus, "account_type": u.AccountType,
		"broker_code": u.BrokerCode, "broker_name": u.BrokerName, "scans_today_count": 0,
		"created_at": u.CreatedAt, "updated_at": u.CreatedAt, "expires_at": u.ExpiresAt,
		"cdc_account_exists": false, "cnic_bound": false,
	}
	if u.TradingKeyID != "" {
		out["trading_key_id"], out["trading_key_label"] = u.TradingKeyID, u.TradingKeyLabel
	}
	if external != "" {
		out["external_user_id"] = external
	}
	return out
}

// createUnbound answers POST /v1/kyc/applications without a CNIC. With external_user_id, the
// partner's user already waiting (or resolved) is answered again, 200, as a repeat create
// with a CNIC is.
func (s *Server) createUnbound(w http.ResponseWriter, r *http.Request, p Principal, us store.UnboundStore, broker reference.Broker, wantType, external string) {
	ctx := r.Context()
	if external != "" {
		id, err := us.ExternalUser(ctx, p.Tenant, broker.Code, external)
		if err != nil {
			writeErr(w, 503, "PYPSX-2901", "could not read the user id")
			return
		}
		if id != "" {
			if a, err := s.st.GetApplication(ctx, p.Tenant, id); err == nil {
				writeJSON(w, 200, s.partnerApplication(r, a))
				return
			}
			if u, err := us.GetUnbound(ctx, p.Tenant, id); err == nil {
				if u.ResolvedID == "" {
					writeJSON(w, 200, unboundView(u, external))
					return
				}
				if a, err := s.st.GetApplication(ctx, p.Tenant, u.ResolvedID); err == nil {
					writeJSON(w, 200, withResolved(s.partnerApplication(r, a), u.ID, a.ID))
					return
				}
			}
			// Expired without a CNIC (or gone): a new one below.
		}
	}
	if wantType == "" {
		wantType = policy.AccountType
	}
	u, err := us.CreateUnbound(ctx, store.UnboundApplication{Tenant: p.Tenant, BrokerCode: broker.Code, BrokerName: broker.Name,
		AccountType: wantType, TradingKeyID: p.TradingKeyID, TradingKeyLabel: p.TradingKeyLabel}, store.MaxOpenUnbound)
	if errors.Is(err, store.ErrTooMany) {
		writeJSON(w, 429, map[string]any{"code": "PYPSX-2904", "state": "too_many_unbound",
			"detail": "Too many applications are waiting for a CNIC. Send the CNIC, or wait: one not used for 24 hours is removed."})
		return
	}
	if err != nil {
		writeErr(w, http.StatusConflict, "PYPSX-2301", "could not create application")
		return
	}
	if external != "" {
		if err := us.SetExternalUser(ctx, p.Tenant, broker.Code, external, u.ID); err != nil {
			log.Printf("[unbound] application %s: user id not recorded: %v", u.ID, err)
		}
	}
	writeJSON(w, http.StatusCreated, unboundView(u, external))
}

// withResolved adds resolved_application_id to an application asked for by an older id.
func withResolved(v any, asked, resolved string) any {
	if asked == resolved {
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return v
	}
	m["resolved_application_id"] = resolved
	return m
}

type aliasCtxKey struct{}

// aliasFrom is the id the partner asked for when it was an alias of the route's application.
func aliasFrom(ctx context.Context) string {
	v, _ := ctx.Value(aliasCtxKey{}).(string)
	return v
}

// unboundRoutes are what a partner may ask of an application still waiting for its CNIC.
func unboundRoute(r *http.Request, id string) bool {
	base := "/v1/kyc/applications/" + id
	switch {
	case r.Method == http.MethodGet && (r.URL.Path == base || r.URL.Path == base+"/journey" || r.URL.Path == base+"/errors"):
		return true
	case r.Method == http.MethodPost && r.URL.Path == base+"/handoff":
		return true
	}
	return false
}

// unboundAlias runs on every partner route with an application {id}: an id resolved to an
// earlier application is that application (the route's parameter and path are rewritten, so
// every handler, the partner transport and the error log see the resolved id); an id still
// waiting for its CNIC answers only unboundRoute, every other route 409 awaiting_cnic.
func (s *Server) unboundAlias(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		us, ok := s.unboundStore()
		rctx := chi.RouteContext(r.Context())
		if !ok || rctx == nil {
			next.ServeHTTP(w, r)
			return
		}
		id := rctx.URLParam("id")
		p, _ := principalFrom(r)
		if id == "" || p.Tenant == "" || !strings.HasPrefix(r.URL.Path, "/v1/kyc/applications/"+id) {
			next.ServeHTTP(w, r)
			return
		}
		u, err := us.GetUnbound(r.Context(), p.Tenant, id)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		if u.ResolvedID == "" {
			if !unboundRoute(r, id) {
				refuse(w, 409, "PYPSX-2433", "awaiting_cnic", "The person has not typed their CNIC yet. Open the hosted page (POST .../handoff); this application starts when they do.")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if u.ResolvedID == id {
			next.ServeHTTP(w, r)
			return
		}
		for i, k := range rctx.URLParams.Keys {
			if k == "id" {
				rctx.URLParams.Values[i] = u.ResolvedID
			}
		}
		r2 := r.Clone(context.WithValue(r.Context(), aliasCtxKey{}, id))
		r2.URL.Path = "/v1/kyc/applications/" + u.ResolvedID + strings.TrimPrefix(r.URL.Path, "/v1/kyc/applications/"+id)
		r2.URL.RawPath = ""
		next.ServeHTTP(w, r2)
	})
}

// unboundJourney is GET .../journey of an application waiting for its CNIC.
func unboundJourney(u store.UnboundApplication) map[string]any {
	return map[string]any{
		"application_id": u.ID, "status": strings.ToLower(unboundStatus), "next": "hosted_page", "action": "open_hosted_page",
		"cnic_bound": false, "expires_at": u.ExpiresAt,
		"detail": "The person types their CNIC on pyPSX's page. Make a handoff link (POST .../handoff) and open it.",
	}
}

// unboundFor is the tenant's application waiting for its CNIC, when id is one.
func (s *Server) unboundFor(ctx context.Context, tenant, id string) (store.UnboundApplication, bool) {
	us, ok := s.unboundStore()
	if !ok {
		return store.UnboundApplication{}, false
	}
	u, err := us.GetUnbound(ctx, tenant, id)
	if err != nil || u.ResolvedID != "" {
		return store.UnboundApplication{}, false
	}
	return u, true
}

// unboundApplication is what the handoff and the hosted page use for an application without
// a CNIC: its id, partner, broker and key; no CNIC, so custody keeps its session in the
// application's own row until the CNIC is typed (custody.personShard).
func unboundApplication(u store.UnboundApplication) store.Application {
	return store.Application{ID: u.ID, Tenant: u.Tenant, BrokerCode: u.BrokerCode, BrokerName: u.BrokerName,
		AccountType: u.AccountType, TradingKeyID: u.TradingKeyID, TradingKeyLabel: u.TradingKeyLabel, Status: unboundStatus}
}

// errUnboundGone: the application waited past its 24 hours, or is not this session's.
var errUnboundGone = errors.New("unbound application gone")

// bindUnbound gives the hosted session v (opened for an application without a CNIC) the CNIC
// the person typed: it finds or makes the application, records it on the unbound row and moves
// the session to it (custody.BindCNIC). The application the session belongs to after is
// returned. custody.ErrCNIC when the row was already resolved, by another tab, to another
// person's application.
func (s *Server) bindUnbound(ctx context.Context, token string, v custody.Session, cnic string) (store.Application, error) {
	us, ok := s.unboundStore()
	if !ok {
		return store.Application{}, errUnboundGone
	}
	u, err := us.GetUnbound(ctx, v.Tenant, v.AppID)
	if err != nil {
		return store.Application{}, errUnboundGone
	}
	if u.ResolvedID == "" {
		// The person's application with this partner at this broker, if there is one.
		target := u.ID
		if a, err := s.st.GetApplicationByBroker(ctx, u.Tenant, cnic, u.BrokerCode); err == nil {
			target = a.ID
		} else if !errors.Is(err, store.ErrNotFound) {
			return store.Application{}, err
		}
		if u, err = us.ResolveUnbound(ctx, u.Tenant, u.ID, target); err != nil {
			return store.Application{}, errUnboundGone
		}
		if u.ResolvedID == u.ID && target == u.ID {
			// Ours to make (a second tab that lost finds it below).
			if _, err := s.st.CreateApplication(ctx, store.Application{ID: u.ID, Tenant: u.Tenant, CNIC: cnic, AccountType: u.AccountType,
				Status: "IN_PROGRESS", BrokerCode: u.BrokerCode, BrokerName: u.BrokerName, TradingKeyID: u.TradingKeyID,
				TradingKeyLabel: u.TradingKeyLabel, OnboardingMode: store.ModeHosted}); err != nil && !errors.Is(err, store.ErrConflict) {
				return store.Application{}, err
			}
		} else if u.ResolvedID == target && target != u.ID {
			s.setOnboardingMode(ctx, u.Tenant, target, store.ModeHosted)
			s.queueLinked(ctx, u, target)
		}
	}
	// The application the row resolved to (another tab may have made it a moment ago).
	var a store.Application
	for i := 0; ; i++ {
		if a, err = s.st.GetApplication(ctx, u.Tenant, u.ResolvedID); err == nil || i == 20 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return store.Application{}, err
	}
	if a.CNIC != cnic {
		return store.Application{}, custody.ErrCNIC
	}
	if err := s.managed.BindCNIC(ctx, token, a.Tenant, a.ID, cnic); err != nil {
		return store.Application{}, err
	}
	hostedApps.put(token, trailKey{a.Tenant, a.ID}) // the admin trail follows the session (progress.go)
	return a, nil
}

// queueLinked tells the partner's webhook that the id it holds is now an alias of an earlier
// application: kyc.application.linked, for the id the partner made (it reads that id and finds
// resolved_application_id). Only when the partner has an active webhook.
func (s *Server) queueLinked(ctx context.Context, u store.UnboundApplication, resolved string) {
	wh, ok := s.st.(store.Webhooks)
	if !ok {
		return
	}
	ep, has, err := wh.WebhookEndpoint(ctx, u.Tenant)
	if err != nil || !has || !ep.Active {
		return
	}
	status := ""
	if a, err := s.st.GetApplication(ctx, u.Tenant, resolved); err == nil {
		status = webhooks.PublicStatus(a)
	}
	id := webhooks.NewEventID()
	p := webhooks.Payload{EventID: id, Event: webhooks.EventLinked, ApplicationID: u.ID, Status: status, Stage: "linked",
		Timestamp: time.Now().UTC().Format(time.RFC3339)}
	if err := wh.EnqueueWebhookEvent(ctx, store.WebhookEvent{ID: id, Tenant: u.Tenant, Event: webhooks.EventLinked, ApplicationID: u.ID,
		Payload: webhooks.Body(p), NextAttemptAt: time.Now().UTC(), DedupKey: webhooks.DedupKey(webhooks.EventLinked, u.ID, 0)}); err != nil {
		log.Printf("[unbound] application %s: linked event not queued: %v", u.ID, err)
	}
}
