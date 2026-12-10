package server

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// themePresets mirrors PRESETS in web/src/pages/settings/general.tsx — the
// colours a user can pick without touching the hex field.
var themePresets = []struct {
	name string
	hex  string
}{
	{"Black", "#000000"},
	{"Orange", "#ff5e1f"},
	{"Violet", "#5e6ad2"},
	{"Blue", "#3b82f6"},
	{"Indigo", "#6366f1"},
	{"Purple", "#8b5cf6"},
	{"Rose", "#f43f5e"},
	{"Amber", "#f59e0b"},
	{"Emerald", "#10b981"},
	{"Cyan", "#06b6d4"},
	{"Pink", "#ec4899"},
}

// worstOn returns the lowest contrast an ink hex reaches on the given surfaces,
// each bare and under its 12% accent wash (the selected-row / pill background).
func worstOn(ink string, surfaces []string) float64 {
	w := math.Inf(1)
	ir, ig, ib, err := parseHex(ink)
	if err != nil {
		return 0
	}
	for _, surface := range surfaces {
		w = math.Min(w, contrastRatio(ink, surface))
		w = math.Min(w, contrastRatio(ink, compositeHex(ir, ig, ib, 0.12, surface)))
	}
	return w
}

// TestDeriveTheme_LabelsClearAAOnAccentAndHover pins the whole point of the
// label picker: the text drawn on a filled button must clear AA whether or not
// the pointer is resting on it, for every preset the UI offers.
func TestDeriveTheme_LabelsClearAAOnAccentAndHover(t *testing.T) {
	for _, preset := range themePresets {
		t.Run(preset.name, func(t *testing.T) {
			th := deriveTheme(preset.hex, "/proj")
			if got := contrastRatio(th.OnPrimary, th.Accent); got < minLabelContrast {
				t.Errorf("label %s on accent %s = %.2f:1, want >= %.1f", th.OnPrimary, th.Accent, got, minLabelContrast)
			}
			if got := contrastRatio(th.OnPrimary, th.AccentHover); got < minLabelContrast {
				t.Errorf("label %s on hover %s = %.2f:1, want >= %.1f", th.OnPrimary, th.AccentHover, got, minLabelContrast)
			}
			if th.OnPrimary != "#ffffff" && th.OnPrimary != "#0a0a0b" {
				t.Errorf("label = %s, want one of the two fixed labels", th.OnPrimary)
			}
		})
	}
}

// TestDeriveTheme_AccentInkClearsAAOnEverySurface pins the per-mode accent ink:
// the accent used as TEXT has to read on every surface of its mode, including
// the tinted chip a selected row or pill draws behind it.
func TestDeriveTheme_AccentInkClearsAAOnEverySurface(t *testing.T) {
	for _, preset := range themePresets {
		t.Run(preset.name, func(t *testing.T) {
			th := deriveTheme(preset.hex, "/proj")
			if got := worstOn(th.AccentInk, darkSurfaces); got < minLabelContrast {
				t.Errorf("dark ink %s worst = %.2f:1, want >= %.1f", th.AccentInk, got, minLabelContrast)
			}
			if got := worstOn(th.AccentInkLight, lightSurfaces); got < minLabelContrast {
				t.Errorf("light ink %s worst = %.2f:1, want >= %.1f", th.AccentInkLight, got, minLabelContrast)
			}
			// The ink must stay recognisably the chosen hue, not collapse to a
			// neutral: the accent's hue survives the lightness walk.
			if ah, _, _ := mustHSL(t, th.Accent); math.Abs(ah-mustHue(t, th.AccentInk)) > 0.01 {
				t.Errorf("dark ink hue %.3f drifted from accent hue %.3f", mustHue(t, th.AccentInk), ah)
			}
		})
	}
}

func mustHSL(t *testing.T, hex string) (h, s, l float64) {
	t.Helper()
	r, g, b, err := parseHex(hex)
	if err != nil {
		t.Fatalf("parseHex(%q): %v", hex, err)
	}
	return rgbToHSL(r, g, b)
}

func mustHue(t *testing.T, hex string) float64 {
	t.Helper()
	h, _, _ := mustHSL(t, hex)
	return h
}

