package desktop

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// brandIconPNG reads the embedded master icon from the repository so the
// identity tests tint the real logo rather than a synthetic square.
func brandIconPNG(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "desktop", "assets", "icon.png"))
	if err != nil {
		t.Fatalf("read desktop/assets/icon.png: %v", err)
	}
	return data
}

func TestProjectName(t *testing.T) {
	cases := map[string]string{
		"/Users/me/work/ogcode":  "ogcode",
		"/Users/me/work/ogcode/": "ogcode",
		`C:\Users\me\proj`:       "proj",
		`C:\`:                    `C:\`,
		"/":                      "/",
		"":                       "",
		"relative":               "relative",
	}
	for input, want := range cases {
		if got := ProjectName(input); got != want {
			t.Errorf("ProjectName(%q) = %q, want %q", input, got, want)
		}
	}
	if got := DisplayName("ogcode"); got != "ogcode — ogcode" {
		t.Errorf("DisplayName(ogcode) = %q", got)
	}
	if got := DisplayName(""); got != "ogcode" {
		t.Errorf("DisplayName(\"\") = %q, want ogcode", got)
	}
}

func TestProjectColorPrefersChosenAccentElseDerived(t *testing.T) {
	dir := t.TempDir()
	// A user-chosen accent wins verbatim, normalised to lowercase "#rrggbb".
	if got := ProjectColor(dir, "#3B82F6"); got != "#3b82f6" {
		t.Errorf("ProjectColor(chosen accent) = %q, want #3b82f6", got)
	}
	if got := ProjectColor(dir, "#ABC"); got != "#aabbcc" {
		t.Errorf("ProjectColor(short hex) = %q, want #aabbcc", got)
	}
	// The default black is "no choice yet": a stable colour derived from the
	// project directory, so two default projects still get different windows.
	derived := ProjectColor(dir, DefaultProjectAccent)
	if derived != ProjectColor(dir, "") || derived != ProjectColor(dir, "#000000") {
		t.Errorf("derived colour is not stable across empty/black accent: %q", derived)
	}
	if !isDerivedPaletteColor(derived) {
		t.Errorf("derived colour %q is not in the project palette", derived)
	}
	if !isDerivedPaletteColor(DerivedProjectColor(dir + "/sub")) {
		t.Errorf("sub directory derived colour is not in the palette")
	}
	// No project directory: the brand orange stays.
	if got := ProjectColor("", DefaultProjectAccent); got != defaultBrandColor {
		t.Errorf("ProjectColor(no dir) = %q, want %q", got, defaultBrandColor)
	}
}

func isDerivedPaletteColor(hex string) bool {
	for _, c := range derivedPalette {
		if c == hex {
			return true
		}
	}
	return false
}

func TestProjectIDIsStablePerDirectory(t *testing.T) {
	dir := t.TempDir()
	id := ProjectID(dir)
	if len(id) != 16 {
		t.Fatalf("ProjectID length = %d (%q), want 16", len(id), id)
	}
	if id != ProjectID(dir) {
		t.Errorf("ProjectID is not stable: %q vs %q", id, ProjectID(dir))
	}
	// A trailing slash names the same directory.
	if id != ProjectID(dir+string(filepath.Separator)) {
		t.Errorf("ProjectID differs with a trailing slash")
	}
	if ProjectID("") != "" {
		t.Errorf("ProjectID(\"\") = %q, want empty", ProjectID(""))
	}
}

func TestRenderTintedIconsRecoloursTheTileAndKeepsTheGlyph(t *testing.T) {
	base := brandIconPNG(t)
	frames, err := renderTintedIcons(base, "#2563eb")
	if err != nil {
		t.Fatalf("renderTintedIcons: %v", err)
	}
	for _, size := range iconSizes {
		img, err := png.Decode(bytes.NewReader(frames[size]))
		if err != nil {
			t.Fatalf("decode %dpx frame: %v", size, err)
		}
		if got := img.Bounds().Dx(); got != size {
			t.Errorf("%dpx frame width = %d", size, got)
		}
	}
	master, _ := png.Decode(bytes.NewReader(frames[1024]))
	// Tile fill (upper middle, inside the rounded square): the project colour.
	r, g, b, a := master.At(512, 80).RGBA()
	if a == 0 {
		t.Fatal("tile fill pixel is transparent")
	}
	if pr, pg, pb := uint8(r>>8), uint8(g>>8), uint8(b>>8); pr != 0x25 || pg != 0x63 || pb != 0xeb {
		t.Errorf("tile fill = #%02x%02x%02x, want #2563eb", pr, pg, pb)
	}
	white := 0
	for y := 0; y < 1024; y++ {
		for x := 0; x < 1024; x++ {
			r, g, b, a := master.At(x, y).RGBA()
			if a>>8 == 0xff && r>>8 > 0xf0 && g>>8 > 0xf0 && b>>8 > 0xf0 {
				white++
			}
		}
	}
	if white == 0 {
		t.Error("no light glyph pixels remained after tinting")
	}
	// Corner outside the rounded square stays transparent.
	if _, _, _, a := master.At(2, 2).RGBA(); a != 0 {
		t.Errorf("corner alpha = %d, want transparent", a>>8)
	}

	// A saturated mid-tone accent keeps the logo's white mark (only a light
	// tile flips it dark).
	violet, err := renderTintedIcons(base, "#8b5cf6")
	if err != nil {
		t.Fatalf("renderTintedIcons(violet): %v", err)
	}
	violetMaster, _ := png.Decode(bytes.NewReader(violet[1024]))
	violetWhite := 0
	for y := 0; y < 1024; y++ {
		for x := 0; x < 1024; x++ {
			r, g, b, a := violetMaster.At(x, y).RGBA()
			if a>>8 == 0xff && r>>8 > 0xf0 && g>>8 > 0xf0 && b>>8 > 0xf0 {
				violetWhite++
			}
		}
	}
	if violetWhite == 0 {
		t.Error("violet accent lost the white logo mark")
	}

	// A light target flips the glyph to near-black so the mark still reads.
	light, err := renderTintedIcons(base, "#f8f8fa")
	if err != nil {
		t.Fatalf("renderTintedIcons(light): %v", err)
	}
	lightMaster, _ := png.Decode(bytes.NewReader(light[1024]))
	dark := 0
	for y := 0; y < 1024; y++ {
		for x := 0; x < 1024; x++ {
			r, g, b, a := lightMaster.At(x, y).RGBA()
			if a>>8 == 0xff && r>>8 < 0x30 && g>>8 < 0x30 && b>>8 < 0x30 {
				dark++
			}
		}
	}
	if dark == 0 {
		t.Error("light tile kept a white glyph (invisible); want a dark glyph")
	}
}

func TestEncodeICNSChunksArePNGFrames(t *testing.T) {
	frames, err := renderTintedIcons(brandIconPNG(t), "#e11d48")
	if err != nil {
		t.Fatal(err)
	}
	icns := encodeICNS(frames)
	if string(icns[:4]) != "icns" {
		t.Fatalf("magic = %q, want icns", icns[:4])
	}
	if got := binary.BigEndian.Uint32(icns[4:8]); int(got) != len(icns) {
		t.Errorf("declared length = %d, file length %d", got, len(icns))
	}
	seen := map[string]bool{}
	for off := 8; off < len(icns); {
		typ := string(icns[off : off+4])
		size := int(binary.BigEndian.Uint32(icns[off+4 : off+8]))
		if off+size > len(icns) {
			t.Fatalf("chunk %s overruns the file", typ)
		}
		if !bytes.HasPrefix(icns[off+8:off+size], []byte("\x89PNG\r\n\x1a\n")) {
			t.Errorf("chunk %s is not a PNG frame", typ)
		}
		seen[typ] = true
		off += size
	}
	for _, typ := range []string{"icp4", "icp5", "icp6", "ic07", "ic08", "ic09", "ic10"} {
		if !seen[typ] {
			t.Errorf("icns missing chunk %s", typ)
		}
	}
}

func TestEncodeICOEntriesArePNGFrames(t *testing.T) {
	frames, err := renderTintedIcons(brandIconPNG(t), "#16a34a")
	if err != nil {
		t.Fatal(err)
	}
	sizes := []int{16, 32, 48, 64, 128, 256}
	ico := encodeICO(frames, sizes)
	if got := binary.LittleEndian.Uint16(ico[4:6]); int(got) != len(sizes) {
		t.Fatalf("ico count = %d, want %d", got, len(sizes))
	}
	for i, size := range sizes {
		entry := ico[6+i*16 : 6+(i+1)*16]
		dim := entry[0]
		if size >= 256 {
			if dim != 0 {
				t.Errorf("entry %d dim = %d, want 0 for 256", i, dim)
			}
		} else if int(dim) != size {
			t.Errorf("entry %d dim = %d, want %d", i, dim, size)
		}
		off := binary.LittleEndian.Uint32(entry[12:16])
		length := binary.LittleEndian.Uint32(entry[8:12])
		if !bytes.HasPrefix(ico[off:off+length], []byte("\x89PNG\r\n\x1a\n")) {
			t.Errorf("entry %d payload is not a PNG frame", i)
		}
	}
}

func TestWriteProjectIconsRendersOnceAndRefreshesOnColorChange(t *testing.T) {
	t.Setenv("OGCODE_HOME", t.TempDir())
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	pinEmbeddedFiles(t, map[string][]byte{"assets/icon.png": brandIconPNG(t)})
	projectDir := t.TempDir()

	id, err := WriteProjectIcons(projectDir, DefaultProjectAccent)
	if err != nil {
		t.Fatalf("WriteProjectIcons: %v", err)
	}
	if id.Project != filepath.Base(projectDir) {
		t.Errorf("identity project = %q, want %q", id.Project, filepath.Base(projectDir))
	}
	if id.DisplayName != "ogcode — "+filepath.Base(projectDir) {
		t.Errorf("identity display name = %q", id.DisplayName)
	}
	if id.ID != ProjectID(projectDir) {
		t.Errorf("identity id = %q, want %q", id.ID, ProjectID(projectDir))
	}
	if id.Color != DerivedProjectColor(projectDir) {
		t.Errorf("identity colour = %q, want derived %q", id.Color, DerivedProjectColor(projectDir))
	}
	for _, p := range []string{id.IconPNG, id.IconICNS, id.IconICO} {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			t.Errorf("icon %s missing or empty: %v", p, err)
		}
	}
	if !strings.HasPrefix(filepath.Base(id.IconPNG), "icon.png") {
		t.Errorf("icon png path = %q", id.IconPNG)
	}
	pngBefore, _ := os.ReadFile(id.IconPNG)
	markerBefore, err := os.ReadFile(filepath.Join(id.AssetsDir, "identity.txt"))
	if err != nil {
		t.Fatalf("identity marker: %v", err)
	}

	// Same colour: nothing is re-rendered (marker kept, files kept).
	again, err := WriteProjectIcons(projectDir, DefaultProjectAccent)
	if err != nil {
		t.Fatalf("second WriteProjectIcons: %v", err)
	}
	if again.Color != id.Color {
		t.Errorf("second colour = %q, want %q", again.Color, id.Color)
	}
	if markerAfter, _ := os.ReadFile(filepath.Join(id.AssetsDir, "identity.txt")); !bytes.Equal(markerAfter, markerBefore) {
		t.Error("same-colour call rewrote the identity marker")
	}

	// A chosen accent re-renders the icons in the project colour.
	chosen, err := WriteProjectIcons(projectDir, "#3b82f6")
	if err != nil {
		t.Fatalf("WriteProjectIcons(accent): %v", err)
	}
	if chosen.Color != "#3b82f6" {
		t.Errorf("colour = %q, want #3b82f6", chosen.Color)
	}
	pngAfter, _ := os.ReadFile(chosen.IconPNG)
	if bytes.Equal(pngAfter, pngBefore) {
		t.Error("icon PNG did not change when the accent colour changed")
	}
	master, err := png.Decode(bytes.NewReader(pngAfter))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, b, _ := master.At(512, 80).RGBA(); uint8(r>>8) != 0x3b || uint8(g>>8) != 0x82 || uint8(b>>8) != 0xf6 {
		t.Errorf("refreshed tile = #%02x%02x%02x, want #3b82f6", r>>8, g>>8, b>>8)
	}
}

func TestPrepareProjectWithoutDirectoryIsNil(t *testing.T) {
	id, err := PrepareProject("", "")
	if err != nil || id != nil {
		t.Fatalf("PrepareProject(\"\") = %+v, %v; want nil, nil", id, err)
	}
}

func TestPrepareProjectBuildsPerProjectDarwinBundle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("per-project app bundles are macOS-only")
	}
	pinPlatform(t, "darwin-arm64")
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	pinEmbeddedFiles(t, map[string][]byte{"assets/icon.png": brandIconPNG(t)})

	// A stand-in shared runtime bundle (its Frameworks dir stands for the
	// 250 MB framework the clone reuses).
	dir, err := RuntimeDir()
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(dir, "Electron.app", "Contents")
	for _, sub := range []string{"MacOS", "Resources", filepath.Join("Frameworks", "Electron Framework.framework")} {
		if err := os.MkdirAll(filepath.Join(shared, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(shared, "Info.plist"), []byte(electronInfoPlist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "MacOS", "Electron"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "Frameworks", "Electron Framework.framework", "Version"), []byte("45.8.2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "Resources", "ogcode.icns"), []byte("brand"), 0o644); err != nil {
		t.Fatal(err)
	}

	projectDir := t.TempDir()
	id, err := PrepareProject(projectDir, "#3b82f6")
	if err != nil {
		t.Fatalf("PrepareProject: %v", err)
	}
	if id == nil {
		t.Fatal("PrepareProject returned nil identity for a project directory")
	}
	bundle := filepath.Join(id.AssetsDir, projectBundleName)
	wantExe := filepath.Join(bundle, "Contents", "MacOS", "Electron")
	if id.Executable != wantExe {
		t.Errorf("Executable = %q, want %q", id.Executable, wantExe)
	}
	if st, err := os.Stat(wantExe); err != nil || st.IsDir() {
		t.Fatalf("project bundle executable missing: %v", err)
	}
	// The clone carried the framework along.
	if _, err := os.Stat(filepath.Join(bundle, "Contents", "Frameworks", "Electron Framework.framework", "Version")); err != nil {
		t.Errorf("cloned bundle is missing the framework: %v", err)
	}
	plist, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<key>CFBundleName</key>\n\t<string>ogcode — " + filepath.Base(projectDir) + "</string>",
		"<key>CFBundleDisplayName</key>\n\t<string>ogcode — " + filepath.Base(projectDir) + "</string>",
		"<key>CFBundleIdentifier</key>\n\t<string>in.ogcode.desktop." + id.ID + "</string>",
	} {
		if !strings.Contains(string(plist), want) {
			t.Errorf("project bundle plist missing %q\n%s", want, plist)
		}
	}
	icns, err := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", brandIconFile))
	if err != nil {
		t.Fatal(err)
	}
	wantICNS, _ := os.ReadFile(id.IconICNS)
	if !bytes.Equal(icns, wantICNS) {
		t.Error("bundle icon is not the project's tinted icns")
	}

	// A second preparation patches in place: no re-clone, and an existing
	// bundle keeps files the clone would have dropped.
	keep := filepath.Join(bundle, "Contents", "Resources", "keep.txt")
	if err := os.WriteFile(keep, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareProject(projectDir, "#e11d48"); err != nil {
		t.Fatalf("second PrepareProject: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("second PrepareProject re-cloned the bundle (keep.txt gone): %v", err)
	}
	// The new accent also reaches the existing bundle's icon (WriteProjectIcons
	// refreshes it), so the next launch shows it before the shell starts.
	icns2, _ := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", brandIconFile))
	if bytes.Equal(icns2, wantICNS) {
		t.Error("bundle icon did not follow the accent change")
	}
}
