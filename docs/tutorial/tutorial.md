# About this tutorial

This tutorial takes you from an empty map to a calibrated-enough, checked simulation of a real city centre, and then uses it to compare traffic signal control strategies, test them under incidents, and develop a control algorithm of your own. It is written for two kinds of reader:

- **traffic engineers** who build networks, set up signal plans and run simulations to answer questions about a network; and
- **software engineers and researchers** who develop control algorithms and need a fair, reproducible place to test them.

Installing and administering Traffic Studio is covered in the operator guide. This tutorial assumes you can open the Studio in your browser with the *engineer* permission (the last chapter also needs *admin*, to register a control adapter).

## What you will build

Every chapter works on the same network, the Cape Town central business district (CBD), and each one starts where the previous one finished:

| Chapter | You will | Mainly for |
|---|---|---|
| 1. Choosing and importing an area | choose a study area, draw its boundary, import it from OpenStreetMap, and read the import's summary and health report | everyone |
| 2. Fixing the road geometry | check lane counts, widths and turns against the street, and correct them in the network editor | engineers |
| 3. Intersections | review signal groups, stages, the conflict matrix and intergreens, and mark an intersection reviewed | engineers |
| 4. Detectors | match detector positions to the site, add and remove detectors, and choose which ones extend a green | everyone |
| 5. Scenarios and a baseline | set up the scenario, choose a common cycle with the optimizer, and coordinate a corridor | engineers |
| 6. Running a simulation | run, pause and step the simulation, and read the run summary and the results explorer | everyone |
| 7. Changing the control strategy | compare the built-in strategies with the baseline over several seeds | everyone |
| 8. Incidents | add a crash during a run, keep it as a scenario, and measure how each strategy copes | everyone |
| 9. Improving control algorithms | write a control adapter in Python, connect it, and test it against the baseline | software engineers |

Each chapter explains **why** a step is done, not only which button to press, and ends with what to check before you move on. If you only want to try your own control algorithm, read chapters 6, 7 and 9, but you will get trustworthy results only on a network that has been through chapters 1 to 5.

## Companion videos

Each chapter has a narrated video of the same name. The figures in this document are stills from those videos, so the highlighted boxes and labels you see in them match what the video points at.

## Conventions

- Menu commands are written as **Menu ▸ Command**, for example **File ▸ New network from map**.
- Buttons and tabs are written in bold: click **Import**, open the **Stages** tab.
- Figures quoted for the Cape Town network (trip counts, delays) are the ones the tutorial's own runs produced. The import uses live OpenStreetMap data and generated demand, so your numbers will differ somewhat; what matters is the method.
- Notes headed *Why* explain the reasoning behind a step; notes headed *Before you move on* list what to check at the end of a chapter.

# 1. Choosing and importing an area

In this chapter you choose the study area, import it, and read what the import tells you about the network.

## A tour of the Studio

![The Studio: the menu bar and service light at the top, networks and map layers on the left, the inspector on the right, and the panel at the bottom.](video:01-import/tour-bottom@0.85)

- The **menu bar** along the top holds every command. The light on the right shows whether the traffic service is connected.
- On the **left** are your networks, each with its scenarios and runs, and below them the map layers.
- The **inspector** on the right shows the details of whatever you select: a network, an intersection, a road or a vehicle.
- The **panel at the bottom** holds run events, incidents, import jobs, the health report and run summaries.

## Choosing the boundary

Choosing the area is the first real engineering decision.

<div class="why" markdown>
The model can only reproduce queues that fit inside it. The boundary should enclose every intersection you care about, plus enough of each approach to hold its longest queue. Make it much larger than that, though, and every run takes longer, and there is more for you to check.
</div>

The Cape Town CBD is a good example. Its core is a regular grid of about 1.3 by 1.1 km, with more than fifty signalised intersections close together and one-way streets such as Long Street and Loop Street. The grid is turned about forty degrees from north.

1. Choose **File ▸ New network from map**. The Studio switches to drawing mode, with the rectangle tool selected.
2. A rectangle is the quickest way to choose an area, and the toolbar shows its size as you draw. But on a grid turned like this one, a rectangle slices across blocks and intersections at its corners, and pulls in freeway ramps on the Foreshore that we do not want to model.
3. Switch to the **polygon** tool and follow the grid instead. Place each corner just outside the boundary roads, so that the edges cross the side streets midway along the block:
    - the north-west edge just beyond Buitengracht Street;
    - the north-east edge beyond Hans Strijdom Avenue, short of the freeways;
    - the south-east edge beyond Buitenkant Street; and
    - the south-west edge beyond Roeland Street.
4. Click the first point again to close the shape. Drag the corner handles to adjust it.

![The boundary follows the grid and cuts the side streets mid-block. The area is about 1.4 km².](video:01-import/poly6@0.6)

<div class="why" markdown>
Cutting mid-block, rather than through an intersection, means that every signal you model keeps all of its approaches. An intersection cut by the boundary loses approaches, and its results mean nothing.
</div>

## Importing

1. In the **Import** tab, give the network a clear name. Other people will see it in their network list, and it also forms the network's name in the real-time database, for dashboards.
2. Leave **Driving side** on *Detect automatically*. The Studio works it out from the country: here South Africa, so left-hand traffic.
3. Click **Import**. The **Jobs** tab lists each step as it runs.

<div class="why" markdown>
The driving side decides which side of the road vehicles keep to, which turns cross the oncoming traffic, and how lanes are connected at every junction. Getting it wrong makes every intersection wrong.
</div>

