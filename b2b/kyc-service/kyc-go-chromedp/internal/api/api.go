// Package api is the lean HTTP surface for the KYC service (SOP-12 §5). It has no
// baggage: partner endpoints to start an application and enqueue steps, admin
// endpoints to monitor KYC state, and health. Auth is behind the Authenticator
// interface so real Broker-API-key validation plugs in without touching handlers.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate/feed"
	"github.com/pypsx/kyc-go-chromedp/internal/policy"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Principal is who a request is acting as, after auth.
type Principal struct {
	PartnerUI bool
	Tenant    string   // partner_id
	Scopes    []string // e.g. "kyc:write", "kyc:read", "kyc:admin"
	// The trading key the calling KYC key belongs to, and its broker (migration
	// 0014). Empty for keys made before: those choose a broker per application.
	TradingKeyID, TradingKeyLabel, BrokerCode string
}

func (p Principal) Has(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Authenticator resolves the two Broker-API-key headers to a Principal. The real
// implementation (validating keys against the Broker API's key store + scopes +
// tenant) plugs in here — see cmd/server for the dev stub.
type Authenticator interface {
	Authenticate(keyID, secret string) (Principal, error)
}

// ErrUnauthorized is returned by an Authenticator for bad/missing credentials.
var ErrUnauthorized = errors.New("unauthorized")

// KeyMinter mints a new KYC API key for a partner. It's optional: only wired when
// an internal service token is configured, so the internal key-provisioning route
// (called by the Broker API dashboard's "Generate KYC key" flow) is available.
// Kept as an interface so api does not import internal/auth (which imports api).
type KeyMinter interface {
	MintKey(ctx context.Context, partnerID, environment, label string, scopes []string) (keyID, secret string, err error)
}

// KeyBinding ties a KYC key to one trading key and its broker (owner,
// 2026-10-25): the partner makes one KYC key per trading key.
type KeyBinding struct {
	PartnerUI       bool   `json:"partner_ui,omitempty"`
	TradingKeyID    string `json:"trading_key_id,omitempty"`
	TradingKeyLabel string `json:"trading_key_label,omitempty"`
	BrokerCode      string `json:"broker_code,omitempty"`
}

// BoundKeyMinter mints a KYC key for one trading key. Optional (cmd/server's
// minter has it); without it a bound mint is refused.
type BoundKeyMinter interface {
	MintBoundKey(ctx context.Context, partnerID, environment, label string, scopes []string, b KeyBinding) (keyID, secret string, err error)
}

// CredentialStasher parks (and purges) an application's CGP credential in the
// transient vault (SOP-12 §14.2). Kept as an interface with primitive params so api
// does not import internal/vault. Only wired when a vault is configured; the
// credential is sealed under envelope encryption and never persisted in job
// payloads. Purge is invoked by the worker on final submit; the DELETE route lets a
// partner revoke early.
type CredentialStasher interface {
	StashCredential(ctx context.Context, tenant, appID, password, sessionState string) error
	PurgeCredential(ctx context.Context, tenant, appID string) error
}

// Server wires the router.
type Server struct {
	parityHeld    sync.Map // application id: one held comparison at a time (journey_parity.go)
	managed       *custody.Manager
	hostedOrigin  string
	st            store.Store
	auth          Authenticator
	minter        KeyMinter
	internalToken string
	creds         CredentialStasher
	links         *linkGuard
	wrongKeys     wrongKeys
	// openPartners: the partners KYC is open to while it is not public (owner,
	// 2026-10-31: only the owner's own account, until the agents have handled a
	// few CDC changes). Empty: every partner (local development).
	openPartners map[string]bool
	// testSealer seals the admin-managed CDC test accounts (vault key), and the partners'
	// webhook signing secrets (partner_settings.go).
	testSealer store.DocumentSealer
	// brand caches the published themes and the partners' embed and return lists (30 s).
	brandOnce sync.Once
	brand     *brandCache
}

// WithOpenPartners limits every key-authenticated route to these partners
// (KYC_OPEN_PARTNERS); others get 403 PYPSX-2102.
func (s *Server) WithOpenPartners(ids []string) *Server {
	for _, id := range ids {
		if id = strings.ToUpper(strings.TrimSpace(id)); id != "" {
			if s.openPartners == nil {
				s.openPartners = map[string]bool{}
			}
			s.openPartners[id] = true
		}
	}
	return s
}

// WithTestAccountSealer enables the admin's CDC test accounts (test_accounts.go).
func (s *Server) WithTestAccountSealer(sealer store.DocumentSealer) *Server {
	s.testSealer = sealer
	return s
}

func New(st store.Store, auth Authenticator) *Server {
	return &Server{st: st, auth: auth, links: &linkGuard{}}
}

// WithCredentialVault enables the credential-stashing routes. A nil stasher leaves
// them unregistered (dev may pass the password directly in a step payload instead).
func (s *Server) WithCredentialVault(cs CredentialStasher) *Server {
	s.creds = cs
	// The canonical state reads the same retained sign-in in both processes (F14):
	// cmd/worker hands feed its VaultCredentials over the same vault table.
	if r, ok := cs.(feed.CredentialReader); ok {
		feed.SetSources(feed.Sources{Credentials: r})
	}
	return s
}

// WithKeyMinting enables the internal key-provisioning route, guarded by the
// PYPSX-KYC-INTERNAL-TOKEN header matching token. A blank token or nil minter
// leaves the route unregistered.
func (s *Server) WithKeyMinting(token string, m KeyMinter) *Server {
	s.internalToken, s.minter = token, m
	return s
}

// Router builds the chi mux.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, baseline)

	r.Get("/kyc/hosted/", s.hosted)
	r.Get(hostedAssetPrefix+"{file}", s.hostedAsset) // hosted_assets.go: before /kyc/hosted/{action}, which takes one segment only
	s.registerStudioPublic(r)                        // partner_settings.go: theme.css, logos, fonts, the studio's preview
	r.Get("/kyc/terms/cdc/{page}", s.cdcTermsPage)
	r.Get("/kyc/legal", s.legalIndex)
	r.Get("/kyc/legal/{id}", s.legalPage)
	r.Get("/kyc/forms/{name}", s.blankForm)
	r.Post("/kyc/hosted/{action}", s.trailHosted(s.hosted)) // progress.go: admin sees where the applicant is
	r.Get("/kyc/hosted/{action}", s.hosted)
	r.Get("/v1/kyc/openapi.json", s.kycOpenAPI) // the KYC API's description (openapi.go, owner D10)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	r.Get("/readyz", s.readyz)

	// Partner API — the app's backend calls these with its org key.
	r.Group(func(r chi.Router) {
		r.Use(s.authMiddleware)
		r.Use(s.unboundAlias)  // unbound.go: an id resolved to an earlier application is that application
		r.Use(s.ownAppRetired) // own_app_retired.go: own-app keys and sealed applications, after Step 2b
		r.Use(knownAccountTypes)
		r.Use(s.managedPartner)
		r.Use(s.recordAPIErrors) // the partners' error log (error_log.go)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/errors", s.partnerErrorList)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/applications/{id}/errors", s.partnerErrors)
		// Every path under an application that is no route: JSON 404 (owner D3,
		// 2026-11-29; it was chi's plain-text 404). /v1/kyc/elements-session was the
		// secure fields' (removed in Step 2b) and is one of them now.
		r.HandleFunc("/v1/kyc/elements-session", jsonNotFound)
		r.HandleFunc("/v1/kyc/applications/{id}/*", jsonNotFound)
		r.HandleFunc("/v1/kyc/applications/{id}/documents", jsonNotFound)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/legal-documents", s.partnerLegalDocuments)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications", s.createApplication)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/handoff", s.handoff)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/applications/{id}", s.getApplication)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/applications/{id}/journey", s.getJourney)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/journey/answers", s.saveJourneyAnswers)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/credentials/reuse", s.reuseCredential)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/steps/{step}", s.enqueueStep)

		// Wave 3 portal reads — enqueue browser work (API never opens Chrome).
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/resume", s.enqueueResume)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/schema", s.enqueueSchema)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/documents", s.enqueueDocumentsList)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/applications/{id}/documents", s.enqueueDocumentsList)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/documents/{kind}/view", s.enqueueDocumentView)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/documents/{kind}/delete", s.enqueueDocumentDelete)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/documents/{kind}/upload", s.enqueueDocumentUpload)

		// Wave 5 / SOP-12 signup routes (registration ≠ page-50 identity).
		// /identity here is registration page 63; page-50 stays on /steps/identity.
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/warm", s.enqueueSignupWarm)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/identity", s.enqueueSignupIdentity)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/password", s.enqueueSignupPassword)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/otp", s.enqueueSignupOTP)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/otp/resend", s.enqueueSignupOTPResend)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/account-type", s.enqueueAccountType)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/biometric/check", s.enqueueBiometricCheck)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/cancel", s.enqueueCancel)
		// Forgot Password (CDC page 94) — its own job step; never touches
		// registration or sign-in (forgot_password.go).
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/forgot-password", s.enqueueForgotPassword)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/forgot-password/resend", s.enqueueForgotPasswordResend)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/forgot-password/reset", s.enqueueForgotPasswordReset)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/forgot-password/cancel", s.enqueueForgotPasswordCancel)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/nudge", s.nudgeJobs)

		// Draft + submit: save answers section by section, then send the whole
		// application to CDC in one job (internal/api/draft.go).
		r.With(requireScope("kyc:read")).Get("/v1/kyc/applications/{id}/draft", s.getDraft)
		r.With(requireScope("kyc:write")).Put("/v1/kyc/applications/{id}/draft/documents/{kind}", s.putDraftDocument)
		r.With(requireScope("kyc:write")).Delete("/v1/kyc/applications/{id}/draft/documents/{kind}", s.deleteDraftDocument)
		r.With(requireScope("kyc:write")).Put("/v1/kyc/applications/{id}/draft/{section}", s.putDraftSection)
		r.With(requireScope("kyc:write")).Delete("/v1/kyc/applications/{id}/draft/{section}", s.deleteDraftSection)
		r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/submit", s.submitApplication)

		// Static reference catalogs (no browser).
		r.With(requireScope("kyc:read")).Get("/v1/kyc/brokers", s.availableBrokers)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/field-rules", s.getFieldRules)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/doc-rules", s.getDocRules)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/declarations", s.getDeclarations)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/catalogs", s.listCatalogs)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/catalogs/{name}", s.getCatalog)

		// Step "checker": the partner polls a job to learn whether the sub-step it
		// enqueued (an OTP send, a verify) succeeded, failed, or is still running —
		// the async counterpart of the 202 the enqueue returned.
		r.With(requireScope("kyc:read")).Get("/v1/kyc/applications/{id}/jobs", s.listJobsForPartner)
		r.With(requireScope("kyc:read")).Get("/v1/kyc/applications/{id}/jobs/{job_id}", s.getJobForPartner)

		// Credential vault (SOP-12 §14.2): park / revoke the CGP credential. Only
		// registered when a vault is configured.
		if s.creds != nil {
			r.With(requireScope("kyc:write")).Put("/v1/kyc/applications/{id}/credentials", s.putCredential)
			r.With(requireScope("kyc:write")).Delete("/v1/kyc/applications/{id}/credentials", s.deleteCredential)
			// Retained credential (kept after submit, per person): link a later
			// application — any broker — by proving the password once.
			if _, ok := s.retainer(); ok {
				r.With(requireScope("kyc:write")).Post("/v1/kyc/applications/{id}/credentials/link", s.linkCredential)
			}
		}

		// Admin monitoring — read-only KYC state for the partner's admin pages.
		r.With(requireScope("kyc:admin")).Get("/v1/admin/kyc/applications", s.adminListApplications)
		r.With(requireScope("kyc:admin")).Get("/v1/admin/kyc/applications/{id}", s.adminGetApplication)
	})

	// Any other /v1/kyc/ path: JSON 404 on every key (owner D3).
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/kyc/") || r.URL.Path == "/v1/kyc" {
			routeNotFound(w)
			return
		}
		http.NotFound(w, r)
	})

	// Internal key provisioning — called service-to-service by the Broker API
	// (dashboard "Generate KYC key"), authenticated by a shared internal token,
	// NOT by an org key. Only registered when a token + minter are configured.
	if s.internalToken != "" && s.minter != nil {
		r.Group(func(r chi.Router) {
			r.Use(s.internalAuth)
			r.Post("/v1/internal/kyc/keys", s.mintKey)
			s.registerInternal(r)
			s.registerPartnerSettings(r) // partner_settings.go: the KYC tab's branding, domains, webhooks
		})
	}
	return r
}

