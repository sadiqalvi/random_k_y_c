// cdcmap-build inventories the existing reviewed Go contract and the captured
// ASN schema. It is a local migration tool, never a live CDC probe or repair.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

var fieldID = regexp.MustCompile(`^P([0-9]+)_[A-Z0-9_]+$`)

func main() {
	pages, err := buildPages()
	if err != nil {
		panic(err)
	}
	if err := writePages(pages); err != nil {
		panic(err)
	}
}

// knownLists are other lists CDC has shown for a control, recorded by the nightly walk
// and checked against the captured one: the same choices, so no change to report.
//
// The mailing city (known-issues #546): the captured 405 cities with Tandlianwala's code
// written 0401 instead of 401 (2026-12-08, 12-19 to 12-21), and with both (2026-12-22
// 04:00). On 2026-12-22 12:30 PKT CDC showed the captured list again (2009 and 9899).
var knownLists = []struct {
	page, field string
	steps       []string
	digests     []string
}{
	{"52", "P52_CURRENT_MAILING_CITY", []string{"52.2", "NOR:52.2"}, []string{
		"95ffad4cb0444503714bb4c2a5f8566dffdbb1fba0a57174b0363784def95b86",
		"4935fd03124872fa168e7c906e3e50ed31868f27720dbc03bec857e7c28969be"}},
}

