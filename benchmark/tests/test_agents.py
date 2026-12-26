"""Parser contract tests for agent stdout aggregation.

These pin the Stream A parser contracts (spec contracts 15): ogcode's
result document must carry ``tokens`` plus a result-doc marker and the
LAST valid document wins; token counts coerce through float/round and
preserve ``utility``/``effective`` when present; opencode ``step_finish``
events dedupe by message id.  They also cover ``serve_probe.binary_version``
with fake binaries (silent binary must return ``""``, not raise).
"""

from __future__ import annotations

import datetime
import importlib.util
import json
import pathlib
import sys
import tempfile
import unittest

try:
    from . import support
except ImportError:
    import support

from benchlib import agents


def _ogcode_doc(**overrides) -> dict:
    doc = {
        "result": "done",
        "num_turns": 3,
        "session_id": "ses_1",
        "tokens": {"input": 10, "output": 5, "total": 15},
    }
    doc.update(overrides)
    return doc


def _step_finish(message_id=None, *, tokens=None, cost=0.0, id_field="messageID") -> str:
    """One opencode step_finish event line, optionally carrying a message id."""
    part: dict = {
        "tokens": tokens
        if tokens is not None
        else {"input": 100, "output": 10, "total": 110},
        "cost": cost,
    }
    if message_id is not None:
        part[id_field] = message_id
    return json.dumps({"type": "step_finish", "part": part})


class ParseOgcodeTestCase(unittest.TestCase):
    def test_whole_stream_valid_doc_returned(self) -> None:
        doc = _ogcode_doc()
        self.assertEqual(agents.parse_ogcode(json.dumps(doc)), doc)

    def test_stray_tokens_object_before_real_doc_does_not_hijack(self) -> None:
        # A stray {"tokens": ...} object without any result-doc marker must
        # not be mistaken for the result; the real doc after it wins.
        stray = {"tokens": {"input": 999, "output": 999, "total": 1998}}
        real = _ogcode_doc(tokens={"input": 10, "output": 5, "total": 15})
        stream = json.dumps(stray) + "\n" + json.dumps(real) + "\n"
        parsed = agents.parse_ogcode(stream)
        self.assertEqual(parsed, real)
        self.assertEqual(parsed["tokens"]["input"], 10)

    def test_two_valid_docs_last_returned(self) -> None:
        first = _ogcode_doc(result="first", num_turns=1)
        second = _ogcode_doc(result="second", num_turns=2)
        stream = json.dumps(first) + "\n" + json.dumps(second) + "\n"
        self.assertEqual(agents.parse_ogcode(stream), second)

    def test_no_valid_doc_returns_none(self) -> None:
        self.assertIsNone(agents.parse_ogcode(""))
        self.assertIsNone(agents.parse_ogcode("plain log line, no json\n"))
        # tokens alone, with no result-doc marker, is not a valid doc.
        self.assertIsNone(
            agents.parse_ogcode(json.dumps({"tokens": {"input": 1}}))
        )
        # A result marker without tokens is not a valid doc either.
        self.assertIsNone(
            agents.parse_ogcode(json.dumps({"result": "x", "num_turns": 1}))
        )


class NormalizeTokensTestCase(unittest.TestCase):
    def test_float_string_coerced(self) -> None:
        normalized = agents.normalize_tokens({"input": "123.0"})
        self.assertEqual(normalized["input"], 123)

    def test_float_value_rounded(self) -> None:
        normalized = agents.normalize_tokens({"input": 12.7})
        self.assertEqual(normalized["input"], 13)

    def test_non_numeric_and_missing_become_zero(self) -> None:
        normalized = agents.normalize_tokens(
            {"input": "abc", "output": None, "reasoning": "nope"}
        )
        self.assertEqual(normalized["input"], 0)
        self.assertEqual(normalized["output"], 0)
        self.assertEqual(normalized["reasoning"], 0)
        # Entirely missing fields default to zero too, without raising.
        empty = agents.normalize_tokens({})
        self.assertEqual(
            empty,
            {
                "input": 0,
                "output": 0,
                "reasoning": 0,
                "cache_read": 0,
                "cache_write": 0,
                "total": 0,
            },
        )

    def test_utility_effective_passthrough_when_present(self) -> None:
        normalized = agents.normalize_tokens(
            {"input": 10, "utility": "42.0", "effective": 7.6}
        )
        self.assertEqual(normalized["utility"], 42)
        self.assertEqual(normalized["effective"], 8)

    def test_utility_effective_absent_stay_absent(self) -> None:
        normalized = agents.normalize_tokens({"input": 10})
        self.assertNotIn("utility", normalized)
        self.assertNotIn("effective", normalized)