func (s *Server) internalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("PYPSX-KYC-INTERNAL-TOKEN")
		if tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(s.internalToken)) != 1 {
			writeErr(w, http.StatusUnauthorized, "PYPSX-2007", "invalid internal token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type mintKeyReq struct {
	PartnerID   string   `json:"partner_id"`
	Environment string   `json:"environment,omitempty"` // sandbox|live (default sandbox)
	Label       string   `json:"label,omitempty"`
	Scopes      []string `json:"scopes,omitempty"` // default ["kyc:read","kyc:write"]
	KeyBinding
}

type mintKeyResp struct {
	KeyID       string   `json:"key_id"` // PYPSX-ORG-API-KEY-ID
	Secret      string   `json:"secret"` // shown ONCE
	PartnerID   string   `json:"partner_id"`
	Environment string   `json:"environment"`
	Scopes      []string `json:"scopes"`
	KeyBinding
}

func (s *Server) mintKey(w http.ResponseWriter, r *http.Request) {
	var req mintKeyReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, smallBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "PYPSX-2401", "invalid body")
		return
	}
	if req.PartnerID == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "partner_id required")
		return
	}
	env := req.Environment
	if env == "" {
		env = "sandbox"
	}
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = []string{"kyc:read", "kyc:write"}
	}
	// No key for the partner's own app (owner H3, 2026-12-02: KYC is hosted only). Closed
	// since Step 0; since Step 2b (2026-12-08) the mode is gone and KYC_OWN_APP_KEYS is no
	// longer read. First of the checks: the answer is the same whatever else the request lacks.
	if req.PartnerUI {
		refuse(w, http.StatusForbidden, "PYPSX-2430", "own_app_keys_closed", "New KYC keys use pyPSX's hosted page. Keys for your own app are no longer made.")
		return
	}
	var keyID, secret string
	var err error
	if req.TradingKeyID != "" || req.BrokerCode != "" {
		bm, ok := s.minter.(BoundKeyMinter)
		if !ok {
			writeErr(w, http.StatusNotImplemented, "PYPSX-2901", "this KYC service cannot tie a key to a trading key")
			return
		}
		keyID, secret, err = bm.MintBoundKey(r.Context(), req.PartnerID, env, req.Label, scopes, req.KeyBinding)
	} else {
		keyID, secret, err = s.minter.MintKey(r.Context(), req.PartnerID, env, req.Label, scopes)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not mint key")
		return
	}
	writeJSON(w, http.StatusCreated, mintKeyResp{
		KeyID: keyID, Secret: secret, PartnerID: req.PartnerID, Environment: env, Scopes: scopes, KeyBinding: req.KeyBinding,
	})
}

