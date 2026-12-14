# Traffic Simulation Studio: Feature Specification

| | |
| --- | --- |
| Status | Draft 0.3, for review |
| Date | 2026-10-24 |
| Source | [Project specification](project-specification.md) |
| Application ID | `traffic` (XACT application manifest) |
| Server language | Go (1.25 or later) |
| UI | XACT plugin widgets, plain JavaScript |

**Revision history**

| Version | Changes |
| --- | --- |
| 0.1 | First draft from the README |
| 0.2 | Applied the answers to the open questions (see [section 9](#9-decisions-and-open-questions)): vehicle streams use a WebSocket through the XACT proxy instead of XACT NATS; common stage-level field device interface for TraCI and UG405; 50-intersection sizing; fixed-time scheduler as the only built-in strategy, with others and machine learning to be investigated; TomTom data stored with source tagging; no sharing between tenants; promotion to production added; South African timing defaults added as scenario settings |
| 0.3 | Minimum all-red corrected to 1 s; pedestrian defaults kept as scenario settings; WebSocket ticket login confirmed; promotion limited to moving configuration (software upgrades moved to [6.8](#68-deployment-and-documentation)); TomTom data retained only as long as its `Cache-Control` header allows: RTDB tags that go stale within that period with history recording off, and never stored in the application database |

---

## Contents

1. [Purpose and scope](#1-purpose-and-scope)
2. [Users, roles and permissions](#2-users-roles-and-permissions)
3. [Domain concepts](#3-domain-concepts)
4. [System architecture](#4-system-architecture)
5. [Feature requirements](#5-feature-requirements)
   - 5.1 [Network import](#51-network-import-imp)
   - 5.2 [Network model and editing](#52-network-model-and-editing-net)
   - 5.3 [Intersection editor](#53-intersection-editor-int)
   - 5.4 [Traffic demand](#54-traffic-demand-dem)
   - 5.5 [Scenario management](#55-scenario-management-scn)
   - 5.6 [Simulation control](#56-simulation-control-sim)
   - 5.7 [Incidents and events](#57-incidents-and-events-inc)
   - 5.8 [Signal model and safety supervisor](#58-signal-model-and-safety-supervisor-sig)
   - 5.9 [Control adapters and Control API](#59-control-adapters-and-control-api-ctl)
   - 5.10 [Field device adapters](#510-field-device-adapters-fld)
   - 5.11 [Traffic measures](#511-traffic-measures-kpi)
   - 5.12 [Results, comparison and reporting](#512-results-comparison-and-reporting-res)
   - 5.13 [Digital twin](#513-digital-twin-twn)
   - 5.14 [XACT integration](#514-xact-integration-xi)
   - 5.15 [User interface](#515-user-interface-ui)
   - 5.16 [Automation API](#516-automation-api-api)
   - 5.17 [Promotion to production](#517-promotion-to-production-prm)
6. [Non-functional requirements](#6-non-functional-requirements)
7. [Configuration](#7-configuration)
8. [Delivery phases and acceptance criteria](#8-delivery-phases-and-acceptance-criteria)
9. [Decisions and open questions](#9-decisions-and-open-questions)
10. [Appendices](#appendices)

---

## 1. Purpose and scope

### 1.1 Purpose

Traffic Simulation Studio is an integrated workbench for traffic simulation, signal control algorithm testing and traffic digital twins. It is delivered as an application on the XACT IoT server. Synchro Studio is the commercial reference point. This product focuses on microsimulation with SUMO, pluggable control algorithms and live data rather than on capacity-analysis worksheets.

The result must be a professional, production-ready tool: secure, multi-tenant, observable, reproducible and documented.

### 1.2 In scope

- Importing an existing road network from OpenStreetMap and producing a runnable SUMO simulation without manual file editing.
- Correcting the imported model so that it matches reality: lanes, turns, signals, detectors and stage definitions.
- Demand generation, editing and calibration.
- Scenario management, including what-if variants such as incidents, roadworks and demand changes.
- Interactive and batch simulation with live map display.
- Pluggable signal control algorithms, both built-in and external.
- Traffic measures and comparison of scenarios and control strategies.
- A digital twin mode that displays live field data with the same UI.
- Integration with XACT users, permissions, dashboards, the Area Map, the RTDB, history, events and reports.

### 1.3 Out of scope

- **Transport planning.** The tool does not design new roads, forecast long-term demand or run four-step planning models. It optimizes existing networks. Network editing exists only to correct the model of the existing network.
- **SUMO GUI.** All visualization is in XACT. The SUMO GUI is not installed or used.
- **Certified controller configuration.** The tool does not replace vendor tools for programming physical controllers.
- **Physical signal control in early phases.** Digital twin mode is read-only until phase 5 (see [TWN-12](#513-digital-twin-twn)).
- **Sharing between tenants.** Networks, scenarios, runs and results are never shared between tenants. Moving configuration from a test system to production is covered by [promotion](#517-promotion-to-production-prm).

### 1.4 Conventions

- **MUST**, **SHOULD** and **MAY** follow RFC 2119.
- Each requirement has an ID, such as `IMP-03`, and a delivery phase tag, `[P1]` to `[P5]`. The phases are defined in [section 8](#8-delivery-phases-and-acceptance-criteria).
- "The service" means the `traffic-studio` Go process. "The Studio" means the main UI widget.

### 1.5 How this spec reads the README

| README statement | Interpretation in this spec |
| --- | --- |
| "Field device adapters" and "Street data adapters" (TraCI, UTMC) | These overlap, so they are merged into one concept: **Field Device Adapters** (FDA), the southbound interface to the street, whether simulated or physical. External measurement feeds such as TomTom are a separate concept: **Traffic Data Sources**. |
| "Control API or UTMC interface" | Both. The **Control Adapter Protocol** is the northbound interface for algorithms. UTMC (UG405 over SNMP) is a southbound field device adapter for physical controllers. It shares one stage-level interface with the TraCI adapter; P2 defines that interface, and the UG405 implementation comes later. |
| "Not a planning tool" | Editing is limited to correcting the model of the existing network. Adding roads that do not exist is not a supported workflow. |
| "Install only the simulation engine and netconvert" | `duarouter` is also required for routing. It ships in the same SUMO package. SUMO's Python tools are optional, and the required pipeline does not depend on them. |
| NATS topics or REST API | NATS for operations, REST for bulk transfer, and a WebSocket for live vehicle data. The WebSocket bypasses XACT's NATS broker and RTDB. See [4.3](#43-communication-with-xact). |

---

## 2. Users, roles and permissions

### 2.1 Personas

| Persona | Goals | Typical tasks |
| --- | --- | --- |
| **Traffic engineer** | Test what-if scenarios on an existing network; tune signal timings | Import an area, correct intersections, build scenarios, add roadworks, compare timing plans, export reports |
| **Algorithm developer or student** | Test a new control algorithm against baselines under repeatable conditions | Write an external adapter with the SDK, run batch experiments with multiple seeds, compare against fixed-time control and other strategies, train machine-learning controllers |
| **Operator or viewer** | Monitor the live network in digital twin mode, or watch a running simulation | View the map, dashboards and alarms; acknowledge events |
| **Administrator** | Deploy and secure the application | Install the manifest, register adapters and data sources, manage quotas and retention |

### 2.2 Permissions

The XACT application manifest declares the resource `traffic-studio` with four permissions. XACT administrators grant them to roles. The service rechecks the live XACT session and permission on every request, as the public-bus application does.

| Permission | Grants |
| --- | --- |
| `view` | View networks, scenarios, runs, results, live sessions and the digital twin. Export results. |
| `operate` | Everything in `view`, plus: start, pause and stop interactive sessions; queue batch runs; create and clear incidents during a run; take manual control of a simulated intersection. |
| `engineer` | Everything in `operate`, plus: import networks; edit networks, intersections, detectors, demand, scenarios and control plans; publish network versions; delete own runs. |
| `admin` | Everything in `engineer`, plus: register control adapters and data sources and rotate their keys; set quotas and retention; delete any object; enable physical control in digital twin mode. |

- **ROLE-01** [P1] Every operation MUST declare its required permission. The service MUST reject a request whose live session lacks it, and log the rejection.
- **ROLE-02** [P1] The UI MUST hide or disable controls the user cannot use. The server check stays authoritative.
- **ROLE-03** [P2] Interactive sessions MUST have a single **controller** at a time, the user holding the control lock. Other users with `view` can watch. A user with `operate` can request the lock. It transfers when released or after the controller has been idle for a configurable time.

---

## 3. Domain concepts

### 3.1 Glossary

| Term | Meaning |
| --- | --- |
| **Network** | A named geographic area, such as a city or subarea, with its road model. It belongs to one XACT tenant and scope. |
| **Network version** | An immutable snapshot of a network: OSM source, import profile, correction patches and the generated SUMO files. Scenarios and runs reference a specific version. |
| **Intersection** | A signalized junction managed by the tool. It contains signal groups, stages, an intergreen matrix and detectors. |
| **Signal group** | A set of lane-to-lane movements that always show the same signal aspect. Both UK and NEMA terminology call this a *phase*. |
| **Stage** | A set of non-conflicting signal groups that receive green together. Control algorithms select stages. |
| **Intergreen** | The minimum time between the end of green for one signal group and the start of green for a conflicting group. |
| **Control plan** | A timing plan for an intersection or group of intersections: cycle, stage sequence, splits and offset. Plans can be scheduled by time of day. |
| **Control adapter** | A control algorithm. It reads detector data and signal state and decides which stage to run. It can be built in or external. |
| **Field device adapter (FDA)** | The interface to the street. It reads detectors and signal state and applies signal outputs. Implementations: SUMO through TraCI, and UTMC. |
| **Traffic data source** | An external measurement feed, such as TomTom traffic flow, used live in the digital twin. How long its data may be kept depends on the source's terms ([NFR-62](#67-licensing-and-attribution)). |
| **Detector** | A sensor: an induction loop (SUMO E1), a lane-area detector (E2), an entry-exit detector (E3) or a pedestrian push button. |
| **Zone (TAZ)** | A traffic analysis zone used for origin-destination demand. |
| **Demand set** | Vehicle, pedestrian and bicycle demand for a time window: OD matrices, entry flows, routes, vehicle mix and time-of-day profile. |
| **Scenario** | A runnable combination of a network version, demand set, control assignment, incidents and simulation parameters. |
| **Run** | One execution of a scenario with a specific seed. It stores results and a manifest that makes it reproducible. |
| **Session** | A run executed interactively: paced, visualized and controllable. |
| **Batch** | A set of runs executed headless and as fast as possible, such as several control variants across several seeds. |
| **Live binding** | The single session, or the digital twin, whose state a network publishes to the XACT RTDB. |
| **Corridor** | An ordered sequence of intersections and links, used for travel times, time-space diagrams and green waves. |

### 3.2 Entity relationships

```
Tenant / Scope
 └─ Network
     ├─ Network version (immutable once published)
     │   ├─ Intersections ── Signal groups, Stages, Intergreen matrix, Detectors
     │   ├─ Corridors
     │   ├─ Zones (TAZ) and boundary entry/exit points
     │   └─ Control plans (versioned)
     ├─ Demand sets (versioned)
     ├─ Scenarios (revisioned; may derive from a parent scenario)
     │   └─ Runs ── Results (time series, trip records, events, raw SUMO outputs)
     ├─ Comparisons (saved run selections)
     └─ Digital twin binding ── Field device adapters, Traffic data sources
Control adapters (tenant-wide registry)
Incident library (tenant-wide templates)
```

### 3.3 Lifecycles

- **Network version:** `importing` → `draft` (editable) → `validated` → `published` (immutable) → `archived`. Editing a published version creates a new draft.
- **Run:** `queued` → `starting` → `running` ⇄ `paused` → `completed`, `failed`, `cancelled` or `interrupted`. A run becomes `interrupted` when the service restarts while it is active.
- **Incident:** `planned` → `active` → `cleared`.

---

## 4. System architecture

### 4.1 Component overview

```
┌──────────────────────── Browser (XACT dashboard) ──────────────────────────┐
│ traffic-studio widget · dashboard widgets · live traffic map layer         │
│   window.XACT.applications.request()  ·  REST  ·  live WebSocket           │
└───────────────┬───────────────────────────────┬─────────────────────────────┘
                │ NATS (WebSocket)              │ HTTPS + WSS /xact/traffic/...
┌───────────────▼───────────────────────────────▼─────────────────────────────┐
│ XACT server: auth, permissions, NATS broker, RTDB, history, events,        │
│   reports, application registry  │  application proxy (XP-1): forwards   │
│                                   │  bytes only, no NATS or RTDB involved │
└───────────────┬───────────────────────────────┬─────────────────────────────┘
                │ NATS (scoped service account) │ HTTP + WebSocket (proxied)
┌───────────────▼───────────────────────────────▼─────────────────────────────┐
│ traffic-studio (Go)                                                          │
│  api · store · importer · demand · session manager · signal engine         │
│  control host · field layer · KPI engine · results · twin · xact bridge    │
└──────┬───────────────┬──────────────────┬──────────────────┬───────────────┘
       │ exec          │ TraCI (TCP)      │ NATS             │ HTTPS / SNMP
┌──────▼──────┐ ┌──────▼──────┐  ┌────────▼────────┐  ┌──────▼──────────────┐
│ netconvert  │ │ sumo        │  │ External control│  │ UTMC outstations,   │
│ duarouter   │ │ (1 process  │  │ adapters (any   │  │ TomTom APIs,        │
│ polyconvert │ │ per run)    │  │ language, SDK)  │  │ Overpass API        │
└─────────────┘ └─────────────┘  └─────────────────┘  └─────────────────────┘
```

### 4.2 Service modules

The service is a single Go binary, `cmd/traffic-studio`. It is divided into internal packages with clear interfaces so that each can be tested on its own.

| Module | Responsibility |
| --- | --- |
| `api` | NATS operation handlers, REST handlers, permission checks, request validation, idempotency and revision checks |
| `store` | Application database (SQLite or PostgreSQL) and migrations |
| `files` | Data directory layout, quotas and retention |
| `importer` | Area selection, OSM download or upload, `netconvert`/`polyconvert` orchestration, conversion of guessed signal programs to the stage model, validation report |
| `demand` | Zone derivation, demand generation, `duarouter` orchestration, calibration |
| `sumo` | SUMO process lifecycle: launch, ports, resource limits, logs, orphan cleanup |
| `traci` | Native Go TraCI client: commands, subscriptions, version negotiation |
| `session` | Run lifecycle, clock and pacing, control lock, batch queue and workers |
| `signal` | Stage-to-signal-state engine, intergreens, safety supervisor |
| `control` | Control adapter host: built-in algorithms and the external protocol |
| `field` | Common field device interface, the SUMO FDA with its virtual controller, the UG405 FDA (later), and fault injection |
| `stream` | Live WebSocket endpoint: tickets, per-viewer viewport filtering, frame encoding, backpressure |
| `kpi` | Measure estimators and time aggregation |
| `results` | Results storage, comparison, statistics, export |
| `twin` | Traffic data source ingestion and digital twin state |
| `xact` | RTDB publishing, templates, events, XACT session lookup |

### 4.3 Communication with XACT

The README allows NATS topics or a REST API. Each channel is used for what it suits:

| Channel | Mechanism | Used for |
| --- | --- | --- |
| **Operations** | NATS request/reply on `xact.app.v1.{tenant}.traffic.{scope}.request.{operation}` through `window.XACT.applications.request()` | All configuration and control: CRUD, starting runs, incidents, session control. This is the existing XACT mechanism. Permission enforcement and scoping come with it. |
| **Live streams** | WebSocket from the service to the browser at `/xact/traffic/ws`, passed through the XACT application proxy ([XP-1](#44-required-xact-platform-extensions)). It does not use XACT's NATS broker or RTDB. See [4.7](#47-live-stream). | High-rate data: vehicle and pedestrian positions, signal states, link states, session status, live events |
| **Bulk transfer** | REST under the unique prefix `/xact/traffic/api/v1/...`, proxied by XACT to the service ([XP-1](#44-required-xact-platform-extensions)) | OSM file uploads, network geometry downloads, exports (promotion packages, CSV, PDF), large result sets |
| **RTDB** | `xact.internal.ingest_request.{tenant}.TRAFFIC...` and `delete_request` | Durable, low-rate state for the live binding: intersections, detectors, corridors, network status. Standard XACT dashboards, alarms and history then work without changes. |
| **Adapters** | NATS within the application namespace (see [CTL](#59-control-adapters-and-control-api-ctl)) | External control adapters and producers |

Individual vehicles never pass through XACT's NATS broker or RTDB. Thousands of short-lived vehicles per minute would create heavy node churn and history that no one needs, and XACT has no reason to track them. Vehicles travel only on the live WebSocket, where the proxy forwards bytes without inspecting them.

**Why not NATS for live streams.** XACT's NATS authenticator fixes each browser's permissions when the browser connects: its own inbox, the RTDB tree and tag broadcasts. The service cannot widen those permissions, whether by creating a stream or otherwise. Its service account also cannot publish into browser inboxes beyond single request replies. A NATS stream would therefore need XACT changes, while a WebSocket through the planned proxy needs none.

### 4.4 Required XACT platform extensions

These are generic, domain-independent changes to XACT, in the same spirit as the existing `integration/xact-generic.patch` in fleet-tracking.

| ID | Extension | Needed by |
| --- | --- | --- |
| **XP-1** | **Generic application proxy** (agreed; it will also serve fleet-tracking). See the requirements below. Today the only application REST endpoints are hard-coded for `public_bus` inside XACT. | P1, for OSM upload, geometry and the live WebSocket |
| **XP-2** | **Scheduler and automation hook** (optional). A Scheduler task type or visual-script node that invokes an application operation, for example a nightly batch regression. | P4 |

Proxy requirements for XP-1:

- A simple configuration per application: a path prefix (`traffic`), an upstream (`http://127.0.0.1:8093`), a maximum request body size and timeouts. The configuration format is XACT's choice; the manifest `http` block in [Appendix A](#appendix-a-application-manifest) is one option.
- Requests to `/xact/{prefix}/*` are authenticated by XACT with the normal Bearer token and forwarded with the token, so the application can recheck the live session and permission. Cookies are stripped.
- **WebSocket upgrades** MUST be forwarded on the paths the configuration marks as WebSocket paths (here `/xact/traffic/ws`). Browsers cannot send an `Authorization` header on a WebSocket, so XACT does not authenticate these upgrades itself. As agreed, login is left to the application, which authenticates them with a single-use ticket ([4.7](#47-live-stream)). XACT MUST still reject upgrades whose `Origin` does not match its own origin.
- Responses and WebSocket frames MUST be streamed without buffering. Large downloads and long-lived sockets must not be held in XACT memory or cut off by short HTTP timeouts.

Until the proxy is available, development builds MAY point the widget straight at the service's listener ([4.7](#47-live-stream)); the ticket authentication is identical.

### 4.5 Storage

- **STO-01** [P1] The service MUST use its own database. SQLite is the default (`sqlite:./data/traffic.db`) and PostgreSQL is supported for production. It MUST NOT share XACT's database, following the fleet-tracking precedent.
- **STO-02** [P1] Generated and uploaded files MUST live under `TRAFFIC_DATA_DIR`, with one directory per network as the README requires:

```
$TRAFFIC_DATA_DIR/<tenant>/<scope>/networks/<network-id>/
  source/            area.geojson, source.osm.xml[.gz], provenance.json
  versions/<n>/      network.net.xml, patches/*.xml (edges, connections, tllogic),
                     landuse.poly.xml, zones.taz.xml, detectors.add.xml,
                     geometry.json.gz (WGS84 for the UI), validation.json
  demand/<set>/<r>/  *.trips.xml, *.rou.xml, vtypes.add.xml
  runs/<run-id>/     simulation.sumocfg, run.json (manifest), sumo.log,
                     outputs/ (tripinfo, edgedata, detector, queue, summary; gzip)
```

- **STO-03** [P1] The database is the source of truth for configuration. Files are derived artifacts and can be regenerated from the database plus the source snapshot, except raw run outputs.
- **STO-04** [P2] Run results MUST be aggregated into the database for fast querying (see [RES](#512-results-comparison-and-reporting-res)). Raw SUMO outputs are kept compressed, subject to retention.
- **STO-05** [P1] Every configuration object (network, version, intersection, detector, plan, demand set, scenario, adapter registration) MUST have a globally unique, stable ID, such as a UUIDv7, from the moment it is created. Promotion between installations ([PRM](#517-promotion-to-production-prm)) depends on this.

### 4.6 Processes and concurrency

- One SUMO process per active run, launched with `--remote-port` on a free loopback port and controlled only by the service.
- Interactive sessions and batch workers have separate limits: `TRAFFIC_MAX_SESSIONS` and `TRAFFIC_BATCH_WORKERS`. Batch runs wait in a persistent queue.
- SUMO, `netconvert` and `duarouter` run as child processes in their own process group, with timeouts and optional memory limits. Arguments are passed as argument arrays and never through a shell.

### 4.7 Live stream

The live stream carries vehicle positions and other high-rate state straight from the service to each browser. It is used by the Studio widget and by the live traffic map layer for XACT's Area Map ([XI-08](#514-xact-integration-xi)).

**Connection and authentication**

- **STR-01** [P1] To connect, the widget calls the `open_stream` operation over XACT NATS. This operation requires `view` permission and returns a WebSocket URL and a ticket. The ticket is single-use, expires after 30 seconds, and is bound to the user, tenant, scope and session.
- **STR-02** [P1] The service MUST accept a WebSocket upgrade only with a valid ticket and an `Origin` listed in `TRAFFIC_ALLOWED_ORIGINS`. Tickets are random, stored only as hashes, and never logged.
- **STR-03** [P1] The service MUST recheck the user's XACT session and permission at least every 5 minutes. It MUST close the socket when the session expires or the permission is revoked.
- **STR-04** [P1] The WebSocket URL defaults to the proxied path `/xact/traffic/ws`. `TRAFFIC_PUBLIC_WS_URL` MAY point browsers straight at the service instead, either for development or if measurements show the proxy adds too much overhead. In production that direct endpoint must use TLS.

**Messages**

- **STR-05** [P1] The client sends `subscribe` with the session ID, channels and viewport (bounding box and zoom). It sends `viewport` whenever the map moves.
- **STR-06** [P1] The server sends:
  - `vehicles`: a full frame (key frame) on subscribe and periodically, otherwise frames containing only changes. Each record has a numeric vehicle index, class, latitude, longitude, heading, speed and state flags (braking, stopped, emergency). A separate `dictionary` message maps indexes to SUMO IDs and vehicle types to dimensions.
  - `persons`: the same as `vehicles`, for pedestrians.
  - `signals`: signal group aspects and stage per intersection, sent on change.
  - `links`: speed relative to free flow, density and queue per edge, sent at 1 Hz for low-zoom congestion colouring.
  - `status`: simulation time, real-time factor, counts and adapter health.
  - `events`: incidents, interventions, fallbacks and run state changes.
- **STR-07** [P1] The frame rate defaults to 4 Hz (`TRAFFIC_STREAM_HZ`), and each client may request 1 to 10 Hz. Every message carries a protocol version, a sequence number and the simulation time.
- **STR-08** [P2] The server sends each client only the vehicles in its viewport, plus a margin. Below the vehicle zoom threshold ([UI-08](#5153-map-display)) it sends `links` instead of vehicles.
- **STR-09** [P1] JSON in column arrays is the v1 encoding. A binary encoding MAY be added later if measurements justify it; clients negotiate the encoding on subscribe.

**Backpressure**

- **STR-10** [P1] A slow client MUST NOT slow the simulation or other clients. When a client's send buffer is full, the service drops that client's queued frames and sends the next key frame.

---

## 5. Feature requirements

### 5.1 Network import (IMP)

The goal is to go from "area on a map" to "runnable simulation" with no manual steps. The `sumo-experiments` project already validated this workflow for Cape Town's M3 corridor; this pipeline should reuse its lessons on provenance, left-hand traffic and signal audit.

**Area selection**

- **IMP-01** [P1] *File → New network from map* MUST show an OSM tile map. The user can draw a rectangle or a polygon, search for a place, and see the area in km² while drawing.
- **IMP-02** [P1] The area MUST be limited to `TRAFFIC_MAX_IMPORT_KM2` (default 25 km²) to respect shared Overpass infrastructure. Larger areas MUST be imported from an uploaded OSM file.
- **IMP-03** [P1] *File → Import OSM file* MUST accept `.osm` or `.osm.xml` files, optionally gzip-compressed, up to a configurable size (default 200 MB), through the REST upload. An optional clipping polygon can be drawn after upload.
- **IMP-04** [P2] *File → Import SUMO network* MUST accept an existing `.net.xml`, for users who already have a calibrated network. It MUST require the file to contain geo-referencing (`<location>` with a projection).

**Download and provenance**

- **IMP-05** [P1] The service MUST download road data (highways, signal nodes, turn restrictions, and optionally land use, buildings and amenities for demand) from a configurable Overpass endpoint (`TRAFFIC_OVERPASS_URL`). It MUST use a polite user agent, retry with backoff and enforce a timeout.
- **IMP-06** [P1] The service MUST store `provenance.json` with the endpoint, exact query, timestamp, SHA-256 of the response, licence (ODbL) and attribution text.
- **IMP-07** [P1] Re-importing MUST reuse the cached snapshot unless the user chooses *Refresh from OSM*, which creates a new network version.

**Conversion**

- **IMP-08** [P1] The service MUST run `netconvert` with a versioned **import profile**. The default profile covers: road-class filtering for motor vehicles, junction joining, ramp and roundabout inference, OSM signal interpretation, signal guessing and joining, street names in the output, and isolated-edge removal. If pedestrians and bicycles are enabled, it also guesses sidewalks, crossings and bike lanes. Profiles are stored in the database and recorded in each version.
- **IMP-09** [P1] Driving side MUST be detected from the area's country and passed to `netconvert` (`--lefthand` for South Africa, the UK and similar). The user can override it.
- **IMP-10** [P1] The service MUST run `polyconvert` for land-use polygons when demographic demand is enabled.
- **IMP-11** [P1] The service MUST convert network coordinates to WGS84 using the projection recorded in `net.xml`. It MUST produce `geometry.json.gz` with edges, lanes, junctions, signal positions, names and speed limits for the UI. The UI never handles projected coordinates.
- **IMP-12** [P1] Every guessed signal program MUST be converted into the stage model ([SIG](#58-signal-model-and-safety-supervisor-sig)). Yellow phases become intergreens, and links are grouped into signal groups. Each intersection is flagged `auto-generated, unverified` until an engineer reviews it.
- **IMP-13** [P1] Default detectors MUST be placed on every approach lane of every signalized intersection: a stop-line lane-area detector and an advance induction loop at a configurable distance (default 40 m). They are flagged as auto-generated.
- **IMP-14** [P1] Boundary edges MUST be identified as entry and exit points for demand.

**Validation and progress**

- **IMP-15** [P1] After conversion the service MUST produce a **network health report**: disconnected components, dead ends, very short edges, signals without detectors, junctions with unusual geometry, unroutable OD pairs, and intersections whose signal program could not be converted. Each item links to its map location.
- **IMP-16** [P1] Import MUST run as a background job with step-by-step progress (download, convert, detectors, demand, validate) visible in the UI. It can be cancelled. A failure shows the failing step and the tool's log excerpt.
- **IMP-17** [P1] On success the network MUST include a **default scenario** that runs straight away ([DEM-01](#54-traffic-demand-dem)).
- **IMP-18** [P1] Signal positions MUST be exported as CSV and GeoJSON for audit against local knowledge, as in `sumo-experiments`.

### 5.2 Network model and editing (NET)

Edits correct the model; they do not design new roads. Edits are stored as SUMO plain-XML **patch files** (edges, connections, traffic-light logic) and applied by re-running `netconvert` on the base network. Manual corrections therefore survive regeneration and are never edits to generated files only.

- **NET-01** [P2] The user MUST be able to select an edge or lane on the map and edit: number of lanes, lane widths, allowed vehicle classes per lane, speed limit, name, and priority.
- **NET-02** [P2] The user MUST be able to edit turn connections at a junction (which lane may turn where) using a junction close-up view.
- **NET-03** [P2] The user MUST be able to convert a junction to signalized or unsignalized, and join or split signal clusters.
- **NET-04** [P2] Every edit MUST be undoable and redoable within the editing session. A list of pending changes is shown before saving.
- **NET-05** [P2] Saving a draft MUST regenerate the network, re-run validation ([IMP-15](#51-network-import-imp)) and show differences from the previous version.
- **NET-06** [P2] *Publish version* MUST freeze the draft. Scenarios can only run against published versions or a working draft; runs against a draft are labelled as such.
- **NET-07** [P3] *Refresh from OSM* MUST re-apply existing patches on top of the new snapshot and report conflicts, for example a patched edge that no longer exists.
- **NET-08** [P2] The user MUST be able to define **corridors** by clicking a sequence of intersections. The service derives the path and distances.
- **NET-09** [P2] Networks MUST have properties: name, description, region profile (driving side, signal sequence convention, units and initial timing defaults for new scenarios), time zone, and an optional link to an XACT organisation area.

### 5.3 Intersection editor (INT)

The README asks for an editor to "place and name traffic lights, detectors, stage properties: physical traffic flows, demand dependent etc."

- **INT-01** [P2] The intersection editor MUST open from the map or the intersection list. It shows a junction schematic with lanes, movements, signal heads and detectors, and the street map underneath.
- **INT-02** [P2] The user MUST be able to name the intersection and set its external reference, such as a controller ID or UTMC SCN.
- **INT-03** [P2] **Signal groups:** create, rename and delete. Assign movements (lane-to-lane connections, pedestrian crossings) to groups by clicking. Set type (traffic, filter or indicative arrow, pedestrian, bicycle), minimum green, amber, red-amber when the region uses it, and pedestrian clearance.
- **INT-04** [P2] **Conflict and intergreen matrix:** derive conflicts from movement geometry, prefill intergreens from the timing defaults and approach speeds, and let the user edit the matrix. Intergreens the user has not set explicitly are recalculated from each scenario's timing defaults ([SCN-09](#55-scenario-management-scn)) when it runs. Invalid stages, those containing conflicting groups, MUST be rejected.
- **INT-05** [P2] **Stages:** define stages as sets of signal groups. Properties per stage:
  - "Physical traffic flows": the movements that receive green, highlighted on the schematic
  - minimum and maximum green
  - demand-dependent (runs only when one of its demand sources is active) or fixed (always appears)
  - demand sources, such as detectors or push buttons
  - extension detectors and gap time, used by vehicle-actuated control
- **INT-06** [P2] **Stage sequence:** define permitted stage transitions, the normal cyclic order and any prohibited moves. The service MUST calculate interstage durations from the intergreen matrix.
- **INT-07** [P2] **Detectors:** place, move, delete and name detectors on lanes. Set type (E1 loop, E2 lane area, E3 entry-exit, push button), length and position, and purpose (stop-line, advance, exit, count, queue, presence).
- **INT-08** [P2] **Control plans:** edit fixed-time plans (cycle, stage splits, offset, reference point) and a time-of-day schedule. Show a stage timing diagram as the plan is edited.
- **INT-09** [P2] The editor MUST validate the intersection before saving: every movement belongs to a signal group, every stage is conflict-free, minimums are at least the region minimums, and plans fit their cycle. Saving clears the `unverified` flag only when the user explicitly confirms review.
- **INT-10** [P3] Users MUST be able to copy signal group, stage and plan definitions from one intersection to a similar one, with movement mapping.

### 5.4 Traffic demand (DEM)

The README requires default routes and traffic so that a simulation can run immediately, with routes calculated from demographics such as residential and business areas. It also asks for editing features.

**Default demand**

- **DEM-01** [P1] On import the service MUST generate a default demand set and a default scenario with these defaults: a 15-minute warm-up followed by a one-hour measurement window starting at 07:00 local time, a vehicle mix of passenger cars, light goods vehicles, heavy vehicles, buses and motorcycles, and a total demand scaled so that the busiest entry runs at a target volume-to-capacity ratio (default 0.7). *Implemented (P1):* the demand level is set by SUMO load tests that find the highest share of generated demand running without gridlock, then apply a 0.9 margin, because a per-entry ratio does not account for unsignalized junctions. See [demand-quick-method.md](demand-quick-method.md).
- **DEM-02** [P1] The quick demand method MUST weight trip origins and destinations by land use. In the morning peak, origins are weighted to residential areas and destinations to commercial, industrial, retail and education areas; this reverses in the evening peak. A configurable through-traffic share runs between boundary entry and exit points.
- **DEM-03** [P3] The demographic demand method MUST derive zones from land-use polygons and building density. Zone productions and attractions are estimated by time of day, distributed with a gravity model to produce an OD matrix, and converted to trips.
- **DEM-04** [P1] Trip generation MUST be implemented in Go. Routing MUST use `duarouter` with repair and loop removal. Unroutable trips are removed, counted and shown in the import report. SUMO's Python tools MUST NOT be required.
- **DEM-05** [P2] Pedestrian and bicycle demand MUST be optional and generated on sidewalks, crossings and bicycle-permitted lanes.

**Editing**

- **DEM-06** [P2] **Entry flow editor:** vehicles per hour per entry point per 15-minute interval, by vehicle class.
- **DEM-07** [P2] **Route editor:** draw a route on the map by clicking edges, assign a flow profile and vehicle class, and view existing routes with their flow.
- **DEM-08** [P3] **OD matrix editor:** a zone-by-zone grid per period with totals, import and export as CSV, and a map of desire lines.
- **DEM-09** [P2] **Vehicle mix and types:** edit class shares and vehicle type parameters: length, acceleration, maximum speed, driver imperfection and emission class. Minibus taxis MUST be available as a type, since they are significant in the South African context.
- **DEM-10** [P2] **Time-of-day profile:** an editable curve of demand by 15-minute interval.
- **DEM-11** [P2] **Global demand scale:** a percentage multiplier on a scenario, for example 80% to 130%, for sensitivity tests.
- **DEM-12** [P2] **Dynamic routing:** a configurable share of vehicles that reroute in response to congestion (the SUMO rerouting device), so that incidents divert traffic realistically.

**Calibration**

- **DEM-13** [P3] Users MUST be able to import counts as CSV (detector, edge or turning movement; interval; count), or select detector history from the digital twin.
- **DEM-14** [P3] The service MUST adjust route flows to match counts. A native Go route-sampling method is preferred; SUMO's `routeSampler.py` MAY be used where Python is available.
- **DEM-15** [P3] The service MUST report calibration quality with the GEH statistic per count and the share of counts with GEH below 5 (target at least 85%, per UK DMRB), plus a scatter plot of observed against modelled counts.

### 5.5 Scenario management (SCN)

The README requires multiple scenarios per network, such as morning peak or weekend.

- **SCN-01** [P1] A scenario MUST contain: network version, time window (start time of day, duration, warm-up), demand set and scale, control assignment, signal timing defaults ([SCN-09](#55-scenario-management-scn)), incident set, simulation parameters (step length, seed, replications, teleport time, rerouting share, pedestrian model, emissions on or off), observability mode ([CTL-14](#59-control-adapters-and-control-api-ctl)) and output selection.
- **SCN-02** [P2] Users MUST be able to create, rename, describe, duplicate and delete scenarios. Deletion is blocked while runs reference the scenario, unless the user chooses to delete the runs too.
- **SCN-03** [P2] **Derived scenarios:** create a scenario from a parent with selected overrides, for example "AM peak + roadworks on Main Road". The UI MUST show which settings are inherited and which are overridden. Changes to the parent flow to children.
- **SCN-04** [P2] Scenarios MUST be revisioned. Every run records the exact revision it used. Editing a scenario does not change past runs.
- **SCN-05** [P2] **Control assignment:** assign a control adapter and plan or plan schedule to each intersection, with bulk actions such as "all intersections in this corridor use adapter X".
- **SCN-06** [P2] **Control variants:** a scenario can define a list of control configurations to compare. *Run comparison* queues the same scenario for each variant and each seed, using common random numbers (identical demand and seeds across variants). This is the main workflow for the README's request to compare control adapters easily.
- **SCN-07** [P3] Users MUST be able to move a scenario and its dependencies to another installation of the same organisation, for example from test to production, with a promotion package ([PRM](#517-promotion-to-production-prm)). Runs and results are never shared between tenants.
- **SCN-08** [P2] Scenarios MUST support tags and search, such as "AM", "weekend" or "roadworks".
- **SCN-09** [P1] **Signal timing defaults** MUST be scenario settings, so a derived scenario can test different values:
  - amber
  - minimum all-red
  - minimum pedestrian walk
  - minimum pedestrian clearance
  - pedestrian walking speed (default 1.2 m/s)

  New scenarios copy their defaults from the network's region profile ([SIG-07](#58-signal-model-and-safety-supervisor-sig)). Pedestrian clearance for each crossing is calculated as crossing length divided by walking speed, but never less than the minimum. A value set explicitly on an intersection overrides the scenario default. The scenario editor MUST show which intersections override which values.

### 5.6 Simulation control (SIM)

- **SIM-01** [P1] *Simulate → Start* MUST start an interactive session for the selected scenario: allocate a SUMO process, connect with TraCI, set up subscriptions, bind the network's live view, and begin paced execution.
- **SIM-02** [P1] Controls MUST include Start, Pause and Resume, Stop, Step (one control interval) and Speed (0.25×, 0.5×, 1×, 2×, 5×, 10×, 20× and maximum).
- **SIM-03** [P2] Controls SHOULD also include Reset (restart the same revision and seed), Jump to time (fast-forward without rendering) and Step N seconds.
- **SIM-04** [P1] The status bar MUST show: simulated time of day, achieved real-time factor, vehicles running, inserted, arrived and waiting to be inserted, teleports, step time, adapter health and connection state.
- **SIM-05** [P1] Stop MUST end the run cleanly, flush outputs and compute final results. Closing the browser MUST NOT stop the run. Sessions with no viewers MUST pause after a configurable idle time (default 10 minutes) and stop after a longer one (default 2 hours) to free resources.
- **SIM-06** [P2] *Simulate → Run batch* MUST queue headless runs: a scenario, several seeds, or a comparison set. The UI shows queue position, progress, estimated time remaining and cancel.
- **SIM-07** [P1] If SUMO exits unexpectedly, the run MUST be marked `failed`. Partial results up to the failure are kept, the SUMO log excerpt is captured, and the user is told why.
- **SIM-08** [P3] **Save state and fork:** pause, save SUMO state, and start a new run from that moment with a different incident or control setting. This allows like-for-like comparisons from an identical starting state.
- **SIM-09** [P1] Step length MUST default to 0.5 s and be configurable from 0.1 s to 1.0 s. The control interval MUST default to 1 s.
- **SIM-10** [P1] Each run MUST record a manifest (`run.json`) with: network version hash, scenario revision, demand file hashes, seed, SUMO version, service version, adapters with their versions and configuration, and start and end times. *Re-run* reproduces it.
- **SIM-11** [P2] Users with `operate` MUST be able to take manual control of a simulated intersection: select a stage, hold or release. Manual control is shown on the map and in the event log, and is subject to the safety supervisor.

### 5.7 Incidents and events (INC)

The README requires the ability to create accidents, roadworks and other incidents to test how control algorithms respond.

- **INC-01** [P2] Users MUST be able to create incidents interactively during a run by right-clicking a lane, edge, intersection or detector on the map. They can also plan incidents in a scenario with a start offset and a duration.
- **INC-02** [P2] Supported incident types:

| Type | Parameters | Implementation (summary) |
| --- | --- | --- |
| Lane closure | Edge, lanes, time window, exempt classes | Disallow lanes through TraCI. Vehicles with rerouting devices divert. |
| Road closure | Edges, directions | Close all lanes and reroute |
| Speed restriction or roadworks | Edges or lanes, speed limit, optional lane closure | Set lane or edge maximum speed |
| Accident or blockage | Lane position, lanes blocked, duration, optional slowing in the opposite direction | Insert stopped vehicles, close the remaining lanes, reduce speed nearby |
| Stalled vehicle | Lane position, duration | One stopped vehicle |
| Signal failure | Intersection, mode (dark or flashing) | Switch the traffic light to off |
| Detector fault | Detector, mode (stuck on, stuck off, intermittent, noisy, count bias %) | Applied in the field layer before data reaches the adapter |
| Communications failure | Intersection or adapter, duration | Drop adapter messages to test fallback |
| Demand surge or special event | Zone or entry, extra vehicles per hour, time window, destination | Inject additional flows |
| Weather | Area or whole network, speed and headway factors | Adjust vehicle type parameters |
| Emergency vehicle | Route, priority request | Insert an emergency vehicle and send a priority request to the control adapter |

- **INC-03** [P2] Active incidents MUST appear on the map with type-specific icons and on a timeline. They MUST be logged as run events, and as XACT events for the live binding.
- **INC-04** [P2] Users MUST be able to clear an active incident early or extend it.
- **INC-05** [P3] Users MUST be able to save incidents as **templates** in a tenant-wide library and apply them to other scenarios.
- **INC-06** [P2] After a run, users MUST be able to save the run's ad-hoc incidents into a new derived scenario so the experiment can be repeated.

### 5.8 Signal model and safety supervisor (SIG)

Control adapters choose stages. At a real site, the physical controller turns stage requests into safe signal aspects. In simulation, the **signal engine** plays that role as a **virtual controller**. It turns stage decisions into SUMO signal states, including amber, red-amber and all-red transitions, according to the signal sequence convention and the scenario's timing defaults. Control adapters therefore work at stage level against the same interface in simulation and in the field ([FLD](#510-field-device-adapters-fld)), and never produce unsafe sequences.

- **SIG-01** [P1] The signal engine MUST drive SUMO traffic lights through TraCI by setting the full signal state each step from the current stage and transition state. In P1 the engine runs fixed-time plans derived from the imported programs.
- **SIG-02** [P2] The **safety supervisor** MUST enforce, for every command from any adapter or user: minimum green, maximum green, intergreen matrix, minimum stage time, permitted stage transitions, pedestrian minimums and clearance, and the amber and red-amber durations of the region profile.
- **SIG-03** [P2] Commands that would break a constraint MUST be delayed until legal, or rejected when they can never be legal. Each delay or rejection is logged and counted per adapter as "constraint interventions", a useful research metric.
- **SIG-04** [P2] Demand-dependent stages MUST be skipped when there is no demand, and inserted when demanded, according to the stage configuration. This applies under fixed-time control and under any adapter that does not explicitly decide stage order itself.
- **SIG-05** [P2] Every intersection MUST have a **fallback plan**. The supervisor switches to it when the assigned adapter fails ([CTL-10](#59-control-adapters-and-control-api-ctl)), and returns control when the adapter recovers and the user or policy allows.
- **SIG-06** [P2] Signal state history (stage changes, signal group aspects, interventions, mode changes) MUST be stored per run for timing diagrams and the Purdue coordination diagram.
- **SIG-07** [P1] **Region profiles** set driving side, use of red-amber, units, and the initial signal timing defaults copied into new scenarios ([SCN-09](#55-scenario-management-scn)). P1 MUST include South Africa. UK, EU generic and US (NEMA-style) profiles follow in P3.
- **SIG-08** [P1] The South Africa profile uses these timing defaults. New scenarios copy them, and users can change them per scenario ([SCN-09](#55-scenario-management-scn)), so the defaults can be refined later, for example against the South African Road Traffic Signs Manual (SARTSM), Volume 3:

| Setting | Default |
| --- | --- |
| Amber | 4 s |
| All-red, minimum | 1 s |
| Pedestrian walk, minimum | 1 s |
| Pedestrian clearance, minimum | 5 s; the actual value depends on the crossing (see [SCN-09](#55-scenario-management-scn)) |
| Red-amber | Not used |
| Driving side | Left |

### 5.9 Control adapters and Control API (CTL)

The only built-in strategy at first is a fixed-time scheduler. The tool exists to try different strategies, so the adapter interface and protocol must make adding new ones, including machine learning, straightforward.

**Built-in adapter**

- **CTL-01** [P1] `fixed_time`: plans with cycle, stage splits and offset.
- **CTL-02** [P1] **Plan scheduler:** selects plans by time of day and day type (weekday, Saturday, Sunday, public holiday) from an editable timetable. It includes a South African public holiday calendar that users can edit. Plan changes MUST move to the new offset over one or more cycles within the minimum and maximum stage times, rather than jumping.

Built-in adapters implement a Go interface in the `control` package. Adding one MUST NOT require changes outside that package and its registration.

**Strategies to investigate**

- **CTL-03** [P3] The following are candidates for investigation, as built-in or external adapters. None is required before P3, and the list is expected to change:
  - vehicle-actuated control: gap-out, max-out and demand-dependent stages, in the style of MOVA
  - cyclic optimizers adjusting splits, offsets and cycle, in the style of SCOOT
  - degree-of-saturation based control, in the style of SCATS
  - max-pressure, a common research baseline
  - SUMO's own actuated, delay-based and NEMA logic running inside SUMO, as a no-code baseline
  - machine learning, especially reinforcement learning

  SCOOT, SCATS and MOVA are proprietary. Adapters can only approximate their published principles, and MUST NOT be presented as the commercial products.

**Provision for machine learning**

- **CTL-04** [P2] The protocol and batch runner MUST support training workflows from the start:
  - headless lockstep runs at maximum speed
  - restarting an episode, from the scenario start or from saved state
  - many runs in parallel
  - per-tick measures that can serve as rewards, such as delay, queue, stops and throughput per intersection
  - fixed seeds for repeatable evaluation

  Trained models and their files belong to the adapter, not the service.
- **CTL-16** [P3] The Python SDK MUST provide a Gymnasium-compatible environment wrapper, so standard reinforcement-learning libraries can train against a scenario.

**External adapters: Control Adapter Protocol (CAP) v1**

- **CTL-05** [P2] External adapters MUST be able to run in any language and connect over NATS with a scoped service account declared in the XACT manifest. Each adapter is identified by an adapter key, stored only as a hash, the same pattern as fleet-tracking input keys. XACT loads service accounts at startup, so adding an adapter's NATS account needs a manifest change and an XACT restart. Registering the adapter in the UI creates only its identity and key.
- **CTL-06** [P2] Subjects stay within the existing XACT service subject rules:
  - Adapter to service (hello, heartbeat, asynchronous commands): `xact.app.v1.{tenant}.traffic.{scope}.ingest.{adapter_id}`
  - Service to adapter (tick requests, which the adapter answers): `xact.app.v1.{tenant}.traffic.{scope}.request.ctl_{adapter_id}`
- **CTL-07** [P2] **Static description.** When a run starts, the service sends each adapter the topology of the intersections it controls: signal groups, stages, permitted transitions, constraints, detectors (type, lane, position, purpose), and neighbour intersections with distances and free-flow travel times.
- **CTL-08** [P2] **Tick.** Every control interval the adapter receives: simulated time; per intersection, the current stage, stage elapsed time, signal group aspects and mode; detector data since the last tick (counts, occupancy, presence, headways, speeds where available); pedestrian demands; and faults.
- **CTL-09** [P2] **Commands.** Per intersection, one of: `hold` (stay in the current stage), `goto_stage` (move to stage X when legal), `set_plan` (switch to a stored plan), `extend` (add seconds to the current stage, up to its maximum), or `release` (hand back to the fallback plan). All commands pass through the safety supervisor.
- **CTL-10** [P2] **Synchronization modes:**
  - *Lockstep* (default for batch runs, and deterministic): the simulation waits each interval for all adapters to reply, up to a deadline (default 2 s wall time). After a configurable number of consecutive missed deadlines (default 3) the intersection switches to its fallback plan and an event is raised.
  - *Real time* (interactive): adapters receive ticks without blocking the simulation. A late command applies at the next step. Persistent silence triggers fallback.
- **CTL-11** [P2] **SDKs:** a Go client package and a Python client package, each with a runnable example adapter and a local test harness that replays recorded ticks. The Python SDK is client-side, so it does not conflict with the server-side Go requirement.
- **CTL-12** [P2] Admins MUST be able to register, enable, disable and delete adapters and rotate keys in the UI. The UI MUST show adapter health: connected, latency, missed deadlines, interventions.
- **CTL-13** [P3] An adapter MAY control several intersections, for coordinated or area-wide algorithms. An intersection is controlled by at most one adapter at a time.
- **CTL-14** [P2] **Observability mode** per scenario. With `detectors_only` (the default and realistic option), adapters see only what field detectors would see. With `ground_truth` (for research upper bounds), adapters may also request true queue lengths and vehicle positions on approaches.
- **CTL-15** [P2] The full CAP message schema MUST be published as JSON Schema and versioned. A breaking change requires a new protocol version, and the service supports the previous version for at least one release. See [Appendix B](#appendix-b-control-adapter-protocol-examples).

### 5.10 Field device adapters (FLD)

Field device adapters give the control host, safety supervisor, KPI engine and UI one interface, whether the street is simulated or real. The first physical protocol will be **UTMC UG405 over SNMP**. Only the provision for it is required now; the UG405 implementation comes later.

**Common field device interface**

- **FLD-01** [P2] The `field` package MUST define a **common field device interface** at stage level, the level at which UG405 works. Its parts:
  - site description: stages, signal groups and detectors as configured for each site
  - capabilities the adapter declares
  - observations: confirmed stage, stage elapsed time when known, detector states, controller mode (local, remote, manual, fault) and fault flags, each with a timestamp from the adapter's clock (simulation time in SUMO)
  - commands: force stage, hold, release to local control, and select plan where supported
  - link health

  A Go sketch is in [Appendix D](#appendix-d-field-device-interface-sketch).
- **FLD-02** [P2] The interface MUST use **capability flags** for features that not every adapter has, such as signal-group aspects, detector counts as opposed to presence only, plan selection and ground truth. Consumers MUST check capabilities rather than adapter types. A control adapter that needs a capability the site lacks MUST be refused when the run or binding starts, with a clear reason.
- **FLD-03** [P2] The control host, safety supervisor, KPI engine and UI MUST use only this interface. No code outside the `field` package may depend on TraCI or SNMP types.
- **FLD-04** [P2] A **conformance test suite** MUST exercise any adapter through the interface: description, observations, each command, capability refusal, link loss and recovery. The SUMO adapter MUST pass it. A scripted fake adapter that behaves like a UG405 outstation (stage level, 1 s cycle, no aspect data) MUST also pass it, which proves the abstraction before real UTMC work starts.

**SUMO adapter**

- **FLD-05** [P1] The **SUMO FDA** combines TraCI with the virtual controller ([SIG](#58-signal-model-and-safety-supervisor-sig)). It reads detectors through TraCI subscriptions, and applies stage commands through the virtual controller, which sets signal states through TraCI. It MUST check the TraCI API version on connect and refuse unsupported SUMO versions with a clear error. In P1 it may be used directly; from P2 it sits behind the common interface.
- **FLD-06** [P1] The Go TraCI client MUST support at least: simulation step, variable and context subscriptions for vehicles, persons, traffic lights, induction loops, lane-area detectors and edges; traffic light state and program control; lane and edge restrictions and speed limits; vehicle insertion and stops; state save and load; and clean close.
- **FLD-07** [P2] The field layer MUST support fault injection for detectors and communications ([INC-02](#57-incidents-and-events-inc)) between any adapter and its consumers.

**UTMC UG405 adapter (later)**

- **FLD-08** [P4] The **UG405 FDA**, read-only, MUST read stage confirmations, detector states and controller faults from UG405 outstations over SNMP, for the digital twin.
- **FLD-09** [P5] The UG405 FDA MAY add control (stage force and take-over), only under [TWN-12](#513-digital-twin-twn).
- **FLD-10** [P4] Before FLD-08 starts, a UTMC interface specification MUST define the exact UG405 objects, SNMP version and security, polling or trap use, and any vendor differences. It must be checked against the controllers actually deployed.
- **FLD-11** [P4] New adapters, such as camera analytics or other controller protocols, MUST plug in through the same interface without changes to the control host, supervisor or UI.

Expected mapping between the interface and the two adapters, at concept level:

| Interface | SUMO FDA | UG405 FDA (later) |
| --- | --- | --- |
| Force stage, hold | Virtual controller moves to or holds the stage when legal | Stage force bits with take-over set |
| Release | Virtual controller returns to its fallback plan | Take-over cleared; the controller returns to its local plan |
| Confirmed stage | Reported by the virtual controller | Stage confirmation reply bits |
| Detector states | TraCI detector subscriptions | Detector reply bits, plus counts where the outstation provides them |
| Faults and mode | Injected faults; virtual controller mode | Controller and detector fault bits; manual or local mode |
| Signal-group aspects | Available (capability set) | Not normally available (capability not set) |
| Timing safety | Enforced by the virtual controller and the supervisor | Enforced by the physical controller, with the supervisor checking commands before they are sent |
| Cycle | Every control interval (default 1 s simulation time) | Typically a 1 s exchange cycle |

### 5.11 Traffic measures (KPI)

The README requires the system to calculate or retrieve useful information for control adapters and for display: congestion at intersection approaches, travel times and volumes.

- **KPI-01** [P1] **Network:** vehicles inserted, arrived and waiting to be inserted; mean speed; total vehicle-hours and vehicle-km travelled; total delay; teleports (a gridlock and model-quality indicator).
- **KPI-02** [P2] **Approach:** queue length (vehicles and metres), maximum queue, spillback flag, mean delay per vehicle, stops per vehicle, volume, degree of saturation and green utilization.
- **KPI-03** [P2] **Intersection:** mean control delay, level of service (configurable thresholds, defaulting to HCM signalized: A ≤ 10 s, B ≤ 20 s, C ≤ 35 s, D ≤ 55 s, E ≤ 80 s, F above 80 s), throughput and cycle failures.
- **KPI-04** [P2] **Link and corridor:** travel time, free-flow travel time, travel time index (actual divided by free flow), speed, volume and density.
- **KPI-05** [P2] **Trips:** travel time and delay distributions (mean, median, 85th and 95th percentiles), by vehicle class and by OD where applicable.
- **KPI-06** [P3] **Environment:** CO₂, NOx, PM and fuel, using SUMO's emission model, when enabled in the scenario.
- **KPI-07** [P3] **Coordination (ATSPM-style):** arrivals on green, percent on green and platoon ratio per approach.
- **KPI-08** [P2] **One set of estimators for both modes.** Measures derived from detectors (volume, occupancy, estimated queue) MUST be computed by the same estimators in simulation and digital twin mode, so the two can be compared. In simulation, ground-truth measures are computed alongside and labelled as such.
- **KPI-09** [P2] Measures MUST be aggregated into configurable intervals (default 1 minute for storage and 15 minutes for reports). Warm-up MUST be excluded from run totals.
- **KPI-10** [P2] Detector-derived measures for the intersections an adapter controls MUST be available to that adapter in each tick ([CTL-08](#59-control-adapters-and-control-api-ctl)).

### 5.12 Results, comparison and reporting (RES)

- **RES-01** [P1] Every completed run MUST show a summary with network totals, a run event list and the run manifest.
- **RES-02** [P2] Results MUST be explorable by object (network, intersection, approach, corridor, link) and time, as charts and tables, with the map highlighting the selected object.
- **RES-03** [P2] **Compare runs:** select 2 to 6 runs or a comparison set. The comparison MUST show:
  - a KPI table with absolute and percentage differences against a chosen baseline
  - mean and 95% confidence interval when runs have multiple seeds, with a significance indicator
  - overlaid time-series charts, such as queue on an approach or network delay over time
  - a difference map, with links coloured by change in travel time or delay
  - trip travel time distributions
- **RES-04** [P2] A comparison MUST warn when runs are not like for like: different network versions, demand, time windows or warm-up.
- **RES-05** [P2] Users MUST be able to save named comparisons and return to them.
- **RES-06** [P2] Users MUST be able to export results as CSV (time series and trips) and the run manifest as JSON.
- **RES-07** [P3] Users MUST be able to produce a PDF report for a run or a comparison: scenario description, assumptions, network map, KPI tables, charts and data attribution. XACT's PDF reporting is used where possible.
- **RES-08** [P2] **Retention:** runs are kept for `TRAFFIC_RUN_RETENTION_DAYS` (default 90) unless pinned. Raw SUMO outputs can be purged separately while aggregated results are kept. Each tenant has a storage quota, and the usage is shown.

### 5.13 Digital twin (TWN)

The README describes a mode that looks like simulation in the UI, but whose vehicle and detector data comes in real time from an adapter such as UTMC, with other sources such as cameras possible later.

- **TWN-01** [P4] A network MUST be able to bind to **live mode**. Its map, intersections, detectors and measures then come from field device adapters and traffic data sources instead of SUMO.
- **TWN-02** [P4] Live mode MUST show signal stages and detector states per intersection, link congestion colours, corridor travel times, active incidents and data freshness. Individual vehicles are not known in live mode and MUST NOT be shown as if they were. When a shadow simulation is active, estimated vehicles are shown with a distinct style ([TWN-08](#513-digital-twin-twn)).
- **TWN-03** [P4] **TomTom data source:** fetch flow segment data (current and free-flow speed and travel time, confidence) for configured points along corridors. Map TomTom segments to network edges with an editable mapping stored per network version. Respect rate limits. Retain and publish the data only as [NFR-62](#67-licensing-and-attribution) allows.
- **TWN-04** [P4] **TomTom incidents:** show live incidents in the network area as read-only incidents on the map, under the same retention rules.
- **TWN-05** [P4] **UTMC source:** stage confirmation, detector states and faults from the UG405 FDA ([FLD-08](#510-field-device-adapters-fld)).
- **TWN-06** [P4] Live measures MUST be published to the XACT RTDB, so XACT history, dashboards, alarms and reports work on them ([XI](#514-xact-integration-xi)). Values from sources with retention limits, such as TomTom, are published without history, as [NFR-62](#67-licensing-and-attribution) requires.
- **TWN-07** [P4] Every displayed live value MUST carry its source and age. Stale data, past a source-specific threshold, MUST be visibly marked and excluded from measures.
- **TWN-08** [P5] **Shadow simulation:** a SUMO run fed continuously by live detector counts (using SUMO calibrators) that estimates vehicles and queues between detectors.
- **TWN-09** [P5] **What-if from now:** fork the shadow simulation's current state into a scenario and run it ahead with a proposed change, such as a timing plan or a lane closure.
- **TWN-10** [P4] **Live to scenario:** create a demand set from a selected period of live detector history, for example "last Tuesday 07:00 to 09:00", for offline studies. TomTom data cannot be used for this, because it is not retained.
- **TWN-11** [P4] Live mode MUST keep working when a data source fails. Affected objects show "no data" and the failure is raised as an XACT event.
- **TWN-12** [P5] **Physical control** is disabled by default. Enabling it requires `admin` permission, explicit per-intersection enablement, and confirmation. Every command passes the safety supervisor and is audit-logged. A watchdog releases control to the local controller on communications loss or service shutdown. The physical controller's own safety systems remain the last line of defence.

### 5.14 XACT integration (XI)

- **XI-01** [P1] The application MUST ship an XACT manifest, `traffic.json` ([Appendix A](#appendix-a-application-manifest)), declaring the widgets, the `traffic-studio` resource and its permissions, the operations and the service accounts.
- **XI-02** [P1] The service MUST authenticate to NATS with the scoped service account `app:traffic`. It MUST reconnect with backoff when XACT restarts, and resume publishing without user action.
- **XI-03** [P1] The live binding MUST publish to the RTDB under `TRAFFIC.<NETWORK>`: network status, intersections, detectors, corridors and active incidents ([Appendix C](#appendix-c-rtdb-layout)). Background and batch runs MUST NOT publish to the RTDB.
- **XI-04** [P2] RTDB devices MUST be instances of RTDB templates (`Templates.TrafficIntersection`, `Templates.TrafficDetector`, `Templates.TrafficCorridor`), so that alarms and processing pipelines are configured once per template. Default template actions: an event when an approach spills back, when LOS reaches F, when an adapter falls back, and when a detector faults.
- **XI-05** [P1] Device names MUST be valid XACT tokens (letters, digits and underscores; at most 64 characters). They are derived from street names, with a stable short hash suffix to make duplicates unique. Internal IDs are kept in device metadata.
- **XI-06** [P1] Intersections and detectors MUST publish `meta.lat` and `meta.lon`. Corridors MUST publish `route.coordinates`, `route.name`, `route.color` and `route.width`, so the standard Area Map icon and route layers can display them.
- **XI-07** [P2] RTDB publishing MUST be rate-limited and send only changed tags. Signal stage tags are sent on change; measures are sent at the aggregation interval. Raw per-second detector data goes on streams only.
- **XI-08** [P2] **Live traffic map layer** (`traffic-live`): a layer plugin for XACT's Area Map, registered with `registerMapLayerType`. It draws live vehicles, pedestrians, signal states and link congestion onto any Area Map widget, so traffic appears on standard dashboards alongside other XACT data. It gets its data from the live WebSocket ([4.7](#47-live-stream)), not from XACT, sharing one client module with the Studio widget.
- **XI-09** [P3] **Dashboard widgets** registered with `registerWidget` for use on ordinary XACT dashboards: intersection status (stage, timer, queues), corridor travel time, network KPI tiles, and a compact time-space diagram.
- **XI-10** [P2] Incidents, adapter fallbacks, run failures and import failures MUST create XACT events, so XACT notifications (email, Telegram, mobile push) can be configured for them.
- **XI-11** [P1] The service MUST publish a health device, `TRAFFIC.SYSTEM`, with service version, SUMO version, active sessions, queue depth and last error, so XACT can alarm on it.
- **XI-12** [P1] Widget source lives in this repository under `plugins/widgets/`. Installing means copying the widget files to XACT's `PLUGIN_DIR/widgets/` and the manifest to `PLUGIN_DIR/applications/`, then hard-refreshing the dashboard, the same procedure as fleet-tracking.

### 5.15 User interface (UI)

#### 5.15.1 General

- **UI-01** [P1] The main UI is a full-page XACT plugin widget, `traffic-studio`, written in plain JavaScript as a custom element with a shadow root. It uses XACT's theme variables, so light and dark themes work. It uses Leaflet through `window.XACT.loadLeaflet()`.
- **UI-02** [P1] Layout:

```
┌───────────────────────────────────────────────────────────────────────────┐
│ File  Edit  View  Scenario  Simulate  Analyze  Help        [network ▾]    │ menu bar
├────────────┬─────────────────────────────────────────────┬────────────────┤
│ Project    │                                             │ Inspector      │
│ tree       │                  Map                        │ (selected      │
│ Networks   │                                             │  object        │
│  Scenarios │                                             │  properties,   │
│   Runs     │                                             │  live values,  │
│ Layers     │                                             │  actions)      │
├────────────┴─────────────────────────────────────────────┴────────────────┤
│ Bottom panel: Timeline · Charts · Events · Import log      (resizable)     │
├───────────────────────────────────────────────────────────────────────────┤
│ 07:42:13 │ ▶ 2× (1.9× actual) │ 4,812 veh │ 0 teleports │ adapters ● │ ●   │ status bar
└───────────────────────────────────────────────────────────────────────────┘
```

- **UI-03** [P1] Panels MUST be collapsible, and the bottom and side panels resizable. Layout preferences are saved per user.
- **UI-04** [P2] Keyboard shortcuts: Space to play or pause, `.` to step, `+` and `-` to change speed, `F` to follow the selected vehicle, Ctrl+Z and Ctrl+Y to undo and redo in editors, and Escape to cancel the current tool.
- **UI-05** [P1] Long operations (import, regeneration, batch) MUST show progress, never block the UI, and report errors with a plain-language cause and the technical detail available on request.

#### 5.15.2 Menus

P1 delivers the items marked **(P1)**. The README requires File → Import and Simulate → Start and Stop. The rest arrive in later phases.

| Menu | Items |
| --- | --- |
| **File** | New network from map **(P1)** · Import OSM file **(P1)** · Import SUMO network · Open network **(P1)** · Network properties · Export (scenario ZIP, results CSV, report PDF) · Close network |
| **Edit** | Undo and Redo · Network editor · Intersection editor · Detectors · Corridors · Demand · Control plans |
| **View** | Layers (vehicles, pedestrians, bicycles, signals, detectors, congestion, incidents, labels) **(P1)** · Base map · Follow selected vehicle · Reset view |
| **Scenario** | New · Duplicate · Derive · Edit · Control assignment · Incidents · Control variants · Delete |
| **Simulate** | Start **(P1)** · Pause and Resume **(P1)** · Stop **(P1)** · Step **(P1)** · Speed **(P1)** · Reset · Jump to time · Run batch · Save state and fork · Take control of intersection |
| **Analyze** | Run summary **(P1)** · Results explorer · Compare runs · Time-space diagram · Green wave · Signal timing diagram · Purdue coordination diagram · Heat maps · Calibration report |
| **Help** | User guide · Adapter developer guide · Keyboard shortcuts · About (versions, attributions) |

#### 5.15.3 Map display

- **UI-06** [P1] The default view of a network is the OSM tile map fitted to the network area, as the README requires.
- **UI-07** [P1] Vehicles MUST be drawn on a canvas or WebGL layer, not as DOM markers, so that thousands can move smoothly.
- **UI-25** [P1] Motion MUST stay smooth when frames arrive unevenly. The client keeps a short jitter buffer, rendering about one frame interval behind the newest frame, and interpolates each vehicle between frames by position, speed and heading. When a frame is late, it extrapolates for at most one further interval, then holds. On a key frame after dropped frames, vehicles move to their new positions over a short blend instead of jumping.
- **UI-08** [P1] Rendering depends on zoom level:
  - Below zoom 15: links coloured by congestion (speed against free-flow speed); no individual vehicles.
  - Zoom 15 to 16: vehicles as small oriented markers coloured by class.
  - Zoom 17 and above: class-specific icons (car, truck, bus, minibus taxi, motorcycle, bicycle, pedestrian, emergency) drawn to true length and width, oriented to heading, with lane outlines.
  - The thresholds are configurable.
- **UI-09** [P1] Signals: at zoom 17 and above, a coloured bar at each stop line per signal group. Below that, an intersection icon whose colour shows mode: normal, manual, fallback, fault or off.
- **UI-10** [P1] Selecting a vehicle MUST show its ID, type, speed, route (highlighted on the map), waiting time and delay, with an option to follow it. Selecting an intersection, detector or link shows live values and actions in the inspector.
- **UI-11** [P1] The map MUST show OSM attribution at all times. When TomTom layers are in use, it also shows TomTom attribution.
- **UI-12** [P2] Detectors MUST be drawn at zoom 17 and above and show occupancy state in real time.
- **UI-13** [P2] The client MUST send its viewport to the service whenever the map moves, so it receives only the vehicles it can show ([STR-08](#47-live-stream)).

#### 5.15.4 Engineering displays

- **UI-14** [P3] **Time-space diagram:** pick a corridor. Distance runs along one axis and time along the other. It shows signal aspect bars at each intersection, vehicle trajectories from the simulation, and the progression band for a chosen speed. It scrolls live during a run, and can also be used on a completed run.
- **UI-15** [P3] **Green wave tool:** for a corridor with a common cycle, show bandwidth in both directions for a design speed. Engineers can drag offsets on the diagram, or ask the tool to search for offsets that maximize two-way bandwidth. Applying the result creates a new control plan version, which can be tested immediately as a control variant.
- **UI-16** [P2] **Signal timing diagram:** stage and signal group aspects over time per intersection, with interventions and mode changes marked.
- **UI-17** [P3] **Purdue coordination diagram:** vehicle arrivals plotted by time within the cycle against cycle start, with green, amber and red bands and the percent arriving on green.
- **UI-18** [P2] **Intersection live view:** an enlarged schematic with current stage, timers, signal group aspects, detector states, queues per approach and the controlling adapter.
- **UI-19** [P2] **Heat maps:** link speed, delay or volume over a time range, with playback.
- **UI-20** [P3] **Optimizer:** set up a parameter sweep (cycle length, splits, offsets) for selected intersections or a corridor. It runs as a batch, ranks results by a chosen measure, and offers the best result as a new control plan.

#### 5.15.5 Comparison view

- **UI-21** [P2] The comparison view ([RES-03](#512-results-comparison-and-reporting-res)) MUST be reachable from the project tree by selecting runs and choosing *Compare*, or from a comparison set. It shows the KPI table, charts and difference map on one screen, with the baseline selectable.

#### 5.15.6 Quality

- **UI-22** [P1] The UI MUST work in current Chrome, Firefox and Edge at 1366×768 and above. Text and controls MUST meet WCAG 2.1 AA contrast in both themes.
- **UI-23** [P1] All feed-supplied or user-supplied text MUST be escaped before rendering.
- **UI-24** [P2] Units follow the network's region profile: metric by default, imperial optional.

### 5.16 Automation API (API)

Algorithm developers and students need to run experiments from scripts.

- **API-01** [P2] Every UI operation MUST also be available as a documented operation, either a NATS request or REST through the proxy. The UI MUST NOT rely on private operations.
- **API-02** [P2] The REST API MUST be described with OpenAPI, and the NATS operations with JSON Schema. The schemas are versioned with the service.
- **API-03** [P3] The Python SDK ([CTL-11](#59-control-adapters-and-control-api-ctl)) MUST include helpers to queue a comparison batch, wait for completion and download results as data frames.
- **API-04** [P2] Write operations MUST accept a `requestId` for idempotent retries, and a `revision` for optimistic concurrency. A stale revision MUST be rejected with the current revision, the same pattern as the public-bus application.

### 5.17 Promotion to production (PRM)

Engineers prepare and test changes on a development or test installation, then move that configuration to the production system. Promotion moves configuration between installations of the same organisation. It does not share anything between tenants, and it does not upgrade software.

**Package contents**

- **PRM-01** [P3] An `admin` MUST be able to export a **promotion package** containing selected objects and everything they depend on, resolved automatically: network versions (with OSM source snapshot and correction patches), intersections and stage models, control plans and schedules, demand sets, scenarios, incident templates, region profiles, and adapter and data source registrations.
- **PRM-02** [P3] Packages MUST NOT contain runs, results, audit logs, live or digital twin history, third-party data such as TomTom values, or secrets such as adapter keys, data source keys and passwords. Registrations are exported without their secrets, and the import lists the secrets that must be set on the target.
- **PRM-03** [P3] Every package MUST include a manifest: source installation, exporting user, time, service version, SUMO version, object list with IDs and versions, and a checksum over the contents.

**Import and apply**

- **PRM-04** [P3] Importing MUST start with a **dry run** against the target that reports, per object: new, changed (with a readable difference), unchanged, or in conflict. It also lists missing secrets and adapters, and any service or SUMO version mismatch. Nothing changes during the dry run.
- **PRM-05** [P3] Objects keep their stable IDs ([STO-05](#45-storage)), so a later promotion updates the same objects instead of creating duplicates. Changed objects are applied as **new versions** on the target, so existing runs keep referring to the versions they used.
- **PRM-06** [P3] Applying a package MUST be all or nothing. Any failure leaves the target unchanged.
- **PRM-07** [P3] An admin MUST be able to **roll back** a promotion, restoring the versions that were current before it.
- **PRM-08** [P4] Promoting into a network that is live-bound (digital twin) MUST NOT change the live binding. An admin activates the new version separately, when ready.
- **PRM-09** [P3] Every export, import, apply and rollback MUST be audit-logged with the package checksum.
- **PRM-10** [P4] A source installation MAY push a package straight to a target's REST API, using an `admin` credential of the target, instead of transferring the file by hand.

Software upgrades are a separate concern, covered by [NFR-73 and NFR-74](#68-deployment-and-documentation).

---

## 6. Non-functional requirements

### 6.1 Performance

Reference hardware: 8 CPU cores, 16 GB RAM, SSD.

| ID | Requirement |
| --- | --- |
| **NFR-01** [P1] | Working sizing figure: a network of **50 signalized intersections** (roughly 3,000 to 4,000 vehicles at peak). Interactive sessions sustain at least 1× real time with 4 Hz stream frames, and no more than 1 s from simulation step to browser. |
| **NFR-02** [P1] | The sizing figures are working assumptions. P1 MUST measure them on a benchmark network kept in `testdata/`, using a documented method, and update this table from the results. Later phases set larger targets only from measurements. |
| *Measured (P1)* | 10.8 km² with 41 signalized intersections: 124–141× real time as fast as possible, a steady 1× when paced, about 47 kB/s of stream with the whole network in view. With 5,188 vehicles in the network at once, still 6× real time. Load-tested default demand peaks near 900 vehicles, below the 3,000–4,000 assumed above. See [benchmark.md](benchmark.md). |
| **NFR-03** [P2] | Batch runs: TraCI and service overhead stay below 30% of SUMO's own step time. |
| **NFR-04** [P1] | Import of a 10 km² urban area, from OSM download to a runnable default scenario, completes within 3 minutes, excluding Overpass server time. |
| **NFR-05** [P1] | The browser animates at least 3,000 visible vehicles at 30 fps or better on a mid-range laptop. A typical stream frame is no larger than 256 KB. |
| **NFR-06** [P2] | In lockstep mode, the per-tick protocol overhead for a local adapter is at most 20 ms, excluding the adapter's own computation. |
| **NFR-07** [P1] | Operation requests that do not start long jobs respond within 500 ms at the 95th percentile. |

### 6.2 Reliability

- **NFR-10** [P1] On graceful shutdown the service MUST pause active runs, flush results, mark them `interrupted`, and stop child processes. On startup it MUST clean up orphaned SUMO processes and temporary files.
- **NFR-11** [P1] Database migrations MUST be versioned, forward-only and applied automatically at startup, with a backup recommendation in the release notes.
- **NFR-12** [P1] A failure in one run (SUMO crash, adapter failure) MUST NOT affect other runs or the service.
- **NFR-13** [P2] Batch queue state MUST survive restarts. Queued runs resume, and running runs are retried once or marked failed, depending on policy.

### 6.3 Security

- **NFR-20** [P1] Every request MUST be authorized against the live XACT session and permission ([ROLE-01](#22-permissions)). REST requests validate the forwarded bearer token with XACT, caching the result for at most 30 s. WebSocket connections are authorized by ticket and rechecked as [STR-01 to STR-03](#47-live-stream) describe.
- **NFR-21** [P1] NATS service accounts MUST have the narrowest subjects possible ([Appendix A](#appendix-a-application-manifest)). Adapter keys and data source keys MUST be stored only as hashes or in server-side secret configuration. They MUST NOT be sent to browsers or written to logs.
- **NFR-22** [P1] Uploads MUST be size-limited and protected against decompression bombs. XML parsing MUST disable external entities. File names MUST be sanitized and files stored outside any web root. User input MUST NOT reach a shell. External tools MUST be called with argument arrays.
- **NFR-23** [P1] All data and files MUST be partitioned by tenant and scope. Tests MUST prove that one tenant cannot read or affect another's networks, runs or streams.
- **NFR-24** [P2] An audit log MUST record every mutating operation and every control action: user, time, operation, object and outcome. It is viewable by admins and exportable.
- **NFR-25** [P1] Third-party API keys, such as TomTom keys used by the service, MUST be configured server-side only.

### 6.4 Observability

- **NFR-30** [P1] Logs MUST be structured (Go `slog`, JSON option), with a run ID and request ID on every related line.
- **NFR-31** [P1] The service MUST expose `GET /health` (process up), `GET /ready` (database reachable, NATS connected, SUMO tools found at supported versions) and `GET /metrics` (Prometheus). Metrics include step time, real-time factor, TraCI latency, adapter latency and missed deadlines, queue depth, import durations and NATS errors.

### 6.5 Reproducibility and data quality

- **NFR-40** [P1] A run's manifest ([SIM-10](#56-simulation-control-sim)) MUST be enough to reproduce it with the same versions. Lockstep runs with deterministic adapters MUST give identical results for the same seed. Re-running a run recorded with a different SUMO version MUST warn that results may differ, and label the new run accordingly.
- **NFR-41** [P1] The UI MUST make model uncertainty visible: guessed signals, auto-placed detectors and uncalibrated demand are flagged until reviewed. Results screens MUST show a data quality summary.

### 6.6 Maintainability and testing

- **NFR-50** [P1] Repository layout: `cmd/traffic-studio`, `internal/...`, `plugins/widgets/...`, `plugins/applications/traffic.json`, `sdk/go`, `sdk/python`, `docs/`, `testdata/networks/`.
- **NFR-51** [P1] Go unit tests MUST cover every module. Integration tests MUST run against a real SUMO installation on small golden networks; they are tagged so they can be skipped where SUMO is absent. The TraCI client MUST have protocol-level tests.
- **NFR-52** [P2] UI end-to-end tests MUST cover import, start and stop, incidents and comparison, using the Playwright setup already in XACT.
- **NFR-53** [P1] `go vet`, `staticcheck` and `go test ./...` MUST pass in CI.

### 6.7 Licensing and attribution

- **NFR-60** [P1] OSM data is ODbL. Attribution MUST appear on every map and export, and provenance MUST be retained per network version.
- **NFR-61** [P1] SUMO (EPL-2.0) is invoked as separate processes and not linked into the service.
- **NFR-62** [P4] TomTom data may be kept only as long as the `Cache-Control` header of its response allows, and must not be stored in a derivative database. Therefore:
  - TomTom values, and values calculated from them (such as a travel time index), MUST be published only to their own RTDB tags: the `tomtom` group in [Appendix C](#appendix-c-rtdb-layout). They are never merged into detector-derived tags.
  - The template for those tags MUST have history recording disabled, and a stale period no longer than the `max-age` TomTom returns.
  - If a response's `max-age` is shorter than the template's stale period, the service MUST clear the affected tags when that `max-age` expires without a refresh. Responses marked `no-store`, or without a `max-age`, are shown on the live stream only and not written to the RTDB.
  - The service's own cache is in memory and honours `max-age`. TomTom data MUST NOT be written to the application database, run results, promotion packages, exports or logs.
  - Retention rules are configured per data source, so sources with other terms can be added later.

### 6.8 Deployment and documentation

- **NFR-70** [P1] Deployment follows fleet-tracking: a start script that loads `.env`, the manifest installed in XACT, and SUMO installed as the README describes (simulation engine and tools only, no Docker image, no GUI needed).
- **NFR-71** [P1] Each release pins **one SUMO version** (initially 1.28, the version installed on the development system), tested with that release. At startup the service MUST check that `sumo`, `netconvert` and `duarouter` are present at the pinned version. If not, it logs the versions found and reports not ready.
- **NFR-72** [P1] Documentation: an operator guide (installation, configuration, upgrades, backup), a user guide, an adapter developer guide with SDK examples, and API references.
- **NFR-73** [P2] Each release MUST ship with a documented upgrade procedure: back up the database and data directory, replace the service binary, widgets and manifest, start the service (migrations run automatically), and run a post-upgrade check.
- **NFR-74** [P2] The widget MUST detect when its version does not match the service's protocol version, and ask the user to hard-refresh instead of failing in unclear ways.

---

## 7. Configuration

Environment variables, loaded from `.env` by the start script:

| Variable | Default | Purpose |
| --- | --- | --- |
| `NATS_URL` | `nats://127.0.0.1:4222` | XACT NATS broker |
| `NATS_USER` | `app:traffic` | Scoped service account |
| `NATS_PASSWORD` or `NATS_CREDS_FILE` | (required) | Service credential |
| `XACT_TENANT` | `default` | XACT tenant |
| `XACT_SCOPE` | `default` | Application scope |
| `XACT_ZONE` | (empty) | RTDB zone prefix, when used |
| `XACT_API_URL` | `http://127.0.0.1:8080/xact` | XACT API, for session validation |
| `TRAFFIC_LISTEN_ADDR` | `127.0.0.1:8093` | HTTP listener for the proxied REST API, the live WebSocket and health endpoints |
| `TRAFFIC_ALLOWED_ORIGINS` | XACT's origin | Origins allowed to open the live WebSocket |
| `TRAFFIC_PUBLIC_WS_URL` | `/xact/traffic/ws` (through the proxy) | WebSocket URL given to browsers. Set to a direct, TLS-protected service URL only for development or after measurement. |
| `TRAFFIC_STREAM_HZ` | `4` | Default live stream frame rate |
| `TRAFFIC_DATABASE_URL` | `sqlite:./data/traffic.db` | Application database (`sqlite:` or `postgres://`) |
| `TRAFFIC_DATA_DIR` | `./data` | Networks, demand, run files |
| `SUMO_HOME` or `TRAFFIC_SUMO_BIN` | (from `PATH`) | Location of SUMO binaries |
| `TRAFFIC_MAX_SESSIONS` | `2` | Concurrent interactive sessions |
| `TRAFFIC_BATCH_WORKERS` | CPU cores minus 2 | Concurrent batch runs |
| `TRAFFIC_MAX_IMPORT_KM2` | `25` | Maximum Overpass download area |
| `TRAFFIC_MAX_UPLOAD_MB` | `200` | Maximum OSM upload size |
| `TRAFFIC_OVERPASS_URL` | public Overpass endpoint | OSM download endpoint |
| `TRAFFIC_RUN_RETENTION_DAYS` | `90` | Retention for unpinned runs |
| `TRAFFIC_TENANT_QUOTA_GB` | `50` | Storage quota per tenant |
| `TRAFFIC_TOMTOM_API_KEY` | (empty) | TomTom key, server-side only |

---

## 8. Delivery phases and acceptance criteria

### P1: Foundation and minimum viable product

Scope: repository skeleton, manifest, NATS bridge, database, Go TraCI client, SUMO process manager with the virtual controller, import pipeline with quick demand, interactive simulation with the fixed-time scheduler, South Africa region profile and scenario timing defaults, live WebSocket stream and map, network KPIs, health and metrics, sizing measurement. XACT extension XP-1 (application proxy).

Acceptance criteria:

1. On a fresh XACT installation with the application installed, a user with `engineer` permission can select a 2 km² urban area on the map. Within 3 minutes they have a network with a default scenario and a health report.
2. *Simulate → Start* shows vehicles moving on the map with correct position and heading, and signals changing at every signalized intersection. Pause, Step, Speed and Stop work.
3. A second user with only `view` permission can watch the same session but cannot control it.
4. Stopping the run shows a summary with network KPIs and a downloadable run manifest. Re-running with the same seed produces identical KPIs.
5. Killing the SUMO process marks the run `failed` with a readable reason. Restarting the service marks active runs `interrupted` and leaves no orphaned processes.
6. The network's live status, intersections and detectors appear in the XACT RTDB, and can be shown with the standard Area Map.
7. On the benchmark network, vehicles move smoothly at the default 4 Hz frame rate, including with artificial network jitter of ±100 ms. The sizing table in [6.1](#61-performance) is updated from measured results.

### P2: Engineering workflow

Scope: common field device interface with conformance suite, network correction editor, intersection editor, demand editing, scenario management with derived scenarios and control variants, incidents, safety supervisor, the external Control Adapter Protocol with Go and Python SDKs and machine-learning provisions, results explorer, run comparison, approach and intersection measures, live traffic map layer, audit log, upgrade procedure.

Acceptance criteria include:

- An engineer adds a lane closure to the default scenario as a derived scenario, runs two fixed-time plans as control variants with 5 seeds each, and sees a comparison with confidence intervals and a difference map.
- An example Python adapter controls an intersection in lockstep mode, and a deliberately unsafe command is blocked and counted.
- The SUMO adapter and the UG405-like fake adapter both pass the field device conformance suite.

### P3: Strategies, advanced displays, calibration and promotion

Scope: investigation of further control strategies (CTL-03) and the Gymnasium wrapper for machine learning, time-space diagram, green wave tool, Purdue coordination diagram, optimizer, demographic demand, OD matrix editing, calibration with GEH reporting, save state and fork, promotion packages, incident library, PDF reports, dashboard widgets, emissions, further region profiles.

### P4: Digital twin (read-only)

Scope: live binding, TomTom flow and incidents retained only within their cache period, UTMC interface specification and the read-only UG405 adapter, live measures and RTDB history, live-to-scenario demand, data freshness handling, direct package push, and XP-2 if wanted.

### P5: Closed loop

Scope: shadow simulation, what-if from now, physical control through UG405 under strict safeguards (TWN-12), high availability options.

---

## 9. Decisions and open questions

### 9.1 Decisions

| # | Question | Decision (2026-10-24) | Where applied |
| --- | --- | --- | --- |
| 1 | XACT extensions for streams and REST | XACT gets a simple, generic proxy configuration, also used by fleet-tracking. Live vehicle data goes over a WebSocket through that proxy, not through XACT NATS or the RTDB. XACT's NATS cannot carry the stream without XACT changes, because XACT fixes browser permissions when browsers connect. The proxy forwards WebSocket upgrades and leaves login to the service's ticket. | [4.3](#43-communication-with-xact), [4.4](#44-required-xact-platform-extensions), [4.7](#47-live-stream) |
| 2 | UTMC profile | UG405 over SNMP. For now, provide only a clean integration point: a stage-level interface common to TraCI and UTMC. The UG405 implementation comes later. | [FLD](#510-field-device-adapters-fld), [Appendix D](#appendix-d-field-device-interface-sketch) |
| 3 | Largest interactive network | 50 signalized intersections as a working figure, to be adjusted after measurement | [NFR-01, NFR-02](#61-performance) |
| 4 | Storing TomTom data | Data may be kept only as long as the response's `Cache-Control` header allows, and not in a derivative database. TomTom values may go into RTDB tags that go stale within that period, with history recording disabled. | [NFR-62](#67-licensing-and-attribution) |
| 5 | Commercial strategies | Only a fixed-time scheduler at first. SCOOT-, SCATS- and MOVA-style strategies and machine learning will be investigated. | [CTL](#59-control-adapters-and-control-api-ctl) |
| 6 | SUMO versions | One SUMO version pinned per release | [NFR-71](#68-deployment-and-documentation) |
| 7 | Sharing between tenants | No sharing between tenants. An easy way to move configuration from a test system to production is required. | [1.3](#13-out-of-scope), [PRM](#517-promotion-to-production-prm) |
| 8 | South African timing defaults | Amber 4 s, minimum all-red 1 s, minimum pedestrian walk 1 s, minimum pedestrian clearance 5 s (depends on the intersection). Held as scenario settings, so they can be changed later. | [SIG-08](#58-signal-model-and-safety-supervisor-sig), [SCN-09](#55-scenario-management-scn) |

### 9.2 Open questions

None at present. New questions will be recorded here as the work proceeds.

---

## Appendices

### Appendix A: Application manifest

Indicative `plugins/applications/traffic.json` for tenant and scope `default`. Operations are abbreviated; the full catalogue is defined in the API reference. The `http` block shows one possible form of the proxy configuration (XP-1); XACT decides the final format. XACT's manifest loader currently rejects unknown fields, so leave the block out until the proxy is installed.

```json
{
  "id": "traffic",
  "name": "Traffic Simulation Studio",
  "widgets": ["traffic-studio"],
  "resource": {
    "id": "traffic-studio",
    "description": "Traffic simulation, control and digital twin",
    "permissions": [
      {"name": "view",     "description": "View networks, scenarios, runs, results and live data"},
      {"name": "operate",  "description": "Run simulations, create incidents, take manual control"},
      {"name": "engineer", "description": "Import and edit networks, demand, scenarios and control plans"},
      {"name": "admin",    "description": "Manage adapters, data sources, quotas and physical control"}
    ]
  },
  "operations": [
    "get_status",
    "list_networks", "get_network", "import_network", "update_network", "delete_network",
    "publish_version", "get_validation",
    "list_intersections", "get_intersection", "update_intersection",
    "list_scenarios", "get_scenario", "create_scenario", "update_scenario", "delete_scenario",
    "start_session", "control_session", "take_control", "open_stream",
    "queue_batch", "cancel_run", "list_runs", "get_run", "delete_run",
    "create_incident", "clear_incident",
    "get_results", "compare_runs",
    "list_adapters", "register_adapter", "update_adapter", "rotate_adapter_key",
    "list_data_sources", "update_data_source", "set_live_binding"
  ],
  "services": [
    {
      "username": "app:traffic",
      "password_env": "TRAFFIC_NATS_PASSWORD",
      "publish": [
        "xact.internal.ingest_request.default.TRAFFIC.>",
        "xact.internal.ingest_request.default.Templates.TrafficIntersection",
        "xact.internal.ingest_request.default.Templates.TrafficDetector",
        "xact.internal.ingest_request.default.Templates.TrafficCorridor",
        "xact.internal.delete_request.default.TRAFFIC.>",
        "xact.app.v1.default.traffic.default.request.*"
      ],
      "subscribe": [
        "xact.app.v1.default.traffic.default.request.*",
        "xact.app.v1.default.traffic.default.ingest.*",
        "_INBOX.app_traffic.>"
      ]
    },
    {
      "username": "app:traffic_ctl_example",
      "password_env": "TRAFFIC_CTL_EXAMPLE_NATS_PASSWORD",
      "publish":   ["xact.app.v1.default.traffic.default.ingest.example"],
      "subscribe": ["xact.app.v1.default.traffic.default.request.ctl_example",
                    "_INBOX.app_traffic_ctl_example.>"]
    }
  ],
  "http": {"prefix": "traffic", "upstream": "http://127.0.0.1:8093", "max_body_mb": 200,
           "websocket_paths": ["/ws"]}
}
```

The core service publishes tick requests on `request.ctl_*`, which also matches its own `request.*` subscription. It MUST subscribe to its listed operations individually, or ignore `ctl_` subjects, so that it does not handle its own adapter traffic. Browsers cannot publish to `ctl_*` subjects because they are not listed operations.

### Appendix B: Control Adapter Protocol examples

Illustrative only; the JSON Schema is authoritative (CTL-15).

**Hello** (adapter to service, on `ingest.{adapter_id}`, header `X-Traffic-Adapter-Key`):

```json
{"type": "hello", "protocol": "cap/1", "adapter_id": "example",
 "name": "Example max-pressure", "version": "0.3.1", "modes": ["lockstep", "realtime"]}
```

**Tick** (service to adapter, request on `request.ctl_{adapter_id}`):

```json
{
  "type": "tick", "run_id": "r_8f2c", "seq": 1842, "sim_time": 27921.0, "interval_s": 1.0,
  "intersections": [{
    "id": "MAIN_RD__2ND_AVE",
    "stage": "S2", "stage_elapsed_s": 14.0, "mode": "adapter",
    "signal_groups": {"A": "green", "B": "red", "C": "red", "P1": "red"},
    "detectors": [
      {"id": "D_A1_SL", "occupancy": 0.42, "count": 1, "presence": true},
      {"id": "D_A1_AD", "occupancy": 0.10, "count": 0, "presence": false}
    ],
    "ped_demands": ["P1"],
    "faults": []
  }]
}
```

**Tick reply** (adapter to service):

```json
{"type": "commands", "seq": 1842,
 "commands": [{"intersection": "MAIN_RD__2ND_AVE", "action": "goto_stage", "stage": "S3"}]}
```

**Command result** (included in the next tick, per intersection):

```json
{"last_command": {"seq": 1842, "status": "deferred", "reason": "min_green", "applies_in_s": 3.0}}
```

### Appendix C: RTDB layout

```
TRAFFIC
├── SYSTEM                                  service health (XI-11)
└── <NETWORK>                               e.g. CAPE_TOWN_M3
    ├── STATUS                              mode (sim or live), run_id, sim_time,
    │                                       vehicles, network KPIs, data freshness
    ├── INTERSECTIONS.<NAME>                Templates.TrafficIntersection
    │     meta.lat, meta.lon, meta.name, meta.junction_id, meta.external_ref
    │     signal.stage, signal.stage_elapsed_s, signal.plan, signal.cycle_s,
    │     signal.controller, signal.mode (normal, manual, fallback, off, fault)
    │     kpi.delay_s, kpi.los, kpi.queue_max_veh, kpi.throughput_vph, kpi.dos
    │     approach_<n>.queue_veh, approach_<n>.delay_s, approach_<n>.spillback
    ├── DETECTORS.<NAME>                    Templates.TrafficDetector
    │     meta.lat, meta.lon, meta.lane, meta.purpose
    │     data.flow_vph, data.occupancy_pct, data.speed_kmh, status.fault, status.age_s
    ├── CORRIDORS.<NAME>                    Templates.TrafficCorridor
    │     route.coordinates, route.name, route.color, route.width
    │     data.travel_time_s, data.free_flow_s, data.tti, data.speed_kmh, data.source
    │     tomtom.travel_time_s, tomtom.free_flow_s, tomtom.speed_kmh, tomtom.confidence
    │                                       (history off; stale within Cache-Control max-age; NFR-62)
    └── INCIDENTS.<ID>                      short-lived; removed when cleared
          meta.lat, meta.lon, meta.type, status.active, status.started, status.ends
```

When `XACT_ZONE` is set, every path is prefixed with `<zone>.`.

### Appendix D: Field device interface sketch

Illustrative Go, to show the shape of the interface in [FLD-01](#510-field-device-adapters-fld); the real definitions are settled during P2. One adapter instance serves many sites.

```go
package field

// Adapter is implemented by the SUMO adapter (TraCI plus virtual controller)
// and later by the UG405 adapter. Nothing outside this package sees TraCI or SNMP.
type Adapter interface {
	Sites(ctx context.Context) ([]SiteDescription, error)
	Capabilities(site SiteID) Capabilities
	// Observe delivers observations until ctx is cancelled.
	Observe(ctx context.Context, sink func(Observation)) error
	Command(ctx context.Context, cmd Command) (CommandResult, error)
	Health(site SiteID) LinkHealth
}

type Capabilities struct {
	SignalGroupAspects bool // per-group aspects; SUMO yes, UG405 normally no
	DetectorCounts     bool // counts as well as presence
	PlanSelect         bool
	GroundTruth        bool // simulation only (CTL-14)
}

type Observation struct {
	Site           SiteID
	Time           time.Time   // adapter clock; simulation time for SUMO
	ConfirmedStage StageID
	StageElapsed   *time.Duration // nil when the adapter cannot know it
	Aspects        map[SignalGroupID]Aspect // only with SignalGroupAspects
	Detectors      []DetectorState
	Mode           ControllerMode // Local, Remote, Manual, Fault
	Faults         []Fault
}

type Command struct {
	Site   SiteID
	Action Action  // ForceStage, Hold, Release, SelectPlan
	Stage  StageID // ForceStage
	Plan   PlanID  // SelectPlan
}
```

The safety supervisor wraps any `Adapter`. It checks every `Command` against the site's constraints before passing it on, whether the timing is then enforced by the virtual controller or by a physical controller.
