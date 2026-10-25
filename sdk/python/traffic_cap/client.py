"""CAP v1 adapter client: hello, heartbeats, and serving runs."""

from __future__ import annotations

import json
import logging
import threading
import time
from typing import Callable, Dict, List, Optional, Protocol as _Protocol

from . import nats_lite

PROTOCOL = "cap/1"
KEY_HEADER = "X-Traffic-Adapter-Key"

log = logging.getLogger("traffic_cap")


class Episode(_Protocol):
    """One run as seen by an adapter."""

    def tick(self, tick: dict) -> List[dict]:
        """Return the commands for this control interval."""

    def end(self, end: dict) -> None:
        """The run finished."""


Factory = Callable[[dict], Episode]


def subjects(tenant: str, scope: str, adapter_id: str) -> tuple:
    p = f"xact.app.v1.{tenant}.traffic.{scope}"
    return f"{p}.ingest.{adapter_id}", f"{p}.request.ctl_{adapter_id}"


class AdapterRefused(Exception):
    pass


class Client:
    """Connects an adapter to the Traffic Studio service.

    ``factory`` is called with the ``describe`` message when a run starts and
    returns an :class:`Episode`; raising an exception refuses the run.
    """

    def __init__(self, conn: nats_lite.Connection, adapter_id: str, key: str, factory: Factory,
                 tenant: str = "default", scope: str = "default", name: str = "",
                 version: str = "", requires: Optional[List[str]] = None):
        self.conn = conn
        self.adapter_id = adapter_id
        self.key = key
        self.factory = factory
        self.name = name
        self.version = version
        self.requires = requires or []
        self.ingest, self.control = subjects(tenant, scope, adapter_id)
        self.episodes: Dict[str, Episode] = {}
        self.heartbeat_s = 10.0
        self._stop = threading.Event()

    def hello(self) -> dict:
        msg = {"type": "hello", "protocol": PROTOCOL, "adapter_id": self.adapter_id, "name": self.name,
               "version": self.version, "modes": ["lockstep", "realtime"], "requires": self.requires}
        reply = self.conn.request(self.ingest, json.dumps(msg).encode(), timeout=5,
                                  headers={KEY_HEADER: self.key})
        w = json.loads(reply.data)
        if w.get("type") == "error":
            raise AdapterRefused(w.get("error", "refused"))
        self.heartbeat_s = float(w.get("heartbeat_s") or 10)
        return w

    def stop(self) -> None:
        self._stop.set()

    def run(self) -> None:
        """Say hello, then serve runs until :meth:`stop` or the connection closes."""
        self.conn.subscribe(self.control, self._dispatch)
        welcomed = False
        while not self._stop.is_set() and not self.conn.closed:
            if not welcomed:
                try:
                    self.hello()
                    welcomed = True
                    log.info("connected as %s", self.adapter_id)
                except (nats_lite.Timeout, nats_lite.NoResponders) as e:
                    log.warning("hello: %s (retrying)", e)
            else:
                hb = {"type": "heartbeat", "adapter_id": self.adapter_id}
                self.conn.publish(self.ingest, json.dumps(hb).encode(), headers={KEY_HEADER: self.key})
            self._stop.wait(self.heartbeat_s if welcomed else 5)
        if self.conn.error and not self._stop.is_set():
            raise self.conn.error

    def _dispatch(self, msg: nats_lite.Msg) -> None:
        m = json.loads(msg.data)
        kind, run_id = m.get("type"), m.get("run_id", "")
        if kind == "describe":
            try:
                self.episodes[run_id] = self.factory(m)
            except Exception as e:  # refuse the run with the reason
                msg.respond(json.dumps({"type": "ready", "error": str(e)}).encode())
                return
            log.info("run %s started: %d intersections, %s", run_id, len(m.get("intersections", [])), m.get("sync"))
            msg.respond(b'{"type":"ready"}')
        elif kind == "tick":
            ep = self.episodes.get(run_id)
            cmds = ep.tick(m) if ep else []
            msg.respond(json.dumps({"type": "commands", "seq": m["seq"], "commands": cmds or []}).encode())
        elif kind == "end":
            ep = self.episodes.pop(run_id, None)
            if ep:
                ep.end(m)
            log.info("run %s ended: %s", run_id, m.get("reason", ""))
            msg.respond(b'{"type":"ready"}')
