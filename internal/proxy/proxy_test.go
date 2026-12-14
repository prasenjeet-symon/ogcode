package proxy

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// clearEnvProxy blanks every proxy variable the resolver reads, so a
// test's outcome cannot depend on the developer's shell.
func clearEnvProxy(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy",
		"REQUEST_METHOD",
	} {
		t.Setenv(name, "")
	}
}

func mustReq(t *testing.T, raw string) *http.Request {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return &http.Request{URL: u}
}

func proxyFor(t *testing.T, raw string) string {
	t.Helper()
	u, err := ProxyFuncFor(mustReq(t, raw))
	if err != nil {
		t.Fatalf("ProxyFuncFor(%s): %v", raw, err)
	}
	if u == nil {
		return ""
	}
	return u.String()
}

// TestNoProxySettingMeansDirect pins the pre-feature behaviour: with
// nothing stored and no environment, every request is direct.
func TestNoProxySettingMeansDirect(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})
	Set(Config{})

	if got := proxyFor(t, "https://opencode.ai/inference/go/openai/v1/chat/completions"); got != "" {
		t.Fatalf("proxy = %q, want direct", got)
	}
}

// TestStoredSocks5RoutesEverything pins the reported fix: a stored
// socks5://127.0.0.1:1089 (ssh -D) reaches an https provider request
// with no environment at all — the launch-script workaround, now a
// setting.
func TestStoredSocks5RoutesEverything(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})

	cfg, err := Normalize(Config{All: "socks5://127.0.0.1:1089"})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	Set(cfg)

	if got := proxyFor(t, "https://opencode.ai/inference/go/openai/v1/chat/completions"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("https proxy = %q, want socks5://127.0.0.1:1089", got)
	}
	if got := proxyFor(t, "http://example.com/page"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("http proxy = %q, want socks5://127.0.0.1:1089 (All covers both schemes)", got)
	}
}

// TestStoredHTTPProxyIsPrivoxy pins the other half of the reported
// route: privoxy's http://127.0.0.1:8118 in front of a SOCKS upstream.
func TestStoredHTTPProxyIsPrivoxy(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})

	cfg, err := Normalize(Config{All: "http://127.0.0.1:8118"})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	Set(cfg)

	if got := proxyFor(t, "https://opencode.ai/inference/go/openai/v1/chat/completions"); got != "http://127.0.0.1:8118" {
		t.Fatalf("https proxy = %q, want http://127.0.0.1:8118", got)
	}
	if got := proxyFor(t, "https://api.deepseek.com/v1/chat/completions"); got != "http://127.0.0.1:8118" {
		t.Fatalf("deepseek proxy = %q, want http://127.0.0.1:8118 (the setting is machine-wide, not per-provider)", got)
	}
}

// TestOnlyProxyScopesStoredProxy pins the include-list: with onlyProxy
// set, the stored proxy reaches ONLY the named host — one region-blocked
// provider (opencode-go) is tunnelled while every other lane dials
// direct, instead of the whole process changing route.
func TestOnlyProxyScopesStoredProxy(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})

	Set(Config{All: "socks5://127.0.0.1:1089", OnlyProxy: "opencode.ai"})

	if got := proxyFor(t, "https://opencode.ai/inference/go/openai/v1/chat/completions"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("opencode.ai proxy = %q, want socks5://127.0.0.1:1089 (the named host)", got)
	}
	if got := proxyFor(t, "https://api.deepseek.com/v1/chat/completions"); got != "" {
		t.Fatalf("deepseek proxy = %q, want direct (not in onlyProxy)", got)
	}
	if got := proxyFor(t, "https://api.anthropic.com/v1/messages"); got != "" {
		t.Fatalf("anthropic proxy = %q, want direct (not in onlyProxy)", got)
	}
}

// TestEmptyOnlyProxyKeepsEverything pins the default: an empty
// include-list is no scoping at all, exactly the pre-feature behaviour.
func TestEmptyOnlyProxyKeepsEverything(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})

	Set(Config{All: "socks5://127.0.0.1:1089"})

	if got := proxyFor(t, "https://api.deepseek.com/v1/chat/completions"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("deepseek proxy = %q, want socks5://127.0.0.1:1089 (unscoped)", got)
	}
}

// TestEnvProxyEscapesOnlyProxy pins the boundary of the scoping: the
// include-list narrows the STORED half only. A launch script's exported
// HTTPS_PROXY is a process-wide decision and still routes an unlisted
// host — onlyProxy never silently disables an environment route.
func TestEnvProxyEscapesOnlyProxy(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})
	t.Setenv("HTTPS_PROXY", "http://env-proxy.example:3128")

	Set(Config{All: "socks5://127.0.0.1:1089", OnlyProxy: "opencode.ai"})

	if got := proxyFor(t, "https://api.deepseek.com/v1/chat/completions"); got != "http://env-proxy.example:3128" {
		t.Fatalf("deepseek proxy = %q, want the environment's (onlyProxy scopes the stored half only)", got)
	}
	if got := proxyFor(t, "https://opencode.ai/x"); got != "http://env-proxy.example:3128" {
		t.Fatalf("opencode.ai proxy = %q, want the environment's (it wins README-wise, included or not)", got)
	}
}

// TestNoProxyBeatsOnlyProxy pins that the bypass list still outranks the
// include-list's naming: a host on both lists dials direct.
func TestNoProxyBeatsOnlyProxy(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})

	Set(Config{All: "socks5://127.0.0.1:1089", OnlyProxy: "opencode.ai", NoProxy: "opencode.ai"})

	if got := proxyFor(t, "https://opencode.ai/x"); got != "" {
		t.Fatalf("opencode.ai proxy = %q, want direct (bypass beats include)", got)
	}
}