// ---- middleware -------------------------------------------------------------

type ctxKey int

const principalKey ctxKey = 0

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keyID := r.Header.Get("PYPSX-ORG-API-KEY-ID")
		secret := r.Header.Get("PYPSX-ORG-API-SECRET-KEY")
		if keyID == "" || secret == "" {
			writeErr(w, http.StatusUnauthorized, "PYPSX-2005", "missing API credentials")
			return
		}
		ip := visitor(r)
		if s.wrongKeys.refused(w, ip) { // guard.go
			return
		}
		p, err := s.auth.Authenticate(keyID, secret)
		if err != nil {
			if errors.Is(err, ErrUnauthorized) { // not a database that did not answer
				s.wrongKeys.add(ip, time.Now())
			}
			writeErr(w, http.StatusUnauthorized, "PYPSX-2006", "invalid API credentials")
			return
		}
		if len(s.openPartners) > 0 && !s.openPartners[strings.ToUpper(p.Tenant)] {
			writeErr(w, http.StatusForbidden, "PYPSX-2102", "KYC is not open for this account yet.")
			return
		}
		ctx := contextWithPrincipal(r.Context(), p)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func requireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, ok := principalFrom(r); !ok || !p.Has(scope) {
				writeErr(w, http.StatusForbidden, "PYPSX-2101", "missing scope: "+scope)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---- handlers ---------------------------------------------------------------

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if err := s.st.Ping(r.Context()); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2903", "store unavailable")
		return
	}
	w.Write([]byte("ready"))
}

type createAppReq struct {
	// CNIC: 13 digits. A hosted KYC key may leave it out: the person types it once, on the
	// hosted page (option (a), owner 2026-12-05; unbound.go).
	CNIC        string `json:"cnic"`
	AccountType string `json:"account_type,omitempty"`
	// ExternalUserID: the partner's own id for the person (no personal data), so a second
	// "Open account" before the CNIC is known returns the same application (unbound.go).
	ExternalUserID string `json:"external_user_id,omitempty"`
	// BrokerCode picks the stock broker the account is opened with (GET
	// /v1/kyc/catalogs/brokers); empty = the default broker.
	BrokerCode string `json:"broker_code,omitempty"`
}

