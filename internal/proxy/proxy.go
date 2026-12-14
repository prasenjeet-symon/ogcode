// Package proxy is ogcode's ONE place that decides whether an outbound
// request goes through a forward proxy, and where.
//
// Before this package, proxying existed only as an accident of the
// environment: a transport that set ProxyFromEnvironment honoured
// HTTP_PROXY/HTTPS_PROXY/ALL_PROXY if the launcher remembered to export
// them, and a transport with a custom dialer (the browser-forged search
// transport, the worker's http2 transport) silently dialled direct. A
// user whose provider answers 403 "not available in your country" while
// a local tunnel (ssh -D, privoxy on SOCKS5) would fix it had to wrap the
// launch in a script exporting the environment — see the 2026-12-13
// opencode-go RegionError report that motivated this package.
//
// The setting is machine-wide and stored (ui_prefs via
// internal/session/proxy_store.go, or the "proxy" block of ogcode.json),
// exactly like the provider concurrency ceiling: the environment still
// wins per variable, so `HTTP_PROXY=… ogcode` and a launch script keep
// working unchanged. What is new is that the value can live in ogcode
// itself and reach every transport — including the ones with custom
// dialers, which ask ProxyFuncFor here instead of ProxyFromEnvironment.
package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// Config is one normalized proxy setting: the proxy URL for each scheme
// of outbound request, plus the hosts that bypass it. Every field is
// optional; an all-empty Config means "no stored setting" and the
// environment alone decides, exactly as it did before this package.
//
// It is the wire shape of POST /api/proxy (server/proxy_routes.go), the
// persisted shape in ui_prefs (proxy_http/proxy_https/proxy_all/
// proxy_no_proxy columns, migration 098), and the "proxy" block of
// ogcode.json (internal/config) — one struct, normalised once by
// Normalize, so the three surfaces cannot drift apart.
type Config struct {
	// HTTP is the proxy for http:// requests. Empty means that scheme
	// falls back to All, then to the environment.
	HTTP string `json:"http,omitempty"`
	// HTTPS is the proxy for https:// requests — model providers,
	// gateways and search are all https, so this is the field that does
	// the work for a region-blocked lane. Empty falls back to All, then
	// to the environment.
	HTTPS string `json:"https,omitempty"`
	// All is the proxy for every scheme, the ALL_PROXY equivalent. One
	// field covers the common case ("route everything through
	// socks5://127.0.0.1:1089") without restating it per scheme.
	All string `json:"all,omitempty"`
	// NoProxy is the comma-separated bypass list, the NO_PROXY
	// equivalent: hosts (and loopback, always) that are dialled direct
	// even when a proxy is set — a local Ollama must never be routed
	// through a remote tunnel.
	NoProxy string `json:"noProxy,omitempty"`
	// OnlyProxy is the include-list counterpart of NoProxy: when non-empty,
	// ONLY these hosts (same comma-separated shape as NoProxy) reach the
	// stored proxy, and every other host dials direct. It scopes a tunnel
	// to one region-blocked provider (opencode-go's opencode.ai) while
	// every other lane stays untouched. Empty (the default) means no
	// scoping: the stored proxy covers every host the bypass list does
	// not name. See ProxyFuncFor step 3.
	OnlyProxy string `json:"onlyProxy,omitempty"`
}

// Empty reports whether nothing is stored: the environment alone applies.
func (c Config) Empty() bool {
	return c.HTTP == "" && c.HTTPS == "" && c.All == "" && c.NoProxy == "" && c.OnlyProxy == ""
}

// String returns the single proxy URL that best describes the setting
// (https, then http, then all), for display and logging. Host only —
// credentials in a proxy URL are never logged or shown.
func (c Config) String() string {
	u := c.effectiveURL("https")
	if u == nil {
		return ""
	}
	return u.Host
}

