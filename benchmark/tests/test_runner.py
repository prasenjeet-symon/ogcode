"""Timing composition tests: what `duration_s` includes and what it excludes.

The measurement rule (2026-12-12): `duration_s` is agent work time.  Provider
retry backoff and post-work exit draining are excluded, for both agents; the
whole process wall clock is kept as `process_time_s` so the exclusion stays
auditable per row.
"""

from __future__ import annotations

import os
import pathlib
import unittest

try:
    from . import support
except ImportError:
    import support

from benchlib import runner


class ComposeTimingTest(unittest.TestCase):
    def test_clean_run_measures_marker_time_only(self) -> None:
        got = runner.compose_timing(
            process_time_s=42.0,
            work_end_s=40.0,
            retry_s=0.0,
            retry_count=0,
            retry_source="none",
            timed_out=False,
        )
        self.assertEqual(got["duration_s"], 40.0)
        self.assertEqual(got["process_time_s"], 42.0)
        self.assertEqual(got["post_work_s"], 2.0)
        self.assertEqual(got["provider_retry_excluded_s"], 0.0)
        self.assertEqual(got["timing_notes"], [])

    def test_provider_backoff_is_subtracted_from_work(self) -> None:
        # A mid-run 429: the model call waited 60 s inside the work window.
        got = runner.compose_timing(
            process_time_s=100.0,
            work_end_s=95.0,
            retry_s=60.0,
            retry_count=2,
            retry_source="ogcode_run_log",
            timed_out=False,
        )
        self.assertEqual(got["duration_s"], 35.0)
        self.assertEqual(got["provider_retry_excluded_s"], 60.0)
        self.assertIn("excluded 60.0s provider retry backoff", got["timing_notes"][0])

    def test_pyshop_shape_backoff_taller_than_work(self) -> None:
        # A deep-suite reps=1 row: 172.75 s wall, ~33 s of work, 139.7 s of
        # provider retries inside the post-run drain.  Work is 33 s; the
        # surplus retry time was already outside the window, not double-cut.
        got = runner.compose_timing(
            process_time_s=172.75,
            work_end_s=33.0,
            retry_s=139.69,
            retry_count=3,
            retry_source="ogcode_run_log",
            timed_out=False,
        )
        self.assertEqual(got["duration_s"], 0.0)
        self.assertTrue(
            any("after work end" in note for note in got["timing_notes"])
        )

    def test_post_work_retry_waits_are_reported(self) -> None:
        got = runner.compose_timing(
            process_time_s=172.75,
            work_end_s=33.0,
            retry_s=0.0,
            retry_count=0,
            retry_source="ogcode_run_log",
            timed_out=False,
            retry_after_work_count=3,
        )
        self.assertEqual(got["duration_s"], 33.0)
        self.assertTrue(
            any("after work" in note for note in got["timing_notes"])
        )

    def test_unlogged_retries_are_flagged_not_credited(self) -> None:
        got = runner.compose_timing(
            process_time_s=50.0,
            work_end_s=48.0,
            retry_s=None,
            retry_count=2,
            retry_source="opencode_stderr_count_only",
            timed_out=False,
        )
        self.assertEqual(got["duration_s"], 48.0)
        self.assertEqual(got["provider_retry_excluded_s"], 0.0)
        self.assertIn("remains in duration_s", got["timing_notes"][0])

    def test_missing_marker_times_to_exit_and_says_so(self) -> None:
        got = runner.compose_timing(
            process_time_s=12.0,
            work_end_s=None,
            retry_s=None,
            retry_count=0,
            retry_source=None,
            timed_out=False,
        )
        self.assertEqual(got["duration_s"], 12.0)
        self.assertIn("no work-end marker", got["timing_notes"][0])

    def test_timeout_is_never_censored(self) -> None:
        got = runner.compose_timing(
            process_time_s=600.0,
            work_end_s=None,
            retry_s=None,
            retry_count=0,
            retry_source=None,
            timed_out=True,
        )
        self.assertEqual(got["duration_s"], 600.0)
        self.assertEqual(got["timing_notes"], [])


class OgcodeChildEnvTest(unittest.TestCase):
    """The measured run's environment is the measurement's fine print.

    Each entry is a property a previous campaign paid for: the log must sit
    beside the row, the auto-index drain and turn-end writers must stay out of
    the timed window, the run must carry no skill machinery of its own, and the
    plan it states must not spend a routing completion behind the agent's calls.
    """

    def test_pins_every_isolation_switch(self) -> None:
        env = runner.ogcode_child_env(pathlib.Path("/tmp/run-log"))
        self.assertEqual(env["OGCODE_LOG_DIR"], "/tmp/run-log")
        self.assertEqual(env["OGCODE_AUTO_INDEX"], "off")
        self.assertEqual(env["OGCODE_TURN_MEMORY"], "off")
        self.assertEqual(env["OGCODE_TURN_SUMMARY"], "off")
        self.assertEqual(env["OGCODE_SKILLS_ENABLED"], "off")
        self.assertEqual(env["OGCODE_INTENT_MATCHER"], "off")

    def test_configured_env_is_additive_and_pins_win(self) -> None:
        env = runner.ogcode_child_env(
            pathlib.Path("/tmp/run-log"),
            {"OGCODE_READ_PRESSURE_THRESHOLD_TOKENS": "20000", "OGCODE_LOG_DIR": "/tmp/elsewhere"},
        )
        self.assertEqual(env["OGCODE_READ_PRESSURE_THRESHOLD_TOKENS"], "20000")
        # The pins are the measurement: a config cannot move the log or
        # re-arm a writer the timing excludes.
        self.assertEqual(env["OGCODE_LOG_DIR"], "/tmp/run-log")
        self.assertEqual(env["OGCODE_AUTO_INDEX"], "off")

    def test_log_dir_is_absolute(self) -> None:
        # A relative log path resolves inside the throwaway worktree and is
        # deleted with it, which loses the provider retry evidence.
        env = runner.ogcode_child_env(pathlib.Path("/tmp/run-log"))
        self.assertTrue(os.path.isabs(env["OGCODE_LOG_DIR"]))


if __name__ == "__main__":
    unittest.main()
