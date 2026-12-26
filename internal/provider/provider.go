package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/proxy"
)

// streamIdleTimeout bounds how long a streaming response may go with NO data
// before it is aborted. Streaming requests carry no whole-request deadline (see
// streamHTTPClient), so this idle watchdog — reset on every chunk read off the
// wire — is what surfaces a dead connection. It is deliberately generous so a
// slow time-to-first-token doesn't trip it.
const streamIdleTimeout = 120 * time.Second

// streamIdleTimeoutBuffered is the idle budget for endpoints that do NOT stream
// tool-call arguments. Anthropic and OpenAI emit a tool call as a run of small
// deltas, so a working stream is never quiet for long and a tight budget is
// safe. Ollama composes the whole call and emits it in ONE frame when the model
// finishes — measured against a local endpoint: 13.4 seconds of complete
// silence for a 7 KB call, i.e. the wire stays silent for as long as the model
// spends writing the file. Under the tight budget that aborts healthy work on
// exactly the long-file turns that need it most, so these endpoints get a
// budget sized to outlast a large generation rather than a network blip.
const streamIdleTimeoutBuffered = 10 * time.Minute

// idleTimeoutEnv names the environment variable that overrides the built-in
// idle budgets above, for every endpoint. Those budgets are sized for what a
// provider's own wire behaviour makes normal, and that is not the same question
// as what a given machine makes normal: a local model on modest hardware can
// spend longer than streamIdleTimeoutBuffered in prompt evaluation alone — the
// connection silent throughout — and until this existed the only way to finish
// that turn was to rebuild with a larger constant.
const idleTimeoutEnv = "OGCODE_STREAM_IDLE_TIMEOUT"

// timeoutNever removes a bound. It is an enormous real duration rather than a
// flag so that every path carrying a budget keeps working unchanged:
// time.AfterFunc clamps an overflowing deadline to the far future, so the timer
// arms normally and simply never fires, and ResponseHeaderTimeout reads it as a
// deadline it will not reach. Zero could not spell this, because
// newIdleWatchdog reads a non-positive budget as "use the default".
const timeoutNever = time.Duration(math.MaxInt64)

// timeoutFloor guards the bare-seconds spelling accepted by both knobs. "10"
// means ten seconds, but someone who means ten minutes will type exactly that,
// and a ten-second budget aborts even healthy streams. A value under the floor
// is far likelier to be that mistake than an intent, so it is refused and
// reported rather than honoured into a request that can never finish.
const timeoutFloor = 10 * time.Second

// idleTimeoutOverride is the operator's budget, read and parsed once. Zero means
// no usable override, leaving the built-in budgets in force.
var idleTimeoutOverride = sync.OnceValue(func() time.Duration {
	return parseIdleTimeout(os.Getenv(idleTimeoutEnv))
})

// headerTimeoutEnv names the environment variable that overrides how long a
// request may wait for response headers. The built-in budget is generous, but a
// shared gateway that queues for longer still needs to be accommodated without a
// rebuild.
const headerTimeoutEnv = "OGCODE_STREAM_HEADER_TIMEOUT"

// headerTimeoutOverride is the operator's response-header budget, read and
// parsed once. Zero means no usable override, leaving the built-in in force.
var headerTimeoutOverride = sync.OnceValue(func() time.Duration {
	return parseTimeoutOverride(os.Getenv(headerTimeoutEnv), headerTimeoutEnv)
})

// parseIdleTimeout interprets the value of idleTimeoutEnv.
func parseIdleTimeout(raw string) time.Duration {
	return parseTimeoutOverride(raw, idleTimeoutEnv)
}

// parseTimeoutOverride interprets a duration override named by envName. It
// accepts a Go duration ("15m", "900s"), a bare count of seconds ("900"), or
// off/none/never to remove the bound. Anything it cannot use returns 0 — the
// built-in budget then applies, so a typo costs a warning rather than the whole
// stream.
func parseTimeoutOverride(raw, envName string) time.Duration {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return 0
	}
	switch v {
	case "0", "off", "none", "never":
		return timeoutNever
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		// A bare number means seconds — the spelling people reach for first,
		// and the one a unit-less value in any other config would have.
		n, convErr := strconv.ParseInt(v, 10, 64)
		if convErr != nil {
			slog.Warn("ignoring unusable timeout, keeping the built-in budget",
				"env", envName, "value", raw)
			return 0
		}
		if n > int64(math.MaxInt64/time.Second) {
			// Too large to express as a Duration in nanoseconds. Multiplying
			// would silently wrap, so read the obvious intent instead.
			return timeoutNever
		}
		d = time.Duration(n) * time.Second
	}
	if d == 0 {
		// "0s" and "00" reach here rather than the switch above, and mean what
		// the bare "0" there means.
		return timeoutNever
	}
	if d < timeoutFloor {
		slog.Warn("ignoring timeout below the floor, keeping the built-in budget",
			"env", envName, "value", raw, "floor", timeoutFloor)
		return 0
	}
	return d
}

// resolveIdleTimeout picks the budget for one stream: the operator's override
// when they set a usable one, else the budget the endpoint earns on its own
// behaviour. Raising it trades away detection of a genuinely dead connection,
// which is why it is opt-in and never inferred.
func resolveIdleTimeout(builtin time.Duration) time.Duration {
	return pickTimeout(idleTimeoutOverride(), builtin)
}

// pickTimeout resolves one budget against an override. It is split out from the
// resolvers so the choice can be tested without the process-wide env read,
// which sync.OnceValue pins for the life of the process.
func pickTimeout(override, builtin time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	return builtin
}

// resolveHeaderTimeout picks the response-header budget: the operator's
// override when they set a usable one, else the built-in. Raising it lets a
// gateway that queues longer than streamResponseHeaderTimeout answer instead of
// failing the request; the cost is a longer wait before a dead peer is reported.
func resolveHeaderTimeout() time.Duration {
	return pickTimeout(headerTimeoutOverride(), streamResponseHeaderTimeout)
}

// isLocalEndpoint reports whether a base URL points at this machine or the
// local network. Local model servers (Ollama, llama.cpp, LM Studio, vLLM and
// the relays people put in front of them) commonly batch tool calls the way
// Ollama does, and a loopback connection cannot suffer the network failures the
// tight idle budget exists to catch.
func isLocalEndpoint(baseURL string) bool {
	// isCloudURL already recognises loopback and the RFC1918 LAN ranges — reuse
	// it rather than restating that list in a second place.
	if !isCloudURL(baseURL) {
		return true
	}
	// It matches on substrings, so these host forms slip past it.
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	switch host := strings.ToLower(u.Hostname()); host {
	case "::1", "host.docker.internal":
		return true
	default:
		return strings.HasSuffix(host, ".local")
	}
}

// streamMaxLineBytes caps a single SSE line. Providers that do not chunk
// tool-call arguments send an entire call — a whole file's contents, for a write
// — in one `data:` line, and JSON escaping inflates it further. Too small a cap
// makes bufio fail with ErrTooLong part-way through a large response, which the
// agent loop can only report as a stream that ended without finishing.
const streamMaxLineBytes = 16 * 1024 * 1024

// streamResponseHeaderTimeout bounds the wait for response headers, the one
// phase the idle watchdog cannot cover (it only starts once the body exists).
// It is deliberately long: free and shared endpoints queue a request for
// minutes before answering, and that is a slow provider, not a dead connection.
// headerTimeoutEnv overrides it; off/none/never removes the bound, which leaves
// the connection with no liveness check at all before the first byte.
const streamResponseHeaderTimeout = 300 * time.Second

// streamHTTPClient issues streaming requests. It deliberately has no
// Client.Timeout: that deadline covers the whole request including the body
// read, so a generation that legitimately runs long has its connection killed
// mid-stream. Liveness is bounded where it belongs instead — at connect, TLS and
// response-header time here, and by the per-stream idle watchdog once bytes are
// flowing.
var streamHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:             proxy.ProxyFuncFor,
		DialContext:       dialStream,
		ForceAttemptHTTP2: true,
		MaxIdleConns:      100,
		// The default keeps 2 idle connections per host. HTTP/2 hosts multiplex
		// over one and never notice, but an HTTP/1.1 endpoint (local Ollama, a
		// relay, a proxy) serving a burst up to the in-flight ceiling (8 by
		// default) dropped 6 sockets as the burst ended and paid fresh
		// handshakes for the next one. Sized to the ceiling's headroom.
		MaxIdleConnsPerHost: 16,
		// Below the ~60s idle-close observed on local relay endpoints (measured:
		// connections survive 50s idle, are closed by 70s). Pooling a connection
		// for longer than the peer keeps it alive hands dead sockets to new
		// requests; the transport usually retries those, but not reliably enough
		// to be worth the race. The cost is a fresh handshake for requests spaced
		// more than 30s apart.
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: resolveHeaderTimeout(),
		ExpectContinueTimeout: 1 * time.Second,
	},
}

