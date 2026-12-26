package desktop

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
)

// DefaultProjectAccent is the theme's default primary colour. An accent still
// at this value means the user has not picked a project colour.
const DefaultProjectAccent = "#000000"

// defaultBrandColor is the icon tint when no project directory is known: the
// brand orange of assets/ogcode-logo.svg.
const defaultBrandColor = "#ff5e1f"

// projectBundleName is the macOS per-project app bundle's folder name inside
// the project's identity directory (its display name comes from Info.plist).
const projectBundleName = "ogcode.app"

// derivedPalette are the colours a project gets while its accent is still the
// default black, keyed by a hash of the project directory so two default
// projects still get different window identities. Ordered for contrast on a
// white glyph (the glyph itself flips to dark when the target is light).
var derivedPalette = []string{
	"#e11d48", // rose
	"#ea580c", // orange
	"#ca8a04", // gold
	"#16a34a", // green
	"#0d9488", // teal
	"#0284c7", // sky
	"#2563eb", // blue
	"#4f46e5", // indigo
	"#7c3aed", // violet
	"#c026d3", // fuchsia
	"#db2777", // pink
	"#475569", // slate
}

// iconSizes are the raster sizes every per-project icon set renders from the
// 1024 master.
var iconSizes = []int{16, 32, 48, 64, 128, 256, 512, 1024}

// ProjectIdentity is the per-project identity the desktop shell shows: the
// name beside "ogcode", a stable per-project id, the resolved colour and the
// tinted icon set's paths.
type ProjectIdentity struct {
	// Project is just the project's own name, e.g. "ogcode".
	Project string `json:"project"`
	// DisplayName is the app/window name: "ogcode — <project>".
	DisplayName string `json:"displayName"`
	// ID is the 16-hex project id (the per-project profile key).
	ID string `json:"id"`
	// Color is the resolved "#rrggbb" the icon is tinted with.
	Color string `json:"color"`
	// IconPNG, IconICNS and IconICO are the tinted icon set's files.
	IconPNG  string `json:"iconPng"`
	IconICNS string `json:"iconIcns"`
	IconICO  string `json:"iconIco"`
	// Executable is the per-project app bundle executable (macOS), empty when
	// the shared runtime launches directly.
	Executable string `json:"-"`
	// AssetsDir is the per-project identity directory holding the icons.
	AssetsDir string `json:"-"`
}

// DisplayName returns the app/window name "ogcode — <project>", or just
// "ogcode" when no project name is known.
func DisplayName(project string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return brandName
	}
	return brandName + " — " + project
}

// ProjectName returns the short human name of a project directory — its last
// path segment, matching the web UI's projectName() helper: both separators
// count, and a bare Windows drive root (C:\) has no shorter name so it stays
// whole.
func ProjectName(projectDir string) string {
	dir := strings.TrimSpace(projectDir)
	if dir == "" {
		return ""
	}
	parts := strings.FieldsFunc(dir, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return dir
	}
	last := parts[len(parts)-1]
	if len(last) == 2 && last[1] == ':' &&
		((last[0] >= 'a' && last[0] <= 'z') || (last[0] >= 'A' && last[0] <= 'Z')) {
		return dir
	}
	return last
}

// ProjectID is the stable per-project id: the first 16 hex characters of the
// SHA-256 of the canonical project directory (the same key as the per-project
// Electron profile). Empty when no project directory is known.
func ProjectID(projectDir string) string { return projectProfileHash(projectDir) }

// canonicalProjectDir resolves projectDir to an absolute, symlink-free path;
// "" when there is nothing usable to key on.
func canonicalProjectDir(projectDir string) string {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		return ""
	}
	if abs, err := filepath.Abs(projectDir); err == nil {
		projectDir = abs
	}
	if resolved, err := filepath.EvalSymlinks(projectDir); err == nil {
		projectDir = resolved
	}
	projectDir = filepath.Clean(projectDir)
	if projectDir == "" || projectDir == "." {
		return ""
	}
	return projectDir
}

