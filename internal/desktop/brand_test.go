package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// electronInfoPlist is the shape of the pinned Electron 45.8.2 bundle plist
// (the identity keys the brander rewrites).
const electronInfoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDisplayName</key>
	<string>Electron</string>
	<key>CFBundleExecutable</key>
	<string>Electron</string>
	<key>CFBundleIconFile</key>
	<string>electron.icns</string>
	<key>CFBundleIdentifier</key>
	<string>com.github.Electron</string>
	<key>CFBundleName</key>
	<string>Electron</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
</dict>
</plist>
`

func writeFakeBundle(t *testing.T, plist string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OGCODE_HOME", home)
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	dir, err := RuntimeDir()
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "Electron.app")
	contents := filepath.Join(bundle, "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Resources", "electron.icns"), []byte("electron"), 0o644); err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestPatchDarwinBundleBrandsPlistAndIcon(t *testing.T) {
	bundle := writeFakeBundle(t, electronInfoPlist)
	icns := []byte("OGCODE-ICNS-BYTES")

	if err := patchDarwinBundle(bundle, icns); err != nil {
		t.Fatalf("patchDarwinBundle: %v", err)
	}
	plistPath := filepath.Join(bundle, "Contents", "Info.plist")
	data, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	plist := string(data)
	for _, want := range []string{
		"<key>CFBundleDisplayName</key>\n\t<string>ogcode</string>",
		"<key>CFBundleName</key>\n\t<string>ogcode</string>",
		"<key>CFBundleIdentifier</key>\n\t<string>in.ogcode.desktop</string>",
		"<key>CFBundleIconFile</key>\n\t<string>ogcode.icns</string>",
		// untouched keys stay as Electron wrote them
		"<key>CFBundleExecutable</key>\n\t<string>Electron</string>",
		"<key>CFBundlePackageType</key>\n\t<string>APPL</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("Info.plist missing %q\n%s", want, plist)
		}
	}
	if strings.Contains(plist, "com.github.Electron") {
		t.Errorf("Info.plist still carries Electron's bundle id\n%s", plist)
	}
	iconPath := filepath.Join(bundle, "Contents", "Resources", "ogcode.icns")
	if got, err := os.ReadFile(iconPath); err != nil || string(got) != string(icns) {
		t.Errorf("ogcode.icns = %q, %v; want installed icon bytes", got, err)
	}
	// The original electron.icns is left alone (running shells may hold it).
	if got, err := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", "electron.icns")); err != nil || string(got) != "electron" {
		t.Errorf("electron.icns = %q, %v; want untouched", got, err)
	}
	// No temp siblings left behind.
	entries, err := os.ReadDir(filepath.Join(bundle, "Contents"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("leftover temp file %s", e.Name())
		}
	}
}

func TestPatchDarwinBundleIsIdempotentAndAddsMissingKeys(t *testing.T) {
	// A plist without CFBundleIconFile and with a different identifier gets
	// the key appended before the closing </dict>.
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.example.shell</string>
</dict>
</plist>
`
	bundle := writeFakeBundle(t, plist)
	icns := []byte("ICON")
	if err := patchDarwinBundle(bundle, icns); err != nil {
		t.Fatalf("first patch: %v", err)
	}
	plistPath := filepath.Join(bundle, "Contents", "Info.plist")
	first, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), "<key>CFBundleIconFile</key>\n\t<string>ogcode.icns</string>\n</dict>") {
		t.Errorf("missing icon key not appended before </dict>\n%s", first)
	}
	if !strings.Contains(string(first), "<key>CFBundleName</key>\n\t<string>ogcode</string>") {
		t.Errorf("missing name key not appended\n%s", first)
	}
	if err := patchDarwinBundle(bundle, icns); err != nil {
		t.Fatalf("second patch: %v", err)
	}
	second, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Errorf("second patch changed the plist\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

func TestBrandRuntimeSkipsWithoutBundle(t *testing.T) {
	t.Setenv("OGCODE_HOME", t.TempDir())
	t.Setenv("OGCODE_ELECTRON_DIR", "")
	pinEmbeddedFiles(t, map[string][]byte{"main.js": []byte("main")})
	if err := brandRuntime(); err != nil {
		t.Fatalf("brandRuntime without a bundle = %v, want nil", err)
	}
}

func TestBrandRuntimeBrandsBundle(t *testing.T) {
	bundle := writeFakeBundle(t, electronInfoPlist)
	pinEmbeddedFiles(t, map[string][]byte{
		"main.js":         []byte("main"),
		embeddedBrandIcon: []byte("ICON-BYTES"),
	})
	if err := brandRuntime(); err != nil {
		t.Fatalf("brandRuntime: %v", err)
	}
	plist, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plist), "<string>in.ogcode.desktop</string>") {
		t.Errorf("runtime plist not branded\n%s", plist)
	}
	if got, err := os.ReadFile(filepath.Join(bundle, "Contents", "Resources", brandIconFile)); err != nil || string(got) != "ICON-BYTES" {
		t.Errorf("installed icon = %q, %v", got, err)
	}
}

func TestBrandRuntimeRequiresEmbeddedIcon(t *testing.T) {
	writeFakeBundle(t, electronInfoPlist)
	pinEmbeddedFiles(t, map[string][]byte{"main.js": []byte("main")})
	err := brandRuntime()
	if err == nil || !strings.Contains(err.Error(), embeddedBrandIcon) {
		t.Fatalf("brandRuntime without embedded icon = %v, want error naming %s", err, embeddedBrandIcon)
	}
}
