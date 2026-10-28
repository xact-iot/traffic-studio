# Control Adapter Protocol (CAP) v1

A **control adapter** is an external control strategy, written in any language. Traffic Studio describes the intersections assigned to the adapter when a run starts. Every control interval it sends a **tick** with signal and detector state, and it applies the stage **commands** the adapter returns. Every command passes the safety supervisor, which enforces minimum and maximum greens, intergreens and permitted stage moves. An adapter therefore chooses stages; it cannot produce an unsafe signal sequence.

The schema in [cap-v1.schema.json](cap-v1.schema.json) is authoritative. It is generated from the Go SDK types in `sdk/go/cap`.

## Setting up an adapter

1. **Register it.** In Traffic Studio, choose **Adapters → Register**, or call the `create_adapter` operation (needs `admin`). Pick an ID such as `maxpressure` (lowercase letters, digits and underscores). The service returns the **adapter key** once; store it like a password. Only a hash is kept, and **Rotate key** issues a new one.
2. **Give it a NATS account.** XACT loads service accounts from the manifest at startup. Add the `manifest_service` block shown at registration to the `services` list in `plugins/applications/traffic.json`. For an adapter with ID `example` on tenant and scope `default`, it looks like this:

   ```json
   {
     "username": "app:traffic_cap_example",
     "password_env": "TRAFFIC_CAP_EXAMPLE_PASSWORD",
     "publish": ["xact.app.v1.default.traffic.default.ingest.example"],
     "subscribe": ["xact.app.v1.default.traffic.default.request.ctl_example",
                   "_INBOX.app_traffic_cap_example.>"]
   }
   ```

   Set `TRAFFIC_CAP_EXAMPLE_PASSWORD` in XACT's environment (for example `server/.env`), then restart XACT.
3. **Run the adapter** with that NATS user and password, inbox prefix `_INBOX.app_traffic_cap_example`, and the adapter key. It says hello and then sends heartbeats. The Adapters panel shows it as connected.
4. **Assign it** in a scenario's **Control** settings, to all intersections or to selected ones, and start a run. A run whose adapter is disabled, unknown or not connected is refused with the reason.

## Developing without XACT

The development harness (`dev/run-dev.sh`) can run its own NATS server for adapters: set `TRAFFIC_DEV_NATS=127.0.0.1:4223`. Register the adapter as above to get its key, then connect to `nats://127.0.0.1:4223` as `app:traffic_cap_dev` with password `dev` and inbox prefix `_INBOX.app_traffic_cap_dev`, whatever the adapter's ID. The Adapters panel shows these details. The setting is refused outside development mode.

```bash
PYTHONPATH=sdk/python CAP_ADAPTER_ID=most_waiting CAP_ADAPTER_KEY=... \
NATS_URL=nats://127.0.0.1:4223 NATS_USER=app:traffic_cap_dev NATS_PASSWORD=dev \
python3 docs/video/adapters/most_waiting.py
```

## Messages

| Direction | Subject | Message | Reply |
| --- | --- | --- | --- |
| adapter → service | `…traffic.{scope}.ingest.{id}` (request) | `hello` | `welcome`, or `error` with the reason |
| adapter → service | `…traffic.{scope}.ingest.{id}` (publish) | `heartbeat` | none |
| service → adapter | `…traffic.{scope}.request.ctl_{id}` | `describe` when a run starts | `ready` (set `error` to decline the run) |
| service → adapter | same | `tick` every control interval | `commands` |
| service → adapter | same | `end` when the run finishes | `ready` |

`hello` and `heartbeat` carry the key in the `X-Traffic-Adapter-Key` header. The service refuses unknown or disabled adapters, wrong keys and other protocol versions.

**describe** lists, per intersection: signal groups with their approach and lanes; stages with effective minimum and maximum greens; permitted stage moves (none listed means all moves are permitted); plans; detectors with lane, position, purpose and the signal groups they serve; neighbouring signalized intersections with distance and free-flow travel time; the timing (amber, all-red, red-amber); and capabilities.

**tick** gives, per intersection:

- the current stage, the stage it is moving to, elapsed green time, mode and plan;
- each signal group's aspect: `green`, `amber`, `red`, `red_amber` or `off`;
- detector counts since the previous tick, occupancy (0 to 1), presence and speed;
- faults such as `comms_loss`;
- the result of the adapter's last command (`accepted`, `deferred` with `applies_in_s`, or `rejected` with a reason);
- `measures`: queue, vehicles, waiting time and throughput on the approaches. These are true values for use as rewards, not observations.