func (s *Server) createApplication(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	var req createAppReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, smallBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "PYPSX-2401", "invalid body")
		return
	}
	cnic := cgp.Digits(req.CNIC)
	// No CNIC at all: the person types it on the hosted page (option (a), unbound.go). Only a
	// hosted key, with the hosted page on and a store that keeps such applications.
	unbound := strings.TrimSpace(req.CNIC) == ""
	us, canUnbound := s.unboundStore()
	canUnbound = canUnbound && s.managed != nil && !p.PartnerUI
	if (unbound && !canUnbound) || (!unbound && len(cnic) != 13) {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2412", "cnic must be 13 digits")
		return
	}
	external := strings.TrimSpace(req.ExternalUserID)
	if external != "" && !externalUserID.MatchString(external) {
		refuse(w, 422, "PYPSX-2401", "invalid_external_user_id", "external_user_id is your own id for the person: 1 to 128 letters, digits, dots, colons, hyphens or underscores, never their details.")
		return
	}
	// A KYC key made for a trading key opens accounts at that key's broker only
	// (owner, 2026-10-25).
	if p.BrokerCode != "" {
		if req.BrokerCode != "" && req.BrokerCode != p.BrokerCode {
			writeErr(w, 422, "PYPSX-2419", "this KYC key is for broker "+p.BrokerCode+"; use the KYC key of a trading key at "+req.BrokerCode)
			return
		}
		req.BrokerCode = p.BrokerCode
	}
	broker := reference.Broker{}
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "broker catalogue unavailable")
		return
	}
	items, e := custody.BrokerList(r.Context(), repo)
	if e != nil {
		writeErr(w, 503, "PYPSX-2901", "broker catalogue unavailable")
		return
	}
	enabled := []reference.Broker{}
	for _, b := range items {
		if b.Enabled {
			enabled = append(enabled, b.Broker)
		}
	}
	if req.BrokerCode == "" && len(enabled) > 1 {
		writeErr(w, 422, "PYPSX-2419", "choose a broker before onboarding")
		return
	}
	if req.BrokerCode == "" && len(enabled) == 1 {
		req.BrokerCode = enabled[0].Code
	}
	for _, b := range enabled {
		if b.Code == req.BrokerCode {
			broker = b
		}
	}
	if broker.Code == "" {
		writeErr(w, 422, "PYPSX-2419", "unknown or disabled broker_code; see GET /v1/kyc/brokers")
		return
	}

	// Sahulat (ASN) or Normal (NOR), Sahulat when not given (owner, 2026-11-12:
	// Normal is offered too; it was refused with PYPSX-2422 from 2026-10-22).
	wantType, terr := policy.Normalize(req.AccountType)
	if terr != nil {
		writeErr(w, 422, "PYPSX-2422", terr.Error())
		return
	}

	if unbound {
		s.createUnbound(w, r, p, us, broker, wantType, external)
		return
	}
	// The partner's user id names this application from now on (unbound.go).
	if external != "" && canUnbound {
		defer func() {
			if a, err := s.st.GetApplicationByBroker(r.Context(), p.Tenant, cnic, broker.Code); err == nil {
				_ = us.SetExternalUser(r.Context(), p.Tenant, broker.Code, external, a.ID)
			}
		}()
	}

	// Reuse only this partner/person/broker application; never another broker's.
	if existing, err := s.st.GetApplicationByBroker(r.Context(), p.Tenant, cnic, broker.Code); err == nil {
		// A key for the partner's own app does not take over an application the
		// hosted page holds (owner D7, 2026-11-29); checked before anything changes.
		if p.PartnerUI && existing.OnboardingMode == store.ModeHosted {
			refuseUI(w, 409, "hosted_application", "This person's application continues on the hosted verification page: make a handoff link with the hosted KYC key.", "")
			return
		}
		// Another type after work on CDC began is refused, not ignored (owner D6,
		// 2026-11-29: it answered 200 with the old type, so a partner believed the
		// switch was made). CDC holds the type from then on (#312).
		if wantType != "" && wantType != policy.Of(existing.AccountType) && accountTypeLocked(existing) {
			refuse(w, 409, "PYPSX-2425", "account_type_locked", "CDC already holds this application's account type ("+policy.Of(existing.AccountType)+"), so it cannot be changed here.")
			return
		}
		// A type asked for again may change only before any work on CDC.
		if e := s.chooseAccountType(r.Context(), p.Tenant, existing.ID, wantType); e != nil {
			writeErr(w, 503, "PYPSX-2901", "could not change the account type")
			return
		}
		if updated, e := s.st.GetApplication(r.Context(), p.Tenant, existing.ID); e == nil {
			existing = updated
		}
		writeJSON(w, 200, s.partnerApplication(r, existing))
		return
	}
	if wantType == "" {
		wantType = policy.AccountType
	}
	a, err := s.st.CreateApplication(r.Context(), store.Application{
		Tenant: p.Tenant, CNIC: cnic, AccountType: wantType, Status: "IN_PROGRESS",
		BrokerCode: broker.Code, BrokerName: broker.Name,
		TradingKeyID: p.TradingKeyID, TradingKeyLabel: p.TradingKeyLabel,
		OnboardingMode: onboardingModeFor(p), // migration 0028 (F21)
	})
	if errors.Is(err, store.ErrConflict) {
		if existing, e2 := s.st.GetApplicationByBroker(r.Context(), p.Tenant, cnic, broker.Code); e2 == nil {
			writeJSON(w, http.StatusOK, s.partnerApplication(r, existing)) // lost a create race: same answer
			return
		}
	}
	if err != nil {
		writeErr(w, http.StatusConflict, "PYPSX-2301", "could not create application")
		return
	}
	writeJSON(w, http.StatusCreated, s.partnerApplication(r, a))
}

