# traffic-mcp: set up networks from agency records with an LLM

`traffic-mcp` is an [MCP](https://modelcontextprotocol.io) server for Traffic
Studio. It lets an assistant such as Claude set up a network after it has been
imported from OpenStreetMap:

- **check** it for likely problems: signals near the boundary of the imported
  area instead of well inside it, approaches cut by the boundary, dead ends inside
  the area, one-way inconsistencies, lanes without turns, signals not converted or
  not reviewed, missing detectors, intergreens shorter than amber plus all-red;
- **fix** roads (lane counts, turns, one-way errors, junction control) and signals;
- **rename** intersections and detectors to a traffic agency's IDs and names;
- **set** signal groups, stages, intergreens and timing (minimum and maximum greens,
  amber, all-red, pedestrian times) to the agency's allocations;
- **import** the agency's timing plans (cycle, greens or splits, offsets) and
  time-of-day schedules.

Agency data comes in many shapes (CSV, spreadsheets, text tables, JSON). The
assistant reads and normalises it; the tools take one documented format each
(JSON schemas on every tool), and do the matching and validation.

Every write goes to the network's **draft** version, never to the published one.
Bulk tools preview by default and report what would change, what did not match
and what the service would reject; `apply: true` saves. Publishing
(`publish_draft`) and discarding (`discard_draft`) are separate tools that need
`confirm: true`.

The server talks to Traffic Studio's REST operations (`POST
{base}/api/v1/ops/{op}`), so the service's own validation applies: it rejects
stages that give conflicting movements protected green, movements without a
signal group, timing below the region minimums and detectors that do not fit
their lane.

## Build and run

```bash
go build -o build/traffic-mcp ./cmd/traffic-mcp
```

It serves MCP over stdio. Configuration, by flag or environment:

| Flag | Environment | Default | |
| --- | --- | --- | --- |
| `-url` | `TRAFFIC_URL` | `http://127.0.0.1:8094/traffic` | Service URL including the `/traffic` prefix |
| `-token` | `TRAFFIC_TOKEN` | `dev` | Bearer token: an XACT session token, or `dev` for a service in development mode |

Check the connection:

```bash
build/traffic-mcp -check
```

Against the development harness (`traffic-studio-dev-8094` in
`.claude/launch.json`) the defaults work. Against a production installation, use
the XACT proxy URL and a session token of a user with the **engineer** permission
(view is enough for the read-only tools).

### Claude Code

```bash
claude mcp add traffic-studio -- /path/to/traffic-studio/build/traffic-mcp -url http://127.0.0.1:8094/traffic
```

or in the project's `.mcp.json`:

```json
{
  "mcpServers": {
    "traffic-studio": {
      "command": "/path/to/traffic-studio/build/traffic-mcp",
      "env": { "TRAFFIC_URL": "http://127.0.0.1:8094/traffic", "TRAFFIC_TOKEN": "dev" }
    }
  }
}
```

### Claude Desktop

Add the server to `claude_desktop_config.json` (Settings → Developer → Edit
Config) and restart Claude Desktop:

```json
{
  "mcpServers": {
    "traffic-studio": {
      "command": "/path/to/traffic-studio/build/traffic-mcp",
      "args": ["-url", "http://127.0.0.1:8094/traffic"],
      "env": { "TRAFFIC_TOKEN": "dev" }
    }
  }
}
```

## Tools

| Tool | Writes | What it does |
| --- | --- | --- |
| `list_networks` | | Networks with their published and draft versions |
| `network_status` | | Versions, the draft's changes and differences, health counts, scenarios per version |
| `list_intersections` | | Intersections: ID, TL ID, name, agency reference, position, converted, reviewed |
| `get_intersection` | | Full configuration, approaches (street, direction, lanes from the kerb, turns, groups, detectors), problems, each plan's cycle and interstages |
| `review_network` | | The checks above, with a ready-made fix where one is obvious |
| `get_road` | | A road edge: lanes, speed, priority, turns |
| `match_intersections` | | Agency rows matched to intersections: matched, ambiguous, unmatched, not in the agency data |
| `rename_intersections` | draft | Agency ID as external reference, and the agency's name |
| `rename_detectors` | draft | Agency detector IDs as detector names |
| `update_signal_settings` | draft | Signal groups, stages, intergreens, timing; optionally plans and schedule |
| `import_timing_plans` | draft | Plans (greens or splits, cycle, offset) and schedules |
| `compare_lanes` | | Lane counts and turns against the agency's; proposes a road patch |
| `patch_roads` | draft | Road and junction edits, including removing a wrong direction |
| `add_missing_detectors` | draft | Stop-line and advance detectors on lanes without them |
| `set_reviewed` | draft | Mark intersections reviewed against the agency's records |
| `edit_intersection` | draft | Save a complete intersection object, for anything else |
| `discard_draft` | draft | Delete the draft (`confirm: true`) |
| `publish_draft` | published | Publish the draft (`confirm: true`) |

Tools that take an intersection accept its Traffic Studio ID, TL ID, agency ID
(after `rename_intersections`) or name.

## Normalised formats

The full schemas are on the tools (`tools/list`). The essentials:

### Intersections (`match_intersections`, `rename_intersections`)

```json
{"rows": [
  {"agency_id": "CT101", "name": "Adderley St / Hout St", "lat": -33.92290, "lon": 18.42219},
  {"agency_id": "CT111", "name": "Heerengracht", "alt_names": ["Heerengracht Median"], "lat": -33.91977, "lon": 18.42603}
]}
```

Names match street by street in any order. Case, accents, punctuation, remarks in
brackets, separators (`/ & and @ x cnr`), initials (`D.F.` = `DF`), street-type
abbreviations (`St Rd Ave Blvd Dr Ln Cres Pl Hwy` ...) and `St` as Saint before a
name are folded. A street whose name only differs in its type (`Heerengracht` vs
`Heerengracht Boulevard`) scores 0.9; a missing street halves the score. A row
matches when its score is at least `min_score` (0.8) and clearly best. When
several intersections score equally, the agency's coordinates pick the nearest if
it is clearly nearer; a name match more than `max_distance_m` (150 m) from the
agency's coordinates is ambiguous. Two rows matching one intersection are both
ambiguous. `overrides` (`{"CT113": "Darling Street / Plein Street"}`, or `""` to
skip a row) resolve what the user decides.

### Detectors (`rename_detectors`)

```json
{"detectors": [
  {"intersection": "CT101", "agency_id": "CT101_D1", "approach": {"street": "Adderley St", "bound": "NB"}, "lane_from_kerb": 1, "purpose": "stop_line"},
  {"intersection": "CT101", "agency_id": "CT101_D4", "approach": {"street": "Adderley St", "bound": "NB"}, "lane_from_kerb": 1, "purpose": "advance"},
  {"intersection": "CT104", "agency_id": "CT104_D12", "detector_id": "SL_738037803#0_3"}
]}
```

A detector is found by `detector_id`, by approach + lane + purpose, or by
`lon`/`lat` (nearest within 15 m). Detector names are XACT device names, so
`CT101-D1` is stored as `CT101_D1` (the preview says so).

**Approaches** are `{"street": ..., "bound": "NB|EB|SB|WB"}` (direction of
travel), `{"street": ..., "from": "north|east|south|west"}` (the side traffic comes
from: from the north = SB), or `{"edge": "..."}`. **Lanes** are numbered from the
kerb: 1 is the kerb lane (SUMO lane index 0), in left- and right-hand traffic.
**Turns** are `left`, `through`, `right`, `u_turn`.

### Signal groups, stages and timing (`update_signal_settings`)

```json
{"intersections": [{
  "intersection": "CT104",
  "signal_groups": [
    {"id": "1", "name": "Strand St ahead and left", "min_green_s": 10, "amber_s": 4, "movements": [
      {"approach": {"street": "Strand St", "bound": "WB"}, "turns": ["left", "through"]},
      {"approach": {"street": "Strand St", "bound": "EB"}, "turns": ["left", "through"]}]},
    {"id": "2", "name": "Strand St right turns", "movements": [
      {"approach": {"street": "Strand St", "bound": "WB"}, "turns": ["right"]},
      {"approach": {"street": "Strand St", "bound": "EB"}, "turns": ["right"]}]},
    {"id": "3", "name": "Adderley St", "movements": [
      {"approach": {"street": "Adderley St", "bound": "NB"}}, {"approach": {"street": "Adderley St", "bound": "SB"}}]}
  ],
  "stages": [
    {"id": "A", "name": "Strand St", "groups": ["1", "2"], "min_green_s": 10, "max_green_s": 50},
    {"id": "B", "groups": ["2"]},
    {"id": "C", "groups": ["3"], "max_green_s": 40}
  ],
  "intergreens": [{"from": "1", "to": "3", "seconds": 6}, {"from": "3", "to": "1", "seconds": 6}],
  "timing": {"amber_s": 4, "all_red_s": 2, "red_amber_s": 0, "ped_walk_s": 6, "ped_clearance_s": 10}
}]}
```

`signal_groups` and `stages` are complete lists when given (omit them to keep the
current ones). A group with `existing` renames a current group and keeps its
movements; `movements` or `links` (movement indices from `get_intersection`) build
it from the agency's description. A stage with `existing` renames a current stage:
plans, permitted moves and demand detectors follow. Every movement must be in a
group; the error lists the ones left over. When the new stages leave the current
plans without their stages, a provisional plan (each stage at its minimum green)
keeps the draft valid until the agency's plans are imported.

### Timing plans and schedules (`import_timing_plans`)

```json
{"plans": [
  {"intersection": "CT104", "id": "AM", "name": "Morning peak", "cycle_s": 90, "offset_s": 12,
   "stages": [{"stage": "A", "split_s": 46}, {"stage": "B", "split_s": 13}, {"stage": "C", "split_s": 31}]},
  {"intersection": "CT106", "id": "AM", "cycle_s": 90, "offset_s": 52, "offset_reference": "stage_end",
   "stages": [{"stage": "S1", "green_s": 34}, {"stage": "S2", "green_s": 8}, {"stage": "S3", "green_s": 30}]}
],
 "schedule": [
  {"day_types": ["weekday"], "start": "06:30", "plan": "AM"},
  {"day_types": ["weekday"], "start": "09:30", "plan": "OP"},
  {"day_types": ["saturday", "sunday", "holiday"], "start": "00:00", "plan": "OP"}
]}
```

Give each stage's `green_s` or its `split_s` (green plus the interstage after it,
converted with the intersection's interstage times: amber or pedestrian clearance
plus all-red, lengthened by intergreens). The agency's `cycle_s` is checked
against greens plus interstages, and greens below a minimum green are reported.
Offsets refer to the start of the first listed stage's green (`stage_start`,
Traffic Studio's convention) or its end (`stage_end`). Schedule entries without
`intersection` apply to every intersection that has the plan in the same call.