// buildPages is the inventory, without writing: run twice on one tree it gives the
// same pages (#469, repeatability test TestBuildIsRepeatable).
func buildPages() (map[string]cdcmap.Page, error) {
	// Live read-only capture, 2026-10-28: the hub returns pFlowStepId=56.
	// 67 is the signed upload-cnic-front dialog, not the hub's actual page ID.
	routes := map[string]string{"1": "home", "50": "profile-validation", "52": "personal-info", "54": "other-details", "55": "risk-profiling", "56": "investor-documents", "62": "cgp-asset-class", "63": "signup-1", "65": "signup-2", "66": "signup-3", "94": "cgp-reset-password", "9999": "login", "107": "cgp-reset-password-2", "134": "intermediary-document-view-internal"}
	pages := map[string]cdcmap.Page{}
	ensure := func(id string) cdcmap.Page {
		if p, ok := pages[id]; ok {
			return p
		}
		p := cdcmap.Page{ID: id, Fields: map[string]cdcmap.Field{}, Actions: map[string]cdcmap.Action{}}
		if route := routes[id]; route != "" {
			p.Path = "/cdc/cgp/r/centralized-gateway-portal/" + route
		} else {
			p.DynamicURL = true
		}
		pages[id] = p
		return p
	}
	for id := range routes {
		ensure(id)
	}
	for _, id := range []string{"67", "69", "70", "71", "72", "73", "74", "75", "76", "79", "80", "81", "82", "86", "90", "113", "116", "117", "118", "119", "120", "139", "146"} {
		ensure(id)
	}
	// Existing page 50 uses semantic keys. Keep these stable across inventory runs.
	p50, _ := cdcmap.Baseline().Page("50")
	// A copy as shipped: the loops below write into the page's maps, which are the
	// process-wide baseline's own (#469: restoring p50 itself kept their edits).
	reviewed50, err := json.Marshal(p50)
	if err != nil {
		return nil, err
	}
	pages["50"] = p50
	set, err := parser.ParseDir(token.NewFileSet(), "internal/cgp", func(f os.FileInfo) bool { return !strings.HasSuffix(f.Name(), "_test.go") }, 0)
	if err != nil {
		return nil, err
	}
	for _, pkg := range set {
		for _, file := range pkg.Files {
			ast.Inspect(file, func(n ast.Node) bool {
				if s, ok := n.(*ast.BasicLit); ok && s.Kind == token.STRING {
					value, _ := strconv.Unquote(s.Value)
					if m := fieldID.FindStringSubmatch(value); m != nil {
						p := ensure(m[1])
						key := value
						if m[1] == "50" {
							key = strings.ToLower(strings.TrimPrefix(value, "P50_"))
						}
						if _, exists := p.Fields[key]; !exists {
							p.Fields[key] = cdcmap.Field{Name: value, Kind: "input"}
						}
						pages[p.ID] = p
					}
				}
				c, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				t, ok := c.Type.(*ast.Ident)
				if !ok || t.Name != "SubmitSpec" {
					return true
				}
				vals := map[string]string{}
				for _, el := range c.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						key, ok := kv.Key.(*ast.Ident)
						if !ok {
							continue
						}
						switch v := kv.Value.(type) {
						case *ast.BasicLit:
							vals[key.Name], _ = strconv.Unquote(v.Value)
						case *ast.Ident:
							if key.Name == "ExpectRedirect" {
								vals[key.Name] = v.Name
							}
						}
					}
				}
				if vals["PageID"] != "" && vals["Request"] != "" {
					p := ensure(vals["PageID"])
					p.Actions[vals["Request"]] = cdcmap.Action{Request: vals["Request"], Success: vals["Expect"], Redirect: vals["ExpectRedirect"] == "true"}
					pages[p.ID] = p
				}
				return true
			})
		}
	}
	schema, err := reference.Load("ASN")
	if err != nil {
		return nil, err
	}
	for step, items := range schema.Pages {
		id := strings.Split(step, ".")[0]
		p := ensure(id)
		for name, captured := range items {
			if !fieldID.MatchString(name) {
				continue
			}
			key := name
			if id == "50" {
				key = strings.ToLower(strings.TrimPrefix(name, "P50_"))
			}
			f, ok := p.Fields[key]
			if !ok {
				f = cdcmap.Field{Name: name, Kind: "input"}
			}
			if f.Variants == nil {
				f.Variants = map[string]cdcmap.Control{}
			}
			control := cdcmap.Control{Kind: captured.Kind, Required: captured.Required, Readonly: captured.ReadOnly, Visible: captured.Visible}
			if len(captured.Options) > 0 {
				control.OptionsSource = name
				options := cdcmap.RealOptions(captured.Options)
				sort.Strings(options)
				b, _ := json.Marshal(options)
				digest := sha256.Sum256(b)
				control.OptionsDigest = hex.EncodeToString(digest[:])
			}
			f.Variants[step] = control
			p.Fields[key] = f
		}
		pages[id] = p
	}
	for _, group := range []struct {
		page, controller string
		rules            map[string]reference.Conditional
	}{
		{"54", "P54_PROFESSION_OCCUPATION_INDUSTRY", schema.OccupationConditionals},
		{"54", "P54_ZAKAT_STATUS", schema.ZakatConditionals},
	} {
		p := pages[group.page]
		keys := make([]string, 0, len(group.rules))
		for key := range group.rules {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			r := group.rules[key]
			p.Conditions = append(p.Conditions, cdcmap.Condition{Controller: group.controller, Choice: key, Reveals: r.VisibleFields, Required: r.RequiredVisible, Readonly: r.ReadOnlyVisible})
		}
		pages[group.page] = p
	}
	// Page 52 shows some items for some profiles only: on 52.1 salutation,
	// father/husband relationship and marital status, on 52.2 the permanent
	// address block. They were in the captured ASN schema and absent on the
	// owner's Sahulat profile, read live 2026-10-28 and 2026-10-29 (the detector
	// called them removed and held every write to 52). CDC decides them from the
	// person's record, not from an answer, so they are conditional here: neither
	// their absence nor their requiredness is a change.
	p52 := pages["52"]
	p52.Conditions = append(p52.Conditions, cdcmap.Condition{Controller: "P52_UIN", Choice: "cdc_profile_record",
		Reveals: []string{"P52_FATHER_HUSBAND_RELATIONSHIP", "P52_MARITAL_STATUS", "P52_PERMANENT_ADDRESS", "P52_PERMANENT_CITY",
			"P52_PERMANENT_COUNTRY", "P52_PERMANENT_PROVINCE", "P52_PERMANENT_PROVINCE_CODE", "P52_SALUTATION"}})
	pages["52"] = p52
	p55 := pages["55"]
	keys := make([]string, 0, len(schema.FatcaConditionals))
	for key := range schema.FatcaConditionals {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		r := schema.FatcaConditionals[key]
		p55.Conditions = append(p55.Conditions, cdcmap.Condition{Controller: key, Choice: "Y", Reveals: r.Reveals})
	}
	// 55.1's forward button: Next_FATCA in the earlier capture; on 2026-10-29 a
	// read-only page read showed only "Proceed to Next Step" (Proceed_mobile_FATCA,
	// shown), a hidden "Next Step" (Proceed_mobile_1_FATCA) and Save As Draft, and
	// Next_FATCA nowhere in the page. The same action under CDC's new name.
	next := p55.Actions["Next_FATCA"]
	next.Alternatives = []string{"Proceed_mobile_FATCA"}
	p55.Actions["Next_FATCA"] = next
	pages["55"] = p55
	// Page 86's Submit button sends request Update (read 2026-10-30 from the
	// owner's own browser, Fiddler, a correction resubmit of a reopened
	// application: button "Submit", apex.submit({request:'Update'})); the
	// runner's Submit was on no button and the job was held. Same action, CDC's
	// other name.
	p86 := pages["86"]
	if decl, ok := p86.Actions["Submit"]; ok {
		decl.Alternatives = []string{"Update"}
		p86.Actions["Submit"] = decl
	}
	pages["86"] = p86
	// Display-only field observed on the real document hub, 2026-10-28.
	hub := pages["56"]
	hub.Fields["P56_NEW_1"] = cdcmap.Field{Name: "P56_NEW_1", Kind: "state"}
	pages["56"] = hub
	// Page 62 as opened from the hub's "Submit Asset Class" (CDC's new order),
	// read live 2026-10-30 (steps.hubForwardProbe; the first 60 items in page
	// order, hidden ones included, names only). The intermediary category is
	// P62_INTERMEDIARY_CATEGORY_STP here; P62_INTERMEDIARY_CATEGORY (the page
	// opened after approval) stays for accounts approved earlier.
	p62 := pages["62"]
	for _, name := range p62HubRead {
		if _, ok := p62.Fields[name]; !ok {
			p62.Fields[name] = cdcmap.Field{Name: name, Kind: "input"}
		}
	}
	// The same page read whole on 2026-10-31 by the daily walk's press of the
	// hub's "Submit Asset Class" (owner's test account: form and documents
	// saved, not submitted; nothing sent, the page matched the names above).
	// The walk records it as sub-step 62.1 (cgp.HubBrokerStep), so the shape of
	// its 11 visible controls is compared every day. Six hidden items the first
	// read's 60 names missed. No list digest for the broker list
	// (P62_INTERMEDIARY_NAME): CDC adds brokers, and a changed list would hold
	// every submission; the submission checks the application's broker by code.
	for _, name := range p62HubHidden {
		if _, ok := p62.Fields[name]; !ok {
			p62.Fields[name] = cdcmap.Field{Name: name, Kind: "state"}
		}
	}
	for name, control := range p62HubShape {
		f := p62.Fields[name]
		if f.Variants == nil {
			f.Variants = map[string]cdcmap.Control{}
		}
		if control.OptionsDigest != "" {
			control.OptionsSource = name
		}
		f.Variants[cgp.HubBrokerStep] = control
		p62.Fields[name] = f
	}
	// Page 62's read-only view of a broker request CDC has recorded (live
	// 2026-10-30: read-only walk of a test account whose request was sent,
	// known-issues #258; the owner's account after "Submit Profile" without
	// the declaration, #268). Two states, same controls: "recorded" (Submit
	// Profile shown, opens the declaration; Submit Update Request hidden) and
	// "sent" (only Submit Update Request). Read for status and remarks, never
	// sent. steps.sentRequestView recognises it by the consent names below.
	for _, name := range p62RequestView {
		if _, ok := p62.Fields[name]; !ok {
			p62.Fields[name] = cdcmap.Field{Name: name, Kind: "state"}
		}
	}
	for _, choice := range []string{"recorded", "sent"} {
		p62.Conditions = append(p62.Conditions, cdcmap.Condition{Controller: cdcmap.RequestView, Choice: choice, Reveals: p62RequestView, Readonly: p62RequestView})
	}
	p62.Actions["Submit_Update"] = cdcmap.Action{Request: "Submit_Update", Redirect: true}
	pages["62"] = p62
	// Pages 52 and 55 drawn read-only for a submitted, locked application
	// (read-only walk 2026-10-30 of the test account "submitted-correction"):
	// choice lists as NAME_0 / NAME_1 / NAME_HIDDENVALUE, dates and lists as
	// NAME_1 / NAME_2. Recorded so that view is not read as removed questions.
	for id, names := range readOnlyView {
		p := pages[id]
		for _, name := range names {
			if _, ok := p.Fields[name]; !ok {
				p.Fields[name] = cdcmap.Field{Name: name, Kind: "state"}
			}
		}
		p.Conditions = append(p.Conditions, cdcmap.Condition{Controller: cdcmap.ReadOnlyView, Choice: "submitted", Reveals: names, Readonly: names})
		pages[id] = p
	}
	// Dialog routes (owner, 2026-10-30: every path is in the map). The signed
	// query stays CDC's (DynamicURL); the route is what pyPSX recognises
	// (cgp.SlugToPageID, cgp.AccountTypePage), so a renamed one is a change.
	// 71, 72 and 146 came in by the same table.
	for slug, id := range cgp.SlugToPageID {
		p := ensure(id)
		p.Path = "/cdc/cgp/r/centralized-gateway-portal/" + slug
		pages[id] = p
	}
	p113 := ensure("113")
	p113.Path = cgp.AccountTypePage
	pages["113"] = p113
	// Runtime-discovered dialog actions stay in reviewed code. Do not invent a
	// request or reconstruct a signed dialog URL from the inventory.
	for _, id := range []string{"1", "56", "139", "67", "69", "70", "71", "72", "73", "74", "75", "76", "79", "80", "81", "82", "116", "117", "118", "119", "120"} {
		p := ensure(id)
		p.DynamicActions = true
		pages[id] = p
	}
	// liveBrowserSession.Upload's reviewed selector is P<page>_FILE_NAME.
	// These names are built at runtime, so the AST string inventory misses them.
	for _, id := range []string{"67", "69", "70", "71", "72", "73", "74", "75", "76", "79", "80", "81", "82", "116", "117", "118", "119", "120"} {
		p := ensure(id)
		name := "P" + id + "_FILE_NAME"
		p.Fields[name] = cdcmap.Field{Name: name, Kind: "input"}
		pages[id] = p
	}
	p := pages["50"]
	p.Prerequisites = []string{"cdc_profile_exists"}
	pages["50"] = p
	// Zakat not applicable (status 7), read live 2026-11-07 on a Sahulat and a Normal
	// account: the religion is shown and required, whatever the account type, and the
	// link to the electronic affidavit (page 146). The earlier note here said Normal
	// only: wrong. The walk had read 9899 at status 7 but 2509 was compared with a map
	// that already knew the field.
	p54 := pages["54"]
	religion := p54.Fields["P54_ZAKAT_RELIGION"]
	religion.Name, religion.Kind = "P54_ZAKAT_RELIGION", "input"
	if religion.Variants == nil {
		religion.Variants = map[string]cdcmap.Control{}
	}
	religion.Variants["54.4"] = cdcmap.Control{Kind: "text", Required: true, Visible: true}
	p54.Fields["P54_ZAKAT_RELIGION"] = religion
	p54.Conditions = append(p54.Conditions, cdcmap.Condition{Controller: "P54_ZAKAT_STATUS", Choice: "7_affidavit", Reveals: []string{"P54_ZAKAT_RELIGION"}, Required: []string{"P54_ZAKAT_RELIGION"}})
	pages["54"] = p54
	// Off the account-opening path (Page.Outside), read 2026-11-08 behind links on
	// page 62: change password (107) and a document viewer (134). Recorded so a
	// reading of them is not a new page; never pressed.
	for _, id := range []string{"107", "134"} {
		p := ensure(id)
		p.Outside, p.DynamicURL = true, true
		pages[id] = p
	}
	p146 := ensure("146")
	p146.Fields["P146_RELIGION"] = cdcmap.Field{Name: "P146_RELIGION", Kind: "state"}
	p146.Actions["Submit"] = cdcmap.Action{Request: "Submit", Redirect: true}
	pages["146"] = p146
	// The Normal account (owner, 2026-11-06): its pages as read live, beside the
	// Sahulat shape (cdcmap/normal.go). Items only a Normal account's page has
	// become fields here; their Sahulat variants stay absent.
	var normal struct {
		Steps map[string][]cdcmap.ObservedControl `json:"steps"`
	}
	raw, err := os.ReadFile("internal/cdcmap/normal_reads.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &normal); err != nil {
		return nil, err
	}
	for step, controls := range normal.Steps {
		id := strings.Split(step, ".")[0]
		p := ensure(id)
		known := map[string]string{}
		for key, f := range p.Fields {
			known[f.Name] = key
		}
		for _, c := range controls {
			key, ok := known[c.ID]
			if !ok {
				// CDC's hidden bookkeeping items are never compared; only a
				// control the person sees becomes a new field.
				if !c.Visible {
					continue
				}
				key = c.ID
				if id == "50" {
					key = strings.ToLower(strings.TrimPrefix(c.ID, "P50_"))
				}
				p.Fields[key] = cdcmap.Field{Name: c.ID, Kind: "state", NormalOnly: true}
			}
			f := p.Fields[key]
			if f.Variants == nil {
				f.Variants = map[string]cdcmap.Control{}
			}
			f.Variants[cdcmap.VariantKey(cdcmap.AccountNormal, step)] = cdcmap.Control{Kind: c.Kind, Required: c.Required, Readonly: c.Readonly, Visible: c.Visible, OptionsDigest: c.OptionsDigest}
			p.Fields[key] = f
		}
		pages[id] = p
	}
	// Sahulat page 50 sub-steps 1 to 3 (known-issues #432, 2026-11-20): read by the
	// daily walk on the Sahulat test accounts, as plain "<step>" variants beside the
	// Normal ones. A control new to the map becomes a field (not Normal-only).
	// Presence only (not visible, not required): the step and its controls are known,
	// so a new, moved or Normal-only control drawn there is a change, but required,
	// kind and removal are not compared. Recording them as not required held page 50
	// on the walk's own readings (required_changed, deploy of 2026-11-20 15:49 PKT,
	// rolled back), and a Sahulat account with no CDC account type draws no mobile box.
	var sahulat struct {
		Steps map[string][]cdcmap.ObservedControl `json:"steps"`
	}
	if raw, err = os.ReadFile("internal/cdcmap/sahulat_reads.json"); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &sahulat); err != nil {
		return nil, err
	}
	for step, controls := range sahulat.Steps {
		id := strings.Split(step, ".")[0]
		p := ensure(id)
		known := map[string]string{}
		for key, f := range p.Fields {
			known[f.Name] = key
		}
		for _, c := range controls {
			key, ok := known[c.ID]
			if !ok {
				if !c.Visible {
					continue
				}
				key = c.ID
				if id == "50" {
					key = strings.ToLower(strings.TrimPrefix(c.ID, "P50_"))
				}
				p.Fields[key] = cdcmap.Field{Name: c.ID, Kind: "state"}
			}
			f := p.Fields[key]
			if f.Variants == nil {
				f.Variants = map[string]cdcmap.Control{}
			}
			f.Variants[cdcmap.VariantKey("", step)] = cdcmap.Control{Kind: c.Kind, Readonly: c.Readonly}
			p.Fields[key] = f
		}
		pages[id] = p
	}
	for _, k := range knownLists {
		f := pages[k.page].Fields[k.field]
		for _, step := range k.steps {
			c, ok := f.Variants[step]
			if !ok || c.OptionsDigest == "" {
				return nil, fmt.Errorf("known list of %s on %s: the map records no list there", k.field, step)
			}
			c.KnownDigests = append([]string(nil), k.digests...)
			f.Variants[step] = c
		}
	}
	// CDC's document list by account type (owner, 2026-11-06: "a greater number
	// of proof"). Read live 2026-11-06: 9899 as Sahulat, then as Normal with the
	// same answers, then as Normal retired with zakat non-deductible and the US
	// telephone Yes; 2509 as Sahulat, retired and business. Read live 2026-11-07:
	// US person Yes on 9899 (Normal) and 2509 (Sahulat).
	hubDocs := pages["56"]
	hubDocs.Documents = documentRules
	pages["56"] = hubDocs
	drafts := map[string][]string{"50": {"Save_as_Draft"}, "52": {"Save_as_Draft_Personal", "Save_as_Draft_Contact"}, "54": {"Save_as_Draft_profession", "Save_as_Draft_nominee", "Save_as_Draft_zakat"}, "55": {"Save_as_Draft_fatca", "Save_as_Draft_sdd"}, "62": {"Draft"}}
	for id, requests := range drafts {
		p := pages[id]
		for _, request := range requests {
			p.Actions[request] = cdcmap.Action{Request: request, Redirect: true}
		}
		pages[id] = p
	}
	// #469 (cross-gate audit fix 6, owner 2026-11-27): page 50 is reviewed by hand.
	// The captured ASN schema and the Go literals above add its step 1 to 3 shapes
	// and Sahulat presence shapes nobody reviewed (E29: on an unchanged tree the
	// builder added P50_RAAST_CHECK and P50_IBAN_DISABLE_CHECK shapes). The shipped
	// page 50 is kept exactly; a page 50 change is a reviewed edit of its file.
	var shipped50 cdcmap.Page
	if err := json.Unmarshal(reviewed50, &shipped50); err != nil {
		return nil, err
	}
	pages["50"] = shipped50
	return pages, nil
}

