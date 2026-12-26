"""Run a measured agent with no way out of the machine.

A fixture cut from a public repository is only a fair task while the agent
cannot look the answer up: with the network up it can fetch the upstream file
and copy the fix, and with the disk open it can read the reference tree or the
grading tests the harness keeps beside the fixture.  ``run.sandbox: "offline"``
closes both for the agent process and everything it starts:

* outbound network is denied except to loopback.  The provider is still
  reachable because the agent dials the wire proxy on 127.0.0.1 and the proxy,
  which runs outside the sandbox, dials the provider.  Name resolution is
  denied with the rest, so a blocked request fails at once instead of timing
  out.
* the listed directories (the task sources, the results of earlier attempts,
  plus ``run.hidden_paths``) can be neither read nor written.

Everything else is left alone: the agent keeps its worktree, its throwaway
HOME, the toolchain, and loopback servers its tests start.

macOS only (``sandbox-exec``).  The profile language is deprecated but is what
the system itself still uses; :func:`self_test` proves on this machine, before
any money is spent, that the profile blocks what it claims to block.
"""

from __future__ import annotations

import pathlib
import platform
import socket
import subprocess
import sys
from typing import Iterable

SANDBOX_EXEC = "/usr/bin/sandbox-exec"


def available() -> bool:
    """Whether this machine can run an offline sandbox at all."""
    return platform.system() == "Darwin" and pathlib.Path(SANDBOX_EXEC).is_file()


def _quote(path: str) -> str:
    return '"' + path.replace("\\", "\\\\").replace('"', '\\"') + '"'


def _spellings(paths: Iterable[pathlib.Path]) -> list[str]:
    """Each path as given and as resolved, once.

    The profile matches real paths, and /tmp, /var and /etc are symlinks into
    /private on macOS, so a rule written with only one spelling can miss.
    """
    seen: list[str] = []
    for path in paths:
        for spelling in (str(path), str(pathlib.Path(path).resolve())):
            if spelling not in seen:
                seen.append(spelling)
    return seen


def profile(
    hidden: Iterable[pathlib.Path] = (), open_inside: Iterable[pathlib.Path] = ()
) -> str:
    """The sandbox profile text.

    Loopback-only network; every ``hidden`` directory can be neither read nor
    written; ``open_inside`` directories stay usable even when they sit inside
    a hidden one (an attempt's own log folder inside the results directory).
    Later rules win in the profile language, so the exceptions come last.
    """
    lines = [
        "(version 1)",
        "(allow default)",
        "(deny network-outbound)",
        '(allow network-outbound (remote ip "localhost:*"))',
    ]
    for spelling in _spellings(hidden):
        lines.append(f"(deny file-read* file-write* (subpath {_quote(spelling)}))")
    for spelling in _spellings(open_inside):
        lines.append(f"(allow file-read* file-write* (subpath {_quote(spelling)}))")
    return "\n".join(lines) + "\n"


def wrap(
    cmd: list[str],
    hidden: Iterable[pathlib.Path] = (),
    open_inside: Iterable[pathlib.Path] = (),
) -> list[str]:
    """``cmd`` rewritten to run under the offline profile."""
    if not available():
        raise SystemExit(
            "run.sandbox 'offline' needs macOS sandbox-exec; this machine has "
            "none, and running without it would let the agent reach the network"
        )
    return [SANDBOX_EXEC, "-p", profile(hidden, open_inside), *cmd]


_PROBE = r"""
import socket, sys
kind, host, port, path = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4]
if kind == "connect":
    try:
        socket.create_connection((host, port), timeout=3).close()
        print("open")
    except PermissionError:
        print("denied")
    except OSError as exc:
        print("failed", exc.errno)
elif kind == "resolve":
    try:
        socket.getaddrinfo(host, 443)
        print("open")
    except OSError:
        print("blocked")
elif kind == "write":
    try:
        open(path, "ab").close()
        print("open")
    except OSError:
        print("blocked")
else:
    try:
        open(path, "rb").read(1)
        print("open")
    except OSError:
        print("blocked")
"""


def _probe(kind: str, host: str, port: int, path: str, hidden: list[pathlib.Path]) -> str:
    proc = subprocess.run(
        wrap([sys.executable, "-c", _PROBE, kind, host, str(port), path], hidden),
        capture_output=True,
        text=True,
        timeout=30,
    )
    return proc.stdout.strip() or f"error: {proc.stderr.strip()[-200:]}"


def self_test(hidden: Iterable[pathlib.Path] = ()) -> list[str]:
    """Prove the profile on this machine; return the failures (empty = sound).

    Checked from inside the sandbox: loopback is reachable, a connection to a
    non-local address is refused by the sandbox itself, a public name does not
    resolve, and a file in each hidden directory can be neither read nor
    written.

    The outside address is 192.0.2.1 (TEST-NET-1, reserved for documentation
    and routed nowhere), and the check is the error, not the failure: a denied
    connect returns EPERM at once, before any packet exists, while an
    unsandboxed one times out or reports the network unreachable.  So the
    test tells "the sandbox said no" from "the network happened to be down"
    and sends nothing off the machine either way.

    This machine's own addresses count as local to the profile, like
    loopback: a service listening on them is reachable, and nothing beyond
    the machine is.
    """
    if not available():
        return ["macOS sandbox-exec is not available on this machine"]
    hidden = [pathlib.Path(p) for p in hidden]
    failures: list[str] = []

    loop = socket.socket()
    loop.bind(("127.0.0.1", 0))
    loop.listen(4)
    try:
        if _probe("connect", "127.0.0.1", loop.getsockname()[1], "", hidden) != "open":
            failures.append("loopback is not reachable from inside the sandbox")
    finally:
        loop.close()

    outside = _probe("connect", "192.0.2.1", 9, "", hidden)
    if outside != "denied":
        failures.append(
            f"a connection to a non-local address was not denied by the sandbox ({outside})"
        )

    if _probe("resolve", "example.com", 0, "", hidden) != "blocked":
        failures.append("a public host name resolves from inside the sandbox")

    for directory in hidden:
        if not directory.is_dir():
            continue
        sample = next((p for p in directory.rglob("*") if p.is_file()), None)
        if sample is None:
            continue
        if _probe("read", "", 0, str(sample), hidden) != "blocked":
            failures.append(f"{directory} is readable from inside the sandbox")
        if _probe("write", "", 0, str(sample), hidden) != "blocked":
            failures.append(f"{directory} is writable from inside the sandbox")
    return failures


def describe() -> str:
    """One line for a dry run."""
    return (
        "offline (sandbox-exec: loopback-only network, task sources unreadable)"
        if available()
        else "offline requested, but sandbox-exec is not available here"
    )


__all__ = ["available", "describe", "profile", "self_test", "wrap"]
