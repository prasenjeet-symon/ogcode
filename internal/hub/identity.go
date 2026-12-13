package hub

import (
	"sort"
	"strings"
	"time"
)

// reconnectGrace is how long the hub keeps one browser's last per-project
// inventory after its socket drops. A Firefox MV3 background worker restarts
// every ~30s, and after such a restart the project must see the same tabs
// under the same hub-wide ids instead of an inventory that emptied and
// refilled. The sweep drops the inventory once the grace runs out. It is a
// package var so a test can shrink it.
var reconnectGrace = 2 * time.Minute

// browserIdentity derives one browser's kind and stable short id from its
// WebSocket Origin — never from extension-supplied JSON, which could claim to
// be anything. chrome-extension://<id> is "chrome" with the first 8 chars of
// the extension id, moz-extension://<uuid> is "firefox" with the first 8 chars
// of the profile UUID, and anything else is "browser" with the first 8 chars
// of the origin's host part (defensive only: the handshake allowlist admits
// nothing but the two extension schemes).
func browserIdentity(origin string) (kind, id string) {
	kind, rest := "browser", origin
	switch {
	case strings.HasPrefix(origin, "chrome-extension://"):
		kind = "chrome"
		rest = strings.TrimPrefix(origin, "chrome-extension://")
	case strings.HasPrefix(origin, "moz-extension://"):
		kind = "firefox"
		rest = strings.TrimPrefix(origin, "moz-extension://")
	default:
		if i := strings.Index(rest, "://"); i >= 0 {
			rest = rest[i+len("://"):]
		}
	}
	if len(rest) > 8 {
		rest = rest[:8]
	}
	return kind, rest
}

// browserLabel is the human label of one browser: "<kind>:<browserId>".
func browserLabel(origin string) string {
	kind, id := browserIdentity(origin)
	return kind + ":" + id
}

// goneOriginsLocked lists the browsers whose last inventory the hub is
// holding, in a stable order, so a merged hello's tabs and browsers arrays
// never depend on map iteration.
func (h *Hub) goneOriginsLocked() []string {
	origins := make([]string, 0, len(h.gone))
	for origin := range h.gone {
		origins = append(origins, origin)
	}
	sort.Strings(origins)
	return origins
}
