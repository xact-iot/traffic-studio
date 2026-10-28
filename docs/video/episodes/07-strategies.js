// Episode 7: other control strategies, compared with the baseline over
// several seeds. Starts from the network as episode 6 left it (version 5,
// scenario "AM peak baseline" with no variants).
//
// A batch of the baseline and four built-in strategies over seeds 1-5
// (tried while writing this episode), mean delay per trip: fixed time
// about 141 s; actuated about 55 s (-61%) and max-pressure about 46 s
// (-67%), both completing about 7% more trips; SCATS-style about 151 s
// (+7%); SCOOT-style about 131 s (-7%) but with about 5% fewer trips. All
// significant. No teleports to speak of; emissions are not recorded. The
// script checks these before narrating them.
'use strict';

const NAME = 'Cape Town CBD';
const VARIANTS = [['Actuated', 'actuated'], ['Max-pressure', 'max_pressure'], ['SCATS-style', 'ds_split'], ['SCOOT-style', 'cyclic_optimizer']];
const BATCH = 'Strategies, seeds 1 to 5';

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
const scTab = name => `.ts-work [data-act=sc-tab][data-id=${name}]`;
// Waits for a condition in the page, failing after three minutes so a
// broken step stops the build instead of hanging it.
const until = (t, fn, arg, deadline = Date.now() + 180000) => t.eval(fn, arg).then(ok => {
  if (ok) return true;
  if (Date.now() > deadline) throw new Error('Timed out waiting for: ' + fn.toString().slice(0, 120));
  return new Promise(r => setTimeout(r, 400)).then(() => until(t, fn, arg, deadline));
});
// The comparison table's cell for a measure and a column (0 is the baseline).
const cell = (t, metric, col) => t.eval((w, [m, c]) => {
  const row = w.work.result.table.find(r => r.metric === m);
  return row && row.groups[c];
}, [metric, col]);