// normalizeProjectHex canonicalises "#rgb" / "#rrggbb" to lowercase "#rrggbb".
func normalizeProjectHex(s string) (string, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(strings.ToLower(s)), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return "", false
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", false
	}
	return "#" + s, true
}

// ProjectColor resolves the colour a project's window identity is tinted with:
// the project's accent colour when the user has chosen one, otherwise a fixed
// colour derived from the project directory so two default-coloured projects
// still look different. With no project directory the brand orange stays.
func ProjectColor(projectDir, accent string) string {
	if hexColor, ok := normalizeProjectHex(accent); ok && hexColor != DefaultProjectAccent {
		return hexColor
	}
	return DerivedProjectColor(projectDir)
}

// DerivedProjectColor is the stable colour of a project that has not picked
// an accent: one palette entry chosen by the hash of its canonical directory.
func DerivedProjectColor(projectDir string) string {
	dir := canonicalProjectDir(projectDir)
	if dir == "" {
		return defaultBrandColor
	}
	sum := sha256.Sum256([]byte(dir))
	return derivedPalette[int(sum[0])%len(derivedPalette)]
}

// ProjectsDir returns the directory holding every project's desktop identity:
// <electron base>/<version>/projects/.
func ProjectsDir() (string, error) {
	base, err := electronBase()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, Version, "projects"), nil
}

// ProjectAssetsDir returns one project's identity directory:
// <electron base>/<version>/projects/<id>/.
func ProjectAssetsDir(projectDir string) (string, error) {
	id := ProjectID(projectDir)
	if id == "" {
		return "", fmt.Errorf("desktop: no project directory to key a window identity on")
	}
	dir, err := ProjectsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id), nil
}

// projectBundleDir is where the macOS per-project app bundle lives inside the
// project's identity directory.
func projectBundleDir(assetsDir string) string {
	return filepath.Join(assetsDir, projectBundleName)
}

// WriteProjectIcons writes (or refreshes, when the resolved colour or the
// embedded master icon changed) the project's tinted icon set into its
// identity directory and, on macOS, into an existing per-project app bundle's
// Resources. It returns the identity with the icon paths and resolved colour.
func WriteProjectIcons(projectDir, accent string) (ProjectIdentity, error) {
	assetsDir, err := ProjectAssetsDir(projectDir)
	if err != nil {
		return ProjectIdentity{}, err
	}
	project := ProjectName(projectDir)
	identity := ProjectIdentity{
		Project:     project,
		DisplayName: DisplayName(project),
		ID:          ProjectID(projectDir),
		Color:       ProjectColor(projectDir, accent),
		IconPNG:     filepath.Join(assetsDir, "icon.png"),
		IconICNS:    filepath.Join(assetsDir, "icon.icns"),
		IconICO:     filepath.Join(assetsDir, "icon.ico"),
		AssetsDir:   assetsDir,
	}
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		return ProjectIdentity{}, fmt.Errorf("create project identity directory %s: %w", assetsDir, err)
	}
	baseIcon, ok := embeddedFiles()["assets/icon.png"]
	if !ok || len(baseIcon) == 0 {
		return ProjectIdentity{}, fmt.Errorf("embedded desktop icon assets/icon.png is missing")
	}
	markerPath := filepath.Join(assetsDir, "identity.txt")
	marker := identityMarker(identity.Color, baseIcon)
	if current, err := os.ReadFile(markerPath); err == nil && string(current) == marker && iconsPresent(identity) {
		return identity, nil
	}
	frames, err := renderTintedIcons(baseIcon, identity.Color)
	if err != nil {
		return ProjectIdentity{}, err
	}
	icns := encodeICNS(frames)
	ico := encodeICO(frames, []int{16, 32, 48, 64, 128, 256})
	for path, data := range map[string][]byte{
		identity.IconPNG:  frames[1024],
		identity.IconICNS: icns,
		identity.IconICO:  ico,
	} {
		if err := writeIfChanged(path, data, 0o644); err != nil {
			return ProjectIdentity{}, err
		}
	}
	// A per-project bundle that already exists carries its own copy of the
	// icon; keep it in step so the next launch shows the new colour before the
	// shell even starts.
	bundleIcon := filepath.Join(projectBundleDir(assetsDir), "Contents", "Resources", brandIconFile)
	if _, err := os.Stat(filepath.Dir(bundleIcon)); err == nil {
		if err := writeIfChanged(bundleIcon, icns, 0o644); err != nil {
			return ProjectIdentity{}, err
		}
	}
	if err := writeFileAtomic(markerPath, []byte(marker), 0o644); err != nil {
		return ProjectIdentity{}, err
	}
	return identity, nil
}

