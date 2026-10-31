// Feature overview: what Traffic Studio does, for a traffic engineer
// deciding whether to use it. Follows docs/overview/overview.md, with
// screencasts of the Cape Town CBD network where the Studio can show a
// feature, and cards for the rest.
//
// Starts from the network as the tutorial series leaves it (version 5,
// scenario "AM peak baseline" with its strategy variants, the Strand Street
// corridor). It does not change the network: setup runs a comparison batch
// of fixed time, actuated and max-pressure over seeds 1-5 off camera (or
// reuses one from an earlier recording), and the live run is stopped and
// deleted at the end. Over those seeds (episode 7): fixed time about 141 s
// mean delay per trip, actuated about 55 s, max-pressure about 46 s. The
// script checks these before narrating them.
'use strict';

const NAME = 'Cape Town CBD';
const BATCH = 'Overview: strategies, seeds 1 to 5';
const VARIANTS = ['', 'Actuated', 'Max-pressure'];
const ISECT = 'Riebeek Street / Long Street';
const ISECT_AT = [-33.919439, 18.42244];
const STRAND_LONG = [-33.92057, 18.42121];
const CRASH_EDGE = '150945567#1'; // Roeland Street, north-west bound
let liveRun = ''; // the run started on camera, deleted at the end

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
// Extra card layouts: a row of workflow steps and a grid of feature tiles.
const STYLE = `<style>
  #tut-card .flow { display: flex; align-items: stretch; gap: 10px; margin-top: 30px; }
  #tut-card .flow div { flex: 1; background: #1e293b; border: 1px solid #334155; border-radius: 10px; padding: 16px 14px; }
  #tut-card .flow div.on { background: #f59e0b; border-color: #f59e0b; }
  #tut-card .flow div.on b, #tut-card .flow div.on span { color: #111827; }
  #tut-card .flow b { display: block; font-size: 23px; color: #fff; } #tut-card .flow span { font-size: 17px; color: #94a3b8; }
  #tut-card .grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 14px; margin-top: 26px; max-width: 1500px; }
  #tut-card .grid.two { grid-template-columns: repeat(2, 1fr); max-width: 1300px; }
  #tut-card .grid div { background: #1e293b; border: 1px solid #334155; border-radius: 10px; padding: 16px 18px; }
  #tut-card .grid b { display: block; font-size: 22px; color: #fbbf24; margin-bottom: 6px; }
  #tut-card .grid span { font-size: 18px; color: #cbd5e1; line-height: 1.4; }
  #tut-card table { border-collapse: collapse; margin-top: 22px; font-size: 20px; max-width: 1400px; }
  #tut-card td { padding: 9px 16px; border-bottom: 1px solid #334155; color: #cbd5e1; vertical-align: top; }
  #tut-card td:first-child { color: #fff; font-weight: 600; white-space: nowrap; }
  #tut-card .chat { margin-top: 22px; max-width: 1350px; font-size: 19px; line-height: 1.45; }
  #tut-card .chat .u { background: #334155; color: #fff; border-radius: 12px; padding: 12px 18px; margin: 0 0 12px 220px; }
  #tut-card .chat .a { background: #1e293b; border: 1px solid #334155; color: #cbd5e1; border-radius: 12px; padding: 12px 18px; margin-right: 160px; }
  #tut-card .chat .a b { color: #fbbf24; } #tut-card .chat code { font-size: 15px; color: #94a3b8; }
</style>`;
const FLOW = [['Import', 'OpenStreetMap area'], ['Model', 'Roads, signals, detectors'], ['Demand', 'Generated, OD, calibrated'], ['Scenarios', 'Time, control, incidents'],
  ['Simulate', 'Live, batch, forks'], ['Analyse', 'Measures, diagrams'], ['Improve', 'Optimise, edit, publish']];
const flow = on => `<div class="flow">${FLOW.map(([b, s]) => `<div class="${b === on ? 'on' : ''}"><b>${b}</b><span>${s}</span></div>`).join('')}</div>`;
const grid = (tiles, cls = '') => `<div class="grid ${cls}">${tiles.map(([b, s]) => `<div><b>${b}</b><span>${s}</span></div>`).join('')}</div>`;

