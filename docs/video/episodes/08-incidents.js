// Episode 8: incidents. Starts from the network as episode 7 left it
// (version 5, scenario "AM peak baseline" with the four strategy variants).
//
// A crash blocking one lane of Roeland Street (north-west bound, near
// Plein Street) from 07:35 to the end, over seeds 1-5 (tried while writing
// this episode): fixed time leaves about 175 vehicles waiting to enter
// and completes about 11% fewer trips than max-pressure, so its mean
// delay per trip (about 132 s) looks lower than without the crash (141 s in
// episode 7). Actuated and max-pressure complete about as many trips as
// without the crash, leave nobody waiting, and their delay rises by a few
// seconds. One vehicle per run teleports. The script checks these before
// narrating them.
'use strict';

const NAME = 'Cape Town CBD';
const EDGE = '150945567#1';
const SCENARIO = 'AM peak, crash on Roeland Street';
const BATCH = 'Crash on Roeland Street, seeds 1 to 5';

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
const scTab = name => `.ts-work [data-act=sc-tab][data-id=${name}]`;
// Waits for a condition in the page, failing after three minutes so a
// broken step stops the build instead of hanging it.
const until = (t, fn, arg, deadline = Date.now() + 180000) => t.eval(fn, arg).then(ok => {
  if (ok) return true;
  if (Date.now() > deadline) throw new Error('Timed out waiting for: ' + fn.toString().slice(0, 120));
  return new Promise(r => setTimeout(r, 400)).then(() => until(t, fn, arg, deadline));
});
// A comparison group's mean for a measure, by the group label's ending.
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

