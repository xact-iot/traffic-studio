# Traffic Studio installation guide

This guide explains how to install Traffic Studio on an existing XACT server from a release package, and how to configure, run, back up and upgrade it. The design is in [feature-specification.md](feature-specification.md).

## How the installation works

Traffic Studio is installed in two steps:

1. **Unpack** the release archive in the XACT installation directory. This creates a single `traffic-studio` folder next to XACT's own files. Nothing in XACT is overwritten.
2. **Run the install script** in the `traffic-studio` folder (`install.sh` on Linux, `install.bat` on Windows). It connects Traffic Studio to XACT. You can run it from any working directory: it finds XACT as the parent of the `traffic-studio` folder, or in the directory given with `-xact DIR`.

Unpacking alone is not enough, because the service and XACT have to be configured to work together:

- They share a NATS password. It must be stored in XACT's `.env` and in the service's `.env`.
- The application manifest must name the XACT tenant, scope and zone, and point XACT's proxy at the service.
- After an upgrade, the installed manifest must keep the control-adapter accounts an administrator added to it. Copying a new manifest over it would remove them.
- XACT's plugin directory can be moved with `PLUGIN_DIR`, so its location is not always `plugins/`.

The install script does these steps. It backs up each XACT file before changing it, and it can be run again safely, for example after an upgrade. It does not start or restart anything.

## Release packages

| File | For |
| --- | --- |
| `traffic-studio-<version>-linux-amd64.tar.gz` | Linux on x86-64 |
| `traffic-studio-<version>-linux-arm64.tar.gz` | Linux on 64-bit ARM |
| `traffic-studio-<version>-windows-amd64.zip` | Windows on x86-64 |
| `SHA256SUMS` | Checksums of the archives |

Each archive holds:

```
traffic-studio/
  traffic-studio(.exe)      the service
  install.sh | install.bat  connects the service to XACT; run after every unpack
  start.sh   | start.bat    starts the service with the settings in .env
  .env.example              settings template; install creates .env from it
  plugins/                  widgets, Area Map layer and manifest template for XACT
  docs/                     this guide, the user guide, the control adapter protocol
  VERSION, LICENSE
```

The archive never contains `.env` or `data/`, so unpacking a new release over an old one keeps settings and data.

## Before you start

You need:

- **An XACT version with application support**: the application proxy and the application event relay. XACT builds from the `traffic-studio` branch have both; release 0.5.7 does not. An older XACT rejects the manifest or the event subject when it starts.
- **SUMO 1.28.** Each Traffic Studio release works with exactly one SUMO version. With any other version, the service reports that it is not ready.
- **The XACT installation directory**, the folder that holds XACT's `.env`. XACT creates `.env` the first time it starts.
- **An account that can write to that directory.** Use the account that runs XACT, not root or Administrator, so that the files belong to the right user.
- **Internet access from the server** to an Overpass API endpoint. Network imports download OpenStreetMap data from it. Imports from an uploaded OSM file work without it.

Sizing: each running simulation uses about one CPU core. The default limit is 2 interactive simulations at a time, plus batch runs on the remaining cores. See [benchmark.md](benchmark.md).

## Install on Linux

### Step 1. Install SUMO

On Ubuntu, install SUMO from the SUMO PPA:

```bash
sudo add-apt-repository ppa:sumo/stable
sudo apt-get update
sudo apt-get install sumo
```