func (s *Server) getApplication(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	a, err := s.st.GetApplication(r.Context(), p.Tenant, chi.URLParam(r, "id"))
	if err != nil {
		// Waiting for its CNIC (option (a), unbound.go).
		if u, ok := s.unboundFor(r.Context(), p.Tenant, chi.URLParam(r, "id")); ok {
			writeJSON(w, http.StatusOK, unboundView(u, ""))
			return
		}
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	if asked := aliasFrom(r.Context()); asked != "" {
		writeJSON(w, http.StatusOK, withResolved(s.partnerApplication(r, a), asked, a.ID))
		return
	}
	writeJSON(w, http.StatusOK, s.partnerApplication(r, a))
}

// applicationResp is an application as partners see it: the stored fields plus
// cdc_account_exists, so a frontend can offer "sign in" instead of "register"
// for a CNIC that already has a CDC account.
type applicationResp struct {
	store.Application
	CDCAccountExists bool `json:"cdc_account_exists"`
	// Remarks: every remark on the submission in one list (remarksOf).
	Remarks []Remark `json:"remarks,omitempty"`
	// StatusCheck: a submitted application's CDC status read on view (status_check.go).
	StatusCheck *StatusCheck `json:"status_check,omitempty"`
}

func publicApp(a store.Application) applicationResp {
	a.Discrepancies = publicDiscrepancies(a.Discrepancies)
	return applicationResp{Application: a, CDCAccountExists: a.CDCAccountExists(), Remarks: remarksOf(a, false)}
}

// publicDiscrepancies keeps what a person reads of CDC's correction requests:
// section, field and CDC's note (and the page). CDC's resolve link carries the
// CNIC and a CDC session id and is never sent out (2026-10-30: the hosted page
// printed the raw record, link included).
func publicDiscrepancies(raw json.RawMessage) json.RawMessage {
	var list []map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &list) != nil {
		return raw
	}
	out := make([]map[string]any, 0, len(list))
	for _, d := range list {
		keep := map[string]any{}
		for _, k := range []string{"section", "field_name", "note", "resolve_page"} {
			if v, ok := d[k]; ok {
				keep[k] = v
			}
		}
		out = append(out, keep)
	}
	b, _ := json.Marshal(out)
	return b
}

type enqueueResp struct {
	JobID  string `json:"job_id"`
	Step   string `json:"step"`
	Status string `json:"status"`
}

// ValidSteps lists the steps a partner may enqueue via /steps/{step} (sorted).
// The worker checks at startup that every one of them is claimed by some lane.
func ValidSteps() []string {
	out := make([]string, 0, len(validSteps))
	for s := range validSteps {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

var validSteps = map[string]bool{
	"signup":       true,
	"identity":     true,
	"personal":     true,
	"profession":   true,
	"fatca":        true,
	"nominee":      true,
	"sdd":          true,
	"zakat":        true,
	"documents":    true,
	"review":       true,
	"declaration":  true,
	"refresh_hub":  true,
	"biometric":    true,
	"resume":       true,
	"schema":       true,
	"account_type": true,
	"broker_tag":   true,
}

func (s *Server) enqueueStep(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	step := chi.URLParam(r, "step")
	if !validSteps[step] {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2414", "unknown kyc step: "+step)
		return
	}
	// Tenant-scoped existence check (also enforces isolation).
	if _, err := s.st.GetApplication(r.Context(), p.Tenant, id); err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	payload, err := readRawBody(r)
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "PYPSX-2402", "request body too large (max 25 MB)")
		return
	}
	s.touch(r.Context(), p.Tenant, id)
	if payload, err = s.parkPassword(r.Context(), p.Tenant, id, payload); err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not secure the CGP password")
		return
	}
	// write-before-execute: the job is durable before we return "accepted".
	j, err := s.st.EnqueueJob(r.Context(), store.Job{
		ApplicationID: id, Tenant: p.Tenant, Step: step, Payload: payload,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not enqueue step")
		return
	}
	writeJSON(w, http.StatusAccepted, enqueueResp{JobID: j.ID, Step: step, Status: j.Status})
}

// enqueueNamedStep is the shared write-before-execute path for Wave 3 portal-read routes.
func (s *Server) enqueueNamedStep(w http.ResponseWriter, r *http.Request, step string, payload []byte) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	if _, err := s.st.GetApplication(r.Context(), p.Tenant, id); err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	s.touch(r.Context(), p.Tenant, id)
	// A submission held for pyPSX's team (opshold) is still being sent: submitting again
	// returns it, as a second press while it runs would (owner, 2026-12-14).
	if step == "submission" {
		if held := s.heldSubmission(r.Context(), p.Tenant, id); held != nil {
			writeJSON(w, http.StatusAccepted, enqueueResp{JobID: held.ID, Step: step, Status: publicJobStatus(held.Status)})
			return
		}
	}
	payload, err := s.parkPassword(r.Context(), p.Tenant, id, payload)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not secure the CGP password")
		return
	}
	j, err := s.st.EnqueueJob(r.Context(), store.Job{
		ApplicationID: id, Tenant: p.Tenant, Step: step, Payload: payload,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not enqueue step")
		return
	}
	if step == "submission" {
		s.submissionEmail(r.Context(), p.Tenant, id)
	}
	writeJSON(w, http.StatusAccepted, enqueueResp{JobID: j.ID, Step: step, Status: publicJobStatus(j.Status)})
}

func (s *Server) enqueueResume(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	s.enqueueNamedStep(w, r, "resume", payload)
}

func (s *Server) enqueueSchema(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	s.enqueueNamedStep(w, r, "schema", payload)
}

func (s *Server) enqueueDocumentsList(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	// GET has no body — inject list sub_step.
	if r.Method == http.MethodGet || len(payload) == 0 || string(payload) == "{}" {
		payload = []byte(`{"sub_step":"list"}`)
	} else if !jsonHasSubStep(payload) {
		payload = mergeSubStep(payload, "list")
	}
	s.enqueueNamedStep(w, r, "documents", payload)
}

func (s *Server) enqueueDocumentView(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	if cgp.DocumentPages[kind] == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2414", "unknown document kind: "+kind)
		return
	}
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeJSON(payload, map[string]any{"sub_step": "view", "kind": kind})
	s.enqueueNamedStep(w, r, "documents", payload)
}

func (s *Server) enqueueDocumentDelete(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	if cgp.DocumentPages[kind] == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2414", "unknown document kind: "+kind)
		return
	}
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeJSON(payload, map[string]any{"sub_step": "delete", "kind": kind, "page_id": cgp.DocumentPages[kind]})
	s.enqueueNamedStep(w, r, "documents", payload)
}