module.exports = {
  id: '07-strategies',
  title: 'Changing the control strategy and comparing results',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, name) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episodes 1 to 6 first.`;
      if (n.active_version !== 5) return `The network is at version ${n.active_version}, not 5: rebuild episodes 1 to 6.`;
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      // Remove earlier batches with their runs, and saved comparisons.
      for (const b of (await w.api.call('list_batches', { network_id: n.id })).batches || []) {
        if (b.state === 'queued' || b.state === 'running') await w.api.call('cancel_batch', { id: b.id });
        await w.api.call('delete_batch', { id: b.id }).catch(() => {});
      }
      for (const c of (await w.api.call('list_comparisons', { network_id: n.id })).comparisons || []) await w.api.call('delete_comparison', { id: c.id });
      await w.openNetwork(n.id);
      // Scenarios from later episodes (the crash scenario).
      for (const s of w.detail.scenarios.filter(s => s.name !== 'AM peak baseline')) await w.api.call('delete_scenario', { id: s.id, delete_runs: true });
      await w.openNetwork(n.id);
      const sc = w.detail.scenarios[0];
      if (sc.name !== 'AM peak baseline') return 'The baseline scenario is missing: rebuild episodes 1 to 6.';
      if ((sc.variants || []).length || sc.control?.default && sc.control.default !== 'fixed_time') {
        await w.api.call('update_scenario', { id: sc.id, revision: sc.revision, changes: { variants: [], control: { ...sc.control, default: 'fixed_time' } } });
        await w.openNetwork(n.id);
      }
      if (!(w.detail.runs || []).some(r => r.state === 'completed')) return 'There is no baseline run: build episode 6 first.';
      if (!w.layers.intersections) { w.layers.intersections = true; w.updateZoomLayers(); w.renderLayers(); }
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.92200, 18.42250], 15.25, { animate: false });
      return '';
    }, NAME);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 7', 'Changing the control strategy and comparing results', '<p>Trying other strategies against the baseline, and telling a real difference from luck</p>'));
  },

  steps: [
    { id: 'intro', say: 'We have a fixed-time baseline, and we know how to read a run. Now the real question: would a different control strategy do better? Answering that fairly takes more than one run, so in this episode we set up the strategies, run them all over several seeds, and compare them properly.' },

    { id: 'ctl1', say: 'Control is part of the scenario. Open the scenario editor, and the Control tab. The default controller applies to every intersection.',
      async do(t) {
        await t.wait(2000); await t.hideCard();
        await t.menu('Simulate', 'Scenario editor');
        await t.$(scTab('control')).waitFor();
        await t.click(t.$(scTab('control')));
        await t.wait(800);
        await t.highlight(t.$('.ts-work [data-bind="control.default"]'), 'Default controller', { place: 'right', pad: 3 });
      } },
    { id: 'ctl2', say: 'Below, you can give individual intersections a different controller, for example to try a strategy along one corridor only.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-work .sc-assign-to'), 'Per intersection', { place: 'right', pad: 3 }); } },
    { id: 'ctl3', say: 'Open About the built-in strategies. Actuated control extends each green while vehicles keep arriving, and skips stages nobody is waiting for. Max-pressure serves whichever stage has the most traffic waiting. The SCATS-style controller measures how fully each green is used, and adjusts the splits and the cycle every cycle. And the SCOOT-style controller makes small, frequent changes to splits, cycle and offsets.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('.ts-work details summary:text-is("About the built-in strategies")'));
        await t.wait(800);
        await t.highlight(t.$('.ts-work details[open]'), '', { soft: true, pad: 3 });
      } },
    { id: 'ctl4', say: 'These are open approximations of the published principles, for comparison studies. They are not the commercial products.' },
    { id: 'ctl5', say: 'All of them depend on the detectors we checked in episode four. A stage whose traffic has no detector is put on recall: it is always served, with at least its plan green, because the controller cannot see whether anyone is waiting.',
      async do(t) { await t.clearHighlights(); } },

    { id: 'var1', say: 'We will not change the baseline itself. Instead, add each strategy as a variant, on the Variants tab. A variant is the same scenario, with different control.',
      async do(t) {
        await t.click(t.$('.ts-work details[open] summary'), { ms: 500 });
        await t.click(t.$(scTab('variants')));
        await t.wait(800);
      } },
    { id: 'var2', say: 'Add four variants: actuated, max-pressure, SCATS-style, and SCOOT-style, each with its controller.',
      async do(t) {
        for (let i = 0; i < VARIANTS.length; i++) {
          const [name, ctl] = VARIANTS[i];
          await t.click(t.$('[data-act=sc-add-variant]'), { ms: i ? 400 : 700 });
          await t.wait(300);
          await t.type(t.$(`.ts-work [data-bind="variants.${i}.name"]`), name, { delay: 40 });
          const sel = t.$(`.ts-work [data-bind="variants.${i}.control.default"]`);
          await t.moveTo(sel, 400); await sel.selectOption(ctl); await t.wait(300);
        }
      } },
    { id: 'var3', say: 'Save. The baseline\'s own control is still fixed time; the variants are only used when we run a batch.',
      async do(t) {
        await t.click(t.$('[data-act=sc-save]'));
        await until(t, (w, n) => (w.work?.view?.variants || []).length === n, VARIANTS.length);
        await t.wait(800);
        await t.click(t.$('[data-act=w-close]'));
      } },

    { id: 'b1', say: 'Now open Simulate, Run batch. A batch runs every variant over a list of seeds, headless and as fast as the machine allows.',
      async do(t) { await t.menu('Simulate', 'Run batch'); await t.$('.ts-work [data-act=batch-start]').waitFor(); await t.wait(600); } },
    { id: 'b2', say: 'Why several seeds? Each seed is one possible morning, and two mornings differ a little even with the same signals. With five seeds, we can see how large that spread is, and whether a difference between strategies is bigger than it.',
      async do(t) { await t.type(t.$('.ts-work [name=seeds]'), '1-5'); await t.highlight(t.$('.ts-work [name=seeds]'), '', { pad: 3 }); } },
    { id: 'b3', say: 'Keep the scenario\'s own control and all four variants ticked. Every variant runs with the same five seeds, so each strategy faces exactly the same five mornings. These are called common random numbers, and they make the comparison much sharper.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-work [name=variant]').locator('xpath=ancestor::span[1]'), '', { soft: true, pad: 3 }); } },
    { id: 'b4', say: 'Name the batch, and queue it: five strategies, times five seeds, is twenty-five runs.',
      async do(t) {
        await t.clearHighlights();
        await t.type(t.$('.ts-work [name=name]'), BATCH, { delay: 40 });
        await t.click(t.$('.ts-work [data-act=batch-start]'));
        await t.$('.ts-work .ts-batch').waitFor();
      } },
    { id: 'b5', say: 'The batch shows its progress, and an estimate of the time left. It takes a few minutes here.',
      async do(t) {
        await t.highlight(t.$('.ts-work .ts-batch'), '', { soft: true, pad: 3 });
        await t.wait(5000);
        await t.clearHighlights();
        await t.skipUntil(() => t.eval(w => (w.work?.list || []).some(b => b.state === 'completed' && b.done === 25)));
        await t.wait(800);
      } },

    { id: 'c1', say: 'All twenty-five runs are done. Press Compare.',
      async do(t) {
        await t.click(t.$('.ts-work [data-act=batch-compare]'));
        await until(t, w => !!w.work?.result);
        await t.wait(800);
      } },
    { id: 'c2', say: 'Each column is a strategy, and each value is the mean over the five seeds, plus or minus a ninety-five percent confidence interval. Under it is the change from the baseline in the first column. A star means the difference is statistically significant; n s means it is not.',
      async do(t) {
        const groups = await t.eval(w => w.work.result.groups.map(g => g.run_ids.length));
        if (groups.length !== 5 || groups.some(n => n !== 5)) throw new Error(`Expected five groups of five runs, got ${groups}.`);
        await t.highlight(t.$('.ts-work table.wide'), '', { soft: true, pad: 3 });
      } },
    { id: 'c3', say: 'Start with the notes above the table. Three of them are about traffic served. Fixed time, and the SCATS-style and SCOOT-style controllers, completed fewer trips than max-pressure, and left vehicles waiting to enter the network. That traffic is missing from their averages, which flatters them, so keep it in mind as you read on. The last note says emissions were not recorded; turn them on in the scenario if you need CO two and fuel, but the runs are slower.',
      async do(t) {
        const warn = await t.eval(w => w.work.result.warnings);
        const want = [/^AM peak baseline completed \d+% fewer trips than AM peak baseline · Max-pressure and left \d+ vehicles waiting/, /^AM peak baseline · SCATS-style completed \d+% fewer trips than .*Max-pressure/, /^AM peak baseline · SCOOT-style completed \d+% fewer trips than .*Max-pressure/, /^Emissions were not recorded/];
        if (warn.length !== want.length || want.some((re, i) => !re.test(warn[i]))) throw new Error(`Warnings changed: ${warn.join(' | ')}. Update the narration.`);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work .ts-callout.warn'), '', { soft: true, pad: 3 });
      } },
    { id: 'c4', say: 'Now the delay per trip. The baseline is about a hundred and forty seconds. Actuated control cuts it to about fifty-five, and max-pressure to about forty-five, and both complete more trips, too: fewer vehicles are left waiting to enter.',
      async do(t) {
        const [b, a, m] = [await cell(t, 'mean_delay_s', 0), await cell(t, 'mean_delay_s', 1), await cell(t, 'mean_delay_s', 2)];
        const [ta, tm] = [await cell(t, 'trips', 1), await cell(t, 'trips', 2)];
        if (!(b.mean > 130 && b.mean < 150 && a.mean > 48 && a.mean < 62 && m.mean > 40 && m.mean < 52 && a.significant && m.significant))
          throw new Error(`Delays changed: ${b.mean}, ${a.mean}, ${m.mean}. Update the narration.`);
        if (!(ta.diff > 0 && ta.significant && tm.diff > 0 && tm.significant)) throw new Error('Actuated and max-pressure no longer complete more trips: update the narration.');
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work table.wide tr:nth-child(3)'), 'Mean delay per trip', { place: 'above', pad: 2 });
      } },
    { id: 'c5', say: 'Why such a large difference? This morning, many approaches are lightly used. A fixed-time plan gives every stage its green every cycle, whether anyone is waiting or not. The responsive strategies skip those stages, and give the time to traffic that is actually there.' },
    { id: 'c6', say: 'The other two are much closer to the baseline. The SCATS-style controller has about seven percent more delay, and the SCOOT-style controller about seven percent less. But look at its trips: it completed about five percent fewer, so part of that gain is traffic it did not let in. Both still run every stage in every cycle, and adapt slowly, so a well-tuned fixed-time plan is hard for them to beat. That is why we built a good baseline in episode five.',
      async do(t) {
        const [s, o, ot] = [await cell(t, 'mean_delay_s', 3), await cell(t, 'mean_delay_s', 4), await cell(t, 'trips', 4)];
        if (!(s.diff_pct > 3 && s.diff_pct < 12 && s.significant && o.diff_pct < -3 && o.diff_pct > -12 && o.significant && ot.diff_pct < -3 && ot.diff_pct > -7))
          throw new Error(`SCATS/SCOOT changed: ${s.diff_pct}%, ${o.diff_pct}%, trips ${ot.diff_pct}%. Update the narration.`);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work table.wide tr:nth-child(7)'), 'Trips completed', { place: 'above', pad: 2 });
      } },
    { id: 'g1', say: 'Below the table, the network delay over the morning, one line per strategy, and the spread of trip times. The responsive strategies have fewer long trips.',
      async do(t) {
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work .ts-subh:has-text("over time") + svg.ts-chart'), '', { soft: true, pad: 3 });
        await t.wait(4000);
        await t.clearHighlights();
        await t.highlight(t.$('.ts-work .ts-subh:has-text("Trip travel time") + svg.ts-chart'), '', { soft: true, pad: 3 });
      } },
    { id: 'd1', say: 'Finally, the difference map. Tick it, choose max-pressure, and show the map beside the comparison. Turn off the intersection markers under Layers, so they do not hide the links. Each link is now coloured by its change in travel time from the baseline: green is faster, red is slower.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('.ts-work [data-change=cmp-diff]'));
        await t.wait(600);
        const sel = t.$('.ts-work [data-change=cmp-diff-key]');
        await t.moveTo(sel, 600);
        await sel.selectOption({ label: 'AM peak baseline · Max-pressure' });
        await t.wait(800);
        await t.click(t.$('[data-act=w-dock]'));
        await t.wait(800);
        await t.click(t.$('input[data-layer=intersections]'));
        await t.wait(600);
        // Fit the signals into the part of the map the docked panel leaves.
        const [bounds, right] = await t.eval(w => {
          const lat = w.intersections.map(j => j.lat), lon = w.intersections.map(j => j.lon);
          const m = w.map.getContainer().getBoundingClientRect(), p = w.shadowRoot.querySelector('.ts-work').getBoundingClientRect();
          return [[[Math.min(...lat), Math.min(...lon)], [Math.max(...lat), Math.max(...lon)]], Math.max(0, m.right - p.left)];
        });
        await t.flyToBounds(bounds, 2.5, right);
      } },
    { id: 'd2', say: 'Most of the changes are green. But some links are red: max-pressure is not better everywhere. Those are the places to look at in the results explorer before you trust the headline number.',
      async do(t) {
        const n = await t.eval(w => { const d = w.diffMap || []; return { faster: d.filter(x => x[1] < -10).length, slower: d.filter(x => x[1] > 10).length }; });
        if (!(n.faster > 2 * n.slower && n.slower > 10)) throw new Error(`Difference map changed: ${JSON.stringify(n)}. Update the narration.`);
      } },

    { id: 's1', say: 'Save the comparison with a name, so you can come back to it, and export it as a PDF report for others.',
      async do(t) {
        await t.type(t.$('.ts-work [data-form=cmp-save] [name=name]'), 'AM peak: strategies', { delay: 40 });
        await t.click(t.$('.ts-work [data-act=cmp-save]'));
        await until(t, w => (w.work?.saved || []).length > 0);
        await t.highlight(t.$('.ts-work [data-act=cmp-report]'), 'PDF report', { pad: 3 });
      } },
    { id: 'trust', say: 'Before you announce a winner, remember what these numbers are. They are five mornings with uncalibrated demand, so they rank the strategies for this network, rather than forecast real savings. And they are one level of traffic: run the batch again with heavier demand, to see whether the ranking holds when the streets are full.',
      async do(t) { await t.clearHighlights(); } },

    { id: 'outro', say: 'So: add strategies as variants, run them over the same seeds, and read the data-quality notes and the confidence intervals before the headline numbers. Next time, we add incidents, and see how each strategy copes when something goes wrong.',
      async do(t) {
        await t.wait(4000);
        await t.card(card('Next · Episode 8', 'Incidents', '<ul><li>Planning incidents in a scenario</li><li>Adding them live during a run</li><li>Saving a live experiment as a scenario, and measuring the effect</li></ul>'));
      },
      hold: 2500 },
  ],
};
