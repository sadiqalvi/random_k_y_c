package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// The KYC API's OpenAPI description (owner D10, 2026-11-29: brokerapi.pypsx.com's
// /openapi.json had one KYC path, /v1/partner-api/kyc/status). It is built from
// this table, and TestOpenAPICoversEveryRoute fails when a route registered on the
// chi router has no entry here, or an entry names no route.
// docs/openapi.json is the committed copy, merged into the Broker API's
// b2b-openapi.json by tools/dev/kyc_openapi_merge.py (TestOpenAPIFilesAreCurrent).

// Which KYC keys an operation is for. "hosted": a key whose users finish on pyPSX's
// hosted page (every key in production); "direct": a key without hosted onboarding (not
// offered in production: those calls answer 403 PYPSX-2424 there). "own_app" and
// "native", the keys for the partner's own app with pyPSX's secure fields, went with
// that mode in HOSTED_ROADMAP Step 2b (2026-12-08); what such a key made before can
// still do is in own_app_retired.go.
const (
	keyHosted = "hosted"
	keyDirect = "direct"
)

type apiOp struct {
	Method, Path string
	Keys         []string
	Summary      string
	Body         map[string]string // field -> JSON type
	Required     []string
	OK           int    // the success status
	Reply        string // component schema of the success reply ("" = any object)
}

func all() []string { return []string{keyHosted, keyDirect} }

var direct = []string{keyDirect}
var readers = []string{keyHosted, keyDirect}

