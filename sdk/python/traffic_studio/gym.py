"""Gymnasium environment for training signal controllers (CTL-16).

The environment is a CAP adapter: ``reset`` starts a headless run of a
scenario with the adapter in control, and every ``step`` answers one control
tick. The service keeps every safety rule (minimum and maximum green,
intergreens, permitted transitions), so any action is safe to try.

    from traffic_studio import Studio
    from traffic_studio.gym import TrafficSignalEnv

    env = TrafficSignalEnv(Studio(url, token), scenario_id, adapter_id="rl", adapter_key=key,
                           nats_url="nats://xact:4222", nats_user="app:traffic_cap_rl", nats_password=pw)
    obs, info = env.reset(seed=1)
    for _ in range(1000):
        obs, reward, terminated, truncated, info = env.step(env.action_space.sample())
        if terminated or truncated:
            obs, info = env.reset()
    env.close()

Observation (one block per controlled intersection, concatenated): the
current stage one-hot, time in stage (minutes, capped at 2), whether a
transition is under way, and per detector its occupancy (0..1) and count in
the interval (scaled by 1/10), padded to ``max_detectors``.

Action: for each intersection, the index of the stage to run (its stages in
``describe`` order). Asking for the current stage holds it.

Reward: ``queue`` (default) is minus the vehicles stopped on the approaches,
``waiting`` minus the vehicle-seconds stopped in the interval, ``throughput``
the vehicles that left the approaches. All come from the tick's measures,
which are true values whatever the scenario's observability.

``gymnasium`` and ``numpy`` are used when installed; without them the
environment still runs, with list observations and minimal spaces.
"""

from __future__ import annotations

import json
import queue
import random
import threading
import uuid
from typing import Any, Dict, List, Optional, Sequence, Tuple

from traffic_cap import nats_lite
from traffic_cap.client import Client

from .client import ApiError, Studio

try:  # pragma: no cover - depends on the environment
    import gymnasium as _gym
    from gymnasium import spaces as _spaces
    _Base = _gym.Env
except ImportError:  # minimal stand-ins with the same interface
    _gym = None

    class _Base:  # type: ignore[no-redef]
        metadata: Dict[str, Any] = {}

        def reset(self, *, seed=None, options=None):
            if seed is not None:
                self.np_random = random.Random(seed)

        def close(self):
            pass

    class _Box:
        def __init__(self, low, high, shape, dtype=float):
            self.low, self.high, self.shape, self.dtype = low, high, shape, dtype

        def sample(self):
            return [random.uniform(self.low, self.high) for _ in range(self.shape[0])]

        def contains(self, x):
            return len(x) == self.shape[0] and all(self.low <= v <= self.high for v in x)

    class _MultiDiscrete:
        def __init__(self, nvec):
            self.nvec = list(nvec)
            self.shape = (len(self.nvec),)

        def sample(self):
            return [random.randrange(n) for n in self.nvec]

        def contains(self, x):
            return len(x) == len(self.nvec) and all(0 <= int(a) < n for a, n in zip(x, self.nvec))

    class _spaces:  # type: ignore[no-redef]
        Box = _Box
        MultiDiscrete = _MultiDiscrete

try:  # pragma: no cover
    import numpy as _np
except ImportError:
    _np = None

REWARDS = ("queue", "waiting", "throughput")


class _Inbox(Client):
    """A CAP client that queues control messages for the environment
    instead of answering them on the NATS reader thread, so a slow learner
    never blocks the connection."""

    def __init__(self, *args, **kwargs):
        super().__init__(*args, factory=lambda d: None, **kwargs)
        self.messages: "queue.Queue[Tuple[dict, Any]]" = queue.Queue()

    def _dispatch(self, msg) -> None:
        try:
            m = json.loads(msg.data)
        except ValueError:
            return
        if m.get("type") in ("describe", "end"):
            msg.respond(b'{"type":"ready"}')
        self.messages.put((m, msg))


