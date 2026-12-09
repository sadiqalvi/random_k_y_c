// Package branding is a partner's look on the hosted KYC page (Stage 3, 2026-12-04;
// HOSTED_ROADMAP.md Step 3a.3, owner H2 and H11).
//
// A theme is data only: named colours, a few sizes, one of a fixed list of self-hosted fonts,
// a page title, a display name and a PNG logo. Nothing a partner types reaches the page as CSS
// or script: every value is checked against its own rule (a #rrggbb colour, a number in a
// range, a name from a list) and the stylesheet is written by CSS() from the checked values
// alone. pyPSX stays named in the legal footer and beside CDC's password prompts (H11); the
// theme cannot change those lines.
package branding

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Theme is a partner's look. Every field is optional: an empty one keeps pyPSX's own value.
type Theme struct {
	// Preset is the base the colours are laid on: "light" (default) or "dark".
	Preset string `json:"preset,omitempty"`

	PageBackground string `json:"page_background,omitempty"`
	CardSurface    string `json:"card_surface,omitempty"`
	CardBorder     string `json:"card_border,omitempty"`
	// CardFrame: "none", "line" (1px solid CardBorder) or "shadow".
	CardFrame  string `json:"card_frame,omitempty"`
	CardRadius *int   `json:"card_radius,omitempty"` // 0 to 24 px

	Font      string `json:"font,omitempty"` // a key of Fonts
	TextColor string `json:"text_color,omitempty"`
	MutedText string `json:"muted_text,omitempty"`

	ButtonFill   string `json:"button_fill,omitempty"`
	ButtonText   string `json:"button_text,omitempty"`
	ButtonHover  string `json:"button_hover,omitempty"`
	ButtonRadius *int   `json:"button_radius,omitempty"` // 0 to 24 px

	InputSurface string `json:"input_surface,omitempty"`
	InputBorder  string `json:"input_border,omitempty"`
	InputFocus   string `json:"input_focus,omitempty"`

	ErrorAccent   string `json:"error_accent,omitempty"`
	SuccessAccent string `json:"success_accent,omitempty"`

	// The tokens below were added for PR 2 (owner, 2026-12-08: a light theme of its own, with a
	// secondary button, the selected account type, field corners and placeholder, and an error
	// banner). Each applies only when set, so pyPSX's look and every theme saved before stay
	// exactly as they were. ButtonWeight is the main button's font weight: 400, 500, 600 or 700.
	ButtonWeight *int `json:"button_weight,omitempty"`

	SecondaryFill   string `json:"secondary_fill,omitempty"`
	SecondaryBorder string `json:"secondary_border,omitempty"`
	SecondaryText   string `json:"secondary_text,omitempty"`
	// SecondaryHover: the second button's fill under the mouse (owner, 2026-12-09: it was
	// pyPSX's own grey, near-black on a device in dark mode).
	SecondaryHover string `json:"secondary_hover,omitempty"`

	InputPlaceholder string `json:"input_placeholder,omitempty"`
	InputRadius      *int   `json:"input_radius,omitempty"` // 0 to 24 px

	// The error banner (the page's message line when something is refused).
	ErrorText       string `json:"error_text,omitempty"`
	ErrorBackground string `json:"error_background,omitempty"`
	ErrorBorder     string `json:"error_border,omitempty"`

	// The selected choice card (Sahulat or Normal on the first screen).
	SelectedBorder     string `json:"selected_border,omitempty"`
	SelectedBackground string `json:"selected_background,omitempty"`

	// PageTitle is the browser tab's title.
	PageTitle string `json:"page_title,omitempty"`
	// DisplayName is the partner's name as the person sees it (the OTP email's sender line).
	DisplayName string `json:"display_name,omitempty"`
	// Logo is the SHA-256 of an uploaded PNG (CheckLogo), "" for none.
	Logo string `json:"logo,omitempty"`
}

// Font is one of the self-hosted fonts a theme may pick (font-src 'self').
type Font struct {
	Key, Family string
	// Faces are the woff2 files under internal/api/hosted/fonts/ (latin subset, SIL OFL,
	// licence beside each); none for the device's own font.
	Faces []Face
}

// Face is one file and the weights it covers ("200 800" for a variable font).
type Face struct{ File, Weight string }

