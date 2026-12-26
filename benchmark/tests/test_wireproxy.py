"""Tests for the recording wire proxy (the benchmark's token measurement).

The proxy is exercised against a local fake provider, so the assertions are
about what a real endpoint would put on the wire: SSE chunks, a non-streaming
JSON body, Anthropic's split usage events, an error status, and a response that
trickles in (streaming must reach the client as it arrives, never buffered).
"""

from __future__ import annotations

import http.client
import json
import pathlib
import tempfile
import threading
import time
import unittest
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Optional

try:
    from . import support  # noqa: F401  (sets up benchlib on sys.path)
except ImportError:
    import support  # noqa: F401

from benchlib import pricing, providers, wireproxy


class _FakeProvider:
    """A local endpoint the recorder forwards to; records what it receives."""

    def __init__(self, responder) -> None:
        self.responder = responder
        self.requests: list[dict[str, Any]] = []
        provider = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"
            server_version = "fake-provider/1"

            def log_message(self, *_args: Any) -> None:
                return

            def do_GET(self) -> None:
                self._handle()

            do_POST = do_GET

            def _handle(self) -> None:
                length = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(length) if length else b""
                record = {
                    "method": self.command,
                    "path": self.path,
                    "headers": {k.lower(): v for k, v in self.headers.items()},
                    "body": body,
                }
                provider.requests.append(record)
                provider.responder(self, record)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    @property
    def base_url(self) -> str:
        return f"http://127.0.0.1:{self.server.server_address[1]}/v1"

    def stop(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)


def _chunked_sse(handler: BaseHTTPRequestHandler, events: list[Any], delay: float = 0.0) -> None:
    handler.send_response_only(200)
    handler.send_header("Content-Type", "text/event-stream")
    handler.send_header("Transfer-Encoding", "chunked")
    handler.end_headers()
    for index, event in enumerate(events):
        payload = f"data: {json.dumps(event)}\n\n".encode()
        handler.wfile.write(b"%x\r\n" % len(payload) + payload + b"\r\n")
        handler.wfile.flush()
        if delay and index == 0:
            time.sleep(delay)
    handler.wfile.write(b"0\r\n\r\n")
    handler.wfile.flush()


def _json_body(handler: BaseHTTPRequestHandler, payload: dict[str, Any], status: int = 200) -> None:
    body = json.dumps(payload).encode()
    handler.send_response_only(status)
    handler.send_header("Content-Type", "application/json")
    handler.send_header("Content-Length", str(len(body)))
    handler.end_headers()
    handler.wfile.write(body)
    handler.wfile.flush()


def _post(base_url: str, payload: dict[str, Any], path: str = "/chat/completions") -> tuple[int, bytes]:
    request = urllib.request.Request(
        base_url.rstrip("/") + path,
        data=json.dumps(payload).encode(),
        headers={"Content-Type": "application/json", "Authorization": "Bearer test-key"},
        method="POST",
    )
    with urllib.request.urlopen(request, timeout=10) as response:
        return response.status, response.read()


class WireProxyTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = pathlib.Path(tempfile.mkdtemp(prefix="wireproxy-test-"))
        self.sink = self.tmp / "wire.jsonl"
        self.upstream: Optional[_FakeProvider] = None

    def tearDown(self) -> None:
        if self.upstream is not None:
            self.upstream.stop()

    def _start(self, responder) -> wireproxy.WireProxy:
        self.upstream = _FakeProvider(responder)
        return wireproxy.start(self.upstream.base_url, self.sink)  # type: ignore[return-value]

    # -- OpenAI-compatible -------------------------------------------------

    def test_streamed_openai_usage_is_measured_and_body_passes_through(self) -> None:
        events = [
            {"choices": [{"delta": {"content": "hi"}}], "model": "m-1"},
            {
                "choices": [],
                "model": "m-1",
                "usage": {
                    "prompt_tokens": 1000,
                    "completion_tokens": 50,
                    "total_tokens": 1050,
                    "prompt_tokens_details": {"cached_tokens": 900},
                },
            },
        ]
        proxy = self._start(lambda h, _r: _chunked_sse(h, events))
        request_body = {
            "model": "m-1",
            "stream": True,
            "messages": [{"role": "user", "content": "hello"}],
        }
        status, body = _post(proxy.client_base_url, request_body)
        summary = proxy.stop()

        self.assertEqual(status, 200)
        # The client receives the upstream stream unchanged.
        self.assertEqual(
            body.decode(), "".join(f"data: {json.dumps(e)}\n\n" for e in events)
        )
        # Usage is normalised the way the ledger defines it: input uncached.
        self.assertEqual(
            summary["tokens"],
            {
                "input": 100,
                "output": 50,
                "reasoning": 0,
                "cache_read": 900,
                "cache_write": 0,
                "total": 1050,
            },
        )
        self.assertEqual(summary["requests"], 1)
        self.assertEqual(summary["usage_requests"], 1)
        self.assertEqual(summary["model"], "m-1")
        self.assertEqual(summary["protocol"], "openai")
        # The recorder asked for the usage chunk the client did not request.
        self.assertEqual(summary["injected_stream_options"], 1)
        sent = json.loads(self.upstream.requests[0]["body"])  # type: ignore[union-attr]
        self.assertEqual(sent["stream_options"], {"include_usage": True})
        self.assertEqual(
            self.upstream.requests[0]["headers"].get("authorization"),  # type: ignore[union-attr]
            "Bearer test-key",
        )
        # One JSONL row per request, holding the same measurement.
        rows = [json.loads(line) for line in self.sink.read_text().splitlines()]
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["usage"]["cache_read"], 900)

    def test_request_effort_is_recorded_on_row_and_summary(self) -> None:
        event = {
            "choices": [{"delta": {"content": "hi"}}],
            "model": "m-1",
            "usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
        }
        proxy = self._start(lambda h, _r: _chunked_sse(h, [event]))
        _post(
            proxy.client_base_url,
            {
                "model": "m-1",
                "stream": True,
                "reasoning_effort": "low",
                "messages": [{"role": "user", "content": "hello"}],
            },
        )
        _post(
            proxy.client_base_url,
            {
                "model": "m-1",
                "stream": True,
                "messages": [{"role": "user", "content": "hello"}],
            },
        )
        summary = proxy.stop()
        rows = [json.loads(line) for line in self.sink.read_text().splitlines()]
        self.assertEqual([row["effort"] for row in rows], ["low", None])
        self.assertEqual(summary["efforts"], {"low": 1})
        # The field is recorded, never injected or altered on the wire.
        sent = json.loads(self.upstream.requests[0]["body"])  # type: ignore[union-attr]
        self.assertEqual(sent["reasoning_effort"], "low")

    def test_include_usage_already_set_is_not_injected(self) -> None:
        event = {
            "choices": [],
            "usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
        }
        proxy = self._start(lambda h, _r: _chunked_sse(h, [event]))
        _post(
            proxy.client_base_url,
            {
                "model": "m-1",
                "stream": True,
                "stream_options": {"include_usage": True},
                "messages": [],
            },
        )
        summary = proxy.stop()
        self.assertEqual(summary["injected_stream_options"], 0)
        self.assertEqual(summary["tokens"]["input"], 10)
        self.assertEqual(summary["tokens"]["output"], 5)

    def test_non_stream_json_usage_and_total_gap(self) -> None:
        # total_tokens exceeds prompt+completion: the surplus is billed output
        # (Gemini-style thinking), exactly as usageFromOAI treats it.
        payload = {
            "model": "m-2",
            "choices": [{"message": {"content": "ok"}}],
            "usage": {
                "prompt_tokens": 200,
                "completion_tokens": 20,
                "total_tokens": 260,
                "prompt_tokens_details": {"cached_tokens": 150},
            },
        }
        proxy = self._start(lambda h, _r: _json_body(h, payload))
        status, body = _post(
            proxy.client_base_url, {"model": "m-2", "messages": [], "stream": False}
        )
        summary = proxy.stop()
        self.assertEqual(status, 200)
        self.assertEqual(json.loads(body), payload)
        self.assertEqual(summary["tokens"]["input"], 50)
        self.assertEqual(summary["tokens"]["cache_read"], 150)
        self.assertEqual(summary["tokens"]["output"], 60)  # 20 + 40 gap
        self.assertEqual(summary["injected_stream_options"], 0)
        self.assertEqual(self.upstream.requests[0]["path"], "/v1/chat/completions")  # type: ignore[union-attr]

    def test_cached_tokens_exclusive_of_prompt_tokens_not_subtracted_twice(self) -> None:
        payload = {
            "usage": {
                "prompt_tokens": 300,
                "completion_tokens": 10,
                "total_tokens": 610,
                "prompt_tokens_details": {"cached_tokens": 300},
            }
        }
        proxy = self._start(lambda h, _r: _json_body(h, payload))
        _post(proxy.client_base_url, {"model": "m", "messages": [], "stream": False})
        summary = proxy.stop()
        self.assertEqual(summary["tokens"]["input"], 300)
        self.assertEqual(summary["tokens"]["cache_read"], 300)
        self.assertEqual(summary["tokens"]["output"], 10)

    def test_deepseek_top_level_cache_hit_field(self) -> None:
        payload = {
            "usage": {
                "prompt_tokens": 500,
                "completion_tokens": 8,
                "total_tokens": 508,
                "prompt_cache_hit_tokens": 400,
            }
        }
        proxy = self._start(lambda h, _r: _json_body(h, payload))
        _post(proxy.client_base_url, {"model": "m", "messages": [], "stream": False})
        summary = proxy.stop()
        self.assertEqual(summary["tokens"]["input"], 100)
        self.assertEqual(summary["tokens"]["cache_read"], 400)

    # -- Anthropic ---------------------------------------------------------

    def test_anthropic_stream_merges_start_and_delta(self) -> None:
        events = [
            {
                "type": "message_start",
                "message": {
                    "model": "claude-test",
                    "usage": {
                        "input_tokens": 120,
                        "output_tokens": 1,
                        "cache_read_input_tokens": 800,
                        "cache_creation_input_tokens": 40,
                    },
                },
            },
            {"type": "content_block_delta", "delta": {"text": "hi"}},
            {"type": "message_delta", "usage": {"output_tokens": 65}},
            {"type": "message_stop"},
        ]
        proxy = self._start(lambda h, _r: _chunked_sse(h, events))
        _post(
            proxy.client_base_url,
            {"model": "claude-test", "stream": True, "messages": []},
            path="/messages",
        )
        summary = proxy.stop()
        self.assertEqual(summary["protocol"], "anthropic")
        self.assertEqual(summary["tokens"]["input"], 120)
        self.assertEqual(summary["tokens"]["cache_read"], 800)
        self.assertEqual(summary["tokens"]["cache_write"], 40)
        self.assertEqual(summary["tokens"]["output"], 65)
        self.assertEqual(summary["model"], "claude-test")
        # No stream_options is added to an Anthropic body.
        self.assertEqual(summary["injected_stream_options"], 0)

    # -- passthrough and failure ------------------------------------------

    def test_request_without_usage_is_recorded_but_not_billable(self) -> None:
        proxy = self._start(
            lambda h, _r: _json_body(h, {"object": "list", "data": [{"id": "m"}]})
        )
        status, _ = _post(proxy.client_base_url, {}, path="/models")
        summary = proxy.stop()
        self.assertEqual(status, 200)
        self.assertEqual(summary["requests"], 1)
        self.assertEqual(summary["usage_requests"], 0)
        self.assertEqual(summary["tokens"]["input"], 0)

    def test_upstream_error_status_is_forwarded_not_retried(self) -> None:
        proxy = self._start(
            lambda h, _r: _json_body(h, {"error": {"message": "boom"}}, status=503)
        )
        with self.assertRaises(urllib.error.HTTPError) as caught:
            _post(proxy.client_base_url, {"model": "m", "messages": [], "stream": True})
        summary = proxy.stop()
        self.assertEqual(caught.exception.code, 503)
        self.assertIn("boom", caught.exception.read().decode())
        self.assertEqual(summary["requests"], 1)
        self.assertEqual(summary["statuses"], {"503": 1})
        self.assertEqual(len(self.upstream.requests), 1)  # type: ignore[union-attr]

    def test_streaming_reaches_the_client_before_the_stream_ends(self) -> None:
        events = [
            {"choices": [{"delta": {"content": "first"}}]},
            {"choices": [{"delta": {"content": "second"}}]},
        ]
        proxy = self._start(lambda h, _r: _chunked_sse(h, events, delay=0.4))
        connection = http.client.HTTPConnection(
            "127.0.0.1", int(proxy.client_base_url.split(":")[2].split("/")[0]), timeout=10
        )
        body = json.dumps({"model": "m", "stream": True, "messages": []}).encode()
        started = time.monotonic()
        connection.request(
            "POST", "/v1/chat/completions", body=body,
            headers={"Content-Type": "application/json"},
        )
        response = connection.getresponse()
        first = response.read1(65536)
        first_at = time.monotonic() - started
        rest = response.read()
        connection.close()
        proxy.stop()
        self.assertIn(b"first", first + rest)
        # The first event was written 0.4s before the second; a buffering proxy
        # would deliver nothing until the stream closed.
        self.assertLess(first_at, 0.35)

    def test_summary_tokens_are_priced_by_the_shared_table(self) -> None:
        payload = {
            "usage": {
                "prompt_tokens": 1_000_000,
                "completion_tokens": 100_000,
                "total_tokens": 1_100_000,
                "prompt_tokens_details": {"cached_tokens": 400_000},
            }
        }
        proxy = self._start(lambda h, _r: _json_body(h, payload))
        _post(proxy.client_base_url, {"model": "m", "messages": [], "stream": False})
        summary = proxy.stop()
        price = {"input": 1.0, "output": 10.0, "cache_read": 0.1}
        # 600k uncached at $1/M + 400k cache at $0.1/M + 100k out at $10/M
        self.assertAlmostEqual(
            pricing.shared_cost(summary["tokens"], price), 0.6 + 0.04 + 1.0, places=6
        )