class TrafficSignalEnv(_Base):
    metadata = {"render_modes": []}

    def __init__(self, studio: Studio, scenario_id: str, adapter_id: str, adapter_key: str,
                 nats_url: str = "nats://127.0.0.1:4222", nats_user: str = "", nats_password: str = "",
                 tenant: str = "default", scope: str = "default", intersections: Optional[Sequence[str]] = None,
                 reward: str = "queue", max_detectors: int = 16, max_steps: int = 0, tick_timeout_s: float = 120.0,
                 deadline_s: float = 60.0, connection: Optional[nats_lite.Connection] = None):
        if reward not in REWARDS:
            raise ValueError("reward must be one of %s" % ", ".join(REWARDS))
        self.studio, self.scenario_id = studio, scenario_id
        self.adapter_id, self.reward_kind = adapter_id, reward
        self.only = list(intersections) if intersections else None
        self.max_detectors, self.max_steps = max_detectors, max_steps
        self.tick_timeout_s, self.deadline_s = tick_timeout_s, deadline_s
        self.conn = connection or nats_lite.connect(nats_url, user=nats_user, password=nats_password, name="traffic-gym",
                                                    inbox_prefix="_INBOX." + nats_user.replace(":", "_") if nats_user else "_INBOX")
        self.client = _Inbox(self.conn, adapter_id, adapter_key, tenant=tenant, scope=scope,
                             name="Gymnasium environment", version="1.0.0")
        self.client.hello()
        self._serve = threading.Thread(target=self.client.run, name="traffic-gym-adapter", daemon=True)
        self._serve.start()
        self.run_id: Optional[str] = None
        self.sites: List[dict] = []
        self.pending = None  # the tick message awaiting our commands
        self.taken: set = set()
        self.steps = 0
        self.last_tick: Optional[dict] = None
        self.observation_space = None
        self.action_space = None
        self._seed: Optional[int] = None

    # ---- run lifecycle ----

    def _next(self, kinds=("tick", "end")) -> Tuple[dict, Any]:
        while True:
            try:
                m, msg = self.client.messages.get(timeout=self.tick_timeout_s)
            except queue.Empty:
                raise TimeoutError("no message from the run within %.0f s" % self.tick_timeout_s) from None
            if m.get("run_id") != self.run_id:
                if m.get("type") == "tick":  # a run we no longer serve
                    msg.respond(json.dumps({"type": "commands", "seq": m["seq"], "commands": []}).encode())
                continue
            if m.get("type") in kinds:
                return m, msg

    def _stop_run(self) -> None:
        if self.pending is not None:
            m, msg = self.pending
            msg.respond(json.dumps({"type": "commands", "seq": m["seq"], "commands": []}).encode())
            self.pending = None
        if self.run_id:
            try:
                self.studio.op("control_session", {"run_id": self.run_id, "action": "stop"}, request_id=str(uuid.uuid4()))
            except ApiError:
                pass  # already finished
        self.run_id = None

    def reset(self, *, seed: Optional[int] = None, options: Optional[dict] = None):
        super().reset(seed=seed)
        self._stop_run()
        if seed is not None:
            self._seed = seed
        elif self._seed is not None:
            self._seed += 1
        ctl: Dict[str, Any] = {"deadline_s": self.deadline_s, "missed_limit": 1000}
        if self.only:
            ctl["assignments"] = [{"intersection": i, "controller": self.adapter_id} for i in self.only]
        else:
            ctl["default"] = self.adapter_id
        payload: Dict[str, Any] = {"scenario_id": self.scenario_id, "speed": 0, "headless": True, "control": ctl}
        if self._seed is not None:
            payload["seed"] = self._seed
        run = self.studio.op("start_session", payload, request_id=str(uuid.uuid4()))
        self.run_id = run["id"]
        describe, _ = self._next(("describe",))
        sites = describe["intersections"]
        if self.only:
            sites = [s for s in sites if s["id"] in self.only]
        if not sites:
            raise RuntimeError("the adapter controls no intersection in this scenario")
        if self.sites and [s["id"] for s in sites] != [s["id"] for s in self.sites]:
            raise RuntimeError("the controlled intersections changed between episodes")
        self.sites = sites
        self.stage_index = [{st["id"]: k for k, st in enumerate(s["stages"])} for s in sites]
        size = sum(len(s["stages"]) + 2 + 2 * self.max_detectors for s in sites)
        if self.observation_space is None:
            dtype = _np.float32 if _np is not None else float
            self.observation_space = _spaces.Box(0.0, 1.0e3, shape=(size,), dtype=dtype)
            self.action_space = _spaces.MultiDiscrete([len(s["stages"]) for s in sites])
        self.taken, self.steps = set(), 0
        tick, msg = self._next(("tick",))
        self.pending = (tick, msg)
        self.last_tick = tick
        return self._observe(tick), {"run_id": self.run_id, "sim_time": tick["sim_time"]}

    def close(self):
        self._stop_run()
        self.client.stop()
        try:
            self.conn.close()
        except Exception:
            pass

    # ---- stepping ----

    def _observe(self, tick: dict):
        by_id = {it["id"]: it for it in tick.get("intersections", [])}
        obs: List[float] = []
        for s, index in zip(self.sites, self.stage_index):
            it = by_id.get(s["id"], {})
            one_hot = [0.0] * len(s["stages"])
            if it.get("stage") in index:
                one_hot[index[it["stage"]]] = 1.0
            obs += one_hot
            obs.append(min(float(it.get("stage_elapsed_s", 0)) / 60.0, 2.0))
            obs.append(1.0 if it.get("in_transition") else 0.0)
            dets = (it.get("detectors") or [])[: self.max_detectors]
            for d in dets:
                obs += [float(d.get("occupancy", 0)), float(d.get("count", 0)) / 10.0]
            obs += [0.0, 0.0] * (self.max_detectors - len(dets))
        return _np.asarray(obs, dtype=_np.float32) if _np is not None else obs

    def _reward(self, tick: dict) -> float:
        total = 0.0
        ids = {s["id"] for s in self.sites}
        for it in tick.get("intersections", []):
            if it["id"] not in ids:
                continue
            m = it.get("measures") or {}
            if self.reward_kind == "queue":
                total -= m.get("queue_veh", 0)
            elif self.reward_kind == "waiting":
                total -= m.get("waiting_s", 0)
            else:
                total += m.get("throughput", 0)
        return float(total)

    def _commands(self, tick: dict, action) -> List[dict]:
        by_id = {it["id"]: it for it in tick.get("intersections", [])}
        out = []
        for k, s in enumerate(self.sites):
            it = by_id.get(s["id"])
            if it is None:
                continue
            if s["id"] not in self.taken or it.get("mode") not in ("adapter", "manual", "off"):
                self.taken.add(s["id"])
                out.append({"intersection": s["id"], "action": "hold"})
                continue
            want = s["stages"][int(action[k]) % len(s["stages"])]["id"]
            if want != it.get("stage") and not it.get("in_transition"):
                out.append({"intersection": s["id"], "action": "goto_stage", "stage": want})
        return out

    def step(self, action):
        if self.pending is None:
            raise RuntimeError("call reset() first")
        tick, msg = self.pending
        msg.respond(json.dumps({"type": "commands", "seq": tick["seq"], "commands": self._commands(tick, action)}).encode())
        self.pending = None
        self.steps += 1
        nxt, msg = self._next()
        if nxt["type"] == "end":
            self.run_id = None
            return self._observe(self.last_tick), 0.0, True, False, {"reason": nxt.get("reason", ""), "sim_time": self.last_tick["sim_time"]}
        self.pending = (nxt, msg)
        self.last_tick = nxt
        truncated = bool(self.max_steps and self.steps >= self.max_steps)
        info = {"sim_time": nxt["sim_time"], "run_id": self.run_id,
                "commands": [it.get("last_command") for it in nxt.get("intersections", []) if it.get("last_command")]}
        return self._observe(nxt), self._reward(nxt), False, truncated, info
