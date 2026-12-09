package fakecdc

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"sort"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

//go:embed apex.js
var apexJS string

const portal = "/cdc/cgp/r/centralized-gateway-portal/"

// page is what one render shows: the items with their values, the buttons and
// links, and the fake page context the script reads.
type page struct {
	ID, Step, Account string
	Title             string
	Values            map[string]string
	Extra             []string // ids not in the map that CDC draws here (hidden)
	Texts             []string // items the map has no shape for on this step, drawn as text boxes (the code boxes)
	Hide              map[string]bool
	Omit              map[string]bool // not drawn at all (the IBAN's image-only answer)
	Show              map[string]bool // force visible (a control CDC adds by state)
	Buttons           []button
	Links             []string // raw HTML (nav, dialog links, rows)
	Body              string   // raw HTML after the items
	DAs               []da
	Success, Notice   string
	NoItems           bool // a sub-step CDC draws empty (50.4 on Normal before liveness, G14)
}

type button struct {
	Label, Request string
	Disabled       bool
	OnClick        string // raw onclick (a JS button with no request)
	ID             string
}

type da struct {
	Item    string `json:"item"`
	Kind    string `json:"kind"` // ajax | submit | upload | click (Item is the link's class)
	Process string `json:"process,omitempty"`
}

// variant is the map's shape for an item on this sub-step and account type:
// the Normal one where the map read it on Normal, else the step's own.
func variant(f cdcmap.Field, step, account string) (cdcmap.Control, bool) {
	if step == "" {
		return cdcmap.Control{Kind: "text", Visible: true}, true
	}
	if account == NOR {
		if c, ok := f.Variants["NOR:"+step]; ok {
			return c, true
		}
		if hasNORStep(f, step) {
			return cdcmap.Control{}, false
		}
	}
	c, ok := f.Variants[step]
	return c, ok
}

func hasNORStep(f cdcmap.Field, step string) bool {
	_, ok := f.Variants["NOR:"+step]
	return ok
}

// pageHasNORStep: the map read this sub-step on a Normal account at all.
func pageHasNORStep(p cdcmap.Page, step string) bool {
	for _, f := range p.Fields {
		if hasNORStep(f, step) {
			return true
		}
	}
	return false
}