// TestDeriveTheme_DegeneratePrimariesStillClearAA covers the ends of the range:
// near-black and near-white inputs are clamped into a visible accent and still
// get a passing label and ink, and garbage falls back to the brand orange.
func TestDeriveTheme_DegeneratePrimariesStillClearAA(t *testing.T) {
	for _, hex := range []string{"#000000", "#050505", "#ffffff", "#fefefe", "#0000ff", "#ffff00", "#808080", "not-a-color"} {
		t.Run(hex, func(t *testing.T) {
			th := deriveTheme(hex, "/proj")
			if got := contrastRatio(th.OnPrimary, th.Accent); got < minLabelContrast {
				t.Errorf("label on accent = %.2f:1, want >= %.1f", got, minLabelContrast)
			}
			if got := contrastRatio(th.OnPrimary, th.AccentHover); got < minLabelContrast {
				t.Errorf("label on hover = %.2f:1, want >= %.1f", got, minLabelContrast)
			}
			if got := worstOn(th.AccentInk, darkSurfaces); got < minLabelContrast {
				t.Errorf("dark ink worst = %.2f:1, want >= %.1f", got, minLabelContrast)
			}
			if got := worstOn(th.AccentInkLight, lightSurfaces); got < minLabelContrast {
				t.Errorf("light ink worst = %.2f:1, want >= %.1f", got, minLabelContrast)
			}
		})
	}

	if th := deriveTheme("not-a-color", "/proj"); th.PrimaryColor != "#6366f1" {
		t.Errorf("fallback primary = %s, want #6366f1", th.PrimaryColor)
	}
}

// TestDeriveTheme_DefaultIsSolidBlack pins the default accent: pure black
// stays #000000 (no near-black lift), carries a white label, and its dark ink
// still clears AA by walking to grey.
func TestDeriveTheme_DefaultIsSolidBlack(t *testing.T) {
	th := deriveTheme(defaultPrimaryColor, "/proj")
	if th.PrimaryColor != "#000000" || th.Accent != "#000000" || th.AccentHover != "#000000" {
		t.Errorf("default palette = primary %s accent %s hover %s, want all #000000", th.PrimaryColor, th.Accent, th.AccentHover)
	}
	if th.OnPrimary != "#ffffff" {
		t.Errorf("default label = %s, want #ffffff on solid black", th.OnPrimary)
	}
	if got := worstOn(th.AccentInk, darkSurfaces); got < minLabelContrast {
		t.Errorf("dark ink %s worst = %.2f:1, want >= %.1f", th.AccentInk, got, minLabelContrast)
	}
}

// TestLabelFor_PrefersTheMarginOverBothFills documents the rule: the label is
// whichever fixed colour clears accent AND hover by the wider margin.
func TestLabelFor_PrefersTheMarginOverBothFills(t *testing.T) {
	if got := labelFor("#6366f1", "#373bf3"); got != "#ffffff" {
		t.Errorf("indigo label = %s, want #ffffff", got)
	}
	if got := labelFor("#ff5e1f", "#f54500"); got != "#0a0a0b" {
		t.Errorf("orange label = %s, want #0a0a0b", got)
	}
}

// TestDeriveTheme_CanonicalisesPrimaryColor pins the stored form: whatever
// shape the caller sent, the palette reports lowercase "#rrggbb" \u2014 the only
// form the settings colour input accepts back.
func TestDeriveTheme_CanonicalisesPrimaryColor(t *testing.T) {
	for in, want := range map[string]string{
		"#abc":    "#aabbcc",
		"#ABCDEF": "#abcdef",
		"ff5e1f":  "#ff5e1f",
		" #F00 ":  "#ff0000",
	} {
		if got := deriveTheme(in, "/proj").PrimaryColor; got != want {
			t.Errorf("deriveTheme(%q).PrimaryColor = %s, want %s", in, got, want)
		}
	}
}

// TestHandleSetTheme_RejectsInvalidHex pins the validation contract: garbage
// is a 400, never a silently substituted favourite colour stored as the
// user's choice.
func TestHandleSetTheme_RejectsInvalidHex(t *testing.T) {
	srv := newTestServer(t)
	for _, body := range []string{`{"primaryColor":"garbage"}`, `{"primaryColor":"#12"}`, `{"primaryColor":""}`, `not json`} {
		rec := httptest.NewRecorder()
		srv.handleSetTheme(rec, httptest.NewRequest(http.MethodPost, "/api/theme", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400 (body: %s)", body, rec.Code, rec.Body.String())
		}
	}
	// A valid shorthand is accepted and stored canonically.
	rec := httptest.NewRecorder()
	srv.handleSetTheme(rec, httptest.NewRequest(http.MethodPost, "/api/theme", strings.NewReader(`{"primaryColor":"#abc"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST #abc = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var got Theme
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode theme: %v", err)
	}
	if got.PrimaryColor != "#aabbcc" {
		t.Errorf("stored primary = %s, want #aabbcc", got.PrimaryColor)
	}
}