class ContainerClientHostTests(unittest.TestCase):
    """A Harbor container dials the host listener by gateway name."""

    def test_client_base_url_uses_given_host_and_keeps_path_prefix(self) -> None:
        tmp = pathlib.Path(tempfile.mkdtemp(prefix="wireproxy-host-"))
        proxy = wireproxy.WireProxy(
            "http://127.0.0.1:1/v1",
            tmp / "wire.jsonl",
            client_host="host.docker.internal",
        ).start()
        try:
            url = proxy.client_base_url
            self.assertTrue(url.startswith("http://host.docker.internal:"))
            self.assertTrue(url.endswith("/v1"))
            # The listener itself stays on loopback.
            self.assertEqual(proxy._server.server_address[0], "127.0.0.1")
        finally:
            proxy.stop()

    def test_client_base_url_brackets_ipv6_host(self) -> None:
        tmp = pathlib.Path(tempfile.mkdtemp(prefix="wireproxy-host-"))
        proxy = wireproxy.WireProxy(
            "http://127.0.0.1:1/v1",
            tmp / "wire.jsonl",
            client_host="::1",
        ).start()
        try:
            self.assertTrue(
                proxy.client_base_url.startswith("http://[::1]:")
            )
        finally:
            proxy.stop()


class ViaProxyTests(unittest.TestCase):
    def test_proxied_provider_keeps_identity_and_swaps_endpoint(self) -> None:
        original = providers.resolve_provider(
            providers.ProviderConfig(kind="ollama-cloud", api_key_env="OLLAMA_API_KEY")
        )
        proxied = providers.via_proxy(original, "http://127.0.0.1:4242/v1")
        self.assertEqual(proxied.base_url, "http://127.0.0.1:4242/v1")
        self.assertEqual(proxied.ogcode_provider, original.ogcode_provider)
        self.assertEqual(proxied.opencode_provider, original.opencode_provider)
        self.assertEqual(proxied.api_key_env, original.api_key_env)
        self.assertTrue(proxied.uses_custom_opencode)
        self.assertTrue(proxied.wire_proxy)
        # The model string an agent is told must not change.
        self.assertEqual(
            providers.opencode_model_string(proxied, "deepseek-v4.1-flash"),
            "ollama-cloud/deepseek-v4.1-flash",
        )
        self.assertEqual(
            providers.proxied_env(proxied),
            {"OPENAI_BASE_URL": "http://127.0.0.1:4242/v1"},
        )

    def test_anthropic_proxy_keeps_builtin_provider_and_uses_anthropic_env(self) -> None:
        original = providers.resolve_provider(
            providers.ProviderConfig(kind="anthropic", api_key_env="ANTHROPIC_API_KEY")
        )
        proxied = providers.via_proxy(original, "http://127.0.0.1:4243/v1")
        self.assertFalse(proxied.uses_custom_opencode)
        self.assertEqual(
            providers.proxied_env(proxied),
            {"ANTHROPIC_BASE_URL": "http://127.0.0.1:4243/v1"},
        )


