// Episode 5: the scenario, and a sensible fixed-time baseline. Starts from
// the network as episode 4 published it (version 4, no draft, no runs).
//
// The imported plans are first guesses: cycles of about 90 s and no
// coordination. A cycle sweep with the optimizer (tried while writing this
// episode: 40 to 120 s, three seeds) has its lowest mean delay at 60 s,
// roughly half the delay of the imported plans; delay rises again below
// 50 s and above 70 s. Strand Street then gets green-wave offsets.
'use strict';

const NAME = 'Cape Town CBD';
const SCENARIO = 'AM peak baseline';
const STRAND = ['Buitengracht Street / Strand Street', 'Strand Street / Bree Street', 'Strand Street / Loop Street', 'Strand Street / Long Street',
  'Strand Street / Burg Street', 'Strand Street / Adderley Street', 'Strand Street / Lower Plein Street', 'Strand Street / Castle Street'];
const BEST = 'C60 S+0 O+0';

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
const scTab = name => `.ts-work [data-act=sc-tab][data-id=${name}]`;
const junction = (t, name) => t.eval((w, n) => { const j = w.geometry.junctions.find(j => j.name === n); return j && [j.lat, j.lon]; }, name);
// Waits for a condition in the page, failing after three minutes so a
// broken step stops the build instead of hanging it.
const until = (t, fn, arg, deadline = Date.now() + 180000) => t.eval(fn, arg).then(ok => {
  if (ok) return true;
  if (Date.now() > deadline) throw new Error('Timed out waiting for: ' + fn.toString().slice(0, 120));
  return new Promise(r => setTimeout(r, 400)).then(() => until(t, fn, arg, deadline));
});

