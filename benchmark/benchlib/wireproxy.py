"""Recording reverse proxy: the benchmark's own token meter.

Every measured run points its provider base URL at a proxy instance started for
that run, and the proxy forwards to the real endpoint.  Token counts are read
from the provider's OWN response payloads (the ``usage`` object of an
OpenAI-compatible response, or Anthropic's ``message_start``/``message_delta``
events) as they cross the wire, so a row's measurement no longer depends on
what ogcode or opencode reports about itself.  Dollars are computed afterwards
from the shared price table (:mod:`benchlib.pricing`) and never read from an
agent.

Why a proxy and not the agents' own ledgers:

* both agents print token counts, but each produces them from its own client
  bookkeeping, and the two define ``input`` differently (cached vs uncached);
* an agent's ``cost`` field is priced with whatever table it ships, which is
  not the benchmark's table (deep-r2: ogcode's own figure was 2.3x the shared
  one);
* a proxy sees retries, title calls and sub-agent calls the same way for both
  agents, and counts model REQUESTS, which is the quantity that actually drives
  the bill (cost ~ requests x per-request prefix).

The token definitions deliberately mirror ``internal/provider/openai.go``'s
``usageFromOAI``: ``input`` is UNCACHED input, ``cache_read`` is the cached
share that OpenAI nests inside ``prompt_tokens``, and a provider that reports a
``total_tokens`` gap larger than prompt+completion has the surplus counted as
output (Gemini-style thinking).  Mirroring it keeps wire tokens comparable to
the ledger the agents report, so a mismatch is evidence of a broken
measurement rather than of two different definitions.

Streaming is never buffered: chunks are forwarded to the client as they
arrive, while a copy feeds the usage sniffer.  Only ``Accept-Encoding`` is
renegotiated (identity), because a compressed response cannot be inspected.

Stdlib only, like the rest of the harness.
"""

from __future__ import annotations

import gzip
import http.client
import json
import pathlib
import ssl
import sys
import threading
import time
import urllib.parse
import zlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Optional

from . import util

# Hop-by-hop headers a proxy must not forward (RFC 7230 6.1), plus the ones the
# proxy recomputes.  ``Accept-Encoding`` is renegotiated rather than forwarded
# so the response body is inspectable.
_SKIP_REQUEST_HEADERS = {
    "host",
    "content-length",
    "connection",
    "keep-alive",
    "proxy-connection",
    "proxy-authorization",
    "te",
    "trailer",
    "transfer-encoding",
    "upgrade",
    "accept-encoding",
}
_SKIP_RESPONSE_HEADERS = {
    "connection",
    "keep-alive",
    "proxy-connection",
    "transfer-encoding",
    "trailer",
    "upgrade",
}

#: Cap on the response bytes kept for usage parsing.  A chat completion body is
#: far smaller; the cap only stops a runaway tool stream from filling memory.
_MAX_SNIFF_BYTES = 16 * 1024 * 1024
_READ_CHUNK = 8192


def _as_int(value: Any) -> int:
    try:
        return int(value)
    except (TypeError, ValueError):
        return 0


def openai_usage(raw: dict[str, Any]) -> dict[str, int]:
    """Normalise one OpenAI-shaped ``usage`` object to the ledger schema.

    Mirrors ``usageFromOAI`` in ``internal/provider/openai.go`` field for field,
    including the ``total_tokens`` gap rule: a cached count reported exclusive
    of ``prompt_tokens`` (gap == cached) is not subtracted a second time, and a
    gap beyond prompt+completion is output the provider billed but did not
    itemise.
    """
    prompt = _as_int(raw.get("prompt_tokens"))
    completion = _as_int(raw.get("completion_tokens"))
    total = _as_int(raw.get("total_tokens"))
    cached = _as_int(raw.get("prompt_cache_hit_tokens"))
    details = raw.get("prompt_tokens_details")
    if isinstance(details, dict):
        nested = _as_int(details.get("cached_tokens"))
        if nested > 0:
            cached = nested
    reasoning = 0
    completion_details = raw.get("completion_tokens_details")
    if isinstance(completion_details, dict):
        reasoning = _as_int(completion_details.get("reasoning_tokens"))

    input_tokens = prompt
    output_tokens = completion
    gap = total - prompt - completion
    cached_exclusive = cached > 0 and gap == cached
    if cached > 0:
        if not cached_exclusive:
            input_tokens = max(0, prompt - cached)
    if gap > 0 and not cached_exclusive:
        output_tokens += gap
        if reasoning < gap:
            reasoning = gap
    return {
        "input": max(0, input_tokens),
        "output": max(0, output_tokens),
        "reasoning": max(0, reasoning),
        "cache_read": max(0, cached),
        "cache_write": 0,
        "total": max(0, input_tokens) + max(0, output_tokens) + max(0, cached),
    }