### Lanes and roads (`compare_lanes`, `patch_roads`)

```json
{"approaches": [{"intersection": "CT104", "approach": {"street": "Strand St", "bound": "EB"},
  "lanes": [{"from_kerb": 1, "turns": ["left"]}, {"from_kerb": 2, "turns": ["through"]},
            {"from_kerb": 3, "turns": ["through"]}, {"from_kerb": 4, "turns": ["right"]}]}]}
```

`compare_lanes` returns the differences and a `patch` for `patch_roads`, which
takes the network editor's road edits:

```json
{"patch": {
  "edges": [{"id": "738037798#0", "num_lanes": 4}, {"id": "-423708728", "delete": true}],
  "connections": [{"from": "738037798#0", "to": "738037797#0", "from_lane": 0, "to_lane": 0, "delete": true}],
  "junctions": [{"id": "25580713", "type": "traffic_light", "tl_cluster": "GS_cluster_25580713_25580714"}]
}}
```

Edge lane indices here are SUMO's (0 = kerb lane). `delete: true` on an edge
removes it, for a direction that does not exist in reality. A missing direction
cannot be added by a road edit: correct OpenStreetMap and refresh the network.
Applying regenerates the draft network; signals whose movements change are
regenerated and need their agency settings again, so fix roads first.