With `ground_truth` observability, a tick also includes per-approach vehicle counts, queues and speeds.

**Modes.** `normal` means the intersection runs its own plan. It becomes `adapter` once a command takes control. It is `fallback` after the adapter failed, `manual` while a user holds it, and `off` when signals are dark (injected fault).

**Commands:**

| Action | Effect |
| --- | --- |
| `goto_stage` | Move to `stage` as soon as the rules allow. Before minimum green the move is `deferred`; prohibited moves are `rejected`. |
| `hold` | Stay in the current stage. At maximum green the stage advances anyway, which counts as an intervention. |
| `extend` | Add `seconds` to the current plan green, capped at maximum green. |
| `set_plan` | Use stored plan `plan` from the next cycle. |
| `release` | Hand back to the local plan. |

Taking control needs one command, typically `hold`. After that the intersection stays in `adapter` mode, holding its stage, until the next command.

## Synchronization

- **Lockstep** (default): the simulation waits each interval for every adapter's reply, up to the deadline (default 2 s wall time). Runs are deterministic: the same scenario, seed and adapter logic give the same results.
- **Real time** (`sync: realtime` in the scenario's control settings): ticks do not block the simulation, and a reply applies at the next step.

After the configured number of consecutive missed deadlines (default 3), the adapter's intersections switch to their fallback plans and the run logs `adapter_fallback`. When it answers in time again, control returns and the run logs `adapter_recovered`.

## SDKs

- **Go:** `sdk/go/cap` provides `Client`, `Replay` and the message types. A runnable example is in `sdk/go/cap/example/cmd/cap-example`.
- **Python** (standard library only, Python 3.9+): `sdk/python/traffic_cap`. The example runs with `python -m traffic_cap.example`.

Both examples implement the same simple vehicle-actuated strategy: they gap out after minimum green to the stage with the most waiting demand.

## Local test harness

Every run with an external adapter records its exchange as `outputs/cap-<id>.jsonl.gz` in the run's folder (up to 3,600 ticks). Replaying the recording feeds the same describe and ticks to your adapter without a service or NATS, and reports the ticks where your commands differ from the recorded ones:

```bash
go run ./sdk/go/cap/example/cmd/cap-example -replay cap-example.jsonl.gz
```

```bash
python -m traffic_cap.example --replay cap-example.jsonl.gz
```

Replay matches only while the adapter's commands stay the same. After the first difference, the recorded ticks no longer reflect your decisions, so use it as a regression test and for debugging, not for evaluation.

## Scripting and Gymnasium (API-03, CTL-16)

`traffic_studio.Studio` calls any service operation over REST at `POST {base}/api/v1/ops/{op}` with an XACT bearer token (`base` is the proxy URL, e.g. `https://xact.example.com/xact/traffic`). An `Idempotency-Key` header makes write retries safe. Helpers queue a comparison batch (`queue_comparison`), wait for it (`wait_batch`) and return results as pandas data frames (`comparison_frame`, `runs_frame`, `series_frame`, `export_frame`), or lists of dicts without pandas.

`traffic_studio.gym.TrafficSignalEnv` is a CAP adapter driven by Gymnasium's `reset` and `step`. Register an adapter (and its NATS account) as for any adapter, then:

```python
from traffic_studio import Studio
from traffic_studio.gym import TrafficSignalEnv
env = TrafficSignalEnv(Studio(base, token), scenario_id, adapter_id="rl", adapter_key=key,
                       nats_url=nats, nats_user="app:traffic_cap_rl", nats_password=pw, reward="queue")
```

`reset` starts a headless lockstep run of the scenario with the adapter controlling every intersection (or `intersections=[...]`), with a 60-second tick deadline so learning updates do not cause fallbacks. Observations are the stage, time in stage, transition flag and detector occupancy and counts; actions are stage indexes; rewards are minus the stopped vehicles (`queue`), minus waiting time (`waiting`) or throughput. The service enforces all safety rules, so any action is safe. Install `gymnasium` and `numpy` (`pip install ./sdk/python[gym]`) for standard spaces.
