# Implementation status

## Phase 1

Status of every Phase 1 requirement in [feature-specification.md](feature-specification.md), as of 2026-10-24.

**Key:** **Done**: implemented and tested. **Partial**: works, with the gap noted. **Not done**: not built yet. **Not verified**: built but not yet checked where it matters (usually inside XACT).

All testing so far used the development harness (`dev/run-dev.sh`) and Go integration tests against SUMO 1.28 and an embedded NATS server. The XACT application proxy (XP-1) now exists on the XACT `traffic-studio` branch (uncommitted); its tests pass and XACT's manifest loader accepts `plugins/applications/traffic.json`. The service has not yet run inside a real XACT installation.

### Acceptance criteria (spec §8, P1)

| # | Criterion | Status |
| --- | --- | --- |
| 1 | Select a 2 km² area and get a network, default scenario and health report within 3 minutes | **Done** in the harness. Overpass import of 0.58 km² and upload import of 2.4 km² (about 45 s) work. Not yet run inside XACT. |
| 2 | Start shows moving vehicles with correct position and heading and changing signals; pause, step, speed and stop work | **Done** in the harness and integration tests. Vehicle drawing was checked by reading canvas pixels, because the browser pane was hidden during testing; it still needs a visual check. |
| 3 | A view-only user can watch but not control | **Done** at the API level (tested over NATS) and in the UI (controls disabled) |
| 4 | Summary with network KPIs and a downloadable manifest; same seed gives identical KPIs | **Done** (tested) |
| 5 | Killing SUMO fails the run with a reason; a restart marks active runs interrupted with no orphans | **Done** (tested) |
| 6 | Live status, intersections and detectors appear in the XACT RTDB and show on the Area Map | **Not verified.** Publishing is tested against a fake ingest worker, not against XACT. |
| 7 | Smooth motion at 4 Hz with ±100 ms jitter; sizing table updated | **Partial.** Interpolation and the jitter buffer are built; the sizing measurement is done ([benchmark.md](benchmark.md)); smoothness has not been checked visually. |

### Requirements

| ID | Status | Notes |
| --- | --- | --- |
| ROLE-01 | Done | Every operation declares a permission; rejections are logged |
| ROLE-02 | Done | Controls are hidden or disabled by permission |
| STO-01 | Partial | SQLite tested. PostgreSQL is implemented but has not been tested against a server. |
| STO-02 | Done | |
| STO-03 | Done | |
| STO-05 | Done | UUIDv7 IDs |
| STR-01 – STR-07, STR-09, STR-10 | Done | Tested with a WebSocket client; the proxied path is not verified until XP-1 exists |
| IMP-01 | Partial | Rectangle and polygon drawing with live area. No place search; it would need a geocoding service. |
| IMP-02 | Done | |
| IMP-03 | Done | `.osm` and `.osm.xml`, optionally gzip, with the size limit applied after decompression |
| IMP-05, IMP-06 | Done | Retries across endpoints, user agent, provenance with SHA-256 |
| IMP-07 | Done | The snapshot is kept, and File ▸ Refresh from OpenStreetMap re-imports it into a draft (NET-07) |
| IMP-08, IMP-09 | Done | Profile `default-v1`; driving side detected from coarse country boxes, with user override |
| IMP-10 | Done differently | Land use is read from the OSM file directly in Go instead of with `polyconvert` |
| IMP-11 – IMP-13 | Done | |
| IMP-14 | Partial | Boundary entries and exits are found and used for demand, but not stored with the version |
| IMP-15 – IMP-18 | Done | |
| DEM-01 | Done differently | Window, warm-up and vehicle mix as specified. Demand level is set by SUMO load tests instead of a per-entry v/c rule ([demand-quick-method.md](demand-quick-method.md)). |
| DEM-02, DEM-04 | Done | |
| SCN-01 | Partial | All contents except output selection |
| SCN-09 | Done | Pedestrian values are stored and editable but have no effect until pedestrians are simulated (DEM-05, P2) |
| SIM-01, SIM-02, SIM-04, SIM-05, SIM-07, SIM-09 | Done | |
| SIM-10 | Partial | Manifest written and downloadable; no Re-run button yet. Starting the same scenario revision reproduces results. |
| SIG-01, SIG-07, SIG-08 | Done | South Africa profile with the user's defaults |
| CTL-01 | Done | |
| CTL-02 | Partial | Scheduler, South African holidays and gradual offset transitions are tested. Users cannot yet edit the calendar or timetables (UI arrives with INT-08, P2). |
| FLD-05 | Done | |
| FLD-06 | Partial | Steps, subscriptions, get and set, signal states, state save and close are done. Typed helpers for vehicle insertion, stops and lane restrictions come with incidents (P2). |
| KPI-01, RES-01 | Done | |
| XI-01, XI-02, XI-05, XI-11 | Done | XI-11 is tested only against an embedded NATS server |
| XI-03, XI-06 | Not verified | Publishing and paths are tested with a fake publisher only |
| XI-12 | Not verified | Install procedure documented; not yet installed into XACT |
| UI-01, UI-02, UI-05 – UI-09, UI-11, UI-23, UI-25 | Done | Checked in the harness |
| UI-03 | Not done | Panels are fixed; no collapsing, resizing or saved layout |
| UI-10 | Partial | Vehicle ID, type, speed, heading, state and follow. Route highlight, waiting time and delay are not shown. |
| UI-22 | Not verified | Only tested in the desktop app's Chromium pane; contrast not audited |
| NFR-01, NFR-02, NFR-04 | Done | See [benchmark.md](benchmark.md) |
| NFR-05 | Not verified | Browser frame rate not measured |
| NFR-07 | Not verified | Operations respond quickly in tests but were not measured formally |
| NFR-10 – NFR-12 | Done | |
| NFR-20 – NFR-23, NFR-25 | Done | Tenant isolation tested in the store; NATS requests are checked against the configured tenant |
| NFR-30 | Partial | Structured logs with run IDs; request IDs are not attached to every log line |
| NFR-31 | Done | |
| NFR-40 | Partial | Determinism tested; no warning when re-running with a different SUMO version, because there is no re-run action yet |
| NFR-41, NFR-50, NFR-51 | Done | `sdk/` directories arrive with the Control Adapter Protocol (P2) |
| NFR-53 | Partial | `go vet` and `go test` pass; `staticcheck` and CI are not set up (the project is not yet a git repository) |
| NFR-60, NFR-61, NFR-70, NFR-71 | Done | Pinned to SUMO 1.28 |
| NFR-72 | Partial | Operator and user guides written; API references (OpenAPI and JSON Schema) not yet |

