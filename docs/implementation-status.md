# Phase 1 implementation status

Status of every Phase 1 requirement in [feature-specification.md](feature-specification.md), as of 2026-10-24.

**Key:** **Done**: implemented and tested. **Partial**: works, with the gap noted. **Not done**: not built yet. **Not verified**: built but not yet checked where it matters (usually inside XACT).

All testing so far used the development harness (`dev/run-dev.sh`) and Go integration tests against SUMO 1.28 and an embedded NATS server. The XACT application proxy (XP-1) now exists on the XACT `traffic-studio` branch (uncommitted); its tests pass and XACT's manifest loader accepts `plugins/applications/traffic.json`. The service has not yet run inside a real XACT installation.

## Acceptance criteria (spec §8, P1)

| # | Criterion | Status |
| --- | --- | --- |
| 1 | Select a 2 km² area and get a network, default scenario and health report within 3 minutes | **Done** in the harness. Overpass import of 0.58 km² and upload import of 2.4 km² (about 45 s) work. Not yet run inside XACT. |
| 2 | Start shows moving vehicles with correct position and heading and changing signals; pause, step, speed and stop work | **Done** in the harness and integration tests. Vehicle drawing was checked by reading canvas pixels, because the browser pane was hidden during testing; it still needs a visual check. |
| 3 | A view-only user can watch but not control | **Done** at the API level (tested over NATS) and in the UI (controls disabled) |
| 4 | Summary with network KPIs and a downloadable manifest; same seed gives identical KPIs | **Done** (tested) |
| 5 | Killing SUMO fails the run with a reason; a restart marks active runs interrupted with no orphans | **Done** (tested) |
| 6 | Live status, intersections and detectors appear in the XACT RTDB and show on the Area Map | **Not verified.** Publishing is tested against a fake ingest worker, not against XACT. |
| 7 | Smooth motion at 4 Hz with ±100 ms jitter; sizing table updated | **Partial.** Interpolation and the jitter buffer are built; the sizing measurement is done ([benchmark.md](benchmark.md)); smoothness has not been checked visually. |

## Requirements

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
| IMP-07 | Partial | The snapshot is kept, but there is no re-import or refresh action yet (refresh is NET-07, P3) |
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