def anthropic_usage(raw: dict[str, Any]) -> dict[str, int]:
    """Normalise one Anthropic ``usage`` object.

    Anthropic reports ``input_tokens`` EXCLUSIVE of its cache fields and
    cumulative ``output_tokens``, so the fields are taken verbatim.
    """
    input_tokens = max(0, _as_int(raw.get("input_tokens")))
    output_tokens = max(0, _as_int(raw.get("output_tokens")))
    cache_read = max(0, _as_int(raw.get("cache_read_input_tokens")))
    cache_write = max(0, _as_int(raw.get("cache_creation_input_tokens")))
    return {
        "input": input_tokens,
        "output": output_tokens,
        "reasoning": 0,
        "cache_read": cache_read,
        "cache_write": cache_write,
        "total": input_tokens + output_tokens + cache_read + cache_write,
    }


def _usage_event(obj: Any) -> Optional[tuple[str, dict[str, Any]]]:
    """The ``(protocol, usage)`` a parsed response object carries, if any."""
    if not isinstance(obj, dict):
        return None
    usage = obj.get("usage")
    if isinstance(usage, dict) and any(
        key in usage for key in ("prompt_tokens", "completion_tokens", "total_tokens")
    ):
        return "openai", usage
    kind = obj.get("type")
    if kind == "message_start":
        message = obj.get("message")
        if isinstance(message, dict) and isinstance(message.get("usage"), dict):
            return "anthropic", message["usage"]
    if kind == "message_delta" and isinstance(obj.get("usage"), dict):
        return "anthropic", obj["usage"]
    if "input_tokens" in obj and "output_tokens" in obj:
        return "anthropic", obj
    return None


class UsageSniffer:
    """Extract provider-reported usage from one response body.

    Handles both shapes without trusting ``Content-Type``: every line that
    starts with ``data:`` is parsed as one SSE event, and the whole body is
    kept (bounded) as a JSON fallback for a non-streaming response.
    Anthropic's stream splits usage across ``message_start`` (input and cache)
    and ``message_delta`` (cumulative output), so hits are merged rather than
    overwritten.
    """

    def __init__(self) -> None:
        self.protocol: Optional[str] = None
        self.usage: Optional[dict[str, int]] = None
        self.model: Optional[str] = None
        self.stream = False
        self.events = 0
        self.errors: list[str] = []
        self._line = bytearray()
        self._body = bytearray()
        self._overflow = False

    def feed(self, chunk: bytes) -> None:
        self._line.extend(chunk)
        while True:
            index = self._line.find(b"\n")
            if index < 0:
                break
            line = bytes(self._line[: index + 1])
            del self._line[: index + 1]
            self._consume_line(line.rstrip(b"\r\n"))
        if not self._overflow:
            if len(self._body) + len(chunk) > _MAX_SNIFF_BYTES:
                self._overflow = True
                self._body.clear()
            else:
                self._body.extend(chunk)

    def finish(self) -> None:
        if self._line:
            self._consume_line(bytes(self._line).rstrip(b"\r\n"))
            self._line.clear()
        if self.usage is None and self._body and not self._overflow:
            try:
                obj = json.loads(self._body)
            except ValueError:
                return
            self._consume_object(obj)

    def _consume_line(self, line: bytes) -> None:
        if not line.startswith(b"data:"):
            return
        payload = line[5:].strip()
        if not payload or payload == b"[DONE]":
            return
        self.stream = True
        try:
            obj = json.loads(payload)
        except ValueError:
            return
        self._consume_object(obj)

    def _consume_object(self, obj: Any) -> None:
        self.events += 1
        if isinstance(obj, dict):
            model = obj.get("model")
            if isinstance(model, str) and model:
                self.model = model
            error = obj.get("error")
            if error and len(self.errors) < 5:
                self.errors.append(str(error)[:300])
        hit = _usage_event(obj)
        if hit is None:
            return
        protocol, raw = hit
        normalised = (
            anthropic_usage(raw) if protocol == "anthropic" else openai_usage(raw)
        )
        self.protocol = protocol
        if self.usage is None:
            self.usage = normalised
            return
        if protocol == "anthropic":
            # input/cache arrive once at message_start; output is cumulative
            # and grows in message_delta.
            for key in ("input", "cache_read", "cache_write"):
                if normalised[key]:
                    self.usage[key] = normalised[key]
            if normalised["output"] > self.usage["output"]:
                self.usage["output"] = normalised["output"]
            self.usage["total"] = (
                self.usage["input"]
                + self.usage["output"]
                + self.usage["cache_read"]
                + self.usage["cache_write"]
            )
        else:
            self.usage = normalised