if __name__ == "__main__":
    unittest.main()


class CompressedResponseTest(unittest.TestCase):
    """A compressed body is forwarded raw and still measured."""

    def test_gzip_response_is_measured(self) -> None:
        import gzip

        payload = {
            "usage": {
                "prompt_tokens": 100,
                "completion_tokens": 10,
                "total_tokens": 110,
                "prompt_tokens_details": {"cached_tokens": 60},
            }
        }
        raw_body = json.dumps(payload).encode()
        gzipped = gzip.compress(raw_body)

        def responder(handler: Any, _record: Any) -> None:
            handler.send_response_only(200)
            handler.send_header("Content-Type", "application/json")
            handler.send_header("Content-Encoding", "gzip")
            handler.send_header("Content-Length", str(len(gzipped)))
            handler.end_headers()
            handler.wfile.write(gzipped)
            handler.wfile.flush()

        tmp = pathlib.Path(tempfile.mkdtemp(prefix="wireproxy-gzip-"))
        upstream = _FakeProvider(responder)
        proxy = wireproxy.start(upstream.base_url, tmp / "wire.jsonl")
        try:
            assert proxy is not None
            status, body = _post(proxy.client_base_url, {"model": "m", "messages": []})
            summary = proxy.stop()
        finally:
            upstream.stop()
        self.assertEqual(status, 200)
        self.assertEqual(body, gzipped)  # raw compressed bytes reached the client
        self.assertEqual(summary["tokens"]["input"], 40)
        self.assertEqual(summary["tokens"]["cache_read"], 60)
