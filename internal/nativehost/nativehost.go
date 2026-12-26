// Package nativehost implements the Chrome Native Messaging host the companion
// browser extension pairs through: Chrome launches `ogcode native-host` with
// the port's stdin/stdout bound, and everything the extension needs to reach
// this machine's browser takeover is a request away — one "hub" request for
// the machine-level hub endpoint and its permanent key, and the older "pair"
// request for a single server's origin, websocket URL and pair token.
//
// The wire protocol is the one Chrome defines for native messaging: every
// message, request and reply alike, is a 4-byte length followed by that many
// bytes of UTF-8 JSON. Chrome's spec says the length is written in the
// machine's native byte order, and every platform Chrome ships on is
// little-endian (x86, ARM64, WebAssembly), so binary.LittleEndian matches
// native order everywhere while keeping the framing platform-independent.
//
// Only framed messages may ever reach the host's stdout — Chrome reads that
// pipe as a stream of frames, and one stray line breaks every reply after it —
// so diagnostics go to stderr through slog and never touch out.
package nativehost

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/hub"
	"github.com/prasenjeet-symon/ogcode/internal/portmap"
	"github.com/prasenjeet-symon/ogcode/internal/version"
)

// NativeHostName is the native-messaging host's name: it names both the
// manifest file Chrome looks up ({Name}.json) and the
// chrome.runtime.connectNative call the extension makes.
const NativeHostName = "com.ogcode"

// WebStoreExtensionID is the companion extension's published Chrome Web Store
// id. Store installs run under this id, so every native-messaging manifest
// written at boot allowlists it and a store install pairs itself without a
// flag. (Unpacked repo installs keep their path-derived id alongside it.)
const WebStoreExtensionID = "kacnfgnhmmnhdpokflkiemdehhjhkidp"

// FirefoxExtensionID is the companion extension's gecko id — the
// browser_specific_settings.gecko.id an AMO-signed build runs under and the
// value Firefox matches against a manifest's allowed_extensions. Boot-time
// registration allowlists it the way WebStoreExtensionID covers Chrome.
const FirefoxExtensionID = "ogweb@ogcode.in"

// maxMessageBytes bounds one framed message. Real requests are a few dozen
// bytes and the pair reply a few hundred; the cap exists so a broken frame
// cannot name an absurd length and have the reader allocate for it.
const maxMessageBytes = 32 << 20

// request is the shape this host reads out of any message from Chrome: just
// the type. A flash-class model occasionally drops the field entirely on a
// pair intent, so a request with no type is read as "pair".
type request struct {
	Type string `json:"type"`
}

// pairEntry describes one reachable local server in the reply's servers list.
type pairEntry struct {
	Origin  string `json:"origin"`
	URL     string `json:"url"`
	Token   string `json:"token"`
	Port    int    `json:"port"`
	Project string `json:"project"`
}

// pairReplyBody is the top-level shape of a pair reply, including the empty
// one: it carries an ok of true and an empty servers list rather than an
// error, which is how the extension is told to fall back to manual pairing.
type pairReplyBody struct {
	OK      bool        `json:"ok"`
	Version string      `json:"version"`
	Servers []pairEntry `json:"servers"`
}

// hubReplyBody is the discovery reply for a hub request: the one machine-level
// endpoint the extension dials, whatever projects are running. The key is the
// hub's permanent credential, served from ~/.ogcode/hub-key and never rotated
// unless the user asks.
type hubReplyBody struct {
	OK      bool   `json:"ok"`
	Port    int    `json:"port,omitempty"`
	Key     string `json:"key,omitempty"`
	Version string `json:"version"`
	Error   string `json:"error,omitempty"`
}

// fileDataRequest is the shape of a filedata request: the extension names
// local files (for example a Firefox file-input upload, where the driver
// layer cannot set files itself) and the host reads them back as bytes.
type fileDataRequest struct {
	Paths []string `json:"paths"`
}

// fileDataEntry is one file in a filedata reply: either its decoded bytes
// (dataB64) with its MIME type, or the error that kept it unreadable. A
// per-file failure never fails the whole reply.
type fileDataEntry struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	DataB64 string `json:"dataB64,omitempty"`
	Error   string `json:"error,omitempty"`
}

// fileDataReplyBody is the top-level shape of a filedata reply.
type fileDataReplyBody struct {
	OK    bool            `json:"ok"`
	Files []fileDataEntry `json:"files,omitempty"`
	Error string          `json:"error,omitempty"`
}

