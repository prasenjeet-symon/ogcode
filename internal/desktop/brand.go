package desktop

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

const (
	// brandName is the application name the OS shows (Dock, application menu,
	// Cmd-Tab, taskbar) instead of Electron's.
	brandName = "ogcode"
	// brandBundleID is the macOS bundle identifier the branded runtime takes,
	// distinct from Electron's com.github.Electron.
	brandBundleID = "in.ogcode.desktop"
	// brandIconFile is the branded icon installed into the bundle's Resources.
	brandIconFile = "ogcode.icns"
	// embeddedBrandIcon is the embedded icon the macOS bundle patch installs.
	embeddedBrandIcon = "assets/icon.icns"
)

// brandRuntime brands the extracted Electron runtime so the OS shows ogcode's
// name and icon rather than Electron's. On macOS the Dock icon, Cmd-Tab name
// and application menu come from the app bundle's Info.plist and Resources
// icon (app.setName does not change them), so the bundle is patched here on
// every launch — idempotently, so an already-extracted unbranded runtime is
// fixed in place without re-downloading. Other platforms' runtimes have no
// bundle; their name and icon come from desktop/main.js.
func brandRuntime() error {
	dir, err := RuntimeDir()
	if err != nil {
		return err
	}
	bundle := filepath.Join(dir, "Electron.app")
	plistPath := filepath.Join(bundle, "Contents", "Info.plist")
	if _, err := os.Stat(plistPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("inspect desktop runtime bundle: %w", err)
	}
	icns, ok := embeddedFiles()[embeddedBrandIcon]
	if !ok || len(icns) == 0 {
		return fmt.Errorf("embedded desktop icon %s is missing", embeddedBrandIcon)
	}
	if err := patchDarwinBundle(bundle, icns); err != nil {
		return fmt.Errorf("brand desktop runtime %s: %w", bundle, err)
	}
	return nil
}

// patchDarwinBundle rewrites Electron.app's Info.plist identity keys and
// installs the branded icon in Contents/Resources. Files already carrying the
// branded content are left untouched.
func patchDarwinBundle(bundleDir string, icns []byte) error {
	return patchBundleIdentity(bundleDir, brandName, brandBundleID, brandIconFile, icns)
}

// patchBundleIdentity rewrites a macOS app bundle's Info.plist identity keys
// (bundle name/display name, bundle identifier, icon file) and installs the
// given icns in Contents/Resources under iconFile. The shared runtime gets
// ogcode's own identity; each project gets "ogcode — <project>", its own
// bundle identifier and its project-coloured icon.
func patchBundleIdentity(bundleDir, name, bundleID, iconFile string, icns []byte) error {
	contents := filepath.Join(bundleDir, "Contents")
	plistPath := filepath.Join(contents, "Info.plist")
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(plistPath)
	if err != nil {
		return err
	}
	patched := raw
	for _, kv := range [][2]string{
		{"CFBundleDisplayName", name},
		{"CFBundleName", name},
		{"CFBundleIdentifier", bundleID},
		{"CFBundleIconFile", iconFile},
	} {
		patched = setPlistString(patched, kv[0], kv[1])
	}
	if !bytes.Equal(patched, raw) {
		if err := writeFileAtomic(plistPath, patched, info.Mode().Perm()); err != nil {
			return err
		}
	}
	iconPath := filepath.Join(contents, "Resources", iconFile)
	if existing, err := os.ReadFile(iconPath); err != nil || !bytes.Equal(existing, icns) {
		if err := os.MkdirAll(filepath.Dir(iconPath), 0o755); err != nil {
			return err
		}
		if err := writeFileAtomic(iconPath, icns, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// setPlistString sets the <string> value that follows <key>key</key> in an XML
// plist document, appending the key before the closing </dict> when it is
// absent.
func setPlistString(doc []byte, key, value string) []byte {
	pattern := regexp.MustCompile(`(?s)<key>` + regexp.QuoteMeta(key) + `</key>\s*<string>[^<]*</string>`)
	entry := "<key>" + key + "</key>\n\t<string>" + xmlEscape(value) + "</string>"
	if loc := pattern.FindIndex(doc); loc != nil {
		out := make([]byte, 0, len(doc)-(loc[1]-loc[0])+len(entry))
		out = append(out, doc[:loc[0]]...)
		out = append(out, entry...)
		out = append(out, doc[loc[1]:]...)
		return out
	}
	end := bytes.LastIndex(doc, []byte("</dict>"))
	if end < 0 {
		return doc
	}
	out := make([]byte, 0, len(doc)+len(entry)+2)
	out = append(out, doc[:end]...)
	out = append(out, '\t')
	out = append(out, entry...)
	out = append(out, '\n')
	out = append(out, doc[end:]...)
	return out
}

func xmlEscape(value string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(value))
	return buf.String()
}

// writeFileAtomic writes data to a temporary sibling and renames it over path
// so a reader never sees a half-written plist or icon.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("install %s: %w", path, err)
	}
	return nil
}