// sendStreamingRequest issues req and, when the local socket refuses to take
// the bytes, retries it once on a fresh connection.
//
// This is the one transport failure where a re-send is unambiguously safe: a
// write the kernel rejected never reached the provider, so there is no work to
// duplicate. It is also one a backoff cannot help — the broken thing is this
// socket, not the path's health — so the retry is immediate. Rebuilding the
// request is what makes it possible at all, since net/http consumes the body on
// the first attempt; the idle pool is dropped first so the retry cannot land on
// another socket the same interceptor is holding.
func sendStreamingRequest(client *http.Client, req *http.Request, rebuild func() (*http.Request, error)) (*http.Response, error) {
	resp, err := client.Do(req)
	if err == nil || !isLocalWriteFailure(err) {
		return resp, err
	}
	slog.Warn("local write rejected, retrying on a fresh connection", "err", err)
	client.CloseIdleConnections()
	retry, rerr := rebuild()
	if rerr != nil {
		return nil, fmt.Errorf("rebuild request after local write failure: %w", rerr)
	}
	return client.Do(retry)
}

// forceIPv4Env names the environment variable that decides whether provider
// streams may use IPv6. It has three positions rather than two: unset leaves
// IPv6 in use with the automatic fallback below armed, a truthy value pins IPv4
// from the start, and an explicit off keeps IPv6 no matter how badly it behaves
// — the escape hatch for a host where IPv4 is the broken half.
const forceIPv4Env = "OGCODE_FORCE_IPV4"

type ipv4Mode int

const (
	// ipv4Auto is the default: IPv6 is used, and repeated IPv6-path failures
	// trip the automatic fallback.
	ipv4Auto ipv4Mode = iota
	// ipv4Always pins provider streams to IPv4 immediately.
	ipv4Always
	// ipv4Never keeps IPv6 and disarms the automatic fallback entirely.
	ipv4Never
)

// ipv4Setting is the operator's stance, read once.
var ipv4Setting = sync.OnceValue(func() ipv4Mode {
	return parseIPv4Mode(os.Getenv(forceIPv4Env))
})

// parseIPv4Mode reads the value of forceIPv4Env. Unrecognised text is treated as
// unset: a typo must not silently disarm a protection the operator was trying
// to turn on.
func parseIPv4Mode(raw string) ipv4Mode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return ipv4Always
	case "0", "false", "no", "off", "never":
		return ipv4Never
	default:
		return ipv4Auto
	}
}

// ipv6FallbackStrikes is how many IPv6-path failures are tolerated before the
// fallback trips. One is a blip — a single rotation, a momentary route loss.
// Two in one process is a pattern, and the second one has already cost the user
// a turn.
const ipv6FallbackStrikes = 2

var (
	ipv6Strikes  atomic.Int32
	ipv6FellBack atomic.Bool
)

// useIPv4 reports whether provider streams should be narrowed to IPv4 right now.
func useIPv4() bool {
	switch ipv4Setting() {
	case ipv4Always:
		return true
	case ipv4Never:
		return false
	}
	return ipv6FellBack.Load()
}

// isIPv6PathFailure reports whether err is the local IPv6 path giving out under
// a connection to an IPv6 peer, as opposed to any other way a stream can die.
//
// The signature is an unreachable-class errno, or a reset, on a socket whose
// REMOTE address is IPv6. The unreachable class is what the kernel reports when
// the route to the peer is gone, and — the case that motivated this — when the
// temporary IPv6 source address the socket was bound to is rotated out from
// under an established connection.
//
// A reset is included because on this class of network it is the same failure
// arriving second-hand: when the temporary source address is withdrawn, the
// carrier NAPT or the edge tears the flow down and the client is handed
// "read: connection reset by peer" from an IPv6 peer instead of an errno of
// its own. A reset is not PROOF of an address-family problem, so it is only a
// strike — the fallback still needs ipv6FallbackStrikes of them, and narrowing
// to IPv4 on a host that has it costs nothing but a new connection.
func isIPv6PathFailure(err error) bool {
	if !errors.Is(err, syscall.EHOSTUNREACH) &&
		!errors.Is(err, syscall.ENETUNREACH) &&
		!errors.Is(err, syscall.ECONNRESET) {
		return false
	}
	var opErr *net.OpError
	if !errors.As(err, &opErr) {
		return false
	}
	addr, ok := opErr.Addr.(*net.TCPAddr)
	if !ok || addr.IP == nil {
		return false
	}
	// To4 returns non-nil for IPv4 and for v4-mapped addresses, both of which
	// travel over the IPv4 path and prove nothing about IPv6.
	return addr.IP.To4() == nil
}

// isLocalWriteFailure reports whether err is the local socket refusing the
// request bytes, rather than the network failing on the way to the peer.
//
// ERANGE ("result too large") is what identifies it. The kernel's own TCP stack
// does not answer a socket write with that errno; a network extension sitting on
// the socket — a VPN TUN, a fake-IP resolver, a content filter — can hand it
// back for a write it will not forward (golang/go#79706 reproduces the class in
// C, so it is not Go's). The op is pinned to write because the same errno means
// something else entirely on a read.
func isLocalWriteFailure(err error) bool {
	if !errors.Is(err, syscall.ERANGE) {
		return false
	}
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "write"
}

// noteIPv6Failure records a stream death that looks like the IPv6 path failing,
// and trips the fallback once they stop looking like coincidence. It is called
// for MID-STREAM failures only: a connect-time failure is already handled by the
// dialer's own Happy Eyeballs, which tries IPv4 on its own, while a connection
// that dies after it was working is exactly what Happy Eyeballs cannot see.
func noteIPv6Failure(err error) {
	if ipv4Setting() != ipv4Auto || ipv6FellBack.Load() || !isIPv6PathFailure(err) {
		return
	}
	strikes := ipv6Strikes.Add(1)
	if strikes < ipv6FallbackStrikes {
		slog.Warn("provider stream died on the IPv6 path", "strikes", strikes, "err", err)
		return
	}
	// Narrowing to IPv4 on a host that has no IPv4 would turn an intermittent
	// failure into a total one. Check before committing to it.
	if !hasGlobalIPv4() {
		slog.Warn("IPv6 path failing repeatedly, but this host has no usable IPv4 address; staying on IPv6",
			"strikes", strikes, "env", forceIPv4Env)
		return
	}
	if ipv6FellBack.CompareAndSwap(false, true) {
		slog.Warn("provider streams falling back to IPv4 after repeated IPv6 failures",
			"strikes", strikes, "until", "process exit", "override", forceIPv4Env+"=off")
	}
}

// hasGlobalIPv4 reports whether this host has an IPv4 address worth dialing
// from — up, not loopback, not link-local.
func hasGlobalIPv4() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipNet.IP.To4()
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		return true
	}
	return false
}

// streamDialer holds the connect-time bounds for provider streams.
var streamDialer = &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}

// dialStream opens the TCP connection for a provider request, narrowing to IPv4
// when the setting or the fallback calls for it. Only the unqualified "tcp" is
// narrowed: a caller that asked for tcp6 explicitly gets what it asked for
// rather than a silent contradiction.
func dialStream(ctx context.Context, network, addr string) (net.Conn, error) {
	if network == "tcp" && useIPv4() {
		network = "tcp4"
	}
	return streamDialer.DialContext(ctx, network, addr)
}

// idleWatchdog aborts a stream that stops producing data. It wraps the response
// body so the timer resets on bytes actually read off the wire, rather than once
// per parsed SSE line: the reader goroutine also spends time blocked handing
// events to the agent loop, and counting that as idle cancels healthy streams
// whenever the consumer is slow — which is exactly what happens on the large
// responses this is meant to protect.
type idleWatchdog struct {
	r       io.Reader
	mu      sync.Mutex
	timer   *time.Timer
	timeout time.Duration
	cancel  context.CancelFunc
	active  time.Time
	stopped bool
	fired   atomic.Bool
}

// newIdleWatchdog arms the watchdog with the caller's idle budget, which varies
// by endpoint — see streamIdleTimeoutBuffered.
func newIdleWatchdog(body io.Reader, cancel context.CancelFunc, timeout time.Duration) *idleWatchdog {
	if timeout <= 0 {
		timeout = streamIdleTimeout
	}
	w := &idleWatchdog{r: body, timeout: timeout, cancel: cancel, active: time.Now()}
	w.timer = time.AfterFunc(timeout, w.expire)
	return w
}

// expire runs on the timer's goroutine. A Read that lands at the expiry
// boundary re-arms the timer via Reset while this is already in flight —
// Reset cannot recall it — so the fire must re-check, under the same mutex,
// whether the stream has gone quiet for the full budget before cancelling.
// Without that guard the timer spuriously cancels a healthy stream that just
// delivered data (cancel is idempotent, so the stream still dies).
func (w *idleWatchdog) expire() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	if time.Since(w.active) < w.timeout {
		return
	}
	w.fired.Store(true)
	w.cancel()
}

func (w *idleWatchdog) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.mu.Lock()
		w.active = time.Now()
		if !w.stopped {
			w.timer.Reset(w.timeout)
		}
		w.mu.Unlock()
	}
	return n, err
}

// Timeout is the idle budget this watchdog was armed with, so a report of the
// abort names the budget that actually applied rather than the default.
func (w *idleWatchdog) Timeout() time.Duration { return w.timeout }

// Fired reports whether the watchdog cancelled the request. It distinguishes "the
// connection went quiet" from "the caller aborted" — both of which surface as
// context.Canceled on the read.
func (w *idleWatchdog) Fired() bool { return w.fired.Load() }