// DefaultFont is the hosted page's font when a theme picks none: pyPSX's own, as on
// pypsx.com (--font-sans in website/site/src/styles/pypsx-tokens.css; owner, Stage 3
// hardening, 2026-12-05). hosted.css declares its face.
const DefaultFont = "schibsted-grotesk"

// Fonts is the allowlist (owner, Stage 3 hardening, 2026-12-05: every one bundled). A font
// with a face not shipped in this build (InstalledFonts) cannot be picked. Files: Fontsource
// 5.3.0 (@fontsource-variable/* and @fontsource/poppins), the latin subset; Schibsted Grotesk
// is pypsx.com's own copy (website/site/public/fonts/).
var Fonts = []Font{
	{Key: DefaultFont, Family: "Schibsted Grotesk", Faces: []Face{{"schibsted-grotesk-latin-var.woff2", "400 900"}}},
	{Key: "system", Family: "system-ui"},
	{Key: "inter", Family: "Inter", Faces: []Face{{"inter-latin-var.woff2", "100 900"}}},
	{Key: "plus-jakarta-sans", Family: "Plus Jakarta Sans", Faces: []Face{{"plus-jakarta-sans-latin-var.woff2", "200 800"}}},
	{Key: "dm-sans", Family: "DM Sans", Faces: []Face{{"dm-sans-latin-var.woff2", "100 1000"}}},
	{Key: "poppins", Family: "Poppins", Faces: []Face{{"poppins-latin-400.woff2", "400"}, {"poppins-latin-500.woff2", "500"},
		{"poppins-latin-600.woff2", "600"}, {"poppins-latin-700.woff2", "700"}}},
	{Key: "roboto", Family: "Roboto", Faces: []Face{{"roboto-latin-var.woff2", "100 900"}}},
}

// InstalledFonts is filled by the server with the font files this build serves.
var InstalledFonts = map[string]bool{}

func fontByKey(k string) (Font, bool) {
	for _, f := range Fonts {
		if f.Key == k {
			return f, true
		}
	}
	return Font{}, false
}

// FontAvailable: the font may be picked, every face shipped (the device's own font always may).
func FontAvailable(k string) bool {
	f, ok := fontByKey(k)
	if !ok {
		return false
	}
	for _, face := range f.Faces {
		if !InstalledFonts[face.File] {
			return false
		}
	}
	return true
}

// FieldError is one refused value, by its JSON name. Never echoes the value.
type FieldError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// Warning is a contrast below WCAG AA (4.5:1): allowed, but the editor says so.
type Warning struct {
	Pair  string  `json:"pair"`
	Ratio float64 `json:"ratio"`
}

var hexColour = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Decode reads a theme strictly: an unknown field is refused, not ignored (a partner's
// "custom_css" must never look accepted).
func Decode(raw []byte) (Theme, error) {
	var t Theme
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&t); err != nil {
		return Theme{}, fmt.Errorf("theme: %w", err)
	}
	if d.More() {
		return Theme{}, fmt.Errorf("theme: more than one JSON value")
	}
	return t, nil
}

// Normalize lower-cases colours and trims text. Call before Validate and before saving.
func (t *Theme) Normalize() {
	for _, c := range t.colours() {
		*c.v = strings.ToLower(strings.TrimSpace(*c.v))
	}
	t.Preset = strings.ToLower(strings.TrimSpace(t.Preset))
	t.CardFrame = strings.ToLower(strings.TrimSpace(t.CardFrame))
	t.Font = strings.ToLower(strings.TrimSpace(t.Font))
	t.PageTitle = strings.TrimSpace(t.PageTitle)
	t.DisplayName = strings.TrimSpace(t.DisplayName)
	t.Logo = strings.ToLower(strings.TrimSpace(t.Logo))
}

type colourField struct {
	name string
	v    *string
}