## Worked example: Cape Town CBD

`internal/trafficmcp/testdata/capetown-cbd/agency` holds sample agency files for
the Cape Town CBD network (`testdata/networks/capetown-cbd`, the area of the
tutorials): `intersections.csv`, `detectors.csv`, `signal-timings.txt` (a
controller timing sheet), `timing-plans.json` and `lanes.csv`. They are invented
test data with deliberate problems. `normalised/` holds what an assistant passes to
the tools after reading them. The end-to-end test
(`go test ./internal/trafficmcp -run EndToEnd -v`) imports the area and runs these
steps through the MCP server; the results below are from it. To try it by hand,
import the area again as a new network in the harness (keep the tutorials'
network unchanged) and ask, for example: *"Set up the new Cape Town import from the
agency files in internal/trafficmcp/testdata/capetown-cbd/agency."*

1. **Review.** `review_network` reports, among others, 13 signals within 100 m of
   the boundary, 5 approaches cut by it (Hertzog Boulevard's starts 4 m before the
   stop line), 2 signals not converted, missing detectors where approach lanes are
   shorter than 4 m, and 4 one-way inconsistencies. For Lower Breë Street it finds
   a two-way piece between one-way pieces, with the fix
   `{"edges": [{"id": "-423708728", "delete": true}]}`; the same edge is also
   reported as disconnected, which supports the fix.

