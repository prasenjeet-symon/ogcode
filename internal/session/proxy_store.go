package session

import (
	"database/sql"
	"fmt"

	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/proxy"
)

// GetProxyConfig returns the stored machine-wide outbound proxy, or the
// empty Config when nothing is stored — the environment then decides
// alone, exactly as it did before proxy settings existed.
func GetProxyConfig(database *db.DB) (proxy.Config, error) {
	if database == nil {
		return proxy.Config{}, nil
	}
	var c proxy.Config
	err := database.QueryRow(
		`SELECT proxy_http, proxy_https, proxy_all, proxy_no_proxy, proxy_only_proxy FROM ui_prefs WHERE id = 1`,
	).Scan(&c.HTTP, &c.HTTPS, &c.All, &c.NoProxy, &c.OnlyProxy)
	if err == sql.ErrNoRows {
		return proxy.Config{}, nil
	}
	if err != nil {
		return proxy.Config{}, fmt.Errorf("get proxy config: %w", err)
	}
	return c, nil
}

// SetProxyConfig upserts the proxy on the singleton ui_prefs row. The
// caller normalizes first (proxy.Normalize); an all-empty Config stores
// empties, which is how the setting is cleared back to env-only.
func SetProxyConfig(database *db.DB, c proxy.Config) error {
	if database == nil {
		return nil
	}
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, proxy_http, proxy_https, proxy_all, proxy_no_proxy, proxy_only_proxy, time_updated)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			proxy_http        = excluded.proxy_http,
			proxy_https       = excluded.proxy_https,
			proxy_all         = excluded.proxy_all,
			proxy_no_proxy    = excluded.proxy_no_proxy,
			proxy_only_proxy  = excluded.proxy_only_proxy,
			time_updated      = excluded.time_updated
	`, c.HTTP, c.HTTPS, c.All, c.NoProxy, c.OnlyProxy, Now())
	if err != nil {
		return fmt.Errorf("set proxy config: %w", err)
	}
	return nil
}

// ApplyProxyConfig loads the stored proxy into the process-wide resolver
// (internal/proxy.Set) before any request is made, so both the server
// and a headless `ogcode run` route through it from the first call. The
// environment still wins per scheme inside the resolver.
func ApplyProxyConfig(database *db.DB) (proxy.Config, error) {
	stored, err := GetProxyConfig(database)
	if err != nil {
		return proxy.Config{}, err
	}
	proxy.Set(stored)
	return stored, nil
}