// Caps on a filedata request: at most ten files, each at most 8 MiB, and at
// most 16 MiB across the whole reply. The reply rides the native-messaging
// pipe to the browser, so these bounds keep one request from wedging the
// extension's host connection.
const (
	maxFileDataFiles      = 10
	maxFileDataFileBytes  = 8 << 20
	maxFileDataTotalBytes = 16 << 20
)

// fileDataMIME maps a file extension to the media type the extension stamps
// on the File objects it builds; anything unlisted reads as octet-stream.
var fileDataMIME = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
	".ico":  "image/x-icon",
	".pdf":  "application/pdf",
	".txt":  "text/plain",
	".md":   "text/markdown",
	".json": "application/json",
	".zip":  "application/zip",
	".mp4":  "video/mp4",
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".html": "text/html",
	".css":  "text/css",
	".js":   "text/javascript",
}

// prober turns a recorded port into the pairing material the server on that
// port serves at GET /api/browser/pair, saying whether the port answered
// something usable at all. The default one speaks HTTP over loopback; tests
// stub the whole function, keeping unit tests off the network entirely.
type prober func(port int) (pair, bool)

// pair is the substance of a server's pair response: the token and the
// bridge websocket URL. The URL is rebuilt on loopback by the prober (see
// httpProber); a host taken from the server payload is never trusted verbatim.
type pair struct {
	token string
	url   string
}

// probeTimeout bounds each server's pair GET. The port registry can carry
// stale entries for servers long gone — those dial and fail — but a half-dead
// listener must not stall the reply Chrome is waiting on.
const probeTimeout = 750 * time.Millisecond

// probeWorkers bounds the concurrent pair probing. Each probe is one short
// loopback GET, so a small group is plenty; the cap exists to keep a long
// registry from opening one socket per recorded port on the machine Chrome
// just asked to pair against.
const probeWorkers = 8

// pairBodyLimit caps how much of a pair response is read; the payload is two
// small strings.
const pairBodyLimit = 64 << 10

// browserBridgePath is the endpoint the pair URL must name to count.
const browserBridgePath = "/api/browser/bridge"

// Run serves the native-messaging protocol over in/out with the production
// prober: every recorded port is probed over loopback HTTP at pair time.
func Run(in io.Reader, out io.Writer) error {
	return runWith(in, out, httpProber(&http.Client{Timeout: probeTimeout}, nil))
}

// httpProber builds a prober that GETs http://127.0.0.1:<port>/api/browser/pair
// through client. base rewrites the probed origin so tests can point the same
// code at an httptest server; production passes nil, meaning the plain
// loopback origin.
func httpProber(client *http.Client, base func(port int) string) prober {
	return func(port int) (pair, bool) {
		origin := fmt.Sprintf("http://127.0.0.1:%d", port)
		if base != nil {
			origin = base(port)
		}
		resp, err := client.Get(origin + "/api/browser/pair")
		if err != nil {
			slog.Warn("native host: pair probe failed", "port", port, "err", err)
			return pair{}, false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			// A server without the bridge wired, rotating its token, or
			// refusing the request — none of those is pairable.
			slog.Warn("native host: pair probe refused", "port", port, "status", resp.StatusCode)
			return pair{}, false
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, pairBodyLimit))
		if err != nil {
			slog.Warn("native host: pair probe body unreadable", "port", port, "err", err)
			return pair{}, false
		}
		token, ok := pairFromBody(body)
		if !ok {
			slog.Warn("native host: pair probe response unusable", "port", port)
			return pair{}, false
		}
		// Rebuild the bridge URL on loopback from the probed port and the
		// token, never trusting the host in the payload: a tunnelled or
		// custom-hosted server names a public host there (see
		// browserPairResponse), and a legacy extension on this machine must
		// still dial its own loopback bridge.
		url := fmt.Sprintf("ws://127.0.0.1:%d%s?token=%s", port, browserBridgePath, token)
		return pair{token: token, url: url}, true
	}
}

// pairFromBody parses the body of GET /api/browser/pair: an object with a
// non-empty token and a non-empty url naming the bridge path. It returns
// only the token: httpProber rebuilds the bridge URL on loopback from the
// probed port, so the payload's host is validated (the url must name the
// bridge path) but never trusted verbatim. A refusal shape ("error" with
// no token) fails the same way any other unusable body does.
func pairFromBody(body []byte) (token string, ok bool) {
	var payload struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", false
	}
	if payload.Token == "" || payload.URL == "" || !strings.Contains(payload.URL, browserBridgePath) {
		return "", false
	}
	return payload.Token, true
}

