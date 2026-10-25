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

## Control adapters

**Control → Control adapters** lists registered external adapters and their health. Administrators register an adapter (its key is shown once), rotate keys, and enable or disable adapters. Each adapter also needs a NATS account in the XACT manifest; see `docs/cap/README.md`.

Map data © OpenStreetMap contributors (ODbL). Simulation by Eclipse SUMO.
