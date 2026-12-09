// Package tunnel gives every local ogcode project one stable public URL —
// https://<slug>.<domain>/ — through a single named Cloudflare tunnel per
// machine/domain. It mirrors the hub daemon (internal/hub): machine-local
// state under ~/.ogcode/tunnel, a detached cloudflared in its own process
// group, its log at ~/.ogcode/logs/tunnel.log, and package-variable seams so
// tests never touch the real ~/.ogcode, a real cloudflared, or the network.
//
// State files (all inside tunnelDir):
//   - state.json        Settings, below (0644, atomic writes)
//   - hosts.json        canonical project dir -> full hostname allocations
//   - tunnel.state.json the running cloudflared's PID record (State)
//   - config.yml        the generated cloudflared config (WriteConfig)
package tunnel

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// MetricsAddr is cloudflared's default metrics address; its /ready endpoint
// is the health probe Running uses.
const MetricsAddr = "127.0.0.1:20241"

const (
	// domainEnv / tunnelIDEnv override the settings file. ogcode.json values
	// are exported into the same variables at startup (config.ApplyEnv), so
	// the shell and the file reach LoadSettings the same way.
	domainEnv   = "OGCODE_TUNNEL_DOMAIN"
	tunnelIDEnv = "OGCODE_TUNNEL_ID"
)

// Settings is the machine-local tunnel configuration in state.json: which
// domain project hosts hang off, and which named Cloudflare tunnel (and its
// credentials file) serves them. It is configuration, not a secret.
type Settings struct {
	Domain          string `json:"domain"`          // e.g. "ogcode.in"
	TunnelID        string `json:"tunnelId"`        // the named tunnel's UUID
	CredentialsFile string `json:"credentialsFile"` // ~/.cloudflared/<id>.json
	TunnelName      string `json:"tunnelName"`      // e.g. "ogcode"
}

// LoadSettings reads state.json and applies the OGCODE_TUNNEL_DOMAIN /
// OGCODE_TUNNEL_ID environment overrides on top (env wins). A missing state
// file is not an error — it yields zero Settings, so callers can distinguish
// "never initialized" from a read failure. Corrupt JSON is an error.
func LoadSettings() (Settings, error) {
	var s Settings
	path := settingsPath()
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Zero settings; env overrides below may still fill fields in.
	case err != nil:
		return Settings{}, fmt.Errorf("tunnel: read %s: %w", path, err)
	default:
		if err := json.Unmarshal(data, &s); err != nil {
			return Settings{}, fmt.Errorf("tunnel: parse %s: %w", path, err)
		}
	}
	if v := strings.TrimSpace(os.Getenv(domainEnv)); v != "" {
		s.Domain = v
	}
	if v := strings.TrimSpace(os.Getenv(tunnelIDEnv)); v != "" {
		s.TunnelID = v
	}
	return s, nil
}

// SaveSettings validates s, then writes it to state.json atomically.
func SaveSettings(s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if tunnelDir() == "" {
		return errors.New("tunnel: cannot locate the tunnel directory (~/.ogcode/tunnel)")
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("tunnel: encode settings: %w", err)
	}
	return writeFileAtomic(tunnelDir(), settingsFile, append(data, '\n'))
}

// Validate reports whether s can actually run a tunnel: Domain must be a
// bare DNS name (the same rules as agent.normalizePreviewDomain — no scheme,
// port, path or IP address) and TunnelID must be set.
func (s Settings) Validate() error {
	if _, ok := normalizeDomain(s.Domain); !ok {
		return fmt.Errorf("tunnel: invalid domain %q — must be a bare DNS name like ogcode.in", s.Domain)
	}
	if strings.TrimSpace(s.TunnelID) == "" {
		return errors.New("tunnel: no tunnel ID configured — run ogcode tunnel init")
	}
	return nil
}

// normalizeDomain folds a configured domain to its canonical form and
// reports whether it is a usable DNS name: dot-separated labels of letters,
// digits and inner hyphens, not ending in a numeric label (which would make
// it an IP address rather than a name a subdomain can hang off). Mirrors
// agent.normalizePreviewDomain exactly.
func normalizeDomain(raw string) (string, bool) {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimPrefix(d, "*.")
	d = strings.Trim(d, ".")
	if d == "" || len(d) > 253 {
		return "", false
	}
	labels := strings.Split(d, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", false
			}
		}
	}
	if _, err := strconv.Atoi(labels[len(labels)-1]); err == nil {
		return "", false
	}
	return d, true
}