func (s *Server) enqueueDocumentUpload(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	if cgp.DocumentPages[kind] == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2414", "unknown document kind: "+kind)
		return
	}
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeJSON(payload, map[string]any{"sub_step": "upload", "kind": kind})
	s.enqueueNamedStep(w, r, "documents", payload)
}

// ---- Wave 5 / SOP-12 signup enqueue helpers ---------------------------------

func (s *Server) enqueueSignupWarm(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeSubStep(payload, "warm")
	s.enqueueNamedStep(w, r, "signup", payload)
}

// enqueueSignupIdentity is registration page 63 (SOP-12 /identity). Job step is
// "signup" with sub_step submit_identity — never the page-50 "identity" step.
func (s *Server) enqueueSignupIdentity(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeSubStep(payload, "submit_identity")
	s.enqueueNamedStep(w, r, "signup", payload)
}

func (s *Server) enqueueSignupPassword(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	// CDC's password policy, checked here so a bad password is refused at once
	// (422 with every rule it breaks) instead of failing later inside the job.
	var body struct {
		Password string `json:"password"`
	}
	_ = json.Unmarshal(payload, &body)
	if body.Password == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "password required")
		return
	}
	if err := cgp.ValidatePassword(body.Password); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2420", err.Error()+
			" (CDC policy: 8-16 characters, at least 1 uppercase and 1 lowercase letter, 2 digits and 1 special character)")
		return
	}
	payload = mergeSubStep(payload, "submit_password")
	s.enqueueNamedStep(w, r, "signup", payload)
}

func (s *Server) enqueueSignupOTP(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeSubStep(payload, "register")
	s.enqueueNamedStep(w, r, "signup", payload)
}

func (s *Server) enqueueSignupOTPResend(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeSubStep(payload, "resend_otp")
	s.enqueueNamedStep(w, r, "signup", payload)
}

func (s *Server) enqueueAccountType(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	s.enqueueNamedStep(w, r, "account_type", payload)
}

func (s *Server) enqueueBiometricCheck(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	s.enqueueNamedStep(w, r, "biometric", payload)
}

func (s *Server) enqueueCancel(w http.ResponseWriter, r *http.Request) {
	payload, ok := readBodyOr413(w, r)
	if !ok {
		return
	}
	payload = mergeSubStep(payload, "cancel")
	s.enqueueNamedStep(w, r, "signup", payload)
}

// nudgeJobs reaps CLAIMED jobs that have not been touched for 10s so a demo
// retry is not blocked behind a dead claim. Live handlers keep updated_at fresh.
func (s *Server) nudgeJobs(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	if _, err := s.st.GetApplication(r.Context(), p.Tenant, id); err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	n, err := s.st.RecoverStaleJobs(r.Context(), 10*time.Second)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not nudge worker")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reaped": n})
}

func (s *Server) getFieldRules(w http.ResponseWriter, r *http.Request) {
	// ?account_type=NOR for a Normal account; Sahulat when not given.
	at := policy.Of(r.URL.Query().Get("account_type"))
	rules, err := reference.FieldRules(at)
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2203", "field-rules unavailable for account type "+at)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) getDocRules(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	writeJSON(w, http.StatusOK, reference.DocRulesPayload(policy.Of(q.Get("account_type")), q.Get("fund_provider")))
}

func (s *Server) getDeclarations(w http.ResponseWriter, r *http.Request) {
	// Static catalog. Optional POST-style answers via query are not used; partners
	// can POST answers later — Wave 3 exposes the offline catalog + render helper.
	if answersRaw := r.URL.Query().Get("answers"); answersRaw != "" {
		var answers map[string]any
		if err := json.Unmarshal([]byte(answersRaw), &answers); err == nil {
			docs, err := reference.RenderAllDeclarations(answers, policy.Of(r.URL.Query().Get("account_type")))
			if err == nil {
				writeJSON(w, http.StatusOK, map[string]any{"declarations": docs, "catalog": reference.DeclarationsCatalog()})
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, reference.DeclarationsCatalog())
}

// listCatalogs names every dropdown catalog; getCatalog returns one as ordered
// {value, label} pairs. A step payload carries the value (e.g. "P014"); the label
// is what the applicant should be shown.
func (s *Server) listCatalogs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"catalogs": reference.CatalogList()})
}

func (s *Server) getCatalog(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if name == "brokers" {
		if repo, ok := s.st.(store.ManagedRepository); ok {
			items, e := custody.BrokerList(r.Context(), repo)
			if e != nil {
				writeErr(w, 503, "PYPSX-2901", "broker catalogue unavailable")
				return
			}
			opts := []reference.Option{}
			for _, b := range items {
				if b.Enabled {
					opts = append(opts, reference.Option{Value: b.Code, Label: b.Name})
				}
			}
			writeJSON(w, 200, map[string]any{"name": name, "options": opts})
			return
		}
	}

	opts, err := reference.CatalogOptions(name)
	if name == "account_type" || name == "P113_ACCOUNT_TYPE" {
		opts, err = []reference.Option{{Value: policy.Sahulat, Label: "Sahulat"}, {Value: policy.Normal, Label: "Normal"}}, nil
	}
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2204", "unknown catalog "+name)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "options": opts})
}

func jsonHasSubStep(payload []byte) bool {
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		return false
	}
	_, ok := m["sub_step"]
	return ok
}

func mergeSubStep(payload []byte, sub string) []byte {
	return mergeJSON(payload, map[string]any{"sub_step": sub})
}

func mergeJSON(payload []byte, extra map[string]any) []byte {
	m := map[string]any{}
	_ = json.Unmarshal(payload, &m)
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return b
}