func (t *Theme) colours() []colourField {
	return []colourField{
		{"page_background", &t.PageBackground}, {"card_surface", &t.CardSurface}, {"card_border", &t.CardBorder},
		{"text_color", &t.TextColor}, {"muted_text", &t.MutedText},
		{"button_fill", &t.ButtonFill}, {"button_text", &t.ButtonText}, {"button_hover", &t.ButtonHover},
		{"input_surface", &t.InputSurface}, {"input_border", &t.InputBorder}, {"input_focus", &t.InputFocus},
		{"error_accent", &t.ErrorAccent}, {"success_accent", &t.SuccessAccent},
		{"secondary_fill", &t.SecondaryFill}, {"secondary_border", &t.SecondaryBorder}, {"secondary_text", &t.SecondaryText},
		{"input_placeholder", &t.InputPlaceholder},
		{"error_text", &t.ErrorText}, {"error_background", &t.ErrorBackground}, {"error_border", &t.ErrorBorder},
		{"selected_border", &t.SelectedBorder}, {"selected_background", &t.SelectedBackground},
		{"secondary_hover", &t.SecondaryHover},
	}
}

// baseColours is how many of colours() a preset writes in full (the first thirteen, the
// tokens of Stage 3). The later ones are written only when a partner sets them.
const baseColours = 13

var logoSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Validate lists every refused field (empty when the theme may be saved).
func (t Theme) Validate() []FieldError {
	var out []FieldError
	add := func(f, r string) { out = append(out, FieldError{f, r}) }
	for _, c := range t.colours() {
		if *c.v != "" && !hexColour.MatchString(*c.v) {
			add(c.name, "a colour is #rrggbb")
		}
	}
	switch t.Preset {
	case "", "light", "dark":
	default:
		add("preset", "light or dark")
	}
	switch t.CardFrame {
	case "", "none", "line", "shadow":
	default:
		add("card_frame", "none, line or shadow")
	}
	for name, r := range map[string]*int{"card_radius": t.CardRadius, "button_radius": t.ButtonRadius, "input_radius": t.InputRadius} {
		if r != nil && (*r < 0 || *r > 24) {
			add(name, "0 to 24")
		}
	}
	if t.ButtonWeight != nil && !validWeight(*t.ButtonWeight) {
		add("button_weight", "400, 500, 600 or 700")
	}
	if t.Font != "" {
		if _, ok := fontByKey(t.Font); !ok {
			add("font", "not one of the offered fonts")
		} else if !FontAvailable(t.Font) {
			add("font", "this font is not installed yet")
		}
	}
	if t.PageTitle != "" {
		if r := plainText(t.PageTitle, 60); r != "" {
			add("page_title", r)
		}
	}
	if t.DisplayName != "" {
		if _, r := DisplayName(t.DisplayName); r != "" {
			add("display_name", r)
		}
	}
	if t.Logo != "" && !logoSHA.MatchString(t.Logo) {
		add("logo", "upload a PNG first")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

// validWeight: a font weight the bundled fonts carry (Poppins ships 400 to 700 only).
func validWeight(w int) bool { return w == 400 || w == 500 || w == 600 || w == 700 }

// plainText: printable, one line, no markup characters, at most max runes.
func plainText(s string, max int) string {
	if len([]rune(s)) > max {
		return fmt.Sprintf("at most %d characters", max)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return "one line of plain text"
		}
		if strings.ContainsRune("<>{}\\`", r) {
			return "no markup characters"
		}
	}
	return ""
}

// ---- display name (OTP emails, Step 3a.5) ----------------------------------------------

// reservedNames are names a partner's display name may not look like: the platform, the
// depository and the regulators the person trusts (H11: pyPSX stays named as itself).
var reservedNames = []string{"pypsx", "cdc", "centraldepository", "nccpl", "secp", "psx", "pakistanstockexchange", "nadra", "sbp", "statebank"}

// DisplayName checks a partner's display name for the emails: ASCII letters, digits, spaces
// and & . , ' - only (no line breaks, no control or invisible characters, no letters from
// other scripts that look like Latin ones), 2 to 40 characters, and not looking like a
// reserved name once lookalike characters (0/o, 1/l, rn/m, vv/w ...) are folded. It returns
// the name with runs of spaces made one, or why not.
func DisplayName(s string) (string, string) {
	s = strings.Join(strings.Fields(s), " ")
	if n := len([]rune(s)); n < 2 || n > 40 {
		return "", "2 to 40 characters"
	}
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune(" &.,'-", r)
		if !ok {
			return "", "letters A to Z, digits, spaces and & . , ' - only"
		}
	}
	folded := foldLookalikes(s)
	for _, w := range reservedNames {
		if folded == w || (len(w) > 3 && strings.Contains(folded, w)) || hasWord(s, w) {
			return "", "may not look like pyPSX, CDC or a regulator"
		}
	}
	return s, ""
}

