# Traffic Studio user guide

Traffic Studio runs SUMO traffic simulations of real road networks inside XACT. This guide covers importing a network, running and controlling simulations, editing networks, intersections, scenarios and demand, and analysing and comparing results.

## Open the Studio

Add the **Traffic Studio** widget (Custom category) to a dashboard and make it large. What you can do depends on your permissions:

- `view`: watch simulations and see results;
- `operate`: also start and control simulations;
- `engineer`: also import networks and edit scenario timing;
- `admin`: also delete networks.

The light in the menu bar shows whether the traffic service can be reached: green when it is connected, amber when it answers but is not ready (hover for the failing check), and red when it cannot be reached. The widget checks every 10 seconds and reloads its data when the service comes back.

## Import a network

1. Choose **File → New network from map**, or the ＋ next to *Networks*.
2. Drag a rectangle on the map, or choose **Polygon** and click the corners; double-click or click the first point to finish. The area is shown as you draw. Downloads are limited to 25 km² by default.
3. In the **Import** tab, name the network and check the driving side (detected automatically), then click **Import**.
4. Watch the steps in the **Import** tab. A typical 2 km² area takes under a minute. If a step fails, open **Technical detail** for the tool's log.

To import a large area, or offline data, choose **File → Import OSM file**, upload an `.osm` or `.osm.xml` file (optionally gzip-compressed), and optionally draw a smaller area to clip it.

Speed limits come from the OpenStreetMap `maxspeed` tag where a road has one. A primary, secondary or tertiary road (or one of its links) without the tag gets the region's general urban limit (60 km/h for South Africa), instead of SUMO's rural defaults of 80 to 100 km/h. Untagged residential and unclassified streets keep 50 km/h, and untagged motorways and trunk roads keep SUMO's defaults. Tag the road in OpenStreetMap, or edit its speed in the network editor, where the real limit is different.

The import creates signal stages, detectors on every signalized approach, and a default weekday-morning scenario. These are generated from OpenStreetMap and are unverified; the **Health** tab lists what to check, with a **Show** link to each location.

## Run a simulation

1. Open the network in the list and pick a scenario in the toolbar.
2. Choose a speed (0.25× to 20×, or **Max**) and click **▶ Start**.
3. Zoom in to see vehicles (zoom 15 and closer) and signal heads at the stop lines (zoom 17 and closer). Further out, roads are coloured by congestion.
4. Use **Pause**, **Step** (one second of simulated time) and **Stop**, or the keyboard:

   | Key | Action |
   | --- | --- |
   | Space | Start, pause or resume |
   | `.` | Step |
   | `+` / `-` | Faster or slower |
   | `F` | Follow the selected vehicle |
   | Esc | Cancel drawing |

5. Click an intersection to see its stages, signal groups, detectors and live signal state. Click a road for its live speed, or a vehicle (when zoomed in) for its details.

The status bar shows simulated time, the speed actually achieved, whether the run is still in warm-up, and vehicle counts. Closing the dashboard does not stop a run; a run nobody watches pauses after 10 minutes and stops after 2 hours.

## Results

When a run ends, its summary opens. It shows trips measured after warm-up, mean travel time, delay, speed, vehicle-kilometres and hours, and data-quality notes such as teleports (vehicles SUMO removed from jams). **Download run manifest** saves everything needed to reproduce the run. Running the same scenario revision with the same seed gives identical results.

## Scenario timing

Select a scenario in the network tree to see and edit its signal timing defaults (amber, minimum all-red, minimum green, pedestrian timings) and simulation settings (seed, step length). Saving creates a new revision; earlier runs keep the revision they used. The time window is tied to the generated demand and cannot be changed until the demand editor arrives.

## Downloads

**File → Download signal audit** exports every signal with its location and conversion status, as CSV or GeoJSON, for checking against local knowledge.

## Scenarios

Select a scenario and choose **Open scenario editor**. Its tabs are:

- **General:** name, description, tags, day type and date, and what control adapters may observe.
- **Control:** the default controller, and per-intersection assignments. Tick intersections, choose a controller and press **Assign**. Lockstep runs wait for adapters; real-time runs do not.
- **Variants:** control configurations to compare with a batch.
- **Incidents:** incidents planned at a start time and duration. Choose a type and pick its location on the map.
- **Demand:** global scale, rerouting share, drawn routes and entry flows (vehicles per hour for each 15-minute interval), and vehicle types. **Regenerate demand** creates new traffic for a new time window, mix or time-of-day profile; keep the load test ticked to avoid gridlock.
- **Timing & simulation:** signal timing defaults, seed, step length and control interval.

**Save** creates a new revision; past runs keep the revision they used. **Duplicate** makes an independent copy. **Derive** makes a scenario that follows its parent except for the sections you change; the editor marks each section *inherited* or *overridden*.

## During a run

- **Manual control:** select an intersection, then pick a stage, **Hold** or **Release**. Commands still respect minimum green and intergreens; refused or delayed commands say why. The strip below shows each signal group over the last two minutes.
- **Incidents:** right-click a road or intersection on the map and choose a type. The **Incidents** tab lists them with **Clear** and **+5 min**. After the run, **Save incidents as scenario** in the run inspector repeats the experiment.
- **Simulate → Jump to time** fast-forwards and pauses; **Step N seconds** advances while paused. The status bar shows each control adapter's health.

## Batches and comparison

**Simulate → Run batch** queues headless runs of a scenario over several seeds (for example `1-5`) and control variants. Every variant uses the same seeds, so differences come from control, not chance. When runs finish, press **Compare**. You can also choose **Compare runs** from the Analyze menu and select runs.

