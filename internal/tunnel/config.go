package tunnel

import (
	"fmt"
	"sort"
	"strings"
)

// RenderConfig renders the cloudflared config for s and entries:
//
//	tunnel: <id>
//	credentials-file: <path>
//	ingress:
//	  - hostname: <host>
//	    service: http://localhost:<port>
//	  - service: http_status:404
//
// Rules are sorted by hostname and only entries with a recorded port
// (Port > 0) get one — a project with no recorded port has no local server
// for cloudflared to reach yet. The output is deterministic.
func RenderConfig(s Settings, entries []Entry) string {
	rules := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if e.Port > 0 && e.Hostname != "" {
			rules = append(rules, e)
		}
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Hostname != rules[j].Hostname {
			return rules[i].Hostname < rules[j].Hostname
		}
		return rules[i].Dir < rules[j].Dir
	})

	var b strings.Builder
	fmt.Fprintf(&b, "tunnel: %s\n", s.TunnelID)
	fmt.Fprintf(&b, "credentials-file: %s\n", s.CredentialsFile)
	b.WriteString("ingress:\n")
	for _, e := range rules {
		fmt.Fprintf(&b, "  - hostname: %s\n", e.Hostname)
		fmt.Fprintf(&b, "    service: http://localhost:%d\n", e.Port)
	}
	b.WriteString("  - service: http_status:404\n")
	return b.String()
}

// WriteConfig renders s+entries and writes it atomically to ConfigPath().
// Callers must WriteConfig before Start — Start hands ConfigPath() to
// cloudflared as-is and never renders it itself.
func WriteConfig(s Settings, entries []Entry) error {
	if tunnelDir() == "" {
		return fmt.Errorf("tunnel: cannot locate the tunnel directory (~/.ogcode/tunnel)")
	}
	cfg := RenderConfig(s, entries)
	return writeFileAtomic(tunnelDir(), configFile, []byte(cfg))
}