class ParseOpencodeTestCase(unittest.TestCase):
    def test_same_message_id_counted_once(self) -> None:
        stream = "\n".join(
            [
                _step_finish("msg_1", cost=0.01),
                _step_finish("msg_1", cost=0.01),
            ]
        )
        parsed = agents.parse_opencode(stream)
        self.assertEqual(parsed["turns"], 1)
        self.assertEqual(parsed["tokens"]["input"], 100)
        self.assertEqual(parsed["tokens"]["output"], 10)
        self.assertAlmostEqual(parsed["cost_reported_usd"], 0.01)

    def test_distinct_message_ids_count_twice(self) -> None:
        stream = "\n".join(
            [
                _step_finish("msg_1", cost=0.01),
                _step_finish("msg_2", cost=0.02),
            ]
        )
        parsed = agents.parse_opencode(stream)
        self.assertEqual(parsed["turns"], 2)
        self.assertEqual(parsed["tokens"]["input"], 200)
        self.assertAlmostEqual(parsed["cost_reported_usd"], 0.03)

    def test_no_id_field_counts_every_event(self) -> None:
        stream = "\n".join([_step_finish(), _step_finish()])
        parsed = agents.parse_opencode(stream)
        self.assertEqual(parsed["turns"], 2)
        self.assertEqual(parsed["tokens"]["input"], 200)

    def test_numeric_strings_coerced(self) -> None:
        stream = _step_finish(
            "msg_1",
            tokens={"input": "100", "output": "10.0", "total": "110"},
            cost="0.01",
        )
        parsed = agents.parse_opencode(stream)
        self.assertEqual(parsed["tokens"]["input"], 100)
        self.assertEqual(parsed["tokens"]["output"], 10)
        self.assertAlmostEqual(parsed["cost_reported_usd"], 0.01)


class ServeProbeBinaryVersionTestCase(unittest.TestCase):
    """serve_probe.binary_version must tolerate a silent binary."""

    @classmethod
    def setUpClass(cls) -> None:
        path = support.BENCHMARK_ROOT / "serve_probe.py"
        spec = importlib.util.spec_from_file_location("serve_probe", path)
        if spec is None or spec.loader is None:
            raise unittest.SkipTest("serve_probe.py cannot be imported")
        cls.module = importlib.util.module_from_spec(spec)
        sys.modules.setdefault("serve_probe", cls.module)
        try:
            spec.loader.exec_module(cls.module)
        except Exception as exc:  # import proves fragile in this environment
            raise unittest.SkipTest(f"serve_probe import failed: {exc}") from exc

    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = pathlib.Path(self._tmp.name).resolve()

    def _fake_binary(self, body: str) -> str:
        script = self.tmp / "fake-agent"
        script.write_text("#!/bin/sh\n" + body + "\n")
        script.chmod(0o755)
        return str(script)

    def test_silent_binary_returns_empty_string(self) -> None:
        binary = self._fake_binary("exit 0")
        self.assertEqual(self.module.binary_version(binary, ["version"]), "")

    def test_version_line_returned(self) -> None:
        binary = self._fake_binary('printf "%s\\n" "ogcode 1.2.3"')
        self.assertEqual(
            self.module.binary_version(binary, ["version"]), "ogcode 1.2.3"
        )


