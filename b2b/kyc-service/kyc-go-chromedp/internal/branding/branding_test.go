package branding

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func intp(i int) *int { return &i }

// Every value that could carry CSS, markup or script out of its field is refused, and CSS()
// never writes one even when Validate was skipped (Stage 3, owner: zero arbitrary CSS/JS).
func TestThemeRefusesCSSInjection(t *testing.T) {
	InstalledFonts = map[string]bool{"inter-latin-var.woff2": true}
	bad := []string{
		`#fff;}</style><script>alert(1)</script>`,
		`red`,
		`url(javascript:alert(1))`,
		`#ffffff; background: url(https://evil.test/x)`,
		`@import url(https://evil.test/x.css)`,
		`#12345g`,
		`#ffffff}`,
		`expression(alert(1))`,
		`#fff`,
		"#ffffff\n}",
	}
	for _, v := range bad {
		th := Theme{PageBackground: v, ButtonFill: v, InputFocus: v}
		th.Normalize()
		if errs := th.Validate(); len(errs) != 3 {
			t.Errorf("%q: want 3 refused fields, got %v", v, errs)
		}
		css := string(th.CSS())
		for _, frag := range []string{"</style", "script", "url(", "@import", "javascript", "expression", "evil"} {
			if strings.Contains(strings.ToLower(css), frag) && !strings.Contains(css, "/kyc/hosted/assets/fonts/") {
				t.Errorf("%q reached the stylesheet: %s", v, css)
			}
		}
		if strings.Contains(css, "--bg") {
			t.Errorf("%q: an unchecked colour was written: %s", v, css)
		}
	}
	for _, f := range []string{"Comic Sans", "inter'); @import url(x)", "../../etc/passwd", "plus-jakarta-sans"} {
		th := Theme{Font: f}
		th.Normalize()
		if len(th.Validate()) != 1 {
			t.Errorf("font %q accepted", f)
		}
		if css := string(th.CSS()); strings.Contains(css, "@font-face") || strings.Contains(css, "--font") {
			t.Errorf("font %q reached the stylesheet", f)
		}
	}
	for _, s := range []string{"x</title><script>", "a\nb", "{}", "a‮b"} {
		if errs := (Theme{PageTitle: s}).Validate(); len(errs) != 1 {
			t.Errorf("title %q accepted", s)
		}
	}
	if _, err := Decode([]byte(`{"page_background":"#ffffff","custom_css":"body{}"}`)); err == nil {
		t.Fatal("an unknown field (custom_css) was accepted")
	}
	if errs := (Theme{CardRadius: intp(25), ButtonRadius: intp(-1), CardFrame: "dotted", Preset: "neon", Logo: "x"}).Validate(); len(errs) != 5 {
		t.Fatalf("sizes, frame, preset or logo accepted: %v", errs)
	}
}

func TestThemeCSSIsTheCheckedValues(t *testing.T) {
	InstalledFonts = map[string]bool{"inter-latin-var.woff2": true}
	th := Theme{Preset: "dark", PageBackground: "#0B1020", CardSurface: "#111827", ButtonFill: "#2563EB", ButtonText: "#FFFFFF", CardRadius: intp(12), CardFrame: "shadow", Font: "inter"}
	th.Normalize()
	if errs := th.Validate(); len(errs) != 0 {
		t.Fatal(errs)
	}
	css := string(th.CSS())
	for _, want := range []string{"--bg: #0b1020", "--surface: #111827", "--brand: #2563eb", "--card-radius: 12px", "--card-shadow:", "color-scheme: dark",
		"font-family: 'Inter'", "url('/kyc/hosted/assets/fonts/inter-latin-var.woff2')", "@media (prefers-color-scheme: dark)"} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %q in %s", want, css)
		}
	}
	if th.Hash() == (Theme{}).Hash() {
		t.Fatal("the hash does not follow the theme")
	}
}

func TestContrastWarnings(t *testing.T) {
	if r := Contrast("#000000", "#ffffff"); r != 21 {
		t.Fatalf("black on white %v", r)
	}
	if r := Contrast("#ffffff", "#ff5100"); r >= MinContrast {
		t.Fatalf("pyPSX's own orange %v", r)
	}
	w := Theme{ButtonFill: "#ffff00", ButtonText: "#ffffff", TextColor: "#777777", PageBackground: "#888888"}.Warnings()
	pairs := map[string]bool{}
	for _, x := range w {
		pairs[x.Pair] = true
	}
	if !pairs["button_text/button_fill"] || !pairs["text_color/page_background"] {
		t.Fatalf("low contrast not warned: %v", w)
	}
	if len((Theme{ButtonFill: "#1d4ed8", ButtonText: "#ffffff"}).Warnings()) != 0 {
		t.Fatal("a good theme was warned")
	}
}