// pageJSON is a page as its file holds it.
func pageJSON(p cdcmap.Page) ([]byte, error) {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	if _, err := cdcmap.Decode(b); err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func writePages(pages map[string]cdcmap.Page) error {
	for id, p := range pages {
		b, err := pageJSON(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join("internal/cdcmap/pages", id+".json"), b, 0600); err != nil {
			return err
		}
	}
	return nil
}

// documentRules: see build. When says which answers make CDC list the row.
var documentRules = map[string]cdcmap.DocumentRule{
	"67": {Kind: "cnic_front", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, Label: "CNIC, front"},
	"69": {Kind: "cnic_back", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, Label: "CNIC, back"},
	// No Sahulat rule: listed optional on an account whose page 50 is not finished
	// (iban-pending, read 2026-11-07) and required on every other. pyPSX asks for it on
	// both types (Ask), as reference.Predict always did.
	"70": {Kind: "signature", Normal: cdcmap.DocumentRequired, When: "always; on Sahulat read optional on an account with page 50 done and no form answers (2009, 2026-12-03), required on one with them (9899)", Label: "Your signature", Ask: cdcmap.DocumentRequired},
	"71": {Kind: "nominee_cnic_front", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, When: "a nominee is saved", Label: "Nominee's CNIC, front", RequiredWhen: anyOf(all(not("nominee.answers.Name", "")))},
	"72": {Kind: "nominee_cnic_back", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, When: "a nominee is saved", Label: "Nominee's CNIC, back", RequiredWhen: anyOf(all(not("nominee.answers.Name", "")))},
	"73": {Kind: "profession_income_proof", Sahulat: cdcmap.DocumentAbsent, Normal: cdcmap.DocumentRequired, When: "the occupation needs proof (read on business, not on retired)", Label: "Proof of profession or income", RequiredWhen: anyOf(all(not(occupation, "", "P005", "P006", "P013", "P015")), all(not(occupation, ""), not("profession.answers.OtherSource", "")))},
	"74": {Kind: "retirement_proof", Sahulat: cdcmap.DocumentAbsent, Normal: cdcmap.DocumentRequired, When: "retired", Label: "Proof of retirement", RequiredWhen: anyOf(all(in(occupation, "P013")))},
	"75": {Kind: "business_pmd_letter", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, When: "the mobile belongs to a business", Label: "Company letter for the mobile number", RequiredWhen: anyOf(all(in("mobile_owner.belongs_to", "Business")))},
	"76": {Kind: "fatca_w9", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, When: "FATCA US person Yes (read 2026-11-07 on both types); not for the US telephone Yes", Label: "FATCA Form W-9", RequiredWhen: anyOf(all(in("fatca.answers.IsUSAPerson", "true")))},
	"79": {Kind: "mailing_address_proof", Sahulat: cdcmap.DocumentOptional, Normal: cdcmap.DocumentOptional, Label: "Proof of mailing address"},
	"80": {Kind: "permanent_address_proof", Sahulat: cdcmap.DocumentOptional, Normal: cdcmap.DocumentOptional, Label: "Proof of permanent address"},
	"81": {Kind: "zakat_cz50", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, When: "zakat non-deductible", Label: "Zakat declaration (CZ-50 form)", RequiredWhen: anyOf(all(in("zakat.answers.Status", "6")))},
	"82": {Kind: "zakat_declaration", Sahulat: cdcmap.DocumentRequired, Normal: cdcmap.DocumentRequired, When: "zakat not applicable", Label: "Affidavit / solemn affirmation (zakat)", RequiredWhen: anyOf(all(in("zakat.answers.Status", "7")))},
	// pyPSX's named documents in CDC's optional "other" slots on a Normal account
	// (reference.namedDocsFor: a fund provider's three, a student's card).
	"116": {Kind: "other1", Sahulat: cdcmap.DocumentOptional, Normal: cdcmap.DocumentOptional, Label: "Other document 1", NormalRequiredWhen: fundProvider, RequiredLabel: "Fund provider's CNIC, front"},
	"117": {Kind: "other2", Sahulat: cdcmap.DocumentOptional, Normal: cdcmap.DocumentOptional, Label: "Other document 2", NormalRequiredWhen: fundProvider, RequiredLabel: "Fund provider's CNIC, back"},
	"118": {Kind: "other3", Sahulat: cdcmap.DocumentOptional, Normal: cdcmap.DocumentOptional, Label: "Other document 3", NormalRequiredWhen: fundProvider, RequiredLabel: "Fund provider's proof of profession"},
	"119": {Kind: "other4", Sahulat: cdcmap.DocumentOptional, Normal: cdcmap.DocumentOptional, Label: "Other document 4", NormalRequiredWhen: anyOf(all(in(occupation, "P015"))), RequiredLabel: "Student card"},
	"120": {Kind: "other5", Sahulat: cdcmap.DocumentOptional, Normal: cdcmap.DocumentOptional, Label: "Other document 5"},
}

// The document rules as answers (Phase A3, owner 2026-11-30): pyPSX's reading of
// each row's When, which reference.DocumentRules evaluates (cdcmap.DocumentRule).
const occupation = "profession.answers.SourceOfIncome"

var fundProvider = anyOf(all(in(occupation, "P015", "P006", "P005"), not("profession.answers.FundProvider", "")))

func anyOf(groups ...[]cdcmap.AnswerCond) [][]cdcmap.AnswerCond { return groups }
func all(c ...cdcmap.AnswerCond) []cdcmap.AnswerCond            { return c }
func in(key string, v ...string) cdcmap.AnswerCond              { return cdcmap.AnswerCond{Key: key, In: v} }
func not(key string, v ...string) cdcmap.AnswerCond             { return cdcmap.AnswerCond{Key: key, NotIn: v} }

// readOnlyView is the read-only drawing of form pages for a submitted
// application, read live 2026-10-30 (see build). 55.2's five questions were read
// on 2026-11-24 04:14 PKT, when test account phone-6301 was walked for the first
// time after its submission; without them that drawing was taken for a CDC change
// and held every page-55 job (known-issues #465). 52.2's three lists, the same walk.
var readOnlyView = map[string][]string{
	"52": strings.Split("P52_COUNTRY_OF_BIRTH_1,P52_DATE_OF_BIRTH_2,P52_GENDER_1,P52_UIN_DATE_OF_EXPIRY_1,P52_UIN_DATE_OF_ISSUANCE_1,P52_CURRENT_MAILING_COUNTRY_1,P52_CURRENT_MAILING_PROVINCE_1,P52_PERMANENT_PROVINCE_1", ","),
	"55": strings.Split("P55_USA_ADDRESS_0,P55_USA_ADDRESS_1,P55_USA_ADDRESS_HIDDENVALUE,P55_USA_BIRTH_0,P55_USA_BIRTH_1,P55_USA_BIRTH_HIDDENVALUE,P55_USA_MAIL_ADDRESS_0,P55_USA_MAIL_ADDRESS_1,P55_USA_MAIL_ADDRESS_HIDDENVALUE,P55_USA_PERSON_0,P55_USA_PERSON_1,P55_USA_PERSON_HIDDENVALUE,P55_USA_TELEPHONE_NUMBER_0,P55_USA_TELEPHONE_NUMBER_1,P55_USA_TELEPHONE_NUMBER_HIDDENVALUE,P55_ACCOUNT_OPEN_REFUSED_0,P55_ACCOUNT_OPEN_REFUSED_1,P55_ACCOUNT_OPEN_REFUSED_HIDDENVALUE,P55_DEAL_PRECIOUS_ITEMS_0,P55_DEAL_PRECIOUS_ITEMS_1,P55_DEAL_PRECIOUS_ITEMS_HIDDENVALUE,P55_DUAL_NATIONAL_0,P55_DUAL_NATIONAL_1,P55_DUAL_NATIONAL_HIDDENVALUE,P55_LINK_OFFSHORE_TAX_COUNTRIES_0,P55_LINK_OFFSHORE_TAX_COUNTRIES_1,P55_LINK_OFFSHORE_TAX_COUNTRIES_HIDDENVALUE,P55_PEP_0,P55_PEP_1,P55_PEP_HIDDENVALUE", ","),
}

// p62RequestView is page 62's read-only request view, read live 2026-10-30.
// P62_CLIENT_CODE ("Client Code") shows once the broker has opened the account
// (read-only walk of the test account "other-broker", 2026-10-30).
var p62RequestView = strings.Split("P62_CLIENT_CODE,P62_TRANSACTION_YEAR,P62_TRANSACTION_ID,P62_STATUS,P62_REJECT_REMARKS,P62_RECORD_CREATION_DATE,P62_STATUS_DATE,P62_PROFILE2,P62_ACCOUNT_NUMBER,P62_IS_JOINT,P62_JH1_UIN,P62_JH2_UIN,P62_JH3_UIN,P62_JH1_CONSENT,P62_JH2_CONSENT,P62_JH3_CONSENT,P62_CONTACT_PERSON2,P62_OPERATION_OF_ACCOUNT,P62_OPERATION_OF_TRADE,P62_OPERATION_OF_ACCOUNT_OTHER,P62_OPERATION_OF_TRADE_OTHER,P62_CONSENT2,P62_ACCEPTANCE2_1,P62_INTDOC_1,P62_INTDOC_1_1", ",")

// p62HubRead is page 62's item names as read live on 2026-10-30 (see build).
var p62HubHidden = []string{"P62_STOCK_BROKER_LIST", "P62_JOINT_ACC_HIDDENVALUE", "P62_CONSENT_HIDDENVALUE", "P62_ACCEPTANCE_HIDDENVALUE", "P62_ACCEPTANCE_IPS_HIDDENVALUE", "P62_INTDOC_HIDDENVALUE"}

// p62HubShape: page 62's visible controls as the hub opens it (2026-10-31).
// CDC marks none of them required; the read-only ones are prefilled by CDC.
var p62HubShape = map[string]cdcmap.Control{
	"P62_ASSET_CLASS":               {Kind: "select", Visible: true, OptionsDigest: "9307d17edc4bca6de5e00abddea8691c7bdd88022fb15755e14b8076a0aacc3c"},
	"P62_INTERMEDIARY_CATEGORY_STP": {Kind: "radio", Visible: true, OptionsDigest: "fa76f377f2c7571d722b80ca936c3d90bc756391937fd858f9c47bf857ef97b9"},
	"P62_INTERMEDIARY_NAME":         {Kind: "select", Visible: true},
	"P62_PROFILE":                   {Kind: "select", Visible: true, OptionsDigest: "d3856f2097d6236982f8a6f12551aef888368da9b27cf16a2c7ed2be7e0ead4e"},
	"P62_JOINT_ACC":                 {Kind: "checkbox", Readonly: true, Visible: true, OptionsDigest: "cc1b51c3e4ecc3acc0e6166d074d9d66a452bc476b88b657b3d6b5ffa306bf45"},
	"P62_CONTACT_PERSON":            {Kind: "select", Readonly: true, Visible: true, OptionsDigest: "545e117c4d497c078f68711031650307309474ce5908d92a3c0ce6a87a00c9d1"},
	"P62_INV_ACCOUNT":               {Kind: "select", Readonly: true, Visible: true, OptionsDigest: "d97417c1a7315acd6ba79e44e3472ff4fd362798e5d2ebb8997e15b5b00bb7b8"},
	"P62_TRADING":                   {Kind: "select", Readonly: true, Visible: true, OptionsDigest: "d97417c1a7315acd6ba79e44e3472ff4fd362798e5d2ebb8997e15b5b00bb7b8"},
	"P62_CONSENT":                   {Kind: "checkbox", Visible: true, OptionsDigest: "cc1b51c3e4ecc3acc0e6166d074d9d66a452bc476b88b657b3d6b5ffa306bf45"},
	"P62_ACCEPTANCE":                {Kind: "checkbox", Visible: true, OptionsDigest: "cc1b51c3e4ecc3acc0e6166d074d9d66a452bc476b88b657b3d6b5ffa306bf45"},
	"P62_INTDOC":                    {Kind: "checkbox", Visible: true, OptionsDigest: "cc1b51c3e4ecc3acc0e6166d074d9d66a452bc476b88b657b3d6b5ffa306bf45"},
}

var p62HubRead = strings.Split("P62_PROFILE_INITIAL_SUBMIT,P62_NEW_1,P62_NEW_2,P62_CODE,P62_ASSET_ELEMENTID,P62_DOC_COUNT_ENHANCEMENT3,P62_IS_EDIT,P62_DISABLED,P62_NAMEE_VALUE,P62_UPDATE_CHECK,P62_DISABLE,P62_ACCOUNT_TYPE,P62_PROFIT_SHARING_NARRATION_EXISTS,P62_DOCS_UPLOADED,P62_DOC1_VER_ENHCMT3,P62_DOC2_VER_ENHCMT3,P62_DOC3_VER_ENHCMT3,P62_DOC4_VER_ENHCMT3,P62_NAME,P62_PROFILE_STATUS,P62_BOTH_SAHULAT_TXT,P62_CDS_SAHULAT_CGP_NORMAL,P62_CDS_NORMAL_CGP_SAHULAT,P62_CDS_NORMAL_CGP_SAHULAT_BROKERFLOW,P62_TRANSACTION_ID_2,P62_TRANSACTION_YEAR_2,P62_NOR_MF,P62_CDS_ACCOUNT_TYPE,P62_NEXT_PROCESS_1,P62_NEXT_PROCESS_2,P62_NEXT_PROCESS_3,P62_NEXT_PROCESS_4,P62_NEXT_PROCESS_5,P62_IS_NEW,P62_ASSET_CLASS,P62_INTERMEDIARY_CATEGORY_STP,P62_INTERMEDIARY_NAME,P62_BROKER_CLASSIFICATION,P62_PROFILE,P62_JOINT_ACC,P62_JH_1,P62_JH_2,P62_JH_3,P62_CONTACT_PERSON,P62_INV_ACCOUNT,P62_NO_OF_ACCOUNT,P62_TRADING,P62_NO_OF_TRADE,P62_CONSENT,P62_ACCEPTANCE,P62_ACCEPTANCE_IPS,P62_INTDOC,P62_AGE_BRACKET,P62_TIME_HORIZON_INVESTMENT,P62_RISK_APPETITE,P62_PRIMARY_OBJECTIVE_INVESTMENT,P62_MONTHLY_INCOME_PROPORTION,P62_EXPERIENCE_MATTERS_INVESTMENT,P62_INVESTMENT_AMOUNT,P62_YOUR_INVESTMENT_BASED_ON", ",")
