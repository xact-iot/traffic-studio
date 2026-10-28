<div class="hero">
<div class="kicker">XACT application · Feature overview</div>
<h1>Traffic Simulation Studio</h1>
<p>Model a road network and its traffic signals, test control strategies and timing plans in microscopic simulation, and compare the results with evidence — inside XACT.</p>
</div>

<p class="intro">This document describes what Traffic Studio does, for a traffic or signals engineer deciding whether to use it. The first sections cover the everyday workflow; later sections explain the more advanced tools — the green-wave, time-space and coordination diagrams, the timing optimizer, demand calibration, control strategies and AI-assisted setup — and what their results mean.</p>

<div class="cards">
<div class="card"><b>Network from a map</b><span>Draw an area; roads, junctions, signals and detectors are built from OpenStreetMap and checked automatically.</span></div>
<div class="card"><b>Real signal logic</b><span>Signal groups, stages, plans and schedules, with minimum green, intergreen and permitted-move rules enforced on every change.</span></div>
<div class="card"><b>Scenarios</b><span>Time of day, demand, control strategy, incidents and weather — derived from each other and versioned.</span></div>
<div class="card"><b>Evidence, not anecdotes</b><span>Repeated runs with matched seeds, confidence intervals and significance tests, with warnings when a result flatters an option.</span></div>
<div class="card"><b>Coordination tools</b><span>Green-wave bandwidth, time-space diagrams, Purdue coordination diagrams and a timing optimizer.</span></div>
<div class="card"><b>Open to your controllers</b><span>Built-in adaptive strategies, plus a protocol and SDKs for external controllers and reinforcement learning.</span></div>
<div class="card new"><b>AI-assisted setup</b><span>An MCP server lets an assistant such as Claude match the network to an agency's records: names, IDs, stages, timing and plans.</span></div>
<div class="card"><b>Ready for production</b><span>Permissions, audit log, RTDB devices and dashboard widgets in XACT; backups and promotion packages between installations.</span></div>
<div class="card"><b>Learn by example</b><span>Nine narrated video tutorials and a written tutorial build and test a simulation of the Cape Town city centre.</span></div>
</div>

<p class="colophon">Traffic Studio 0.1 · simulation by Eclipse SUMO 1.28 · map data © OpenStreetMap contributors (ODbL)<br>October 2026</p>

<nav class="toc"><h2>Contents</h2>[TOC]</nav>

## What Traffic Studio is {#what}

Traffic Studio is a traffic engineering application inside XACT. It builds a microscopic simulation of a road network — every vehicle, lane and signal head — from OpenStreetMap, runs it with Eclipse SUMO, and puts the signals under the control of a **virtual signal controller** that behaves like a real one: it runs stages from timing plans, respects minimum greens and intergreens, and accepts commands from adaptive strategies or external systems only within those safety rules.

You use it to answer questions such as: *Will a new cycle length reduce delay on this corridor? How much does an adaptive strategy help in the evening peak? What happens to the network when a lane is closed at 07:30? Are our offsets giving a green wave?* Every answer comes with the measures, diagrams and statistics needed to defend it.

<figure>
<div class="flow">
<div class="step dark"><b>Import</b><span>OpenStreetMap area or file</span></div><div class="arrow">▶</div>
<div class="step"><b>Model</b><span>Roads, signals, detectors</span></div><div class="arrow">▶</div>
<div class="step"><b>Demand</b><span>Generated, OD or calibrated</span></div><div class="arrow">▶</div>
<div class="step"><b>Scenarios</b><span>Time, control, incidents</span></div><div class="arrow">▶</div>
<div class="step"><b>Simulate</b><span>Live, batch, forks</span></div><div class="arrow">▶</div>
<div class="step"><b>Analyse</b><span>Measures, diagrams, comparisons</span></div><div class="arrow">▶</div>
<div class="step dark"><b>Improve</b><span>Optimise, edit, publish</span></div>
</div>
<figcaption><b>The workflow.</b> Each step is versioned: networks have published versions and drafts, scenarios keep every revision, and each run records exactly which versions, seeds and software it used, so results can be reproduced.</figcaption>
</figure>