// registryFor lists every recorded server — canonicalized project dir → port —
// from ~/.ogcode/ports.json. A package var so tests inject a fixture registry
// instead of the real machine's registry file.
var registryFor = portmap.All

// ensureHubFor starts the hub when it is not already answering and returns the
// endpoint the extension must dial. A package var so tests inject the hub
// instead of spawning one from the test binary.
var ensureHubFor = hub.Ensure

// runWith is Run's injection seam: probe supplies the pairing material for a
// recorded port. The loop reads until Chrome closes stdin — the port
// disconnect is how the host process is told to end — and answers exactly one
// framed message per request it can read.
func runWith(in io.Reader, out io.Writer, probe prober) error {
	for {
		body, err := readMessage(in)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				// The port went away: Chrome's normal goodbye, not a failure.
				return nil
			}
			return err
		}
		reply, err := json.Marshal(dispatch(body, probe))
		if err != nil {
			// Our own reply shapes always marshal; this cannot fire, but the
			// loop must keep answering even if it did.
			reply = []byte(`{"ok":false,"error":"failed to encode the reply"}`)
		}
		if err := writeMessage(out, reply); err != nil {
			return err // stdout broke: Chrome is gone, nothing further matters
		}
	}
}

// dispatch turns one request message into its reply value. Unknown and
// undecodable requests each get an ok:false reply and the loop carries on —
// a wedged host would drag Chrome's extension down with it, and Chrome has
// no channel for the host to restart.
func dispatch(body []byte, probe prober) any {
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		slog.Warn("native host: undecodable request", "err", err)
		return map[string]any{"ok": false, "error": "undecodable request"}
	}
	typ := req.Type
	if typ == "" {
		// No type at all is treated as a pair request: the flash-class models
		// behind the extension's calls occasionally omit the field.
		typ = "pair"
	}
	switch typ {
	case "pair":
		return buildPairReply(probe)
	case "hub":
		return buildHubReply(context.Background())
	case "filedata":
		return buildFileDataReply(body)
	default:
		slog.Warn("native host: unknown request type", "type", typ)
		return map[string]any{"ok": false, "error": fmt.Sprintf("unknown request type %q", typ)}
	}
}

// buildHubReply answers a hub request: make sure the machine-level hub is
// running, then hand the extension its port and permanent key. The pair path
// stays for old extensions and remote servers; this is the one path where a
// credential comes from the app rather than from the user.
func buildHubReply(ctx context.Context) any {
	info, err := ensureHubFor(ctx)
	if err != nil {
		slog.Warn("native host: hub unavailable", "err", err)
		return hubReplyBody{OK: false, Version: version.Version, Error: err.Error()}
	}
	return hubReplyBody{OK: true, Port: info.Port, Key: info.Key, Version: version.Version}
}

// isAbsoluteFileDataPath mirrors the extension's upload-path rule: a
// leading "/" or a drive-letter prefix (C:\\ or C:/) counts as absolute.
func isAbsoluteFileDataPath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
		((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z'))
}

// fileDataHomeDir resolves the user's home directory for the filedata deny
// rule; a variable so tests can point it at a fixture home.
var fileDataHomeDir = os.UserHomeDir

// fileDataCredentialNames and fileDataCredentialExts name credential and
// private-key files a filedata request must never hand back, wherever they
// live.
var fileDataCredentialNames = map[string]bool{
	".netrc":     true,
	".npmrc":     true,
	".pgpass":    true,
	".env":       true,
	"id_rsa":     true,
	"id_dsa":     true,
	"id_ecdsa":   true,
	"id_ed25519": true,
}

var fileDataCredentialExts = map[string]bool{
	".pem":  true,
	".key":  true,
	".p12":  true,
	".pfx":  true,
	".jks":  true,
	".kdbx": true,
}

// fileDataPathAllowed states the filedata path rule: the host runs with the
// user's filesystem rights and can be driven by anything that controls the
// extension, so it refuses the user's private state. A path is denied when
//
//   - it lies under the home directory inside a dot-first segment (the first
//     path segment after the home dir starts with "." — ~/.ssh, ~/.ogcode,
//     ~/.aws, ~/.gnupg, ~/.config, ~/.netrc, …), or
//   - its base name is a credential or private-key file (.netrc, .env,
//     id_rsa/id_ed25519/…, or a .pem/.key/.p12/.pfx/… extension), anywhere.
//
// buildFileDataReply checks both the path as spelled and the path after
// EvalSymlinks, so a symlink into a denied place is denied too. Anything
// else outside the home directory stays readable (uploads come from wherever
// the user picked them).
func fileDataPathAllowed(p string, home string) bool {
	clean := fileDataCanonical(p)
	name := strings.ToLower(filepath.Base(clean))
	if fileDataCredentialNames[name] || fileDataCredentialExts[strings.ToLower(filepath.Ext(name))] {
		return false
	}
	if home == "" {
		return true
	}
	rel, err := filepath.Rel(home, clean)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return true
	}
	first := rel
	if i := strings.IndexRune(rel, filepath.Separator); i >= 0 {
		first = rel[:i]
	}
	return !strings.HasPrefix(first, ".")
}