def _decode_for_parse(body: bytes, encoding: str) -> bytes:
    """Decompress a copy of the body for parsing; passthrough stays raw."""
    if not encoding:
        return body
    try:
        if "gzip" in encoding:
            return gzip.decompress(body)
        if "deflate" in encoding:
            return zlib.decompress(body)
    except (OSError, zlib.error):
        return b""
    return body


def _looks_anthropic(path: str, body: bytes) -> bool:
    """Whether a request speaks the Anthropic Messages protocol.

    ``stream_options`` is an OpenAI-compatible field; adding it to a Messages
    request would be rejected, so the recorder must recognise the protocol
    before it asks for a usage chunk.
    """
    if path.split("?", 1)[0].rstrip("/").endswith("/messages"):
        return True
    return b'"anthropic_version"' in body


def _inject_usage(body: bytes) -> tuple[bytes, bool]:
    """Ask an OpenAI-compatible stream for its usage chunk, if it does not.

    A streamed chat completion reports usage only when the caller sets
    ``stream_options.include_usage``.  ogcode already sets it; other clients
    may not, and without it a streamed run has no token count at all.  The
    field is additive and documented by OpenAI, OpenRouter and Ollama; the row
    records that it was added so a provider that rejects it is visible.
    """
    if not body:
        return body, False
    try:
        obj = json.loads(body)
    except ValueError:
        return body, False
    if not isinstance(obj, dict) or obj.get("stream") is not True:
        return body, False
    options = obj.get("stream_options")
    if isinstance(options, dict) and options.get("include_usage") is True:
        return body, False
    options = dict(options) if isinstance(options, dict) else {}
    options["include_usage"] = True
    obj["stream_options"] = options
    return json.dumps(obj, separators=(",", ":"), ensure_ascii=False).encode(), True


class _ProxyServer(ThreadingHTTPServer):
    """Threaded server that treats a client hang-up as normal, not an error.

    An agent closing a keep-alive socket surfaces as a reset inside
    ``socketserver``'s request-line read, which the base class prints as a
    traceback.  The run is unaffected; the harness output should stay clean.
    """

    daemon_threads = True
    allow_reuse_address = True

    def handle_error(self, request: Any, client_address: Any) -> None:
        error = sys.exc_info()[1]
        if isinstance(
            error, (ConnectionResetError, BrokenPipeError, ConnectionAbortedError)
        ):
            return
        super().handle_error(request, client_address)


class _ConnectionPool(threading.local):
    """One keep-alive upstream connection per proxy thread.

    A pool is what keeps the proxy's own TLS handshakes out of the measured
    window (a fresh handshake per request would add a second to a short run).
    A pooled socket the server closed while idle is detected before any
    response and reopened ONCE; a request that may already have reached the
    provider is never resent, because resending a POST could be billed twice.
    """

    connection: Optional[http.client.HTTPConnection] = None
    served: int = 0


