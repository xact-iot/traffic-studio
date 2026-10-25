"""Local test harness: replay a recorded run without a service (CTL-11).

The service records every CAP exchange of runs with external adapters as
``cap-<adapter>.jsonl.gz`` in the run's outputs. Each line holds a message
from the service (``msg``) and the adapter's reply (``reply``).
"""

from __future__ import annotations

import gzip
import json
from dataclasses import dataclass
from typing import Callable, IO, Optional


@dataclass
class ReplayResult:
    ticks: int = 0
    commands: int = 0
    different: int = 0  # ticks whose commands differ from the recording


def open_recording(path: str) -> IO[str]:
    return gzip.open(path, "rt") if path.endswith(".gz") else open(path)


def replay(lines, factory: Callable, out: Optional[IO[str]] = None) -> ReplayResult:
    res = ReplayResult()
    episode = None
    for n, line in enumerate(lines, 1):
        if not line.strip():
            continue
        rec = json.loads(line)
        msg = rec["msg"]
        kind = msg.get("type")
        if kind == "describe":
            episode = factory(msg)
        elif kind == "tick":
            if episode is None:
                raise ValueError(f"line {n}: tick before describe")
            cmds = episode.tick(msg) or []
            res.ticks += 1
            res.commands += len(cmds)
            recorded = (rec.get("reply") or {}).get("commands") or []
            if _norm(cmds) != _norm(recorded):
                res.different += 1
            if out is not None:
                out.write(json.dumps({"type": "commands", "seq": msg["seq"], "commands": cmds}) + "\n")
        elif kind == "end" and episode is not None:
            episode.end(msg)
    return res


def _norm(cmds):
    # Omit empty optional fields, as the Go service does.
    return [{k: v for k, v in c.items() if v not in ("", 0, None)} for c in cmds]