## Phase 2

Status of the Phase 2 (engineering workflow) requirements, as of 2026-10-25. Same key as above. Backend features have Go tests, most of them against SUMO 1.28 and an embedded NATS server with the manifest's permissions. The UI was exercised in the development harness (`dev/run-dev.sh`). It was not checked inside XACT, because signing in to XACT needs a user's credentials.

| ID | Status | Notes |
| --- | --- | --- |
| SIG-02, SIG-03 | Done | The virtual controller enforces minimum and maximum green, intergreens and permitted moves for every command. The supervisor adds unknown-site and stage checks, capability checks, rate limiting and an audit log. Interventions are counted per reason and per adapter. A randomised test sends commands to every fixture junction and checks the safety rules. |
| SIG-04 | Done | Demand-dependent stages are skipped until one of their demand detectors calls them |
| SIG-05 | Done | Fallback to the local plan after missed deadlines, and recovery, are tested |
| CTL-04 | Partial | Headless lockstep runs at maximum speed, parallel batches, per-tick reward measures and fixed seeds are done. Episodes can also fork from a saved state (SIM-08) and the Python SDK has a Gymnasium environment (CTL-16). |
| CTL-05 – CTL-11 | Done | CAP v1 over NATS with per-adapter accounts, hashed keys, hello and heartbeat, describe and tick, lockstep and real-time modes. There are Go and Python SDKs with examples and replay harnesses. Go and Python adapters were tested end to end against SUMO; the Python run replays identically through the Go example. |
| CTL-12 | Done | Register, enable or disable, rotate key and delete in the Adapters view, with health shown (connection, latency, missed deadlines, interventions, runs). The NATS account still needs a manifest entry and an XACT restart (docs/cap/README.md). |
| CTL-14 | Done | `detectors_only` or `ground_truth` per scenario; ground truth adds per-approach queues and speeds |
| CTL-15 | Done | `docs/cap/cap-v1.schema.json` is generated from the SDK types, and a test fails if it is out of date |
| FLD-01 – FLD-04, FLD-07 | Done | One interface over the virtual controllers and a UG405-style fake (force bits that must be refreshed, latency, no aspects). The conformance suite passes for both, and for both wrapped by the supervisor and fault layer. Fault injection covers detectors (stuck on or off, intermittent, noisy, bias) and communications loss and recovery. |
| SCN-02, SCN-03, SCN-04 | Done | Duplicate, derive, rename, describe and delete (refused while derived scenarios or runs exist, unless runs are deleted too). Derived scenarios inherit sections they do not override, and the editor marks each section as inherited or overridden. Runs record the full lineage. |
| SCN-05, SCN-06 | Done | Per-intersection assignment with bulk assign. Control variants are compared by batch runs with common random numbers. |
| SCN-08 | Done | Tags, text search and tag filter in `list_scenarios`. The tree does not have a search box yet. |
| SIM-03 | Done | Re-run (same revision and seed), jump to time, step N seconds |
| SIM-06 | Done | Batch queue with parallel workers (`TRAFFIC_BATCH_WORKERS`), progress, queue position, time remaining and cancel. Items left running by a restart are requeued. |
| SIM-11 | Done | Manual stage, hold and release from the intersection inspector during a run, subject to the safety rules. Logged as run events and in the audit log. |
| INC-01, INC-02, INC-04, INC-06 | Done | All eleven incident types, planned in scenarios or added live by right-clicking the map. They can be cleared or extended, and a run's ad-hoc incidents can be saved as a derived scenario. Accidents and stalled vehicles are inserted stopped vehicles; detector, communications and signal failures go through the field layer. Weather scales vehicle-type speed factor and headway, or an area's speed limits. Emergency vehicles raise priority requests in CAP ticks. |
| INC-03 | Partial | Icons on the map, an Incidents tab, run events, RTDB `INCIDENTS.<ID>` devices and XACT events are done. There is no graphical timeline. |
| KPI-02 – KPI-05, KPI-09 | Done | Approach, intersection (HCM LOS), link and trip measures in 1-minute intervals with 15-minute resampling, written to `results.json.gz`. The measurement period excludes warm-up. Corridors (NET-08) are stored, but corridor series are not yet in the results explorer. |
| KPI-08 | Partial | One detector queue estimator (`kpi.EstimateQueue`) is used and labelled next to the ground truth. It is simple and is not yet used by the digital twin, which does not exist yet. |
| KPI-10 | Done | Detector data since the previous tick, in each tick |
| RES-02 | Done | The results explorer covers network, intersection, approach, link and detector series and tables, with map highlight and a heat-map playback (UI-19) |
| RES-03 – RES-06 | Done | Comparison of 2 to 6 runs or a batch: KPI table with differences, 95% confidence intervals and Welch's t-test, overlaid series, trip-time histograms, a difference map and like-for-like warnings. Comparisons can be saved. CSV export of network, approaches, links, detectors and trips. |
| RES-08 | Done | Pin, purge raw outputs (results and manifest kept), storage use |
| NET-01 – NET-06 | Done | Lanes, speed, name, priority, lane width and permissions; turns; junction type and signal clusters. These are applied as netconvert patches to version 1 in a draft, with undo and redo, a pending-changes list, regeneration, validation, a diff, publish (optionally moving scenarios) and discard. Intersection IDs and edits survive regeneration when their movements are unchanged. |
| NET-08 | Done | Corridors from clicked intersections; the shortest driving path gives length and free-flow time |
| NET-09 | Done | Name, description, time zone and region profile |
| INT-01 – INT-09 | Done | Editor with a movement schematic and tabs for groups (click movements to assign them), stages (flows highlighted, demand-dependent, demand and extension detectors, gap), permitted moves, intergreen matrix (conflicts derived from geometry), detectors, plans with a timing diagram, schedule and validation. "Reviewed" sets verified. |
| DEM-06, DEM-07, DEM-09 – DEM-12 | Done | Entry flows and drawn routes per 15-minute interval, applied as SUMO flows at run time. Vehicle types with minibus taxi can be edited or added. Time-of-day profile, global scale and rerouting share. Demand regeneration (job) unlocks changing the time window. |
| DEM-05 | Not done | Pedestrian and bicycle demand |
| UI-04 | Done | Ctrl+Z and Ctrl+Y in the intersection and network editors, and Escape closes tools and views |
| UI-12 | Not done | Detectors are drawn, but their live occupancy is not streamed |
| UI-16 | Partial | A live strip of signal-group aspects over the last two minutes, with mode changes, in the intersection inspector. There is no full timing-diagram view with interventions. |
| UI-18 | Partial | The inspector shows the live stage, aspects, mode and manual control. There is no enlarged schematic with queues. |
| UI-19, UI-21 | Done | |
| XI-04 | Not done | RTDB templates and their default actions need template definitions in XACT |
| XI-07 | Done | Changed-tags-only publishing; incidents and detector fault flags added |
| XI-08 | Done, not verified in XACT | `plugins/map-layer/traffic-live.js` registers the `traffic-live` Area Map layer and is the shared live module the widget uses |
| XI-10 | Done, not verified in XACT | XACT (branch `traffic-studio`) gained an application event relay on `xact.internal.event_request.<tenant>.<app>`. The service raises events for incidents, adapter fallbacks, run failures and import failures. |

