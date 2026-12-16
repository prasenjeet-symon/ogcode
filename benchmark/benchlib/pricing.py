"""Shared price arithmetic.

Every agent's dollar figure is computed from the same token counts and the same
price table.  This is deliberate: provider billing APIs expose different notions
of a "cost", and agent-reported costs are retained only as a cross-check.  A
single formula applied to both sides is the only way the comparison is about the
agents rather than the vendors' accounting.

Prices are USD per one million tokens.  ``input`` means uncached input; cache
reads and writes are priced separately when the provider reports them.
"""

from __future__ import annotations

import pathlib
from typing import Any, Optional

from . import config, util


# Absent cache rates fall back to these multipliers of the input rate,
# matching internal/provider/pricing.go (and both vendors' published terms:
# cache write = 1.25x input, cache read = 0.10x input).
_CACHE_WRITE_MULTIPLIER = 1.25
_CACHE_READ_MULTIPLIER = 0.10


def price_fallbacks(price: dict[str, float]) -> list[str]:
    """Cache keys among cache_read/cache_write absent from ``price``.

    These are the rates ``shared_cost`` will estimate rather than read from
    the table, so callers can flag the resulting figure instead of letting an
    absent rate pass silently.
    """
    return [key for key in ("cache_read", "cache_write") if key not in price]


def shared_cost(tokens: dict[str, Any], price: dict[str, float]) -> float:
    """USD for one run, priced from provider-reported token counts."""
    cache_read = float(price.get("cache_read", float(price["input"]) * _CACHE_READ_MULTIPLIER))
    cache_write = float(price.get("cache_write", float(price["input"]) * _CACHE_WRITE_MULTIPLIER))
    return (
        int(tokens.get("input", 0) or 0) * float(price["input"])
        + int(tokens.get("cache_read", 0) or 0) * cache_read
        + int(tokens.get("cache_write", 0) or 0) * cache_write
        + int(tokens.get("output", 0) or 0) * float(price["output"])
    ) / 1_000_000


def resolve_price(
    cfg: config.BenchmarkConfig,
    pricing_path: Optional[pathlib.Path] = None,
) -> tuple[Optional[dict[str, float]], str]:
    """Return ``(price, source)``; source is ``config``, a path, or ``missing``."""
    return config.resolve_pricing(cfg, pricing_path)


def describe_price(price: Optional[dict[str, float]]) -> str:
    """Compact one-line price description for logs and ``--dry-run``."""
    if price is None:
        return "missing"
    parts = [f"input ${price['input']:g}/M", f"output ${price['output']:g}/M"]
    if "cache_read" in price:
        parts.append(f"cache-read ${price['cache_read']:g}/M")
    else:
        parts.append(f"cache-read ${float(price['input']) * _CACHE_READ_MULTIPLIER:g}/M (est. 0.10x input)")
    if "cache_write" in price:
        parts.append(f"cache-write ${price['cache_write']:g}/M")
    else:
        parts.append(f"cache-write ${float(price['input']) * _CACHE_WRITE_MULTIPLIER:g}/M (est. 1.25x input)")
    return ", ".join(parts)


def read_pricing_table(path: pathlib.Path) -> dict[str, Any]:
    """Read and shape-check a package price table."""
    table = util.read_json(path)
    if not isinstance(table, dict) or not isinstance(table.get("models"), dict):
        raise SystemExit(f"{path}: expected an object with a 'models' object")
    return table