// PrepareProject prepares everything a launch needs to show a project's own
// identity: the tinted icon set and, on macOS, a per-project app bundle so
// the OS shows "ogcode — <project>" as its own Dock tile / menu bar / Cmd-Tab
// entry. It returns nil when no project directory is known (the shared
// branded runtime and the default icons are used then).
func PrepareProject(projectDir, accent string) (*ProjectIdentity, error) {
	if ProjectID(projectDir) == "" {
		return nil, nil
	}
	identity, err := WriteProjectIcons(projectDir, accent)
	if err != nil {
		return nil, err
	}
	exe, err := ensureProjectBundle(identity)
	if err != nil {
		return nil, err
	}
	identity.Executable = exe
	return &identity, nil
}

func iconsPresent(id ProjectIdentity) bool {
	for _, p := range []string{id.IconPNG, id.IconICNS, id.IconICO} {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			return false
		}
	}
	return true
}

// identityMarker pins which colour and master icon a cached icon set was
// rendered from, so a colour change or an upgraded master re-renders it.
func identityMarker(colorHex string, baseIcon []byte) string {
	sum := sha256.Sum256(baseIcon)
	return colorHex + "\n" + hex.EncodeToString(sum[:8]) + "\n"
}

func writeIfChanged(path string, data []byte, mode os.FileMode) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, data, mode)
}

// renderTintedIcons decodes the embedded master icon, recolours its tile to
// colorHex and renders every size in iconSizes as PNG.
func renderTintedIcons(basePNG []byte, colorHex string) (map[int][]byte, error) {
	r, g, b, err := parseProjectHex(colorHex)
	if err != nil {
		return nil, err
	}
	src, err := png.Decode(bytes.NewReader(basePNG))
	if err != nil {
		return nil, fmt.Errorf("decode embedded icon: %w", err)
	}
	master := tintIcon(src, color.RGBA{R: r, G: g, B: b, A: 0xff})
	out := make(map[int][]byte, len(iconSizes))
	for _, size := range iconSizes {
		frame := master
		if size != master.Bounds().Dx() {
			frame = image.NewNRGBA(image.Rect(0, 0, size, size))
			draw.CatmullRom.Scale(frame, frame.Bounds(), master, master.Bounds(), draw.Src, nil)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, frame); err != nil {
			return nil, fmt.Errorf("encode %dpx icon: %w", size, err)
		}
		out[size] = buf.Bytes()
	}
	return out, nil
}

func parseProjectHex(s string) (uint8, uint8, uint8, error) {
	hexColor, ok := normalizeProjectHex(s)
	if !ok {
		return 0, 0, 0, fmt.Errorf("invalid project colour %q", s)
	}
	raw, _ := hex.DecodeString(hexColor[1:])
	return raw[0], raw[1], raw[2], nil
}