class WireProxy:
    """A recording reverse proxy in front of one provider endpoint."""

    def __init__(
        self,
        upstream: str,
        sink: pathlib.Path,
        inject_usage: bool = True,
        timeout_s: float = 600.0,
        client_host: str = "127.0.0.1",
    ) -> None:
        parts = urllib.parse.urlsplit(upstream)
        if parts.scheme not in ("http", "https") or not parts.hostname:
            raise SystemExit(f"wire proxy needs an http(s) upstream, got {upstream!r}")
        self.upstream = upstream.rstrip("/")
        self.scheme = parts.scheme
        self.host = parts.hostname
        self.port = parts.port or (443 if parts.scheme == "https" else 80)
        self.prefix = parts.path.rstrip("/")
        self.upstream_host = self.host
        self.sink = pathlib.Path(sink)
        self.inject_usage = inject_usage
        self.timeout_s = timeout_s
        # Host the CLIENT dials: 127.0.0.1 for a local agent, or a
        # container-visible name (host.docker.internal) when the agent runs in
        # Docker while the listener stays on host loopback.
        self.client_host = client_host
        self.rows: list[dict[str, Any]] = []
        self._lock = threading.Lock()
        self._pool = _ConnectionPool()
        self._server: Optional[ThreadingHTTPServer] = None
        self._thread: Optional[threading.Thread] = None
        self._file = None
        self.started_at: Optional[str] = None
        self.stopped_at: Optional[str] = None
        self._ssl_context: Optional[ssl.SSLContext] = None

    # -- lifecycle ---------------------------------------------------------

    @property
    def client_base_url(self) -> str:
        """The base URL an agent is given: this proxy, same path prefix."""
        host = self.client_host
        if ":" in host and not host.startswith("["):
            host = f"[{host}]"
        return f"http://{host}:{self._port()}{self.prefix}"

    def start(self) -> "WireProxy":
        self.sink.parent.mkdir(parents=True, exist_ok=True)
        self._file = self.sink.open("a", encoding="utf-8")
        proxy = self

        class Handler(_ProxyHandler):
            pass

        Handler.proxy = proxy  # type: ignore[attr-defined]
        server = _ProxyServer(("127.0.0.1", 0), Handler)
        self._server = server
        self.started_at = util.iso_now()
        thread = threading.Thread(
            target=server.serve_forever, name="wire-proxy", daemon=True
        )
        thread.start()
        self._thread = thread
        return self

    def _port(self) -> int:
        if self._server is None:
            raise RuntimeError("wire proxy is not running")
        return self._server.server_address[1]

    def stop(self) -> dict[str, Any]:
        if self._server is not None:
            self._server.shutdown()
            self._server.server_close()
            self._server = None
        if self._thread is not None:
            self._thread.join(timeout=5)
            self._thread = None
        self.stopped_at = util.iso_now()
        connection = getattr(self._pool, "connection", None)
        if connection is not None:
            try:
                connection.close()
            except Exception:  # noqa: BLE001 - closing a dead socket is best effort
                pass
            self._pool.connection = None
        if self._file is not None:
            self._file.close()
            self._file = None
        return self.summary()

    def __enter__(self) -> "WireProxy":
        return self.start()

    def __exit__(self, *_exc: object) -> None:
        self.stop()

    # -- upstream ----------------------------------------------------------

    def connect(self) -> http.client.HTTPConnection:
        connection = getattr(self._pool, "connection", None)
        if connection is not None:
            return connection
        if self.scheme == "https":
            if self._ssl_context is None:
                self._ssl_context = ssl.create_default_context()
            connection = http.client.HTTPSConnection(
                self.host,
                self.port,
                timeout=self.timeout_s,
                context=self._ssl_context,
            )
        else:
            connection = http.client.HTTPConnection(
                self.host, self.port, timeout=self.timeout_s
            )
        self._pool.connection = connection
        self._pool.served = 0
        return connection

    def drop_connection(self) -> None:
        connection = getattr(self._pool, "connection", None)
        if connection is not None:
            try:
                connection.close()
            except Exception:  # noqa: BLE001
                pass
        self._pool.connection = None

    def request_headers(self, headers: Any, body: bytes) -> dict[str, str]:
        forwarded: dict[str, str] = {}
        for name, value in headers.items():
            if name.lower() in _SKIP_REQUEST_HEADERS:
                continue
            forwarded[name] = value
        forwarded["Accept-Encoding"] = "identity"
        forwarded["Connection"] = "keep-alive"
        if body or headers.get("Content-Length") not in (None, "0"):
            forwarded["Content-Length"] = str(len(body))
        return forwarded

    # -- recording ---------------------------------------------------------

    def record(self, row: dict[str, Any]) -> None:
        with self._lock:
            self.rows.append(row)
            if self._file is not None:
                self._file.write(json.dumps(row, sort_keys=True) + "\n")
                self._file.flush()

    def summary(self) -> dict[str, Any]:
        with self._lock:
            rows = list(self.rows)
        tokens = {name: 0 for name in util.ZERO_TOKENS}
        statuses: dict[str, int] = {}
        usages = 0
        injected = 0
        client_closed = 0
        bytes_up = 0
        bytes_down = 0
        models: dict[str, int] = {}
        protocols: dict[str, int] = {}
        efforts: dict[str, int] = {}
        errors: list[str] = []
        durations: list[float] = []
        ttfts: list[float] = []
        for row in rows:
            usage = row.get("usage")
            if isinstance(usage, dict):
                usages += 1
                for name in tokens:
                    tokens[name] += _as_int(usage.get(name))
            status = str(row.get("status") or 0)
            statuses[status] = statuses.get(status, 0) + 1
            injected += 1 if row.get("injected_stream_options") else 0
            client_closed += 1 if row.get("client_closed") else 0
            bytes_up += _as_int(row.get("request_bytes"))
            bytes_down += _as_int(row.get("response_bytes"))
            model = row.get("model")
            if isinstance(model, str) and model:
                models[model] = models.get(model, 0) + 1
            protocol = row.get("protocol")
            if isinstance(protocol, str) and protocol:
                protocols[protocol] = protocols.get(protocol, 0) + 1
            effort = row.get("effort")
            if isinstance(effort, str) and effort:
                efforts[effort] = efforts.get(effort, 0) + 1
            duration = row.get("duration_s")
            if isinstance(duration, (int, float)):
                durations.append(float(duration))
            ttft = row.get("ttft_s")
            if isinstance(ttft, (int, float)):
                ttfts.append(float(ttft))
            error = row.get("error")
            if error and len(errors) < 5:
                errors.append(str(error)[:300])
        return {
            "schema": 1,
            "upstream": self.upstream,
            "upstream_host": self.upstream_host,
            "started_at": self.started_at,
            "stopped_at": self.stopped_at,
            "requests": len(rows),
            "usage_requests": usages,
            "model": max(models, key=models.get) if models else None,
            "protocol": max(protocols, key=protocols.get) if protocols else None,
            "efforts": efforts,
            "tokens": tokens,
            "injected_stream_options": injected,
            "client_closed": client_closed,
            "bytes_up": bytes_up,
            "bytes_down": bytes_down,
            "statuses": statuses,
            "duration_s": round(sum(durations), 3) if durations else None,
            "first_token_s": round(min(ttfts), 3) if ttfts else None,
            "errors": errors,
        }