// hasWord: w appears as a word of s, ignoring case ("CDC Accounts" but not "Abcdcx").
func hasWord(s, w string) bool {
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if foldLookalikes(f) == w {
			return true
		}
	}
	return false
}

// foldLookalikes lower-cases, drops everything but letters and digits, and folds characters
// that are read as one another.
func foldLookalikes(s string) string {
	s = strings.ToLower(s)
	r := strings.NewReplacer("rn", "m", "vv", "w", "cl", "d")
	s = r.Replace(s)
	var b strings.Builder
	for _, c := range s {
		switch c {
		case '0':
			c = 'o'
		case '1', '!', '|', 'i':
			c = 'l'
		case '3':
			c = 'e'
		case '5', '$':
			c = 's'
		case '7':
			c = 't'
		case '8':
			c = 'b'
		case '@', '4':
			c = 'a'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteRune(c)
		}
	}
	out := b.String()
	// "i" and "l" were folded together: fold the reserved names the same way when comparing.
	return out
}

func init() {
	for i, w := range reservedNames {
		reservedNames[i] = foldLookalikes(w)
	}
}

// ---- partner subdomain (Step 3b; owner S1) ---------------------------------------------

var slugRule = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,28}[a-z0-9])?$`)

// reservedSlugPrefixes: a partner's host is <slug>kyc.pypsx.com; these would read as
// pyPSX's own hosts (S1: broker.pypsx.com, brokerapi.pypsx.com, admin, api, test ...).
var reservedSlugPrefixes = []string{"broker", "admin", "api", "test", "pypsx", "www", "mail", "kyc", "docs", "status", "markets", "app", "auth", "login", "secure", "support", "cdc", "alphacapital", "internal", "staging", "dev"}

// Slug checks a partner's subdomain slug: 2 to 30 of a-z, 0-9 and inner hyphens, no "--",
// and not starting with a reserved prefix. It returns the host or why not.
func Slug(slug string) (host string, why string) {
	if !slugRule.MatchString(slug) || len(slug) < 2 {
		return "", "2 to 30 lower-case letters, digits and inner hyphens"
	}
	if strings.Contains(slug, "--") {
		return "", "no double hyphen"
	}
	for _, p := range reservedSlugPrefixes {
		if strings.HasPrefix(slug, p) {
			return "", "this name is reserved"
		}
	}
	host = slug + "kyc.pypsx.com"
	if !regexp.MustCompile(`^[a-z0-9-]+kyc\.pypsx\.com$`).MatchString(host) {
		return "", "not a valid host"
	}
	return host, ""
}

// SlugFromHost is the slug of <slug>kyc.pypsx.com, "" for any other host (kyc.pypsx.com itself).
func SlugFromHost(host string) string {
	host = strings.ToLower(host)
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	slug, ok := strings.CutSuffix(host, "kyc.pypsx.com")
	if !ok || slug == "" {
		return ""
	}
	if _, why := Slug(slug); why != "" {
		return ""
	}
	return slug
}

// ---- logo --------------------------------------------------------------------------------

// MaxLogoBytes and MaxLogoSide bound an uploaded logo.
const (
	MaxLogoBytes = 256 << 10
	MaxLogoSide  = 1024
)

// CheckLogo accepts a PNG only (never SVG: it carries script), decodes it fully, and writes
// it again with Go's encoder, so nothing of the upload but its pixels is served (text chunks,
// trailing data and a polyglot's second body are dropped). It returns the PNG to store and
// its SHA-256.
func CheckLogo(raw []byte) ([]byte, string, error) {
	if len(raw) == 0 || len(raw) > MaxLogoBytes {
		return nil, "", fmt.Errorf("a logo is a PNG of at most %d KB", MaxLogoBytes>>10)
	}
	if !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, "", fmt.Errorf("only PNG logos are accepted (no SVG)")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("not a readable PNG")
	}
	if cfg.Width < 16 || cfg.Height < 16 || cfg.Width > MaxLogoSide || cfg.Height > MaxLogoSide {
		return nil, "", fmt.Errorf("a logo is 16 to %d pixels a side", MaxLogoSide)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("not a readable PNG")
	}
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, image.Image(img)); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(out.Bytes())
	return out.Bytes(), hex.EncodeToString(sum[:]), nil
}

// ---- contrast (WCAG 2.1) -----------------------------------------------------------------

// MinContrast is WCAG AA for body text.
const MinContrast = 4.5

func luminance(hex string) float64 {
	var r, g, b int
	fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b)
	ch := func(v int) float64 {
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(r) + 0.7152*ch(g) + 0.0722*ch(b)
}

// Contrast is the WCAG contrast ratio of two #rrggbb colours (1 to 21).
func Contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return math.Round((la+0.05)/(lb+0.05)*100) / 100
}

// Warnings lists the pairs under MinContrast, with pyPSX's own colour for any not set.
func (t Theme) Warnings() []Warning {
	e := t.Effective()
	var out []Warning
	for _, p := range []struct{ name, fg, bg string }{
		{"button_text/button_fill", e.ButtonText, e.ButtonFill},
		{"text_color/page_background", e.TextColor, e.PageBackground},
		{"text_color/card_surface", e.TextColor, e.CardSurface},
		{"muted_text/card_surface", e.MutedText, e.CardSurface},
		{"secondary_text/secondary_fill", e.SecondaryText, e.SecondaryFill},
		{"input_placeholder/input_surface", e.InputPlaceholder, e.InputSurface},
		{"error_text/error_background", e.ErrorText, e.ErrorBackground},
		{"text_color/selected_background", e.TextColor, e.SelectedBackground},
		{"secondary_text/secondary_hover", e.SecondaryText, e.SecondaryHover},
	} {
		// pyPSX's own placeholder (--text-3) is a hint's grey: warned only once the partner
		// picks the placeholder or the field's colour.
		if p.name == "input_placeholder/input_surface" && t.InputPlaceholder == "" && t.InputSurface == "" {
			continue
		}
		if r := Contrast(p.fg, p.bg); r < MinContrast {
			out = append(out, Warning{p.name, r})
		}
	}
	return out
}

// Effective is the theme with pyPSX's own values in every colour it leaves empty (the
// values of hosted.css, light or dark by Preset).
func (t Theme) Effective() Theme {
	base := Theme{PageBackground: "#f5f5f3", CardSurface: "#ffffff", CardBorder: "#e4e3df", TextColor: "#16150f", MutedText: "#55534c",
		ButtonFill: "#ff5100", ButtonText: "#ffffff", ButtonHover: "#f77e0d", InputSurface: "#ffffff", InputBorder: "#d2d0ca", InputFocus: "#ff5100",
		ErrorAccent: "#b42318", SuccessAccent: "#2f7d4f",
		// What hosted.css draws when these are not set: the secondary button is transparent on
		// the card, the placeholder is --text-3, the error line is accent text on the card, the
		// selected card has the brand's border on --inset.
		SecondaryFill: "#ffffff", SecondaryBorder: "#d2d0ca", SecondaryText: "#16150f", InputPlaceholder: "#85837a",
		ErrorText: "#b42318", ErrorBackground: "#ffffff", ErrorBorder: "#ffffff", SelectedBorder: "#ff5100", SelectedBackground: "#f0efec",
		SecondaryHover: "#f0efec"}
	if t.Preset == "dark" {
		base.PageBackground, base.CardSurface, base.CardBorder, base.TextColor, base.MutedText = "#0f0f0e", "#181816", "#2a2a26", "#f4f3ef", "#b9b7ae"
		base.InputSurface, base.InputBorder, base.ErrorAccent, base.SuccessAccent = "#1f1f1c", "#3a3a35", "#f97066", "#7fc79a"
		base.SecondaryFill, base.SecondaryBorder, base.SecondaryText, base.InputPlaceholder = "#181816", "#3a3a35", "#f4f3ef", "#8a887f"
		base.ErrorText, base.ErrorBackground, base.ErrorBorder, base.SelectedBackground = "#f97066", "#181816", "#181816", "#1f1f1c"
		base.SecondaryHover = "#1f1f1c"
	}
	out := t
	for i, c := range out.colours() {
		if *c.v == "" {
			*c.v = *base.colours()[i].v
		}
	}
	return out
}

// ---- the stylesheet ------------------------------------------------------------------------

// CSS is the theme's stylesheet, written only from checked values (call Validate first; an
// unchecked value is dropped here again, so a bug upstream cannot reach the page). It sets
// the custom properties hosted.css reads, for light and dark devices alike: a partner's
// colours are the colours, whatever the device prefers.
func (t Theme) CSS() []byte {
	set0 := t // the partner's own values, before a preset fills the base colours
	if t.Preset == "light" || t.Preset == "dark" {
		// A preset is the page's look on every device: its base colours are written too, so
		// a dark preset is dark on a light device (hosted.css's dark values sit behind a query).
		// Only the first baseColours: the later tokens stay pyPSX's drawing unless set.
		e := t.Effective()
		for i, c := range t.colours() {
			if i < baseColours {
				*c.v = *e.colours()[i].v
			}
		}
	}
	var decl []string
	set := func(name, v string) {
		if hexColour.MatchString(v) {
			decl = append(decl, name+": "+strings.ToLower(v))
		}
	}
	if t.Preset == "light" || t.Preset == "dark" {
		decl = append(decl, "color-scheme: "+t.Preset)
	}
	set("--bg", t.PageBackground)
	set("--surface", t.CardSurface)
	set("--border", t.CardBorder)
	set("--text", t.TextColor)
	set("--text-2", t.MutedText)
	set("--text-3", t.MutedText)
	set("--brand", t.ButtonFill)
	set("--brand-ink", t.ButtonText)
	set("--brand-hover", t.ButtonHover)
	set("--input-bg", t.InputSurface)
	set("--input-border", t.InputBorder)
	set("--focus", t.InputFocus)
	set("--bad", t.ErrorAccent)
	set("--ok", t.SuccessAccent)
	set("--btn2-bg", set0.SecondaryFill)
	set("--btn2-border", set0.SecondaryBorder)
	set("--btn2-ink", set0.SecondaryText)
	set("--input-placeholder", set0.InputPlaceholder)
	set("--err-text", set0.ErrorText)
	set("--err-bg", set0.ErrorBackground)
	set("--err-border", set0.ErrorBorder)
	if hexColour.MatchString(set0.ErrorBackground) || hexColour.MatchString(set0.ErrorBorder) {
		// The message line becomes a banner only when a partner gives it a box.
		decl = append(decl, "--err-pad: 10px 12px", "--err-border-width: 1px")
	}
	set("--choice-border", set0.SelectedBorder)
	set("--choice-bg", set0.SelectedBackground)
	set("--btn2-hover", set0.SecondaryHover)
	// pyPSX's shaded fills and stronger borders follow the device's light or dark mode in
	// hosted.css. A theme with a preset or its own card or text colour sets them from its own
	// colours, written for both modes below, so a light theme stays light on a device in dark
	// mode (owner, 2026-12-09: the chosen card and a second button's hover were near-black).
	if g, ok := set0.Greys(); ok {
		decl = append(decl, "--inset: "+g.Inset, "--border-strong: "+g.Strong, "--ok-bg: "+g.OKBackground)
	}
	if t.ButtonWeight != nil && validWeight(*t.ButtonWeight) {
		decl = append(decl, fmt.Sprintf("--btn-weight: %d", *t.ButtonWeight))
	}
	if t.InputRadius != nil && *t.InputRadius >= 0 && *t.InputRadius <= 24 {
		decl = append(decl, fmt.Sprintf("--input-radius: %dpx", *t.InputRadius))
	}
	if t.CardRadius != nil && *t.CardRadius >= 0 && *t.CardRadius <= 24 {
		decl = append(decl, fmt.Sprintf("--card-radius: %dpx", *t.CardRadius))
	}
	if t.ButtonRadius != nil && *t.ButtonRadius >= 0 && *t.ButtonRadius <= 24 {
		decl = append(decl, fmt.Sprintf("--btn-radius: %dpx", *t.ButtonRadius))
	}
	switch t.CardFrame {
	case "none":
		decl = append(decl, "--card-border-width: 0", "--card-shadow: none")
	case "line":
		decl = append(decl, "--card-border-width: 1px", "--card-shadow: none")
	case "shadow":
		decl = append(decl, "--card-border-width: 0", "--card-shadow: 0 1px 3px rgba(0, 0, 0, 0.08), 0 8px 24px rgba(0, 0, 0, 0.08)")
	}
	var b strings.Builder
	b.WriteString("/* partner theme: generated from checked values only */\n")
	if f, ok := fontByKey(t.Font); ok && FontAvailable(t.Font) {
		if len(f.Faces) > 0 {
			// The family name, files and weights are from the allowlist, never from the partner.
			for _, face := range f.Faces {
				fmt.Fprintf(&b, "@font-face {\n  font-family: '%s';\n  src: url('/kyc/hosted/assets/fonts/%s') format('woff2');\n  font-weight: %s;\n  font-display: swap;\n}\n", f.Family, face.File, face.Weight)
			}
			decl = append(decl, fmt.Sprintf("--font: '%s', system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif", f.Family))
		} else {
			decl = append(decl, "--font: system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif")
		}
	}
	if len(decl) > 0 {
		body := "  " + strings.Join(decl, ";\n  ") + ";\n"
		b.WriteString(":root {\n" + body + "}\n")
		// hosted.css sets the dark colours under this query; the same specificity later wins.
		b.WriteString("@media (prefers-color-scheme: dark) {\n  :root {\n" + strings.ReplaceAll(body, "  ", "    ") + "  }\n}\n")
	}
	return []byte(b.String())
}

// Greys are the shades hosted.css draws boxes and borders with (--inset, --border-strong,
// --ok-bg), as a theme sets them.
type Greys struct{ Inset, Strong, OKBackground string }

// Greys: ok is false for a theme with no preset and neither a card nor a text colour (the
// page keeps pyPSX's greys, which follow the device). A preset alone gives pyPSX's own greys
// of that preset. Otherwise they are mixed from the theme's own card and text colours: the
// fill 6% of the text over the card (pyPSX's light inset is about that), the border 18%, the
// success fill 12% of the success colour. Without a card colour the card is white for dark
// text and pyPSX's dark card for light text. preview.js computes the same (greys()).
func (t Theme) Greys() (Greys, bool) {
	surface, text := strings.ToLower(t.CardSurface), strings.ToLower(t.TextColor)
	if !hexColour.MatchString(surface) && !hexColour.MatchString(text) {
		switch t.Preset {
		case "light":
			return Greys{"#f0efec", "#d2d0ca", "#e7f3ec"}, true
		case "dark":
			return Greys{"#1f1f1c", "#3a3a35", "#242b26"}, true
		}
		return Greys{}, false
	}
	if !hexColour.MatchString(surface) {
		switch {
		case t.Preset == "dark":
			surface = "#181816"
		case t.Preset == "light":
			surface = "#ffffff"
		case luminance(text) > 0.4:
			surface = "#181816"
		default:
			surface = "#ffffff"
		}
	}
	light := luminance(surface) > 0.4
	if !hexColour.MatchString(text) {
		text = map[bool]string{true: "#16150f", false: "#f4f3ef"}[light]
	}
	ok := strings.ToLower(t.SuccessAccent)
	if !hexColour.MatchString(ok) {
		ok = map[bool]string{true: "#2f7d4f", false: "#7fc79a"}[light]
	}
	return Greys{mix(surface, text, 0.06), mix(surface, text, 0.18), mix(surface, ok, 0.12)}, true
}

// mix is a + (b - a) * p per channel, rounded, as #rrggbb.
func mix(a, b string, p float64) string {
	var ar, ag, ab, br, bg, bb int
	fmt.Sscanf(a, "#%02x%02x%02x", &ar, &ag, &ab)
	fmt.Sscanf(b, "#%02x%02x%02x", &br, &bg, &bb)
	ch := func(x, y int) int { return int(math.Round(float64(x) + float64(y-x)*p)) }
	return fmt.Sprintf("#%02x%02x%02x", ch(ar, br), ch(ag, bg), ch(ab, bb))
}

// Hash is the theme's version for cache-busting (?v=), over its stylesheet and assets.
func (t Theme) Hash() string {
	sum := sha256.Sum256(append(t.CSS(), []byte("\x00"+t.Logo+"\x00"+t.PageTitle)...))
	return hex.EncodeToString(sum[:])[:16]
}
