"""Example vehicle-actuated adapter (same logic as the Go example).

Each intersection keeps its stage while vehicles keep arriving and moves on
at the first gap after minimum green, to the stage with the most waiting
demand. Safety (minimum and maximum green, intergreens) is the service's job.

Run against a service::

    CAP_ADAPTER_ID=example CAP_ADAPTER_KEY=... NATS_USER=app:traffic_cap_example \\
    NATS_PASSWORD=... python -m traffic_cap.example

or replay a recording::

    python -m traffic_cap.example --replay cap-example.jsonl.gz
"""

from __future__ import annotations

import argparse
import logging
import os
import sys
from typing import Dict, List

from . import nats_lite
from .client import Client
from .replay import open_recording, replay


class Site:
    def __init__(self, desc: dict):
        self.desc = desc
        vehicle_groups = {g["id"] for g in desc["signal_groups"] if g.get("type", "traffic") in ("", "traffic")}
        self.min_green = {s["id"]: s["min_green_s"] for s in desc["stages"]}
        self.stage_det: Dict[str, List[str]] = {}
        for st in desc["stages"]:
            groups = {g for g in st["groups"] if g in vehicle_groups}
            dets = [d["id"] for d in desc["detectors"] if groups.intersection(d.get("groups") or [])]
            if dets:
                self.stage_det[st["id"]] = dets
        self.demand: Dict[str, int] = {}
        self.taken = False


class Episode:
    def __init__(self, describe: dict):
        self.sites = {d["id"]: Site(d) for d in describe["intersections"]}

    def tick(self, tick: dict) -> List[dict]:
        out = []
        for it in tick["intersections"]:
            s = self.sites.get(it["id"])
            if s is None:
                continue
            counts = {d["id"]: d["count"] for d in it["detectors"]}
            present = {d["id"]: d["presence"] for d in it["detectors"]}
            stage, in_trans = it["stage"], it["in_transition"]
            for st, dets in s.stage_det.items():
                if st == stage and not in_trans:
                    s.demand[st] = 0
                    continue
                for d in dets:
                    s.demand[st] = s.demand.get(st, 0) + counts.get(d, 0)
                    if present.get(d) and s.demand[st] == 0:
                        s.demand[st] = 1
            if not s.taken or it["mode"] not in ("adapter", "manual", "off"):
                s.taken = True
                out.append({"intersection": it["id"], "action": "hold"})
                continue
            if in_trans or it["stage_elapsed_s"] < s.min_green.get(stage, 0):
                continue
            if any(counts.get(d, 0) > 0 or present.get(d) for d in s.stage_det.get(stage, [])):
                continue  # no gap yet
            best, most = "", 0
            for st in s.desc["stages"]:
                if st["id"] != stage and s.demand.get(st["id"], 0) > most:
                    best, most = st["id"], s.demand[st["id"]]
            if best:
                out.append({"intersection": it["id"], "action": "goto_stage", "stage": best})
        return out

    def end(self, end: dict) -> None:
        pass


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--replay", help="replay a recorded cap-*.jsonl(.gz) file")
    args = ap.parse_args(argv)
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(message)s")
    if args.replay:
        with open_recording(args.replay) as f:
            res = replay(f, Episode)
        print(f"replayed {res.ticks} ticks: {res.commands} commands, {res.different} ticks differ from the recording")
        return 0
    conn = nats_lite.connect(os.environ.get("NATS_URL", "nats://127.0.0.1:4222"),
                             user=os.environ.get("NATS_USER", ""), password=os.environ.get("NATS_PASSWORD", ""),
                             name="cap-example-python",
                             inbox_prefix="_INBOX." + os.environ.get("NATS_USER", "").replace(":", "_"))
    client = Client(conn, os.environ.get("CAP_ADAPTER_ID", "example"), os.environ["CAP_ADAPTER_KEY"], Episode,
                    tenant=os.environ.get("XACT_TENANT", "default"), scope=os.environ.get("XACT_SCOPE", "default"),
                    name="Example vehicle-actuated (Python)", version="1.0.0")
    try:
        client.run()
    except KeyboardInterrupt:
        pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
