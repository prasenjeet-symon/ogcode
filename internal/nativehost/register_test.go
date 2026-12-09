package nativehost

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// setManifestDirs redirects the Chromium install targets into test trees for
// the duration of the test, leaving the real Mozilla folders untouched.
func setManifestDirs(t *testing.T, dirs ...string) {
	t.Helper()
	setManifestTargets(t, dirs, nil)
}

// setManifestTargets redirects every install target into test trees: chromeDirs
// stand in for the Chromium browsers, firefoxDirs for Firefox.
func setManifestTargets(t *testing.T, chromeDirs, firefoxDirs []string) {
	t.Helper()
	original := manifestDirsFor
	targets := make([]manifestDir, 0, len(chromeDirs)+len(firefoxDirs))
	for _, dir := range chromeDirs {
		targets = append(targets, manifestDir{dir: dir})
	}
	for _, dir := range firefoxDirs {
		targets = append(targets, manifestDir{dir: dir, firefox: true})
	}
	manifestDirsFor = func() []manifestDir { return targets }
	t.Cleanup(func() { manifestDirsFor = original })
}

// browserTree returns the profile root of a browser whose folders exist and
// of one that has never been used, both under one temp tree.
func browserTree(t *testing.T) (existingRoot, missingRoot string) {
	t.Helper()
	base := t.TempDir()
	existingRoot = filepath.Join(base, "Chrome")
	if err := os.MkdirAll(existingRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	return existingRoot, filepath.Join(base, "Brave")
}

func TestRegisterWritesTheManifestIntoExistingBrowsersOnly(t *testing.T) {
	root, missing := browserTree(t)
	setManifestDirs(t,
		filepath.Join(root, nativeHostDirName),
		filepath.Join(missing, nativeHostDirName),
	)

	if err := Register("/bin/ogcode", []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(root, nativeHostDirName, manifestName))
	if err != nil {
		t.Fatalf("reading the manifest: %v", err)
	}
	var m nativeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	if m.Name != NativeHostName {
		t.Errorf("name = %q, want %q", m.Name, NativeHostName)
	}
	if m.Path != "/bin/ogcode" {
		t.Errorf("path = %q, want the executable path", m.Path)
	}
	if m.Type != "stdio" {
		t.Errorf("type = %q, want stdio", m.Type)
	}
	if !strings.Contains(m.Description, "ogcode") {
		t.Errorf("description = %q, want it to name ogcode", m.Description)
	}
	if want := []string{"chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"}; !reflect.DeepEqual(m.AllowedOrigins, want) {
		t.Errorf("allowed_origins = %v, want %v (trailing slash)", m.AllowedOrigins, want)
	}

	// The browser that was never run got nothing — and its manifest folder
	// must not have been created behind the parent-exists heuristic.
	if _, err := os.Stat(filepath.Join(missing, nativeHostDirName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("absent browser's NativeMessagingHosts stat err = %v, want not-exist (nothing written)", err)
	}
}

func TestRegisterRewritesTheSameBytesIdempotently(t *testing.T) {
	root, _ := browserTree(t)
	setManifestDirs(t, filepath.Join(root, nativeHostDirName))

	if err := Register("/bin/ogcode", []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}); err != nil {
		t.Fatalf("first Register: %v", err)
	}
	first, err := os.ReadFile(filepath.Join(root, nativeHostDirName, manifestName))
	if err != nil {
		t.Fatal(err)
	}
	if err := Register("/bin/ogcode", []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}); err != nil {
		t.Fatalf("second Register: %v", err)
	}
	second, err := os.ReadFile(filepath.Join(root, nativeHostDirName, manifestName))
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("the second install rewrote different bytes:\n%s\nvs\n%s", first, second)
	}
}

func TestRegisterRefusesZeroIDs(t *testing.T) {
	for _, ids := range [][]string{nil, {}, {"", ""}} {
		if err := Register("/bin/ogcode", ids); err == nil {
			t.Errorf("Register(%v) succeeded, want a refusal without ids", ids)
		}
	}
}