Everything happens in one XACT widget: a map with the live simulation, a tree of networks, scenarios and runs, an inspector, and workspaces for editors and analysis. Results can also be shown on ordinary XACT dashboards and maps, and every operation is available to scripts.

![**The Studio during a run** of the Cape Town city centre: networks, scenarios and runs on the left; vehicles, signal heads and detectors on the map; and the selected intersection's live stage, manual control and plan in the inspector.](figs/studio-run.jpg)

## Networks {#networks}

### Import

Draw a rectangle or polygon on the map (or upload an OpenStreetMap extract) and Traffic Studio builds the model in a few minutes: roads with lanes, speeds and turn lanes, junctions and roundabouts, and every signalized junction with a signal model and default detectors. The driving side is detected from the location, and a regional profile supplies timing defaults (for South Africa: amber 4 s, all-red at least 1 s, minimum green 5 s, pedestrian clearance at least 5 s) and an urban speed limit for main roads that OpenStreetMap leaves untagged (60 km/h), so city streets do not run at rural speeds.

A **health report** lists what may need attention — junctions whose signals could not be converted, disconnected roads, unroutable trips — each with a link to the place on the map. A fuller **network review**, used by the AI-assisted setup (section §ai-setup), also finds signals too close to the area's boundary, approaches cut short by it, dead ends inside the area, one-way inconsistencies, lanes without turns and missing detectors.

![**A new import** of the Cape Town CBD: the network summary in the inspector and the health report below the map, each finding with a Show link.](figs/health.jpg)

### Editing and versions

Corrections are made in a **draft**, never directly in the version runs use:

- roads: number of lanes, speed limit, name, priority, lane widths and which vehicle classes may use each lane, or removing a road direction that does not exist;
- turns: add or remove lane-to-lane connections;
- junctions: signalized or not, priority, all-way stop, and joining nearby signals into one controller.

Edits are applied by regenerating the network from the original data, so they survive later changes, and the draft shows a readable list of differences. Publishing makes the draft the active version (optionally moving scenarios to it); earlier runs keep pointing to the version they used.

### Refreshing from OpenStreetMap

When the map has been improved, **Refresh from OpenStreetMap** downloads the area again (or takes a newer file), rebuilds the draft and re-applies your edits. Edits that no longer fit — a road that was removed, a lane that no longer exists — are listed as conflicts. Intersections whose movements did not change keep their signal plans.

### Corridors

Click intersections in order to define a corridor. Traffic Studio finds the driving path through them and its length and free-flow time. Corridors are used for travel-time monitoring, green waves, time-space diagrams and corridor-wide optimization.

## Intersections and signal plans {#intersections}

Each signalized junction gets a signal model you can review and edit in the intersection editor, which draws a schematic of all movements:

- **Signal groups** — movements that always show the same aspect, including pedestrian groups, with per-group minimum green, amber and pedestrian clearance;
- **Stages** — sets of groups that run together, with minimum and maximum green, optional *demand-dependent* stages that run only when called by a detector, extension detectors and gap time for actuated control;
- **Permitted moves** between stages and the **intergreen matrix**, with conflicts derived from the junction geometry;
- **Plans** (stage sequence, greens, offset) shown as a timing diagram, and a **schedule** selecting plans by day type and time;
- **Detectors** — stop-line and advance detectors are placed automatically on every approach lane and can be moved, added or re-typed.

![**The intersection editor** on a plan: the movement diagram coloured by signal group, the plan as a timing bar, and each stage's green and the interstage that follows it.](figs/plan-editor.jpg)

Every save is validated: a stage whose movements conflict, a missing intergreen, or a green below the regional minimum is reported and refused. A signal can be marked as reviewed once checked against the real controller's data.

**Copy definitions** transfers groups, stages, plans and schedules from one intersection to others. Movements are matched by approach direction and turn (for example, northbound right turn), and the best orientation is found automatically for junctions drawn at a different angle. A preview shows how many movements matched before anything is changed.

## Traffic demand {#demand}

Every imported network gets demand straight away, so it can run immediately. There are two ways to generate it:

| Method | How it works | Use it for |
|---|---|---|
| Quick method | Entry flows from road class and lane count at the boundary, and trip ends weighted by OpenStreetMap land use (homes in the morning, workplaces, schools and shops as destinations). The level is then load-tested in SUMO to the highest demand that does not gridlock, thinned evenly over the period. | First runs, layout and control comparisons |
| Origin-destination (OD) matrix | The area is divided into zones (a grid of about 400 m, plus gateway zones where roads leave the area). Trip productions and attractions come from land use and building floor area; a *gravity model* distributes trips between zones in proportion to how attractive the destination is and how close it is in travel time, balanced so every zone's totals are met. | Studies where the pattern of trips matters |

The **OD editor** shows the matrix and draws *desire lines* between zones on the map — the thicker the line, the more trips. Cells can be edited, the whole matrix scaled, or a matrix from a transport model uploaded as CSV.

On top of either method you can add **drawn routes** and **entry flows** with vehicles per hour for each 15 minutes, a **time-of-day profile**, a global scale for sensitivity tests, a share of vehicles that **reroute** around congestion, and edit **vehicle types** (the defaults include minibus taxis, light goods, heavy vehicles, buses and motorcycles).

<div class="warn" markdown="1">
Generated demand is labelled **uncalibrated** everywhere it appears. It is good for comparing options under the same demand, but absolute values should not be quoted until demand is calibrated to counts (section §calibration).
</div>

## AI-assisted setup from agency records {#ai-setup}

An imported network is a good start, but a traffic agency already knows its intersections: their IDs, the stages and signal groups programmed in the controllers, the amber, all-red and minimum greens, and the timing plans that run each day. Typing that into the intersection editor for dozens of signals is slow. Traffic Studio's **MCP server** (Model Context Protocol, the open standard for connecting AI assistants to tools) lets an assistant such as Claude do it from the agency's own files, under the engineer's supervision.

<figure>
<div class="flow big">
<div class="step"><b>Agency files</b><span>CSV, spreadsheets, timing sheets, JSON</span></div><div class="arrow">▶</div>
<div class="step dark"><b>AI assistant</b><span>reads and normalises them</span></div><div class="arrow">▶</div>
<div class="step"><b>MCP tools</b><span>match, convert and validate; preview</span></div><div class="arrow">▶</div>
<div class="step"><b>Draft version</b><span>changes listed for review</span></div><div class="arrow">▶</div>
<div class="step dark"><b>Engineer</b><span>reviews and publishes</span></div>
</div>
<figcaption><b>Division of labour.</b> Agency data comes in every format, so the assistant interprets it; the tools take one documented format each and do the matching and checking with Traffic Studio's own rules.</figcaption>
</figure>

The assistant can:

- **review the network** for likely problems — signals near the boundary instead of well inside the area, approaches cut by the boundary, dead ends, one-way errors, lanes without turns, signals not converted, missing detectors, intergreens shorter than amber plus all-red — and propose the obvious fixes;
- **compare lanes and turns** with the agency's lane layouts and correct the roads;
- **rename intersections and detectors** to the agency's IDs and names. Matching is by name, tolerant of street order, abbreviations (“St”, “Ave”) and case, with the agency's coordinates used to break ties; rows that do not match clearly are **reported, never guessed**;
- **set signal groups, stages and timing** to the agency's allocations — minimum and maximum greens, intergreens, amber, all-red and pedestrian times;
- **import timing plans and schedules**, converting splits to greens with the intersection's interstage times and checking each plan's cycle against the agency's.

Every change goes to the **draft**, is previewed before it is saved, and passes the same validation as the intersection editor. Publishing remains an explicit step for the engineer.

<div class="chat">
<div class="who">Engineer</div>
<div class="msg user">Set up the new Cape Town import from the agency's files: intersections.csv, detectors.csv, the controller timing sheet and timing-plans.json.</div>
<div class="who">Assistant</div>
<div class="msg ai">I matched the 17 agency sites to the network: <b>11 match</b> by name, <b>3 are ambiguous</b> and 3 are outside the area or unknown.
<ul>
<li>CT112 “Bree St / Hout St” matches by name, but its coordinates are 333 m away — probably a latitude typo. Which intersection is it?</li>
<li>CT113 and CT114 (a separate pedestrian controller) both match Darling St / Plein St.</li>
<li>CT104: the intergreen 3→2 of 5 s is shorter than amber plus all-red (6 s), and the off-peak split for stage B leaves a 4 s green, below its 5 s minimum.</li>
</ul>
The renames, 12 detectors, signal groups, stages and plans are saved in draft version 2. Nothing is published.
<div class="call">match_intersections · rename_intersections · rename_detectors · update_signal_settings · import_timing_plans</div></div>
</div>

The example is from the sample agency files that ship with the MCP server and its end-to-end test. Setup for Claude Code and Claude Desktop and the input formats are described in the server's README.

## Scenarios and incidents {#scenarios}

A scenario is what you run: a network version, a time window with warm-up, a day type, demand, signal timing defaults, the control strategy for each intersection, planned incidents and simulation settings. Each save is a new **revision**; runs record the revision they used.

Scenarios can be **derived** from others: a “PM peak with roadworks” scenario can inherit everything from “PM peak” and override only its incidents, so later changes to the parent flow through. The editor marks every section as inherited or overridden.

**Variants** are alternative control set-ups within one scenario (for example fixed time, actuated and an external adapter), compared with batch runs.

### Incidents

Eleven incident types can be planned in a scenario or added live by right-clicking the map: lane closure, road closure, speed restriction (roadworks), accident, stalled vehicle, signal failure (dark or flashing), detector fault (stuck on, stuck off, intermittent, noisy, biased), communications failure, demand surge, weather (slower speeds and longer headways) and emergency vehicles that request priority. Incidents raised during a run can be saved as a new scenario to replay them.

A shared **incident template library** holds reusable incidents — “crash blocking one lane, 45 min”, “signal dark for an hour”, “heavy rain” — that anyone in the organisation can place in a scenario with a click on the map.

![**An accident added during a run** on Roeland Street: the queue forms behind it on the map, and the Incidents tab lists it with the time it started.](figs/incident.jpg)

## Running simulations {#running}

- **Live runs** show every vehicle, signal head and congestion on the map, with play, pause, step, jump to a time and speeds from a quarter of real time to as fast as possible. Click a vehicle to follow it, an intersection to see its live stage and aspects.
- **Manual control**: an operator can force a stage, hold or release an intersection during a run, always within the safety rules. Every command is logged.
- **Save state and fork**: save the simulation at a moment — say, just before an incident — and later start new runs from exactly that state with a different controller or extra incidents. Two forks with the same settings reproduce each other exactly, so the difference between forks is caused only by what you changed.
- **Batches** run a scenario and its variants over several random seeds in parallel, headless and much faster than real time, with progress and time remaining.

Runs start after a warm-up so the network is loaded when measurement begins. The seed controls the random parts of the simulation (departure times, driver behaviour), so a run can be repeated exactly.

## Control strategies {#control}

Each intersection can be controlled by a different strategy, chosen per scenario or variant. All strategies drive the same virtual controller, which enforces minimum and maximum green, intergreens and permitted stage moves whatever the strategy asks for, and falls back to the local plan if an external controller stops responding.

| Strategy | How it decides |
|---|---|
| Fixed time | Runs the timing plans and the schedule. |
| Actuated <span class="tag">MOVA-style</span> | Holds the green while vehicles keep arriving within the gap time, ends it at gap-out or maximum green, and moves to the next stage that has demand. Demand-dependent stages are skipped when not called. |
| Max-pressure | After minimum green, switches to the stage serving clearly the most waiting traffic (from detectors, or true queues in research mode), and never beyond maximum green. A common research baseline. |
| Degree-of-saturation splits <span class="tag">SCATS-style</span> | Each cycle measures how fully each stage's green was used (stop-line occupancy during green), lengthens the cycle when the busiest stage approaches saturation and shortens it when there is slack, and shares the green in proportion to each stage's degree of saturation. |
| Cyclic optimizer <span class="tag">SCOOT-style</span> | Makes small changes every cycle: moves about 2 s of green between stages towards the more saturated one, adjusts the cycle by a few seconds every few cycles, and nudges the offset towards progression from the upstream signal. |
| SUMO actuated / delay-based | SUMO's own adaptive logic, as a no-configuration baseline. |
| External adapter | Your own controller or algorithm, connected through the Control Adapter Protocol (section §scripting). |

The built-in strategies see stop-line and advance detectors live (presence, counts and occupancy each step). A stage with a movement that has no detector is put on recall — always called and given at least its plan green — so no approach is starved because it is not detected.

<div class="note" markdown="1">
The SCATS-, SCOOT- and MOVA-style strategies are open approximations of the published principles, for comparison studies. They are not the commercial products and will not reproduce their exact behaviour.
</div>

## Measures and results {#measures}

Every run records measures per minute (reported per 15 minutes), for the measurement period only:

<table class="plain">
<tr><th>Level</th><th>Measures</th></tr>
<tr><td>Network</td><td>Vehicles in the network, mean speed, total delay, vehicle-kilometres and vehicle-hours, trips completed, vehicles still waiting to enter at the end, teleports (vehicles SUMO had to remove because they were stuck)</td></tr>
<tr><td>Intersection</td><td>Control delay per vehicle and <b>level of service</b> (HCM thresholds: A ≤ 10 s, B ≤ 20 s, C ≤ 35 s, D ≤ 55 s, E ≤ 80 s, F above), throughput, cycle failures, maximum queue</td></tr>
<tr><td>Approach</td><td>Delay, mean and maximum queue (vehicles and metres), spillback, stops per vehicle, volume, degree of saturation, green utilisation, and the coordination measures below</td></tr>
<tr><td>Road (link)</td><td>Travel time, free-flow time, travel time index (TTI = travel time ÷ free-flow time), speed, volume, density</td></tr>
<tr><td>Trips</td><td>Travel time and delay distributions (mean, median, 85th and 95th percentile) by vehicle class</td></tr>
<tr><td>Emissions <span class="tag">optional</span></td><td>CO<sub>2</sub>, NO<sub>x</sub>, particulates and fuel, from SUMO's HBEFA emission model</td></tr>
</table>

**Coordination measures** per approach: *arrivals on green* (the share of vehicles reaching the stop line while their movement is green) and the *platoon ratio*, which compares that share with the share of the cycle that is green. A platoon ratio above 1 means vehicles arrive in platoons during green — progression is helping; below 1 means platoons tend to meet red.

The **results explorer** shows these as charts and tables, highlights the selected object on the map, and plays a heat map of speed, TTI, volume or density through the run. Results export to CSV, and a **PDF report** — scenario and assumptions, network map coloured by TTI, measures, charts and data attribution — can be produced for any run.

## Comparing options {#comparing}

A single simulation run is one possible day. To compare options fairly, Traffic Studio runs each option with the **same set of random seeds** — the same arrivals and driver behaviour — so differences come from the option, not from chance. The comparison then shows for every measure:

- the mean over seeds with a **95% confidence interval**;
- the difference from the baseline, in units and per cent;
- whether the difference is **statistically significant** (Welch's t-test, p < 0.05), marked in green or red according to whether it is better or worse;
- overlaid time series, trip-time distributions, and a **difference map** colouring every road by its change in travel time.

Comparisons warn when runs are not like for like — different network versions, demand or time windows — and when an average **flatters** an option: a variant that completed noticeably fewer trips, left vehicles waiting to enter or teleported stuck vehicles has that traffic missing from its averages, so it can look better per trip than it is. Each group is checked against the best-served one, not only against the baseline. Comparisons can be saved and exported as a PDF report.

![**Four control strategies against the fixed-time baseline**, five seeds each: the difference map for max-pressure (green roads faster, red slower) beside the comparison table, with its warnings about traffic left waiting.](figs/difference-map.jpg)

<div class="tip" markdown="1">
Rule of thumb: use at least five seeds per option. If the confidence intervals overlap a lot and the difference is not significant, the honest answer is “no measurable difference”.
</div>

## Coordination diagrams {#coordination}

The Corridors workspace has three diagrams for signals along a corridor. The examples below are real output for a 1.1 km section of Main Road, Rondebosch.

### Green wave (bandwidth) diagram

<figure>
<img src="figs/greenwave.png" alt="Green wave diagram">
<figcaption><b>How to read it.</b> Distance along the corridor runs upwards, time to the right, over three cycles. Each horizontal bar is one intersection's signal for traffic travelling up the corridor. The blue band is the widest group of vehicles that can leave the first signal on green and, driving at the design speed, meet green at every following signal. Its width is the <b>bandwidth</b>: here 31 s of a 94 s cycle (33%) after optimizing offsets — the original offsets gave no through band at all.</figcaption>
</figure>

The diagram is calculated from the timing plans, so it can be used before any simulation. You can type offsets and evaluate them, or press **Optimize**: Traffic Studio searches the offsets (keeping the first signal fixed) in one-second steps, intersection by intersection, repeating until the combined bandwidth of both directions stops improving — and opens a band where there is none to start from. **Apply** writes the offsets into the draft network for review. A warning appears when the signals run different cycle lengths, because a stable green wave needs a common cycle.

### Time-space diagram

<figure>
<img src="figs/timespace.png" alt="Time-space diagram">
<figcaption><b>How to read it.</b> The same axes as the green wave, but drawn from a simulation run: every grey line is a real vehicle's trajectory (15 minutes shown). The slope is its speed — steep lines are fast, <b>flat parts are vehicles standing still</b>. Lines that run straight through a signal on green show progression; stacks of flat lines in front of a red bar are queues, and a queue that grows back towards the previous signal warns of spillback. Here a long, slowly moving queue stands back from Grotto Road for several hundred metres, while vehicles pass Albion Springs and Meadow Road with little delay — Grotto Road is the bottleneck of this corridor.</figcaption>
</figure>

### Purdue coordination diagram (PCD)

<figure>
<img src="figs/pcd.png" alt="Purdue coordination diagrams">
<figcaption><b>How to read it.</b> Each column is one signal cycle, from the start of red (bottom) to the next start of red (top); the shaded part is green. Each dot is a vehicle arriving at the stop line, placed at the time in the cycle when it arrived. Dots in the green area pass without stopping; dots below it stop at red. On the left, 90% of arrivals are on green (platoon ratio 2.04): the platoons from upstream are well timed. On the right only 29% are (platoon ratio 0.75): most stopped vehicles arrive early in the red, just after their green has ended — the platoon from upstream is late for this green, a sign that the offset should move later.</figcaption>
</figure>

The PCD is a standard tool from automated traffic signal performance measures. Its strength is that patterns are visible at a glance: a dense cluster of red-arrival dots at the start or end of the red shows an offset error; arrivals spread evenly through the cycle show random, uncoordinated traffic; green bands that are much taller than the cluster of dots show green time that could be given elsewhere.

## Optimizing signal timing {#optimizing}

The optimizer finds better fixed-time timing by **simulating the alternatives** rather than by formula, so it accounts for queues, spillback, turning traffic and interactions between intersections.

### How it works

1. **Choose what to vary** for all signals, or for those on a corridor: a set of cycle lengths (e.g. 60, 80, 100 s), split shifts (seconds moved to or from the first stage, e.g. −6, 0, +6 s) and offsets (e.g. 0, 10, 20 s).
2. **Build the combinations.** For each combination, every intersection's current plan is rescaled to the new cycle — keeping the proportions of green between stages and the intergreens — the split shift is applied, and the offset added. Greens never go below their minimums, and each plan runs exactly the cycle being tested. (Up to 60 combinations and 200 runs per sweep.)
3. **Simulate.** All combinations and the current plans (“base”) run as one batch over the same seeds, in parallel.
4. **Rank.** Combinations are ranked by the chosen measure — mean delay per trip, travel time, total delay, trips completed or CO<sub>2</sub> — with the confidence interval, the change from the current plans and whether it is significant.
5. **Apply.** The chosen combination's plans are written to the draft network, all or nothing, for review in the intersection editor and publishing. Nothing changes in the active version until you publish.

| Variant (example run) | Timing | Mean delay per trip | vs current |
|---|---|--:|--:|
| base | current plans | 150.9 s | — |
| C60 S+0 O+0 | 60 s cycle | 151.3 s | +0.3% |
| C120 S+0 O+0 | 120 s cycle | 162.5 s | +7.7% |

Two other tools also tune timing: the **green-wave optimizer** (section §coordination), which sets offsets for maximum bandwidth from the plans alone and is fast, and the **adaptive strategies** (section §control), which change timing continuously during a run. A practical sequence is to optimize cycle and splits with the optimizer, set corridor offsets with the green-wave tool, then confirm the result with a batch comparison.

## Demand calibration {#calibration}

Calibration makes the simulated flows match observed traffic counts, so absolute results can be trusted.

1. **Import counts** per detector or road and per interval (for example 15-minute counts from loops or a survey), pasted or uploaded as CSV.
2. **Calibrate.** Traffic Studio adjusts how often each route is used so that the flows past every counted site approach the counts — an iterative proportional fitting of route weights over 40 passes — and then samples the routes again to the fitted weights. The result is saved as a new scenario revision with the fit before and after.
3. **Check a run** against the counts with the **GEH statistic**, the standard measure for comparing modelled and observed hourly flows:

<div class="split" markdown="1">
<div markdown="1">

<p class="formula">GEH = √( 2 (M − C)² ÷ (M + C) )</p>

where M is the modelled and C the counted hourly flow. GEH below 5 is a good match; a common acceptance target is GEH below 5 for at least 85% of counts. Unlike a percentage error, GEH is fair to both small and large flows.

The calibration view lists every count with its GEH and plots modelled against observed flows: points near the diagonal match; green points have GEH below 5, amber below 10, red above.

In a test on the Rondebosch network, calibration raised the share of counts with GEH below 5 from 33% to 100%.
</div>
<figure>
<img src="figs/geh.png" alt="GEH scatter">
<figcaption><b>GEH scatter</b> (illustration): the dashed line is a perfect match.</figcaption>
</figure>
</div>

## Working in XACT {#xact}

- **Permissions** come from XACT roles: *view* (see everything), *operate* (run simulations, live incidents, manual control), *engineer* (edit networks, demand, scenarios and plans) and *admin* (adapters, deletion, audit log, promotion). Important actions are written to an audit log.
- **Dashboard widgets** for ordinary XACT dashboards: intersection status (stage, timer, queues per approach), corridor travel time with travel time index, network KPI tiles, and a compact time-space diagram. They show live values while a simulation runs and the last run otherwise, and the Studio and time-space widgets can open full screen.
- **Area Map layer** “Traffic (live simulation)” shows vehicles, signals and congestion on XACT's own map.
- **RTDB devices** for each running network — status, intersections, detectors, corridors and incidents — so XACT tag calculations, history and alarms can use simulated data; **XACT events** are raised for incidents, controller fallbacks and failed runs.

## Moving work to production {#production}

An administrator can move scenarios from a test installation to production with a **promotion package**. Everything the chosen scenarios need is included automatically — the network versions with their OpenStreetMap snapshot and edits, intersections and plans, demand files, parent scenarios, incident templates, the region profile and controller registrations. Runs, results, audit logs and secrets such as controller keys are never included.

On the target, a **dry run** lists every object as new, changed (with the differences), unchanged or in conflict (changed locally since the last promotion), and what must be set afterwards, such as controller keys. Applying is **all or nothing**; changed objects become new versions so existing runs are untouched; and a promotion can be **rolled back**. Every step is audit-logged with the package checksum.

**Backups** are taken while the service runs: one consistent snapshot of the database and the data directory in a single archive, with a checksum and automatic rotation. The database is stored as portable tables, so a backup from SQLite restores to PostgreSQL and the other way round.

## Scripting and research {#scripting}

### External controllers

The **Control Adapter Protocol** connects any external controller — a vendor system, a research algorithm, a machine-learning agent — over XACT's messaging. Each control interval the adapter receives the stage, timers, detector data and (optionally) true queues, and replies with commands such as “go to stage 3” or “hold”. In lockstep mode the simulation waits for the reply, so results are reproducible; in real-time mode it does not. The service checks every command against the safety rules and records interventions. Go and Python SDKs, examples and a replay harness are provided, and adapters can connect to the development harness to be written and tested on a desktop.

### Python scripting

Every operation in the user interface can be called from Python. Helpers queue a comparison batch, wait for it and return the comparison table, per-run summaries, time series and CSV exports as *pandas* data frames, and download PDF reports — for large studies, sensitivity tests or reports built in notebooks.

### Reinforcement learning

A **Gymnasium** environment lets standard reinforcement-learning libraries train a signal controller against a scenario. Each step is one control interval: the observation is the current stage, time in stage and detector data; the action is the stage to run at each intersection; the reward is minus the vehicles queued (or waiting time, or throughput). Because the virtual controller enforces the safety rules, the agent can explore freely, and a trained agent can be compared with other strategies using the same batch comparisons.

### AI assistants

The **MCP server** (section §ai-setup) gives AI assistants a documented set of tools — review, road fixes, renaming, signal settings, plans — that always work on a draft and preview their changes first.

## Learning Traffic Studio {#learning}

A series of **nine narrated video tutorials** builds a simulation of the Cape Town city centre step by step: choosing and importing an area, fixing the road geometry, intersections, detectors, scenarios and a fixed-time baseline, running a simulation and reading the results, comparing control strategies, incidents, and developing a control algorithm of your own. A **written tutorial** follows the same chapters with the reasoning behind each step and stills from the videos. The videos are generated from scripts, so they are rebuilt when the interface changes.

## Good to know {#notes}

- **Simulation is a model.** Results depend on the network data and the demand. Review the health report and signal models, and calibrate demand before quoting absolute values; comparisons under the same demand are more robust.
- **OpenStreetMap quality varies.** Turn lanes, signal locations and junction layouts may need correction in the network editor — or from the agency's records with the AI-assisted setup.
- **AI assistance is supervised.** The assistant works on a draft, reports what it could not match instead of guessing, and the engineer publishes.
- **Adaptive strategies are approximations** of well-known methods, not the commercial products.
- **Not yet available:** pedestrian and cyclist demand, and the digital twin (live data from field controllers and traffic data services such as TomTom), which is planned for the next phase.
- **Data and licences.** Map data © OpenStreetMap contributors, available under the Open Database Licence; simulation by Eclipse SUMO (EPL-2.0). Reports include the attribution.