func (c Config) effectiveURL(scheme string) *url.URL {
	raw := ""
	switch scheme {
	case "https":
		raw = firstNonEmpty(c.HTTPS, c.All)
	case "http":
		raw = firstNonEmpty(c.HTTP, c.All)
	default:
		raw = c.All
	}
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// Normalize validates and canonicalises a caller-supplied Config: scheme
// defaults are filled in ("127.0.0.1:8118" means http://127.0.0.1:8118,
// the way the environment spells it), only http, https, socks5 and
// socks5h proxies survive — the schemes net/http's Transport actually
// speaks — and NoProxy is whitespace-trimmed. An invalid entry is an
// error naming the field, so the settings route can refuse the save
// instead of persisting a proxy that will fail obscurely at dial time.
func Normalize(c Config) (Config, error) {
	var err error
	if c.HTTP, err = normalizeURL(c.HTTP); err != nil {
		return Config{}, fmt.Errorf("http proxy: %w", err)
	}
	if c.HTTPS, err = normalizeURL(c.HTTPS); err != nil {
		return Config{}, fmt.Errorf("https proxy: %w", err)
	}
	if c.All, err = normalizeURL(c.All); err != nil {
		return Config{}, fmt.Errorf("proxy: %w", err)
	}
	c.NoProxy = strings.TrimSpace(c.NoProxy)
	c.OnlyProxy = strings.TrimSpace(c.OnlyProxy)
	return c, nil
}

func normalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", fmt.Errorf("unsupported proxy scheme %q (use http, https, socks5 or socks5h)", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("proxy URL has no host")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	return u.String(), nil
}

// current is the stored setting in force for this process. It is swapped
// atomically by Set (the settings route) and read on every request by
// ProxyFuncFor, so changing the setting reroutes the running process —
// pooled connections to a proxy are keyed by proxy URL, so the next
// request dials the new route without a restart.
var current atomic.Value // Config

func init() {
	current.Store(Config{})
}

// Set installs the stored setting for this process. The value is assumed
// normalized (Normalize); an unparseable entry simply never resolves and
// the environment decides instead — the same fail-open shape as a bad
// NO_PROXY in the wild.
func Set(c Config) {
	current.Store(c)
}

// Current returns the stored setting in force (empty = env only).
func Current() Config {
	if v := current.Load(); v != nil {
		return v.(Config)
	}
	return Config{}
}

// EnvSet reports whether the environment names any proxy variable at all.
// When it does, the per-variable merge in ProxyFuncFor lets the
// environment win over the stored setting, and the settings UI says so
// (the field that env wins is shown read-only, like the concurrency
// ceiling's envSet).
func EnvSet() bool {
	for _, name := range []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
	} {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return false
}

// EnvNoProxySet reports whether NO_PROXY/no_proxy is in the environment,
// which overrides the stored bypass list.
func EnvNoProxySet() bool {
	return os.Getenv("NO_PROXY") != "" || os.Getenv("no_proxy") != ""
}