const scTab = name => `.ts-work [data-act=sc-tab][data-id=${name}]`;
const ieTab = name => `.ts-work [data-act=ie-tab][data-id=${name}]`;
// Waits for a condition in the page, failing after three minutes so a
// broken step stops the build instead of hanging it.
const until = (t, fn, arg, deadline = Date.now() + 180000) => t.eval(fn, arg).then(ok => {
  if (ok) return true;
  if (Date.now() > deadline) throw new Error('Timed out waiting for: ' + fn.toString().slice(0, 120));
  return new Promise(r => setTimeout(r, 400)).then(() => until(t, fn, arg, deadline));
});
// A comparison group's cell for a measure, by the group label's ending.
const cell = (t, metric, ending) => t.eval((w, [m, e]) => {
  const r = w.work.result, i = r.groups.findIndex(g => g.label.endsWith(e));
  return r.table.find(x => x.metric === m).groups[i];
}, [metric, ending]);
// Answers the Studio's own question dialog.
const answer = async (t, text) => {
  await t.$('.ts-ask input').waitFor();
  await t.wait(600);
  await t.page.keyboard.type(text, { delay: 90 });
  await t.wait(500);
  await t.click(t.$('.ts-ask button.primary'), { ms: 500 });
};
// Chooses a full baseline run (seed 1) in a workspace's run selector.
const baselineRun = async (t, change) => {
  const sel = t.$(`.ts-work [data-change=${change}]`);
  const value = await sel.evaluate(s => [...s.options].find(o => /^AM peak baseline · seed 1 ·/.test(o.textContent))?.value);
  if (!value) throw new Error('No baseline run with seed 1 to show.');
  await t.moveTo(sel, 500);
  await sel.selectOption(value);
  await t.wait(800);
};
const speed = async (t, value) => { await t.moveTo(t.$('[name=ts-speed]'), 600); await t.$('[name=ts-speed]').selectOption(value); await t.wait(400); };