func (w *idleWatchdog) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.stopped {
		w.stopped = true
		w.timer.Stop()
	}
}

// postDoneDrainBudget bounds how long a stream that has already delivered its
// terminator may keep reading. A conforming server ends the response promptly
// after the sentinel, so the drain normally finds EOF at once; this budget is
// for one that sends the sentinel and then holds the connection open.
var postDoneDrainBudget = 2 * time.Second

// postDoneDrainBytes caps what the drain will swallow. A server still writing
// after its own terminator is not ending a stream worth reusing, so the socket
// is better discarded than read indefinitely.
const postDoneDrainBytes = 64 << 10

// drainFinishedStream reads a stream out to its end after the reader has
// already stopped at the protocol's terminator, so the transport can put the
// connection back in the idle pool.
//
// On HTTP/1.1 a response body closed before EOF takes the socket with it:
// net/http cannot know how much of the chunked body went unread, so it drops the
// connection rather than hand a half-read stream to the next request. A reader
// that stops at "data: [DONE]" therefore pays one TCP+TLS handshake per
// completion on every h1.1 endpoint — local model servers, any proxy without
// h2, anything behind a MITM tap (measured: 6 requests opened 6 connections,
// and 1 with this drain). HTTP/2 is unaffected either way, since a finished
// stream never takes the connection with it.
//
// Both ends are bounded, because the terminator is the server's promise and a
// server that breaks it would otherwise park this goroutine, and the request's
// slot with it: past postDoneDrainBudget the request is cancelled, which is
// what unblocks a read waiting on a connection that will never close.
func drainFinishedStream(r io.Reader, cancel context.CancelFunc, budget time.Duration) {
	if budget <= 0 {
		budget = postDoneDrainBudget
	}
	timer := time.AfterFunc(budget, cancel)
	defer timer.Stop()
	_, _ = io.Copy(io.Discard, io.LimitReader(r, postDoneDrainBytes))
}

// describeStreamReadError explains why a stream stopped part-way. Without it a
// failed scan is indistinguishable from a clean end of stream: the reader
// goroutine returns, the event channel closes, and the agent loop can only say
// the connection closed without a finish signal.
func describeStreamReadError(err error, idleFired bool, idleTimeout time.Duration) string {
	switch {
	case errors.Is(err, bufio.ErrTooLong):
		return fmt.Sprintf("stream read failed: provider sent a single SSE line larger than %d MB", streamMaxLineBytes/(1024*1024))
	case idleFired:
		return fmt.Sprintf("stream read failed: no data received for %s, connection appears stalled", idleTimeout)
	case errors.Is(err, context.Canceled):
		return "stream read failed: request cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "stream read failed: request deadline exceeded"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "stream read failed: provider closed the connection mid-response"
	default:
		return "stream read failed: " + err.Error()
	}
}

type StreamEventType string

const (
	EventTextDelta     StreamEventType = "text-delta"
	EventToolCallStart StreamEventType = "tool-call-start"
	EventToolCallDelta StreamEventType = "tool-call-delta"
	EventToolCallEnd   StreamEventType = "tool-call-end"
	// EventReasoningStart opens a thinking block. It carries no content: it
	// marks the boundary between one block and the next, so blocks are stored
	// and replayed separately rather than concatenated.
	EventReasoningStart     StreamEventType = "reasoning-start"
	EventReasoning          StreamEventType = "reasoning"
	EventReasoningSignature StreamEventType = "reasoning-signature"
	// EventReasoningRedacted carries a safety-redacted thinking block. It has
	// no readable text — only an opaque payload that must be round-tripped
	// verbatim as a redacted_thinking block, so it is its own event rather
	// than a signature on an empty reasoning block.
	EventReasoningRedacted StreamEventType = "reasoning-redacted"
	EventFinish            StreamEventType = "finish"
	EventUsage             StreamEventType = "usage"
	EventError             StreamEventType = "error"
	// EventEngine names the engine the gateway reports as having served the
	// completion (the router's X-Ogx-Engine header). It carries no content and
	// is for the caller's own accounting, never for display.
	EventEngine StreamEventType = "engine"
)

// TokenUsage carries per-message token accounting from a provider.
// Fields are non-zero where the provider reports them.
type TokenUsage struct {
	InputTokens      int `json:"inputTokens,omitempty"`
	OutputTokens     int `json:"outputTokens,omitempty"`
	ReasoningTokens  int `json:"reasoningTokens,omitempty"`
	CacheReadTokens  int `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int `json:"cacheWriteTokens,omitempty"`
}

type StreamEvent struct {
	Type         StreamEventType `json:"type"`
	Text         string          `json:"text,omitempty"`
	Engine       string          `json:"engine,omitempty"`
	Signature    string          `json:"signature,omitempty"`
	RedactedData string          `json:"redactedData,omitempty"`
	ToolCallID   string          `json:"toolCallId,omitempty"`
	ToolName     string          `json:"toolName,omitempty"`
	ToolInput    json.RawMessage `json:"toolInput,omitempty"`
	// ToolExtra is an opaque, per-tool-call payload the host attached to a
	// tool call and requires replayed verbatim when that call is resent from
	// history — Gemini's extra_content (its thought_signature). Captured only
	// for a host that needs it; see openai_tool_extra.go.
	ToolExtra    json.RawMessage `json:"toolExtra,omitempty"`
	FinishReason *string         `json:"finishReason,omitempty"`
	Usage        *TokenUsage     `json:"usage,omitempty"`
	Error        string          `json:"error,omitempty"`
	// Err is the Go error behind Error, carried in-process so a consumer can
	// match on the error's identity (errors.Is/As, down to the kernel errno)
	// instead of on its rendered text. Nil when the failure arrived as a
	// message from the provider rather than as a Go error. Never serialized:
	// the stream reader and the agent loop share a process, and the string is
	// what crosses any boundary beyond it.
	Err error `json:"-"`
}

type ContentPart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// MessageImage is an image attached to a message, carried provider-neutrally.
// Data is base64-encoded image bytes; MediaType is e.g. "image/jpeg".
type MessageImage struct {
	MediaType string `json:"mediaType"`
	Data      string `json:"data"`
}

// MessageAudio is an audio clip attached to a message, carried
// provider-neutrally — the native-audio counterpart of MessageImage. Data is
// base64-encoded audio bytes; Format is the container the endpoint names in
// its input_audio part ("wav", "mp3", "opus", ...). MediaType is the MIME
// type ("audio/wav") for hosts that key on it.
type MessageAudio struct {
	MediaType string `json:"mediaType"`
	Format    string `json:"format"`
	Data      string `json:"data"`
}

type ModelMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content,omitempty"`
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Name       string          `json:"name,omitempty"`
	// Images carries image attachments for a tool-result message. Providers
	// render these per their API: Anthropic embeds them in the tool_result
	// content block; OpenAI-family inject a follow-up user message.
	Images []MessageImage `json:"images,omitempty"`
	// Audio carries native audio attachments on a plain (non-tool) message:
	// the analyze_audio native engine hands one clip to a multimodal model
	// that hears it. Like Images, providers render it per their API — the
	// OpenAI-family emits input_audio parts; a provider with no audio input
	// (Anthropic) must refuse rather than silently drop the recording.
	Audio []MessageAudio `json:"audio,omitempty"`
	// ReasoningParts carries thinking/reasoning blocks from a previous assistant
	// turn. Anthropic requires these to be forwarded back as "thinking" content
	// blocks with their signatures intact; OpenAI-family providers ignore this
	// field.
	ReasoningParts []ReasoningPart `json:"reasoningParts,omitempty"`
	// ReasoningText is the plain text of the reasoning the model produced for
	// this assistant message, for the OpenAI-compatible hosts that take it back
	// unsigned — DeepSeek's reasoning_content, Ollama's reasoning. The agent loop
	// fills it only for a provider that sends it (see ReasoningEchoer).
	ReasoningText string `json:"reasoningText,omitempty"`
}

// ReasoningPart represents a thinking/reasoning block from a model's response.
// Anthropic models return these with a cryptographic signature that must be
// forwarded back unchanged on subsequent turns.
type ReasoningPart struct {
	Text      string `json:"text"`
	Signature string `json:"signature,omitempty"`
	// RedactedData is the opaque payload of a redacted_thinking block. When
	// set, the block carries no readable text and must be re-sent as a
	// redacted_thinking block rather than a thinking block.
	RedactedData string `json:"redactedData,omitempty"`
}