module.exports = {
  id: '08-incidents',
  title: 'Incidents',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, name) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episodes 1 to 7 first.`;
      if (n.active_version !== 5) return `The network is at version ${n.active_version}, not 5: rebuild episodes 1 to 7.`;
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      for (const b of (await w.api.call('list_batches', { network_id: n.id })).batches || []) {
        if (b.state === 'queued' || b.state === 'running') await w.api.call('cancel_batch', { id: b.id });
        await w.api.call('delete_batch', { id: b.id }).catch(() => {});
      }
      for (const c of (await w.api.call('list_comparisons', { network_id: n.id })).comparisons || []) await w.api.call('delete_comparison', { id: c.id });
      await w.openNetwork(n.id);
      // Stop runs left active by an interrupted recording.
      for (const r of (w.detail.runs || []).filter(r => ['running', 'paused'].includes(r.state))) await w.api.call('control_session', { run_id: r.id, action: 'stop', speed: 0 }).catch(() => {});
      for (let k = 0; k < 30 && (w.detail.runs || []).some(r => ['queued', 'starting', 'running', 'paused'].includes(r.state)); k++) { await new Promise(r => setTimeout(r, 1000)); await w.openNetwork(n.id); }
      for (const s of w.detail.scenarios.filter(s => s.name !== 'AM peak baseline')) await w.api.call('delete_scenario', { id: s.id, delete_runs: true });
      for (let k = 0; k < 20; k++) {
        await w.openNetwork(n.id);
        const runs = (w.detail.runs || []).filter(r => !['queued', 'starting', 'running', 'paused'].includes(r.state));
        if (!runs.length) break;
        for (const r of runs) await w.api.call('delete_run', { id: r.id }).catch(() => {});
      }
      await w.openNetwork(n.id);
      if ((w.detail.runs || []).length) return 'A run is still active on the network.';
      const sc = w.detail.scenarios[0];
      if (sc.name !== 'AM peak baseline') return 'The baseline scenario is missing: rebuild episodes 1 to 7.';
      const vs = (sc.variants || []).map(v => v.name);
      if (!vs.includes('Actuated') || !vs.includes('Max-pressure')) return 'The baseline has no strategy variants: build episode 7 first.';
      if ((sc.incidents || []).length) return 'The baseline has planned incidents: rebuild episodes 5 to 7.';
      if (!w.layers.intersections) { w.layers.intersections = true; w.updateZoomLayers(); w.renderLayers(); }
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.92200, 18.42250], 15.25, { animate: false });
      return '';
    }, NAME);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 8', 'Incidents', '<p>Adding a crash during a run, keeping it as a scenario, and measuring how each strategy copes</p>'));
  },

  steps: [
    { id: 'intro', say: 'So far, every morning has gone to plan. Real networks have crashes, roadworks and failed signals, and how a control strategy copes with them matters as much as how it does on a normal day. In this episode, we add a crash during a run, keep it as a scenario, and measure how each strategy copes.' },

    { id: 'live1', say: 'Start the baseline at ten times real time. Rather than wait, use Simulate, Jump to time, and jump to seven thirty-five. The run fast-forwards without drawing, and pauses there.',
      async do(t) {
        await t.wait(2000); await t.hideCard();
        await t.moveTo(t.$('[name=ts-speed]'), 700); await t.$('[name=ts-speed]').selectOption('10'); await t.wait(400);
        await t.click(t.$('.ts-toolbar [data-act=start]'));
        await until(t, w => w.runStatus?.state === 'running');
        await t.wait(1500);
        await t.menu('Simulate', 'Jump to time');
        await answer(t, '07:35');
        await t.skipUntil(() => t.eval(w => w.runStatus?.state === 'paused' && w.runStatus.sim_time >= 27300));
      } },
    { id: 'live2', say: 'Roeland Street is the busiest road in the network. This direction carries about five hundred vehicles an hour, on two lanes.',
      async do(t) {
        // Centre between the crash and the block upstream, where the queue
        // will form.
        const [lat, lon] = await t.eval(w => {
          const e = w.geometry.edges.find(e => e.id === '150945567#0'), p = e.shape[0];
          const c = w.geometry.edges.find(e => e.id === '150945567#1').shape[1];
          return [(p[1] + c[1]) / 2, (p[0] + c[0]) / 2];
        });
        await t.flyTo(lat, lon, 18.5, 3);
      } },
    { id: 'live3', say: 'Right-click the road to add an incident there, and choose Accident. It blocks one lane, and slows the traffic on the rest of the road, as drivers slow down to look.',
      async do(t) {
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
        }, EDGE);
        if (!at) throw new Error('No point on the map picks Roeland Street inbound.');
        await t.click(at, { button: 'right' });
        await t.$('.ts-ctx [data-type=accident]').waitFor();
        await t.wait(1200);
        await t.click(t.$('.ts-ctx [data-type=accident]'));
      } },
    { id: 'live4', say: 'Give its duration: zero keeps it until the end of the run. The crash appears on the map, and in the Incidents tab below, where you can clear it or extend it.',
      async do(t) {
        await answer(t, '0');
        await until(t, w => (w.live?.incidents || []).some(i => i.type === 'accident' && i.state === 'active'));
        const lanes = await t.eval(async w => (await w.api.call('get_run', { id: w.runId })).run.incidents.find(i => i.type === 'accident').lanes);
        if (String(lanes) !== EDGE + '_0') throw new Error(`The crash is on ${lanes}, not ${EDGE}_0.`);
        await t.wait(800);
        await t.highlight(t.$('.ts-bottom table.wide'), '', { soft: true, pad: 3 });
      } },
    { id: 'live5', say: 'Resume at twenty times real time, and watch the queue build behind the crash, as two lanes of traffic squeeze into one.',
      async do(t) {
        await t.clearHighlights();
        await t.moveTo(t.$('[name=ts-speed]'), 700); await t.$('[name=ts-speed]').selectOption('20'); await t.wait(400);
        await t.click(t.$('.ts-toolbar [data-act=pause]'));
        await until(t, w => w.runStatus?.state === 'running');
        await until(t, w => w.runStatus?.sim_time >= 27840);
      } },
    { id: 'live6', say: 'Set the speed to Max, and let the run finish.',
      async do(t) {
        await t.wait(4000);
        await t.moveTo(t.$('[name=ts-speed]'), 800); await t.$('[name=ts-speed]').selectOption('0'); await t.wait(1500);
        await t.skipUntil(() => t.eval(async w => { if (!w.activeRun) await w.loadDetail(true); return (w.detail?.runs || []).some(r => r.state === 'completed' && r.summary); }));
      } },

    { id: 'save1', say: 'A crash you add live is not lost when the run ends. Select the run, and click Save incident as scenario. Give the new scenario a name.',
      async do(t) {
        await t.click(t.$('.ts-tree [data-act=sel-run]'));
        await t.wait(800);
        await t.click(t.$('.ts-inspector [data-act=run-save-inc]'));
        await answer(t, SCENARIO);
        await until(t, (w, n) => (w.detail?.scenarios || []).some(s => s.name === n), SCENARIO);
        await t.wait(800);
      } },
    { id: 'plan1', say: 'The new scenario is derived from the baseline: it follows it in everything except its incidents. Open it in the scenario editor, on the Incidents tab.',
      async do(t) {
        await t.click(t.$(`.ts-tree [data-act=sel-scenario]:has-text("${SCENARIO}")`));
        await t.wait(800);
        await t.click(t.$('.ts-inspector [data-act=open-scenario]'));
        await t.$(scTab('incidents')).waitFor();
        await t.click(t.$(scTab('incidents')));
        await t.wait(800);
      } },
    { id: 'plan2', say: 'The crash is now planned. It starts thirty-five minutes after measurement begins, at seven thirty-five, and lasts until the end. You can change its time and duration here.',
      async do(t) {
        const inc = await t.eval(w => w.work.edit.incidents);
        if (inc.length !== 1 || Math.round(inc[0].start_s / 60) !== 35 || inc[0].duration_s) throw new Error(`The saved incident is ${JSON.stringify(inc)}: update the narration.`);
        await t.highlight(t.$('.ts-work [data-bind-min="incidents.0.start_s"]'), '', { pad: 3 });
      } },
    { id: 'plan3', say: 'You can also plan incidents directly: choose a type, and pick its place on the map. The template library has common ones ready, such as a crash blocking one lane for forty-five minutes.',
      async do(t) {
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work .sc-inc-type'), 'Plan an incident', { pad: 3 });
        await t.wait(4000);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work .sc-tpl'), 'Templates', { pad: 3 });
      } },

    { id: 'b1', say: 'Now, how does each strategy cope? Open Run batch, and choose the crash scenario.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
        await t.menu('Simulate', 'Run batch');
        await t.$('.ts-work [data-act=batch-start]').waitFor();
        const sel = t.$('.ts-work [name=scenario]');
        await t.moveTo(sel, 600); await sel.selectOption({ label: SCENARIO }); await t.wait(800);
      } },
    { id: 'b2', say: 'Use seeds one to five, and keep fixed time, actuated and max-pressure, the two that did best in episode seven: fifteen runs.',
      async do(t) {
        await t.type(t.$('.ts-work [name=seeds]'), '1-5');
        for (const v of ['SCATS-style', 'SCOOT-style']) await t.click(t.$(`.ts-work [name=variant][value="${v}"]`), { ms: 500 });
        await t.type(t.$('.ts-work [name=name]'), BATCH, { delay: 40 });
        await t.click(t.$('.ts-work [data-act=batch-start]'));
        await t.$('.ts-work .ts-batch').waitFor();
        await t.wait(4000);
        await t.skipUntil(() => t.eval(w => (w.work?.list || []).some(b => b.state === 'completed' && b.done === 15)));
        await t.wait(800);
      } },

    { id: 'c1', say: 'Compare them.',
      async do(t) {
        await t.click(t.$('.ts-work [data-act=batch-compare]'));
        await until(t, w => !!w.work?.result);
        await t.wait(800);
      } },
    { id: 'c2', say: 'Read the notes first: here, they matter. Under fixed time, the crash holds traffic back. It completed about a tenth fewer trips than max-pressure, and left about a hundred and seventy vehicles waiting to enter the network. That traffic is missing from its averages.',
      async do(t) {
        const warn = await t.eval(w => w.work.result.warnings.join(' | '));
        const m = warn.match(/crash on Roeland Street completed (\d+)% fewer trips than [^|]*Max-pressure and left (\d+) vehicles waiting/);
        if (!m || +m[1] < 8 || +m[1] > 13 || +m[2] < 160 || +m[2] > 190) throw new Error(`Notes changed: ${warn}. Update the narration.`);
        await t.highlight(t.$('.ts-work .ts-callout.warn'), '', { soft: true, pad: 3 });
      } },
    { id: 'c3', say: 'That is why its delay per trip looks, if anything, lower than without the crash in episode seven. The row of vehicles waiting to enter shows what really happened.',
      async do(t) {
        const d = await cell(t, 'mean_delay_s', 'crash on Roeland Street');
        if (!(d.mean < 140)) throw new Error(`Fixed-time delay is ${d.mean} s: update the narration.`);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work table.wide tr:has(td:text-is("Waiting to enter at the end"))'), 'Waiting to enter', { place: 'above', pad: 2 });
      } },
    { id: 'c4', say: 'Actuated control and max-pressure keep the traffic moving. They complete about as many trips as without the crash, leave nobody waiting, and their delay per trip rises by only a few seconds. They give the time the crash takes away to the approaches where the queues are.',
      async do(t) {
        for (const [v, lo, hi] of [['Actuated', 52, 64], ['Max-pressure', 43, 54]]) {
          const [d, n, w] = [await cell(t, 'mean_delay_s', v), await cell(t, 'trips', v), await cell(t, 'waiting', v)];
          if (!(d.mean > lo && d.mean < hi && n.mean > 1050 && w.mean < 1)) throw new Error(`${v} changed: ${d.mean} s, ${n.mean} trips, ${w.mean} waiting. Update the narration.`);
        }
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work table.wide tr:has(td:text-is("Trips completed"))'), 'Trips completed', { place: 'above', pad: 2 });
      } },
    { id: 'c5', say: 'The notes also say that one vehicle per run was teleported. With just one, the averages are hardly affected.',
      async do(t) {
        const tp = await t.eval(w => w.work.result.table.find(x => x.metric === 'teleports').groups.map(g => g.mean));
        if (tp.some(x => x > 1.5)) throw new Error(`Teleports changed: ${tp}. Update the narration.`);
        await t.clearHighlights();
      } },

    { id: 'outro', say: 'So: try incidents live to explore, keep the ones worth studying as scenarios, and compare strategies on them over several seeds, reading the trips completed and the vehicles left waiting, as well as the averages. In the final episode, we write a control algorithm of our own, and test it against these.',
      async do(t) {
        await t.wait(4000);
        await t.card(card('Next · Episode 9', 'Improving control algorithms', '<ul><li>The control adapter protocol (CAP)</li><li>Writing an adapter with the Python SDK, and the Gymnasium environment</li><li>Testing a new algorithm against the baseline</li></ul>'));
      },
      hold: 2500 },
  ],
};