The comparison shows each measure as a mean ± 95% confidence interval, with the difference from the baseline (marked * when significant). It also shows a chart over time, trip-time histograms and a difference map that colours roads faster (green) or slower (red). It warns when runs are not like for like. Save comparisons to return to them.

**Analyze → Results explorer** shows a run's measures by network, intersection (LOS, delay, cycle failures), approach (queues, degree of saturation, green use), link and detector. Click a row to chart it and highlight it on the map. **Heat map** plays link speeds back over time. Export CSV files for further analysis.

## Editing the network and intersections

Edits go into a **draft** version; runs of scenarios on the published version are unaffected.

- **Intersection editor** (from the intersection inspector): signal groups (select a group, then click movements in the diagram), stages, permitted moves, intergreens, detectors, plans with a timing diagram, and the schedule. Problems are listed before saving. Tick *reviewed* to mark it verified. Ctrl+Z and Ctrl+Y undo and redo.
- **Network editor** (File menu): click a road to change lanes, speed limit, name, priority, lane widths and permissions, or turns. You can also change the junction at its end, for example to remove a signal. Changes are listed as pending until **Apply to draft** regenerates the network and shows the differences. **Publish** makes the draft active and can move scenarios to it.
- **Corridors:** choose **New corridor**, click intersections in order, and name it.

## Setting a network up with an AI assistant

`traffic-mcp` is an MCP server that lets an assistant such as Claude set up an imported network from a traffic agency's records. It reviews the network (signals near the area boundary, approaches cut by it, dead ends, one-way errors, missing detectors, intergreens shorter than amber plus all-red), fixes roads, renames intersections and detectors to the agency's IDs, sets signal groups, stages and timing, and imports timing plans and schedules. The assistant reads the agency's files in whatever format they come; intersections are matched by name, and rows that do not match clearly are reported, not guessed. Every change goes to the draft and is previewed first; publishing stays your decision. Setup and input formats: `cmd/traffic-mcp/README.md`.

## Control adapters

**Control → Control adapters** lists registered external adapters and their health. Administrators register an adapter (its key is shown once), rotate keys, and enable or disable adapters. Each adapter also needs a NATS account in the XACT manifest; see `docs/cap/README.md`.

Map data © OpenStreetMap contributors (ODbL). Simulation by Eclipse SUMO.

## Corridors, green waves and coordination

Analyze ▸ Corridors opens three views for a corridor created in the network editor:

- **Green wave** shows the through greens at each intersection over three cycles and the widest band a vehicle at the design speed can drive in each direction. Edit offsets and press Evaluate, or Optimize to search for the widest bands. Apply writes the offsets into the draft network; publish it to use them.
- **Time-space diagram** draws every vehicle of a run along the corridor, with each intersection's red and green. Flat parts are stops.
- **Purdue coordination diagram** plots each arrival at an approach by cycle and time in cycle against the green. The results explorer lists arrivals on green and the platoon ratio for every approach.

## Optimizing signal timing

Simulate ▸ Optimize signal timing runs a sweep of cycle lengths, split shifts and offsets as one batch with the same seeds for each, ranks the combinations by a measure with confidence intervals, and applies the chosen one to the draft network.

## Control strategies

Besides fixed time, scenarios and variants can use the built-in actuated (MOVA-style), max-pressure, degree-of-saturation (SCATS-style) and cyclic optimizer (SCOOT-style) strategies, or SUMO's own actuated and delay-based programs. The SCATS-, SCOOT- and MOVA-style strategies are open approximations for comparison studies, not the commercial products. Turn on emissions in the scenario's Timing & simulation tab to add CO₂, NOx, particulates and fuel to results.

## Saving state and forking

During a run, Save state now in the run panel records the simulation. A finished run lists its saved states; Fork starts a new run from one, optionally with another controller, so two options can be compared from the same moment.

## OD demand and calibration

Simulate ▸ OD matrix and calibration shows the scenario's zones and origin-destination matrix with desire lines on the map. Edit cells, scale, or download and upload the matrix as CSV, then regenerate demand with the OD method. Import counts (detector or road, per interval) and Calibrate routes to fit them; the Calibration tab compares any run with the counts using the GEH statistic.

## Incident templates

Control ▸ Incident templates is the organisation's library. Apply a template to place it in a scenario on the map, or use From template in the scenario editor's Incidents tab. Any planned incident can be saved as a template.

## Copying signal definitions

The intersection inspector's Copy definitions to… copies groups, stages, plans and schedules to other intersections, matching movements by direction and turn. Preview shows how many movements matched and any problems; copies go to the draft network.

## Refreshing from OpenStreetMap

File ▸ Refresh from OpenStreetMap rebuilds the draft from a new download or upload, re-applies your road edits and lists the edits that no longer fit. Review the draft and publish it.

## Reports

The run panel and the comparison view have a PDF report: scenario and assumptions, a network map, measures, charts and data attribution.

## Dashboard widgets

Four widgets can be placed on ordinary XACT dashboards: Traffic: intersection status, corridor travel time, network KPIs and time-space diagram. Set the network (and the intersection or corridor) in the widget properties. They show live values while a simulation with a live view runs, and the last run otherwise.

## Promotion

File ▸ Promotion packages (admin) exports scenarios or networks with everything they depend on, for example from a test installation to production. On the target, upload the package: the dry run lists each object as new, changed, unchanged or in conflict, and what must be set afterwards (adapter keys). Apply is all or nothing and can be rolled back from History.

## Scripting and reinforcement learning

The Python SDK (`sdk/python`) can run any operation, queue comparison batches and read results as data frames, and offers a Gymnasium environment for training a controller through CAP. See docs/cap/README.md.