### Not built in Phase 2

- NET-02 has no junction close-up view: turns are edited from the road panel.

## Phase 3

Status of the Phase 3 requirements, as of 2026-10-25. Same key and test approach as Phase 2: Go tests against SUMO 1.28 (and an embedded NATS server where adapters are involved), and the UI exercised in the development harness, not inside XACT.

| ID | Status | Notes |
| --- | --- | --- |
| NET-07 | Done | Refresh from OpenStreetMap (download or upload) converts the new snapshot into the draft's own base network, re-applies the draft's road edits that still fit, keeps intersection edits whose movements are unchanged, and lists the edits it dropped as conflicts (also in the health report). Later road edits apply to the refreshed base. |
| INT-10 | Done | Copy groups, stages, plans, schedule, transitions, intergreens and timing overrides to other intersections. Movements match by approach compass direction and turn (crossings by the arm they cross); the best quarter turn is found automatically. Detector references map to the target's detector on the same approach lane and purpose. Preview first; copies that fail validation are not applied. |
| INC-05 | Done | Tenant-wide incident template library with built-in templates, editing, "save as template" from a scenario's incidents, and placement on the map into a scenario (`apply_incident_template`). |
| DEM-03, DEM-08 | Done | OD method: grid zones with gateway zones at the boundary, productions and attractions from land use and buildings, a doubly constrained gravity model, periods following the time-of-day profile. OD editor: matrix table with cell edits, scaling, CSV download and upload, desire lines on the map. |
| DEM-13 – DEM-15 | Done | Count import (detector or road, per interval), route calibration by iterative proportional fitting with GEH before and after, and a GEH report with scatter plot for any run. |
| SCN-07, PRM-01 – PRM-07, PRM-09 | Done | Promotion packages (`.tspkg`, gzip tar with a manifest and checksum): dependencies resolved automatically; runs, results, audit logs and adapter keys excluded; dry run per object (new, changed with a readable difference, unchanged, conflict) with missing secrets and version mismatches; stable IDs; changed network versions added as new versions; one database transaction with file clean-up on failure; rollback; every step audited with the checksum. Data source registrations do not exist yet (P4), so none are exported. |
| PRM-08 | Not done | P4 (digital twin) |
| SIM-08 | Done | Save state during a run and fork from it with another controller or extra incidents. Two forks with the same control reproduce each other exactly. |
| CTL-03 | Done | Built-in `actuated` (MOVA-style), `max_pressure`, `ds_split` (SCATS-style) and `cyclic_optimizer` (SCOOT-style), plus SUMO's own actuated and delay-based programs. They are open approximations, described as such in the UI. |
| CTL-13 | Done | One adapter can control many intersections in one run; the gym environment and the optimizer use this. |
| CTL-16 | Done | `traffic_studio.gym.TrafficSignalEnv`: a CAP adapter driven by `reset`/`step`; observations are stage, time in stage and detector data; actions are stage choices; rewards from the tick measures. Works with gymnasium and numpy when installed, otherwise with lists. Tested end to end (30 steps, two episodes). |
| KPI-06 | Done | Optional HBEFA emissions per scenario (CO2, NOx, PM, fuel) in summaries, comparisons and reports |
| KPI-07 | Done | Arrivals on green, percent on green and platoon ratio per approach |
| RES-07 | Done | PDF reports for a run or a comparison (scenario and assumptions, network map, KPI tables, charts, attribution) with go-pdf/fpdf, the engine XACT's reporting uses. XACT's own report templates chart only XACT metric tags, so they cannot show run maps or KPIs. |
| XI-09 | Done, not verified in XACT | `plugins/widgets/traffic-studio/traffic-dashboards.js` registers intersection status, corridor travel time, network KPI tiles and a compact time-space diagram, fed by the `dashboard` operation (live while a run with a live view is active, otherwise the last run). |
| UI-14, UI-15, UI-17 | Done | Corridors workspace: green-wave band diagram with offset optimisation and apply, time-space diagram from run trajectories, Purdue coordination diagram per approach |
| UI-20 | Done | Optimizer: cycle, split and offset sweeps as a batch with common seeds, ranked with confidence intervals; apply the best to the draft |
| API-03 | Done | `traffic_studio.Studio`: any operation over REST (`POST /traffic/api/v1/ops/{op}`), queue a comparison batch, wait, and comparison, runs, series and CSV exports as pandas data frames (lists without pandas), PDF reports |