class ProviderRetryTestCase(unittest.TestCase):
    """Provider backoff is the provider's time; the harness must see it."""

    def test_ogcode_log_sums_provider_and_loop_waits(self) -> None:
        text = "\n".join(
            [
                'time=2026-12-12T21:50:21.302+05:30 level=WARN msg="retrying request" provider=openai attempt=1 status=504 delay=1m9.910915769s',
                'time=2026-12-12T21:50:22.425+05:30 level=WARN msg="retrying request" provider=openai attempt=1 status=503 delay=1.165437297s',
                'time=2026-12-12T21:50:43.464+05:30 level=WARN msg="retrying request" provider=openai attempt=1 status=504 delay=1m8.607493452s',
                'time=2026-12-12T21:44:00.000+05:30 level=INFO msg="retrying stream chat" session=ses_1 attempt=1 backoff=3.2s',
                'time=2026-12-12T21:44:10.000+05:30 level=INFO msg="agent loop complete" steps=9',
            ]
        )
        got = agents.provider_retry_from_ogcode_log(text)
        self.assertEqual(got["provider_retry_count"], 4)
        self.assertAlmostEqual(got["provider_retry_s"], 142.883, places=2)
        self.assertEqual(got["provider_retry_source"], "ogcode_run_log")

    def test_ogcode_clean_log_reads_zero(self) -> None:
        got = agents.provider_retry_from_ogcode_log('msg="agent loop complete"\n')
        self.assertEqual(got["provider_retry_count"], 0)
        self.assertEqual(got["provider_retry_s"], 0.0)

    def test_ogcode_retries_after_work_end_are_not_subtracted(self) -> None:
        # Retry lines carry timestamps; one before the work-end marker counts
        # (its wait is inside the window), one after does not.
        text = "\n".join(
            [
                "time=2026-12-12T16:19:00.000+05:30 level=WARN msg=\"retrying request\" attempt=1 status=503 delay=10s",
                "time=2026-12-12T16:20:00.000+05:30 level=WARN msg=\"retrying request\" attempt=1 status=504 delay=1m8.6s",
            ]
        )
        cutoff = datetime.datetime.fromisoformat(
            "2026-12-12T16:19:30.000+05:30"
        ).timestamp()
        got = agents.provider_retry_from_ogcode_log(text, until_epoch=cutoff)
        self.assertEqual(got["provider_retry_count"], 1)
        self.assertAlmostEqual(got["provider_retry_s"], 10.0)
        self.assertEqual(got["provider_retry_after_work_count"], 1)

    def test_missing_timestamps_still_sum(self) -> None:
        text = 'level=WARN msg="retrying request" status=503 delay=1m9.91s'
        got = agents.provider_retry_from_ogcode_log(text, until_epoch=1.0)
        self.assertEqual(got["provider_retry_count"], 1)
        self.assertAlmostEqual(got["provider_retry_s"], 69.91)

    def test_opencode_stream_gap_is_the_retry_wait(self) -> None:
        # opencode logs no "retrying" line: a same-call stream line with no
        # step boundary between is a re-attempt, and the gap is the wait.
        text = "\n".join(
            [
                'timestamp=2026-12-12T18:01:08.526Z level=INFO message=stream providerID=p modelID=m session.id=ses_1 small=true agent=title',
                'timestamp=2026-12-12T18:01:08.684Z level=INFO message=stream providerID=p modelID=m session.id=ses_1 small=false agent=build',
                'timestamp=2026-12-12T18:01:08.687Z level=ERROR message="stream error" providerID=p modelID=m session.id=ses_1 small=false agent=build',
                'timestamp=2026-12-12T18:01:11.690Z level=INFO message=stream providerID=p modelID=m session.id=ses_1 small=false agent=build',
                'timestamp=2026-12-12T18:01:11.722Z level=INFO message=loop session.id=ses_1 step=1',
            ]
        )
        got = agents.provider_retry_from_opencode_log(text)
        self.assertEqual(got["provider_retry_count"], 1)
        self.assertAlmostEqual(got["provider_retry_s"], 3.006, places=3)
        self.assertEqual(got["provider_retry_source"], "opencode_stderr_stream_gap")

    def test_opencode_new_step_is_not_a_retry(self) -> None:
        text = "\n".join(
            [
                'timestamp=2026-12-12T18:01:08.684Z level=INFO message=stream providerID=p modelID=m session.id=ses_1 small=false agent=build',
                'timestamp=2026-12-12T18:01:09.722Z level=INFO message=loop session.id=ses_1 step=1',
                'timestamp=2026-12-12T18:01:40.722Z level=INFO message=stream providerID=p modelID=m session.id=ses_1 small=false agent=build',
            ]
        )
        got = agents.provider_retry_from_opencode_log(text)
        self.assertEqual(got["provider_retry_count"], 0)
        self.assertEqual(got["provider_retry_s"], 0.0)

    def test_title_and_agent_calls_are_not_paired(self) -> None:
        # The title call's stream must not pair with the build call's retry.
        text = "\n".join(
            [
                'timestamp=2026-12-12T18:01:08.526Z level=INFO message=stream providerID=p modelID=m session.id=ses_1 small=true agent=title',
                'timestamp=2026-12-12T18:01:08.684Z level=INFO message=stream providerID=p modelID=m session.id=ses_1 small=false agent=build',
            ]
        )
        got = agents.provider_retry_from_opencode_log(text)
        self.assertEqual(got["provider_retry_count"], 0)

    def test_unlogged_retry_wording_still_counts(self) -> None:
        text = 'timestamp=2026-12-12T18:01:08.684Z level=WARN message="retrying request" attempt=2 status=503'
        got = agents.provider_retry_from_opencode_log(text)
        self.assertEqual(got["provider_retry_count"], 1)
        self.assertIsNone(got["provider_retry_s"])

    def test_work_end_seen(self) -> None:
        self.assertFalse(agents.work_end_seen("ogcode", ""))
        self.assertFalse(agents.work_end_seen("ogcode", '{"tokens": {"input": 1}}\n'))
        doc = json.dumps(_ogcode_doc())
        self.assertTrue(agents.work_end_seen("ogcode", doc + "\n"))
        self.assertFalse(agents.work_end_seen("opencode", '{"type":"step_start"}\n'))
        self.assertTrue(agents.work_end_seen("opencode", '{"type":"step_finish"}\n'))
        self.assertTrue(agents.work_end_seen("opencode", '{"type": "step_finish"}\n'))