![The Import tab, with the network's name and the driving side.](video:01-import/side@0.6)

The import runs these steps:

| Step | What it does |
|---|---|
| Download | Downloads the streets from OpenStreetMap through the Overpass service. |
| Network | SUMO's netconvert turns them into a simulation network: lanes, junctions and the connections between them. |
| Signals | Converts each traffic signal into signal groups and stages that the Studio can control. |
| Detectors | Places detectors on every signalised approach. |
| Demand | Generates a default morning-peak demand, load-tests it in SUMO, and scales it down to the highest level that runs without gridlock. |
| Validate | Checks the result and saves everything, with a default scenario. |

## Reading the result

Each step leaves a short summary. Two of them stand out for Cape Town: of 55 signals, 53 were converted, and the default traffic was scaled down to the highest level that ran without gridlock in the load tests. The network starts out working, though not yet realistic.

The inspector sums up the network: its area, the driving side and how it was found, the roads and lane kilometres, signals, detectors and the default demand. Note the reminder underneath it: signals, detectors and demand were generated automatically, and nobody has verified them yet.

![The network summary in the inspector, with its reminder that signals, detectors and demand are unverified.](video:01-import/done2@0.8)

The **Health** tab lists everything the Studio thinks you should check:

- **Signals that were not converted.** Here, two signals have a generated program with a single stage that never changes. SUMO runs them as they are, until you define their stages in the intersection editor.
- **Dead ends at the boundary.** Most warnings are about roads that lead out of the model and stop. They are expected wherever the boundary cuts a street, because that is where vehicles enter and leave.
- **Dead ends inside the area.** A warning like this well inside the boundary is different: it usually means a missing turn or a wrong one-way street. Chapter 2 deals with those. **Show** takes you to each one on the map.

![The health report. Show takes you to each item on the map.](video:01-import/health4@0.7)

Finally, zoom in and click any intersection to see what was generated: its signal groups, its stages and a fixed-time plan. These are a first guess from the road layout, not the timings on the street. That is why chapters 2 to 4 check the lanes, the intersections and the detectors before you trust any result.

<div class="check" markdown>
- The boundary follows the grid and cuts streets mid-block.
- The driving side is right.
- You have read the health report, and know which warnings are expected (boundary dead ends) and which need work (signals not converted, dead ends inside the area).
</div>

# 2. Fixing the road geometry

Before you touch the traffic signals, check the roads themselves: how many lanes each one has, how wide they are, and which turns each lane can make.

<div class="why" markdown>
Lanes set capacity. A missing lane on a signal approach can halve the traffic that gets through on each green, and no amount of signal tuning will make up for it.

There is a practical reason too. When an edit changes the movements at a signal, the Studio regenerates that intersection's plan, and any stages you have defined there are replaced. So fix the geometry first, and the intersections after.
</div>

## Where to look

1. Start with the **signalised approaches**, especially the last hundred metres or so before each stop line, where turn pockets and lane drops decide how the queue forms.
2. Then check **lane drops and merges** between junctions.
3. Then check the **speed limits**.

Zoom in on each approach and click each block in turn; the inspector shows its lanes.

## An example: Bree Street at Strand Street

On Bree Street, approaching its signal at Strand Street, one block shows **one lane**, while the block before it has two. The reason is in the map data: OpenStreetMap has no lane count for this block, so the importer fell back to a default of one lane. Yet the same data records the road as 9.5 m wide, which is room for two or three lanes. So the model is very likely wrong here.

![Bree Street before the edit: one lane, on a road recorded as 9.5 m wide.](video:02-geometry/cause@0.5)

<div class="note" markdown>
*Very likely* is not *certain*. Confirm against recent aerial imagery, street-level photos or a site visit before you change anything. The model should match the street, not your guess about it.
</div>

## Editing a road

1. Choose **File ▸ Network editor**. The editor opens beside the map.
2. Click the road. Its details appear in the editor: the number of lanes, the speed limit, the name and the priority; each lane's width and the vehicle classes allowed in it; the turns from each lane; and the type of junction at the end of the road.
3. Set **Lanes** to 2 and click **Add road changes**. The change is listed as *pending*. Nothing is regenerated yet, so you can collect several edits, remove one or undo, before you apply them together.
4. Click **Apply to draft**. The Studio rebuilds the network with your edits, re-checks its health, and records the result as a **draft version**. The published version, and every scenario that uses it, are untouched until you publish.

![The road form in the network editor.](video:02-geometry/form@0.85)

## Always check the result

Click the road again after every edit. Here there are two problems:

- The new lane copied the old width, so this is now two lanes of 9.5 m each.
- Both turns start from lane 0. The new lane, lane 1, has no turn at all, so it leads nowhere, and every vehicle in it would have to change lanes before the junction.

![After adding a lane: both lanes are 9.5 m wide, and lane 1 has no turn.](video:02-geometry/check2@0.75)

Fix both:

1. Set both lanes to 3.2 m, a typical city lane, and add the change.
2. In the turn list, remove the turn from lane 0 into lane 1 of the next road, and add one from **lane 1** to the next road's **lane 1**. The next road's ID is shown in the turn list.
3. Apply the three pending changes to the draft.

The draft lists every change and the differences from the published version: one road now has two lanes; one turn was added and one removed. If an edit had changed the movements at a signal, it would be listed here as a plan that needs review.

![The draft's changes, and its differences from the published version.](video:02-geometry/diff@0.7)

## Other edits

- **Removing a lane**, for example where the kerb lane is parked on all day: lower the lane count, then check the turns of the lanes that remain.
- **Reserving a lane**, for buses say: list the vehicle classes allowed in it.
- **Changing the junction**: at the end of the form you can change the junction itself, for instance to remove a signal that no longer exists, or to join two signals that one controller runs together.

## Publishing

When the draft is right, publish it. Leave **Move scenarios** ticked, so the default scenario runs on the corrected network. Confirm, and version 2 becomes the active network.

<div class="why" markdown>
Runs that already happened keep the version they used, so their results can always be reproduced. Your edits are stored as changes to the original import, so if you later refresh the network from newer OpenStreetMap data, they are applied again.
</div>

<div class="check" markdown>
- Every signalised approach has the lanes, widths and turns of the street.
- Every lane leads somewhere: no lane without a turn at its end.
- The health report has no unexplained dead ends inside the area.
- The draft is published.
</div>

# 3. Intersections: signal groups, stages and intergreens

The import generated a signal design for every intersection from the road layout alone. In this chapter you review one, correct it, and mark it as reviewed. You then repeat this for every signal in the study area.

## Vocabulary

| Term | Meaning |
|---|---|
| Movement | One path through the junction, from an incoming lane to an outgoing lane. |
| Signal group | A set of movements that always show the same light, usually because they share one set of signal heads. |
| Stage | A set of signal groups that run green together. |
| Intergreen | The safety gap between one group's green ending and a conflicting group's green starting. |
| Plan | How long each stage runs, and in what order. |

## Opening the intersection

We work on **Riebeek Street at Long Street**. Long Street is one-way, south-westbound; Riebeek Street carries traffic both ways. Click the intersection and choose **Edit intersection**.

On the left is the **movement diagram**. Each arrow is a movement, numbered and coloured by its signal group. The import made three groups: A, Riebeek Street north-westbound; B, Long Street; and C, Riebeek Street south-eastbound, including its right turns into Long Street.

![The movement diagram: each arrow is a movement, coloured by its signal group.](video:03-intersections/diagram@0.85 "crop:307,40,1613,753")

1. **Name the groups.** Give each a name that says what it controls, so that anyone reading a plan or a result later knows which approach is meant.

## Giving a separately signalled movement its own group

At many junctions like this one, the right turn has its own signal head: an arrow, which can stay green after the opposing traffic has stopped. If the timing sheet shows a right-turn arrow here, it must be its own signal group, so that it can be timed and controlled separately.

1. Click **Add group**, select the new group, then click the two right-turn movements (here 9 and 10) to move them into it.

![The right turns moved into their own group.](video:03-intersections/split2@0.9 "crop:307,40,1613,753")

## Stages

1. Open the **Stages** tab. Stage 1 runs both Riebeek Street directions; click the eye to see it in the diagram.
2. Add the new right-turn group to **stage 1**, where it *filters*: the right turns give way to oncoming traffic. Add it to **stage 2** as well, where oncoming traffic is stopped and the arrow gives the turn protected green.

![Stages, with the right-turn group in both stages.](video:03-intersections/stages2@0.85 "crop:307,40,1613,753")

<div class="why" markdown>
You never decide which turns give way. Within a stage, the Studio gives protected green to the movements that conflict with nothing, and makes turns across traffic give way. What it does not allow is two conflicting movements that both have protected green.
</div>

If you add Long Street to stage 1 and save, the Studio refuses and lists every pair of movements that would get protected green at the same time. Click **Undo**, or press Ctrl+Z.

![A stage that would give conflicting movements protected green is refused, with the pairs listed.](video:03-intersections/reject2@0.6)

1. Click **Save to draft**. The Studio checks the whole design and works out the conflicts for the new group, which you need for the next step.

## The conflict matrix and intergreens

The **Intergreens** tab is also the **conflict matrix**. A number field means the two groups conflict: some of their movements cross, or merge into the same lane. A dot means they never meet. The Studio works the conflicts out from the geometry, so you do not enter them; you check them. Here, groups A and C no longer conflict: it was only the right turns that crossed.

![The conflict matrix: number fields for conflicting groups, dots where groups never meet.](video:03-intersections/conf1@0.55 "crop:307,40,1613,753")

Empty fields use the scenario's amber plus its minimum all-red: 4 + 1 = 5 s. That is fine for a narrow crossing. Where vehicles have further to go, the intergreen must give the last vehicle time to clear before conflicting traffic arrives.

### Worked example

Long Street traffic crosses about 21 m of junction. Add a car length (about 5 m) and the clearing vehicle travels about 26 m. At about 50 km/h (14 m/s) that takes about 2 s. So:

> intergreen (Long Street → each Riebeek Street group) = amber + clearance = 4 s + 2 s = **6 s**

1. Enter 6 for Long Street to each Riebeek Street group.

![Intergreens of 6 s from Long Street to the Riebeek Street groups.](video:03-intersections/conf3@0.95 "crop:307,40,1613,753")

## Sequence and plans

- The **Sequence** tab lists which stage may follow which. By default any move is permitted. Restrict it to match the controller, for instance if stage 2 may only follow stage 1.
- The **Plans** tab shows the fixed-time plan as a timing bar: each stage's green, and the interstage between stages, which comes from the intergreens. Its greens are still the import's first guess; chapter 5 builds a proper baseline plan.

![The fixed-time plan as a timing bar.](video:03-intersections/plans@0.8 "crop:307,40,1613,753")

## Marking it reviewed

1. On the **General** tab, tick that you have reviewed the intersection against the field, and click **Save to draft**. The Studio checks the whole design again. The intersection is marked verified, and the interstages in the plan are recalculated from the new intergreens.
2. As with road edits, the change is in a draft: publish it from the network editor.

<div class="check" markdown>
- Every group has a name that says what it controls.
- Every separately signalled movement (arrows, pedestrian phases) has its own group.
- The conflict matrix matches the junction, and intergreens reflect the clearing distances.
- Stages and the permitted sequence match the controller.
- Every signal in the study area is marked reviewed, and the draft is published.
</div>

# 4. Detectors

A controller only knows what its detectors tell it. In the simulation, detectors measure exactly where you put them. If they are in the wrong place, or there are more of them than on the street, an actuated or adaptive strategy will look better, or worse, than it ever could in reality.

## What each strategy needs

| Strategy | Uses detectors for |
|---|---|
| Fixed time | Nothing: it ignores detectors. |
| Vehicle-actuated | Calling stages that have waiting traffic, and extending a green while vehicles keep arriving. |
| SCATS-style and SCOOT-style | Judging how busy each stage is, from the stop-line detectors' occupancy during green. |
| Max-pressure | Comparing the waiting traffic on each approach. |

<div class="why" markdown>
If you are modelling an **existing controller**, give the model the detectors that are actually on site, where they actually are: take them from the controller's configuration or a site survey. If you are testing a **new algorithm**, place what it needs, but record it, because the result depends on it.
</div>

## What the import placed

From zoom 17 the detectors are drawn on the map: blue marks a stop-line detector, purple an advance loop. Hover over one to see its name. The import placed a 20 m stop-line zone on every approach lane, and an advance loop 40 m back where the lane is long enough. At Riebeek Street and Long Street, the Riebeek Street approach from the north-west is only 22 m long, so it has stop-line zones only.

![Detectors on the map at zoom 17: stop-line zones in blue, advance loops in purple.](video:04-detectors/map2@0.6)

## Detector types

Open the intersection and go to the **Detectors** tab. Each detector has a type and a purpose.

| Type | Measures |
|---|---|
| E1 (loop) | Vehicles passing a point: counts and presence. |
| E2 (lane area) | A length of lane: occupancy and the queue along it. |
| E3 (entry–exit) | Between an entry and an exit point. |
| Push button | Pedestrian demand. |

![The Detectors tab of the intersection editor.](video:04-detectors/types@0.8 "crop:307,40,1613,753")

## Moving, removing and adding detectors

**Moving.** Change the detector's position. Positions are measured **from the start of the lane**, not back from the stop line. The Long Street lane here is about 58 m long, so the advance loop at 17.6 m is 40 m before the stop line. If the survey finds the loops 45 m back, enter 12.6.

**Removing.** If a detector the import created does not exist on the street (here, the advance loop in Long Street's kerb lane), delete it.

**Adding.** Detectors are not only for control. A count detector just past the junction gives you counts to compare with the field when you calibrate demand.

1. Click **Add detector**.
2. Give it an ID and a name, keep it an E1 loop, and set its purpose to *exit*.
3. Put it on the first lane of Long Street beyond the junction, 15 m along. On the street you would put one in every lane.

![Adding an exit detector beyond the junction.](video:04-detectors/add2@0.9 "crop:307,40,1613,753")

## Which detectors extend a green

One more setting matters a great deal for actuated control: which detectors extend each stage's green. If none are chosen, **every** detector of the stage extends it, including the 20 m stop-line zones.

<div class="why" markdown>
A vehicle takes over a second to cross a 20 m zone, and that time is added to every gap, so the green runs on longer than the gap you set. Real controllers usually extend on loops.
</div>

1. For the Long Street stage, tick its two advance loops as extension detectors.
2. Set a 3 s gap.
3. Where an approach has no loops, like Riebeek Street from the north-west, its stop-line zones are all there is.

![Choosing extension detectors and the gap time for a stage.](video:04-detectors/ext2@0.9 "crop:307,40,1613,753")

<div class="note" markdown>
A movement that no detector covers cannot call its stage. Traffic Studio's built-in strategies treat a stage with undetected traffic as always waiting (on *recall*), and give it at least its plan green. If you write your own algorithm (chapter 9), do the same, or that traffic is never served.
</div>

## Saving and publishing

Save to the draft. The Studio checks that every detector fits on its lane, and that every stage refers to detectors that exist. Then publish from the network editor, and check the map: the advance loops have moved back, the kerb-lane loop is gone, and the new exit detector is just past the junction.

<div class="check" markdown>
- Detectors match the site (or, for a new algorithm, what it needs, recorded).
- Detectors that do not exist on the street are removed.
- Count detectors are in place where you will want counts.
- Each stage's extension detectors and gap are set.
- Repeat for every intersection, then publish.
</div>

# 5. Scenarios and a baseline fixed-time plan

Before you try any clever control, you need two things: a scenario that says exactly what you are simulating, and a sensible fixed-time baseline.

<div class="why" markdown>
Every other strategy will be judged against the baseline. If the baseline is poor, everything else looks better than it really is.
</div>

## The scenario

A scenario ties together everything a run depends on. Open it with **Simulate ▸ Scenario editor**.

| Tab | Holds |
|---|---|
| General | Name, description, tags, the time window, the day type, and what control adapters may observe. |
| Control | The default controller, per-intersection assignments, and synchronization (chapter 7). |
| Variants | Alternative control settings, compared in batches (chapter 7). |
| Incidents | Planned incidents (chapter 8). |
| Demand | The traffic: generated demand, entries, routes, scaling and calibration. |
| Timing & simulation | Signal timing defaults (amber, minimum green, pedestrian times), the random seed, step length, teleport time and emissions. |

![The scenario editor's General tab, with the time window.](video:05-baseline/sc2@0.8 "crop:307,40,1613,753")

1. On **General**, check the time window. The Cape Town scenario measures one hour from 07:00, after 15 minutes of warm-up. The network starts empty, so the warm-up lets it fill with traffic before anything is measured.
2. Give the scenario a name that says what it is for (here *AM peak baseline*), and tag it.
3. On **Demand**, note where the traffic came from. The import generated it from road classes and land use, and scaled it down until it ran without gridlock. It is plausible, but not yet based on counts.
4. On **Timing & simulation**, note the **seed**.
5. On **Control**, the controller is fixed time everywhere, which is what the baseline needs.
6. Click **Save**. Each save is a new **revision**, and every run records the revision it used, so old results stay reproducible.

<div class="why" markdown>
Drivers in the simulation behave a little randomly, so a single run is one possible morning. Comparisons use several seeds, and the same seeds for every option (chapter 7). Until the demand is calibrated against counts, treat results as comparisons between strategies, not as forecasts.
</div>

## A common cycle

What the import produced is a first guess: each intersection runs its own cycle of about 90 s, with no coordination. In a grid like this one, two things matter most:

- **A common cycle.** Neighbouring signals should share one, or they drift in and out of step.
- **Short blocks.** At about 130 m, a long red builds a queue that reaches back into the junction behind it.

Find the best common cycle with the optimizer:

1. Choose **Simulate ▸ Optimize signal timing**.
2. Choose the scenario, all controllable intersections, and the cycle lengths to try: 50, 60, 70, 80 and 90 s. Each plan is rescaled to the cycle, keeping its green proportions and minimum greens.
3. Use seeds 1–3 and rank by **mean delay per trip**.
4. Click **Start**. Every combination runs as a batch with the same three seeds, so the differences come from the timing, not from chance.

![The optimizer: cycle lengths to try, seeds and the ranking measure.](video:05-baseline/opt2@0.9 "crop:307,40,1613,753")

The results are ranked, with a 95% confidence interval and the change from the current plans. A star marks a statistically significant difference. For Cape Town, a **60 s cycle** comes out best and roughly halves the mean delay: shorter cycles lose too much time to interstages, and longer ones build queues that block the junctions behind them. Click **Apply to draft** on the best row.

![Optimizer results: the 60 s cycle comes out best.](video:05-baseline/opt5@0.5 "crop:307,40,1613,753")

## A green wave

With a common cycle you can coordinate. Strand Street is a main route across the centre, with eight signals in a row, so give it a green wave.

1. In the network editor, click **New corridor**, then click its intersections in order: from Buitengracht Street to Castle Street, eight signals in about 900 m.
2. Open **Analyze ▸ Corridors**. The green-wave view draws each intersection's green for traffic along the street over three cycles, and the widest band of departures that can drive the whole street on green at the design speed. Strand Street is one-way here, so only one direction has a band.
3. With the imported offsets there is no band at all: a car at 50 km/h meets a red somewhere along the street in every cycle. Click **Optimize offsets**.
4. Now there is a band of almost 10 s in every 60. Apply the offsets to the draft.

![The green-wave view after optimizing the offsets: a band through all eight signals.](video:05-baseline/gw5@0.5)

<div class="why" markdown>
The band is narrow because the cross streets need their share of the cycle too. A platoon that leaves Buitengracht Street inside it can drive the length of Strand Street on green.
</div>

Publish the draft from the network editor. The baseline now has a common 60 s cycle and a green wave along Strand Street.

<div class="note" markdown>
Is that the best possible plan? No: you swept one cycle for the whole area and coordinated one street. It is a fair, defensible reference, built with the method an engineer would use, and that is what a baseline needs to be.
</div>

<div class="check" markdown>
- The scenario has a name, tags and a time window with warm-up.
- The baseline has a common cycle chosen by a sweep over several seeds.
- The main corridor is coordinated.
- The draft is published.
</div>

# 6. Running a simulation and reading the results

## Starting a run

1. In the toolbar, choose the scenario (*AM peak baseline*) and a speed, say **10×** real time.
2. Click **Start**.

![The toolbar: scenario, speed and Start.](video:06-running/start1@0.9)

The **status bar** shows the simulated time, the speed actually achieved, and whether the run is still warming up; then the vehicles running, entered, arrived and waiting; then teleports, and the mean speed.

![The status bar.](video:06-running/status@0.8)

The run starts at 06:45 with an empty network. The first 15 minutes are warm-up, which fills the streets with traffic; nothing is measured until 07:00.

## Watching, pausing and stepping

- From zoom 15 you see the vehicles, coloured by type; from zoom 17, the signal heads at each stop line.
- Press **Space**, or click **Pause**, to freeze the run. Click a vehicle to see its type, speed and state.
- **Step** advances one control interval at a time, so you can follow a stage change second by second. Click an intersection to watch its live stage and the colour of each signal.
- **Simulate ▸ Jump to time** fast-forwards to a time of day without drawing, then pauses.
- There is no need to watch a whole hour: set the speed to **Max** and resume.

![Stepping the run, with an intersection's live stage.](video:06-running/step@0.9)

## The run summary

When a run ends, its summary opens below. Everything is measured over the measurement period only (07:00–08:00). For the Cape Town baseline, seed 1: about a thousand trips completed, each delayed by a little over two minutes on average.

Read the **data-quality** lines before the averages:

- **Teleports** are vehicles that SUMO removed because they were stuck, usually in gridlock. Teleports make delay look smaller than it really is. Here there are none.
- **Vehicles waiting to enter** at the end: here about a hundred. Their delay happens outside the model, so it is not in the averages.

![The run summary, with its note on vehicles still waiting to enter.](video:06-running/sum3@0.8)

<div class="why" markdown>
A strategy that lets more traffic into the network can look worse per trip while serving more people. Always compare trips completed and vehicles left waiting, as well as delay.
</div>

## The results explorer

Open **Analyze ▸ Results explorer**.

- **The chart** shows the whole network over time (delay, for example), with the start of measurement marked. Use the buttons to switch measures.
- **Intersections**: every intersection with its level of service (A to F), delay per vehicle, throughput, cycle failures and longest queue. For Cape Town, most of the centre runs at A or B; the worst is Darling Street at Parliament Street, at C. Click a row and the chart switches to that intersection alone, and the map moves to it. Cycle failures are cycles in which the green did not clear the queue.
- **Approaches**: every approach, with these measures:

| Column | Meaning |
|---|---|
| DoS | Degree of saturation: the share of capacity used. |
| Green use | How much of the green was used by traffic. |
| On green · PR | The share of arrivals on green, and the platoon ratio: how well coordination works. |
| Max queue (spillback) | The longest queue; *spillback* marks a queue that reached the junction behind it. |

![The approaches table, column by column.](video:06-running/res4@0.15 "crop:307,40,1613,753")

Each table exports to CSV, and there is a PDF report of the run.

## How far to trust the numbers

- **They are one random morning.** A second seed will differ a little, so compare strategies over several seeds (chapter 7).
- **The demand is not yet calibrated.** Read the results as comparisons, not forecasts.
- **Runs are reproducible.** The same scenario revision and seed always give the same result, and the run manifest records everything needed to repeat it.

<div class="check" markdown>
- You can start, pause, step and fast-forward a run.
- You read the data-quality lines (teleports, vehicles waiting) before the averages.
- You can find where the delay is with the results explorer.
</div>

# 7. Changing the control strategy and comparing results

Would a different control strategy do better than the baseline? Answering that fairly takes more than one run: you set up the strategies, run them all over several seeds, and compare them properly.

## The built-in strategies

Control is part of the scenario. Open **Simulate ▸ Scenario editor** and the **Control** tab. The **default controller** applies to every intersection; below it, you can give individual intersections a different controller, for example to try a strategy along one corridor only.

| Controller | How it works |
|---|---|
| `fixed_time` | Runs the timing plans and schedules. |
| `actuated` | Vehicle-actuated: extends each green while vehicles keep arriving, and skips stages nobody is waiting for (a MOVA-style approximation). |
| `max_pressure` | Serves whichever stage has the most traffic waiting, with a maximum green and a maximum wait so that no approach starves (a common research baseline). |
| `ds_split` | Measures how fully each green is used (degree of saturation) and adjusts splits and cycle every cycle (a SCATS-style approximation). |
| `cyclic_optimizer` | Makes small, frequent changes to splits, cycle and offsets (a SCOOT-style approximation). |
| `sumo_actuated`, `sumo_delay_based` | SUMO's own actuated and delay-based logic, without the Studio's controller. |

![The Control tab, with the description of the built-in strategies.](video:07-strategies/ctl3@0.9 "crop:307,40,1613,753")

<div class="note" markdown>
The SCATS-, SCOOT- and MOVA-style strategies are open approximations of the published principles, for comparison studies. They are not the commercial products.
</div>

All of them depend on the detectors you checked in chapter 4. A stage whose traffic has no detector is put on *recall*: it is always served, with at least its plan green, because the controller cannot see whether anyone is waiting.

## Variants

Do not change the baseline itself. Instead, add each strategy as a **variant**: the same scenario, with different control.

1. Open the **Variants** tab and click **Add variant** four times.
2. Name them *Actuated*, *Max-pressure*, *SCATS-style* and *SCOOT-style*, and choose each one's controller.
3. Click **Save**. The baseline's own control is still fixed time; the variants are only used when you run a batch.

![Four variants, each with its controller.](video:07-strategies/var2@0.95 "crop:307,40,1613,753")

## Running a batch

1. Open **Simulate ▸ Run batch**.
2. Enter seeds **1-5**.
3. Keep the scenario's own control and all four variants ticked.
4. Name the batch and click **Queue batch**: five strategies times five seeds is 25 runs. They run headless, as fast as the machine allows, several at a time; the batch shows its progress and an estimate of the time left.

![The batch form: scenario, seeds, control variants and name.](video:07-strategies/b3@0.8 "crop:307,40,1613,753")

<div class="why" markdown>
Each seed is one possible morning, and two mornings differ a little even with the same signals. With five seeds you can see how large that spread is, and whether a difference between strategies is bigger than it. Every variant runs with the **same** seeds, so each strategy faces exactly the same five mornings. These *common random numbers* make the comparison much sharper.
</div>

## Reading the comparison

When the batch finishes, click **Compare**.

- Each **column** is a strategy, and each value is the **mean over the seeds ± a 95% confidence interval**.
- Under it is the **change from the baseline** in the first column. A **star** means the difference is statistically significant (Welch's t-test, p < 0.05); **n.s.** means it is not.
- **Notes above the table come first.** They flag a group whose averages flatter it: one that teleported vehicles, or that completed noticeably fewer trips than the best-served group and left vehicles waiting to enter. That traffic is missing from its averages.

![The comparison: notes above the table, and each strategy's mean ± 95% confidence interval.](video:07-strategies/c3@0.6 "crop:307,40,1613,753")

For the Cape Town morning, over seeds 1–5:

| Strategy | Mean delay per trip | Change | Trips completed | Waiting to enter at the end |
|---|---|---|---|---|
| Fixed time (baseline) | 141 s | — | 1,005 | 107 |
| Actuated | 55 s | −61% | 1,077 | 0 |
| Max-pressure | 46 s | −67% | 1,079 | 0 |
| SCATS-style | 151 s | +7% | 1,006 | 82 |
| SCOOT-style | 131 s | −7% | 959 | 99 |

How to read it:

- **Actuated control and max-pressure** cut delay by about two thirds, *and* complete more trips, leaving nobody waiting. This morning many approaches are lightly used; a fixed-time plan gives every stage its green every cycle whether anyone is waiting or not, while the responsive strategies skip those stages and give the time to traffic that is actually there.
- **SCATS-style and SCOOT-style** are close to the baseline. SCOOT-style's 7% less delay comes with 5% fewer trips completed, so part of that gain is traffic it did not let in. Both still run every stage in every cycle and adapt slowly, so a well-tuned fixed-time plan is hard for them to beat. That is why chapter 5 built a good baseline.
- **Emissions** rows appear only when the scenario records emissions (Timing & simulation tab); the runs are slower.

Below the table, the network delay over time (one line per strategy) and the distribution of trip times show where the differences come from.

## The difference map

1. Tick **Difference map**, and choose a strategy (here max-pressure).
2. Click **◧ Map** to show the map beside the comparison, and turn off the **Intersections** layer so the markers do not hide the links.
3. Each link is coloured by its change in travel time from the baseline: **green is faster, red is slower**.

![The difference map for max-pressure: green links are faster, red ones slower.](video:07-strategies/d2@0.4)

Most changes are green, but some links are red: max-pressure is not better everywhere. Those are the places to look at in the results explorer before you trust the headline number.

**Save comparison** keeps it under a name, and **PDF report** exports it.

<div class="note" markdown>
Before you announce a winner, remember what these numbers are: five mornings with uncalibrated demand. They rank the strategies for this network rather than forecast real savings. And they are one level of traffic: run the batch again with heavier demand to see whether the ranking holds when the streets are full.
</div>

<div class="check" markdown>
- Strategies are variants of the baseline, not edits to it.
- Every variant runs over the same seeds.
- You read the notes and confidence intervals before the headline numbers.
</div>

# 8. Incidents

So far every morning has gone to plan. Real networks have crashes, roadworks and failed signals, and how a control strategy copes with them matters as much as how it does on a normal day.

## Incident types

| Type | Effect |
|---|---|
| Lane closure, road closure | Closes lanes or a whole road. |
| Speed restriction / roadworks | Lowers the speed limit, optionally with a lane closed. |
| Accident, stalled vehicle | Blocks lanes with stopped vehicles; an accident also slows the rest of the road (drivers slow down to look). |
| Signal failure | Dark or flashing signals at an intersection. |
| Detector fault, communications failure | Detectors stuck on or off, noisy or biased; a controller that loses contact. |
| Demand surge | Extra traffic between two roads (for example after an event). |
| Weather | Slower speeds and longer headways everywhere. |
| Emergency vehicle | An emergency vehicle along a route, with priority requests. |

## Adding an incident during a run

1. Start the baseline at 10×. Rather than wait, use **Simulate ▸ Jump to time** and enter 07:35. The run fast-forwards without drawing and pauses there.
2. Zoom in on the road. Here: Roeland Street, the busiest road in the network, which carries about five hundred vehicles an hour in this direction on two lanes.
3. Right-click the road and choose **Accident**.
4. Enter the duration in minutes; **0** keeps it until the end of the run.
5. The crash appears on the map, and in the **Incidents** tab below, where you can clear it or extend it.
6. Resume (at 20× here) and watch the queue build behind the crash, as two lanes squeeze into one.

![Right-click a road during a run to add an incident there.](video:08-incidents/live3@0.49)

![The Studio asks for the incident's duration in minutes.](video:08-incidents/live3@0.97 "crop:307,40,1613,753")

![The queue behind the crash, and the incident in the Incidents tab.](video:08-incidents/live5@0.97)

## Keeping it as a scenario

A crash you add live is not lost when the run ends.

1. Let the run finish (speed **Max**).
2. Select the run in the list, and click **Save incident as scenario**. Give the new scenario a name.
3. The new scenario is **derived** from the baseline: it follows the baseline in everything except its incidents. Open it in the scenario editor, on the **Incidents** tab.

The crash is now **planned**: it starts 35 minutes after measurement begins (07:35) and lasts until the end. You can change its time and duration here. You can also plan incidents directly: choose a type and pick its place on the map, or start from the **template library**, which has common incidents ready (a crash blocking one lane for 45 minutes, for example).

![The planned incident in the derived scenario, with the controls for planning more.](video:08-incidents/plan2@0.8 "crop:307,40,1613,753")

## Measuring how each strategy copes

1. Open **Simulate ▸ Run batch** and choose the crash scenario. Its variants are inherited from the baseline.
2. Seeds **1-5**; keep fixed time, actuated and max-pressure (the two that did best in chapter 7): 15 runs.
3. Compare.

![The comparison with the crash: fixed time leaves vehicles waiting, which flatters its averages.](video:08-incidents/c3@0.8 "crop:307,40,1613,753")

| With the crash, seeds 1–5 | Mean delay per trip | Trips completed | Waiting to enter at the end |
|---|---|---|---|
| Fixed time | 132 s (141 s without) | 955 (1,005 without) | 176 |
| Actuated | 58 s (55 s without) | 1,073 | 0 |
| Max-pressure | 49 s (46 s without) | 1,075 | 0 |

<div class="why" markdown>
Under fixed time, the crash holds traffic back: about 175 vehicles are still waiting to enter at the end, and it completed about a tenth fewer trips. That traffic is missing from its averages, which is why its delay per trip looks, if anything, *lower* than without the crash. The **Waiting to enter at the end** row shows what really happened. Actuated control and max-pressure keep the traffic moving: they complete about as many trips as without the crash, leave nobody waiting, and their delay rises by only a few seconds, because they give the time the crash takes away to the approaches where the queues are.
</div>

The notes also say that one vehicle per run was teleported; with only one, the averages are hardly affected.

<div class="check" markdown>
- Explore incidents live; keep the ones worth studying as scenarios.
- Compare strategies on them over several seeds.
- Read trips completed and vehicles left waiting, as well as the averages.
</div>

# 9. Improving control algorithms

The built-in strategies are a starting point. To try your own ideas, whether a new rule of thumb or a learning controller, you write a **control adapter**: a small program that Traffic Studio consults every control interval of a run.

## The Control Adapter Protocol

Adapters speak the Control Adapter Protocol (CAP), over NATS. The full specification is in `docs/cap/README.md`, and its schema in `docs/cap/cap-v1.schema.json`.

| Message | Direction | When | Contents |
|---|---|---|---|
| `hello` / `welcome` | adapter → service | on connecting | The adapter's ID and version; the key in a header. |
| `heartbeat` | adapter → service | at the interval the service sets in `welcome` | Keeps the adapter marked as connected. |
| `describe` / `ready` | service → adapter | when a run starts | Each intersection's signal groups, stages (with effective minimum and maximum greens), permitted stage moves, plans, detectors, neighbours and timing. |
| `tick` / `commands` | service → adapter | every control interval | Each intersection's stage, signal aspects, detector counts, occupancy and presence, mode, faults, the result of the last command, and true measures for use as rewards. The adapter answers with commands. |
| `end` / `ready` | service → adapter | when the run finishes | |

| Command | Effect |
|---|---|
| `goto_stage` | Move to a stage as soon as the rules allow. Before minimum green it is *deferred*; a prohibited move is *rejected*. |
| `hold` | Stay in the current stage. At maximum green the stage advances anyway, and that counts as an intervention. |
| `extend` | Add seconds to the current plan green, up to maximum green. |
| `set_plan` | Use a stored plan from the next cycle. |
| `release` | Hand back to the local plan. |

<div class="why" markdown>
Every command passes the **safety supervisor**, which enforces minimum and maximum greens, intergreens and the permitted stage moves. An adapter chooses stages; it can never produce an unsafe signal sequence. That is what makes it safe to try any idea, including a learning controller's random exploration.
</div>

## Registering the adapter

1. Open **Control ▸ Control adapters** (needs the *admin* permission).
2. Enter an ID (lowercase letters, digits and underscores, here `most_waiting`), a name and a description, and click **Register**.
3. The Studio shows the adapter's **key once**: keep it like a password.

In production, the adapter connects through the platform's message bus with its own account, which you set up from the block shown at registration. On a development machine, the harness can run its own message server (`TRAFFIC_DEV_NATS`), and the panel shows how to reach it.

![The adapter's key, its production account block, and the development connection details.](video:09-algorithms/reg2@0.8 "crop:307,40,1613,753")

## Writing the adapter

The idea is simple: **serve the stage with the most traffic waiting**. The Python SDK (`sdk/python`, standard library only) does the protocol; you write an *episode* class with a `tick` method. The complete adapter is `docs/video/adapters/most_waiting.py`:

```python
--8<-- docs/video/adapters/most_waiting.py
```

How it works:

- **When a run starts**, it reads each intersection from the describe message and notes which detectors see the traffic of each stage.
- A stage with traffic that **no detector covers** is treated as always waiting. Without that rule it would never be served (the built-in strategies follow the same rule).
- **Every tick**, it counts what each stage's detectors see. After minimum green, an intersection keeps its stage while traffic keeps coming, then moves to the stage with the most waiting.
- To be fair to light approaches, a stage that has waited **90 seconds** goes next.

## Running it

Start the adapter with its ID, its key and the message server's address:

```bash
PYTHONPATH=sdk/python CAP_ADAPTER_ID=most_waiting CAP_ADAPTER_KEY=... \
NATS_URL=nats://127.0.0.1:4223 NATS_USER=app:traffic_cap_dev NATS_PASSWORD=dev \
python3 docs/video/adapters/most_waiting.py
```

The SDK's client says hello with the key, sends heartbeats, and calls your episode for every run. In the Studio, the adapter shows as connected, with its version, latency and missed deadlines.

![The adapter connected.](video:09-algorithms/con1@0.9 "crop:307,40,1613,753")

## Testing it against the baseline

1. Add it as a variant of the baseline (**Variants ▸ Add variant**), with the adapter as its controller, and save.
2. Run a batch over seeds 1–5 with fixed time, your adapter and max-pressure, the best of the built-in strategies.
3. Compare.

![Your adapter against fixed time and max-pressure.](video:09-algorithms/c1@0.8 "crop:307,40,1613,753")

| Seeds 1–5 | Mean delay per trip | Change | Trips completed | Waiting to enter at the end |
|---|---|---|---|---|
| Fixed time (baseline) | 141 s | — | 1,005 | 107 |
| Max-pressure | 46 s | −67% | 1,079 | 0 |
| Most waiting first (your adapter) | 77 s | −46% | 1,066 | 0 |

The first version cuts delay per trip from about 141 s to 77 s, completes more trips and leaves nobody waiting: a real improvement on the baseline. But max-pressure is still clearly better. That is the honest answer a fair comparison gives, and the starting point for the next version: tune the 90-second rule, weigh queues rather than counting vehicles, or coordinate with the neighbours (the describe message lists them, with their distance and free-flow travel time).

## Synchronization and deadlines

- **Lockstep** (the default): the simulation waits each control interval for every adapter's reply, up to a deadline (2 s by default). Runs are deterministic: the same scenario, seed and adapter logic give the same results.
- **Real time**: ticks do not block the simulation, and a reply applies at the next step.
- If an adapter misses its deadline three times in a row, its intersections fall back to their plans and the run logs it; when it answers in time again, control returns.

## Replaying a run

Every run with an adapter records its exchange as `outputs/cap-<id>.jsonl.gz` in the run's folder. Replaying the recording feeds the same describe and ticks to your code without the service, and reports the ticks where your commands differ:

```bash
PYTHONPATH=sdk/python python3 docs/video/adapters/most_waiting.py \
    --replay cap-most_waiting.jsonl.gz
3600 ticks replayed; 0 differ from the recording
```

Replay matches only while the commands stay the same: after the first difference, the recorded ticks no longer reflect your decisions. Use it as a regression test and for debugging, not for evaluation.

## Learning controllers

For reinforcement learning, the SDK includes a Gymnasium environment (install with `pip install ./sdk/python[gym]`):

```python
from traffic_studio import Studio
from traffic_studio.gym import TrafficSignalEnv

env = TrafficSignalEnv(Studio(base, token), scenario_id, adapter_id="rl", adapter_key=key,
                       nats_url=url, nats_user=user, nats_password=password, reward="queue")
obs, info = env.reset()                                   # starts a headless lockstep run
obs, reward, done, truncated, info = env.step(action)    # a stage per intersection
```

`reset` starts a headless lockstep run of the scenario with the adapter controlling every intersection (or `intersections=[...]`), with a 60-second tick deadline so learning updates do not cause fallbacks. Observations are the stage, the time in stage, a transition flag, and detector occupancy and counts; actions are stage indexes; rewards are minus the stopped vehicles (`queue`), minus the waiting time (`waiting`), or the throughput. The supervisor enforces all safety rules, so any action is safe.

Whatever you build, test it the same way: register it, add it as a variant, and compare it with the baseline and the built-in strategies over several seeds, reading the notes before the averages.

<div class="check" markdown>
- The adapter treats undetected traffic as waiting, and cannot starve an approach.
- It answers within the deadline (no missed deadlines in the Adapters panel).
- It is compared with the baseline and the best built-in strategy over the same seeds.
</div>

# Glossary

<dl markdown>
<dt>Baseline</dt><dd>The reference scenario every other option is compared with; here, a coordinated fixed-time plan.</dd>
<dt>Batch</dt><dd>A set of runs of one scenario: every chosen variant over every chosen seed, run headless.</dd>
<dt>CAP</dt><dd>Control Adapter Protocol: how an external control algorithm talks to Traffic Studio.</dd>
<dt>Common random numbers</dt><dd>Running every option with the same seeds, so that differences come from the options rather than from chance.</dd>
<dt>Confidence interval (95%)</dt><dd>The range around a mean, over seeds, that would contain the true mean in 95% of repeated experiments.</dd>
<dt>Conflict matrix</dt><dd>Which signal groups conflict (their movements cross or merge), worked out from the geometry; it also holds the intergreens.</dd>
<dt>Cycle failure</dt><dd>A cycle in which the green did not clear the queue.</dd>
<dt>Degree of saturation (DoS)</dt><dd>The share of an approach's capacity that is used.</dd>
<dt>Derived scenario</dt><dd>A scenario that follows its parent in everything except the sections it overrides.</dd>
<dt>Draft version</dt><dd>Edits to a network that are applied and checked but not yet published; scenarios keep using the published version.</dd>
<dt>Intergreen</dt><dd>The time between one signal group's green ending and a conflicting group's green starting.</dd>
<dt>Interstage</dt><dd>The time between two stages, from the intergreens of the groups that change.</dd>
<dt>Lockstep</dt><dd>Synchronization in which the simulation waits for every adapter's reply each control interval; runs are deterministic.</dd>
<dt>Movement</dt><dd>One path through a junction, from an incoming lane to an outgoing lane.</dd>
<dt>Plan</dt><dd>How long each stage runs, in what order, with the cycle length and offset.</dd>
<dt>Recall</dt><dd>Serving a stage every cycle whatever the detectors say, used where traffic is not detected.</dd>
<dt>Revision</dt><dd>A saved state of a scenario; every run records the revision it used.</dd>
<dt>Seed</dt><dd>The random-number seed of a run; each seed is one possible morning.</dd>
<dt>Signal group</dt><dd>A set of movements that always show the same light.</dd>
<dt>Stage</dt><dd>A set of signal groups that run green together.</dd>
<dt>Supervisor</dt><dd>The safety layer that checks every control command against minimum and maximum greens, intergreens and permitted stage moves.</dd>
<dt>Teleport</dt><dd>A vehicle removed by SUMO because it was stuck; teleports make delays look smaller than they are.</dd>
<dt>Variant</dt><dd>The same scenario with different control settings, compared in a batch.</dd>
<dt>Warm-up</dt><dd>The period before measurement starts, which fills the empty network with traffic.</dd>
</dl>
