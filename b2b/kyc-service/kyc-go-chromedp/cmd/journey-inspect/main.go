// Command journey-inspect uses owner-supplied test identities only. New-account
// inspection can request verification codes but never calls Register or Reset.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"io"
	"log"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

type identity struct {
	CNIC     string `json:"cnic"`
	Password string `json:"password"`
	Kind     string `json:"kind"`
}
type fixture struct {
	IDs    []identity `json:"test_ids"`
	Emails []string   `json:"emails"`
	Mobile string     `json:"mobile"`
}
type field struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Required bool   `json:"required"`
	Locked   bool   `json:"locked"`
}
type result struct {
	Routes              []string           `json:"routes,omitempty"`
	Index               int                `json:"index"`
	Path                string             `json:"path"`
	Code                string             `json:"code"`
	LoginOK             bool               `json:"login_ok"`
	CodesRequested      bool               `json:"codes_requested"`
	AccountCreated      bool               `json:"account_created"`
	AccountType         string             `json:"account_type,omitempty"`
	BrokerRelationships int                `json:"broker_relationships"`
	Pages               map[string][]field `json:"pages"`
}
type currentReader interface {
	ReadCurrentPageSchema(context.Context, string) ([]cgp.PageSchemaItem, error)
}

// This gate is independent of the CLI flags. There is no final-registration or
// password-reset operation available, including if a caller accidentally adds one.
type inspectSession struct{ cgp.Session }

