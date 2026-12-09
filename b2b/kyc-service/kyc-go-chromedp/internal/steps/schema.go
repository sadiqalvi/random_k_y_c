package steps

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Schema reads live page schema / NADRA autofill (Wave 3).
//
//	sub_step=nadra|prefill  — fetch_nadra_autofill (write-once portal facts)
//	sub_step=schema         — ReadPageSchema for page/step (default page 52 step 1)
//	sub_step=form_pages     — NADRA autofill, then every form page in one window
//	                          (owner, 2026-10-28: read them all once, fill them all,
//	                          then go offline; never page by page)
type schemaPayload struct {
	Password string `json:"password"`
	SubStep  string `json:"sub_step,omitempty"`
	Instance string `json:"instance,omitempty"`
	Page     string `json:"page,omitempty"`
	Step     string `json:"step,omitempty"`
	// OfflineAfter closes the CDC window after the NADRA read (set only on the
	// read queued right after the IBAN is verified).
	OfflineAfter bool              `json:"offline_after,omitempty"`
	SetItems     map[string]string `json:"set_items,omitempty"`
	URL          string            `json:"url,omitempty"` // optional live resume URL
	Prefix       string            `json:"prefix,omitempty"`
}

// Schema returns the live schema / NADRA prefill handler.
func Schema(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p schemaPayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.SubStep == "" {
			p.SubStep = "nadra"
		}
		if p.Password == "" {
			return worker.Terminal("schema: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("schema: application not found")
		}

		factsRaw, _ := st.GetPortalFacts(ctx, job.Tenant, job.ApplicationID)
		facts := store.FactsFromJSON(factsRaw)
		currentType := app.AccountType
		if t, _ := facts["account_type"].(string); t != "" {
			currentType = t
		}

		switch p.SubStep {
		case "hub_forward_probe":
			return hubForwardProbe(ctx, prov, st, job, app, p.Password)
		case "consent":
			return readConsent(ctx, prov, st, job, p.Page, p.Password)
		case "nadra", "prefill", "autofill":
			if cached, ok := store.NadraCacheUsable(facts, currentType); ok {
				b, _ := json.Marshal(map[string]any{
					"ok": true, "sub_step": "nadra", "cached": true, "nadra": cached,
					"portal_facts": facts,
				})
				setJobResult(ctx, st, job.ID, string(b))
				return nil
			}
			sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
			if err != nil {
				if isBadCredentials(err) {
					return worker.Terminal("schema: CGP login failed (bad credentials?)")
				}
				return err
			}
			defer release()
			p.Instance = preferInstance(instance, p.Instance)
			flow := cgp.PersonalFlow{S: sess}
			pf, err := flow.FetchPersonalPrefill(ctx, app.CNIC, p.Instance)
			if err != nil {
				return classify(err)
			}
			nadra := nadraFromPrefill(pf)
			incoming := map[string]any{"nadra": nadra}
			if pf.AccountType != "" {
				incoming["account_type"] = pf.AccountType
			}
			merged, _ := st.MergeAndStorePortalFacts(ctx, job.Tenant, job.ApplicationID, incoming)
			b, _ := json.Marshal(map[string]any{
				"ok": true, "sub_step": "nadra", "cached": false, "nadra": nadra,
				"portal_facts": store.FactsFromJSON(merged),
			})
			setJobResult(ctx, st, job.ID, string(b))
			// The read queued right after the IBAN ends verification: go offline. A
			// read for a later change keeps its window (the loading screen covers a reopen).
			if p.OfflineAfter && !store.NadraBlank(nadra) {
				if c, ok := prov.(interface{ CloseWindow(string) }); ok {
					c.CloseWindow(SessionKey(job.Tenant, app.CNIC))
				}
			}
			return updatePrefillProgress(ctx, st, job.Tenant, job.ApplicationID, pf)

		case "form_pages":
			return readFormPages(ctx, prov, st, job, app, facts, currentType, p)

		case "schema", "page_schema", "live":
			sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
			if err != nil {
				if isBadCredentials(err) {
					return worker.Terminal("schema: CGP login failed (bad credentials?)")
				}
				return err
			}
			defer release()
			p.Instance = preferInstance(instance, p.Instance)
			page, step, prefix, url := resolveSchemaTarget(p, app.CNIC, p.Instance)
			if page == "62" && p.URL == "" {
				home, e := readHome(ctx, sess, p.Instance)
				if e != nil {
					return e
				}
				url = home.Links["62"]
				if url == "" {
					return worker.Terminal("CDC has not offered the broker question page; review required")
				}
			}
			items, err := cgp.MapSchema(ctx, sess, url, prefix, p.SetItems)
			if err != nil {
				return classify(err)
			}
			b, _ := json.Marshal(map[string]any{
				"ok": true, "sub_step": "schema",
				"page": page, "step": step, "items": items,
				"requirements": journey.Fields("schema:"+page+":"+step, items, cdcmap.FromContext(ctx)),
				"nadra":        facts["nadra"], "portal_facts": facts,
			})
			setJobResult(ctx, st, job.ID, string(b))
			return nil

		default:
			return worker.Terminal("schema: unknown sub_step " + p.SubStep)
		}
	}
}

