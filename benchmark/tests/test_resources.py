"""Resource sampler contract tests.

Pin the Stream C ``_median`` float contract (spec contract 14: even-count
median is the float average of the two middle values, never truncated)
and ``Sampler`` behaviour with an injected fake backend: peaks come from
the sampled entries, and a sampler with no samples reports ``None`` peaks
(the premise of reporting's ``peak_tree_rss_bytes is not None`` guard).
"""

from __future__ import annotations

import unittest

try:
    from . import support
except ImportError:
    import support

from benchlib import resources


class FakeBackend:
    """Backend stub returning fixed process lists, then empty after N calls."""

    name = "fake"

    def __init__(self, scripted: list[list[tuple[int, int, int]]]) -> None:
        self._scripted = list(scripted)
        self.calls = 0

    def sample(self, root_pid: int) -> list[tuple[int, int, int]]:
        self.calls += 1
        if self._scripted:
            return self._scripted.pop(0)
        return []


class MedianTestCase(unittest.TestCase):
    def test_even_count_is_float_average(self) -> None:
        result = resources._median([1.0, 2.0])
        self.assertEqual(result, 1.5)
        self.assertIsInstance(result, float)

    def test_odd_count_picks_middle(self) -> None:
        self.assertEqual(resources._median([3.0, 1.0, 2.0]), 2.0)
        self.assertEqual(resources._median([5]), 5)

    def test_single_value(self) -> None:
        self.assertEqual(resources._median([42]), 42)


class SamplerTestCase(unittest.TestCase):
    def test_peaks_from_fake_backend(self) -> None:
        backend = FakeBackend(
            [
                [(100, 1000, 500), (101, 2000, 900)],
                [(100, 3000, 1200)],
                [(100, 1500, 700), (101, 500, 300)],
            ]
        )
        sampler = resources.Sampler(100, backend=backend)
        # Drive sampling directly; no real timing loop needed.
        sampler._take()
        sampler._take()
        sampler._take()
        sampler._take()  # script exhausted: empty list, nothing appended
        summary = sampler.summary()
        self.assertEqual(summary["backend"], "fake")
        self.assertEqual(summary["samples"], 3)
        # Tree RSS per sample: 3000, 3000, 2000 -> peak 3000.
        self.assertEqual(summary["peak_tree_rss_bytes"], 3000)
        # Tree footprint per sample: 1400, 1200, 1000 -> peak 1400.
        self.assertEqual(summary["peak_tree_footprint_bytes"], 1400)
        # Largest single process seen: 3000.
        self.assertEqual(summary["peak_process_rss_bytes"], 3000)
        self.assertEqual(summary["max_processes"], 2)
        self.assertEqual(summary["median_tree_rss_bytes"], 3000)
        self.assertIsNone(summary["error"])

    def test_empty_samples_summary_peaks_are_none(self) -> None:
        backend = FakeBackend([])
        sampler = resources.Sampler(100, backend=backend)
        sampler._take()  # empty list: no sample recorded
        summary = sampler.summary()
        self.assertEqual(summary["samples"], 0)
        self.assertIsNone(summary["peak_tree_rss_bytes"])
        self.assertIsNone(summary["peak_tree_footprint_bytes"])
        self.assertIsNone(summary["peak_process_rss_bytes"])
        self.assertIsNone(summary["max_processes"])
        self.assertIsNone(summary["median_tree_rss_bytes"])
        self.assertNotIn("series", summary)


if __name__ == "__main__":
    unittest.main()