// ProxyFuncFor is the http.Transport Proxy function every ogcode
// transport should use in place of http.ProxyFromEnvironment: it
// resolves the same request through the environment AND the stored
// setting, with the environment winning per scheme.
//
// Resolution for one request URL:
//  1. loopback and NO_PROXY matches are always direct — httpproxy
//     guarantees the loopback half for the environment half, and the
//     merged bypass below guarantees it for the stored half, so a
//     local Ollama is never tunnelled;
//  2. the environment's variable for the scheme (HTTPS_PROXY, else
//     ALL_PROXY; HTTP_PROXY, else ALL_PROXY) — a launch script keeps
//     working untouched, and wins over the stored setting;
//  3. the stored setting for the scheme, else its All — but only when
//     the stored OnlyProxy include-list is empty or names this host;
//     a scoped setting ("proxy only opencode.ai") dials every other host
//     direct, so one blocked provider can be tunnelled alone;
//  4. direct.
//
// The environment is re-read through httpproxy.Config on every call
// rather than cached at init, so a value exported at startup
// (config.ApplyEnv from ogcode.json) is honoured the moment it lands,
// and a settings change (Set) reroutes the next request of the running
// process without a restart: transports key pooled connections by
// proxy URL, so a new route dials fresh instead of reusing a socket
// that bypassed it. ALL_PROXY is folded in here because
// httpproxy.Config has no such field and Go's ProxyFromEnvironment
// ignores it — curl honours it, so ogcode now does too.
func ProxyFuncFor(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	reqURL := req.URL

	// Loopback is never proxied, whatever any source says (httpproxy
	// would do this for the environment half; doing it up front covers
	// the stored half too).
	if isLoopbackHost(reqURL.Hostname()) {
		return nil, nil
	}

	// The environment wins per scheme — but only its proxy half. Its
	// NO_PROXY is merged with the stored bypass list below, not
	// treated as a verdict on its own. httpproxy's ProxyFunc answers
	// nil for a NO_PROXY host, which cannot distinguish "bypassed"
	// from "no proxy configured"; the merged check in step 3 is what
	// makes a stored setting lose to NO_PROXY too, so test the bypass
	// on the union first.
	stored := Current()
	noProxy := mergeNoProxy(envNoProxy(), stored.NoProxy)
	if noProxyMatches(noProxy, reqURL) {
		return nil, nil
	}

	if u := envProxyForURL(reqURL); u != nil {
		return u, nil
	}
	// The include-list scopes the STORED half only: an environment proxy
	// above still routes an unlisted host (the operator exported it
	// process-wide on purpose), while a stored proxy that was narrowed
	// to one provider must not leak onto every other lane.
	if stored.OnlyProxy != "" && !noProxyMatches(stored.OnlyProxy, reqURL) {
		return nil, nil
	}
	return stored.effectiveURL(reqURL.Scheme), nil
}

// ProxyURLFor resolves one URL string through ProxyFuncFor — the form
// transports with a custom dialer (search's browserTransport) need,
// where the decision is "is a proxy configured for this host?" rather
// than a Transport.Proxy callback. A malformed URL resolves to direct.
func ProxyURLFor(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return nil
	}
	p, err := ProxyFuncFor(&http.Request{URL: u})
	if err != nil {
		return nil
	}
	return p
}

func envNoProxy() string {
	return firstNonEmpty(os.Getenv("NO_PROXY"), os.Getenv("no_proxy"))
}

func mergeNoProxy(a, b string) string {
	switch {
	case a == "" && b == "":
		return ""
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "," + b
	}
}

// noProxyMatches reports whether the comma-separated bypass list covers
// reqURL, by borrowing httpproxy's own matching: a Config whose only
// proxy is a sentinel URL answers nil exactly when the host is bypassed.
func noProxyMatches(list string, reqURL *url.URL) bool {
	if strings.TrimSpace(list) == "" {
		return false
	}
	cfg := &httpproxy.Config{
		HTTPSProxy: "http://127.0.0.1:1",
		HTTPProxy:  "http://127.0.0.1:1",
		NoProxy:    list,
	}
	u, err := cfg.ProxyFunc()(reqURL)
	return err == nil && u == nil
}

func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	// URL.Hostname() strips brackets, so the forms that reach here
	// are "127.0.0.1", "::1" and their kin. This mirrors httpproxy's
	// loopback rule (localhost + loopback IPs) without depending on
	// its internals: an IPv6 loopback in any spelling starts "::1"
	// only canonically, so also accept a parsed loopback via netip.
	if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() {
		return true
	}
	return false
}