// jobStatusResp is the "checker" payload — a partner polls it until Done, then
// branches on Succeeded (read Result) vs. failure (read Error). Result is passed
// through as raw JSON when the handler wrote JSON (e.g. the identity read-state
// snapshot, or {"ok":true,"detail":"email OTP sent to ap***t@example.com"}).
type jobStatusResp struct {
	JobID     string          `json:"job_id"`
	Step      string          `json:"step"`
	Status    string          `json:"status"` // PENDING|CLAIMED|RETRY|COMPLETED|FAILED|SUPERSEDED
	Attempts  int             `json:"attempts"`
	Done      bool            `json:"done"`      // reached a terminal state — stop polling
	Succeeded bool            `json:"succeeded"` // COMPLETED (the work went through)
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"` // last error (on FAILED, or the last transient RETRY reason)
	// A failed submission, in the secure fields' model only (partner report H52,
	// 2026-11-23): the error log's kind and the sentence the review section shows,
	// never the job's own error text.
	Kind    string `json:"kind,omitempty"`
	Message string `json:"message,omitempty"`
	// Notice: the hosted page's calm line for a submission still on its way after
	// opshold.LongWait (D4, owner 2026-12-14; pageJob).
	Notice    string    `json:"notice,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// reJobErrorPrefix is pyPSX's own label in front of a job's error: CDC's page and
// request ("cgp validation 66/Register: "), or the step and sub-step
// ("identity/sms_send: ", "signup: "). Partner report H36 (2026-11-20): the
// secure fields showed "cgp validation 66/Register: OTP doesn't match..." to the
// person. The words after it are kept (CDC's own, or pyPSX's sentence).
var reJobErrorPrefix = regexp.MustCompile(`^(cgp validation [0-9]+/[A-Za-z0-9_]+|[a-z_]+(/[a-z_]+)?): +`)

// publicJobError is a job's error as the person and the partner read it: without
// pyPSX's internal prefix. The stored error and the run log keep it.
func publicJobError(e string) string {
	return reJobErrorPrefix.ReplaceAllString(strings.TrimSpace(e), "")
}

// publicJobStatus is a job's status as a partner and the person read it: a submission held
// for pyPSX's team (WAITING_PYPSX, internal/opshold) reads as running (owner, 2026-12-14:
// the person and the partner never see a pyPSX fault).
func publicJobStatus(status string) string {
	if status == store.JobWaitingPyPSX {
		return store.JobClaimed
	}
	return status
}

// publicJob is a stored job as a partner's raw read shows it: a submission held for pyPSX's
// team reads as running, without its error or the team's result (jobStatus's rule, for the
// routes that answer the stored row itself).
func publicJob(j store.Job) store.Job {
	if j.Status != store.JobWaitingPyPSX {
		return j
	}
	v := jobStatus(j)
	j.Status, j.LastError, j.Result = v.Status, "", string(v.Result)
	return j
}

// heldSubmission is the application's submission held for pyPSX's team, if it has one.
func (s *Server) heldSubmission(ctx context.Context, tenant, id string) *store.Job {
	jobs, err := s.st.ListJobs(ctx, tenant, id)
	if err != nil {
		return nil
	}
	for i, j := range jobs {
		if j.Step == "submission" && j.Status == store.JobWaitingPyPSX {
			return &jobs[i]
		}
	}
	return nil
}

// jobNow is the clock pageJob's long-wait line reads (tests move it).
var jobNow = time.Now

func jobStatus(j store.Job) jobStatusResp {
	if j.Status == store.JobWaitingPyPSX {
		// Held for pyPSX's team: shown as a send in progress. Its error and its result (the
		// team's: the fault and the problems) never leave pyPSX; only where the send is.
		var res struct {
			SubStep   string   `json:"sub_step"`
			Phase     string   `json:"phase"`
			Completed []string `json:"completed"`
		}
		_ = json.Unmarshal([]byte(j.Result), &res)
		progress, _ := json.Marshal(map[string]any{"ok": false, "sub_step": res.SubStep, "phase": res.Phase, "completed": res.Completed})
		return jobStatusResp{JobID: j.ID, Step: j.Step, Status: publicJobStatus(j.Status), Attempts: j.Attempts,
			Result: progress, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt}
	}
	resp := jobStatusResp{
		JobID:     j.ID,
		Step:      j.Step,
		Status:    j.Status,
		Attempts:  j.Attempts,
		Done:      j.Status == store.JobCompleted || j.Status == store.JobFailed || j.Status == store.JobSuperseded,
		Succeeded: j.Status == store.JobCompleted,
		Error:     publicJobError(j.LastError),
		CreatedAt: j.CreatedAt,
		UpdatedAt: j.UpdatedAt,
	}
	if j.Result != "" {
		if json.Valid([]byte(j.Result)) {
			resp.Result = json.RawMessage(j.Result)
		} else {
			b, _ := json.Marshal(j.Result) // quote a plain string into valid JSON
			resp.Result = json.RawMessage(b)
		}
	}
	return resp
}

func (s *Server) getJobForPartner(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	j, err := s.st.GetJob(r.Context(), p.Tenant, chi.URLParam(r, "id"), chi.URLParam(r, "job_id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2202", "job not found")
		return
	}
	j, err = s.cdcContinuation(r.Context(), j)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "PYPSX-2901", "job continuation unavailable")
		return
	}
	writeJSON(w, http.StatusOK, jobStatus(j))
}

func (s *Server) listJobsForPartner(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	if _, err := s.st.GetApplication(r.Context(), p.Tenant, id); err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	jobs, err := s.st.ListJobs(r.Context(), p.Tenant, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "list failed")
		return
	}
	views := make([]jobStatusResp, 0, len(jobs))
	for _, j := range jobs {
		views = append(views, jobStatus(j))
	}
	writeJSON(w, http.StatusOK, map[string]any{"application_id": id, "jobs": views})
}

// touch records applicant activity (the "last updated by the user" timestamp the
// dashboard shows next to the CDC check). Best effort.
func (s *Server) touch(ctx context.Context, tenant, appID string) {
	_ = s.st.TouchActivity(ctx, tenant, appID, time.Now())
}

// PasswordParkedKey marks a job whose request carried a CGP password that was
// moved into the vault (steps.CredentialPreparer puts it back at run time).
const PasswordParkedKey = "password_parked"

// parkPassword keeps the CGP password out of the job table: when the request body
// carries one, it is sealed into the vault (envelope encryption, TTL) and removed
// from the payload, which is then stored with a password_parked marker. Without a
// vault (dev) the payload is left as it is.
func (s *Server) parkPassword(ctx context.Context, tenant, appID string, payload []byte) ([]byte, error) {
	if s.creds == nil || len(payload) == 0 {
		return payload, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(payload, &obj) != nil || obj == nil {
		return payload, nil // not an object: the handler reports it
	}
	var pw string
	if raw, ok := obj["password"]; !ok || json.Unmarshal(raw, &pw) != nil || pw == "" {
		return payload, nil
	}
	var sessionState string
	if raw, ok := obj["session_state"]; ok {
		_ = json.Unmarshal(raw, &sessionState)
	}
	if err := s.creds.StashCredential(ctx, tenant, appID, pw, sessionState); err != nil {
		return nil, err
	}
	delete(obj, "password")
	delete(obj, "session_state")
	obj[PasswordParkedKey] = json.RawMessage("true")
	return json.Marshal(obj)
}

// ---- credential vault -------------------------------------------------------

type putCredentialReq struct {
	Password     string `json:"password"`
	SessionState string `json:"session_state,omitempty"`
}

// putCredential parks the CGP credential for later async submission. The password
// is sealed under envelope encryption with a TTL and is never stored in a job
// payload — it is injected into the payload only at execution time (see the
// worker's Prepare hook). Once CDC accepts the declaration it is retained per
// person (when retention is on) and the parked copy dropped; DELETE revokes.
//
// When the password matches a credential already retained for this CNIC (the
// person onboarded before — with this broker or another), the application is
// linked to it as a side effect, exactly as POST .../credentials/link would.
func (s *Server) putCredential(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	app, err := s.st.GetApplication(r.Context(), p.Tenant, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	var req putCredentialReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, smallBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "PYPSX-2401", "invalid body")
		return
	}
	if req.Password == "" {
		writeErr(w, http.StatusUnprocessableEntity, "PYPSX-2413", "password required")
		return
	}
	if err := s.creds.StashCredential(r.Context(), p.Tenant, id, req.Password, req.SessionState); err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not park credential")
		return
	}
	if app.CredentialLinkedAt == nil {
		// Best-effort: the stash itself succeeded; linking is a bonus. Failed
		// proofs count toward the same lockout as the link route.
		_, _ = s.tryLink(r.Context(), p.Tenant, id, app.CNIC, req.Password)
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteCredential revokes. Default: purge the parked copy and unlink this
// application from the retained credential (it stops using it; other linked
// applications are unaffected). ?scope=retained additionally erases the person's
// retained credential itself — only from an application that is linked to it,
// i.e. whose applicant proved the password.
func (s *Server) deleteCredential(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	app, err := s.st.GetApplication(r.Context(), p.Tenant, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	if r.URL.Query().Get("scope") == "retained" {
		rt, ok := s.retainer()
		if !ok || app.CredentialLinkedAt == nil {
			writeErr(w, http.StatusForbidden, "PYPSX-2903", "application is not linked to a retained credential")
			return
		}
		if err := rt.ForgetRetainedCredential(r.Context(), app.CNIC); err != nil {
			writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not erase retained credential")
			return
		}
	}
	if err := s.creds.PurgeCredential(r.Context(), p.Tenant, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not purge credential")
		return
	}
	if app.CredentialLinkedAt != nil {
		if err := s.st.SetCredentialLinked(r.Context(), p.Tenant, id, false); err != nil {
			writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "could not unlink credential")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- admin monitoring -------------------------------------------------------

func (s *Server) adminListApplications(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	apps, total, err := s.st.ListApplications(r.Context(), p.Tenant, store.ApplicationFilter{
		Status: q.Get("status"), Limit: limit, Offset: offset,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "PYPSX-2901", "list failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total": total, "limit": limit, "offset": offset, "applications": s.projectApplications(r.Context(), apps),
	})
}

func (s *Server) adminGetApplication(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := chi.URLParam(r, "id")
	a, err := s.st.GetApplication(r.Context(), p.Tenant, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "PYPSX-2201", "application not found")
		return
	}
	if s.isSealed(r.Context(), p.Tenant, id) {
		writeJSON(w, 200, map[string]any{"application": s.safeApp(r.Context(), a), "journey": s.safeJourney(r.Context(), a)})
		return
	}
	jobs, _ := s.st.ListJobs(r.Context(), p.Tenant, id)
	for i := range jobs {
		jobs[i] = publicJob(jobs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"application": a, "jobs": jobs})
}

// ---- helpers ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, detail string) {
	writeJSON(w, status, map[string]string{"code": code, "detail": detail})
}

// maxStepBody caps a step payload. Document uploads carry the file base64-encoded
// (~4/3 of its size); the old 1 MiB cap silently TRUNCATED anything larger — a
// normal phone photo of a CNIC — into invalid JSON, which the documents handler
// then rejected as "file_base64 missing or invalid".
const maxStepBody = 25 << 20

func readRawBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return []byte("{}"), nil
	}
	defer r.Body.Close()
	buf, err := io.ReadAll(io.LimitReader(r.Body, maxStepBody+1))
	if err != nil {
		return nil, err
	}
	if len(buf) > maxStepBody {
		return nil, errBodyTooLarge
	}
	if len(buf) == 0 {
		return []byte("{}"), nil
	}
	return buf, nil
}

var errBodyTooLarge = errors.New("request body too large")

// readBodyOr413 reads a step payload, answering 413 (and returning ok=false) when
// it is over the cap — never enqueueing a truncated body.
func readBodyOr413(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	payload, err := readRawBody(r)
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "PYPSX-2402", "request body too large (max 25 MB)")
		return nil, false
	}
	return payload, true
}
