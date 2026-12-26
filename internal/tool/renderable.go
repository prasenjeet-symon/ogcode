package tool

import "strings"

// RenderableExt reports whether a file extension names a type a browser tab
// can render in place — HTML, PDF, images, video, audio, SVG, text, JSON and
// friends — mirroring the Artifacts page's renderable rule
// (internal/server renderableContentType): the mime type itself, or any
// text/, image/, video/ or audio/ type. The ext carries its dot (".html");
// case is ignored. It is the loop's turn-end asset opener's filter
// (internal/agent asset_open.go) and must stay in step with the server's
// list: a type this calls renderable but /public cannot serve in place
// would open as a download in the pane instead of a view.
func RenderableExt(ext string) bool {
	ext = strings.ToLower(ext)
	switch ext {
	case ".html", ".htm", ".pdf", ".json", ".xml", ".txt", ".md", ".markdown",
		".css", ".js", ".mjs", ".svg", ".csv":
		return true
	}
	// Extensions whose text/ browser rendering differs only by the exact
	// text subtype — all render in a tab.
	switch ext {
	case ".log", ".ini", ".toml", ".yaml", ".yml":
		return true
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".ico",
		".mp4", ".webm", ".mov", ".ogg", ".mp3", ".wav", ".flac", ".m4a":
		return true
	}
	return false
}