// envProxyForURL is httpproxy's environment resolution plus ALL_PROXY.
// It returns nil for a NO_PROXY host and for loopback (httpproxy's own
// rule) — ProxyFuncFor has already applied the union bypass by the
// time it calls this, so nil here means "the environment names no
// proxy for this scheme", which is exactly the stored setting's cue.
func envProxyForURL(reqURL *url.URL) *url.URL {
	cfg := httpproxy.FromEnvironment()
	// httpproxy has no ALL_PROXY field; fold it in as the fallback for
	// whichever scheme the dedicated variable does not cover.
	all := firstNonEmpty(os.Getenv("ALL_PROXY"), os.Getenv("all_proxy"))
	merged := *cfg
	if merged.HTTPSProxy == "" {
		merged.HTTPSProxy = all
	}
	if merged.HTTPProxy == "" {
		merged.HTTPProxy = all
	}
	if u, err := merged.ProxyFunc()(reqURL); err == nil {
		return u
	}
	return nil
}

// DialViaProxy dials addr through proxyURL and returns the plain TCP
// connection to the far end — a CONNECT tunnel for an http/https proxy,
// a SOCKS5 association for socks5/socks5h. It exists for transports
// with no Proxy field of their own (golang.org/x/net/http2, used by the
// remote worker's control-plane client): the caller still owns TLS and
// framing, it applies over the tunnel exactly as it would direct.
// Credentials in proxyURL are sent to the proxy, never logged.
func DialViaProxy(ctx context.Context, proxyURL *url.URL, addr string) (net.Conn, error) {
	if proxyURL == nil {
		return nil, fmt.Errorf("proxy: dial addr %s: no proxy URL", addr)
	}
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	switch strings.ToLower(proxyURL.Scheme) {
	case "http", "https", "":
		return dialHTTPConnect(ctx, d, proxyURL, addr)
	case "socks5", "socks5h":
		return dialSOCKS5(ctx, d, proxyURL, addr)
	default:
		return nil, fmt.Errorf("proxy: unsupported proxy scheme %q", proxyURL.Scheme)
	}
}