// The display name goes into OTP emails: one line, Latin letters only, and never pyPSX,
// CDC or a regulator under a lookalike spelling (Step 3a.5).
func TestDisplayNameBlocksSpoofing(t *testing.T) {
	for _, ok := range []string{"Acme Invest", "Bright & Co.", "O'Neil Capital", "Zameen-e-Mali 2"} {
		if got, why := DisplayName("  " + ok + "  "); why != "" || got != ok {
			t.Errorf("%q refused: %s", ok, why)
		}
	}
	for _, bad := range []string{"pyPSX", "PYPSX Securities", "py-psx", "pyp5x", "PyPSX\nSupport", "Acme\r\nBcc: x@y", "CDC", "C D C",
		"cdc accounts", "Central Depository", "NCCPL Desk", "SECP", "Ρyрsx" /* Greek and Cyrillic */, "Acme​Bank", "a", strings.Repeat("x", 41),
		"Acme <b>", "Nadra Help", "mypypsxapp"} {
		if _, why := DisplayName(bad); why == "" {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSlugReservedPrefixes(t *testing.T) {
	if host, why := Slug("acme"); why != "" || host != "acmekyc.pypsx.com" {
		t.Fatal(host, why)
	}
	for _, bad := range []string{"broker", "brokerapi", "admin", "api", "apiary", "test", "testco", "pypsx", "www", "a", "-acme", "acme-", "ac--me", "Acme", "acme.evil", "acme_co", strings.Repeat("a", 31)} {
		if _, why := Slug(bad); why == "" {
			t.Errorf("%q accepted", bad)
		}
	}
	if SlugFromHost("acmekyc.pypsx.com:443") != "acme" || SlugFromHost("kyc.pypsx.com") != "" || SlugFromHost("brokerkyc.pypsx.com") != "" || SlugFromHost("acmekyc.pypsx.com.evil.test") != "" {
		t.Fatal("host to slug")
	}
}

func TestLogoIsPNGOnlyAndRewritten(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	img.Set(1, 1, color.RGBA{255, 0, 0, 255})
	var b bytes.Buffer
	png.Encode(&b, img)
	polyglot := append(append([]byte{}, b.Bytes()...), []byte("<script>alert(1)</script>")...)
	out, sum, err := CheckLogo(polyglot)
	if err != nil || len(sum) != 64 {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("<script")) {
		t.Fatal("trailing data of the upload was kept")
	}
	for _, bad := range [][]byte{
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`),
		[]byte("\x89PNG\r\n\x1a\nnot really"),
		[]byte("GIF89a"),
		make([]byte, MaxLogoBytes+1),
	} {
		if _, _, err := CheckLogo(bad); err == nil {
			t.Errorf("accepted %q", bad[:min(len(bad), 12)])
		}
	}
	tiny := image.NewRGBA(image.Rect(0, 0, 4, 4))
	b.Reset()
	png.Encode(&b, tiny)
	if _, _, err := CheckLogo(b.Bytes()); err == nil {
		t.Fatal("a 4px logo was accepted")
	}
}

// PR 2 (owner, 2026-12-08): the light palette asked for, from allowlisted tokens only.
func specPalette() Theme {
	w, ir, cr := 600, 8, 16
	return Theme{Preset: "light", Font: "inter",
		PageBackground: "#f9fafb", CardSurface: "#ffffff", CardBorder: "#e5e7eb", CardFrame: "line", CardRadius: &cr,
		ButtonFill: "#facc15", ButtonHover: "#fde047", ButtonText: "#111827", ButtonWeight: &w,
		SecondaryFill: "#ffffff", SecondaryBorder: "#d1d5db", SecondaryText: "#1f2937",
		TextColor: "#111827", MutedText: "#6b7280",
		InputSurface: "#ffffff", InputBorder: "#d1d5db", InputFocus: "#facc15", InputPlaceholder: "#9ca3af", InputRadius: &ir,
		ErrorText: "#991b1b", ErrorBackground: "#fef2f2", ErrorBorder: "#fecaca",
		SelectedBorder: "#facc15", SelectedBackground: "#fefce8"}
}

func TestSpecPaletteIsAllowlistedTokens(t *testing.T) {
	InstalledFonts["inter-latin-var.woff2"] = true
	th := specPalette()
	th.Normalize()
	if errs := th.Validate(); len(errs) != 0 {
		t.Fatalf("the palette was refused: %v", errs)
	}
	css := string(th.CSS())
	for _, want := range []string{"--bg: #f9fafb", "--surface: #ffffff", "--border: #e5e7eb", "--card-radius: 16px", "--card-border-width: 1px",
		"--brand: #facc15", "--brand-hover: #fde047", "--brand-ink: #111827", "--btn-weight: 600",
		"--btn2-bg: #ffffff", "--btn2-border: #d1d5db", "--btn2-ink: #1f2937", "--text: #111827", "--text-2: #6b7280",
		"--input-bg: #ffffff", "--input-border: #d1d5db", "--focus: #facc15", "--input-placeholder: #9ca3af", "--input-radius: 8px",
		"--err-text: #991b1b", "--err-bg: #fef2f2", "--err-border: #fecaca", "--err-pad: 10px 12px", "--err-border-width: 1px",
		"--choice-border: #facc15", "--choice-bg: #fefce8", "font-family: 'Inter'", "/kyc/hosted/assets/fonts/inter-latin-var.woff2"} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
	// Still data only: no URL but the allowlisted font file, nothing a partner typed.
	if strings.Count(css, "url(") != 1 || strings.ContainsAny(css, "<>\\") {
		t.Fatalf("unexpected content in the stylesheet:\n%s", css)
	}
	// WCAG AA: the palette passes everywhere but its placeholder grey (2.54:1), which is warned.
	w := th.Warnings()
	if len(w) != 1 || w[0].Pair != "input_placeholder/input_surface" {
		t.Fatalf("warnings: %v", w)
	}
}

func TestNewTokensRefuseBadValues(t *testing.T) {
	bad, far := 650, 25
	th := Theme{ButtonWeight: &bad, InputRadius: &far, SecondaryFill: "red", ErrorBackground: "#12345", SelectedBorder: "url(x)"}
	th.Normalize()
	got := map[string]bool{}
	for _, e := range th.Validate() {
		got[e.Field] = true
	}
	for _, f := range []string{"button_weight", "input_radius", "secondary_fill", "error_background", "selected_border"} {
		if !got[f] {
			t.Errorf("%s was not refused (%v)", f, got)
		}
	}
	if _, err := Decode([]byte(`{"selected_border":"#000000","custom_css":"x"}`)); err == nil {
		t.Fatal("an unknown field was accepted")
	}
	if _, err := Decode([]byte(`{"selected_border":"#000000","button_weight":600,"input_radius":8}`)); err != nil {
		t.Fatalf("the new fields were refused: %v", err)
	}
}

// A preset writes the Stage 3 colours in full, never the new tokens: a theme saved before
// PR 2 (or one that sets none of them) looks exactly as it did.
func TestPresetLeavesNewTokensToPyPSX(t *testing.T) {
	for _, preset := range []string{"light", "dark"} {
		css := string(Theme{Preset: preset}.CSS())
		for _, p := range []string{"--btn2-", "--input-placeholder", "--err-", "--choice-", "--btn-weight", "--input-radius"} {
			if strings.Contains(css, p) {
				t.Errorf("%s preset wrote %s", preset, p)
			}
		}
		if !strings.Contains(css, "--bg:") {
			t.Errorf("%s preset lost its base colours", preset)
		}
	}
	// pyPSX's own look keeps its one known warning (white on its orange, 3.27:1) and gains none.
	if w := (Theme{}).Warnings(); len(w) != 1 || w[0].Pair != "button_text/button_fill" {
		t.Fatalf("pyPSX's own look: %v", w)
	}
}

// Owner, 2026-12-09: a light theme on a device in dark mode drew the chosen card and a second
// button's hover in pyPSX's near-black grey. The theme now sets the greys from its own colours,
// for both modes; pyPSX's own look (no preset, no card or text colour) still writes none.
func TestThemeGreysFollowTheTheme(t *testing.T) {
	for _, c := range []struct {
		name string
		th   Theme
		want string // inset, border, success fill; "" for none
	}{
		{"pyPSX's own look", Theme{}, ""},
		{"another colour only", Theme{ButtonFill: "#facc15"}, ""},
		{"light preset", Theme{Preset: "light"}, "#f0efec #d2d0ca #e7f3ec"},
		{"dark preset", Theme{Preset: "dark"}, "#1f1f1c #3a3a35 #242b26"},
		{"the requested palette", specPalette(), "#f1f1f2 #d4d5d8 #e6efea"},
		{"dark text only", Theme{TextColor: "#111827"}, "#f1f1f2 #d4d5d8 #e6efea"},
		{"light text only", Theme{TextColor: "#f4f3ef"}, "#252523 #403f3d #242d26"},
	} {
		g, ok := c.th.Greys()
		got := ""
		if ok {
			got = g.Inset + " " + g.Strong + " " + g.OKBackground
		}
		if got != c.want {
			t.Errorf("%s: greys %q, want %q", c.name, got, c.want)
		}
		css := string(c.th.CSS())
		if n := strings.Count(css, "--inset:"); (c.want == "" && n != 0) || (c.want != "" && n != 2) {
			t.Errorf("%s: --inset written %d times (light and dark devices alike)", c.name, n)
		}
	}
	h := specPalette()
	h.SecondaryHover = "#fde047"
	if css := string(h.CSS()); !strings.Contains(css, "--btn2-hover: #fde047") {
		t.Fatalf("the second button's hover: %s", css)
	}
	if w := (Theme{SecondaryText: "#ffffff", SecondaryHover: "#fefefe"}).Warnings(); len(w) == 0 {
		t.Fatal("white on near-white hover was not warned")
	}
}