2. **Roads.** From `lanes.csv`, `compare_lanes` finds that Strand Street EB lane 1
   allows through traffic and Wale Street WB lane 2 allows a left turn, which the
   agency does not, and proposes deleting those turns. `patch_roads` previews,
   then applies them with the one-way fix; the draft's diff lists the removed
   edge, 3 removed turns, and that Strand/Adderley and Wale/Long were regenerated.

3. **Intersections.** `match_intersections` with the 17 rows of
   `intersections.csv` gives 11 matched, 3 ambiguous and 3 unmatched:
   - `ADDERLEY ST / HOUT ST`, `Darling St / Adderley St` (reversed order),
     `St Georges Mall / Riebeek St` (Saint George's Mall) and `Buitenkant St /
     Albertas St` (a typo, score 0.87) match by name;
   - `Heerengracht` scores 0.9 against both Heerengracht Boulevard and
     Heerengracht Street; the agency's coordinates pick the Boulevard;
   - `Bree St / Hout St` matches by name but its coordinates are 333 m away
     (a latitude typo): ambiguous;
   - CT113 `Darling St / Plein St` and CT114 `Plein St / Darling St (ped crossing)`
     both match one intersection: ambiguous, for the user to decide;
   - `Adderley St` (one street) and two sites outside the area are unmatched, with
     the best partial candidates.

   `rename_intersections` previews the 11 renames, lists the 6 skipped rows with
   reasons, then applies; afterwards `CT101` works wherever an intersection is
   asked for. Running it again changes nothing.

4. **Detectors.** `rename_detectors` with `detectors.csv` renames 12 detectors
   (`CT101_D1` ...) and reports CT104 D09, an advance detector on Strand Street EB
   lane 1 that the network does not have.

5. **Signal groups, stages, timing.** From `signal-timings.txt`: CT101's groups and
   stages rename the current ones (`existing`), so its plan follows the renamed
   stages; CT104's groups are built from movements (Strand Street ahead and left,
   Strand Street right turns, Adderley Street) with stages A, B and C. The preview
   warns that CT104's intergreen 3→2 (5 s) is shorter than amber plus all-red
   (6 s) and so has no effect, and that CT104 runs a provisional plan until its
   plans are imported.

6. **Plans.** From `timing-plans.json`: CT104's AM splits 46/13/31 s become greens
   40/6/25 s with interstages 6, 7 and 6 s (the 7 s intergreen 2→3), giving the
   agency's 90 s cycle. The preview warns that the OP split for stage B leaves a
   4 s green, below its 5 s minimum, and that CT106's greens plus Traffic Studio's
   5 s interstages give 87 s, not the agency's 90 s (check its all-red). CT106's
   offset, 52 s from the end of stage 1, becomes 18 s from its start.

7. **Finish.** `set_reviewed` marks the intersections checked against the agency;
   `network_status` lists the draft's changes for the user to review; the user
   decides when to `publish_draft`.

## Limitations

- A road direction missing from OpenStreetMap cannot be added by a road edit;
  fix OpenStreetMap and refresh the network.
- Interstages and cycles use the region's timing defaults with the intersection's
  overrides; a scenario with other timing defaults runs other interstages.
- Detectors cannot be placed on lanes shorter than 4 m before the stop line.
- The server has no write lock across tool calls: if someone edits the same
  draft in the Studio between a preview and an apply, the apply is built from
  the draft as it is then.

## Development

```bash
go test ./internal/trafficmcp ./cmd/traffic-mcp
```

The unit tests need nothing; the end-to-end test needs SUMO (it is skipped
without it).