func dialHTTPConnect(ctx context.Context, d *net.Dialer, proxyURL *url.URL, addr string) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if !strings.Contains(proxyAddr, ":") {
		proxyAddr += ":80"
		if proxyURL.Scheme == "https" {
			proxyAddr = proxyURL.Host + ":443"
		}
	}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("proxy: dial %s: %w", proxyAddr, err)
	}
	if proxyURL.Scheme == "https" {
		tlsConn := tlsClient(conn, proxyURL.Hostname(), nil)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("proxy: TLS to %s: %w", proxyAddr, err)
		}
		conn = tlsConn
	}
	if dl, ok := conn.(interface{ SetDeadline(time.Time) error }); ok {
		_ = dl.SetDeadline(time.Now().Add(30 * time.Second))
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: make(http.Header),
	}
	if user := proxyURL.User; user != nil {
		pw, _ := user.Password()
		cred := user.Username() + ":" + pw
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(cred)))
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy: CONNECT %s: %w", addr, err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy: CONNECT %s: %w", addr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("proxy: CONNECT %s refused: %s", addr, resp.Status)
	}
	if dl, ok := conn.(interface{ SetDeadline(time.Time) error }); ok {
		_ = dl.SetDeadline(time.Time{})
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// dialSOCKS5 is a minimal RFC 1928 client: no-auth or username/password,
// CONNECT to a domain name (socks5h semantics — the proxy resolves, so
// name order and DNS leaks match what http.Transport does for the same
// URL). Enough for ssh -D style local forwards, which is the shape this
// package exists to support.
func dialSOCKS5(ctx context.Context, d *net.Dialer, proxyURL *url.URL, addr string) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if !strings.Contains(proxyAddr, ":") {
		proxyAddr += ":1080"
	}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("proxy: dial %s: %w", proxyAddr, err)
	}
	fail := func(err error) (net.Conn, error) {
		conn.Close()
		return nil, err
	}
	if dl, ok := conn.(interface{ SetDeadline(time.Time) error }); ok {
		_ = dl.SetDeadline(time.Now().Add(30 * time.Second))
		defer func() { _ = conn.SetDeadline(time.Time{}) }()
	}
	host, portStr, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		host, portStr = addr, "443"
	}
	port, perr := strconv.Atoi(portStr)
	if perr != nil || port < 1 || port > 65535 {
		return fail(fmt.Errorf("proxy: bad target port %q", portStr))
	}

	// Greeting: offer no-auth, plus user/pass when the URL carries it.
	methods := []byte{0x00}
	if proxyURL.User != nil {
		methods = append(methods, 0x02)
	}
	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return fail(fmt.Errorf("proxy: socks5 greeting: %w", err))
	}
	var sel [2]byte
	if _, err := io.ReadFull(conn, sel[:]); err != nil {
		return fail(fmt.Errorf("proxy: socks5 greeting read: %w", err))
	}
	if sel[0] != 0x05 {
		return fail(fmt.Errorf("proxy: socks5 greeting: bad version %d", sel[0]))
	}
	switch sel[1] {
	case 0x00:
		// no authentication
	case 0x02:
		user := proxyURL.User.Username()
		pw, _ := proxyURL.User.Password()
		if len(user) > 255 || len(pw) > 255 {
			return fail(fmt.Errorf("proxy: socks5 credentials too long"))
		}
		auth := append([]byte{0x01, byte(len(user))}, user...)
		auth = append(auth, byte(len(pw)))
		auth = append(auth, pw...)
		if _, err := conn.Write(auth); err != nil {
			return fail(fmt.Errorf("proxy: socks5 auth: %w", err))
		}
		var st [2]byte
		if _, err := io.ReadFull(conn, st[:]); err != nil {
			return fail(fmt.Errorf("proxy: socks5 auth read: %w", err))
		}
		if st[1] != 0x00 {
			return fail(fmt.Errorf("proxy: socks5 auth refused (status %d)", st[1]))
		}
	case 0xFF:
		return fail(fmt.Errorf("proxy: socks5: no acceptable authentication method"))
	default:
		return fail(fmt.Errorf("proxy: socks5: proxy demanded unsupported method %d", sel[1]))
	}

	// CONNECT request, domain-name addressing.
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, host...)
	req = append(req, byte(port>>8), byte(port))
	if len(host) > 255 {
		return fail(fmt.Errorf("proxy: socks5: target host name too long"))
	}
	if _, err := conn.Write(req); err != nil {
		return fail(fmt.Errorf("proxy: socks5 connect: %w", err))
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return fail(fmt.Errorf("proxy: socks5 connect read: %w", err))
	}
	if head[0] != 0x05 || head[1] != 0x00 {
		return fail(fmt.Errorf("proxy: socks5 connect refused (status %d)", head[1]))
	}
	switch head[3] {
	case 0x01:
		if _, err := io.CopyN(io.Discard, conn, 4+2); err != nil { // IPv4 + port
		}
		_ = err
	case 0x03:
		var lb [1]byte
		if _, err := io.ReadFull(conn, lb[:]); err != nil {
			return fail(fmt.Errorf("proxy: socks5 reply: %w", err))
		}
		if _, err := io.CopyN(io.Discard, conn, int64(lb[0])+2); err != nil {
			_ = err
		}
	case 0x04:
		if _, err := io.CopyN(io.Discard, conn, 16+2); err != nil {
			_ = err
		}
	default:
		return fail(fmt.Errorf("proxy: socks5 reply: unknown address type %d", head[3]))
	}
	return conn, nil
}

// bufferedConn drains bytes a buffered reader already pulled off the
// wire (a proxy that answered CONNECT and immediately forwarded the
// origin's first bytes) before reading the raw connection.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// tlsClient starts a TLS handshake over conn with SNI for host — the
// proxy itself speaking TLS (an https:// proxy URL). The caller owns
// the handshake and the close.
func tlsClient(conn net.Conn, host string, _ *tls.Config) *tls.Conn {
	return tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
}
