# Default demand: the quick method

Every imported network gets a default scenario that runs straight away (DEM-01, IMP-17). Its demand is generated, not measured, and is labelled uncalibrated everywhere it appears (NFR-41). Calibration against counts arrives in Phase 3.

## Steps

1. **Trip ends.** The method uses only the main connected part of the network, so every generated trip can be routed:
   - internal origins and destinations are edges in the largest strongly connected component;
   - boundary entries are fringe edges near the network edge that can reach that component;
   - boundary exits are fringe edges near the network edge that it can reach.
2. **Entry flows.** Each boundary entry's hourly flow is lanes × 900 veh/h × road-class factor × target volume/capacity (0.7). 900 veh/h is 1,800 veh/h saturation at a 50% green share. The road-class factors are 1.0 for motorway and trunk, 0.9 primary, 0.7 secondary, 0.5 tertiary, 0.25 unclassified and 0.12 for others.
3. **Streams.** A through share of entry flow (default 40%) goes to exits, weighted by exit capacity; the rest goes to internal destinations. Internal origins add trips to exits (0.8 × inbound) and to other internal destinations (0.5 × inbound).
4. **Land use.** Internal edges are weighted by length × lanes, by road class (local streets favour origins), and by the OpenStreetMap land use they lie in:
   - **Morning peak:** origins favour residential land; destinations favour commercial, retail, industrial, and land within 250 m of schools, universities and hospitals.
   - **Evening peak:** the reverse.
   - **Midday:** balanced.
5. **Vehicle mix.** 78% cars, 8% minibus taxis, 6% light goods vehicles, 4% heavy vehicles, 1% buses and 3% motorcycles. Each trip's origin must allow its vehicle class.
6. **Routing.** `duarouter` routes the trips. Trips it cannot route are dropped and reported in the health report.
7. **Load test.** A capacity estimate gives a starting point, then a short series of SUMO runs searches for the largest share of the routed demand that runs without gridlock. Each run covers the warm-up plus up to 30 minutes, with at most 1% of inserted vehicles teleported and at most 2% left waiting to enter.
   - The tested shares are nested subsets of vehicles, chosen by a hash of the vehicle ID, so no re-routing is needed.
   - The chosen share is the highest stable one × 0.9.
   - The full routed demand is kept next to the scenario's routes as `routes.rou.xml.full.xml`, and the load tests are recorded in `calibration.json`.

The random number generator is seeded, so the same network and settings always produce the same demand.

## Limits

- No counts or origin-destination data are used, so results are indicative only.
- The time window is fixed at import (07:00 to 08:00 with 15 minutes of warm-up). Changing it needs new demand, which arrives with the demand editor in Phase 2.
- Teleports at low demand usually point to junction modelling problems in the OpenStreetMap data, not to demand. The health report and run summaries flag them.