// fileDataCanonical resolves a path's symlinks as far as it can: the whole
// path when it exists, otherwise its deepest existing ancestor followed by the
// remaining components — so a nonexistent path under a symlinked home (macOS
// /var -> /private/var) still compares canonically and is denied.
func fileDataCanonical(p string) string {
	clean := filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		return r
	}
	parent := filepath.Dir(clean)
	if parent == clean {
		return clean
	}
	return filepath.Join(fileDataCanonical(parent), filepath.Base(clean))
}

// readFileDataCapped reads at most maxFileDataFileBytes+1 bytes of p, so a
// file that grew past its stat'd size still cannot make the host allocate
// more than the per-file cap.
func readFileDataCapped(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxFileDataFileBytes+1))
}

// fileDataBasename splits on both separators so a Windows path still names
// its file on a POSIX host.
func fileDataBasename(p string) string {
	trimmed := strings.TrimRight(p, "/\\")
	if i := strings.LastIndexAny(trimmed, "/\\"); i >= 0 {
		return trimmed[i+1:]
	}
	return trimmed
}

// fileDataMIMEFor names the media type for a path's extension.
func fileDataMIMEFor(p string) string {
	name := strings.ToLower(fileDataBasename(p))
	if i := strings.LastIndex(name, "."); i >= 0 {
		if mime, ok := fileDataMIME[name[i:]]; ok {
			return mime
		}
	}
	return "application/octet-stream"
}

// buildFileDataReply answers a filedata request: it reads the named local
// files and hands their bytes back base64-encoded so the extension can
// build File objects (the Firefox upload path). A request whose SHAPE is
// wrong — the wrong number of paths, or a relative one — is refused whole
// with ok:false; a file that merely cannot be read (missing, over the
// per-file or total cap) becomes that entry's error and the reply stays
// ok:true, so one bad path never wedges the host or loses the others.
func buildFileDataReply(body []byte) any {
	var req fileDataRequest
	if err := json.Unmarshal(body, &req); err != nil {
		slog.Warn("native host: undecodable filedata request", "err", err)
		return fileDataReplyBody{OK: false, Error: "undecodable filedata request"}
	}
	if len(req.Paths) < 1 || len(req.Paths) > maxFileDataFiles {
		return fileDataReplyBody{OK: false, Error: fmt.Sprintf("filedata requires 1..%d paths, got %d", maxFileDataFiles, len(req.Paths))}
	}
	for _, p := range req.Paths {
		if !isAbsoluteFileDataPath(p) {
			return fileDataReplyBody{OK: false, Error: fmt.Sprintf("filedata paths must be absolute: %q", p)}
		}
	}
	home := ""
	if h, err := fileDataHomeDir(); err == nil {
		if r, err := filepath.EvalSymlinks(h); err == nil {
			h = r
		}
		home = filepath.Clean(h)
	}
	reply := fileDataReplyBody{OK: true, Files: make([]fileDataEntry, 0, len(req.Paths))}
	total := 0
	for _, p := range req.Paths {
		entry := fileDataEntry{Name: fileDataBasename(p)}
		resolved := p
		if r, err := filepath.EvalSymlinks(p); err == nil {
			resolved = r
		}
		if !fileDataPathAllowed(p, home) || !fileDataPathAllowed(resolved, home) {
			entry.Error = fmt.Sprintf("path is not permitted: %q", p)
			reply.Files = append(reply.Files, entry)
			continue
		}
		// Stat first so the per-file and total caps are enforced BEFORE any
		// bytes are read: an oversized file never gets allocated at all.
		info, err := os.Stat(resolved)
		switch {
		case err != nil:
			entry.Error = err.Error()
		case info.IsDir():
			entry.Error = fmt.Sprintf("not a regular file: %q", p)
		case info.Size() > maxFileDataFileBytes:
			entry.Error = fmt.Sprintf("file is %d bytes, over the %d byte per-file cap", info.Size(), maxFileDataFileBytes)
		case total+int(info.Size()) > maxFileDataTotalBytes:
			entry.Error = fmt.Sprintf("reply total would pass the %d byte cap", maxFileDataTotalBytes)
		default:
			data, err := readFileDataCapped(resolved)
			switch {
			case err != nil:
				entry.Error = err.Error()
			case len(data) > maxFileDataFileBytes:
				entry.Error = fmt.Sprintf("file is over the %d byte per-file cap", maxFileDataFileBytes)
			case total+len(data) > maxFileDataTotalBytes:
				entry.Error = fmt.Sprintf("reply total would pass the %d byte cap", maxFileDataTotalBytes)
			default:
				entry.Type = fileDataMIMEFor(p)
				entry.DataB64 = base64.StdEncoding.EncodeToString(data)
				total += len(data)
			}
		}
		reply.Files = append(reply.Files, entry)
	}
	return reply
}

