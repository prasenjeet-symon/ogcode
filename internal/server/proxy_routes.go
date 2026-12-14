package server

import (
	"encoding/json"
	"net/http"

	"github.com/prasenjeet-symon/ogcode/internal/proxy"
	"github.com/prasenjeet-symon/ogcode/internal/session"
)

// proxyPayload is the wire shape for the machine-wide outbound proxy.
// HTTP/HTTPS/All/NoProxy/OnlyProxy are the stored setting (normalized);
// OnlyProxy narrows the stored proxy to the hosts it names (empty =
// every host), the include-list counterpart of NoProxy. EnvSet and
// EnvNoProxySet report that the environment names a proxy (per scheme),
// in which case it wins over the stored value and the settings screen
// shows the field it cannot override read-only — the same contract as
// the concurrency ceiling.
type proxyPayload struct {
	HTTP          string `json:"http"`
	HTTPS         string `json:"https"`
	All           string `json:"all"`
	NoProxy       string `json:"noProxy"`
	OnlyProxy     string `json:"onlyProxy"`
	EnvSet        bool   `json:"envSet"`
	EnvNoProxySet bool   `json:"envNoProxySet"`
}

// proxyState reports the stored setting plus which parts of it the
// environment currently overrides.
func (s *Server) proxyState() proxyPayload {
	stored, err := session.GetProxyConfig(s.globalDB)
	if err != nil {
		stored = proxy.Current()
	}
	return proxyPayload{
		HTTP:          stored.HTTP,
		HTTPS:         stored.HTTPS,
		All:           stored.All,
		NoProxy:       stored.NoProxy,
		OnlyProxy:     stored.OnlyProxy,
		EnvSet:        proxy.EnvSet(),
		EnvNoProxySet: proxy.EnvNoProxySet(),
	}
}

// handleGetProxyConfig reports the stored outbound proxy.
func (s *Server) handleGetProxyConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.proxyState())
}

// handleSetProxyConfig stores a proxy and applies it to the running
// process: every transport resolves through internal/proxy on each
// request, so pooled connections re-dial via the new route with no
// restart. An invalid URL is refused (400) rather than persisted. While
// the environment names a proxy the value is still stored — it takes
// effect the moment the variable is unset — and the response says the
// environment is in force, mirroring the concurrency route's contract.
func (s *Server) handleSetProxyConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HTTP      string `json:"http"`
		HTTPS     string `json:"https"`
		All       string `json:"all"`
		NoProxy   string `json:"noProxy"`
		OnlyProxy string `json:"onlyProxy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	cfg, err := proxy.Normalize(proxy.Config{
		HTTP: req.HTTP, HTTPS: req.HTTPS, All: req.All, NoProxy: req.NoProxy, OnlyProxy: req.OnlyProxy,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := session.SetProxyConfig(s.globalDB, cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save proxy settings"})
		return
	}
	proxy.Set(cfg)
	writeJSON(w, http.StatusOK, s.proxyState())
}
