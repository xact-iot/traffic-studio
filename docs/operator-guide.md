# Traffic Studio operator guide

This guide covers installing, configuring and running the `traffic-studio` service with XACT. The design is in [feature-specification.md](feature-specification.md).

## Components

| Component | Where | Purpose |
| --- | --- | --- |
| `traffic-studio` service | this repository, `cmd/traffic-studio` | Imports, simulations, live stream, RTDB publishing |
| SUMO 1.28 | system package | Simulation (`sumo`), network conversion (`netconvert`), routing (`duarouter`) |
| Application manifest | `plugins/applications/traffic.json` | Registers the app, its permissions, operations and NATS service account in XACT |
| Studio widget | `plugins/widgets/traffic-studio/traffic-studio.js` | The UI, placed on an XACT dashboard |
| XACT application proxy | XACT server | Forwards `/xact/traffic/*` (REST and the live WebSocket) to the service |

## 1. Install SUMO

Install SUMO 1.28 from the [SUMO downloads page](https://sumo.dlr.de/docs/Downloads.php) (not the Docker image). Only `sumo`, `netconvert` and `duarouter` are needed; the GUI and Python tools are not. On Ubuntu, the SUMO PPA provides the `sumo` package. Check the version:

```bash
sumo --version
```

Each release of the service is pinned to one SUMO version (NFR-71). The service reports not ready when the version differs. If the binaries are not on `PATH`, set `TRAFFIC_SUMO_BIN` or `SUMO_HOME`.

## 2. Build

Go 1.25 or later is required.

```bash
go build -o build/traffic-studio ./cmd/traffic-studio
```

`./start-traffic-studio.sh --build` builds and starts in one step.

## 3. Register the application in XACT

1. Copy the manifest and widget into XACT's plugin directory:
   - `plugins/applications/traffic.json` → `PLUGIN_DIR/applications/traffic.json`
   - `plugins/widgets/traffic-studio/traffic-studio.js` → `PLUGIN_DIR/widgets/traffic-studio.js`
   - `plugins/widgets/traffic-studio/traffic-dashboards.js` → `PLUGIN_DIR/widgets/traffic-dashboards.js` (the dashboard widgets: intersection status, corridor travel time, network KPIs, time-space)
   - `plugins/map-layer/traffic-live.js` → `PLUGIN_DIR/map-layer/traffic-live.js`. This is required: it is the live module the widget uses, and it also adds the **Traffic (live simulation)** layer type to XACT's Area Map.
2. Replace `default` in the manifest's service subjects with your tenant and scope when they differ.
3. In the XACT server's `.env`, set `TRAFFIC_NATS_PASSWORD` to a long random secret. The service uses the same value.
4. Restart XACT. It loads service accounts at startup.
5. In XACT, grant roles the `traffic-studio` permissions:

   | Permission | Allows |
   | --- | --- |
   | `view` | Watch simulations and see results |
   | `operate` | Also start and control simulations |
   | `engineer` | Also import networks and edit scenario timing |
   | `admin` | Also delete networks and read the audit log |

6. The manifest's `http` block configures XACT's application proxy (XACT reads it at startup):

   ```json
   "http": {"prefix": "traffic", "upstream": "http://127.0.0.1:8093", "max_body_mb": 210,
            "timeout_seconds": 120, "websocket_paths": ["/ws"]}
   ```

   XACT forwards `/xact/traffic/...` to the service's `/traffic/...`. REST calls need a valid XACT session, and the Authorization header is passed on so the service can recheck it. Upgrades on `/ws` skip XACT's login but must come from XACT's own origin; the service then checks its single-use ticket. Change `upstream` if the service listens elsewhere. Keep `max_body_mb` above `TRAFFIC_MAX_UPLOAD_MB`.
7. Hard-refresh the dashboard (Ctrl+Shift+R), add the **Traffic Studio** widget from the Custom category, and size it to most of the page.

When the widget or manifest changes, copy the files again and hard-refresh. Restart XACT when the manifest's service account or `http` block changes.

The service account's permissions cover:

- the operations;
- RTDB ingest and delete under `TRAFFIC`;
- control adapters' hello messages on `…traffic.<scope>.ingest.*`, and tick requests to adapters on `…request.*`;
- XACT events on `xact.internal.event_request.<tenant>.traffic`.

Events need the XACT application event relay (XACT branch `traffic-studio`). Without it, XACT rejects the manifest's event subject, so install both together.

**Area Map layer.** In an Area Map widget, add a layer of item type *plugin*, plugin type **Traffic (live simulation)**, and enter the network's name. The layer shows that network's running simulation: vehicles, signal heads, congestion and incidents. It needs the `view` permission.

**Control adapters.** Each external adapter needs its own NATS account in the manifest's `services` list and a password variable in XACT's environment. Registering the adapter in Traffic Studio shows the exact block to add. Restart XACT afterwards. See [cap/README.md](cap/README.md).

## 4. Configure the service

Copy `.env.example` to `.env`, then restrict it with `chmod 600 .env`. The main settings:

| Variable | Default | Notes |
| --- | --- | --- |
| `NATS_URL` | `nats://127.0.0.1:4222` | XACT's NATS |
| `NATS_USER`, `NATS_PASSWORD` | `app:traffic` | Scoped account from the manifest; the password must match `TRAFFIC_NATS_PASSWORD` in XACT. `NATS_CREDS_FILE` can be used instead. |
| `XACT_TENANT`, `XACT_SCOPE`, `XACT_ZONE` | `default`, `default`, none | Must match the manifest |
| `XACT_API_URL` | `http://127.0.0.1:8080/xact` | Used to validate users' sessions |
| `TRAFFIC_LISTEN_ADDR` | `127.0.0.1:8093` | Keep on loopback behind the XACT proxy |
| `TRAFFIC_DATABASE_URL` | `sqlite:./data/traffic.db` | Or `postgres://…`, a database separate from XACT's. PostgreSQL support is not yet tested. |
| `TRAFFIC_DATA_DIR` | `./data` | Networks, demand and run outputs |
| `TRAFFIC_MAX_SESSIONS` | `2` | Concurrent simulations |
| `TRAFFIC_MAX_IMPORT_KM2` | `25` | Limit for Overpass downloads; uploads are limited by size only |
| `TRAFFIC_MAX_UPLOAD_MB` | `200` | OSM upload limit, applied after decompression for `.gz` files |
| `TRAFFIC_OVERPASS_URL` | two public endpoints | Comma-separated `https` URLs |
| `TRAFFIC_RUN_RETENTION_DAYS` | `90` | Finished runs are deleted after this |
| `TRAFFIC_TENANT_QUOTA_GB` | `50` | Imports are refused above this |
| `TRAFFIC_STREAM_HZ` | `4` | Default live frame rate |
| `TRAFFIC_ALLOWED_ORIGINS` | the origin of `XACT_API_URL` | Origins allowed to open the live WebSocket. Set it to the public XACT origin, such as `https://xact.example.org`. |
| `TRAFFIC_PUBLIC_WS_URL` | the proxied `/xact/traffic/ws` | Only for direct connections; must be `wss://` in production |
| `TRAFFIC_IDLE_PAUSE`, `TRAFFIC_IDLE_STOP` | `10m`, `2h` | Unwatched sessions pause, then stop (batch runs are never idle-stopped) |
| `TRAFFIC_BATCH_WORKERS` | CPUs − 2 | Headless batch runs at a time; separate from `TRAFFIC_MAX_SESSIONS` |
| `TRAFFIC_EVENT_NOTIFICATION_ID` | `0` | XACT notification profile attached to Traffic Studio events; 0 logs events without notifying |
| `TRAFFIC_LOG_FORMAT`, `TRAFFIC_LOG_LEVEL` | `text`, `info` | Use `json` for log collectors |

The service refuses to start with an invalid configuration and lists every problem.

## 5. Run

Start XACT first; the service also keeps retrying NATS if XACT is down.

```bash
./start-traffic-studio.sh
```

For systemd, run the script with `WorkingDirectory` set to this repository.

- `GET /health`: the process is up.
- `GET /ready`: the database, NATS and SUMO are all usable. It returns 503 with details otherwise.
- `GET /metrics`: Prometheus metrics.
- The RTDB device `TRAFFIC.SYSTEM` carries the service version, SUMO version, running sessions and a heartbeat, so XACT can alarm on it.

On shutdown (SIGINT or SIGTERM) the service flushes and marks active runs `interrupted`, then stops SUMO. On startup it marks runs and imports left by a crash as interrupted or failed, and kills orphaned SUMO processes.

## 6. Data

```
data/<tenant>/<scope>/networks/<network-id>/
  source/            source.osm.xml, provenance.json, area.geojson
  versions/1/        network.net.xml, detectors.add.xml, vtypes.add.xml, geometry.json.gz,
                     traffic-signals.csv/.geojson, netconvert.log, load-test.log
  demand/default/1/  trips.xml, routes.rou.xml (+ .full.xml), calibration.json
  runs/<run-id>/     run.sumocfg, run.json (manifest), sumo.log, outputs/
data/<tenant>/<scope>/uploads/
```

The database holds all configuration: networks, versions, intersections, scenarios with every revision, runs, events and the audit log. Files can be regenerated from it and the OSM source, except run outputs.

**Backup:** run `traffic-studio backup` while the service is running. It reads the database in one consistent snapshot and then copies the data directory, into a single `.tar.gz` archive. The database is stored as CSV tables, not as a database file, so a backup from SQLite can be restored to PostgreSQL and the other way round.

```bash
./start-traffic-studio.sh backup -o /var/backups/traffic-studio
```

The start script loads `.env`, so the command uses the service's `TRAFFIC_DATABASE_URL` and `TRAFFIC_DATA_DIR`. It writes `traffic-backup-<UTC time>.tar.gz` and a matching `.sha256` file, then deletes the oldest backups in that directory beyond `-keep` (default 7; `0` keeps all). On success it prints the archive path and its SHA-256 on standard output, for a following step that copies the backup to another machine. `-database-only` leaves out the data directory.

| Included | Left out |
|---|---|
| All tables: networks, versions, intersections, scenarios and revisions, runs and events, audit log, adapters (with key hashes), batches, comparisons, incident templates, promotions | The `schema_migrations` table; the archive records the schema version instead |
| `source/` (the imported OSM extract, which cannot be downloaded again unchanged), `versions/`, `demand/`, `uploads/` | Raw `outputs/` of runs that are not pinned. Their manifest, log and aggregated results are kept, so after a restore they look like runs whose outputs were purged. Pin a run to keep its outputs in backups. |
| Raw `outputs/` of pinned runs | `packages/` (export again), `*.tmp` files, `.pre-restore-*` directories |

The archive holds adapter key hashes, so store it as carefully as the database. If a network is deleted while a backup runs, the backup finishes with a `warning:` line and lists the missing files in the archive's `manifest.json`; the next backup is complete again.

**Restore:** stop the service, then run:

```bash
./start-traffic-studio.sh restore -confirm /var/backups/traffic-studio/traffic-backup-20261026T020000Z.tar.gz
```

- The archive's SHA-256 is checked against the `.sha256` file next to it, or against `-sha256 <hex>`. Restore refuses a damaged archive, one written by a newer release, and runs only when nothing is listening on `TRAFFIC_LISTEN_ADDR`.
- The target is whatever `TRAFFIC_DATABASE_URL` points to, SQLite or PostgreSQL. A PostgreSQL database must exist; restore creates the tables.
- Before changing anything, restore saves the current database as a backup archive (`database.tar.gz`) and moves the current contents of the data directory, both into `TRAFFIC_DATA_DIR/.pre-restore-<UTC time>/`. Delete that directory once the restored system has been checked.
- A backup from an older release is restored with its own schema and then migrated to the current one.

After a restore, start the service, check `/ready`, and open a network, a scenario and a pinned run's results. Test a restore into a scratch installation (a different `TRAFFIC_DATABASE_URL`, `TRAFFIC_DATA_DIR` and `TRAFFIC_LISTEN_ADDR`) regularly and after upgrades.

Keep `.env` (NATS password, `CAP_ADAPTER_KEY`) in a secret store; it is not part of the backup.

**Upgrade:**
1. Back up.
2. Replace the binary, widget and manifest.
3. Start the service. Migrations run automatically and only move forward.
4. Check `/ready`, then hard-refresh dashboards.

## 7. RTDB layout

The network with a running simulation (its live binding) publishes, below `TRAFFIC.<NETWORK>`:

- `STATUS`: mode, state, run ID, simulation time, vehicle counts, mean speed;
- `INTERSECTIONS.<NAME>`: `meta.lat` and `meta.lon`, the signal stage, plan and cycle, queue and flow;
- `DETECTORS.<NAME>`: flow, occupancy and speed every 15 seconds;
- `CORRIDORS.<NAME>`: the route for the Area Map and live travel time, free-flow time, travel time index and speed.

Only changed tags are sent. Individual vehicles are never written to the RTDB.

## 7a. Promotion, scripting and reports

- `TRAFFIC_INSTALLATION` names this installation in promotion packages (default: the host name). Packages are kept under the data directory's `packages/`; uploads may be up to four times `TRAFFIC_MAX_UPLOAD_MB`.
- Scripts and the Python SDK call `POST /xact/traffic/api/v1/ops/{op}` with an XACT bearer token; each operation keeps its own permission check.
- PDF reports are served at `/api/v1/runs/{id}/report.pdf` and `/api/v1/comparisons/report.pdf`.

## 8. Security notes

- Every request is checked against the user's live XACT session and permission. Session checks are cached for at most 30 seconds.
- The service's NATS account can only publish to `TRAFFIC.*` RTDB ingest and delete subjects, and subscribe to its own request subjects and inbox.
- Live WebSocket tickets are single-use, expire after 30 seconds and are stored only as hashes. Sessions are rechecked every 5 minutes.
- SUMO and the conversion tools run as child processes with a minimal environment, so NATS passwords and API keys are never passed to them, and never through a shell.
- Development mode (`TRAFFIC_DEV_MODE=true`) adds an unauthenticated request bridge for the browser harness. It refuses to start unless `TRAFFIC_ENVIRONMENT=development` and the listener is on loopback.

## 9. Troubleshooting

| Symptom | Check |
| --- | --- |
| `/ready` shows a SUMO version error | Install SUMO 1.28 or point `TRAFFIC_SUMO_BIN` at it |
| Widget says the integration is not installed | XACT version without application support, or the manifest is not installed |
| Requests fail with "reply inbox mismatch" | The browser and token belong to different sessions; reload the dashboard |
| NATS permission violation in XACT's log | The manifest's service subjects do not match `XACT_TENANT`, `XACT_SCOPE` or `XACT_ZONE`; restart XACT after fixing them |
| Import fails at "Convert" | Open the step's technical detail (the `netconvert` log). Very large or unusual areas may need a smaller selection. |
| Many teleports in a run | See the network health report; junction geometry or lane connections from OSM usually need correction (the network editor arrives in Phase 2) |
