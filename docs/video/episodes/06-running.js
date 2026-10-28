// Episode 6: running the baseline and reading the results. Starts from the
// network as episode 5 published it (version 5, scenario "AM peak
// baseline", no runs).
//
// Seed 1 of the baseline (tried while writing this episode): about a
// thousand trips measured, mean delay about 140 s per trip, no teleports,
// and about 100 vehicles still waiting to enter at the end. The worst
// intersection by delay is Darling Street / Parliament Street (LOS C).
// The script checks these before narrating them.
'use strict';

const NAME = 'Cape Town CBD';
const WORST = 'Darling Street / Parliament Street';
const STRAND_LONG = [-33.92057, 18.42121];

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
// Waits for a condition in the page, failing after three minutes so a
// broken step stops the build instead of hanging it.
const until = (t, fn, arg, deadline = Date.now() + 180000) => t.eval(fn, arg).then(ok => {
  if (ok) return true;
  if (Date.now() > deadline) throw new Error('Timed out waiting for: ' + fn.toString().slice(0, 120));
  return new Promise(r => setTimeout(r, 400)).then(() => until(t, fn, arg, deadline));
});

module.exports = {
  id: '06-running',
  title: 'Running a simulation and reading the results',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, name) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episodes 1 to 5 first.`;
      if (n.active_version !== 5) return `The network is at version ${n.active_version}, not 5: rebuild episodes 1 to 5.`;
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      // Batches and scenarios from later episodes.
      for (const b of (await w.api.call('list_batches', { network_id: n.id })).batches || []) await w.api.call('delete_batch', { id: b.id }).catch(() => {});
      await w.openNetwork(n.id);
      for (const s of w.detail.scenarios.filter(s => s.name !== 'AM peak baseline')) await w.api.call('delete_scenario', { id: s.id, delete_runs: true });
      for (let k = 0; k < 20; k++) {
        await w.openNetwork(n.id);
        const runs = (w.detail.runs || []).filter(r => !['queued', 'starting', 'running', 'paused'].includes(r.state));
        if (!runs.length) break;
        for (const r of runs) await w.api.call('delete_run', { id: r.id }).catch(() => {});
      }
      await w.openNetwork(n.id);
      if ((w.detail.runs || []).length) return 'A run is still active on the network.';
      if (w.detail.scenarios[0].name !== 'AM peak baseline') return 'The baseline scenario is missing: rebuild episodes 1 to 5.';
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.92200, 18.42250], 15.25, { animate: false });
      return '';
    }, NAME);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 6', 'Running a simulation and reading the results', '<p>Watching the baseline run, and judging what its numbers can tell you</p>'));
  },

  steps: [
    { id: 'intro', say: 'With a baseline plan in place, it is time to run it. In this episode, we watch the simulation, then read the results: what they say about the network, and how far we can trust them.' },
    { id: 'start1', say: 'The toolbar has the scenario, AM peak baseline, and the speed. Choose ten times real time, and click Start.',
      async do(t) {
        await t.wait(1500); await t.hideCard();
        await t.highlight(t.$('[name=ts-scenario]'), 'Scenario', { pad: 3 });
        await t.wait(1500);
        await t.moveTo(t.$('[name=ts-speed]'), 700); await t.$('[name=ts-speed]').selectOption('10'); await t.wait(400);
        await t.clearHighlights();
        await t.click(t.$('.ts-toolbar [data-act=start]'));
        await until(t, w => w.runStatus?.state === 'running');
      } },
    { id: 'status', say: 'The status bar shows the simulated time, the speed actually achieved, and whether the run is still warming up. Then the vehicles: how many are running, have entered, have arrived, and are waiting. And finally teleports, which we will come back to, and the mean speed.',
      async do(t) { await t.wait(1000); await t.highlight(t.$('.ts-status'), 'Status bar', { place: 'above', pad: 2 }); } },
    { id: 'warm', say: 'The run starts at a quarter to seven, with an empty network. The first fifteen minutes are warm-up, which fills the streets with traffic. Nothing is measured until seven o\'clock.',
      async do(t) { await t.clearHighlights(); await t.flyTo(-33.9210, 18.4220, 16, 3); } },

    { id: 'zoom', say: 'From zoom fifteen, you see the vehicles, coloured by type, and from seventeen, the signal heads at each stop line.',
      async do(t) { await t.flyTo(STRAND_LONG[0] + 0.0004, STRAND_LONG[1] - 0.0002, 17.5, 3); } },
    { id: 'pause', say: 'Press Space, or click Pause, to freeze the run. Click a vehicle to see its type, speed and state.',
      async do(t) {
        await t.click(t.$('.ts-toolbar [data-act=pause]'));
        await until(t, w => w.runStatus?.state === 'paused');
        await t.wait(800);
        const at = await t.eval(w => {
          const b = w.map.getBounds().pad(-0.25);
          for (const [, v] of w.live.vehicles) { const p = w.live.position(v); if (b.contains([p.lat, p.lon])) return [p.lat, p.lon]; }
          return null;
        });
        if (!at) throw new Error('No vehicle in view to click.');
        await t.click(at, { ms: 1000 });
        await t.wait(800);
        await t.highlight(t.$('.ts-inspector'), '', { soft: true, pad: 0 });
      } },
    { id: 'step', say: 'Step advances one control interval at a time, so you can follow a stage change second by second. Click an intersection to watch its live stage, and the colour of each signal.',
      async do(t) {
        await t.clearHighlights();
        await t.click(STRAND_LONG, { ms: 900 });
        await t.wait(800);
        for (let i = 0; i < 4; i++) { await t.click(t.$('.ts-toolbar [data-act=step]'), { ms: i ? 250 : 900 }); await t.wait(700); }
        await t.highlight(t.$('.ts-live-signal'), 'Live stage', { place: 'right', pad: 2 });
      } },
    { id: 'max', say: 'There is no need to watch the whole hour. Set the speed to Max, and resume. The run finishes in well under a minute.',
      async do(t) {
        await t.clearHighlights();
        await t.moveTo(t.$('[name=ts-speed]'), 800); await t.$('[name=ts-speed]').selectOption('0'); await t.wait(500);
        await t.click(t.$('.ts-toolbar [data-act=pause]'));
        await t.wait(3000);
        await t.skipUntil(() => t.eval(async w => { if (!w.activeRun) await w.loadDetail(true); return (w.detail?.runs || []).some(r => r.state === 'completed' && r.summary); }));
        await t.eval(w => { w.bottomTab = 'summary'; w.renderBottom(); });
      } },

    { id: 'sum1', say: 'When a run ends, its summary opens below. Everything is measured from seven to eight o\'clock only. About a thousand trips were completed, each delayed by a little over two minutes on average.',
      async do(t) {
        const s = await t.eval(w => (w.detail.runs.find(r => r.summary) || {}).summary);
        if (!(s.trips_measured > 900 && s.trips_measured < 1100 && s.mean_delay_s > 120 && s.mean_delay_s < 160)) throw new Error(`Summary changed: ${s.trips_measured} trips, ${s.mean_delay_s} s delay. Update the narration.`);
        if (s.teleports !== 0 || !(s.waiting_to_insert_at_end > 50)) throw new Error(`Data quality changed: ${s.teleports} teleports, ${s.waiting_to_insert_at_end} waiting. Update the narration.`);
        await t.highlight(t.$('.ts-bottom .ts-summary'), 'Run summary', { place: 'right', pad: 3 });
      } },
    { id: 'sum2', say: 'Now the data-quality lines, which matter as much as the averages. Teleports are vehicles that SUMO removed because they were stuck, usually in gridlock. There are none here, which is good: teleports make delay look smaller than it really is.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-bottom .ts-summary dt:text-is("Teleports") + dd'), '', { soft: true, pad: 3 }); } },
    { id: 'sum3', say: 'But the note below says that about a hundred vehicles were still waiting to enter at the end. Their delay happens outside the model, so it is not in these averages. Keep an eye on this when you compare strategies: one that lets more traffic in can look worse per trip, while serving more people.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-bottom p.warn'), '', { soft: true, pad: 3 }); } },

    { id: 'res1', say: 'For detail, open Analyze, Results explorer. The chart shows the whole network over time: here, the delay, with the start of measurement marked. Use the buttons to switch measures.',
      async do(t) {
        await t.clearHighlights();
        await t.menu('Analyze', 'Results explorer');
        await until(t, w => !!w.work?.overview && !w.work.loading);
        await t.wait(600);
        await t.click(t.$('[data-act=res-metric][data-id=delay_veh_h]'));
        await t.wait(800);
        await t.highlight(t.$('.ts-work svg'), '', { soft: true, pad: 3 });
      } },
    { id: 'res2', say: 'Below it, every intersection, with its level of service, from A to F, delay per vehicle, throughput, cycle failures, and longest queue. Most of the centre runs at A or B. The worst is Darling Street at Parliament Street, at level C.',
      async do(t) {
        await t.clearHighlights();
        const worst = await t.eval(w => w.work.overview.intersections.slice().sort((a, b) => b.delay_s - a.delay_s)[0].name);
        if (worst !== 'Darling Street / Parliament Street') throw new Error(`The worst intersection is ${worst}: update the narration.`);
        await t.highlight(t.$('.ts-work .ts-cols table'), 'Intersections', { place: 'right', pad: 3 });
        await t.wait(5000);
        await t.clearHighlights();
        await t.highlight(t.$(`.ts-work tr[data-object=intersection][data-name="${WORST}"]`), '', { soft: true, pad: 2 });
      } },
    { id: 'res3', say: 'Click it. The chart switches to that intersection alone, and the map moves to it. Cycle failures are cycles in which the green did not clear the queue: here, a handful.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$(`.ts-work tr[data-object=intersection][data-name="${WORST}"]`));
        await until(t, w => w.work?.object === 'intersection' && !w.work.loading);
        await t.wait(800);
        await t.highlight(t.$('.ts-work svg'), '', { soft: true, pad: 3 });
      } },
    { id: 'res4', say: 'Further down, every approach. Look at the degree of saturation, the share of capacity used; at green use; and at arrivals on green, which show how well coordination works. Spillback marks a queue that reached the junction behind it.',
      async do(t) {
        await t.clearHighlights();
        // Bring the table's header to the top of the panel, then outline
        // each column, with its name, as the narration reaches it.
        await t.eval(w => w.shadowRoot.querySelector('.ts-work table.wide').scrollIntoView({ block: 'start', behavior: 'smooth' }));
        await t.wait(1500);
        const column = async (head, label) => {
          const r = await t.eval((w, h) => {
            const table = w.shadowRoot.querySelector('.ts-work table.wide'), panel = w.shadowRoot.querySelector('.ts-workb').getBoundingClientRect();
            const th = [...table.querySelectorAll('th')].find(x => x.textContent.startsWith(h));
            const c = th.getBoundingClientRect(), tb = table.getBoundingClientRect();
            return { x: c.x, y: c.y, width: c.width, height: Math.min(tb.bottom, panel.bottom) - c.y - 4 };
          }, head);
          await t.clearHighlights();
          await t.highlight(r, label, { pad: 2, place: 'above' });
        };
        await column('DoS', 'Degree of saturation');
        await t.wait(4000);
        await column('Green use', 'Green use');
        await t.wait(1800);
        await column('On green', 'Arrivals on green');
        await t.wait(4200);
        await column('Max queue', 'Spillback');
      } },
    { id: 'res5', say: 'Each table exports to CSV for your own analysis, and there is a PDF report of the run.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-work [data-act=res-csv][data-kind=network]'), 'CSV', { pad: 3 }); } },

    { id: 'trust', say: 'How much can you trust these numbers? Three things. They are one random morning: a second seed will differ a little, so compare strategies over several seeds. The demand is not yet calibrated, so read them as comparisons, not forecasts. And the run is reproducible: the same scenario revision and seed always give the same result, and the run manifest records everything needed to repeat it.',
      async do(t) { await t.clearHighlights(); } },

    { id: 'outro', say: 'So: run the baseline, check the data-quality notes before the averages, and use the explorer to find where the delay is. Next time, we try other control strategies, and compare them with this baseline properly, over several seeds.',
      async do(t) {
        await t.wait(4000);
        await t.card(card('Next · Episode 7', 'Changing the control strategy and comparing results', '<ul><li>Actuated, max-pressure, SCATS-style and SCOOT-style control</li><li>Variants and seeded batches</li><li>Confidence intervals and the difference map</li></ul>'));
      },
      hold: 2500 },
  ],
};
