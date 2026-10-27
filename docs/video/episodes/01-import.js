// Episode 1: choosing and importing an area (Cape Town CBD).
// Narration is paced step by step: each step's `say` is spoken while its
// `do` runs (or before it, with `after: true`). See ../README.md.
'use strict';

const NAME = 'Cape Town CBD';
const CENTRE = [-33.92255, 18.42205];
// A rectangle someone might draw first: it cuts the grid diagonally.
const RECT = [[-33.9150, 18.4105], [-33.9295, 18.4335]];
// The study area, aligned with the CBD grid (about 42° from north), with
// each edge mid-block just outside the boundary streets.
const WEST = [-33.923568, 18.412951], NORTH = [-33.914906, 18.422429], EAST = [-33.921529, 18.431143], SOUTH = [-33.930191, 18.421665];
const STRAND_LONG = [-33.92057, 18.42121];

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;

module.exports = {
  id: '01-import',
  title: 'Choosing and importing an area',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    // Start from a clean list: remove earlier imports of this tutorial network.
    await t.eval(async (w, name) => {
      for (const n of w.networks.filter(n => n.name.startsWith(name))) await w.api.call('delete_network', { id: n.id });
      await w.refreshNetworks();
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.935, 18.46], 12, { animate: false });
    }, NAME);
    await t.card(card('Traffic Studio tutorials · Episode 1', 'Choosing and importing an area', '<p>Cape Town CBD: from an empty map to a working simulation network</p>'));
  },

  steps: [
    { id: 'intro', say: 'Welcome to the Traffic Studio tutorial series. Over these episodes, we will build a simulation of the Cape Town city centre from scratch. We will import the streets, check the lanes, intersections and detectors, set up a fixed-time baseline, and then compare other control strategies against it.' },
    { id: 'intro2', say: 'In this first episode, we choose the study area, import it, and read what the import tells us about the network.',
      async do(t) { await t.wait(2500); await t.hideCard(); } },

    { id: 'tour-menu', say: 'First, a quick tour. The menu bar along the top holds every command, and the light on the right shows whether the traffic service is connected.',
      async do(t) { const off = await t.highlight(t.$('.ts-menubar'), 'Menu bar', { pad: 2 }); await t.wait(3500); await off(); await t.highlight(t.$('.ts-svc'), 'Service status', { place: 'right' }); } },
    { id: 'tour-left', say: 'On the left are your networks, each with its scenarios and runs, and below them the map layers.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-left'), 'Networks and layers', { pad: 0, place: 'right' }); } },
    { id: 'tour-right', say: 'The inspector on the right shows the details of whatever you select: a network, an intersection, a road, or a vehicle.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-right'), 'Inspector', { pad: 0, place: 'right' }); } },
    { id: 'tour-bottom', say: 'And the panel at the bottom holds run events, incidents, import jobs, the health report, and run summaries.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-bottom'), 'Events, jobs, health and results', { pad: 0, place: 'above' }); } },

    { id: 'why1', say: 'Choosing the area is the first real engineering decision, so it is worth a moment\'s thought. The model can only reproduce queues that fit inside it. The boundary should enclose every intersection you care about, plus enough of each approach to hold its longest queue.',
      async do(t) { await t.clearHighlights(); await t.flyTo(CENTRE[0], CENTRE[1], 14.75, 4); } },
    { id: 'why2', say: 'Make it much larger than that, though, and every run takes longer, and there is more for you to check.' },
    { id: 'why3', say: 'The Cape Town CBD is a good example. Its core is a regular grid, about one point three by one point one kilometres, with more than fifty signalised intersections close together, and one-way streets such as Long and Loop. Notice that the grid is turned about forty degrees from north.' },

    { id: 'new', say: 'To start, choose File, then New network from map. The Studio switches to drawing mode, with the rectangle tool selected.',
      async do(t) { await t.menu('File', 'New network from map'); } },
    { id: 'rect', say: 'Dragging a rectangle is the quickest way to choose an area, and the toolbar shows its size as you draw.',
      async do(t) { await t.wait(800); await t.drag(RECT[0], RECT[1], 2600); } },
    { id: 'rect2', say: 'But look at the corners. A rectangle slices across the grid at an angle, cutting through blocks and intersections, and it pulls in freeway ramps on the Foreshore that we do not want to model.',
      async do(t) { await t.highlight(t.$('.ts-area-readout'), '', { soft: true }); await t.wait(2500); await t.clearHighlights(); await t.moveTo(RECT[0], 900); await t.wait(1200); await t.moveTo([-33.9168, 18.4300], 1400); } },

    { id: 'poly1', say: 'So switch to the polygon tool, and follow the grid instead. Place each corner just outside the boundary roads, so that the edges cross the side streets midway along the block.',
      async do(t) { await t.click(t.$('[data-act=tool-polygon]')); await t.wait(800); await t.click(WEST, { ms: 1200 }); } },
    { id: 'poly2', say: 'Here, the north-west edge runs just beyond Buitengracht Street,',
      async do(t) { await t.click(NORTH, { ms: 2200 }); } },
    { id: 'poly3', say: 'the north-east edge beyond Hans Strijdom Avenue, short of the freeways,',
      async do(t) { await t.click(EAST, { ms: 2200 }); } },
    { id: 'poly4', say: 'the south-east edge beyond Buitenkant Street, and the south-west edge beyond Roeland Street.',
      async do(t) { await t.click(SOUTH, { ms: 2200 }); await t.wait(400); await t.moveTo(WEST, 2000); } },
    { id: 'poly5', say: 'Cutting mid-block, rather than through an intersection, means that every signal we model keeps all of its approaches. Click the first point again to close the shape.',
      after: true,
      async do(t) { await t.click(WEST, { ms: 300 }); await t.wait(500); await t.moveTo([-33.9265, 18.4155], 900); } },
    { id: 'poly6', say: 'The area is now about one point four square kilometres. The handles on the corners let you adjust it before you import.',
      async do(t) { await t.highlight(t.$('.ts-area-readout'), '', { soft: true }); await t.wait(1800); await t.moveTo(NORTH, 1500); await t.wait(1200); await t.clearHighlights(); } },

    { id: 'name', say: 'In the Import tab, give the network a clear name. Other people will see it in their network list, and it also forms the name the network has in the real-time database, for dashboards.',
      async do(t) { await t.type(t.$('[name=ts-net-name]'), NAME); } },
    { id: 'side', say: 'Leave the driving side on Detect automatically. The Studio works it out from the country: here, South Africa, so left-hand traffic. This matters more than it might seem. It decides which side of the road vehicles keep to, which turns cross the oncoming traffic, and how lanes are connected at every junction.',
      async do(t) { await t.highlight(t.$('[name=ts-side]'), 'Driving side', { place: 'right' }); await t.moveTo(t.$('[name=ts-side]'), 900); } },

    { id: 'import', say: 'Now click Import. The Jobs tab lists each step as it runs.',
      async do(t) { await t.clearHighlights(); await t.click(t.$('[data-act=submit-import]')); await t.wait(1500); await t.moveTo([-33.9265, 18.4400], 900); } },
    { id: 'job1', say: 'First, the Studio downloads the streets from OpenStreetMap, through the Overpass service. Next, SUMO\'s netconvert tool turns them into a simulation network: lanes, junctions, and the connections between them.',
      async do(t) { await t.highlight(t.$('.ts-steps'), '', { soft: true, pad: 4 }); } },
    { id: 'job2', say: 'Then it converts each traffic signal into signal groups and stages that the Studio can control, and places detectors on every signalised approach.' },
    { id: 'job3', say: 'Finally, it generates a default morning-peak demand, runs short load tests in SUMO, checks the result, and saves everything along with a default scenario.',
      async do(t) {
        await t.wait(9000);
        await t.clearHighlights();
        await t.skipUntil(() => t.eval(w => ['completed', 'failed', 'cancelled'].includes(w.detail?.job?.state) && w.network?.status === 'ready'));
      } },

    { id: 'done1', say: 'Done. Each step leaves a short summary, and two of them stand out. Of fifty-five signals, fifty-three were converted. And the default traffic was scaled down to the highest level that ran without gridlock in the load tests, so the network starts out working, though not yet realistic.',
      async do(t) {
        await t.highlight(t.$('.ts-steps li:nth-child(4)'), '', { soft: true, pad: 3 }); await t.wait(5500);
        await t.highlight(t.$('.ts-steps li:nth-child(5)'), '', { soft: true, pad: 3 });
      } },
    { id: 'done2', say: 'The inspector sums up the network: its area, the driving side and how it was found, the roads and lane kilometres, signals, detectors, and the default demand. Note the reminder underneath. Signals, detectors and demand were generated automatically, and nobody has verified them yet.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-inspector'), '', { soft: true, pad: 0 }); } },

    { id: 'health1', say: 'That is what the Health tab is for. It lists everything the Studio thinks you should check.',
      async do(t) { await t.clearHighlights(); await t.click(t.$('[data-tab=health]')); } },
    { id: 'health2', say: 'Two signals were not converted, because the program generated for them has a single stage that never changes. SUMO runs them as they are, until we define their stages in the intersection editor.',
      async do(t) { await t.highlight(t.$('.ts-health li:nth-child(1)'), '', { soft: true, pad: 2 }); await t.wait(1500); await t.highlight(t.$('.ts-health li:nth-child(2)'), '', { soft: true, pad: 2 }); } },
    { id: 'health3', say: 'Most of the other warnings are about roads at the boundary, which lead out of the model and stop. They are expected wherever the edge cuts a street, because that is where vehicles enter and leave.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-health li:nth-child(4)'), '', { soft: true, pad: 2 }); await t.moveTo(t.$('.ts-health li:nth-child(4) [data-act=goto]'), 1200); } },
    { id: 'health4', say: 'Show takes you to each one on the map. A warning like this well inside the area is different: it usually means a missing turn or a wrong one-way street. We will deal with those in the next episode.',
      async do(t) { await t.clearHighlights(); await t.click(t.$('.ts-health li:nth-child(4) [data-act=goto]'), { ms: 300 }); } },

    { id: 'isect1', say: 'Finally, zoom in and click any intersection to see what was generated: its signal groups, its stages, and a fixed-time plan.',
      async do(t) {
        await t.flyTo(STRAND_LONG[0], STRAND_LONG[1], 16, 3);
        await t.click(STRAND_LONG, { ms: 1000 });
        await t.wait(800);
        if (!(await t.eval(w => w.selected?.kind === 'intersection'))) { await t.click(STRAND_LONG, { ms: 200 }); await t.wait(800); }
        if (!(await t.eval(w => w.selected?.kind === 'intersection'))) throw new Error('the intersection was not selected');
        await t.moveTo([STRAND_LONG[0] - 0.0012, STRAND_LONG[1] + 0.002], 900);
      } },
    { id: 'isect2', say: 'These are a first guess from the road layout, not the timings on the street. That is why the next three episodes check the lanes, the intersections and the detectors, before we trust any result.',
      async do(t) { await t.highlight(t.$('.ts-inspector'), '', { soft: true, pad: 0 }); } },

    { id: 'outro', say: 'So, in this episode we chose a study area that follows the grid, cut its boundary mid-block, imported it, and read the summary and the health report. Next time, we will check the lane layout street by street, and fix what OpenStreetMap got wrong.',
      async do(t) {
        await t.clearHighlights();
        await t.wait(4000);
        await t.card(card('Next · Episode 2', 'Fixing the road geometry', '<ul><li>Check lanes, turn pockets and one-way streets</li><li>Add and remove lanes in the network editor</li><li>Apply edits to a draft and publish</li></ul>'));
      },
      hold: 2500 },
  ],
};