// tintIcon recolours the logo tile: the master's flat fill becomes target and
// the glyph on it stays light (or flips dark on a light target). The tile is
// a flat fill with a light glyph blended over it, so each pixel's distance
// from the fill towards white gives the glyph mix; alpha is untouched.
func tintIcon(src image.Image, target color.RGBA) *image.NRGBA {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	base := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(base, base.Bounds(), src, bounds.Min, draw.Src)

	// The fill is the most frequent opaque colour (the master is a flat tile);
	// the brand orange stands in if the master has no opaque pixels.
	seen := map[uint32]int{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := base.PixOffset(x, y)
			px := base.Pix[off : off+4]
			if px[3] < 0xff {
				continue
			}
			key := uint32(px[0])<<16 | uint32(px[1])<<8 | uint32(px[2])
			seen[key]++
		}
	}
	fill := [3]uint8{0xff, 0x5e, 0x1f}
	best := 0
	for key, n := range seen {
		if n > best {
			best = n
			fill = [3]uint8{uint8(key >> 16), uint8(key >> 8), uint8(key)}
		}
	}
	fillMin := minChannel(fill[0], fill[1], fill[2])

	glyph := glyphColor(target)
	denom := float64(255 - fillMin)
	out := image.NewNRGBA(base.Bounds())
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := base.PixOffset(x, y)
			px := base.Pix[off : off+4]
			if px[3] == 0 {
				continue
			}
			t := 0.0
			if denom > 0 {
				t = (float64(minChannel(px[0], px[1], px[2])) - float64(fillMin)) / denom
			}
			if t < 0 {
				t = 0
			}
			if t > 1 {
				t = 1
			}
			out.Pix[off+0] = uint8(float64(target.R)*(1-t) + float64(glyph[0])*t + 0.5)
			out.Pix[off+1] = uint8(float64(target.G)*(1-t) + float64(glyph[1])*t + 0.5)
			out.Pix[off+2] = uint8(float64(target.B)*(1-t) + float64(glyph[2])*t + 0.5)
			out.Pix[off+3] = px[3]
		}
	}
	return out
}

func minChannel(r, g, b uint8) int {
	m := int(r)
	if int(g) < m {
		m = int(g)
	}
	if int(b) < m {
		m = int(b)
	}
	return m
}

// glyphColor picks the mark colour: the logo's white mark on every dark or
// saturated colour, and near-black only on a light tile (above half relative
// luminance), where a white mark would disappear.
func glyphColor(target color.RGBA) [3]uint8 {
	if relativeLuminanceHex(target) > 0.5 {
		return [3]uint8{0x0a, 0x0a, 0x0b}
	}
	return [3]uint8{0xff, 0xff, 0xff}
}

func relativeLuminanceHex(c color.RGBA) float64 {
	lin := func(v uint8) float64 {
		f := float64(v) / 255.0
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// encodeICNS builds an Apple icon image (.icns) whose chunks are PNG frames:
// icp4 16px, icp5 32px, icp6 64px, ic07 128px, ic08 256px, ic09 512px and
// ic10 1024px — the same PNG-in-ICNS layout `iconutil` emits.
func encodeICNS(frames map[int][]byte) []byte {
	order := []struct {
		typ  string
		size int
	}{
		{"icp4", 16}, {"icp5", 32}, {"icp6", 64},
		{"ic07", 128}, {"ic08", 256}, {"ic09", 512}, {"ic10", 1024},
	}
	var body bytes.Buffer
	for _, c := range order {
		data, ok := frames[c.size]
		if !ok || len(data) == 0 {
			continue
		}
		body.WriteString(c.typ)
		_ = binary.Write(&body, binary.BigEndian, uint32(8+len(data)))
		body.Write(data)
	}
	var out bytes.Buffer
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, uint32(8+body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

// encodeICO builds a Windows icon (.ico) whose entries are PNG frames — the
// layout Vista and later read natively.
func encodeICO(frames map[int][]byte, sizes []int) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // type: icon
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(sizes)))
	offset := 6 + 16*len(sizes)
	for _, size := range sizes {
		data := frames[size]
		dim := uint8(size)
		if size >= 256 {
			dim = 0
		}
		out.WriteByte(dim)                                      // width
		out.WriteByte(dim)                                      // height
		out.WriteByte(0)                                        // palette
		out.WriteByte(0)                                        // reserved
		_ = binary.Write(&out, binary.LittleEndian, uint16(1))  // colour planes
		_ = binary.Write(&out, binary.LittleEndian, uint16(32)) // bits per pixel
		_ = binary.Write(&out, binary.LittleEndian, uint32(len(data)))
		_ = binary.Write(&out, binary.LittleEndian, uint32(offset))
		offset += len(data)
	}
	for _, size := range sizes {
		out.Write(frames[size])
	}
	return out.Bytes()
}