func TestUninstallRemovesOnlyTheManifestAndIsIdempotent(t *testing.T) {
	root, _ := browserTree(t)
	dir := filepath.Join(root, nativeHostDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	setManifestDirs(t, dir, filepath.Join(t.TempDir(), "Ghost", nativeHostDirName))
	manifestPath := filepath.Join(dir, manifestName)
	if err := os.WriteFile(manifestPath, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	neighbor := filepath.Join(dir, "other-host.json")
	if err := os.WriteFile(neighbor, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Uninstall(); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if _, err := os.Stat(manifestPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("manifest still present after Uninstall (err %v)", err)
	}
	if _, err := os.Stat(neighbor); err != nil {
		t.Fatalf("Uninstall removed a manifest that is not its own: %v", err)
	}
	if err := Uninstall(); err != nil {
		t.Fatalf("second Uninstall: %v, want idempotent success", err)
	}
}

func TestEnsureRegisteredWritesTheStoreIDForABareProject(t *testing.T) {
	root, _ := browserTree(t)
	setManifestDirs(t, filepath.Join(root, nativeHostDirName))
	t.Setenv(ExtensionIDsEnv, "")
	// A project without browser-extension/ and without env ids still entitles
	// the published store copy: every end-user install must allowlist it.
	if WebStoreExtensionID == "" {
		t.Fatal("WebStoreExtensionID is empty; the store copy no longer ships unpacked")
	}

	if err := EnsureRegistered(t.TempDir()); err != nil {
		t.Fatalf("EnsureRegistered: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, nativeHostDirName, manifestName))
	if err != nil {
		t.Fatalf("reading the manifest: %v", err)
	}
	var m nativeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	want := []string{"chrome-extension://" + WebStoreExtensionID + "/"}
	if !reflect.DeepEqual(m.AllowedOrigins, want) {
		t.Fatalf("allowed_origins = %v, want %v", m.AllowedOrigins, want)
	}
}

func TestEnsureRegisteredWritesTheUnpackedProjectsID(t *testing.T) {
	root, _ := browserTree(t)
	setManifestDirs(t, filepath.Join(root, nativeHostDirName))
	t.Setenv(ExtensionIDsEnv, "")

	project := t.TempDir()
	unpacked := filepath.Join(project, UnpackedExtensionDir)
	if err := os.MkdirAll(unpacked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpacked, "manifest.json"), []byte(`{"name":"ogweb"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	id, ok := UnpackedIDFor(project)
	if !ok {
		t.Fatal("the shipped companion was not discovered")
	}
	if want := ExtensionIDForPath(unpacked); id != want {
		t.Fatalf("UnpackedIDFor = %q, want %q", id, want)
	}

	if err := EnsureRegistered(project); err != nil {
		t.Fatalf("EnsureRegistered: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, nativeHostDirName, manifestName))
	if err != nil {
		t.Fatalf("reading the manifest: %v", err)
	}
	var m nativeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"chrome-extension://" + id + "/",
		"chrome-extension://" + WebStoreExtensionID + "/",
	}
	if !reflect.DeepEqual(m.AllowedOrigins, want) {
		t.Fatalf("allowed_origins = %v, want %v", m.AllowedOrigins, want)
	}
	if m.Path == "" || !filepath.IsAbs(m.Path) {
		t.Fatalf("path = %q, want the absolute executable the server runs", m.Path)
	}
}

func TestEnsureRegisteredPicksUpEnvIDs(t *testing.T) {
	root, _ := browserTree(t)
	setManifestDirs(t, filepath.Join(root, nativeHostDirName))
	t.Setenv(ExtensionIDsEnv, " , first_extension_id,second_extension_id,first_extension_id,")
	// No unpacked companion: the env list is the only source.

	if err := EnsureRegistered(t.TempDir()); err != nil {
		t.Fatalf("EnsureRegistered: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, nativeHostDirName, manifestName))
	if err != nil {
		t.Fatal(err)
	}
	var m nativeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	// Deduplicated in order, surrounding whitespace and empties dropped; the
	// published store copy rides every manifest behind the env ids.
	want := []string{
		"chrome-extension://first_extension_id/",
		"chrome-extension://second_extension_id/",
		"chrome-extension://" + WebStoreExtensionID + "/",
	}
	if !reflect.DeepEqual(m.AllowedOrigins, want) {
		t.Fatalf("allowed_origins = %v, want %v", m.AllowedOrigins, want)
	}
}

func TestKillSwitchDisablesEnsureRegisteredButNotRegister(t *testing.T) {
	root, _ := browserTree(t)
	setManifestDirs(t, filepath.Join(root, nativeHostDirName))
	t.Setenv(installEnv, "off")

	project := t.TempDir()
	unpacked := filepath.Join(project, UnpackedExtensionDir)
	if err := os.MkdirAll(unpacked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpacked, "manifest.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := EnsureRegistered(project); err != nil {
		t.Fatalf("EnsureRegistered: %v, want a silent skip", err)
	}
	if _, err := os.Stat(filepath.Join(root, nativeHostDirName, manifestName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the kill switch did not stop the manifest write (err %v)", err)
	}

	// The CLI's explicit install is unaffected by the switch, which belongs to
	// the server's boot path only.
	if err := Register("/bin/ogcode", []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}); err != nil {
		t.Fatalf("Register under the switch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, nativeHostDirName, manifestName)); err != nil {
		t.Fatalf("Register must still write under the switch: %v", err)
	}
}

func TestDisabledByEnv(t *testing.T) {
	for _, truthy := range []string{"", "1", "true", "YES", "on"} {
		t.Setenv(installEnv, truthy)
		if DisabledByEnv() {
			t.Errorf("OGCODE_NATIVE_HOST_INSTALL=%q read as disabled", truthy)
		}
	}
	for _, off := range []string{"0", "false", "no", "off", " OFF ", "FALSE"} {
		t.Setenv(installEnv, off)
		if !DisabledByEnv() {
			t.Errorf("OGCODE_NATIVE_HOST_INSTALL=%q read as enabled", off)
		}
	}
}

func TestManifestPathsSkipsAbsentBrowsers(t *testing.T) {
	root, missing := browserTree(t)
	setManifestDirs(t, filepath.Join(root, nativeHostDirName), filepath.Join(missing, nativeHostDirName))

	paths := ManifestPaths()
	want := filepath.Join(root, nativeHostDirName, manifestName)
	if len(paths) != 1 || paths[0] != want {
		t.Fatalf("ManifestPaths = %v, want just %q", paths, want)
	}
}

// A bare project's boot-time install must reach both families: the store id in
// the Chrome manifests, the AMO gecko id in the Firefox one.
func TestEnsureRegisteredWritesTheFirefoxManifest(t *testing.T) {
	root, _ := browserTree(t)
	chromeDir := filepath.Join(root, nativeHostDirName)
	firefoxRoot := filepath.Join(t.TempDir(), "Mozilla")
	if err := os.MkdirAll(firefoxRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	firefoxDir := filepath.Join(firefoxRoot, nativeHostDirName)
	setManifestTargets(t, []string{chromeDir}, []string{firefoxDir})
	t.Setenv(ExtensionIDsEnv, "")

	if err := EnsureRegistered(t.TempDir()); err != nil {
		t.Fatalf("EnsureRegistered: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(firefoxDir, manifestName))
	if err != nil {
		t.Fatalf("reading the Firefox manifest: %v", err)
	}
	var m firefoxManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if want := []string{FirefoxExtensionID}; !reflect.DeepEqual(m.AllowedExtensions, want) {
		t.Fatalf("allowed_extensions = %v, want %v", m.AllowedExtensions, want)
	}
}

// One machine, both browsers: the Chrome manifest keeps its origins and gains
// no Firefox key, while the Firefox manifest carries the gecko id and no
// origin at all.
func TestRegisterWritesBothManifestFamilies(t *testing.T) {
	root, _ := browserTree(t)
	chromeDir := filepath.Join(root, nativeHostDirName)
	firefoxRoot := filepath.Join(t.TempDir(), "Mozilla")
	if err := os.MkdirAll(firefoxRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	firefoxDir := filepath.Join(firefoxRoot, nativeHostDirName)
	setManifestTargets(t, []string{chromeDir}, []string{firefoxDir})

	const chromeID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := Register("/bin/ogcode", []string{chromeID, FirefoxExtensionID}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	chromeData, err := os.ReadFile(filepath.Join(chromeDir, manifestName))
	if err != nil {
		t.Fatalf("reading the Chrome manifest: %v", err)
	}
	var chrome nativeManifest
	if err := json.Unmarshal(chromeData, &chrome); err != nil {
		t.Fatalf("Chrome manifest is not JSON: %v", err)
	}
	if want := []string{"chrome-extension://" + chromeID + "/"}; !reflect.DeepEqual(chrome.AllowedOrigins, want) {
		t.Errorf("Chrome allowed_origins = %v, want %v", chrome.AllowedOrigins, want)
	}
	if strings.Contains(string(chromeData), "allowed_extensions") {
		t.Errorf("the Chrome manifest carries a Firefox key:\n%s", chromeData)
	}

	firefoxData, err := os.ReadFile(filepath.Join(firefoxDir, manifestName))
	if err != nil {
		t.Fatalf("reading the Firefox manifest: %v", err)
	}
	if strings.Contains(string(firefoxData), "allowed_origins") {
		t.Errorf("the Firefox manifest carries a Chrome key:\n%s", firefoxData)
	}
	var firefox firefoxManifest
	if err := json.Unmarshal(firefoxData, &firefox); err != nil {
		t.Fatalf("Firefox manifest is not JSON: %v", err)
	}
	if firefox.Name != NativeHostName {
		t.Errorf("Firefox name = %q, want %q", firefox.Name, NativeHostName)
	}
	if firefox.Path != "/bin/ogcode" {
		t.Errorf("Firefox path = %q, want the executable path", firefox.Path)
	}
	if firefox.Type != "stdio" {
		t.Errorf("Firefox type = %q, want stdio", firefox.Type)
	}
	if want := []string{FirefoxExtensionID}; !reflect.DeepEqual(firefox.AllowedExtensions, want) {
		t.Errorf("Firefox allowed_extensions = %v, want %v", firefox.AllowedExtensions, want)
	}
}

// A gecko id is not a Chrome origin, so registering with only that id leaves
// the Chromium manifests alone (and never writes an empty allowed_origins).
func TestRegisterWithOnlyAGeckoIDWritesNoChromeManifest(t *testing.T) {
	root, _ := browserTree(t)
	chromeDir := filepath.Join(root, nativeHostDirName)
	firefoxRoot := filepath.Join(t.TempDir(), "Mozilla")
	if err := os.MkdirAll(firefoxRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	firefoxDir := filepath.Join(firefoxRoot, nativeHostDirName)
	setManifestTargets(t, []string{chromeDir}, []string{firefoxDir})

	if err := Register("/bin/ogcode", []string{FirefoxExtensionID}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, err := os.Stat(filepath.Join(chromeDir, manifestName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Chrome manifest stat err = %v, want not-exist", err)
	}
	if _, err := os.Stat(filepath.Join(firefoxDir, manifestName)); err != nil {
		t.Fatalf("the Firefox manifest was not written: %v", err)
	}
}

// Firefox creates ~/Library/Application Support/Mozilla only once it has run;
// a machine without it must get no manifest and no leftover directory.
func TestRegisterSkipsAFirefoxDirWhoseParentIsAbsent(t *testing.T) {
	base := t.TempDir()
	firefoxDir := filepath.Join(base, "Mozilla", nativeHostDirName)
	setManifestTargets(t, nil, []string{firefoxDir})

	if err := Register("/bin/ogcode", []string{FirefoxExtensionID}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(firefoxDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("absent Mozilla root stat err = %v, want not-exist (nothing written)", err)
	}
}

// The Firefox folder is a full install target: ManifestPaths reports it when
// it exists, and Uninstall removes the manifest there like the Chrome ones.
func TestManifestPathsAndUninstallCoverTheFirefoxDir(t *testing.T) {
	base := t.TempDir()
	chromeDir := filepath.Join(base, "Chrome", nativeHostDirName)
	firefoxDir := filepath.Join(base, "Mozilla", nativeHostDirName)
	for _, dir := range []string{filepath.Dir(chromeDir), filepath.Dir(firefoxDir)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	setManifestTargets(t, []string{chromeDir}, []string{firefoxDir, filepath.Join(base, "absent", nativeHostDirName)})

	if err := Register("/bin/ogcode", []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", FirefoxExtensionID}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	want := []string{
		filepath.Join(chromeDir, manifestName),
		filepath.Join(firefoxDir, manifestName),
	}
	if paths := ManifestPaths(); !reflect.DeepEqual(paths, want) {
		t.Fatalf("ManifestPaths = %v, want %v", paths, want)
	}

	if err := Uninstall(); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	for _, path := range want {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s still present after Uninstall (err %v)", path, err)
		}
	}
}