// FormPages are the Sahulat form's CDC pages (personal 52.1-2, profession 54.1,
// nominee 54.3, zakat 54.4, FATCA 55.1, due diligence 55.2), in CDC's order.
var FormPages = [][2]string{{"52", "1"}, {"52", "2"}, {"54", "1"}, {"54", "3"}, {"54", "4"}, {"55", "1"}, {"55", "2"}}

// readFormPages reads NADRA's details and then each form page's fields in the
// same window, so the whole form is filled from one visit. Read only: nothing is
// typed or submitted. A page that reads empty (CDC did not render it) is left
// out, so the form keeps its last good reading for that page instead of losing
// every field; the job fails only when no page could be read.
func readFormPages(ctx context.Context, prov IdentitySessionProvider, st store.Store, job store.Job, app store.Application, facts map[string]any, currentType string, p schemaPayload) error {
	sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
	if err != nil {
		if isBadCredentials(err) {
			return worker.Terminal("schema: CGP login failed (bad credentials?)")
		}
		return err
	}
	defer release()
	p.Instance = preferInstance(instance, p.Instance)
	nadra, fresh := map[string]any(nil), false
	var pf cgp.PersonalPrefill
	if cached, ok := store.NadraCacheUsable(facts, currentType); ok {
		nadra = cached
	} else {
		pf, err = (cgp.PersonalFlow{S: sess}).FetchPersonalPrefill(ctx, app.CNIC, p.Instance)
		if err != nil {
			return classify(err)
		}
		nadra, fresh = nadraFromPrefill(pf), true
		incoming := map[string]any{"nadra": nadra}
		if pf.AccountType != "" {
			incoming["account_type"] = pf.AccountType
		}
		if _, err := st.MergeAndStorePortalFacts(ctx, job.Tenant, job.ApplicationID, incoming); err != nil {
			return err
		}
	}
	pages, missing := map[string][]cgp.PageSchemaItem{}, []string{}
	for _, target := range FormPages {
		page, step, prefix, url := resolveSchemaTarget(schemaPayload{Page: target[0], Step: target[1]}, app.CNIC, p.Instance)
		items, err := cgp.MapSchema(ctx, sess, url, prefix, nil)
		if err != nil || len(items) == 0 {
			missing = append(missing, page+"."+step)
			continue
		}
		pages[page+"."+step] = items
	}
	if len(pages) == 0 {
		return fmt.Errorf("schema: no form page could be read (%v)", missing)
	}
	// reader 2: CDC's display-only items are recorded too (api formReader).
	b, _ := json.Marshal(map[string]any{"ok": true, "sub_step": "form_pages", "reader": 2, "pages": pages, "missing": missing, "nadra": nadra})
	setJobResult(ctx, st, job.ID, string(b))
	if p.OfflineAfter && !store.NadraBlank(nadra) {
		if c, ok := prov.(interface{ CloseWindow(string) }); ok {
			c.CloseWindow(SessionKey(job.Tenant, app.CNIC))
		}
	}
	if fresh {
		return updatePrefillProgress(ctx, st, job.Tenant, job.ApplicationID, pf)
	}
	return nil
}

func nadraFromPrefill(pf cgp.PersonalPrefill) map[string]any {
	opts := map[string]any{}
	for k, pairs := range pf.Options {
		list := make([]map[string]string, 0, len(pairs))
		for _, p := range pairs {
			list = append(list, map[string]string{"code": p[0], "label": p[1]})
		}
		opts[k] = list
	}
	return map[string]any{
		"full_name":           pf.Aksa.FullName,
		"father_husband_name": pf.Aksa.FatherHusbandName,
		"current_address":     pf.Aksa.CurrentAddress,
		"permanent_address":   pf.Aksa.PermanentAddress,
		"birthplace":          pf.Aksa.Birthplace,
		"personal":            pf.Values,
		"personal_options":    opts,
		"readonly":            pf.Readonly,
		"required":            pf.Required,
		"account_type":        pf.AccountType,
	}
}

func resolveSchemaTarget(p schemaPayload, cnic, instance string) (page, step, prefix, url string) {
	page = p.Page
	if page == "" {
		page = "52"
	}
	step = p.Step
	if step == "" {
		step = "1"
	}
	prefix = p.Prefix
	if prefix == "" {
		prefix = "P" + page + "_"
	}
	url = p.URL
	if url == "" && page == "52" {
		url = "/cdc/cgp/r/centralized-gateway-portal/personal-info?p52_uin=" + cnic +
			"&p52_current_step=" + step + "&session=" + instance
	}
	if url == "" && (page == "54" || page == "55") {
		path := cgp.ProfessionPage
		if page == "55" {
			path = cgp.FatcaPage
		}
		url = path + "?p" + page + "_uin=" + cnic + "&p" + page + "_current_step=" + step + "&session=" + instance
	}
	if url == "" && page == "56" { // the document hub, read only (2026-10-30)
		url = cgp.HubPath + "?session=" + instance
	}
	return page, step, prefix, url
}

// SchemaLane is the live-read lane: NADRA autofill (page 52.1) and a page's live
// schema. Reads only — it never submits.
func SchemaLane(d Deps) worker.Lane {
	return formLane("page-52-nadra-schema", "page 52 NADRA autofill + live page schema", "schema", Schema(d.Identity, d.Store))
}