// buildPairReply answers a pair request with every local server the port
// registry currently knows that answers a pair GET. Servers that never
// answer — stale registry entries for servers long gone — are simply absent,
// and an empty list is still ok:true, which is the manual-pairing signal.
func buildPairReply(probe prober) any {
	reply := pairReplyBody{OK: true, Version: version.Version, Servers: []pairEntry{}}

	type recorded struct {
		project string
		port    int
	}
	// One parse: everything below walks the same registry snapshot, so a
	// ports.json rewrite mid-call cannot splice two inconsistent iterates.
	registry := registryFor()
	entries := make([]recorded, 0, len(registry))
	for dir, port := range registry {
		entries = append(entries, recorded{project: dir, port: port})
	}
	// Sort by port, breaking ties on the project so the same reply shape comes
	// out of the same registry however the map iterates.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].port != entries[j].port {
			return entries[i].port < entries[j].port
		}
		return entries[i].project < entries[j].project
	})

	served := map[int]bool{}
	candidates := make([]recorded, 0, len(entries))
	for _, e := range entries {
		if served[e.port] {
			// Two registry entries can share a port (a project moved on);
			// only one server can actually be bound there. Dropped before
			// any probing starts, as before.
			continue
		}
		served[e.port] = true
		candidates = append(candidates, e)
	}

	// Probe with a bounded worker group: each stale entry pays its full
	// probeTimeout, and the serial walk made the reply Chrome is already
	// waiting for cost that per dead port. Results land on their candidate's
	// index, so the reply below keeps the port-then-project order however
	// the probes finish.
	pairs := make([]pair, len(candidates))
	usable := make([]bool, len(candidates))
	workers := len(candidates)
	if workers > probeWorkers {
		workers = probeWorkers
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				at := next.Add(1) - 1
				if at >= int64(len(candidates)) {
					return
				}
				pairs[at], usable[at] = probe(candidates[at].port)
			}
		}()
	}
	wg.Wait()

	for i, e := range candidates {
		if !usable[i] {
			continue
		}
		reply.Servers = append(reply.Servers, pairEntry{
			Origin:  fmt.Sprintf("http://127.0.0.1:%d", e.port),
			URL:     pairs[i].url,
			Token:   pairs[i].token,
			Port:    e.port,
			Project: e.project,
		})
	}
	return reply
}

// readMessage reads one framed message from r: four little-endian length
// bytes, then that many bytes of UTF-8 JSON. See the package comment for why
// little-endian is the native order here.
func readMessage(r io.Reader) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(head[:])
	if n > maxMessageBytes {
		return nil, fmt.Errorf("native host: framed length %d is past the %d cap", n, maxMessageBytes)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// writeMessage writes one framed message to out as a single Write: the
// little-endian length and the UTF-8 JSON body, so nothing but the framed
// bytes Chrome's reader expects ever reaches the native-messaging pipe.
func writeMessage(out io.Writer, body []byte) error {
	frame := make([]byte, 4+len(body))
	binary.LittleEndian.PutUint32(frame[:4], uint32(len(body)))
	copy(frame[4:], body)
	_, err := out.Write(frame)
	return err
}