type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type StreamRequest struct {
	Model       string           `json:"model"`
	System      []string         `json:"system"`
	Messages    []ModelMessage   `json:"messages"`
	Tools       []ToolDefinition `json:"tools"`
	Temperature float64          `json:"temperature,omitempty"`
	MaxTokens   int              `json:"maxTokens,omitempty"`
	// Thinking asks for the model's reasoning mode, where the provider and the
	// model support one. The agent loop's main request sets it, and the
	// turn-end scribes (turn summary, turn memory) set it so they can carry
	// the session's effort; the short utility calls — titles, compaction, the
	// auto-mode risk gate — leave it off, because none of them is the kind of
	// work reasoning improves.
	//
	// Leaving it off does NOT mean no reasoning happens: a reasoning model may
	// emit its chain of thought anyway, into the same output budget, before it
	// writes an answer. A utility call must therefore size MaxTokens for the
	// thinking plus the answer, or it gets empty content and finish=length. (The
	// auto-mode risk gate was sent 8 tokens on this assumption and silently
	// failed to judge any command; see riskLLMMaxTokens.)
	Thinking bool `json:"thinking,omitempty"`
	// Effort is the reasoning effort to ask for, in ogcode's vocabulary (see
	// effort.go), or "" for the model's default. With Thinking the agent loop
	// and the turn-end scribes set it from the session's choice, after checking
	// the model that serves the request takes the level (ResolveEffort).
	// EffortNone is the exception: it may ride without
	// Thinking, where a caller must state that the request carries no reasoning
	// at all — leaving the field off does not say that, and an endpoint that
	// reasons anyway spends a budget sized for the answer. Each provider
	// translates it into its own field and drops a level the model would reject.
	Effort string `json:"effort,omitempty"`
	// JSONResponse asks the provider to constrain the model to a single JSON
	// object (OpenAI-style response_format:{type:"json_object"}). Only a utility
	// caller that parses the reply as JSON sets it — the turn-summary synthesis,
	// whose prompt demands {"summary","briefing"}. It is sent only to hosts known
	// to accept it (OpenAIProvider.sendsJSONResponseFormat); others ignore the
	// field and lean on the prompt plus a tolerant parser. The prompt must still
	// name JSON, since OpenAI rejects the mode unless a message mentions it.
	JSONResponse bool `json:"jsonResponse,omitempty"`
	// StepMechanical marks this request as a mechanical continuation — the
	// previous step of the turn produced tool calls and no final text, so the
	// model already spent its plan and this step only carries the results
	// forward. Only the agent loop sets it. Where a model with no session
	// effort would otherwise run at its endpoint default (flash-class models
	// reason deeply by default), applyEffort holds a mechanical step to the
	// lightest level the model takes.
	StepMechanical bool `json:"stepMechanical,omitempty"`
	// CacheKey identifies the conversation this request belongs to, for
	// providers whose prompt cache is shared across machines and needs a routing
	// hint to land a session's requests on the node holding its prefix. Only the
	// agent loop sets it (to the session id); a provider that has no use for it
	// ignores it. It is a routing hint, never an identity — it must not carry
	// anything about the user.
	CacheKey string `json:"cacheKey,omitempty"`
	// Guidance is text the user sent mid-turn, already formatted and labelled by
	// the caller. It is carried beside Messages rather than folded into them
	// because the best place to put it differs by provider, and the wrong place
	// is expensive: the caller's fallback appends it to the turn's FIRST user
	// message, which is the earliest possible byte to change and therefore
	// discards the whole turn's cached history on the step right after the user
	// steers — the step they are waiting on.
	//
	// A provider that implements GuidancePlacer positions this itself and the
	// caller leaves Messages alone. Everyone else ignores the field and the
	// caller folds the same text into Messages as before.
	Guidance string `json:"guidance,omitempty"`
	// Notices is board traffic pushed into this step — a peer's report, a
	// collision warning — already rendered and labelled by the caller. It rides
	// beside Messages for the same reason Guidance does, and lands after it: the
	// guidance is the user steering, the notices are what arrived since. A
	// provider that places guidance places these too; everyone else gets them
	// appended at the tail of the conversation by the caller.
	Notices string `json:"notices,omitempty"`
	// Task names the kind of work this request is for — the main turn, an
	// index pass, intent matching, a memory summary — so a router in front of
	// the provider can send it to a model suited to that kind. It travels in
	// the X-Client-Task header, never in the body, so it changes nothing about
	// the prompt or its cache. The agent loop derives it from the agent name;
	// the utility calls set it themselves.
	Task Task `json:"-"`
	// Complexity is the spawning agent's prediction of how hard the task this
	// request carries is — easy, medium or hard. It applies to a child agent's
	// own turns (a teammate, a task sub-agent), which is where the class was
	// declared at spawn time; a user's turn has none. It travels in the
	// X-Client-Complexity header, never in the body, so it changes nothing
	// about the prompt or its cache.
	Complexity Complexity `json:"-"`
	// Workload is the spawning agent's prediction of what the task this request
	// carries mostly does — reads and searches, or edits and creates files. Like
	// Complexity it applies to a child agent's own turns, where the class was
	// declared at spawn time; a user's turn has none. It travels in the
	// X-Client-Workload header, never in the body, so it changes nothing about
	// the prompt or its cache.
	Workload Workload `json:"-"`
}

// GuidancePlacer is implemented by providers that position
// StreamRequest.Guidance themselves, at the end of the conversation where it
// costs no cached prefix. The caller checks for it before falling back to
// mutating the message history.
type GuidancePlacer interface {
	// PlacesGuidance reports whether this provider consumes
	// StreamRequest.Guidance.
	PlacesGuidance() bool
}

// PlacesGuidance reports whether p positions guidance itself.
func PlacesGuidance(p Provider) bool {
	gp, ok := p.(GuidancePlacer)
	return ok && gp.PlacesGuidance()
}

// ReasoningEchoer is implemented by providers whose endpoint takes each
// assistant message's own reasoning back as plain text, from
// ModelMessage.ReasoningText.
type ReasoningEchoer interface {
	// EchoesReasoning reports whether StreamChat sends ReasoningText.
	EchoesReasoning() bool
}

// EchoesReasoning reports whether p sends an assistant message's reasoning
// back. The caller fills ModelMessage.ReasoningText only then, so text a
// provider would drop is neither carried nor counted toward the request's size.
func EchoesReasoning(p Provider) bool {
	re, ok := p.(ReasoningEchoer)
	return ok && re.EchoesReasoning()
}

// ToolExtraEchoer is implemented by providers whose endpoint attaches an opaque
// payload to each tool call of an assistant message and requires that exact
// payload back when the message is replayed from history.
type ToolExtraEchoer interface {
	// EchoesToolExtra reports whether StreamChat resends each tool call's extra.
	EchoesToolExtra() bool
}

// EchoesToolExtra reports whether p needs an assistant tool call's own payload
// replayed. The stream reader captures it only then, so an opaque blob a
// provider would ignore is neither carried nor stored.
func EchoesToolExtra(p Provider) bool {
	te, ok := p.(ToolExtraEchoer)
	return ok && te.EchoesToolExtra()
}

type ModelInfo struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	ProviderID      string  `json:"providerId"`
	Default         bool    `json:"default"`
	ActiveByDefault bool    `json:"activeByDefault"`
	InputPricePerM  float64 `json:"inputPricePerM"`
	OutputPricePerM float64 `json:"outputPricePerM"`
	// CacheReadPricePerM / CacheWritePricePerM are the endpoint's own cached-
	// input prices in USD per 1M tokens (0 = not published, the biller then
	// derives them from the input price).
	CacheReadPricePerM  float64 `json:"cacheReadPricePerM,omitempty"`
	CacheWritePricePerM float64 `json:"cacheWritePricePerM,omitempty"`
	SupportsImages      bool    `json:"supportsImages"`
	// SupportsAudio reports whether the model accepts native audio input
	// (an input_audio part) — its own flag, disjoint from SupportsImages: a
	// vision model is not thereby an audio model, and a transcription model
	// (see Transcriber) never sets it, because it is not a chat model.
	SupportsAudio bool `json:"supportsAudio,omitempty"`
	// Long-context tier: rates applying to a whole request whose prompt reaches
	// LongContextThreshold tokens (the first long-billed size). 0 = not
	// published (the short-context rate stands); threshold 0 = no tier.
	// See ModelPrice.Cost.
	LongContextThreshold    int     `json:"longContextThreshold,omitempty"`
	InputPricePerMLong      float64 `json:"inputPricePerMLong,omitempty"`
	OutputPricePerMLong     float64 `json:"outputPricePerMLong,omitempty"`
	CacheReadPricePerMLong  float64 `json:"cacheReadPricePerMLong,omitempty"`
	CacheWritePricePerMLong float64 `json:"cacheWritePricePerMLong,omitempty"`
	// ContextWindow is the model's total context length in tokens (0 = unknown).
	// Used to size the compaction trigger; when 0 the loop falls back to a fixed
	// byte-size heuristic.
	ContextWindow int `json:"contextWindow,omitempty"`
	// MaxOutputTokens is the most output the model will produce in one response
	// (0 = unknown, leave the request's limit to the provider's own default).
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
	// Collection is an optional grouping label for dynamically-fetched models
	// from OpenAI-compatible providers (e.g. "DeepSeek", "Gemini") so the UI can
	// group them instead of collapsing everything under the OpenAI provider id.
	Collection string `json:"collection,omitempty"`
	// Efforts and DefaultEffort are the reasoning levels the serving host itself
	// reports for the model, lowest first, in ogcode's vocabulary — Ollama's
	// /api/show thinking metadata, OpenRouter's reasoning object. Empty when the
	// host reports none; the catalogue answers then (see EffortSpecifier).
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
}

type Provider interface {
	ID() string
	Models() []ModelInfo
	StreamChat(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error)
}