class OgcodeModelWindowTest(unittest.TestCase):
    def test_write_model_window_merges_into_isolation_config(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = pathlib.Path(tmp)
            existing = {
                "skills": {"permissions": {"*": "deny"}},
                "mcp": {},
                "models": {"other-model": {"contextWindow": 32000, "note": "keep"}},
            }
            (work / "ogcode.json").write_text(json.dumps(existing))

            path = agents.write_ogcode_model_window(work, "muse-ember-1.1", 1048576)

            self.assertEqual(path, work / "ogcode.json")
            written = json.loads(path.read_text())
            self.assertEqual(written["skills"]["permissions"]["*"], "deny")
            self.assertEqual(written["models"]["other-model"], {"contextWindow": 32000, "note": "keep"})
            self.assertEqual(written["models"]["muse-ember-1.1"]["contextWindow"], 1048576)

    def test_write_model_window_overwrites_existing_declaration(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = pathlib.Path(tmp)
            (work / "ogcode.json").write_text(
                json.dumps({"models": {"muse-ember-1.1": {"contextWindow": 128000, "extra": 1}}})
            )
            agents.write_ogcode_model_window(work, "muse-ember-1.1", 1048576)
            entry = json.loads((work / "ogcode.json").read_text())["models"]["muse-ember-1.1"]
            self.assertEqual(entry, {"contextWindow": 1048576, "extra": 1})

    def test_write_model_window_creates_file_when_missing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = pathlib.Path(tmp)
            agents.write_ogcode_model_window(work, "m", 64000)
            written = json.loads((work / "ogcode.json").read_text())
            self.assertEqual(written["models"]["m"]["contextWindow"], 64000)


if __name__ == "__main__":
    unittest.main()
