# Phase 1 sizing measurement

The specification sets 50 signalized intersections as a working sizing figure and requires Phase 1 to measure it (NFR-01, NFR-02). This page records the method and results.

## Method

`internal/session/bench_test.go` runs the measurement. Start it with:

```bash
TRAFFIC_BENCH=1 go test ./internal/session -run TestBenchmark50 -v -timeout 25m
```

It needs SUMO 1.28 and the OpenStreetMap extract cached by the sibling `sumo-experiments` project (or `TRAFFIC_TEST_OSM`).

1. Import about 11 km² around Rondebosch, Claremont and Newlands, Cape Town (WGS84 box 18.455, −33.990 to 18.485, −33.955) through the normal import pipeline.
2. Run the default scenario three ways, each with one live-stream viewer subscribed to the whole network at zoom 17. That is the worst case for stream size, because every vehicle is in view.
   - as fast as possible, with the load-tested demand
   - paced at 1×
   - as fast as possible with the full generated demand before load-test thinning (stress)

## Results (2026-10-24)

Reference machine: the development workstation, 8 cores. SUMO 1.28.0. Step length 0.5 s, stream at 4 Hz.

| Measure | Result |
| --- | --- |
| Area imported | 10.8 km², 41 signalized intersections (40 converted to the stage model), 381 detectors |
| Import time, upload to runnable scenario | 168 s (NFR-04 target: 3 minutes for 10 km²). About two thirds of this is demand load-testing. |
| Default demand after load tests | 3,910 vehicles in 75 minutes; peak about 890 in the network at once |
| As fast as possible | 124–141× real time while running; 3.1–3.4 ms per step |
| Paced at 1× | Holds 1.0× |
| Live stream, whole network in view | About 47 kB/s at 4 Hz; largest vehicle frame 18 kB |
| Stress: full generated demand | 5,188 vehicles in the network at once (heavily congested), still 6.2× real time, about 80 ms per step |
| Smaller network (2.4 km², 9 intersections, 1,910 vehicles) | 75 simulated minutes in 20.5 s (220×) |

## Conclusions

- The service sustains interactive 1× sessions with large headroom at the 50-intersection working figure. At more than 5,000 vehicles in the network at once it still runs six times faster than real time.
- Load-tested default demand peaks well below the 3,000–4,000 vehicles assumed in the specification. That assumption came from uncalibrated estimates; demand scale editing (DEM-11, Phase 2) will let users raise it.
- Import time is within target for 10 km², but most of it is load-testing. If larger imports need to be faster, run the load tests in parallel or shorten their evaluation window.
- Not measured here: browser rendering frame rate (NFR-05) and the overhead added by the XACT proxy. Both need XACT with the proxy installed.