// CatalogRefresher is implemented by providers whose model catalogue is fetched
// from their endpoint rather than compiled in. RefreshCatalog performs that
// fetch and installs the result as the provider's cached catalogue, returning
// the models so the caller can persist them. It is the ONLY path that reaches
// the network for models — Models() is a pure read, so a refresh can run in the
// background without blocking anyone reading the picker.
//
// A nil return means there was no live catalogue to install (the fetch failed,
// or this provider serves a compiled-in list); the caller persists nothing and
// the provider keeps whatever it already had.
type CatalogRefresher interface {
	RefreshCatalog(ctx context.Context) []ModelInfo
}

// CatalogDirectRefresher is implemented by a provider whose live listing can
// be fetched even where RefreshCatalog declines it. The openai slot skips a
// loopback base URL to keep a local mock or proxy off the network, but a
// loopback endpoint can be a recorder proxy in front of a cloud one (the
// benchmark's wire proxy) — and the listing is where the endpoint's own facts,
// the context window above all, come from. A caller that has decided a fetch
// is worthwhile asks through this instead of re-implementing the wire shape.
type CatalogDirectRefresher interface {
	RefreshCatalogDirect(ctx context.Context) []ModelInfo
}

// CatalogSetter is implemented by providers whose in-memory catalogue can be
// seeded from a persisted copy, so the picker is populated on startup before the
// first background refresh completes. SeedCatalog is a pure in-memory write and
// never touches the network.
type CatalogSetter interface {
	SetCatalog(models []ModelInfo)
}

// CustomModelInfo is what the user told us about a model no catalogue knows.
// Zero values mean "not configured" and fall back to catalogue/provider facts:
// a window, output ceiling or price of 0 invents nothing, and SupportsImages
// can only ever force image support ON (a bool cannot tell "no" from
// "unconfigured", and a catalogue fact outranks silence).
type CustomModelInfo struct {
	ProviderID      string
	ContextWindow   int
	MaxOutputTokens int
	InputPricePerM  float64
	OutputPricePerM float64
	// Absolute per-million cache-token prices the user records by hand — the
	// gateway's published cache rate on a self-metered plan, for instance. A
	// positive figure wins over the listing's and the catalogue's; 0 means
	// "not configured" and falls back as today.
	CacheReadPricePerM  float64
	CacheWritePricePerM float64
	SupportsImages      bool
	// SupportsAudio can only ever force audio support ON, the same rule as
	// SupportsImages: a bool cannot tell "no" from "unconfigured".
	SupportsAudio bool
	// Efforts is the user-set reasoning ladder in ogcode vocabulary, lowest
	// first. When non-empty it wins over every host/catalogue ladder for the
	// model, so a custom endpoint whose host ogcode does not know still gets a
	// picker — the user is asserting what the endpoint takes.
	Efforts []string
	// DefaultEffort is the level shown before the user chooses.
	DefaultEffort string
	// EffortField names which request field carries the level:
	// "reasoning_effort" (or empty), "thinking", "enable_thinking" or
	// "reasoning" (OpenRouter object).
	EffortField string
}

type Registry struct {
	mu           sync.RWMutex // protects providers
	providers    map[string]Provider
	customModels map[string]CustomModelInfo // modelID -> the user's own definition
	overrides    map[string]CustomModelInfo // overrideKey(id, provider) -> the user's facts about a listed model
	// configuredWindows holds context windows declared in config (ogcode.json
	// "models" block), keyed by model id. Like a user-configured window they
	// are authoritative and outrank the catalogue and the serving host's
	// listing; they live apart from overrides so a declaration cannot wipe
	// a user's other per-model facts.
	configuredWindows map[string]int
	customMu          sync.RWMutex // protects customModels, overrides and configuredWindows

	// sttVerdicts is the definitive transcription-endpoint cache:
	// transcriptionKey(providerID, model) -> the endpoint serves that
	// transcription model. A definitive "not ok" excludes the id from
	// TranscriptionModelsOn until ReplaceProviders swaps the endpoint set
	// (see transcription.go).
	sttMu       sync.RWMutex
	sttVerdicts map[string]bool
}

func NewRegistry() *Registry {
	return &Registry{
		providers:         make(map[string]Provider),
		customModels:      make(map[string]CustomModelInfo),
		overrides:         make(map[string]CustomModelInfo),
		configuredWindows: make(map[string]int),
		sttVerdicts:       make(map[string]bool),
	}
}

func (r *Registry) Register(p Provider) {
	r.mu.Lock()
	r.providers[p.ID()] = p
	r.mu.Unlock()
}

func (r *Registry) Get(id string) Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.providers[id]
}

func (r *Registry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var ids []string
	for id := range r.providers {
		ids = append(ids, id)
	}
	return ids
}

// snapshot returns the registered providers as a slice under a read lock, so
// callers can iterate and call Models() (which may hit the network) without
// holding the registry lock or racing with ReplaceProviders.
func (r *Registry) snapshot() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ps := make([]Provider, 0, len(r.providers))
	for _, p := range r.providers {
		ps = append(ps, p)
	}
	return ps
}

// providerRank returns a provider id's seat in ProviderPriority, or
// len(ProviderPriority) for an id the list does not name. The tail rank keeps
// an unlisted provider last while still giving it a stable position, which is
// what makes orderedSnapshot total: every provider sorts by (rank, id).
func providerRank(id string) int {
	for i, pid := range ProviderPriority {
		if pid == id {
			return i
		}
	}
	return len(ProviderPriority)
}

// orderedSnapshot returns the registered providers in a deterministic order:
// ProviderPriority first, then provider id alphabetically. Every path that must
// pick ONE provider among several that serve the same model id walks this
// rather than snapshot(), whose map iteration order is random — the source of
// the bug where a model served by both a metered OGX plan and an out-of-credit
// third-party endpoint resolved to either one run to run.
func (r *Registry) orderedSnapshot() []Provider {
	ps := r.snapshot()
	sort.Slice(ps, func(i, j int) bool {
		ri, rj := providerRank(ps[i].ID()), providerRank(ps[j].ID())
		if ri != rj {
			return ri < rj
		}
		return ps[i].ID() < ps[j].ID()
	})
	return ps
}

// lookupModel finds the provider that serves modelID, preferring an entry the
// provider marks ActiveByDefault. ActiveByDefault is the provider's own
// statement that this model is the one a user gets by default (OGX marks every
// catalogue model so), so it outranks ProviderPriority: the list is a default
// for a session with no model at all, while this is a choice about this model.
// Without the preference, "openai" (Z.ai among its collections) would outrank
// "ogx" and route a plan model to an out-of-credit endpoint. Returns false when
// no provider lists the model.
func (r *Registry) lookupModel(modelID string) (Provider, ModelInfo, bool) {
	if modelID == "" {
		return nil, ModelInfo{}, false
	}
	var first Provider
	var firstModel ModelInfo
	found := false
	for _, p := range r.orderedSnapshot() {
		for _, m := range p.Models() {
			if m.ID != modelID {
				continue
			}
			if m.ActiveByDefault {
				return p, m, true
			}
			if !found {
				first, firstModel, found = p, m, true
			}
		}
	}
	return first, firstModel, found
}

func (r *Registry) ListModels() []ModelInfo {
	var models []ModelInfo
	for _, p := range r.orderedSnapshot() {
		models = append(models, p.Models()...)
	}
	return models
}

// localRunner is implemented by a provider that can run a model on this
// machine (a local Ollama instance), where the window a request gets is the
// instance's num_ctx — set by free memory or OLLAMA_CONTEXT_LENGTH — and image
// input depends on the build that was pulled, not on the model's published
// facts.
type localRunner interface {
	RunsLocally(modelID string) bool
}

// runsLocally reports whether modelID runs on this machine: its custom routing
// or, failing that, the provider that lists it says so.
func (r *Registry) runsLocally(modelID string) bool {
	r.customMu.RLock()
	info, custom := r.customModels[modelID]
	r.customMu.RUnlock()
	var p Provider
	if custom {
		p = r.Get(info.ProviderID)
	} else {
		p, _, _ = r.lookupModel(modelID)
	}
	lr, ok := p.(localRunner)
	return ok && lr.RunsLocally(modelID)
}

// CatalogModel returns the built-in catalogue's entry for modelID where the
// catalogue speaks for it — everywhere but a model running on this machine,
// whose window and image support are the runtime's, found from its listing
// or a learned overflow rather than by reading the model's datasheet.
func (r *Registry) CatalogModel(modelID string) (CatalogModel, bool) {
	if r.runsLocally(modelID) {
		return CatalogModel{}, false
	}
	return LookupCatalogModel(modelID)
}

// ModelSupportsImages reports whether the given model accepts image input. A
// user who told us a model takes images is believed outright — the flag decides
// whether images are sent at all — then the built-in catalogue for any model it
// knows, whichever provider serves it (see CatalogModel); failing that the
// serving provider's own listing does. Unknown models default to false.
func (r *Registry) ModelSupportsImages(modelID string) bool {
	if info, ok := r.userModelInfo(modelID); ok && info.SupportsImages {
		return true
	}
	if cm, ok := r.CatalogModel(modelID); ok {
		return cm.SupportsImages
	}
	_, m, ok := r.lookupModel(modelID)
	return ok && m.SupportsImages
}

