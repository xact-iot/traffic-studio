"""Serve the stage with the most waiting traffic: the adapter written in
episode 9 of the video tutorials.

After minimum green, an intersection keeps its stage while its detectors
still see traffic, then moves to the stage whose detectors see the most.
Two rules keep it fair: a stage with traffic that no detector covers is
always treated as waiting (otherwise it would never be served), and a stage
that has waited 90 seconds goes next. Safety (minimum and maximum greens,
intergreens) is the service's job.

    PYTHONPATH=sdk/python CAP_ADAPTER_ID=most_waiting CAP_ADAPTER_KEY=... \\
    NATS_URL=nats://127.0.0.1:4223 NATS_USER=app:traffic_cap_dev NATS_PASSWORD=dev \\
    python3 docs/video/adapters/most_waiting.py

To check a new version against a run's recorded exchange, without the
service (outputs/cap-most_waiting.jsonl.gz in the run's folder):

    PYTHONPATH=sdk/python python3 docs/video/adapters/most_waiting.py --replay cap-most_waiting.jsonl.gz
"""
import os
import sys

from traffic_cap import nats_lite
from traffic_cap.client import Client
from traffic_cap.replay import open_recording, replay

MAX_WAIT_S = 90


class Junction:
    def __init__(self, d):  # one intersection from the describe message
        traffic = {g["id"] for g in d["signal_groups"] if g.get("type", "traffic") == "traffic"}
        detected = {g for det in d["detectors"] for g in det.get("groups") or []}
        self.min_green = {s["id"]: s["min_green_s"] for s in d["stages"]}
        self.detectors, self.blind = {}, set()
        for s in d["stages"]:
            groups = traffic.intersection(s["groups"])
            self.detectors[s["id"]] = [det["id"] for det in d["detectors"]
                                       if groups.intersection(det.get("groups") or [])]
            if groups - detected:
                self.blind.add(s["id"])  # traffic no detector sees: always waiting
        self.served = {}
        self.taken = False


class Episode:
    def __init__(self, describe):
        self.junctions = {d["id"]: Junction(d) for d in describe["intersections"]}

    def tick(self, tick):
        now, commands = tick["sim_time"], []
        for it in tick["intersections"]:
            j = self.junctions[it["id"]]
            seen = {d["id"]: d["count"] + d["presence"] for d in it["detectors"]}
            waiting = {s: sum(seen.get(d, 0) for d in dets) + (s in j.blind)
                       for s, dets in j.detectors.items()}
            stage = it["stage"]
            j.served[stage] = now
            if not j.taken or it["mode"] != "adapter":
                j.taken = True  # take control with a hold
                j.served = {s: now for s in j.detectors}
                commands.append({"intersection": it["id"], "action": "hold"})
                continue
            if it["in_transition"] or it["stage_elapsed_s"] < j.min_green.get(stage, 0):
                continue
            others = [s for s in waiting if s != stage and waiting[s] > 0]
            overdue = [s for s in others if now - j.served[s] >= MAX_WAIT_S]
            if overdue:
                nxt = max(overdue, key=lambda s: now - j.served[s])
            elif waiting[stage] == 0 and others:
                nxt = max(others, key=lambda s: waiting[s])
            else:
                continue  # traffic still coming: keep the green
            commands.append({"intersection": it["id"], "action": "goto_stage", "stage": nxt})
        return commands

    def end(self, end):
        pass


if __name__ == "__main__":
    if sys.argv[1:2] == ["--replay"]:
        with open_recording(sys.argv[2]) as f:
            res = replay(f, Episode)
        print(f"{res.ticks} ticks replayed; {res.different} differ from the recording")
        sys.exit(0)
    user = os.environ["NATS_USER"]
    conn = nats_lite.connect(os.environ.get("NATS_URL", "nats://127.0.0.1:4222"), user=user,
                             password=os.environ["NATS_PASSWORD"], name="most-waiting",
                             inbox_prefix="_INBOX." + user.replace(":", "_"))
    Client(conn, os.environ["CAP_ADAPTER_ID"], os.environ["CAP_ADAPTER_KEY"], Episode,
           name="Most waiting first", version="1.0").run()
