# Traffic Simulation Studio

[Feature Overview video](https://xact.twilightparadox.com/xact-tutorial/00-overview.mp4)

[Video Tutorial](https://xact.twilightparadox.com/xact-tutorial/#episode-1)

Model a road network and its traffic signals, test control strategies and timing plans in microscopic simulation, and compare the results with evidence — inside XACT.

Traffic Studio is a traffic engineering application for the XACT IoT server. It builds a microscopic simulation of a road network — every vehicle, lane and signal head — from OpenStreetMap, runs it with Eclipse SUMO, and puts the signals under the control of a **virtual signal controller** that behaves like a real one: it runs stages from timing plans, respects minimum greens and intergreens, and accepts commands from adaptive strategies or external systems only within those safety rules.

It answers questions such as: *Will a new cycle length reduce delay on this corridor? How much does an adaptive strategy help in the evening peak? What happens when a lane is closed at 07:30? Are our offsets giving a green wave?* — with the measures, diagrams and statistics needed to defend the answer.

It is a tool for optimizing existing networks, not a transport planning tool.

**Workflow:** Import → Model → Demand → Scenarios → Simulate → Analyse → Improve. Every step is versioned, and each run records exactly which versions, seeds and software it used, so results can be reproduced.

For the full description see the [Feature Overview (PDF)](docs/Traffic-Studio-Feature-Overview.pdf).

## Features

### Networks from a map
- Draw a rectangle or polygon on the map (or upload an OSM extract) to build roads, lanes, junctions, signals and default detectors in minutes.
- Driving side detected from the location; a regional profile supplies timing defaults (e.g. South Africa: amber 4 s, all-red ≥ 1 s, min green 5 s).
- A **health report** and fuller **network review** flag unconverted signals, disconnected roads, boundary problems, dead ends and missing detectors, each linked to the map.
- Edits (lanes, speeds, turns, junction control) are made in a **draft** and survive a **Refresh from OpenStreetMap**; publishing makes the draft the active version.
- **Corridors** for travel-time monitoring, green waves, time-space diagrams and corridor-wide optimization.

### Real signal logic
- Intersection editor with signal groups (including pedestrian), stages (with demand-dependent and actuated options), permitted moves, intergreen matrix, plans and day/time schedules.
- Every save is validated against conflicts, missing intergreens and regional minimums.
- **Copy definitions** transfers groups, stages, plans and schedules between intersections, matching movements by approach and turn.

### Traffic demand
- Every network gets demand straight away: a **quick method** from road class and land use, or an **origin-destination matrix** with a gravity model and an OD editor (CSV upload supported).
- Drawn routes, entry flows per 15 minutes, time-of-day profiles, rerouting share and editable vehicle types (minibus taxis, light goods, heavy vehicles, buses, motorcycles).
- Generated demand is labelled **uncalibrated** until calibrated to counts.

### AI-assisted setup from agency records
An **MCP server** lets an assistant such as Claude match the imported network to an agency's own files (CSV, spreadsheets, timing sheets, JSON): review the network, correct lanes and turns, rename intersections and detectors to agency IDs, set signal groups, stages and timing, and import timing plans and schedules. Every change goes to a draft, is previewed and validated, and unmatched rows are reported, never guessed. The engineer publishes. See [cmd/traffic-mcp](cmd/traffic-mcp/README.md).

### Scenarios and incidents
- A scenario combines network version, time window, day type, demand, control strategy per intersection, incidents and settings; each save is a revision.
- Scenarios can be **derived** from others and override only what differs; **variants** hold alternative control set-ups.
- Eleven incident types — lane/road closure, roadworks, accident, stalled vehicle, signal failure, detector fault, communications failure, demand surge, weather and emergency vehicles — planned or added live, with a shared incident template library.

### Running simulations
- **Live runs** with vehicles, signal heads and congestion on the map; play, pause, step, jump and variable speed; follow a vehicle.
- **Manual control** to force, hold or release stages within the safety rules, with every command logged.
- **Save state and fork** to rerun from exactly the same moment with a different controller or incidents.
- **Batches** run scenarios and variants over many seeds in parallel, headless and faster than real time.

### Control strategies
Fixed time, Actuated (MOVA-style), Max-pressure, Degree-of-saturation splits (SCATS-style), Cyclic optimizer (SCOOT-style), SUMO actuated/delay-based, and **external adapters**. All drive the same virtual controller, which enforces the safety rules and falls back to the local plan if an external controller stops responding. The SCATS-, SCOOT- and MOVA-style strategies are open approximations for comparison studies, not the commercial products.

### Measures and results
- Per-minute measures at network, intersection (delay and HCM level of service), approach, link, trip and optional emissions level.
- Coordination measures: arrivals on green and platoon ratio.
- Results explorer with charts, tables and heat maps; CSV export and PDF reports.

### Evidence, not anecdotes
Options are compared over the **same random seeds**, with 95% confidence intervals, differences from the baseline, Welch's t-test significance, a difference map, and warnings when runs are not like for like or when an average flatters an option (e.g. fewer trips completed).

### Coordination tools and timing optimization
- **Green-wave (bandwidth) diagram** with an offset optimizer, computed from the plans before any simulation.
- **Time-space diagram** of real vehicle trajectories from a run, showing progression, queues and spillback.
- **Purdue coordination diagram** per approach for spotting offset errors.
- **Timing optimizer** that simulates combinations of cycle lengths, split shifts and offsets, ranks them with confidence intervals and applies the chosen plans to the draft.

### Demand calibration
Import traffic counts, fit route weights to them, and check runs with the **GEH statistic** and a modelled-vs-observed scatter view.

### Ready for production in XACT
- Permissions from XACT roles (view, operate, engineer, admin) and an audit log.
- Dashboard widgets (intersection status, corridor travel time, network KPIs, time-space diagram), an Area Map layer, RTDB devices and XACT events.
- **Promotion packages** move scenarios from test to production with a dry run, all-or-nothing apply and rollback.
- Online **backups** that restore between SQLite and PostgreSQL.

### Scripting and research
- **Control Adapter Protocol** for external controllers, research algorithms and ML agents, with Go and Python SDKs, lockstep or real-time modes, and a replay harness.
- **Python scripting** of every UI operation, with results as pandas data frames.
- A **Gymnasium** environment for training reinforcement-learning signal controllers.

### Learn by example
Nine narrated [video tutorials](docs/video/README.md) and a [written tutorial](docs/tutorial/README.md) build and test a simulation of the Cape Town city centre.

## Good to know

- **Simulation is a model.** Review the health report and signal models, and calibrate demand before quoting absolute values; comparisons under the same demand are more robust.
- **OpenStreetMap quality varies.** Turn lanes, signal locations and junction layouts may need correcting.
- **Not yet available:** pedestrian and cyclist demand, and the digital twin (live data from field controllers and services such as TomTom), planned for the next phase.

## Documentation

- [Feature Overview (PDF)](docs/Traffic-Studio-Feature-Overview.pdf)
- [Project specification](docs/project-specification.md): the original project brief
- [Feature specification](docs/feature-specification.md)
- [Implementation status (Phases 1 and 2)](docs/implementation-status.md)
- [Control Adapter Protocol (CAP v1)](docs/cap/README.md)
- [Installation guide](docs/installation-guide.md): release packages, install, configure, register in XACT, run, back up
- [User guide](docs/user-guide.md)
- [Default demand method](docs/demand-quick-method.md)
- [Sizing benchmark](docs/benchmark.md)
- [MCP server](cmd/traffic-mcp/README.md)

## Development

`dev/run-dev.sh` runs the service with a browser harness at http://127.0.0.1:8093/traffic/dev/ (no XACT needed). `go test ./...` runs the tests; the integration tests need SUMO 1.28 and the OSM extract from the sibling `sumo-experiments` project.

## Licences

Map data © OpenStreetMap contributors, available under the Open Database Licence. Simulation by Eclipse SUMO (EPL-2.0).
