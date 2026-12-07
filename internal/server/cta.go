package server

import "github.com/prasenjeet-symon/ogcode/internal/tool"

// wireCTA registers the one CTA tool. cta_enumerate reads the LIVE Chrome tab
// the companion extension is paired to — no source path, no fixture, no
// standalone boot: the call is one measure-only snapshot over the browser
// bridge, and the refs it returns are what browser_click/browser_type act on.
// The bridge is always built before this runs, so the tool answers with the
// pairing refusal until an extension connects.
func wireCTA(reg *tool.Registry, srv *Server) {
	reg.Register(tool.CTAEnumerateTool{Disp: srv.browserBridge})
}
