package search

import (
	"os"
	"strings"
)

// BuildBackend assembles the search backend chain a deep-research run uses.
// provider is matched against ProviderTavily and ProviderYoucom; anything
// else — the empty string included — selects the native chain. It is matched
// here rather than against the session package's copy of the id so this stays
// a leaf package any entry point can build a backend from.
//
// The native chain is the owned default and always the last link, so an
// answerable query is never lost to a third-party outage: a bad key, an
// exhausted quota or a network error falls through to it rather than failing
// the call. browser picks which native engine leads — "native" for the HTTP
// path alone, "safari" or "chrome" to drive a real browser first (Safari on
// macOS, Chrome or Edge on Windows) — and the empty string (or any unknown
// value) puts the HTTP path in front with the browser behind it.
// OGCODE_SEARCH_BROWSER overrides browser when set.
//
// tavilyAPIKey is the stored key; TAVILY_API_KEY overrides it, mirroring the
// provider-key env overlay so scripted and CI runs can supply one without
// touching stored config. An empty key means no Tavily link at all — the
// provider selection alone is not enough to build one.
//
// The You.com provider takes its key from the environment alone (YDC_API_KEY)
// — the settings UI stores no credential for it — so selecting provider
// "youcom" without that variable set resolves to the native chain, the same
// way an unkeyed Tavily selection does.
//
// It takes plain strings rather than a config struct because both the server
// and the headless CLI build a backend from their own config sources, and the
// prompt they hand the agent names deep_search either way: whichever entry
// point cannot build a backend is the one whose agent is told about a tool it
// will never be offered.
func BuildBackend(provider, tavilyAPIKey, browser string) Backend {
	native := NewNativeBackend()

	// The environment wins over the stored choice, so a deployment can pin the
	// engine without touching config.
	if env := strings.TrimSpace(os.Getenv("OGCODE_SEARCH_BROWSER")); env != "" {
		browser = env
	}

	var nativeChain Backend
	switch strings.ToLower(strings.TrimSpace(browser)) {
	case "native":
		nativeChain = native
	case "safari", "chrome":
		// Both name the same slot — "safari" is the macOS spelling, "chrome" the
		// Windows one — and NewBrowserBackend resolves the slot for the platform.
		nativeChain = NewFallbackBackend(NewBrowserBackend(), native)
	default:
		nativeChain = NewFallbackBackend(native, NewBrowserBackend())
	}

	trimmed := strings.ToLower(strings.TrimSpace(provider))
	if trimmed == ProviderTavily {
		if key := resolveTavilyKey(tavilyAPIKey); key != "" {
			return NewFallbackBackend(NewTavilyBackend(key), nativeChain)
		}
	}
	if trimmed == ProviderYoucom {
		if key := resolveYoucomKey(); key != "" {
			return NewFallbackBackend(NewYoucomBackend(key), nativeChain)
		}
	}
	return nativeChain
}

// ResolveTavilyKey returns the Tavily key in effect for stored: a non-empty
// TAVILY_API_KEY in the environment always wins over the stored value, so
// callers outside this package (e.g. the server's key-validation route) apply
// exactly the same precedence BuildBackend builds with.
func ResolveTavilyKey(stored string) string {
	return resolveTavilyKey(stored)
}

// resolveTavilyKey returns the Tavily key in effect: the environment overrides
// the stored value.
func resolveTavilyKey(stored string) string {
	if env := strings.TrimSpace(os.Getenv("TAVILY_API_KEY")); env != "" {
		return env
	}
	return strings.TrimSpace(stored)
}

// resolveYoucomKey returns the You.com key in effect. It comes from the
// environment alone — the settings UI stores no credential for the You.com
// provider — so the key travels with the deployment, not the database.
func resolveYoucomKey() string {
	return strings.TrimSpace(os.Getenv("YDC_API_KEY"))
}