var openAPIOps = []apiOp{
	// Reference (every key).
	{"GET", "/v1/kyc/brokers", all(), "The brokers a user can open an account with (updated_at only when known)", nil, nil, 200, ""},
	{"GET", "/v1/kyc/field-rules", all(), "Every question on the form, when it is asked, and its words (questions: label, type, catalog, hint); ?account_type=NOR for Normal", nil, nil, 200, ""},
	{"GET", "/v1/kyc/doc-rules", all(), "Which documents each answer calls for; ?account_type=NOR for Normal", nil, nil, 200, ""},
	{"GET", "/v1/kyc/catalogs", all(), "The names of the choice lists", nil, nil, 200, ""},
	{"GET", "/v1/kyc/catalogs/{name}", all(), "One choice list as value and label pairs (older names, such as P62_AGE_BRACKET or nominee, still answer)", nil, nil, 200, ""},
	{"GET", "/v1/kyc/declarations", all(), "The declarations the user agrees to", nil, nil, 200, ""},
	{"GET", "/v1/kyc/legal-documents", all(), "pyPSX's terms and policies with versions, and the blank forms", nil, nil, 200, "LegalDocuments"},
	{"GET", "/v1/kyc/errors", all(), "Every error of all your users, newest last", nil, nil, 200, ""},
	{"GET", "/v1/kyc/openapi.json", all(), "This description (no KYC key needed)", nil, nil, 200, ""},

	// Start and follow an application.
	{"POST", "/v1/kyc/applications", all(), "Start (or return) the user's application. Hosted keys send cnic, or leave it out: then the user types it once on the hosted page (status AWAITING_CNIC until then; external_user_id returns the same one again). broker_code is optional: the key's own broker, or empty",
		map[string]string{"cnic": "string", "broker_code": "string", "account_type": "string", "external_user_id": "string"}, nil, 201, "Application"},
	{"GET", "/v1/kyc/applications/{id}", readers, "Where the application is: status, CDC's reference and remarks", nil, nil, 200, "Application"},
	{"GET", "/v1/kyc/applications/{id}/journey", readers, "Which step the user is on, what is left, and the server-driven canonical descriptor", nil, nil, 200, "Journey"},
	{"GET", "/v1/kyc/applications/{id}/errors", all(), "Every error this user met, and what CDC asks to correct now", nil, nil, 200, ""},
	{"GET", "/v1/kyc/applications/{id}/jobs", readers, "The CDC steps of this application and how each ended", nil, nil, 200, ""},
	{"GET", "/v1/kyc/applications/{id}/jobs/{job_id}", readers, "One CDC step", nil, nil, 200, ""},
	{"POST", "/v1/kyc/applications/{id}/handoff", []string{keyHosted}, "Hosted keys: a 10-minute link to pyPSX's hosted page on https://kyc.pypsx.com, with an optional registered return_url. A key made for your own app before 2026-12-08 gets the same link for its applications",
		map[string]string{"return_url": "string", "stage": "string"}, nil, 201, "Handoff"},

	// Keys without hosted onboarding (not offered in production: there 403 PYPSX-2424).
	{"GET", "/v1/kyc/applications/{id}/documents", direct, "Documents asked and saved", nil, nil, 200, ""},
	{"POST", "/v1/kyc/applications/{id}/submit", direct, "Send the application to CDC", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/journey/answers", direct, "Answer the journey's questions", nil, nil, 200, ""},
	{"POST", "/v1/kyc/applications/{id}/credentials/reuse", direct, "Use the CDC password pyPSX keeps", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/steps/{step}", direct, "Start one CDC step", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/resume", direct, "Read the application from CDC again", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/schema", direct, "Read a form page's questions from CDC", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/documents", direct, "Read CDC's document slots", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/documents/{kind}/view", direct, "View a document on CDC", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/documents/{kind}/delete", direct, "Delete a document on CDC", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/documents/{kind}/upload", direct, "Upload a document to CDC", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/warm", direct, "Open CDC's registration ahead of time", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/identity", direct, "CDC registration, first page", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/password", direct, "CDC registration password", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/otp", direct, "CDC registration codes", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/otp/resend", direct, "Send CDC's registration codes again", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/account-type", direct, "Choose Sahulat or Normal", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/biometric/check", direct, "Read CDC's liveness check again", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/cancel", direct, "Cancel the running CDC step", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/forgot-password", direct, "CDC forgot password", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/forgot-password/resend", direct, "Send CDC's reset code again", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/forgot-password/reset", direct, "The reset code and the new password", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/forgot-password/cancel", direct, "Stop the password reset", nil, nil, 202, ""},
	{"POST", "/v1/kyc/applications/{id}/nudge", direct, "Run waiting steps now", nil, nil, 200, ""},
	{"GET", "/v1/kyc/applications/{id}/draft", []string{keyHosted, keyDirect}, "The answers and documents saved so far", nil, nil, 200, ""},
	{"PUT", "/v1/kyc/applications/{id}/draft/documents/{kind}", direct, "Save a document to the draft", nil, nil, 200, ""},
	{"DELETE", "/v1/kyc/applications/{id}/draft/documents/{kind}", direct, "Delete a draft document", nil, nil, 200, ""},
	{"PUT", "/v1/kyc/applications/{id}/draft/{section}", direct, "Save a draft section", nil, nil, 200, ""},
	{"DELETE", "/v1/kyc/applications/{id}/draft/{section}", direct, "Delete a draft section", nil, nil, 200, ""},
	{"PUT", "/v1/kyc/applications/{id}/credentials", direct, "Park the CDC password", nil, nil, 200, ""},
	{"DELETE", "/v1/kyc/applications/{id}/credentials", direct, "Remove the parked CDC password", nil, nil, 200, ""},
	{"POST", "/v1/kyc/applications/{id}/credentials/link", direct, "Link the CDC password kept for this person", nil, nil, 200, ""},
}

var (
	openAPIOnce sync.Once
	openAPIJSON []byte
)

func (s *Server) kycOpenAPI(w http.ResponseWriter, _ *http.Request) {
	openAPIOnce.Do(func() { openAPIJSON = OpenAPIJSON() })
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Write(openAPIJSON)
}

// OpenAPIJSON is the description as committed in docs/openapi.json.
func OpenAPIJSON() []byte {
	b, _ := json.MarshalIndent(OpenAPI(), "", "  ")
	return append(b, '\n')
}

// OpenAPI is the KYC API's OpenAPI 3.1 description.
func OpenAPI() map[string]any {
	paths := map[string]map[string]any{}
	errReply := map[string]any{"description": "A refusal: code and detail; many also say state and field", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/KYCError"}}}}
	for _, op := range openAPIOps {
		item := paths[op.Path]
		if item == nil {
			item = map[string]any{}
			paths[op.Path] = item
		}
		reply := map[string]any{"type": "object"}
		if op.Reply != "" {
			reply = map[string]any{"$ref": "#/components/schemas/KYC" + op.Reply}
		}
		o := map[string]any{
			"operationId": "kyc_" + strings.ToLower(op.Method) + strings.NewReplacer("/v1/kyc", "", "/", "_", "{", "", "}", "", "-", "_", ".", "_").Replace(op.Path),
			"summary":     op.Summary, "tags": []string{"kyc"}, "x-pypsx-kyc-keys": op.Keys,
			"responses": map[string]any{
				strconv.Itoa(op.OK): map[string]any{"description": "OK", "content": map[string]any{"application/json": map[string]any{"schema": reply}}},
				"default":           errReply,
			},
		}
		if op.Path != "/v1/kyc/openapi.json" { // the public read
			o["security"] = []any{map[string][]string{"OrgApiKeyId": {}, "OrgApiSecret": {}}}
		}
		var params []any
		for _, seg := range strings.Split(op.Path, "/") {
			if strings.HasPrefix(seg, "{") {
				params = append(params, map[string]any{"name": strings.Trim(seg, "{}"), "in": "path", "required": true, "schema": map[string]string{"type": "string"}})
			}
		}
		if params != nil {
			o["parameters"] = params
		}
		if op.Body != nil {
			schema := obj(op.Required, op.Body)
			schema["additionalProperties"] = false
			o["requestBody"] = map[string]any{"content": map[string]any{"application/json": map[string]any{"schema": schema}}}
		}
		item[strings.ToLower(op.Method)] = o
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{"title": "pyPSX KYC API", "version": "1.0.0",
			"description": "Open a CDC and brokerage account for your users. Base URL https://brokerapi.pypsx.com. pyPSX's hosted page is served from https://kyc.pypsx.com. x-pypsx-kyc-keys says which KYC keys an operation is for: hosted; direct (keys without the hosted page, not offered in production)."},
		"servers": []any{map[string]string{"url": "https://brokerapi.pypsx.com"}},
		"paths":   paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"OrgApiKeyId":  map[string]string{"type": "apiKey", "in": "header", "name": "PYPSX-ORG-API-KEY-ID"},
				"OrgApiSecret": map[string]string{"type": "apiKey", "in": "header", "name": "PYPSX-ORG-API-SECRET-KEY"},
			},
			"schemas": map[string]any{
				"KYCError":           obj([]string{"code", "detail"}, map[string]string{"code": "string", "detail": "string", "state": "string", "field": "string", "complete": "boolean"}),
				"KYCApplication":     kycApplicationSchema(),
				"KYCRemark":          kycRemarkSchema(),
				"KYCWebhookEvent":    kycWebhookEventSchema(),
				"KYCJourney":         kycJourneySchema(),
				"KYCStatusCheck":     kycStatusCheckSchema(),
				"KYCElementsSession": obj([]string{"session", "expires_at", "script", "integrity"}, map[string]string{"session": "string", "expires_at": "string", "script": "string", "integrity": "string"}),
				"KYCHandoff":         obj([]string{"url", "expires_in"}, map[string]string{"url": "string", "expires_in": "integer", "stage": "string"}),
				"KYCLegalDocuments":  obj([]string{"documents", "forms"}, map[string]string{"documents": "array", "forms": "array"}),
			},
		},
	}
}

// described adds a description to each named property of an obj schema.
func described(schema map[string]any, descriptions map[string]string) map[string]any {
	props := schema["properties"].(map[string]any)
	for k, d := range descriptions {
		if p, ok := props[k].(map[string]string); ok {
			props[k] = map[string]string{"type": p["type"], "description": d}
		}
	}
	return schema
}

// kycApplicationSchema is GET /applications/{id}: the fields every partner reads (owner,
// 2026-12-09: the description had only id, status, account_type and broker_code, and said
// nothing of remarks, corrections or the resolved id).
func kycApplicationSchema() map[string]any {
	s := described(obj([]string{"id", "status", "account_type", "broker_code"}, map[string]string{
		"id": "string", "status": "string", "account_type": "string", "broker_code": "string", "broker_name": "string",
		"stage_key": "string", "stage": "string", "cdc_status": "string", "cdc_reference": "string",
		"resolved_application_id": "string",
	}), map[string]string{
		"status":                  "AWAITING_CNIC, IN_PROGRESS, BIOMETRIC_PENDING, SUBMITTED, COMPLETED, REJECTED or FAILED. An application started in the secure fields (before 2026-12-08) is read in a masked view: in_progress, submitting, submitted, under_review, needs_correction, approved or rejected. needs_correction while CDC lists a correction, even when cdc_status says Approval Pending at Intermediary.",
		"stage_key":               "The masked view's stage: action_required while CDC asks for corrections.",
		"cdc_status":              "CDC's status of the application, in CDC's words.",
		"cdc_reference":           "CDC's reference for the application.",
		"resolved_application_id": "Present when the id asked for was made before the CNIC and stands for an earlier application of the same user: keep this id.",
	})
	s["properties"].(map[string]any)["remarks"] = map[string]any{"type": "array", "items": map[string]string{"$ref": "#/components/schemas/KYCRemark"},
		"description": "CDC's corrections and the broker request's remarks. While CDC asks for corrections the journey's submit_corrections is enabled: the user corrects them on the onboarding page (a new handoff link) and pyPSX sends them to CDC."}
	s["properties"].(map[string]any)["status_check"] = statusCheckRef()
	return s
}

func kycRemarkSchema() map[string]any {
	return described(obj([]string{"source", "note"}, map[string]string{"source": "string", "section": "string", "field": "string", "note": "string", "history": "boolean"}), map[string]string{
		"source":  "cdc, or broker_request for the broker's remarks.",
		"field":   "The question CDC asks to correct, in CDC's words (e.g. Father's/Husband's Name).",
		"note":    "CDC's note. Digits and emails are hidden in the masked view.",
		"history": "true when CDC no longer asks about it (the application was approved or rejected with it). Absent means false: the correction is open.",
	})
}

func kycWebhookEventSchema() map[string]any {
	return described(obj([]string{"event_id", "event", "application_id", "status", "stage", "timestamp"}, map[string]string{
		"event_id": "string", "event": "string", "application_id": "string", "status": "string", "stage": "string", "timestamp": "string",
	}), map[string]string{
		"event":     "kyc.application.created, submitted, needs_correction, approved, rejected, action_required, linked, or kyc.test.",
		"status":    "in_progress, submitted, under_review, needs_correction, approved or rejected; agrees with the event.",
		"stage":     "The journey's stage.",
		"timestamp": "RFC 3339, UTC. The body is signed: X-PyPSX-Signature t=<unix seconds>,v1=<HMAC-SHA256 of <t>.<raw body>>.",
	})
}

// kycJourneySchema is GET /applications/{id}/journey's answer, as far as the description goes.
func kycJourneySchema() map[string]any {
	s := obj(nil, map[string]string{"next": "string", "canonical": "object"})
	s["properties"].(map[string]any)["status_check"] = statusCheckRef()
	return s
}

// statusCheckRef is status_check on a submitted application (status_check.go, owner 2026-12-13).
func statusCheckRef() map[string]any {
	return map[string]any{"$ref": "#/components/schemas/KYCStatusCheck"}
}

// kycStatusCheckSchema: reading a submitted application asks CDC for its status.
func kycStatusCheckSchema() map[string]any {
	s := described(obj([]string{"checking", "checked_at"}, map[string]string{"checking": "boolean", "checked_at": "string"}), map[string]string{
		"checking":   "true while pyPSX reads the application's status on CDC. Reading a submitted application starts that read when the last one is older than 10 minutes; it takes about a minute. Read the application again afterwards, or wait for the webhook.",
		"checked_at": "When pyPSX last read the application on CDC (RFC 3339), or null.",
	})
	s["description"] = "Present only on a submitted application (status SUBMITTED)."
	return s
}

func obj(required []string, props map[string]string) map[string]any {
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	p := map[string]any{}
	for _, k := range keys {
		p[k] = map[string]string{"type": props[k]}
	}
	out := map[string]any{"type": "object", "properties": p}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}