func digest(codes []string) string {
	c := append([]string(nil), codes...)
	c = cdcmap.RealOptions(c)
	if len(c) == 0 {
		return ""
	}
	sort.Strings(c)
	b, _ := json.Marshal(c)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func digestOK(c cdcmap.Control, codes []string) bool {
	d := digest(codes)
	if d == "" {
		return false
	}
	if c.OptionsDigest == "" {
		return true // the map recorded no list: any list is not a change
	}
	if d == c.OptionsDigest {
		return true
	}
	for _, k := range c.KnownDigests {
		if k == d {
			return true
		}
	}
	return false
}

var commonLists = [][]string{{"Y"}, {"N", "Y"}, {"Y", "N"}, {"Yes", "No"}, {"1"}, {"0", "1"}}

// knownLists are lists with no reference catalog: codes from cgp (broker_tag.go)
// or recovered from the map's own digest; a label not in the repo is a MODEL.
var knownLists = map[string][][2]string{
	"P62_INTERMEDIARY_CATEGORY_STP": {{"CS", "Both Conventional & Shariah Compliant"}, {"S", "Only Shariah Compliant"}, {"I", "Only Conventional"}},
	"P62_INTERMEDIARY_CATEGORY":     {{"CS", "Both Conventional & Shariah Compliant"}, {"S", "Only Shariah Compliant"}},
	"P62_ASSET_CLASS":               {{"SM", "STOCK MARKET"}},
	"P62_PROFILE":                   {{"MASTER PROFILE", "MASTER PROFILE"}},
	"P113_ACCOUNT_TYPE":             {{"ASN", "ASAAN/SAHULAT"}, {"NOR", "NORMAL"}},
}

// options are CDC's codes for a list: the reference catalog (read live) when it
// matches the map's digest, else a common set that does, else none (an empty
// list is never compared, and the worker's fill adds the code it sends).
func options(name string, c cdcmap.Control, account string) [][2]string {
	src := c.OptionsSource
	if src == "" {
		src = name
	}
	if opts, ok := reference.ItemOptionsFor(src, account); ok {
		var codes []string
		var out [][2]string
		for _, o := range opts {
			codes = append(codes, o.Value)
			out = append(out, [2]string{o.Value, o.Label})
		}
		if digestOK(c, codes) {
			return out
		}
	}
	if l, ok := knownLists[name]; ok {
		var codes []string
		for _, o := range l {
			codes = append(codes, o[0])
		}
		if digestOK(c, codes) {
			return l
		}
	}
	for _, l := range commonLists {
		if c.OptionsDigest != "" && digestOK(c, l) {
			var out [][2]string
			for _, v := range l {
				out = append(out, [2]string{v, v})
			}
			return out
		}
	}
	return nil
}

func esc(s string) string { return html.EscapeString(s) }

// itemHTML renders one item as APEX draws it (the shapes cgp.ReadItems,
// steps/live_fill.go schemaJS and steps/cdc_observer.go read).
func itemHTML(name string, c cdcmap.Control, value, account string, hide, show bool) string {
	visible := (c.Visible || show) && !hide
	kind := c.Kind
	if kind == "" || kind == "input" {
		kind = "text"
	}
	if kind == "image" || kind == "state" {
		kind = "hidden"
	}
	if kind == "hidden" {
		return fmt.Sprintf(`<input type="hidden" id="%s" name="%s" value="%s">`, name, name, esc(value))
	}
	cls := "t-Form-fieldContainer"
	if c.Required {
		cls += " is-required"
	}
	style := ""
	if !visible {
		style = ` style="display:none"`
	}
	ro := ""
	if c.Readonly {
		ro = " readonly"
	}
	label := fmt.Sprintf(`<label for="%s" class="t-Form-label">%s</label>`, name, esc(name))
	var ctl string
	switch kind {
	case "select":
		var b strings.Builder
		fmt.Fprintf(&b, `<select id="%s" name="%s" class="selectlist apex-item-select"%s>`, name, name, map[bool]string{true: " disabled", false: ""}[c.Readonly])
		b.WriteString(`<option value="">- Select -</option>`)
		found := false
		for _, o := range options(name, c, account) {
			sel := ""
			if o[0] == value && value != "" {
				sel, found = " selected", true
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, esc(o[0]), sel, esc(o[1]))
		}
		if value != "" && !found {
			fmt.Fprintf(&b, `<option value="%s" selected>%s</option>`, esc(value), esc(value))
		}
		b.WriteString(`</select>`)
		ctl = b.String()
	case "textarea":
		ctl = fmt.Sprintf(`<textarea id="%s" name="%s"%s>%s</textarea>`, name, name, ro, esc(value))
	case "checkbox", "radio":
		opts := options(name, c, account)
		if len(opts) == 0 {
			opts = [][2]string{{"Y", "Yes"}}
			if kind == "radio" {
				opts = [][2]string{{"Y", "Yes"}, {"N", "No"}}
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, `<div id="%s" class="%s_group">`, name, kind)
		for i, o := range opts {
			chk := ""
			if value != "" && (o[0] == value || (kind == "checkbox" && strings.Contains(":"+value+":", ":"+o[0]+":"))) {
				chk = " checked"
			}
			fmt.Fprintf(&b, `<input type="%s" id="%s_%d" name="%s" value="%s"%s%s><label for="%s_%d">%s</label>`, kind, name, i, name, esc(o[0]), chk, map[bool]string{true: " disabled", false: ""}[c.Readonly], name, i, esc(o[1]))
		}
		b.WriteString(`</div>`)
		ctl = b.String()
	default:
		ctl = fmt.Sprintf(`<input type="%s" id="%s" name="%s" value="%s" class="text_field apex-item-text"%s>`, "text", name, name, esc(value), ro)
	}
	return fmt.Sprintf(`<div class="%s" id="%s_CONTAINER"%s>%s<div class="t-Form-inputContainer">%s</div></div>`, cls, name, style, label, ctl)
}

// html renders the whole page.
func (s *Server) html(r *render, p page) string {
	var items strings.Builder
	if mp, ok := s.snap.Page(p.ID); ok && !p.NoItems {
		names := make([]string, 0, len(mp.Fields))
		byName := map[string]cdcmap.Field{}
		for _, f := range mp.Fields {
			names = append(names, f.Name)
			byName[f.Name] = f
		}
		sort.Strings(names)
		for _, n := range names {
			f := byName[n]
			c, ok := variant(f, p.Step, p.Account)
			if !ok || p.Omit[n] {
				continue
			}
			items.WriteString(itemHTML(n, c, p.Values[n], p.Account, p.Hide[n], p.Show[n]))
			items.WriteString("\n")
		}
	}
	for _, id := range p.Texts {
		items.WriteString(itemHTML(id, cdcmap.Control{Kind: "text", Visible: true}, p.Values[id], p.Account, false, false))
	}
	for _, id := range p.Extra {
		fmt.Fprintf(&items, `<input type="hidden" id="%s" name="%s" value="%s">`+"\n", id, id, esc(p.Values[id]))
	}
	var buttons strings.Builder
	for _, b := range p.Buttons {
		on := b.OnClick
		if on == "" && b.Request != "" {
			on = fmt.Sprintf("apex.submit({request:'%s',validate:true});", b.Request)
		}
		dis := ""
		if b.Disabled {
			dis = ` disabled=""`
		}
		id := b.ID
		if id == "" {
			id = "B" + strings.ReplaceAll(b.Request+b.Label, " ", "")
		}
		fmt.Fprintf(&buttons, `<button type="button" id="%s" class="t-Button" onclick="%s"%s><span class="t-Button-label">%s</span></button>`+"\n", esc(id), esc(on), dis, esc(b.Label))
	}
	ctx := map[string]any{"page": p.ID, "instance": r.Session, "psid": r.PSID, "protected": r.Protect, "salt": "fake-salt-" + r.PSID, "context": "centralized-gateway-portal/" + p.ID, "das": p.DAs}
	cj, _ := json.Marshal(ctx)
	notes := ""
	if p.Success != "" {
		notes += fmt.Sprintf(`<div id="APEX_SUCCESS_MESSAGE" class="a-Notification a-Notification--success"><div class="t-Alert-body">%s</div></div>`, esc(p.Success))
	}
	if p.Notice != "" {
		notes += fmt.Sprintf(`<div class="t-Alert t-Alert--warning"><div class="t-Alert-body">%s</div></div>`, esc(p.Notice))
	}
	title := p.Title
	if title == "" {
		title = "Centralized Gateway Portal"
	}
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>` + esc(title) + `</title>
<script>window.__fake=` + string(cj) + `;</script>
<script>` + apexJS + `</script></head>
<body class="t-PageBody t-PageBody--p` + p.ID + `">
<header class="t-Header"><a href="` + portal + `home?session=` + r.Session + `">Home</a></header>
<form id="wwvFlowForm" action="wwv_flow.accept" method="post" onsubmit="return false" novalidate>
<input type="hidden" name="p_flow_id" value="101" id="pFlowId"><input type="hidden" name="p_flow_step_id" value="` + p.ID + `" id="pFlowStepId"><input type="hidden" name="p_instance" value="` + r.Session + `" id="pInstance"><input type="hidden" name="p_page_submission_id" value="` + r.PSID + `" id="pPageSubmissionId">
<div id="APEX_ERROR_MESSAGE" style="display:none"></div>` + notes + `
<div class="t-Body-nav">` + strings.Join(p.Links, "\n") + `</div>
<div class="t-Region">` + items.String() + `</div>
<div class="t-ButtonRegion">` + buttons.String() + `</div>
` + p.Body + `
</form></body></html>`
}

// b64 is how CDC carries success_msg and notification_msg (cgp.DecodeRedirectParam).
func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func pageURL(slug string, q url.Values) string {
	if len(q) == 0 {
		return portal + slug
	}
	return portal + slug + "?" + q.Encode()
}

// dialogJS is how CDC links a modal dialog: apex.navigation.dialog with the
// URL escaped as APEX escapes it (cgp.unescapeAPEX reads it back).
func dialogJS(u, title string) string {
	enc := strings.NewReplacer("/", `/`, "&", `&`).Replace(u)
	return fmt.Sprintf(`javascript:apex.navigation.dialog('%s',{title:'%s',height:'auto',width:'720',maxWidth:'960',modal:true,dialog:null},'t-Dialog-page--standard '+'',apex.gPageContext$);`, enc, title)
}

func dialogClose(u string) string {
	return fmt.Sprintf(`javascript:apex.navigation.dialog.close(true,'%s');`, u)
}