class _ProxyHandler(BaseHTTPRequestHandler):
    """Forward one request, tee the response, record what the provider said."""

    protocol_version = "HTTP/1.1"
    server_version = "ogcode-benchmark-wire/1"
    sys_version = ""

    proxy: WireProxy

    def log_message(self, *_args: Any) -> None:  # keep the harness output clean
        return

    # Every method a chat endpoint may see routes through the same forwarder.
    def do_GET(self) -> None:
        self._serve()

    do_POST = do_GET
    do_PUT = do_GET
    do_PATCH = do_GET
    do_DELETE = do_GET
    do_HEAD = do_GET

    # -- request -----------------------------------------------------------

    def _read_body(self) -> bytes:
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            chunks = bytearray()
            while True:
                line = self.rfile.readline(65536).strip()
                try:
                    size = int(line.split(b";")[0], 16)
                except ValueError:
                    break
                if size == 0:
                    self.rfile.readline(65536)
                    break
                chunks.extend(self.rfile.read(size))
                self.rfile.read(2)
            return bytes(chunks)
        length = self.headers.get("Content-Length")
        if not length:
            return b""
        return self.rfile.read(int(length))

    def _serve(self) -> None:
        proxy = self.proxy
        started = time.monotonic()
        started_at = util.iso_now()
        raw = self._read_body()
        body = raw
        injected = False
        if proxy.inject_usage and raw and not _looks_anthropic(self.path, raw):
            body, injected = _inject_usage(raw)
        request_model, request_stream = _request_shape(body)
        request_effort = _request_effort(body)
        headers = proxy.request_headers(self.headers, body)

        row: dict[str, Any] = {
            "schema": 1,
            "started_at": started_at,
            "method": self.command,
            "path": self.path,
            "status": None,
            "model": request_model,
            "stream": request_stream,
            "effort": request_effort,
            "protocol": None,
            "usage": None,
            "request_bytes": len(raw),
            "response_bytes": 0,
            "duration_s": None,
            "ttft_s": None,
            "injected_stream_options": injected,
            "client_closed": False,
            "stale_retry": False,
            "error": None,
        }
        response = None
        try:
            response = self._send_upstream(body, headers, row)
        except Exception as exc:  # noqa: BLE001 - a proxy failure is a row, not a crash
            row["error"] = f"{type(exc).__name__}: {exc}"
            proxy.drop_connection()
            self._send_error(502, f"upstream request failed: {exc}")
            row["status"] = 502
            row["duration_s"] = round(time.monotonic() - started, 3)
            proxy.record(row)
            return

        if response is None:
            row["duration_s"] = round(time.monotonic() - started, 3)
            proxy.record(row)
            return

        sniffer = UsageSniffer()
        encoding = (response.getheader("Content-Encoding") or "").strip().lower()
        try:
            self._relay(response, sniffer, encoding, row)
        except (BrokenPipeError, ConnectionResetError):
            row["client_closed"] = True
        except Exception as exc:  # noqa: BLE001
            row["error"] = f"relay: {type(exc).__name__}: {exc}"
        finally:
            try:
                response.close()
            except Exception:  # noqa: BLE001
                pass
            proxy.drop_connection()
            row["duration_s"] = round(time.monotonic() - started, 3)
            if row["status"] is None:
                row["status"] = response.status
            if not row["error"] and row["client_closed"]:
                row["error"] = "client closed the connection"
            proxy.record(row)

    def _send_upstream(
        self, body: bytes, headers: dict[str, str], row: dict[str, Any]
    ) -> Optional[http.client.HTTPResponse]:
        proxy = self.proxy
        attempt = 0
        while True:
            attempt += 1
            connection = proxy.connect()
            reused = getattr(proxy._pool, "served", 0) > 0  # noqa: SLF001
            try:
                connection.request(self.command, self.path, body=body or None, headers=headers)
                response = connection.getresponse()
            except (http.client.RemoteDisconnected, ConnectionResetError) as exc:
                proxy.drop_connection()
                # A pooled socket the provider closed while idle: nothing was
                # processed, so one retry is safe.  A first-attempt failure is
                # NOT retried -- the request may have reached the provider.
                if reused and attempt == 1:
                    row["stale_retry"] = True
                    continue
                raise exc
            proxy._pool.served = getattr(proxy._pool, "served", 0) + 1  # noqa: SLF001
            row["status"] = response.status
            return response

    def _relay(
        self,
        response: http.client.HTTPResponse,
        sniffer: UsageSniffer,
        encoding: str,
        row: dict[str, Any],
    ) -> None:
        status = response.status
        self.send_response_only(status)
        self.send_header("Date", self.date_time_string())
        length = response.getheader("Content-Length")
        chunked = length is None or response.getheader("Transfer-Encoding") is not None
        for name, value in response.getheaders():
            if name.lower() in _SKIP_RESPONSE_HEADERS:
                continue
            if name.lower() == "content-length":
                continue
            self.send_header(name, value)
        if not chunked and length is not None:
            self.send_header("Content-Length", length)
        else:
            self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()

        no_body = self.command == "HEAD" or status in (204, 304) or 100 <= status < 200
        if no_body:
            return
        # A provider that compresses despite ``Accept-Encoding: identity`` still
        # has to be measurable: the raw bytes go to the client untouched, and a
        # bounded copy is decompressed for the sniffer at the end.
        compressed = "gzip" in encoding or "deflate" in encoding
        buffered = bytearray()
        started = time.monotonic()
        first = True
        while True:
            chunk = response.read1(_READ_CHUNK)
            if not chunk:
                break
            if first:
                row["ttft_s"] = round(time.monotonic() - started, 3)
                first = False
            row["response_bytes"] += len(chunk)
            if compressed:
                if len(buffered) < _MAX_SNIFF_BYTES:
                    buffered.extend(chunk)
            else:
                sniffer.feed(chunk)
            if chunked:
                self.wfile.write(b"%x\r\n" % len(chunk))
                self.wfile.write(chunk)
                self.wfile.write(b"\r\n")
            else:
                self.wfile.write(chunk)
            self.wfile.flush()
        if chunked:
            self.wfile.write(b"0\r\n\r\n")
            self.wfile.flush()
        if compressed and buffered:
            sniffer.feed(_decode_for_parse(bytes(buffered), encoding))
        sniffer.finish()
        row["protocol"] = sniffer.protocol
        row["usage"] = sniffer.usage
        if sniffer.model:
            row["model"] = sniffer.model
        if sniffer.stream:
            row["stream"] = True
        if sniffer.errors and not row["error"]:
            row["error"] = sniffer.errors[0]

    def _send_error(self, status: int, message: str) -> None:
        payload = json.dumps({"error": {"message": message}}).encode()
        try:
            self.send_response_only(status)
            self.send_header("Date", self.date_time_string())
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            if self.command != "HEAD":
                self.wfile.write(payload)
                self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass


def _request_shape(body: bytes) -> tuple[Optional[str], bool]:
    """The model id and stream flag a request body names, when it is JSON."""
    if not body:
        return None, False
    try:
        obj = json.loads(body)
    except ValueError:
        return None, False
    if not isinstance(obj, dict):
        return None, False
    model = obj.get("model")
    return (model if isinstance(model, str) and model else None), obj.get("stream") is True


def _request_effort(body: bytes) -> Optional[str]:
    """The reasoning effort a request body names, if any.

    OpenAI-compatible clients send a top-level ``reasoning_effort``; some send
    ``reasoning: {effort: ...}``; Anthropic Messages uses
    ``output_config: {effort: ...}``.  Recording it on the row is how an effort
    sweep proves a requested level reached the provider instead of trusting a
    CLI flag that may have been dropped.
    """
    if not body:
        return None
    try:
        obj = json.loads(body)
    except ValueError:
        return None
    if not isinstance(obj, dict):
        return None
    for value in (
        obj.get("reasoning_effort"),
        (obj.get("reasoning") or {}).get("effort") if isinstance(obj.get("reasoning"), dict) else None,
        (obj.get("output_config") or {}).get("effort") if isinstance(obj.get("output_config"), dict) else None,
    ):
        if isinstance(value, str) and value.strip():
            return value.strip()
    return None


def start(
    upstream: Optional[str],
    sink: pathlib.Path,
    inject_usage: bool = True,
    timeout_s: float = 600.0,
    client_host: str = "127.0.0.1",
) -> Optional[WireProxy]:
    """Start a recorder for ``upstream``; ``None`` upstream records nothing."""
    if not upstream:
        return None
    return WireProxy(
        upstream,
        sink,
        inject_usage=inject_usage,
        timeout_s=timeout_s,
        client_host=client_host,
    ).start()