func (s inspectSession) Submit(ctx context.Context, spec cgp.SubmitSpec) (cgp.SubmitResult, error) {
	if (spec.PageID != "63" && spec.PageID != "65") || spec.Request != "Next" {
		return cgp.SubmitResult{}, errors.New("inspection forbids final registration, reset and other writes")
	}
	return s.Session.Submit(ctx, spec)
}
func safeFields(items []cgp.PageSchemaItem) []field {
	out := []field{}
	for _, v := range items {
		if v.Visible {
			out = append(out, field{v.ID, v.Kind, v.Required, v.Readonly})
		}
	}
	return out
}
func main() {
	ids := flag.String("ids", "", "ignored local fixture")
	report := flag.String("report", "", "safe local JSON report")
	resetOnly := flag.Bool("reset-schema-only", false, "read password-recovery fields without sending codes or resetting")
	send := flag.Bool("send-codes", false, "allow page-65 Next to request real verification codes; never Register")
	flag.Parse()
	log.SetOutput(io.Discard)
	if *resetOnly {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		pool := browser.NewPool(1, browser.Config{Headless: true})
		defer pool.Close()
		provider := &steps.BrowserSignupSessionProvider{Pool: pool, Endpoints: cgp.DefaultEndpoints(), StartPath: func(string) string { return cgp.ResetPasswordURL() }}
		defer provider.CloseAll()
		win, e := provider.Begin(ctx, "recovery-inspection", "")
		if e != nil {
			fail("recovery page unavailable")
		}
		reader, ok := win.Session.(currentReader)
		if !ok {
			fail("recovery inspection unavailable")
		}
		items, e := reader.ReadCurrentPageSchema(ctx, "P94_")
		if e != nil {
			fail("recovery fields unavailable")
		}
		json.NewEncoder(os.Stdout).Encode(map[string]any{"path": "recovery", "codes_requested": false, "password_changed": false, "fields": safeFields(items)})
		return
	}
	raw, e := os.ReadFile(*ids)
	var f fixture
	if e != nil || json.Unmarshal(raw, &f) != nil || len(f.IDs) != 2 {
		fail("invalid local inspection fixture")
	}
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	out := []result{}
	for i, id := range f.IDs {
		out = append(out, inspect(pool, id, f, i+1, *send))
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	if *report != "" {
		if os.WriteFile(*report, b, 0600) != nil {
			fail("could not save safe report")
		}
	}
	os.Stdout.Write(b)
	os.Stdout.WriteString("\n")
}
func fail(s string) { os.Stderr.WriteString(s + "\n"); os.Exit(1) }
func inspect(pool *browser.Pool, id identity, f fixture, index int, send bool) (r result) {
	r = result{Index: index, Path: id.Kind, Pages: map[string][]field{}}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if id.Kind == "existing" {
		provider := &steps.BrowserIdentitySessionProvider{Pool: pool, Endpoints: cgp.DefaultEndpoints()}
		sess, inst, release, e := provider.OpenLive(ctx, id.CNIC, id.Password)
		if e != nil {
			r.Code = "login_unavailable"
			return
		}
		defer release()
		r.LoginOK = true
		home, e := sess.Get(ctx, cgp.HomePath+"?session="+inst)
		if e != nil {
			r.Code = "home_unavailable"
			return
		}
		state, e := cgp.ParseHome(home, inst)
		if e != nil {
			r.Code = "home_unavailable"
			return
		}
		r.BrokerRelationships = len(state.Applications)
		seen := map[string]bool{}
		for _, m := range regexp.MustCompile(`/centralized-gateway-portal/([a-z][a-z0-9-]+)`).FindAllStringSubmatch(home, -1) {
			seen[m[1]] = true
		}
		for route := range seen {
			r.Routes = append(r.Routes, route)
		}
		sort.Strings(r.Routes)
		if state.AccountType == "ASN" || state.AccountType == "NOR" {
			r.AccountType = state.AccountType
		}
		if url := state.Links["62"]; url != "" {
			items, e := sess.ReadPageSchema(ctx, url, "P62_", nil)
			if e == nil {
				r.Pages["broker_connection"] = safeFields(items)
			} else {
				r.Code = "broker_schema_unavailable"
			}
		}
		return
	}
	if id.Kind != "new" || len(f.Emails) == 0 || f.Mobile == "" {
		r.Code = "fixture_incomplete"
		return
	}
	provider := &steps.BrowserSignupSessionProvider{Pool: pool, Endpoints: cgp.DefaultEndpoints()}
	defer provider.CloseAll()
	win, e := provider.Begin(ctx, id.CNIC, "")
	if e != nil {
		r.Code = "registration_unavailable"
		return
	}
	reader, ok := win.Session.(currentReader)
	if !ok {
		r.Code = "inspection_unavailable"
		return
	}
	items, e := reader.ReadCurrentPageSchema(ctx, "P63_")
	if e == nil {
		r.Pages["registration_details"] = safeFields(items)
	}
	if !send {
		return
	}
	flow := cgp.SignupFlow{S: inspectSession{win.Session}}
	sc, e := flow.SubmitIdentity(ctx, cgp.SignupContext{CNIC: id.CNIC, Email: f.Emails[0], Mobile: f.Mobile, IntermediaryCode: cgp.DefaultEndpoints().Intermediary})
	if e != nil {
		r.Code = "registration_details_refused"
		if strings.Contains(strings.ToLower(e.Error()), "already exist") {
			r.Code = "account_already_exists"
		}
		if strings.Contains(strings.ToLower(e.Error()), "already in process") {
			r.Code = "registration_already_pending"
		}
		return
	}
	items, e = reader.ReadCurrentPageSchema(ctx, "P65_")
	if e == nil {
		r.Pages["choose_password"] = safeFields(items)
	}
	var entropy [4]byte
	rand.Read(entropy[:])
	password := "Qz!" + hex.EncodeToString(entropy[:]) + "12"
	_, e = flow.SubmitPassword(ctx, sc, password)
	if e != nil {
		r.Code = "verification_page_unavailable"
		return
	}
	r.CodesRequested = true
	items, e = reader.ReadCurrentPageSchema(ctx, "P66_")
	if e != nil || len(items) == 0 {
		r.Code = "verification_schema_unavailable"
		return
	}
	r.Pages["registration_codes"] = safeFields(items)
	// Deliberately stop here. Never call flow.Register, resend or Reset.
	return
}
