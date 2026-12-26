"""Harbor's built-in opencode agent plus the wire-proxy token meter.

The opencode arm runs Harbor's stock ``OpenCode`` adapter unchanged; this
subclass only wraps ``run()`` so the trial's model calls pass through a host
``benchlib.wireproxy.WireProxy`` (see ``harbor_wire.py``). The real endpoint
(``--base-url`` or the resolved connection) stays the proxy's upstream; the
client base URL is swapped per trial through the ``model_connection`` property,
which is what ``OpenCode.run()`` reads when it writes ``opencode.json``.

Use it exactly like ``opencode``, with ``PYTHONPATH=bench``:

    harbor run -p ... --agent harbor_opencode:OpenCode --model benchmark/<model> \
      --base-url <real-endpoint> ... --ak 'opencode_config=...'

``OGCODE_HARBOR_WIRE=off`` runs direct.
"""

from __future__ import annotations

import dataclasses
import sys
from pathlib import Path
from typing import Any

from harbor.agents.installed.opencode import OpenCode as _HarborOpenCode

_BENCH_DIR = str(Path(__file__).resolve().parent)
if _BENCH_DIR not in sys.path:
    sys.path.insert(0, _BENCH_DIR)

from harbor_wire import (  # noqa: E402
    container_base_url,
    start_trial_proxy,
    stop_trial_proxy,
)


class OpenCode(_HarborOpenCode):
    """Harbor's OpenCode adapter with a per-trial recording wire proxy."""

    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        self._wire_base_url: str | None = None

    @property
    def model_connection(self):  # type: ignore[override]
        connection = super().model_connection
        url = getattr(self, "_wire_base_url", None)
        if not url:
            return connection
        env = dict(connection.env)
        for name in connection.base_url_destination_names:
            if name:
                env[name] = url
        return dataclasses.replace(
            connection,
            candidate_base_url=url,
            resolved_base_url=url,
            user_supplied_base_url=url,
            env=env,
        )

    async def run(self, instruction, environment, context) -> None:  # type: ignore[override]
        upstream = self._execution_base_url or super().model_connection.inference_base_url
        proxy = start_trial_proxy(self.logs_dir, upstream, self.logger)
        try:
            if proxy is not None:
                self._wire_base_url = container_base_url(proxy)
            await super().run(instruction, environment, context)
        finally:
            self._wire_base_url = None
            stop_trial_proxy(proxy, self.logs_dir)