// TestPerSchemeBeatsAll pins precedence inside the stored setting.
func TestPerSchemeBeatsAll(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})

	Set(Config{HTTPS: "https://proxy.example:8443", All: "socks5://127.0.0.1:1089"})

	if got := proxyFor(t, "https://opencode.ai/x"); got != "https://proxy.example:8443" {
		t.Fatalf("https proxy = %q, want the per-scheme https entry", got)
	}
	if got := proxyFor(t, "http://example.com/x"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("http proxy = %q, want All", got)
	}
}

// TestEnvironmentWinsOverStored pins the launch-script contract: an
// exported HTTPS_PROXY still decides, now and after the setting exists.
func TestEnvironmentWinsOverStored(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})
	t.Setenv("HTTPS_PROXY", "http://env-proxy.example:3128")

	Set(Config{All: "socks5://127.0.0.1:1089"})

	if got := proxyFor(t, "https://opencode.ai/x"); got != "http://env-proxy.example:3128" {
		t.Fatalf("https proxy = %q, want the environment's", got)
	}
	// http has no env var set, so the stored All still applies there.
	if got := proxyFor(t, "http://example.com/x"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("http proxy = %q, want the stored All (env names https only)", got)
	}
}

// TestAllProxyEnvironmentIsHonoured pins the curl-compatible half:
// ALL_PROXY with no per-scheme variable routes both schemes.
func TestAllProxyEnvironmentIsHonoured(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:1089")

	Set(Config{})

	if got := proxyFor(t, "https://opencode.ai/x"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("https proxy = %q, want ALL_PROXY's", got)
	}
	if got := proxyFor(t, "http://example.com/x"); got != "socks5://127.0.0.1:1089" {
		t.Fatalf("http proxy = %q, want ALL_PROXY's", got)
	}
}

// TestLoopbackNeverProxied pins the safety rule: a local Ollama at
// 127.0.0.1:11434 connects direct even with a tunnel configured.
func TestLoopbackNeverProxied(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})

	Set(Config{All: "socks5://127.0.0.1:1089"})

	for _, raw := range []string{
		"http://127.0.0.1:11434/api/tags",
		"http://localhost:11434/api/tags",
		"http://[::1]:11434/api/tags",
	} {
		if got := proxyFor(t, raw); got != "" {
			t.Fatalf("proxy(%s) = %q, want direct (loopback)", raw, got)
		}
	}
}

// TestNoProxyBeatsStoredProxy pins the stored bypass list, including
// over the environment's proxy.
func TestNoProxyBeatsStoredProxy(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})
	t.Setenv("HTTPS_PROXY", "http://env-proxy.example:3128")

	Set(Config{All: "socks5://127.0.0.1:1089", NoProxy: "internal.local, .corp.example"})

	if got := proxyFor(t, "https://model.internal.local/v1"); got != "" {
		t.Fatalf("proxy = %q, want direct (stored NO_PROXY)", got)
	}
	if got := proxyFor(t, "https://api.corp.example/v1"); got != "" {
		t.Fatalf("proxy = %q, want direct (stored NO_PROXY subdomain)", got)
	}
	if got := proxyFor(t, "https://opencode.ai/v1"); got == "" {
		t.Fatal("proxy = direct, want the environment proxy for an unbypassed host")
	}
}

// TestEnvNoProxyBeatsStoredProxy pins that the environment's NO_PROXY
// also overrides a stored proxy (the union rule).
func TestEnvNoProxyBeatsStoredProxy(t *testing.T) {
	clearEnvProxy(t)
	defer Set(Config{})
	t.Setenv("NO_PROXY", "skipme.example")

	Set(Config{All: "socks5://127.0.0.1:1089"})

	if got := proxyFor(t, "https://skipme.example/v1"); got != "" {
		t.Fatalf("proxy = %q, want direct (env NO_PROXY)", got)
	}
}

// TestBareHostPortGetsHTTPScheme pins environment-compatible spelling:
// "127.0.0.1:8118" means http://127.0.0.1:8118.
func TestBareHostPortGetsHTTPScheme(t *testing.T) {
	cfg, err := Normalize(Config{All: "127.0.0.1:8118"})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if cfg.All != "http://127.0.0.1:8118" {
		t.Fatalf("All = %q, want http://127.0.0.1:8118", cfg.All)
	}
}

// TestNormalizeRejectsBadScheme pins that an unusable proxy is refused
// at save time, not persisted.
func TestNormalizeRejectsBadScheme(t *testing.T) {
	for _, raw := range []string{"ftp://proxy.example:21", "http://", "://nohost"} {
		if _, err := Normalize(Config{All: raw}); err == nil {
			t.Fatalf("Normalize(%q) = nil error, want refusal", raw)
		}
	}
	// And the schemes net/http speaks all pass.
	for _, raw := range []string{
		"http://127.0.0.1:8118", "https://proxy.example:8443",
		"socks5://127.0.0.1:1089", "socks5h://user:pass@127.0.0.1:1089",
	} {
		if _, err := Normalize(Config{All: raw}); err != nil {
			t.Fatalf("Normalize(%q): %v, want accepted", raw, err)
		}
	}
}

// TestConfigStringHidesCredentials pins that display/logging never
// carries a proxy password.
func TestConfigStringHidesCredentials(t *testing.T) {
	cfg, _ := Normalize(Config{All: "socks5h://user:s3cret@127.0.0.1:1089"})
	if s := cfg.String(); strings.Contains(s, "s3cret") || strings.Contains(s, "user") {
		t.Fatalf("String() = %q, want host only", s)
	}
	if cfg.String() != "127.0.0.1:1089" {
		t.Fatalf("String() = %q, want 127.0.0.1:1089", cfg.String())
	}
}