module.exports = {
  id: '05-baseline',
  title: 'Scenarios and a baseline fixed-time plan',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, name) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episodes 1 to 4 first.`;
      if (n.active_version !== 4) return `The network is at version ${n.active_version}, not 4: rebuild episodes 1 to 4.`;
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      for (const c of n.corridors || []) await w.api.call('delete_corridor', { network_id: n.id, id: c.id });
      // Remove earlier runs (the run list is capped, so repeat until empty).
      for (let k = 0; k < 20; k++) {
        await w.openNetwork(n.id);
        const runs = (w.detail.runs || []).filter(r => !['queued', 'starting', 'running', 'paused'].includes(r.state));
        if (!runs.length) break;
        for (const r of runs) await w.api.call('delete_run', { id: r.id }).catch(() => {});
      }
      await w.openNetwork(n.id);
      const sc = w.detail.scenarios[0];
      if (sc.name !== 'Default weekday morning') {
        await w.api.call('update_scenario', { id: sc.id, revision: sc.revision, changes: { name: 'Default weekday morning', tags: [] } });
        await w.openNetwork(n.id);
      }
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.92200, 18.42250], 15.25, { animate: false });
      return '';
    }, NAME);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 5', 'Scenarios and a baseline fixed-time plan', '<p>Setting up the experiment, and a fair reference to compare everything else against</p>'));
  },

  steps: [
    { id: 'intro', say: 'The network now matches the street. Before we try any clever control, we need two things: a scenario that says exactly what we are simulating, and a sensible fixed-time baseline. Every other strategy will be judged against that baseline, so if it is poor, everything else looks better than it really is.' },

    { id: 'sc1', say: 'A scenario ties together everything a run depends on. Open it from the Simulate menu, Scenario editor.',
      async do(t) { await t.wait(2000); await t.hideCard(); await t.menu('Simulate', 'Scenario editor'); await t.$(scTab('general')).waitFor(); } },
    { id: 'sc2', say: 'The General tab has the time window. This one measures one hour from seven in the morning, after fifteen minutes of warm-up. The network starts empty, so the warm-up lets it fill with traffic before anything is measured.',
      async do(t) { await t.highlight(t.$('.ts-work .ts-tabpane dl'), 'Time window', { place: 'right', pad: 4 }); } },
    { id: 'sc3', say: 'Give the scenario a name that says what it is for, and tag it. This one will be our baseline.',
      async do(t) {
        await t.clearHighlights();
        await t.type(t.$('.ts-work [data-bind="name"]'), SCENARIO);
        await t.type(t.$('.ts-work [data-bind-tags="tags"]'), 'baseline, AM peak');
        await t.click(t.$('.ts-work .ts-tabpane .ts-subh'), { ms: 400 });
      } },
    { id: 'sc4', say: 'The Demand tab holds the traffic. The import generated it from road classes and land use, and scaled it down until it ran without gridlock. It is plausible, but not yet based on counts, so treat results as comparisons between strategies, not as forecasts, until we calibrate it.',
      async do(t) { await t.click(t.$(scTab('demand'))); await t.wait(800); await t.highlight(t.$('.ts-work .ts-tabpane form'), 'Regenerate demand', { place: 'above', pad: 3 }); } },
    { id: 'sc5', say: 'Timing and simulation has the signal timing defaults, such as amber and minimum green, and the random seed. Drivers in the simulation behave a little randomly, so a single run is one possible morning. Comparisons use several seeds, and the same seeds for every option.',
      async do(t) { await t.clearHighlights(); await t.click(t.$(scTab('timing'))); await t.wait(800); await t.highlight(t.$('.ts-work [data-bind="sim.seed"]'), 'Seed', { place: 'right' }); } },
    { id: 'sc6', say: 'Control is fixed time everywhere, which is what we want for the baseline. Save it. Each save is a new revision, and every run records the revision it used, so old results stay reproducible.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$(scTab('control')));
        await t.wait(1500);
        await t.click(t.$('[data-act=sc-save]'));
        await until(t, w => w.work?.view?.name === 'AM peak baseline');
        await t.wait(800);
        await t.click(t.$('[data-act=w-close]'));
      } },

    { id: 'plan1', say: 'Now the baseline plan. What the import produced is a first guess: each intersection runs its own cycle of about ninety seconds, with no coordination between them.' },
    { id: 'plan2', say: 'In a grid like this one, two things matter most. First, neighbouring signals should share a common cycle, or they drift in and out of step. Second, the blocks are short, about a hundred and thirty metres, so a long red builds a queue that reaches back into the junction behind it.' },
    { id: 'opt1', say: 'So let us find the best common cycle with the optimizer: Simulate, Optimize signal timing.',
      async do(t) { await t.menu('Simulate', 'Optimize signal timing'); await t.$('.ts-work [name=cycles]').waitFor(); } },
    { id: 'opt2', say: 'Choose the scenario, all controllable intersections, and the cycle lengths to try: fifty, sixty, seventy, eighty and ninety seconds. Each plan is rescaled to the cycle, keeping its green proportions and minimum greens. Use three seeds, and rank by mean delay per trip.',
      async do(t) {
        await t.type(t.$('.ts-work [name=cycles]'), '50, 60, 70, 80, 90', { delay: 60 });
        await t.type(t.$('.ts-work [name=seeds]'), '1-3');
        await t.highlight(t.$('.ts-work [name=measure]'), 'Rank by', { place: 'right' });
      } },
    { id: 'opt3', say: 'Start the optimizer. Every combination runs as a batch with the same three seeds, so the differences come from the timing, not from chance.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=opt-start]'));
        await t.$('.ts-work .ts-progress').waitFor();
        await t.wait(4000);
        await t.skipUntil(() => t.eval(w => w.work?.result?.batch?.state === 'completed'));
        await t.wait(800);
      } },
    { id: 'opt4', say: 'The results are ranked, with a ninety-five percent confidence interval, and the change from the current plans. A star means the difference is statistically significant.',
      async do(t) {
        const best = await t.eval(w => w.work.result.rows[0].variant);
        if (best !== 'C60 S+0 O+0') throw new Error(`The best variant is ${best}, not a 60 s cycle: update the narration.`);
        await t.highlight(t.$('.ts-work table.wide'), '', { soft: true, pad: 3 });
      } },
    { id: 'opt5', say: 'A sixty-second cycle comes out best, and roughly halves the mean delay. Shorter cycles lose too much time to interstages, and longer ones build queues that block the junctions behind them. Apply it to the draft.',
      async do(t) {
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work tr.sel'), '', { soft: true, pad: 2 });
        await t.wait(4000);
        await t.click(t.$(`.ts-work [data-act=opt-apply][data-id="${BEST}"]`));
        await until(t, w => !!w.network?.draft_version);
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
      } },

    { id: 'gw1', say: 'With a common cycle, we can coordinate. Strand Street is a main route across the centre, with eight signals in a row, so we give it a green wave. First, make it a corridor: in the network editor, click New corridor, then click its intersections in order.',
      async do(t) {
        await t.menu('File', 'Network editor');
        await t.click(t.$('[data-act=ne-cor-new]'));
        await t.wait(600);
        const panel = await t.eval(w => w.shadowRoot.querySelector('.ts-work').getBoundingClientRect().width);
        await t.flyToBounds([[-33.91889, 18.41897], [-33.92426, 18.42638]], 2, panel);
      } },
    { id: 'gw2', say: 'From Buitengracht Street, down to Castle Street: eight signals in about nine hundred metres.',
      async do(t) {
        for (const name of STRAND) {
          const at = await junction(t, name);
          await t.click(at, { ms: 650, pause: 120 });
        }
        const picked = await t.eval(w => w.pickMode?.list?.length);
        if (picked !== STRAND.length) throw new Error(`Picked ${picked} of ${STRAND.length} corridor intersections.`);
        await t.type(t.$('.ne-cor-name'), 'Strand Street');
        await t.click(t.$('[data-act=ne-cor-create]'));
        await until(t, w => (w.network?.corridors || []).length === 1);
        await t.click(t.$('[data-act=w-close]'));
      } },
    { id: 'gw3', say: 'Now open Analyze, Corridors. The green-wave view draws each intersection\'s green for traffic along the street, over three cycles, and the widest band of departures that can drive the whole street on green, at the design speed. Strand Street is one-way here, so only one direction has a band.',
      async do(t) { await t.menu('Analyze', 'Corridors'); await t.$('.ts-work [data-act=gw-opt]').waitFor(); await t.wait(800); await t.highlight(t.$('.ts-work svg.ts-chart'), '', { soft: true, pad: 3 }); } },
    { id: 'gw4', say: 'With the imported offsets, there is no band at all: a car driving at fifty would meet a red somewhere along the street in every cycle. Click Optimize offsets, and the Studio searches for the offsets that give the widest band.',
      async do(t) {
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work svg.ts-chart'), '', { soft: true, pad: 3 });
        await t.wait(3000);
        await t.clearHighlights();
        await t.click(t.$('[data-act=gw-opt]'));
        await until(t, w => !!w.work?.gw?.optimized);
        const band = await t.eval(w => w.work.gw.optimized.outbound.width_s);
        if (!(band >= 8 && band <= 11)) throw new Error(`The optimized band is ${band} s, not almost ten: update the narration.`);
        await t.wait(800);
        await t.highlight(t.$('.ts-work p:has(.good)'), 'Bandwidth', { place: 'right', pad: 3 });
      } },
    { id: 'gw5', say: 'Now there is a band of almost ten seconds in every sixty. A platoon that leaves Buitengracht Street inside it can drive the length of Strand Street on green. The band is narrow because the cross streets need their share of the cycle too. Apply the offsets to the draft.',
      async do(t) {
        await t.wait(3000);
        await t.clearHighlights();
        await t.click(t.$('[data-act=gw-apply]'));
        await t.wait(1500);
        await t.click(t.$('[data-act=w-close]'));
      } },

    { id: 'pub', say: 'Publish the draft from the network editor, as before. The baseline now has a common sixty-second cycle, and a green wave along Strand Street.',
      async do(t) {
        await t.menu('File', 'Network editor');
        await t.click(t.$('[data-act=ne-publish]'));
        await until(t, w => w.network?.active_version === 5 && !w.network?.draft_version);
        await t.wait(1000);
        await t.click(t.$('[data-act=w-close]'));
      } },
    { id: 'caveat', say: 'Is that the best possible plan? No: we swept one cycle for the whole area, and coordinated one street. It is a fair, defensible reference, built with the method an engineer would use. That is what a baseline needs to be.' },

    { id: 'outro', say: 'So: name and save the scenario, choose a common cycle by sweeping it with several seeds, coordinate the main corridor, and publish. Next time, we run the baseline, and learn to read the results.',
      async do(t) {
        await t.wait(5000);
        await t.card(card('Next · Episode 6', 'Running a simulation and reading the results', '<ul><li>Starting, pausing and stepping a run</li><li>The run summary and data-quality warnings</li><li>The results explorer: network, intersection and approach</li></ul>'));
      },
      hold: 2500 },
  ],
};