For other distributions, see the [SUMO downloads page](https://sumo.dlr.de/docs/Downloads.php). Do not use the Docker image. Only `sumo`, `netconvert` and `duarouter` are needed; the GUI and the Python tools are not. Check the version:

```bash
sumo --version
```

The first line must show version 1.28. If the binaries are not on `PATH`, set `TRAFFIC_SUMO_BIN` (the folder with the binaries) or `SUMO_HOME` in the service's `.env` after Step 4.

### Step 2. Check the download

Copy the archive and `SHA256SUMS` to the server. In the folder that holds both, run:

```bash
sha256sum --ignore-missing -c SHA256SUMS
```

The archive's line must end in `OK`.

### Step 3. Unpack into the XACT directory

The examples use `/opt/xact` as the XACT installation directory. Use your own path.

```bash
tar -xzf traffic-studio-<version>-linux-amd64.tar.gz -C /opt/xact
```

This creates `/opt/xact/traffic-studio/`.

### Step 4. Run the install script

```bash
/opt/xact/traffic-studio/install.sh
```

If XACT is installed somewhere else than the folder above `traffic-studio`, add `-xact /path/to/xact`.

The script prints each step and ends with a list of warnings and next steps. It:

1. creates `traffic-studio/.env` from `.env.example`, with read access for the owner only, using XACT's NATS and API ports from XACT's `.env`;
2. sets the shared NATS password: it generates one and adds it to XACT's `.env` as `TRAFFIC_NATS_PASSWORD`, or reuses the one already there;
3. copies the widgets to `PLUGIN_DIR/widgets/` and the Area Map layer to `PLUGIN_DIR/map-layer/`;
4. writes `PLUGIN_DIR/applications/traffic.json` with the tenant, scope and zone from the service's `.env`, and keeps any control-adapter accounts already in it;
5. checks that SUMO 1.28 can be found;
6. writes a systemd unit file, `traffic-studio/traffic-studio.service`.

Copies of XACT files from before the change are saved in `traffic-studio/install-backups/`.

### Step 5. Review the settings

Open `/opt/xact/traffic-studio/.env`. The defaults suit a single server where XACT uses the default tenant and scope. Check:

- `XACT_TENANT`, `XACT_SCOPE` and `XACT_ZONE`: set these if XACT uses other values.
- `TRAFFIC_ALLOWED_ORIGINS`: set this to the address users open XACT on, for example `https://xact.example.org`. Without it, only `http://127.0.0.1:8080` and `http://localhost:8080` can open live simulations.
- `TRAFFIC_SUMO_BIN`: set this if Step 4 reported that SUMO was not found.

The full list is in [Configuration reference](#configuration-reference). If you changed the tenant, scope, zone, `TRAFFIC_LISTEN_ADDR` or `TRAFFIC_MAX_UPLOAD_MB`, run `install.sh` again to update the manifest.

`start.sh` loads `.env` with bash, so put quotes around values that contain spaces.

### Step 6. Restart XACT

XACT loads the manifest and the NATS password only when it starts. Restart it the way it is normally run, for example with `sudo systemctl restart xact`, or by stopping `start.sh` and starting it again.

### Step 7. Start Traffic Studio

To try it from a terminal:

```bash
/opt/xact/traffic-studio/start.sh
```

Stop it with Ctrl+C. To run it as a service that starts at boot, install the unit file that Step 4 wrote:

```bash
sudo cp /opt/xact/traffic-studio/traffic-studio.service /etc/systemd/system/
```

```bash
sudo systemctl enable --now traffic-studio
```

The unit runs the service as the user who ran `install.sh`. Read its log with `journalctl -u traffic-studio`.

### Step 8. Check that it is ready

```bash
curl http://127.0.0.1:8093/ready
```

The response lists the database, NATS and SUMO, and each one must be `ok`. If the service is not ready, the response is HTTP 503 and names the part that failed. See [Troubleshooting](#troubleshooting).

Then continue with [Set up Traffic Studio in XACT](#set-up-traffic-studio-in-xact).

## Install on Windows

### Step 1. Install SUMO

Download the SUMO 1.28 Windows installer (`.msi`) from the [SUMO downloads page](https://sumo.dlr.de/docs/Downloads.php) and run it. Let it set `SUMO_HOME`; Traffic Studio finds the binaries in `%SUMO_HOME%\bin`. Check the version in a new Command Prompt:

```bat
"%SUMO_HOME%\bin\sumo.exe" --version
```

### Step 2. Check the download

In PowerShell, in the folder with the download:

```powershell
Get-FileHash .\traffic-studio-<version>-windows-amd64.zip -Algorithm SHA256
```

Compare the hash with the archive's line in `SHA256SUMS`. Case does not matter.

If the zip file was downloaded with a browser, right-click it, choose **Properties**, and select **Unblock** before you unpack it. Otherwise Windows may block the program from running.

### Step 3. Unpack into the XACT directory

The examples use `C:\xact` as the XACT installation directory, the folder that holds `xact.exe` and `.env`. Use your own path. Right-click the zip file, choose **Extract All…**, and enter `C:\xact` as the destination. Or, in PowerShell:

```powershell
Expand-Archive .\traffic-studio-<version>-windows-amd64.zip -DestinationPath C:\xact -Force
```

This creates `C:\xact\traffic-studio\`.

### Step 4. Run the install script

Double-click `C:\xact\traffic-studio\install.bat`, or run it from a Command Prompt:

```bat
C:\xact\traffic-studio\install.bat
```

If XACT is installed somewhere else than the folder above `traffic-studio`, add `-xact D:\path\to\xact`.

The script works as on Linux, in [Step 4](#step-4-run-the-install-script). It does not write a systemd unit.

### Step 5. Review the settings

Open `C:\xact\traffic-studio\.env` in Notepad and review it as described in [Linux step 5](#step-5-review-the-settings). Run `install.bat` again if you changed the tenant, scope, zone, `TRAFFIC_LISTEN_ADDR` or `TRAFFIC_MAX_UPLOAD_MB`.

### Step 6. Restart XACT

Close XACT's window (or stop its service), then start it again with `start.bat`.

### Step 7. Start Traffic Studio

Double-click `C:\xact\traffic-studio\start.bat`. Leave the window open while Traffic Studio runs. To stop it, press Ctrl+C in the window. Closing the window stops it without marking running simulations as interrupted.

To start it automatically when Windows starts, create a task in Task Scheduler:

1. Open **Task Scheduler** and choose **Create Task…**.
2. On **General**, enter the name `Traffic Studio`. Choose the account that runs XACT, and select **Run whether user is logged on or not**.
3. On **Triggers**, add a trigger: **At startup**. Under **Advanced settings**, set **Delay task for** to 1 minute, so that XACT starts first.
4. On **Actions**, add an action: **Start a program**. Set **Program/script** to `C:\xact\traffic-studio\start.bat` and **Start in** to `C:\xact\traffic-studio`.
5. On **Settings**, clear **Stop the task if it runs longer than**, then select **If the task fails, restart every** 1 minute.

### Step 8. Check that it is ready

Open http://127.0.0.1:8093/ready in a browser on the server. The database, NATS and SUMO must all be `ok`.

## Set up Traffic Studio in XACT

These steps are the same on Linux and Windows.

1. **Grant permissions.** In XACT's role settings, give roles the `traffic-studio` permissions they need:

   | Permission | Allows |
   | --- | --- |
   | `view` | Watch simulations and see results |
   | `operate` | Also start and control simulations |
   | `engineer` | Also import networks and edit scenario timing |
   | `admin` | Also delete networks, read the audit log and manage adapters |

2. **Add the widget.** Open a dashboard and hard-refresh it with Ctrl+Shift+R. Add the **Traffic Studio** widget from the Custom category, and size it to cover most of the page.
3. **Dashboard widgets (optional).** The Custom category also has **Intersection status**, **Corridor travel time**, **Network KPIs** and **Time-space diagram**.
4. **Area Map layer (optional).** In an Area Map widget, add a layer with item type *plugin* and plugin type **Traffic (live simulation)**, and enter a network's name. The layer shows that network's running simulation: vehicles, signal heads, congestion and incidents. It needs the `view` permission.

Then import a first network, as described in [user-guide.md](user-guide.md).

**Control adapters.** Each external control adapter needs its own NATS account in the manifest and its own password variable in XACT's `.env`. When you register an adapter in Traffic Studio, it shows the block to add to `PLUGIN_DIR/applications/traffic.json`. Restart XACT afterwards. Running the install script again keeps these accounts. See the control adapter protocol (`docs/control-adapter-protocol.md` in the release, [cap/README.md](cap/README.md) in the source).

## Upgrade

1. Back up, as described in [Backup](#backup).
2. Stop Traffic Studio: `sudo systemctl stop traffic-studio`, or press Ctrl+C in its window.
3. Unpack the new archive in the XACT directory, as in Step 3. Its files replace the old release's files; `.env`, `data/` and `install-backups/` are kept.
4. Run `install.sh` or `install.bat` again. It updates the widgets and the manifest. It keeps the settings, the password and the adapter accounts.
5. If the script says so, restart XACT.
6. Start Traffic Studio. Database migrations run automatically when it starts. They only move forward, so to go back to an older release, restore a backup made before the upgrade.
7. Check `/ready`, then hard-refresh open dashboards with Ctrl+Shift+R.

Read the release notes before upgrading. A new release can require a new SUMO version.

## Uninstall

1. Stop Traffic Studio. On Linux, if you installed the service, run `sudo systemctl disable --now traffic-studio` and delete `/etc/systemd/system/traffic-studio.service`.
2. Delete from XACT's plugin directory: `applications/traffic.json`, `widgets/traffic-studio.js`, `widgets/traffic-dashboards.js` and `map-layer/traffic-live.js`.
3. Delete `TRAFFIC_NATS_PASSWORD`, and any adapter password variables, from XACT's `.env`. Restart XACT.
4. Delete the `traffic-studio` folder. It holds all networks, scenarios and run results in `data/`, so back it up first if you might need them again.

## Configuration reference

The service reads its settings from `traffic-studio/.env`; `start.sh` and `start.bat` load it. Variables set in the environment override the file. The service refuses to start with an invalid configuration and lists every problem.

| Variable | Default | Notes |
| --- | --- | --- |
| `NATS_URL` | `nats://127.0.0.1:4222` | XACT's NATS |
| `NATS_USER`, `NATS_PASSWORD` | `app:traffic` | Scoped account from the manifest. The password must match `TRAFFIC_NATS_PASSWORD` in XACT's `.env`; the install script sets both. `NATS_CREDS_FILE` can be used instead. |
| `XACT_TENANT`, `XACT_SCOPE`, `XACT_ZONE` | `default`, `default`, none | Must match the manifest. Run the install script again after changing them. |
| `XACT_API_URL` | `http://127.0.0.1:8080/xact` | Used to validate users' sessions |
| `TRAFFIC_LISTEN_ADDR` | `127.0.0.1:8093` | Keep on loopback behind the XACT proxy |
| `TRAFFIC_DATABASE_URL` | `sqlite:./data/traffic.db` | Or `postgres://…`, a database separate from XACT's. PostgreSQL support is not yet tested. |
| `TRAFFIC_DATA_DIR` | `./data` | Networks, demand and run outputs |
| `TRAFFIC_SUMO_BIN` | none | Folder with the SUMO binaries, when they are not on `PATH` or in `SUMO_HOME/bin` |
| `TRAFFIC_MAX_SESSIONS` | `2` | Concurrent simulations |
| `TRAFFIC_MAX_IMPORT_KM2` | `25` | Limit for Overpass downloads; uploads are limited by size only |
| `TRAFFIC_MAX_UPLOAD_MB` | `200` | OSM upload limit, applied after decompression for `.gz` files. Run the install script again after changing it. |
| `TRAFFIC_OVERPASS_URL` | two public endpoints | Comma-separated `https` URLs |
| `TRAFFIC_RUN_RETENTION_DAYS` | `90` | Finished runs are deleted after this |
| `TRAFFIC_TENANT_QUOTA_GB` | `50` | Imports are refused above this |
| `TRAFFIC_STREAM_HZ` | `4` | Default live frame rate |
| `TRAFFIC_ALLOWED_ORIGINS` | the origin of `XACT_API_URL` | Origins allowed to open the live WebSocket. Set it to the public XACT origin, such as `https://xact.example.org`. |
| `TRAFFIC_PUBLIC_WS_URL` | the proxied `/xact/traffic/ws` | Only for direct connections; must be `wss://` in production |
| `TRAFFIC_IDLE_PAUSE`, `TRAFFIC_IDLE_STOP` | `10m`, `2h` | Unwatched sessions pause, then stop (batch runs are never idle-stopped) |
| `TRAFFIC_BATCH_WORKERS` | CPUs − 2 | Headless batch runs at a time; separate from `TRAFFIC_MAX_SESSIONS` |
| `TRAFFIC_EVENT_NOTIFICATION_ID` | `0` | XACT notification profile attached to Traffic Studio events; 0 logs events without notifying |
| `TRAFFIC_INSTALLATION` | the host name | Names this installation in promotion packages |
| `TRAFFIC_LOG_FORMAT`, `TRAFFIC_LOG_LEVEL` | `text`, `info` | Use `json` for log collectors |

### The manifest

The install script writes `PLUGIN_DIR/applications/traffic.json`. XACT reads it at startup. Its `http` block configures XACT's application proxy:

```json
"http": {"prefix": "traffic", "upstream": "http://127.0.0.1:8093", "max_body_mb": 210,
         "timeout_seconds": 120, "websocket_paths": ["/ws"]}
```

XACT forwards `/xact/traffic/...` to the service's `/traffic/...`. REST calls need a valid XACT session, and the Authorization header is passed on so that the service can check it again. WebSocket upgrades on `/ws` skip XACT's login but must come from XACT's own origin; the service then checks its single-use ticket. The script sets `upstream` from `TRAFFIC_LISTEN_ADDR`, and keeps `max_body_mb` above `TRAFFIC_MAX_UPLOAD_MB`.

The service's NATS account in the manifest allows:

- the operations;
- RTDB ingest and delete under `TRAFFIC`;
- control adapters' hello messages on `…traffic.<scope>.ingest.*`, and tick requests to adapters on `…request.*`;
- XACT events on `xact.internal.event_request.<tenant>.traffic`.

Edit the manifest by hand only to add control-adapter accounts. The install script rewrites the rest.

## Running

- `GET /health`: the process is up.
- `GET /ready`: the database, NATS and SUMO are all usable. It returns 503 with details otherwise.
- `GET /metrics`: Prometheus metrics.
- The RTDB device `TRAFFIC.SYSTEM` carries the service version, SUMO version, running sessions and a heartbeat, so XACT can raise an alarm when it stops.

Start XACT first. The service keeps retrying NATS while XACT is down. On shutdown (Ctrl+C or SIGTERM), it saves results, marks active runs `interrupted` and stops SUMO. On startup, it marks runs and imports left by a crash as interrupted or failed, and stops orphaned SUMO processes.

## Data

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

## Backup

Run a backup while the service is running. It reads the database as one consistent snapshot, then copies the data directory, into a single `.tar.gz` archive. The database is stored as CSV tables, not as a database file, so a backup from SQLite can be restored to PostgreSQL and the other way round.

Linux:

```bash
/opt/xact/traffic-studio/start.sh backup -o /var/backups/traffic-studio
```

Windows:

```bat
C:\xact\traffic-studio\start.bat backup -o D:\backups\traffic-studio
```

The start script loads `.env`, so the command uses the service's `TRAFFIC_DATABASE_URL` and `TRAFFIC_DATA_DIR`. It writes `traffic-backup-<UTC time>.tar.gz` and a matching `.sha256` file, then deletes the oldest backups in that folder beyond `-keep` (default 7; `0` keeps all). On success it prints the archive path and its SHA-256 on standard output, so that a following step can copy the backup to another machine. `-database-only` leaves out the data directory. Schedule it with cron or Task Scheduler.

| Included | Left out |
|---|---|
| All tables: networks, versions, intersections, scenarios and revisions, runs and events, audit log, adapters (with key hashes), batches, comparisons, incident templates, promotions | The `schema_migrations` table; the archive records the schema version instead |
| `source/` (the imported OSM extract, which cannot be downloaded again unchanged), `versions/`, `demand/`, `uploads/` | Raw `outputs/` of runs that are not pinned. Their manifest, log and aggregated results are kept, so after a restore they look like runs whose outputs were purged. Pin a run to keep its outputs in backups. |
| Raw `outputs/` of pinned runs | `packages/` (export again), `*.tmp` files, `.pre-restore-*` directories |

The archive holds adapter key hashes, so store it as carefully as the database. If a network is deleted while a backup runs, the backup finishes with a `warning:` line and lists the missing files in the archive's `manifest.json`; the next backup is complete again.

`.env` (the NATS password, `CAP_ADAPTER_KEY`) is not part of the backup. Keep a copy in a secret store.

## Restore

Stop the service, then run:

```bash
/opt/xact/traffic-studio/start.sh restore -confirm /var/backups/traffic-studio/traffic-backup-20261026T020000Z.tar.gz
```

On Windows, use `start.bat restore -confirm <archive>`.

- The archive's SHA-256 is checked against the `.sha256` file next to it, or against `-sha256 <hex>`. Restore refuses a damaged archive or one written by a newer release. It runs only when nothing is listening on `TRAFFIC_LISTEN_ADDR`.
- The target is whatever `TRAFFIC_DATABASE_URL` points to, SQLite or PostgreSQL. A PostgreSQL database must already exist; restore creates the tables.
- Before changing anything, restore saves the current database as a backup archive (`database.tar.gz`) and moves the current contents of the data directory, both into `TRAFFIC_DATA_DIR/.pre-restore-<UTC time>/`. Delete that folder once the restored system has been checked.
- A backup from an older release is restored with its own schema and then migrated to the current one.

After a restore, start the service, check `/ready`, and open a network, a scenario and a pinned run's results. Test a restore into a scratch installation regularly and after upgrades. A scratch installation uses a different `TRAFFIC_DATABASE_URL`, `TRAFFIC_DATA_DIR` and `TRAFFIC_LISTEN_ADDR`.

## RTDB layout

The network with a running simulation (its live binding) publishes, below `TRAFFIC.<NETWORK>`:

- `STATUS`: mode, state, run ID, simulation time, vehicle counts, mean speed;
- `INTERSECTIONS.<NAME>`: `meta.lat` and `meta.lon`, the signal stage, plan and cycle, queue and flow;
- `DETECTORS.<NAME>`: flow, occupancy and speed every 15 seconds;
- `CORRIDORS.<NAME>`: the route for the Area Map and live travel time, free-flow time, travel time index and speed.

Only changed tags are sent. Individual vehicles are never written to the RTDB.

## Promotion, scripting and reports

- `TRAFFIC_INSTALLATION` names this installation in promotion packages. Packages are kept under the data directory's `packages/`; uploads may be up to four times `TRAFFIC_MAX_UPLOAD_MB`.
- Scripts and the Python SDK call `POST /xact/traffic/api/v1/ops/{op}` with an XACT bearer token; each operation keeps its own permission check.
- PDF reports are served at `/api/v1/runs/{id}/report.pdf` and `/api/v1/comparisons/report.pdf`.

## Security notes

- Every request is checked against the user's live XACT session and permission. Session checks are cached for at most 30 seconds.
- The service's NATS account can only publish to `TRAFFIC.*` RTDB ingest and delete subjects, and subscribe to its own request subjects and inbox.
- Live WebSocket tickets are single-use, expire after 30 seconds and are stored only as hashes. Sessions are checked again every 5 minutes.
- SUMO and the conversion tools run as child processes with a minimal environment, so NATS passwords and API keys are never passed to them, and never through a shell.
- `.env` holds the NATS password. On Linux the install script makes it readable by its owner only. On Windows, keep the `traffic-studio` folder readable only by administrators and the account that runs the service.
- Development mode (`TRAFFIC_DEV_MODE=true`) adds an unauthenticated request bridge for the browser harness. It refuses to start unless `TRAFFIC_ENVIRONMENT=development` and the listener is on loopback.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| Install says XACT's `.env` was not found | The archive was unpacked somewhere else than the XACT directory, or XACT has never been started. Start XACT once, or pass `-xact DIR`. |
| `/ready` shows a SUMO version error | Install SUMO 1.28, or point `TRAFFIC_SUMO_BIN` at it |
| `/ready` shows a NATS error | XACT is not running, or was not restarted after the install script added `TRAFFIC_NATS_PASSWORD`. Run the install script again; it reports whether the passwords match. |
| XACT's log reports an error for `traffic.json` | This XACT version has no application support or event relay. See [Before you start](#before-you-start). |
| Widget says the integration is not installed | XACT version without application support, or XACT was not restarted after the install |
| The widget is missing from the Custom category | Hard-refresh with Ctrl+Shift+R. On Linux, check that XACT's plugin directory is not world-writable; XACT disables plugins in that case. |
| Live view does not connect | Add the address users open XACT on to `TRAFFIC_ALLOWED_ORIGINS` |
| Requests fail with "reply inbox mismatch" | The browser and token belong to different sessions; reload the dashboard |
| NATS permission violation in XACT's log | `XACT_TENANT`, `XACT_SCOPE` or `XACT_ZONE` were changed without running the install script again. Run it, then restart XACT. |
| Import fails at "Convert" | Open the step's technical detail (the `netconvert` log). Very large or unusual areas may need a smaller selection. |
| Many teleports in a run | See the network health report; junction geometry or lane connections from OSM usually need correction |

## For developers

### Building release packages

Go 1.25 or later and `zip` are required. From the repository root:

```bash
release/build-release.sh -v 1.0.0
```

The script runs `go vet` and the tests, then writes the archives and `SHA256SUMS` to `build/release/`. Without `-v`, the version is `git describe --tags --always --dirty`. Use `-t linux/amd64` (repeatable) to build only some targets, and `--skip-tests` to skip the tests. The binaries are built without cgo, so they have no system library dependencies. The release's `start.sh`, `start.bat`, `install.sh` and `install.bat` are kept in `release/`; the install logic is the service's `setup` command (`cmd/traffic-studio/setup.go`).

### Running from source

```bash
go build -o build/traffic-studio ./cmd/traffic-studio
```

`./start-traffic-studio.sh --build` builds and starts in one step, with the settings in the repository's `.env`. To register a source build in XACT, copy the plugin files by hand:

- `plugins/applications/traffic.json` → `PLUGIN_DIR/applications/traffic.json`
- `plugins/widgets/traffic-studio/*.js` → `PLUGIN_DIR/widgets/`
- `plugins/map-layer/traffic-live.js` → `PLUGIN_DIR/map-layer/`

Then set `TRAFFIC_NATS_PASSWORD` in XACT's `.env` to the service's `NATS_PASSWORD`, and restart XACT. `dev/run-dev.sh` runs the service with a browser harness and no XACT.