// ModelSupportsAudio reports whether the given model accepts native audio
// input (an input_audio part). The precedence mirrors ModelSupportsImages:
// a user force-ON wins, then the catalogue, then the serving provider's
// listing; unknown models default to false. No name-hint promotion — the
// listing answers only from a catalogue fact or a gateway audio modality
// (see Models()).
func (r *Registry) ModelSupportsAudio(modelID string) bool {
	if info, ok := r.userModelInfo(modelID); ok && info.SupportsAudio {
		return true
	}
	if cm, ok := r.CatalogModel(modelID); ok {
		return cm.SupportsAudio
	}
	if _, m, ok := r.lookupModel(modelID); ok && m.SupportsAudio {
		return true
	}
	return false
}

// listedAudioSupport reports whether providerID's own listing asserts audio
// support for modelID, and whether the provider lists the model at all. A
// listing is the provider's statement about its own endpoint, so it answers
// for that provider only — it never stands in for another's.
func (r *Registry) listedAudioSupport(providerID, modelID string) (supports, listed bool) {
	p := r.Get(providerID)
	if p == nil {
		return false, false
	}
	for _, m := range p.Models() {
		if m.ID == modelID {
			return m.SupportsAudio, true
		}
	}
	return false, false
}

// ModelSupportsAudioOn reports audio support for modelID AS SERVED BY
// providerID. The user force-ON answers first; a named provider that lists the
// model answers from its own listing's positive; otherwise the catalogue
// answers. The providerless call (providerID == "") keeps the any-provider
// behaviour of ModelSupportsAudio.
func (r *Registry) ModelSupportsAudioOn(providerID, modelID string) bool {
	if info, ok := r.userModelInfo(modelID); ok && info.SupportsAudio {
		return true
	}
	if supports, _ := r.listedAudioSupport(providerID, modelID); supports {
		return true
	}
	if providerID != "" {
		if cm, ok := r.CatalogModel(modelID); ok {
			return cm.SupportsAudio
		}
		return false
	}
	return r.ModelSupportsAudio(modelID)
}

// Audio support ranks — how strongly the registry believes a model accepts
// native audio, strongest evidence first. Rank 0 is "does not support" per
// the ModelSupportsAudioOn resolution, so AudioSupportRank(p, m) > 0 agrees
// with ModelSupportsAudioOn(p, m) (the tests pin the agreement).
const (
	AudioRankUnsupported = 0 // does not support audio (as served by the provider)
	AudioRankCatalogue   = 1 // supports via the catalogue or the provider's listing
	AudioRankUserForceOn = 2 // the user force-enabled audio for this model
)

// AudioSupportRank returns the evidence rank for modelID's native audio
// support AS SERVED BY providerID (see the AudioRank* constants). The ladder
// mirrors ModelSupportsAudioOn rung for rung — user force-ON, then
// listing/catalogue — with the providerless call keeping
// ModelSupportsAudio's catalogue-authoritative shape. The native engine pick
// walks RankedAudioModels instead of taking the first model any rung merely
// tolerates.
func (r *Registry) AudioSupportRank(providerID, modelID string) int {
	if r == nil || modelID == "" {
		return AudioRankUnsupported
	}
	if info, ok := r.userModelInfo(modelID); ok && info.SupportsAudio {
		return AudioRankUserForceOn
	}
	if providerID != "" {
		if supports, _ := r.listedAudioSupport(providerID, modelID); supports {
			return AudioRankCatalogue
		}
		if cm, ok := r.CatalogModel(modelID); ok {
			if cm.SupportsAudio {
				return AudioRankCatalogue
			}
			return AudioRankUnsupported
		}
		return AudioRankUnsupported
	}
	if cm, ok := r.CatalogModel(modelID); ok {
		if cm.SupportsAudio {
			return AudioRankCatalogue
		}
		return AudioRankUnsupported
	}
	if _, m, ok := r.lookupModel(modelID); ok && m.SupportsAudio {
		return AudioRankCatalogue
	}
	return AudioRankUnsupported
}

// AudioModelCandidate is one (provider, model) pair that accepts native
// audio, with the evidence rank behind it (see AudioSupportRank).
type AudioModelCandidate struct {
	ModelID    string
	ProviderID string
	Rank       int
}

// RankedAudioModels returns every listed (provider, model) pair whose
// native-audio rank is above unsupported, strongest evidence first: rank
// descending, then provider priority (orderedSnapshot order), then model
// id — fully deterministic, so the native pick is the same every run. Only
// models a provider actually lists appear; a custom model nobody lists has
// no (provider, model) pair to rank here.
func (r *Registry) RankedAudioModels() []AudioModelCandidate {
	if r == nil {
		return nil
	}
	ordered := r.orderedSnapshot()
	seat := make(map[string]int, len(ordered))
	for i, p := range ordered {
		seat[p.ID()] = i
	}
	seen := make(map[string]bool)
	var out []AudioModelCandidate
	for _, p := range ordered {
		for _, m := range p.Models() {
			key := overrideKey(m.ID, p.ID())
			if seen[key] {
				continue // a listing repeating an id ranks it once
			}
			seen[key] = true
			if rank := r.AudioSupportRank(p.ID(), m.ID); rank > AudioRankUnsupported {
				out = append(out, AudioModelCandidate{ModelID: m.ID, ProviderID: p.ID(), Rank: rank})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank > out[j].Rank
		}
		if si, sj := seat[out[i].ProviderID], seat[out[j].ProviderID]; si != sj {
			return si < sj
		}
		return out[i].ModelID < out[j].ModelID
	})
	return out
}

// ModelSupportsImagesOn reports image support for modelID AS SERVED BY
// providerID. It differs from ModelSupportsImages only for xAI: xAI's own
// listing is authoritative there (prompt_image_token_price > 0 / the
// catalogue's grok rows), so a text-only Grok served by xAI never reports
// vision even though the id-based name hint matches "grok-4". A user
// force-ON still wins, and a listed false on xAI outranks the catalogue's
// true for a variant the catalogue has not split out.
func (r *Registry) ModelSupportsImagesOn(providerID, modelID string) bool {
	if info, ok := r.userModelInfo(modelID); ok && info.SupportsImages {
		return true
	}
	if p := r.Get(providerID); p != nil {
		if op, ok := p.(*OpenAIProvider); ok && op.effortHost() == hostXAI {
			if cm, ok := r.CatalogModel(modelID); ok && isCataloguedTextOnlyGrok(cm) {
				return false
			}
			for _, m := range p.Models() {
				if m.ID == modelID {
					return m.SupportsImages
				}
			}
		}
	}
	return r.ModelSupportsImages(modelID)
}

// isCataloguedTextOnlyGrok reports whether a catalogue row is a Grok recorded
// text-only (SupportsImages false with a priced row). CatalogModel rows for
// models the catalogue has never priced also carry false, so the grok prefix
// is what makes the row a deliberate text-only record rather than silence.
func isCataloguedTextOnlyGrok(cm CatalogModel) bool {
	if cm.SupportsImages {
		return false
	}
	norm := normalizeModelID(cm.ID)
	return strings.HasPrefix(norm, "grok-") && (cm.InputPricePerM > 0 || cm.OutputPricePerM > 0)
}

// ContextWindow returns the most a request to the model can hold, in tokens,
// or 0 when unknown. Four sources know it: a window declared in ogcode.json's
// "models" block (SetConfiguredContextWindow), the window the user configured
// for the model (one they added by hand or a built-in/fetched row they edited),
// the built-in catalogue, under any id a host gives the model — including one
// a user added by hand that no provider lists — and the serving host's own
// listing (OpenRouter's context_length, Ollama Cloud's /api/show).
//
// A declared or configured window is authoritative and returned as given:
// either is a human correcting a claim, and listings are frequently heuristic
// (OpenRouter's 1M for a 200K model, a host serving 512K of a 1M first-party
// model), so letting one silently cap the edit would make raising it do
// nothing. Only when neither is set do the catalogue and the listing answer,
// smaller winning.
// A model running on this machine gets only its listing's figure (see
// CatalogModel). A window that still does not fit the host self-corrects from
// observation — agent.EffectiveContextWindow caps with a learned capability.
// Callers treat 0 as "fall back to a size heuristic".
func (r *Registry) ContextWindow(modelID string) int {
	r.customMu.RLock()
	declared := r.configuredWindows[modelID]
	r.customMu.RUnlock()
	if declared > 0 {
		return declared
	}
	if info, ok := r.userModelInfo(modelID); ok && info.ContextWindow > 0 {
		return info.ContextWindow
	}
	window := 0
	if cm, ok := r.CatalogModel(modelID); ok {
		window = cm.ContextWindow
	}
	if _, m, ok := r.lookupModel(modelID); ok && m.ContextWindow > 0 && (window <= 0 || m.ContextWindow < window) {
		window = m.ContextWindow
	}
	return window
}

// MaxOutputTokens returns the model's output ceiling in tokens, or 0 when
// unknown. Callers treat 0 as "send no explicit limit and let the provider
// apply its own default" — overstating a ceiling makes every request fail, so
// unknown must never be guessed upward.
//
// What the user configured for the model wins when set.
func (r *Registry) MaxOutputTokens(modelID string) int {
	if info, ok := r.userModelInfo(modelID); ok && info.MaxOutputTokens > 0 {
		return info.MaxOutputTokens
	}
	_, m, ok := r.lookupModel(modelID)
	if !ok {
		return 0
	}
	return m.MaxOutputTokens
}

