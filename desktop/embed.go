// Package desktop embeds the Electron shell application files (main process,
// preload script, manifest and app icon set) that internal/desktop writes into
// the universal ogcode home at ~/.ogcode/electron/<version>/app/ before
// launching Electron.
package desktop

import (
	"embed"
	"io/fs"
)

//go:embed main.js preload.js package.json assets
var appFS embed.FS

// embeddedNames lists the files every launch rewrites into the app directory.
// assets/ holds the app icon (icon.png, icon.icns, icon.ico) the shell window,
// the macOS bundle branding and the Windows/Linux icons read.
var embeddedNames = []string{
	"main.js",
	"preload.js",
	"package.json",
	"assets/icon.png",
	"assets/icon.icns",
	"assets/icon.ico",
}

// Files returns every embedded shell file keyed by name (main.js, preload.js,
// package.json and assets/icon.*). The returned map is a copy: callers may keep
// or mutate it freely.
func Files() map[string][]byte {
	out := make(map[string][]byte, len(embeddedNames))
	for _, name := range embeddedNames {
		data, err := appFS.ReadFile(name)
		if err != nil {
			panic("desktop: embedded shell file missing: " + name)
		}
		out[name] = data
	}
	return out
}

// FS returns the embedded shell application files as a read-only filesystem
// rooted at the app directory (main.js, preload.js, package.json, assets/).
func FS() fs.FS {
	return appFS
}
