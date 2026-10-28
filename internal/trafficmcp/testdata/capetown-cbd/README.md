# Sample agency files: Cape Town CBD

Invented sample records in the shapes traffic agencies typically send, for the
Cape Town CBD network (`testdata/networks/capetown-cbd`). They are test data, not
the City of Cape Town's records.

`agency/` holds the files as an agency might send them:

| File | Contents |
| --- | --- |
| `intersections.csv` | Site numbers, intersection names (abbreviated, in either street order, upper case) and coordinates |
| `detectors.csv` | Detectors by site, approach, lane from the kerb and type |
| `signal-timings.txt` | A controller timing sheet: signal groups, stages, intergreens, amber, all-red and pedestrian times |
| `timing-plans.json` | Fixed-time plans (splits or greens, cycle, offset) and the time-of-day schedule |
| `lanes.csv` | Lane layouts and allowed turns of two approaches |

`normalised/` holds the same data in the MCP tools' input formats, as an LLM
would pass them after reading the agency files (add `network_id`):
`rename_intersections.json`, `rename_detectors.json`, `compare_lanes.json`,
`update_signal_settings.json` and `import_timing_plans.json`.

The rows deliberately include problems the tools must report rather than guess:
a typo (Albertas St), a short name that matches two intersections equally and
needs the coordinates (Heerengracht), a name match far from its coordinates
(CT112), two rows on one intersection (CT113 and its pedestrian controller CT114),
a single street (CT115), sites outside the area (CT116, CT117), a detector the
network does not have (CT104 D09), an intergreen shorter than amber plus all-red
(CT104 3→2), a split leaving less than the minimum green (CT104 OP stage B) and a
cycle that does not match the network's interstages (CT106 AM).
