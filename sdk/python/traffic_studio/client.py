"""REST client and batch helpers (API-03). Standard library only; pandas is
used for data frames when it is installed."""

from __future__ import annotations

import csv
import io
import json
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from typing import Any, Callable, Dict, Iterable, List, Optional, Sequence


class ApiError(Exception):
    """An operation failed. ``code`` is the service's error code."""

    def __init__(self, code: str, message: str, status: int = 0):
        super().__init__(message)
        self.code, self.status = code, status


def _frame(rows: List[dict], columns: Optional[Sequence[str]] = None):
    try:
        import pandas as pd  # type: ignore
    except ImportError:
        return rows
    return pd.DataFrame(rows, columns=list(columns) if columns else None)


class Studio:
    """A connection to Traffic Studio.

    ``base_url`` is the service behind XACT's application proxy, for example
    ``https://xact.example.com/xact/traffic``; ``token`` is an XACT bearer
    token with Traffic Studio permissions. In development (TRAFFIC_DEV_MODE)
    the service itself, e.g. ``http://127.0.0.1:8093/traffic``, accepts the
    token ``dev``.
    """

    def __init__(self, base_url: str, token: str, timeout: float = 60.0):
        self.base = base_url.rstrip("/")
        self.token = token
        self.timeout = timeout

    # ---- transport ----

    def _request(self, method: str, path: str, body: Optional[bytes] = None, headers: Optional[dict] = None):
        h = {"Authorization": "Bearer " + self.token}
        h.update(headers or {})
        req = urllib.request.Request(self.base + path, data=body, method=method, headers=h)
        try:
            return urllib.request.urlopen(req, timeout=self.timeout)
        except urllib.error.HTTPError as e:
            try:
                err = json.loads(e.read() or b"{}").get("error") or {}
            except ValueError:
                err = {}
            if isinstance(err, str):
                err = {"message": err}
            raise ApiError(err.get("code", "http_%d" % e.code), err.get("message", str(e)), e.code) from None

    def op(self, name: str, payload: Optional[dict] = None, request_id: Optional[str] = None) -> Any:
        """Run an operation (see the service manifest for the list) and return its data."""
        headers = {"Content-Type": "application/json"}
        if request_id:
            headers["Idempotency-Key"] = request_id
        with self._request("POST", "/api/v1/ops/" + urllib.parse.quote(name), json.dumps(payload or {}).encode(), headers) as r:
            out = json.loads(r.read())
        if not out.get("ok"):
            err = out.get("error") or {}
            raise ApiError(err.get("code", "error"), err.get("message", "request failed"))
        return out.get("data")

    def get(self, path: str) -> bytes:
        with self._request("GET", path) as r:
            return r.read()

    # ---- lookups ----

    def networks(self) -> List[dict]:
        return self.op("list_networks")["networks"]

    def network(self, name_or_id: str) -> dict:
        for n in self.networks():
            if name_or_id in (n["id"], n["name"], n.get("device_name")):
                return n
        raise ApiError("not_found", "no network %r" % name_or_id)

    def scenarios(self, network: str) -> List[dict]:
        return self.op("list_scenarios", {"network_id": self.network(network)["id"]})["scenarios"]

    def scenario(self, network: str, name_or_id: str) -> dict:
        for s in self.scenarios(network):
            if name_or_id in (s["id"], s["name"]):
                return s
        raise ApiError("not_found", "no scenario %r" % name_or_id)

    # ---- batches (API-03) ----

    def queue_comparison(self, scenario_id: str, variants: Iterable[dict] = (), seeds: Sequence[int] = (1, 2, 3),
                         include_scenario_control: bool = True, name: str = "") -> dict:
        """Queue a batch comparing control variants over seeds.

        ``variants`` are ``{"name": ..., "control": {...}}`` dicts (or names of
        variants already on the scenario). New variants are saved on the
        scenario first, so the batch and its results stay reproducible.
        """
        sc = self.op("get_scenario", {"id": scenario_id})
        have = {v["name"] for v in (sc.get("variants") or [])}
        new = [v for v in variants if isinstance(v, dict) and v.get("name") not in have]
        if new:
            sc = self.op("update_scenario", {"id": scenario_id, "revision": sc["revision"],
                                             "changes": {"variants": list(sc.get("variants") or []) + new}}, request_id=str(uuid.uuid4()))
        names = [v["name"] if isinstance(v, dict) else v for v in variants]
        if include_scenario_control:
            names = [""] + names
        return self.op("start_batch", {"scenario_id": scenario_id, "seeds": list(seeds), "variants": names, "name": name},
                       request_id=str(uuid.uuid4()))

    def batch(self, batch_id: str) -> dict:
        return self.op("get_batch", {"id": batch_id})

    def wait_batch(self, batch_id: str, timeout_s: float = 3600, poll_s: float = 5,
                   progress: Optional[Callable[[dict], None]] = None) -> dict:
        """Wait until a batch finishes; returns the batch. Raises TimeoutError."""
        deadline = time.monotonic() + timeout_s
        while True:
            b = self.batch(batch_id)
            if progress:
                progress(b)
            if b["state"] in ("completed", "failed", "cancelled"):
                return b
            if time.monotonic() > deadline:
                raise TimeoutError("batch %s still %s after %.0f s" % (batch_id, b["state"], timeout_s))
            time.sleep(poll_s)

    def runs_frame(self, batch_id: str):
        """One row per run of a batch: variant, seed, state and the run summary."""
        rows = []
        for it in self.batch(batch_id)["items"]:
            row = {"variant": it.get("variant") or "scenario", "seed": it.get("seed"), "run_id": it.get("run_id"), "state": it.get("state")}
            if it.get("run_id") and it.get("state") == "completed":
                row.update(self.op("get_run", {"id": it["run_id"]})["run"].get("summary") or {})
            rows.append(row)
        return _frame(rows)

    def comparison_frame(self, batch_id: str, baseline: str = ""):
        """The comparison table: one row per measure and variant with mean,
        95% confidence interval, difference from the baseline and p-value."""
        cmp = self.op("compare_runs", {"batch_id": batch_id, "baseline": baseline})
        labels = [g["label"] for g in cmp["groups"]]
        rows = []
        for m in cmp["table"]:
            for label, v in zip(labels, m["groups"]):
                rows.append({"measure": m["metric"], "label": m["label"], "unit": m["unit"], "variant": label,
                             "mean": v["mean"], "ci95": v["ci95"], "diff": v["diff"], "diff_pct": v["diff_pct"],
                             "p": v["p"], "significant": v["significant"]})
        return _frame(rows)

    def series_frame(self, run_id: str, obj: str = "network", obj_id: str = "", interval_s: float = 0):
        """Time series of a run's measures for the network, an intersection,
        approach, link or detector."""
        res = self.op("get_results", {"run_id": run_id, "object": obj, "id": obj_id, "interval_s": interval_s})
        start, step = res.get("start_s", 0), res.get("interval_s", 60)
        series = res.get("series") or {}
        n = max((len(v) for v in series.values()), default=0)
        rows = [{"time_s": start + i * step, **{k: (v[i] if i < len(v) else None) for k, v in series.items()}} for i in range(n)]
        return _frame(rows)

    def export_frame(self, run_id: str, kind: str):
        """A run's CSV export (links, intersections, approaches, detectors,
        trips, …) as a data frame."""
        raw = self.get("/api/v1/runs/%s/export/%s" % (run_id, urllib.parse.quote(kind))).decode("utf-8")
        try:
            import pandas as pd  # type: ignore
            return pd.read_csv(io.StringIO(raw))
        except ImportError:
            return list(csv.DictReader(io.StringIO(raw)))

    def report_pdf(self, run_id: str = "", batch_id: str = "", path: str = "") -> bytes:
        """A PDF report for a run, or the comparison of a batch (RES-07)."""
        if run_id:
            data = self.get("/api/v1/runs/%s/report.pdf" % run_id)
        else:
            data = self.get("/api/v1/comparisons/report.pdf?batch_id=" + urllib.parse.quote(batch_id))
        if path:
            with open(path, "wb") as f:
                f.write(data)
        return data