module.exports = {
  id: '00-overview',
  title: 'Feature overview',
  brand: 'Traffic Studio',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, [name, batch, variants]) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build tutorial episodes 1 to 7 first.`;
      if (n.active_version !== 5) return `The network is at version ${n.active_version}, not 5: rebuild tutorial episodes 1 to 7.`;
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      if (!(n.corridors || []).some(c => c.name === 'Strand Street')) return 'The Strand Street corridor is missing: rebuild episode 5.';
      await w.openNetwork(n.id);
      // Stop runs left active by an interrupted recording.
      for (const r of (w.detail.runs || []).filter(r => ['running', 'paused'].includes(r.state))) await w.api.call('control_session', { run_id: r.id, action: 'stop', speed: 0 }).catch(() => {});
      const sc = w.detail.scenarios.find(s => s.name === 'AM peak baseline');
      if (!sc) return 'The baseline scenario is missing: rebuild tutorial episodes 5 to 7.';
      const vs = (sc.variants || []).map(v => v.name);
      if (!vs.includes('Actuated') || !vs.includes('Max-pressure')) return 'The baseline has no strategy variants: build episode 7 first.';
      if ((sc.incidents || []).length) return 'The baseline has planned incidents: rebuild episodes 5 to 7.';
      // The comparison batch: reuse a completed one, or run it now.
      let b = ((await w.api.call('list_batches', { network_id: n.id })).batches || []).find(b => b.name === batch && b.state === 'completed');
      if (!b) await w.api.call('start_batch', { scenario_id: sc.id, seeds: [1, 2, 3, 4, 5], variants, name: batch });
      if (!w.layers.intersections) { w.layers.intersections = true; w.updateZoomLayers(); w.renderLayers(); }
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.92200, 18.42250], 15.25, { animate: false });
      return '';
    }, [NAME, BATCH, VARIANTS]);
    if (problem) throw new Error(problem);
    process.stderr.write('  waiting for the comparison batch\n');
    await until(t, async (w, batch) => {
      const b = ((await w.api.call('list_batches', { network_id: w.network.id })).batches || []).find(b => b.name === batch);
      if (b?.state === 'failed' || b?.state === 'cancelled') throw new Error('The comparison batch ' + b.state);
      return b?.state === 'completed';
    }, BATCH, Date.now() + 20 * 60000);
    await t.eval(async w => { await w.loadDetail(true); w.renderAll(); });
    await t.card(STYLE + card('XACT application · Feature overview', 'Traffic Studio', '<p>Model a road network and its signals, test control strategies and timing plans in microscopic simulation, and compare the results with evidence.</p>'));
  },

  steps: [
    // What it is.
    { id: 'intro', say: 'Traffic Studio is a traffic engineering application inside XACT. It builds a microscopic simulation of a road network, with every vehicle, lane and signal head, runs it with the SUMO simulator, and puts the signals under a virtual controller that behaves like a real one. In the next few minutes, we look at what it can do, using a model of the Cape Town city centre.' },
    { id: 'questions', say: 'It is built to answer the questions a signals engineer is asked. Will a new cycle length reduce delay on this corridor? How much would adaptive control help in the peak? What happens when a lane is closed at half past seven? And are our offsets really giving a green wave? Each answer comes with the measures, diagrams and statistics to defend it.',
      async do(t) {
        await t.card(STYLE + card('What it is for', 'Questions it answers', '<ul><li>Will a new cycle length reduce delay on this corridor?</li><li>How much does adaptive control help in the evening peak?</li><li>What happens when a lane is closed at 07:30?</li><li>Are our offsets giving a green wave?</li></ul>'));
      } },
    { id: 'workflow', say: 'The workflow runs from importing an area, through modelling the roads, signals and demand, to scenarios, simulation, analysis, and improving the timing. Every step is versioned, and every run records exactly what it used, so results can be reproduced.',
      async do(t) { await t.card(STYLE + card('The workflow', 'From a map to evidence', flow('') + '<p style="margin-top:28px">Networks have drafts and published versions, scenarios keep every revision, and each run records the versions, seeds and software it used.</p>')); } },

    // The Studio.
    { id: 'layout', say: 'Everything happens in one widget. Networks, scenarios and runs are on the left; the map in the middle; and the inspector on the right, which shows whatever you select.',
      async do(t) {
        await t.hideCard();
        await t.highlight(t.$('.ts-left'), 'Networks, scenarios, runs', { soft: true, pad: 0 });
        await t.wait(1800);
        await t.highlight(t.$('.ts-right'), 'Inspector', { soft: true, pad: 0, place: 'right' });
      } },

    // Networks.
    { id: 'import', say: 'A network starts as a rectangle or polygon drawn on the map. In a few minutes, the Studio builds the roads with their lanes, speeds and turn lanes, every junction, and every signal, with its signal groups, stages, plan and detectors. The driving side comes from the location, and a regional profile supplies the timing defaults: for South Africa, four seconds of amber, and a five-second minimum green.',
      async do(t) {
        await t.card(STYLE + card('Networks', 'Built from OpenStreetMap', flow('Import') + grid([['Roads', 'Lanes, speeds, turn lanes, one-way streets'], ['Signals', 'Signal groups, stages, a plan and detectors for every signalized junction'], ['Regional profile', 'Driving side, amber, all-red, minimum green and urban speed defaults']])));
      } },
    { id: 'summary', say: 'This one covers one point four square kilometres, with fifty-five signals and more than six hundred detectors. The health report lists anything that needs a look, each with a link to its place on the map.',
      async do(t) {
        await t.hideCard();
        await t.clearHighlights();
        const s = await t.eval(w => ({ signals: w.intersections.length, area: w.network.area_km2, det: w.detail.versions?.[0] }));
        if (s.signals !== 55) throw new Error(`The network has ${s.signals} signals, not 55: update the narration.`);
        await t.highlight(t.$('.ts-inspector dl'), '', { soft: true, pad: 3 });
        await t.wait(3500);
        await t.clearHighlights();
        await t.click(t.$('.ts-bottom [data-tab=health]'));
        await t.wait(600);
        await t.highlight(t.$('.ts-bottom'), 'Health report', { soft: true, pad: 0, place: 'above' });
      } },
    { id: 'edit', say: 'OpenStreetMap is not always right, so corrections to lanes, turns and junctions are made in a draft, which lists every difference. Publishing makes it the active version, while earlier runs keep the version they used. Edits are stored as changes, so they survive a later refresh from newer map data.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('.ts-bottom [data-tab=events]'), { ms: 500 });
        await t.menu('File', 'Network editor');
        await t.wait(1200);
        await t.highlight(t.$('.ts-work'), 'Network editor', { soft: true, pad: 0 });
      } },

    // Intersections.
    { id: 'ie1', say: 'Each signal can be reviewed in the intersection editor. On the left is every movement through the junction, coloured by its signal group.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
        await t.flyTo(ISECT_AT[0], ISECT_AT[1], 17, 2.5);
        await t.click(ISECT_AT, { ms: 900 });
        await t.$('[data-act=open-intersection]').waitFor();
        await t.wait(800);
        await t.click(t.$('[data-act=open-intersection]'));
        await t.$('.ts-schem').waitFor();
        await t.wait(600);
        await t.highlight(t.$('.ts-schem'), 'Movements', { place: 'right' });
      } },
    { id: 'ie2', say: 'Then the stages, the intergreen matrix, with conflicts worked out from the junction geometry, and the plans, shown as a timing bar. Every save is checked: conflicting greens, a missing intergreen, or a green below the minimum are refused.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$(ieTab('stages')));
        await t.wait(2200);
        await t.click(t.$(ieTab('intergreens')), { ms: 500 });
        await t.wait(2600);
        await t.click(t.$(ieTab('plans')), { ms: 500 });
        await t.wait(700);
        await t.highlight(t.$('.ts-work .ts-timing'), 'Plan', { place: 'right', pad: 4 });
      } },
    { id: 'ie3', say: 'Definitions can be copied between similar intersections, matched by approach and turn. And an AI assistant can set them from the agency\'s own timing sheets, which we come back to at the end.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
        await t.wait(600);
        await t.highlight(t.$('.ts-inspector [data-act=open-copy]'), 'Copy definitions', { pad: 3 });
      } },

    // Demand.
    { id: 'demand', say: 'Every network gets traffic demand straight away. The quick method uses the road classes at the boundary and the land use inside it, and finds the highest level that runs without gridlock. For studies where the pattern of trips matters, an origin-destination matrix is built with a gravity model, and can be edited, scaled, or replaced with one from a transport model. Generated demand is marked uncalibrated until it is fitted to counts.',
      async do(t) {
        await t.card(STYLE + card('Traffic demand', 'Two ways to generate it, one way to trust it', flow('Demand') + grid([['Quick method', 'Entry flows from road class and lanes, trip ends from land use, load-tested to the highest level without gridlock'], ['Origin-destination matrix', 'Zones, productions and attractions, and a gravity model; edit, scale, or upload from a transport model'], ['Calibration to counts', 'Route weights fitted to detector or survey counts, checked with the GEH statistic']])));
      } },

    // Scenarios.
    { id: 'sc1', say: 'A scenario is what you run: the network version, a time window with warm-up, the demand, the control strategy for each intersection, planned incidents, and the random seed. Each save is a new revision. Scenarios can be derived from one another, so a roadworks scenario overrides only its incidents, and follows its parent in everything else.',
      async do(t) {
        await t.hideCard();
        await t.clearHighlights();
        await t.flyTo(-33.92200, 18.42250, 15.25, 1.5);
        await t.menu('Simulate', 'Scenario editor');
        await t.$(scTab('general')).waitFor();
        await t.wait(1500);
        await t.click(t.$(scTab('control')));
        await t.wait(2500);
        await t.click(t.$(scTab('variants')), { ms: 500 });
        await t.wait(700);
        await t.highlight(t.$('.ts-work .ts-tabpane'), 'Variants', { soft: true, pad: 0, place: 'above' });
      } },
    { id: 'sc2', say: 'Variants are alternative control set-ups within one scenario, here four built-in strategies and an external adapter, for comparing in batches. And the Incidents tab plans crashes, closures, signal and detector failures, and weather, with a shared library of templates.',
      async do(t) {
        await t.wait(3500);
        await t.clearHighlights();
        await t.click(t.$(scTab('incidents')), { ms: 500 });
        await t.wait(800);
        await t.highlight(t.$('.ts-work .sc-tpl'), 'Templates', { pad: 3 });
      } },

    // Live run.
    { id: 'run1', say: 'Now a live run. Start the scenario at ten times real time, and use Jump to time to go to seven thirty-five, half-way through the morning peak. The run fast-forwards without drawing, and pauses there.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
        await speed(t, '10');
        await t.click(t.$('.ts-toolbar [data-act=start]'));
        await until(t, w => w.runStatus?.state === 'running');
        liveRun = await t.eval(w => w.runId);
        await t.wait(1200);
        await t.menu('Simulate', 'Jump to time');
        await answer(t, '07:35');
        await t.skipUntil(() => t.eval(w => w.runStatus?.state === 'paused' && w.runStatus.sim_time >= 27300));
      } },
    { id: 'run2', say: 'Every vehicle is drawn, coloured by type, with the signal heads at each stop line. Click an intersection to see its live stage and aspects. An operator can force a stage, or hold it, but always within the safety rules: minimum greens and intergreens are kept whatever is asked, and every command is logged.',
      async do(t) {
        await t.click(t.$('.ts-toolbar [data-act=pause]'));
        await until(t, w => w.runStatus?.state === 'running');
        await t.flyTo(STRAND_LONG[0] + 0.0004, STRAND_LONG[1] - 0.0002, 17.75, 3);
        await t.click(STRAND_LONG, { ms: 900 });
        await t.$('.ts-live-signal .ts-kv').waitFor();
        await t.wait(1000);
        await t.highlight(t.$('.ts-live-signal'), 'Live stage', { place: 'right', pad: 2 });
        await t.wait(3500);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-inspector .ts-inline'), 'Manual control', { place: 'right', pad: 4 });
      } },
    { id: 'inc1', say: 'Incidents can also be added live. Here is Roeland Street, the busiest road in the network. Right-click it, and choose Accident: it blocks one lane, and slows the traffic on the rest of the road.',
      async do(t) {
        await t.clearHighlights();
        const [lat, lon] = await t.eval(w => {
          const p = w.geometry.edges.find(e => e.id === '150945567#0').shape[0];
          const c = w.geometry.edges.find(e => e.id === '150945567#1').shape[1];
          return [(p[1] + c[1]) / 2, (p[0] + c[0]) / 2];
        });
        await t.flyTo(lat, lon, 18.5, 3);
        await t.click(t.$('.ts-toolbar [data-act=pause]'));
        await until(t, w => w.runStatus?.state === 'paused');
        // A point on the road that the Studio resolves to this carriageway,
        // not the opposite one.
        const at = await t.eval((w, id) => {
          const idx = w.geometry.edges.findIndex(e => e.id === id), e = w.geometry.edges[idx];
          const a = e.shape[0], b = e.shape[e.shape.length - 1];
          const pa = w.map.latLngToContainerPoint([a[1], a[0]]), pb = w.map.latLngToContainerPoint([b[1], b[0]]);
          const len = Math.hypot(pb.x - pa.x, pb.y - pa.y), nx = -(pb.y - pa.y) / len, ny = (pb.x - pa.x) / len;
          for (const d of [0, 4, -4, 8, -8, 12, -12]) {
            const p = { x: (pa.x + pb.x) / 2 + nx * d, y: (pa.y + pb.y) / 2 + ny * d };
            const ll = w.map.containerPointToLatLng([p.x, p.y]);
            if (w.nearestEdge(ll) === idx) return [ll.lat, ll.lng];
          }
          return null;
        }, CRASH_EDGE);
        if (!at) throw new Error('No point on the map picks Roeland Street inbound.');
        await t.click(at, { button: 'right' });
        await t.$('.ts-ctx [data-type=accident]').waitFor();
        await t.wait(1500);
        await t.highlight(t.$('.ts-ctx'), 'Eleven incident types', { place: 'right', pad: 2 });
        await t.wait(1500);
        await t.clearHighlights();
        await t.click(t.$('.ts-ctx [data-type=accident]'));
        await answer(t, '0');
        await until(t, w => (w.live?.incidents || []).some(i => i.type === 'accident' && i.state === 'active'));
      } },
    { id: 'inc2', say: 'Resume, and watch the queue build behind the crash, as two lanes of traffic squeeze into one. A crash added live can be saved as a scenario, to replay it, and compare strategies on it. You can also save the simulation state just before an incident, and fork new runs from that moment, with a different controller.',
      async do(t) {
        await speed(t, '20');
        await t.click(t.$('.ts-toolbar [data-act=pause]'));
        await until(t, w => w.runStatus?.state === 'running');
        await t.wait(2000);
        await t.highlight(t.$('.ts-bottom'), 'Incidents', { soft: true, pad: 0, place: 'above' });
        await t.wait(3000);
        await t.clearHighlights();
      } },

    // Control strategies.
    { id: 'ctl', say: 'Each intersection can run a different control strategy. Fixed time runs the plans and their schedule. Actuated control extends greens while traffic keeps arriving. Max-pressure serves the stage with the most traffic waiting. Open approximations of SCATS and SCOOT adapt splits, cycles and offsets. And an external adapter connects your own controller or algorithm. All of them drive the same virtual controller, which enforces the safety rules, and falls back to the local plan if an external controller stops responding.',
      async do(t) {
        await t.eval(async w => { await w.api.call('control_session', { run_id: w.runId, action: 'stop', speed: 0 }); });
        const shown = t.card(STYLE + card('Control strategies', 'One virtual controller, many strategies', `<table>
          <tr><td>Fixed time</td><td>Runs the timing plans and the schedule</td></tr>
          <tr><td>Actuated (MOVA-style)</td><td>Extends the green while vehicles arrive within the gap time; skips stages without demand</td></tr>
          <tr><td>Max-pressure</td><td>Switches to the stage serving clearly the most waiting traffic</td></tr>
          <tr><td>SCATS-style</td><td>Splits and cycle from each stage's degree of saturation</td></tr>
          <tr><td>SCOOT-style</td><td>Small, frequent changes to splits, cycle and offsets</td></tr>
          <tr><td>External adapter</td><td>Your controller or algorithm, over the Control Adapter Protocol</td></tr></table>
          <p style="margin-top:22px;font-size:20px">The SCATS-, SCOOT- and MOVA-style strategies are open approximations of the published principles, not the commercial products.</p>`));
        // The stopped run counts as completed (partial): delete it, so the
        // results and diagrams below show full runs.
        await until(t, async w => { await w.loadDetail(true); return !w.activeRun; });
        await t.eval(async (w, id) => {
          await w.api.call('delete_run', { id });
          w.closeLive(); w.runId = null; w.events = [];
          w.selected = null; w.bottomTab = 'events';
          await w.loadDetail(true); w.renderAll();
        }, liveRun);
        liveRun = '';
        await shown;
      } },

    // Results.
    { id: 'res1', say: 'Every run records its measures for the network, each intersection, approach and road. The results explorer charts them over time, and lists every intersection with its level of service, delay, cycle failures and longest queue.',
      async do(t) {
        await t.flyTo(-33.92200, 18.42250, 15.25, 0.5);
        await t.hideCard();
        await t.menu('Analyze', 'Results explorer');
        await until(t, w => !!w.work?.overview && !w.work.loading);
        await baselineRun(t, 'res-run');
        await until(t, w => !!w.work?.overview && !w.work.loading);
        await t.wait(600);
        await t.highlight(t.$('.ts-work svg'), '', { soft: true, pad: 3 });
        await t.wait(4000);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work .ts-cols table'), 'Intersections', { place: 'right', pad: 3 });
      } },
    { id: 'res2', say: 'For each approach, there is the degree of saturation, green use, arrivals on green, and spillback. Everything exports to CSV, and any run can be printed as a PDF report.',
      async do(t) {
        await t.clearHighlights();
        await t.eval(w => w.shadowRoot.querySelector('.ts-work table.wide').scrollIntoView({ block: 'start', behavior: 'smooth' }));
        await t.wait(1200);
        await t.highlight(t.$('.ts-work table.wide thead, .ts-work table.wide tr:first-child'), 'Approaches', { place: 'above', pad: 2 });
      } },

    // Comparing.
    { id: 'cmp1', say: 'One run is one possible morning. To compare options fairly, a batch runs each one over the same set of random seeds, so every strategy faces exactly the same traffic. Here: fixed time, actuated and max-pressure, five seeds each.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
        await t.menu('Analyze', 'Batch runs');
        await t.$('.ts-work .ts-batch').waitFor();
        await t.wait(800);
        const b = t.$(`.ts-work .ts-batch:has-text("${BATCH}")`);
        await t.highlight(b, '', { soft: true, pad: 3 });
        await t.wait(2500);
        await t.clearHighlights();
        await t.click(b.locator('[data-act=batch-compare]'));
        await until(t, w => !!w.work?.result);
        await t.wait(800);
      } },
    { id: 'cmp2', say: 'For every measure, the comparison gives the mean with a ninety-five percent confidence interval, the change from the baseline, and whether it is statistically significant. Here, actuated control cuts the mean delay per trip from about a hundred and forty seconds to about fifty-five, and max-pressure to about forty-five.',
      async do(t) {
        const [b, a, m] = [await cell(t, 'mean_delay_s', 'AM peak baseline'), await cell(t, 'mean_delay_s', 'Actuated'), await cell(t, 'mean_delay_s', 'Max-pressure')];
        if (!(b.mean > 130 && b.mean < 150 && a.mean > 48 && a.mean < 62 && m.mean > 40 && m.mean < 52 && a.significant && m.significant))
          throw new Error(`Delays changed: ${b.mean}, ${a.mean}, ${m.mean}. Update the narration.`);
        await t.highlight(t.$('.ts-work table.wide tr:has(td:text-is("Mean delay per trip"))'), 'Mean delay per trip', { place: 'above', pad: 2 });
      } },
    { id: 'cmp3', say: 'The notes above the table matter as much. They warn when an average flatters an option, because it completed fewer trips, or left vehicles waiting to enter the network.',
      async do(t) {
        const warn = await t.eval(w => w.work.result.warnings.join(' | '));
        if (!/completed \d+% fewer trips/.test(warn)) throw new Error(`Notes changed: ${warn}. Update the narration.`);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work .ts-callout.warn'), '', { soft: true, pad: 3 });
      } },
    { id: 'cmp4', say: 'And the difference map colours every road by its change in travel time: green is faster, red is slower. Comparisons can be saved, and exported as a PDF report.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('.ts-work [data-change=cmp-diff]'));
        await t.wait(500);
        const sel = t.$('.ts-work [data-change=cmp-diff-key]');
        await t.moveTo(sel, 500);
        await sel.selectOption({ label: 'AM peak baseline · Max-pressure' });
        await t.wait(600);
        await t.click(t.$('[data-act=w-dock]'));
        await t.wait(600);
        await t.eval(w => { w.layers.intersections = false; w.updateZoomLayers(); w.renderLayers(); });
        const [bounds, right] = await t.eval(w => {
          const lat = w.intersections.map(j => j.lat), lon = w.intersections.map(j => j.lon);
          const m = w.map.getContainer().getBoundingClientRect(), p = w.shadowRoot.querySelector('.ts-work').getBoundingClientRect();
          return [[[Math.min(...lat), Math.min(...lon)], [Math.max(...lat), Math.max(...lon)]], Math.max(0, m.right - p.left)];
        });
        await t.flyToBounds(bounds, 2, right);
      } },

    // Coordination.
    { id: 'cor1', say: 'For corridors, there are three diagrams. The green-wave diagram is calculated from the plans, before any simulation. Along Strand Street, its eight signals share a sixty-second cycle, and the band shows which departures can drive the whole street on green. Optimize offsets searches for the widest band, and writes the offsets to a draft.',
      async do(t) {
        await t.click(t.$('[data-act=w-close]'));
        await t.eval(w => { w.layers.intersections = true; w.updateZoomLayers(); w.renderLayers(); });
        await t.menu('Analyze', 'Corridors');
        await t.$('.ts-work [data-act=gw-opt]').waitFor();
        if (await t.$('[data-act=w-undock]').isVisible()) await t.click(t.$('[data-act=w-undock]'), { ms: 500 });
        await t.wait(800);
        await t.highlight(t.$('.ts-work svg.ts-chart'), '', { soft: true, pad: 3 });
      } },
    { id: 'cor2', say: 'The time-space diagram draws every vehicle\'s trajectory from a run. Flat parts are vehicles standing still, so queues, and spillback from one signal to the next, are easy to see.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('.ts-work [data-act=cor-tab][data-id=ts]'));
        await baselineRun(t, 'cor-run');
        await t.$('.ts-work svg.ts-chart').waitFor();
        await t.wait(1200);
      } },
    { id: 'cor3', say: 'And the Purdue coordination diagram plots each vehicle\'s arrival within the cycle. Arrivals in the green band pass without stopping; a cluster at the start or end of the red points to an offset error.',
      async do(t) {
        await t.click(t.$('.ts-work [data-act=cor-tab][data-id=pcd]'));
        await t.wait(1500);
      } },

    // Optimizing and calibrating.
    { id: 'opt', say: 'To improve fixed-time plans, the optimizer simulates the alternatives rather than using a formula. It sweeps cycle lengths, splits and offsets, runs every combination over the same seeds, ranks them with confidence intervals, and applies the chosen plans to a draft for review. Calibration fits the demand to traffic counts, and checks the fit with the GEH statistic, before absolute numbers are quoted.',
      async do(t) {
        await t.click(t.$('[data-act=w-close]'));
        await t.menu('Simulate', 'Optimize signal timing');
        await t.$('.ts-work [name=cycles]').waitFor();
        await t.wait(800);
        await t.highlight(t.$('.ts-work form'), '', { soft: true, pad: 3 });
      } },

    // AI-assisted setup.
    { id: 'ai', say: 'An imported network is a good start, but an agency already knows its intersections: their IDs, stages, timings and plans. Traffic Studio\'s MCP server lets an AI assistant, such as Claude, set these from the agency\'s own files. It matches sites by name and position, reports what it cannot match rather than guessing, and saves every change to a draft. Publishing stays with the engineer.',
      async do(t) {
        await t.card(STYLE + card('AI-assisted setup', 'From agency records, under supervision', `<div class="chat">
          <div class="u">Set up the new Cape Town import from the agency's files: intersections.csv, detectors.csv, the timing sheet and timing-plans.json.</div>
          <div class="a">I matched the 17 agency sites: <b>11 match</b> by name, <b>3 are ambiguous</b>, and 3 are outside the area. CT104's intergreen 3→2 of 5 s is shorter than amber plus all-red (6 s). The renames, 12 detectors, signal groups, stages and plans are saved in <b>draft version 2</b>. Nothing is published.<br>
          <code>match_intersections · rename_intersections · update_signal_settings · import_timing_plans</code></div></div>`));
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
      } },

    // XACT, production and research.
    { id: 'xact', say: 'Inside XACT, roles decide who can view, operate, engineer or administer, and important actions are audit-logged. Results appear on ordinary dashboards and maps, and each running network publishes RTDB devices and events, so tag calculations and alarms can use simulated data. Promotion packages move scenarios from a test installation to production, with a dry run and rollback.',
      async do(t) {
        await t.card(STYLE + card('Working in XACT', 'Ready for production', grid([['Permissions', 'View, operate, engineer and admin roles, with an audit log'], ['Dashboards and maps', 'Intersection status, corridor travel time, KPI tiles, time-space widget, live map layer'],
          ['RTDB devices and events', 'Status, intersections, detectors, corridors and incidents, for tags, history and alarms'], ['Promotion packages', 'Test to production with a dry run, all-or-nothing apply, and rollback'],
          ['Backups', 'Online snapshots of database and data, portable between SQLite and PostgreSQL'], ['Reproducible runs', 'Each run records network version, scenario revision, seed and software']])));
      } },
    { id: 'research', say: 'For research, the Control Adapter Protocol connects any external controller, with Go and Python SDKs. Every operation can be scripted from Python, with results as pandas data frames. And a Gymnasium environment lets standard reinforcement-learning libraries train a signal controller, safely inside the same rules.',
      async do(t) {
        await t.card(STYLE + card('Scripting and research', 'Open to your controllers', grid([['Control Adapter Protocol', 'Stage, timers and detector data each interval; commands checked against the safety rules; lockstep or real time'],
          ['Python scripting', 'Every operation; batches, comparisons and time series as pandas data frames; PDF reports'], ['Reinforcement learning', 'A Gymnasium environment for training signal controllers, compared with the same batches']])));
      } },

    // Close.
    { id: 'outro', say: 'A few things to keep in mind. A simulation is a model: review the signals, and calibrate demand before quoting absolute numbers. Comparisons under the same demand are more robust. To learn more, nine video tutorials, and a written tutorial, build and test this Cape Town model step by step.',
      async do(t) {
        await t.card(STYLE + card('Learn more', 'Traffic Studio tutorials', `<ul><li>Nine narrated video tutorials, from an empty map to your own control algorithm</li><li>A written tutorial with the reasoning behind each step</li><li>The feature overview (PDF), with the diagrams explained</li></ul>
          <p style="margin-top:30px;font-size:19px;color:#94a3b8">Simulation by Eclipse SUMO · map data © OpenStreetMap contributors (ODbL)</p>`));
        // Remove the live run, so the network is as the series left it.
        if (liveRun) await t.eval((w, id) => w.api.call('delete_run', { id }).catch(() => {}), liveRun);
      },
      hold: 3000 },
  ],
};
