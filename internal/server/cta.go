package server

import "github.com/prasenjeet-symon/ogcode/internal/tool"

// wireCTA registers the one CTA tool. cta_enumerate reads the LIVE tab the
// browser tools drive — the paired extension tab when one is granted, else
// this session's pane/desktop tab (the merged OR dispatcher, same surface
// selection as browser_*) — no source path, no fixture, no standalone boot:
// the call is one measure-only snapshot, and the refs it returns are what
// browser_click/browser_type act on. The dispatcher is always built before
// this runs, so the tool answers with the usual no-browser refusal until a
// surface is available.
func wireCTA(reg *tool.Registry, srv *Server) {
	reg.Register(tool.CTAEnumerateTool{Disp: srv.browserOR})
}