// RegisterCustomModel marks modelID as a user-added model on providerID, with
// nothing else configured about it — the shape every caller predating
// CustomModelInfo uses.
func (r *Registry) RegisterCustomModel(modelID, providerID string) {
	r.RegisterCustomModelInfo(modelID, CustomModelInfo{ProviderID: providerID})
}

// SetConfiguredContextWindow records an explicit context window declared for
// modelID in config (ogcode.json "models"). A positive window is authoritative
// — it outranks the catalogue and any host listing, exactly like a window the
// user set in Settings -> Models — while 0 clears the declaration. It is kept
// apart from the user's stored preference so a config declaration never
// overwrites their other per-model facts.
func (r *Registry) SetConfiguredContextWindow(modelID string, window int) {
	r.customMu.Lock()
	if window <= 0 {
		delete(r.configuredWindows, modelID)
	} else {
		r.configuredWindows[modelID] = window
	}
	r.customMu.Unlock()
}

// RegisterCustomModelInfo records a user-added model and what the user told us
// about it. A registration replaces the whole record: the caller sends the full
// preference, so a field the user cleared must not survive a stale value.
func (r *Registry) RegisterCustomModelInfo(modelID string, info CustomModelInfo) {
	r.customMu.Lock()
	r.customModels[modelID] = info
	r.customMu.Unlock()
	setUserEffort(modelID, info)
}

// CustomModel returns what the user configured for a custom model, and false
// when modelID is not one.
func (r *Registry) CustomModel(modelID string) (CustomModelInfo, bool) {
	r.customMu.RLock()
	defer r.customMu.RUnlock()
	info, ok := r.customModels[modelID]
	return info, ok
}

func (r *Registry) UnregisterCustomModel(modelID string) {
	r.customMu.Lock()
	delete(r.customModels, modelID)
	r.customMu.Unlock()
	setUserEffort(modelID, CustomModelInfo{})
}

// overrideKey keys an override by the model id AND the provider its preference
// row was edited on. The id alone is not unique: the same model is served by
// ogx, a vendor slot and a cloud endpoint, each with its own prices, and the
// preference rows are keyed (id, provider_id) the same way — an edit on one
// slot must not stand for, or wipe, another's.
func overrideKey(modelID, providerID string) string {
	return modelID + "\x00" + providerID
}

// SetModelOverride records what the user configured about a model a catalogue
// or a provider already lists — its window, output ceiling, prices, image
// support — and leaves the model itself alone. Unlike RegisterCustomModelInfo
// it does not make the model custom: routing, the catalogue's name and the
// provider's listing keep answering exactly as they did, and a field left at
// zero falls back to them. The record is keyed by the provider the row was
// edited on as well as the id (see overrideKey). A record that configures
// nothing is no override at all, so clearing every field clears the entry.
func (r *Registry) SetModelOverride(modelID string, info CustomModelInfo) {
	r.customMu.Lock()
	defer r.customMu.Unlock()
	key := overrideKey(modelID, info.ProviderID)
	if info.ContextWindow <= 0 && info.MaxOutputTokens <= 0 &&
		info.InputPricePerM <= 0 && info.OutputPricePerM <= 0 &&
		info.CacheReadPricePerM <= 0 && info.CacheWritePricePerM <= 0 && !info.SupportsImages && !info.SupportsAudio && len(info.Efforts) == 0 {
		delete(r.overrides, key)
		setUserEffort(key, CustomModelInfo{})
		return
	}
	r.overrides[key] = info
	setUserEffort(key, info)
}

// ModelOverride returns what the user configured about a listed model on a
// provider, and false when they configured nothing there.
func (r *Registry) ModelOverride(modelID, providerID string) (CustomModelInfo, bool) {
	r.customMu.RLock()
	defer r.customMu.RUnlock()
	info, ok := r.overrides[overrideKey(modelID, providerID)]
	return info, ok
}

// UserForceOn reports whether the user force-enabled either modality for
// modelID (custom definition or listed-model override). The background probe
// queue skips such models — the user's word needs no verification.
func (r *Registry) UserForceOn(modelID string) (images, audio bool) {
	info, ok := r.userModelInfo(modelID)
	return ok && info.SupportsImages, ok && info.SupportsAudio
}

// userModelInfo answers what the user configured for modelID, whether they added
// the model themselves or edited one a catalogue already lists. A custom-model
// registration wins: it is the whole definition, where an override only fills
// in fields over facts that already exist. Overrides are keyed by the provider
// the row was edited on too, and these readers are providerless — the window
// and ceiling belong to the model wherever it is served — so the entry with
// the smallest provider key answers. Edits on one id under two providers are
// rare; when they exist, this is a deterministic pick.
func (r *Registry) userModelInfo(modelID string) (CustomModelInfo, bool) {
	r.customMu.RLock()
	defer r.customMu.RUnlock()
	if info, ok := r.customModels[modelID]; ok {
		return info, true
	}
	var (
		best      CustomModelInfo
		bestOwner string
		found     bool
	)
	for key, info := range r.overrides {
		mid, owner, ok := strings.Cut(key, "\x00")
		if !ok || mid != modelID {
			continue
		}
		if !found || owner < bestOwner {
			best, bestOwner, found = info, owner, true
		}
	}
	return best, found
}

// IsCustomModel reports whether modelID was registered as a user-added custom
// model (rather than a built-in catalog or dynamically-fetched model). Custom
// models are not present in any provider's curated catalog, so capability
// lookups that trust the catalog must treat them as unknown and probe instead.
func (r *Registry) IsCustomModel(modelID string) bool {
	r.customMu.RLock()
	defer r.customMu.RUnlock()
	_, ok := r.customModels[modelID]
	return ok
}

// ServingProvider is the provider that serves modelID by the registry's own
// routing — a custom-model registration, or a provider that lists the model —
// and nil when none does. Unlike ResolveProviderFor it never falls back to the
// highest-priority provider: it answers "where did this model run", for work
// whose provider was never recorded, and a guess there would misstate a bill.
func (r *Registry) ServingProvider(modelID string) Provider {
	r.customMu.RLock()
	customInfo, customOk := r.customModels[modelID]
	r.customMu.RUnlock()
	if customOk {
		if p := r.Get(customInfo.ProviderID); p != nil {
			return p
		}
	}
	if p, _, ok := r.lookupModel(modelID); ok {
		return p
	}
	return nil
}

// ResolveProvider resolves a model id with no stored provider preference, the
// shape every legacy session, plan and task row has (provider is empty there).
// It is the deterministic fallback described on ResolveProviderFor.
func (r *Registry) ResolveProvider(modelID string) Provider {
	return r.ResolveProviderFor(modelID, "")
}

// ResolveProviderFor resolves which provider serves a model, in this order:
//
//  1. A custom-model registration for the id, which is an explicit user routing
//     decision and therefore wins outright.
//  2. The stored providerID, when a session, plan or task recorded one, it
//     is still registered, and it actually serves the model (or no model was
//     recorded). A recorded provider is what a user chose for this work, so
//     it beats any inference from the model id — and it is the fix for
//     a model served by two providers, where the id alone is ambiguous. A
//     registered provider that does not serve the recorded model (its provider
//     was removed and re-added without it, or the model was switched) falls
//     through to step 3 rather than running the model on the wrong provider.
//  3. The model id itself, preferring a provider that marks it ActiveByDefault
//     and otherwise the highest-priority provider that lists it (see
//     lookupModel).
//  4. The highest-priority registered provider, when the model is unknown.
//
// A providerID that is no longer registered falls through to the model-id walk
// rather than failing: a removed provider must not make every stored session
// unresolvable.
func (r *Registry) ResolveProviderFor(modelID, providerID string) Provider {
	// Check custom model routing first
	r.customMu.RLock()
	customInfo, customOk := r.customModels[modelID]
	r.customMu.RUnlock()
	if customOk {
		if p := r.Get(customInfo.ProviderID); p != nil {
			return p
		}
	}
	// An explicitly recorded provider wins over any inference from the id —
	// but only when it can actually serve the recorded model. A provider that
	// no longer lists it must fall through to the model-id walk below.
	if providerID != "" {
		if p := r.Get(providerID); p != nil && (modelID == "" || r.ModelAvailable(modelID, providerID)) {
			return p
		}
	}
	// Then the provider that actually serves the model
	if p, _, ok := r.lookupModel(modelID); ok {
		return p
	}
	// Fallback to the highest-priority provider
	if ps := r.orderedSnapshot(); len(ps) > 0 {
		return ps[0]
	}
	return nil
}

// ModelAvailable reports whether modelID is a model the registry can actually
// serve — a custom-model registration, or a provider that lists it. It is the
// existence check ResolveProviderFor is not: that one falls back to the
// highest-priority registered provider, so it answers non-nil for any model id
// whenever any provider is registered. A stored preference validated with it
// would accept a misspelled, removed or disabled-provider model and then fail
// every call made with it.
//
// With a non-empty providerID the model must be served by that provider
// specifically — its custom-model routing or its own Models() listing — so a
// preference naming a provider is only accepted where that provider can run it.
// With an empty providerID any registered provider listing the model counts. A
// nil receiver has no models and answers false, as does an empty modelID.
func (r *Registry) ModelAvailable(modelID, providerID string) bool {
	if r == nil || modelID == "" {
		return false
	}
	r.customMu.RLock()
	customInfo, customOk := r.customModels[modelID]
	r.customMu.RUnlock()
	if customOk && (providerID == "" || customInfo.ProviderID == providerID) {
		if r.Get(customInfo.ProviderID) != nil {
			return true
		}
	}
	if providerID != "" {
		p := r.Get(providerID)
		if p == nil {
			return false
		}
		for _, m := range p.Models() {
			if m.ID == modelID {
				return true
			}
		}
		return false
	}
	_, _, ok := r.lookupModel(modelID)
	return ok
}

