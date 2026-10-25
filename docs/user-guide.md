# Traffic Studio user guide

Traffic Studio runs SUMO traffic simulations of real road networks inside XACT. This guide covers Phase 1: importing a network, running its default scenario and reading the results.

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

Map data © OpenStreetMap contributors (ODbL). Simulation by Eclipse SUMO.
