# Traffic Studio video tutorial series

A narrated, screen-recorded series that takes a network from an empty map to
comparing control strategies on it. It is for traffic engineers running
simulations and for software engineers experimenting with control
algorithms. Installation and administration are covered elsewhere.

Every episode uses the same network, the Cape Town CBD, so each one starts
where the previous one finished. Each episode explains **why** a step is done,
not just which button to press, and ends with what to check before moving on.

Target length: 5–10 minutes per episode. Narration voice: Kokoro `bm_lewis`.

| # | Episode | Covers | Audience |
|---|---------|--------|----------|
| 1 | Choosing and importing an area | Studio layout; choosing a study area and its boundary; drawing and adjusting it; driving side; what each import step does; reading the network summary and health report | Everyone |
| 2 | Fixing the road geometry | Network editor; checking lane counts, turn lanes, one-way streets and speed limits against the street; adding and removing lanes; applying edits to the draft and publishing | Engineers |
| 3 | Intersections: signal groups, stages and intergreens | Intersection editor; signal groups and their movements; the conflict matrix; stages and permitted movements; intergreens and pedestrian clearance; marking an intersection reviewed | Engineers |
| 4 | Detectors | Why detector position matters for each control strategy; checking generated detectors; adding, moving and removing stop-line and advance detectors | Everyone |
| 5 | Scenarios and a baseline fixed-time plan | Scenario editor; time window, demand and seed; building a sensible fixed-time baseline (cycle length, splits, offsets) and checking it with the optimizer and green-wave view | Engineers |
| 6 | Running a simulation and reading results | Starting, pausing and stepping runs; warm-up; the run summary; the results explorer by network, intersection and approach; teleports and other data-quality warnings | Everyone |
| 7 | Changing the control strategy and comparing results | Assigning actuated, max-pressure, SCATS-style and SCOOT-style control; variants and seeded batches; reading confidence intervals and the difference map | Everyone |
| 8 | Incidents | Planning incidents in a scenario; adding them live during a run; saving a live experiment as a scenario; measuring the effect | Everyone |
| 9 | Improving control algorithms | The control adapter protocol (CAP); writing an adapter with the Python SDK; the Gymnasium environment; testing a new algorithm against the baseline | Software engineers |

## Feature overview

`episodes/00-overview.js` is a stand-alone overview of about nine minutes for
a traffic engineer deciding whether to use Traffic Studio. It follows the
[feature overview](../overview/overview.md): title cards for the scope, and
screencasts of the Cape Town network for the Studio, the intersection
editor, scenarios, a live run with a crash added on the map, results,
comparisons and the corridor diagrams. It needs the network as episode 7 or
later leaves it, and leaves it unchanged: its comparison batch is kept and
reused, and its live run is deleted.

The episodes are built from scripts in this directory; see `README.md`.