// NewProviderWithConfig creates a Provider with explicit credentials, used when
// credentials come from the DB rather than environment variables.
// providerID must be "anthropic", "openai", "openrouter", "ollama",
// "opencode-go", or "opencode-zen".
// Env-var values are used as the base; apiKey and baseURL override them when non-empty.
// XAIProviderID is the first-party slot for xAI's own API (api.x.ai/v1):
// its key comes from XAI_API_KEY, its compiled-in catalogue is XGrokModels,
// and its effort/vision/pricing rules are hostXAI's. A user who saved the
// older vendor tab (id "xai" pointed at api.x.ai) keeps working: this slot
// takes the id over only when no vendor/custom row already claims it — see
// loadProviderMap.
const XAIProviderID = "xai"

func NewProviderWithConfig(providerID, apiKey, baseURL string) (Provider, error) {
	switch providerID {
	case "anthropic":
		p := NewAnthropicProvider()
		if apiKey != "" {
			p.apiKey = apiKey
		}
		if baseURL != "" {
			p.baseURL = baseURL
		}
		return p, nil
	case "openai":
		p := NewOpenAIProvider()
		if apiKey != "" {
			p.apiKey = apiKey
		}
		if baseURL != "" {
			p.baseURL = baseURL
			p.collection = collectionFromBaseURL(baseURL)
		}
		return p, nil
	case "openrouter":
		p := NewOpenRouterProvider()
		if apiKey != "" {
			p.apiKey = apiKey
		}
		return p, nil
	case XAIProviderID:
		p := NewXAIProvider()
		if apiKey != "" {
			p.apiKey = apiKey
		}
		if baseURL != "" {
			p.baseURL = baseURL
			p.collection = collectionFromBaseURL(baseURL)
			if p.collection == "" {
				p.collection = xAICollection
			}
		}
		return p, nil
	case "ollama":
		p := NewOllamaProvider()
		if apiKey != "" {
			p.apiKey = apiKey
		}
		if baseURL != "" {
			p.baseURL = baseURL
		}
		return p, nil
	case OpenCodeProviderID, OpenCodeZenProviderID:
		p, err := NewOpenCodeProvider(providerID, apiKey)
		if err != nil {
			return nil, err
		}
		if baseURL != "" {
			p.baseURL = baseURL
			p.collection = collectionFromBaseURL(baseURL)
			if p.collection == "" {
				p.collection = map[string]string{OpenCodeProviderID: "Go", OpenCodeZenProviderID: "Zen"}[providerID]
			}
		}
		return p, nil
	default:
		return nil, fmt.Errorf("unknown provider %q; must be anthropic, openai, openrouter, ollama, xai, opencode-go, or opencode-zen", providerID)
	}
}

// NewOpenAICompatibleProvider builds an OpenAI-protocol provider under the
// id an ogcode.json named it, pointed at an endpoint that speaks that
// protocol (DeepSeek, Groq, Together, a self-hosted vLLM, …). It is how the
// config file's extra named providers reach the registry — the four
// first-party slots keep NewProviderWithConfig. label, when set, is the
// group the provider's models carry in the picker (the collection); empty
// falls back to the vendor collectionFromBaseURL recognises from the host,
// else "".
func NewOpenAICompatibleProvider(id, apiKey, baseURL, model, label string) (Provider, error) {
	id = strings.TrimSpace(id)
	baseURL = strings.TrimSpace(baseURL)
	if id == "" {
		return nil, fmt.Errorf("a named provider needs an id")
	}
	for _, reserved := range ProviderPriority {
		if id == reserved {
			return nil, fmt.Errorf("provider id %q is reserved for a built-in slot", id)
		}
	}
	if strings.ContainsAny(id, " \t\n/") {
		return nil, fmt.Errorf("provider id %q must be a plain slug (no spaces or /)", id)
	}
	if baseURL == "" {
		return nil, fmt.Errorf("provider %q needs a baseURL — an OpenAI-compatible provider only makes sense pointed at an endpoint", id)
	}
	p := NewOpenAIProvider()
	p.id = id
	p.apiKey = apiKey
	p.baseURL = baseURL
	if model != "" {
		p.model = model
		p.modelExplicit = true
	}
	if label != "" {
		p.collection = label
	} else {
		p.collection = collectionFromBaseURL(baseURL)
	}
	return p, nil
}

// RefreshCatalogs fetches the live catalogue from every provider that has one,
// returning the models keyed by provider id. Providers without a live catalogue
// (a compiled-in list, or one whose fetch failed) are absent from the result.
//
// This is the single network path for model lists. It is expected to be called
// from a background goroutine (or the explicit /models/refresh handler), never
// from a read path — an unreachable endpoint costs up to the fetch timeout here,
// and nothing reading Models() should pay that.
func (r *Registry) RefreshCatalogs(ctx context.Context) map[string][]ModelInfo {
	out := make(map[string][]ModelInfo)
	for _, p := range r.orderedSnapshot() {
		if refresher, ok := p.(CatalogRefresher); ok {
			if models := refresher.RefreshCatalog(ctx); models != nil {
				out[p.ID()] = models
			}
		}
	}
	return out
}

// ProviderPriority is the stable order used to choose a default provider when a
// session does not specify a model.
//
// A user-configured first-party provider always wins.
//
// "ogx" sits with the first-party providers: a connected subscription is a
// deliberate user choice. It ranks below ollama because a local daemon costs the
// user nothing per token, while OGX draws on a metered plan.
var ProviderPriority = []string{
	"anthropic", "openai", "openrouter", "ollama", "xai", "opencode-go", "opencode-zen", "ogx",
}

// Default returns the highest-priority registered provider, or nil if the
// registry has no providers.
func (r *Registry) Default() Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, id := range ProviderPriority {
		if p, ok := r.providers[id]; ok {
			return p
		}
	}
	for _, p := range r.providers {
		return p
	}
	return nil
}

// DefaultUsable returns the provider a fresh prompt should run on, applying the
// same priority as Default but refusing to hand back an installed-but-stopped
// Ollama when anything else is available. A registered ollama provider only
// means "the binary exists (or a base URL was saved)" — if the daemon is down
// and OLLAMA_API_KEY is unset, the first prompt would die with connection
// refused, and ollama's presence in ProviderPriority would otherwise shadow
// every usable provider behind it.
//
// An ollama provider is considered usable when OLLAMA_API_KEY is set or the
// daemon answers a probe. Non-ollama providers are always considered usable;
// unknown ollama implementations are assumed usable, while the concrete
// *OpenAIProvider is probed. When ollama is the only registered provider it is
// returned even if unreachable — ollama-only users otherwise lose their only
// option, and the provider surfaces the real connection error itself.
func (r *Registry) DefaultUsable() Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()

	// Priority walk, mirroring Default: first registered non-ollama wins; a
	// registered ollama is remembered as the default-candidate and only
	// returned if nothing usable outranks it (or it proves usable itself).
	var ollama Provider
	for _, id := range ProviderPriority {
		if p, ok := r.providers[id]; ok {
			if id == "ollama" {
				ollama = p
				break
			}
			return p
		}
	}
	if ollama == nil {
		// Default's fallback: the first map entry. Skip ollama there too so a
		// non-priority provider outranks a stopped daemon.
		for _, p := range r.providers {
			if p.ID() == "ollama" {
				ollama = p
				continue
			}
			return p
		}
	}
	if ollama == nil {
		return nil // empty registry
	}

	// The default resolved to ollama. Unknown implementations are assumed
	// usable; the concrete *OpenAIProvider is probed.
	o, isOpenAI := ollama.(*OpenAIProvider)
	if !isOpenAI || o == nil {
		return ollama
	}
	if os.Getenv("OLLAMA_API_KEY") != "" || OllamaRunning(o.BaseURL()) {
		return ollama
	}

	// Daemon down and unauthenticated: yield to the next usable provider.
	for _, id := range ProviderPriority {
		if id == "ollama" {
			continue
		}
		if p, ok := r.providers[id]; ok {
			return p
		}
	}
	for _, p := range r.providers {
		if p.ID() != "ollama" {
			return p
		}
	}
	return ollama
}

// ReplaceProviders atomically swaps the set of registered providers. Custom
// model routing (RegisterCustomModel) is preserved. Used to apply provider
// credential changes from the settings/onboarding UI without a server restart.
// The definitive transcription-endpoint cache is cleared with the swap: the
// same provider id may now point at a different endpoint or key, and a
// verdict earned against the old endpoint must not exclude models on the new
// one.
func (r *Registry) ReplaceProviders(providers map[string]Provider) {
	r.mu.Lock()
	r.providers = providers
	r.mu.Unlock()
	r.clearTranscriptionVerdicts()
}
