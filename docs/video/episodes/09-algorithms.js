// Episode 9: writing a control algorithm of our own, connecting it over
// the Control Adapter Protocol, and testing it against the baseline.
// Starts from the network as episode 8 left it (version 5, scenario "AM
// peak baseline" with the four strategy variants). Needs the harness's
// development NATS server (TRAFFIC_DEV_NATS, see ../README.md).
//
// The adapter is docs/video/adapters/most_waiting.py; the cards show its
// own code. Over seeds 1-5 (tried while writing this episode) it cuts the
// mean delay per trip from about 141 s to about 77 s and leaves nobody
// waiting to enter, while the built-in max-pressure reaches about 46 s.
// The script checks these before narrating them.
'use strict';
const fs = require('fs');
const path = require('path');
const { spawn, execSync } = require('child_process');

const NAME = 'Cape Town CBD';
const ID = 'most_waiting';
const ROOT = path.join(__dirname, '../../..');
const ADAPTER = 'docs/video/adapters/most_waiting.py';
const BATCH = 'My adapter, seeds 1 to 5';
const NATS = { url: 'nats://127.0.0.1:4223', user: 'app:traffic_cap_dev', password: 'dev' };

const esc = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
// Python with comments and strings coloured, for the code cards.
const python = lines => lines.map(l => {
  const hash = l.indexOf('  # ') >= 0 ? l.indexOf('  # ') : (l.trimStart().startsWith('#') ? l.indexOf('#') : -1);
  const code = hash >= 0 ? l.slice(0, hash) : l, note = hash >= 0 ? l.slice(hash) : '';
  // One pass, so keywords inside strings (or inside the spans added) stay as they are.
  return esc(code).replace(/("[^"]*")|\b(class|def|for|in|if|elif|else|return|continue|not|or|and|lambda|from|import)\b/g,
    (m, str, kw) => str ? `<span class="s">${str}</span>` : `<span class="k">${kw}</span>`)
    + (note ? `<span class="c">${esc(note)}</span>` : '');
}).join('\n');
// Lines of the adapter from the line starting `from` to the line starting
// `to`, with the block starting `skip` (and its body) shown as one line.
const excerpt = (from, to, skip, note) => {
  const src = fs.readFileSync(path.join(ROOT, ADAPTER), 'utf8').split('\n');
  const a = src.findIndex(l => l.trimStart().startsWith(from)), b = src.findIndex((l, i) => i > a && l.trimStart().startsWith(to));
  if (a < 0 || b < 0) throw new Error(`The adapter no longer has ${from} … ${to}: update the episode.`);
  let out = src.slice(a, b + 1);
  if (skip) {
    const s = out.findIndex(l => l.trimStart().startsWith(skip)), indent = out[s].search(/\S/);
    let e = s + 1;
    while (e < out.length && out[e].search(/\S/) > indent) e++;
    out = [...out.slice(0, s), ' '.repeat(indent) + '...  # ' + note, ...out.slice(e)];
  }
  const cut = Math.min(...out.filter(l => l.trim()).map(l => l.search(/\S/)));
  return out.map(l => l.slice(cut));
};
const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
const codeCard = (kicker, title, lines, size = 19) => `<div class="kicker">${kicker}</div><h1 class="small">${title}</h1><pre style="font-size:${size}px">${python(lines)}</pre>`;
const scTab = name => `.ts-work [data-act=sc-tab][data-id=${name}]`;
// Waits for a condition in the page, failing after three minutes so a
// broken step stops the build instead of hanging it.
const until = (t, fn, arg, deadline = Date.now() + 180000) => t.eval(fn, arg).then(ok => {
  if (ok) return true;
  if (Date.now() > deadline) throw new Error('Timed out waiting for: ' + fn.toString().slice(0, 120));
  return new Promise(r => setTimeout(r, 400)).then(() => until(t, fn, arg, deadline));
});
const cell = (t, metric, ending) => t.eval((w, [m, e]) => {
  const r = w.work.result, i = r.groups.findIndex(g => g.label.endsWith(e));
  return r.table.find(x => x.metric === m).groups[i];
}, [metric, ending]);

let adapter = null;
const stopAdapter = () => { try { execSync(`pkill -f ${path.basename(ADAPTER)}`); } catch { /* none running */ } };
process.on('exit', () => { if (adapter) adapter.kill(); });

module.exports = {
  id: '09-algorithms',
  title: 'Improving control algorithms',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    stopAdapter();
    const problem = await t.eval(async (w, [name, id]) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episodes 1 to 8 first.`;
      if (n.active_version !== 5) return `The network is at version ${n.active_version}, not 5: rebuild episodes 1 to 8.`;
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      const ad = await w.api.call('list_adapters');
      if (!ad.dev_nats) return 'The harness has no development NATS server: start it with TRAFFIC_DEV_NATS (see docs/video/README.md).';
      for (const a of ad.adapters || []) await w.api.call('delete_adapter', { id: a.id });
      for (const b of (await w.api.call('list_batches', { network_id: n.id })).batches || []) {
        if (b.state === 'queued' || b.state === 'running') await w.api.call('cancel_batch', { id: b.id });
        await w.api.call('delete_batch', { id: b.id }).catch(() => {});
      }
      for (const c of (await w.api.call('list_comparisons', { network_id: n.id })).comparisons || []) await w.api.call('delete_comparison', { id: c.id });
      await w.openNetwork(n.id);
      for (const s of w.detail.scenarios.filter(s => s.name !== 'AM peak baseline')) await w.api.call('delete_scenario', { id: s.id, delete_runs: true });
      for (let k = 0; k < 20; k++) {
        await w.openNetwork(n.id);
        const runs = (w.detail.runs || []).filter(r => !['queued', 'starting', 'running', 'paused'].includes(r.state));
        if (!runs.length) break;
        for (const r of runs) await w.api.call('delete_run', { id: r.id }).catch(() => {});
      }
      await w.openNetwork(n.id);
      const sc = w.detail.scenarios[0];
      if (sc.name !== 'AM peak baseline') return 'The baseline scenario is missing: rebuild episodes 1 to 8.';
      const builtin = (sc.variants || []).filter(v => !v.control?.default || !v.control.default.startsWith(id));
      if (builtin.length !== 4) return 'The baseline does not have the four strategy variants: build episode 7 first.';
      if (builtin.length !== (sc.variants || []).length) {
        await w.api.call('update_scenario', { id: sc.id, revision: sc.revision, changes: { variants: builtin } });
        await w.openNetwork(n.id);
      }
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.92200, 18.42250], 15.25, { animate: false });
      return '';
    }, [NAME, ID]);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 9', 'Improving control algorithms', '<p>Writing a control strategy of your own, connecting it, and testing it against the baseline</p>'));
  },

  steps: [
    { id: 'intro', say: 'The built-in strategies are a starting point. To try your own ideas, whether a new rule of thumb or a learning controller, you write a control adapter: a small program that Traffic Studio consults every second of a run. In this final episode, we write one in Python, connect it, and test it against the baseline.' },
    { id: 'cap1', say: 'Adapters speak the Control Adapter Protocol, CAP. When a run starts, Traffic Studio describes the intersections: their signal groups, stages, detectors and neighbours. Then, every control interval, it sends a tick with each intersection\'s stage and detector readings, and the adapter answers with commands, such as: go to stage two.',
      async do(t) {
        await t.wait(1500);
        await t.card(card('The Control Adapter Protocol', 'Describe, then tick and command', `<ul>
          <li><b>describe</b>, when a run starts: signal groups, stages, detectors, neighbours, timing</li>
          <li><b>tick</b>, every control interval: stages, signal aspects, detector counts and presence</li>
          <li><b>commands</b> in reply: go to stage, hold, extend, set plan, release</li>
          <li><b>end</b>, when the run finishes</li></ul><p style="margin-top:22px">Every command passes the safety supervisor: minimum and maximum greens, intergreens and permitted stage moves.</p>`));
      } },
    { id: 'cap2', say: 'Every command passes the safety supervisor, which enforces minimum and maximum greens, intergreens and the permitted stage moves. So an adapter chooses stages, but it can never produce an unsafe signal sequence.' },

    { id: 'reg1', say: 'First, register the adapter. Open Control, Control adapters, give it an ID, a name and a description, and click Register.',
      async do(t) {
        await t.hideCard();
        await t.menu('Control', 'Control adapters');
        await t.$('.ts-work [data-form=ad-new] [name=id]').waitFor();
        await t.type(t.$('.ts-work [data-form=ad-new] [name=id]'), ID, { delay: 50 });
        await t.type(t.$('.ts-work [data-form=ad-new] [name=name]'), 'Most waiting first', { delay: 40 });
        await t.type(t.$('.ts-work [data-form=ad-new] [name=description]'), 'Serves the stage with the most waiting traffic', { delay: 25 });
        await t.click(t.$('.ts-work [data-act=ad-create]'));
        await until(t, w => !!w.work?.created?.key);
        await t.wait(600);
      } },
    { id: 'reg2', say: 'The Studio shows the adapter\'s key once: keep it like a password. In production, the adapter connects through the platform\'s message bus, with its own account, which you set up from the block shown here.',
      async do(t) { await t.highlight(t.$('.ts-work .ts-callout'), '', { soft: true, pad: 3 }); } },
    { id: 'reg3', say: 'On a development machine, the harness runs its own message server, and the panel shows how to reach it.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ts-work .ts-callout:has-text("Development")'), '', { soft: true, pad: 3 }); } },

    { id: 'code1', say: 'Now the adapter itself. The idea is simple: serve the stage with the most traffic waiting. When a run starts, we read each intersection from the describe message, and note which detectors see the traffic of each stage.',
      async do(t) {
        await t.clearHighlights();
        await t.card(codeCard('most_waiting.py · when a run starts', 'Which detectors see each stage', excerpt('class Junction:', 'self.taken = False')));
      } },
    { id: 'code2', say: 'A stage with traffic that no detector covers, we treat as always waiting. Without that rule, it would never be served: a lesson the built-in strategies taught us too.' },
    { id: 'code3', say: 'Every tick, we count what each stage\'s detectors see. After minimum green, an intersection keeps its stage while traffic keeps coming, then moves to the stage with the most waiting. And to be fair to light approaches, a stage that has waited ninety seconds goes next.',
      async do(t) {
        await t.card(codeCard('most_waiting.py · every tick', 'Most waiting first', excerpt('def tick(self, tick):', 'return commands', 'if not j.taken', 'take control with a hold first'), 15));
      } },
    { id: 'code4', say: 'The SDK\'s client does the rest. It says hello with the key, sends heartbeats, and calls our code for every run. Start it with the adapter ID, the key, and the message server\'s address.',
      async do(t) {
        const key = await t.eval(w => w.work.created.key);
        const main = excerpt('if __name__ == "__main__":', 'name="Most waiting first"').concat(['    ...']);
        await t.card(`<div class="kicker">most_waiting.py · connecting</div><h1 class="small">Run it</h1><pre style="font-size:18px">${python(main)}</pre>
          <pre style="font-size:18px"><span class="p">$</span> PYTHONPATH=sdk/python CAP_ADAPTER_ID=${ID} CAP_ADAPTER_KEY=${esc(key.slice(0, 12))}… \\
  NATS_URL=${NATS.url} NATS_USER=${NATS.user} NATS_PASSWORD=${NATS.password} \\
  python3 ${ADAPTER}</pre>`);
        adapter = spawn('python3', ['-u', ADAPTER], {
          cwd: ROOT, stdio: 'ignore',
          env: { ...process.env, PYTHONPATH: 'sdk/python', CAP_ADAPTER_ID: ID, CAP_ADAPTER_KEY: key, NATS_URL: NATS.url, NATS_USER: NATS.user, NATS_PASSWORD: NATS.password },
        });
      } },
    { id: 'con1', say: 'Back in the Studio, the adapter shows as connected, with its version.',
      async do(t) {
        await t.hideCard();
        await until(t, async (w, id) => { await w.workLoaders.adapters.call(w); return w.work.data.adapters.some(a => a.id === id && a.health?.connected); }, ID);
        await t.wait(500);
        await t.highlight(t.$('.ts-work table.wide tr:has-text("most_waiting")'), 'Connected', { place: 'above', pad: 2 });
      } },

    { id: 'var1', say: 'Add it as a variant of the baseline, as we did with the built-in strategies: in the scenario editor, Variants, Add variant, and choose the adapter as its controller. Save.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
        await t.wait(600);
        // Open the editor, trying the menu again if a click went astray.
        for (let k = 0; ; k++) {
          await t.menu('Simulate', 'Scenario editor');
          try { await t.$(scTab('variants')).waitFor({ timeout: 5000 }); break; } catch (e) { if (k) throw e; }
        }
        await t.click(t.$(scTab('variants')));
        await t.wait(600);
        await t.click(t.$('[data-act=sc-add-variant]'));
        await t.wait(300);
        await t.type(t.$('.ts-work [data-bind="variants.4.name"]'), 'My adapter', { delay: 40 });
        const sel = t.$('.ts-work [data-bind="variants.4.control.default"]');
        await t.moveTo(sel, 500); await sel.selectOption(ID); await t.wait(500);
        await t.click(t.$('[data-act=sc-save]'));
        await until(t, w => (w.work?.view?.variants || []).length === 5);
        await t.wait(600);
        await t.click(t.$('[data-act=w-close]'));
      } },
    { id: 'b1', say: 'Then run a batch over seeds one to five, with fixed time, our adapter, and max-pressure, the best of the built-in strategies.',
      async do(t) {
        await t.menu('Simulate', 'Run batch');
        await t.$('.ts-work [data-act=batch-start]').waitFor();
        await t.type(t.$('.ts-work [name=seeds]'), '1-5');
        for (const v of ['Actuated', 'SCATS-style', 'SCOOT-style']) await t.click(t.$(`.ts-work [name=variant][value="${v}"]`), { ms: 450 });
        await t.type(t.$('.ts-work [name=name]'), BATCH, { delay: 40 });
        await t.click(t.$('.ts-work [data-act=batch-start]'));
        await t.$('.ts-work .ts-batch').waitFor();
        await t.wait(3000);
        await t.skipUntil(() => t.eval(w => (w.work?.list || []).some(b => b.state === 'completed' && b.done === 15)));
        await t.wait(800);
        await t.click(t.$('.ts-work [data-act=batch-compare]'));
        await until(t, w => !!w.work?.result);
        await t.wait(800);
      } },
    { id: 'c1', say: 'Our first version cuts the mean delay per trip from about a hundred and forty seconds to about seventy-five. It completes more trips, and leaves nobody waiting to enter. A real improvement on the baseline.',
      async do(t) {
        const [b, m, mw, mt] = [await cell(t, 'mean_delay_s', 'AM peak baseline'), await cell(t, 'mean_delay_s', 'My adapter'), await cell(t, 'waiting', 'My adapter'), await cell(t, 'trips', 'My adapter')];
        if (!(b.mean > 135 && b.mean < 147 && m.mean > 70 && m.mean < 82 && m.significant && mw.mean < 1 && mt.diff > 0))
          throw new Error(`Adapter results changed: ${b.mean} s, ${m.mean} s, ${mw.mean} waiting, ${mt.diff} trips. Update the narration.`);
        await t.highlight(t.$('.ts-work table.wide tr:has(td:has-text("Mean delay per trip"))'), 'Mean delay per trip', { place: 'above', pad: 2 });
      } },
    { id: 'c2', say: 'But max-pressure, at about forty-five seconds, is still clearly better. That is the honest answer a fair comparison gives, and the starting point for the next version: tune the ninety-second rule, weigh the queue rather than counting vehicles, or coordinate with the neighbours.',
      async do(t) {
        const p = await cell(t, 'mean_delay_s', 'Max-pressure');
        if (!(p.mean > 40 && p.mean < 52)) throw new Error(`Max-pressure is ${p.mean} s: update the narration.`);
      } },
    { id: 'c3', say: 'Runs are synchronized in lockstep: the simulation waits for every answer, so results are reproducible. If an adapter misses its deadline three times, its intersections fall back to their plans, and the run says so.',
      async do(t) { await t.clearHighlights(); } },

    { id: 'next1', say: 'Two tools help with the next version. Every run with an adapter records its exchange, and you can replay the recording against your new code without the service, to see where its decisions change. And for learning controllers, the SDK includes a Gymnasium environment: reset starts a run, step sends your action, and the reward is the queue or the waiting time.',
      async do(t) {
        // Replay the newest recording of this adapter, as a viewer would.
        const recs = execSync(`ls -t ${path.join(ROOT, 'data-dev')}/*/*/networks/*/runs/*/outputs/cap-${ID}.jsonl.gz`).toString().trim().split('\n');
        const out = execSync(`python3 ${ADAPTER} --replay ${recs[0]}`, { cwd: ROOT, env: { ...process.env, PYTHONPATH: 'sdk/python' } }).toString().trim();
        if (!/^\d+ ticks replayed; 0 differ/.test(out)) throw new Error(`Replay says: ${out}`);
        await t.wait(1500);
        await t.card(`<div class="kicker">Next steps</div><h1 class="small">Replay, and reinforcement learning</h1>
          <pre style="font-size:18px"><span class="c"># Replay a run's recorded exchange against your code, without the service</span>
<span class="p">$</span> python3 ${ADAPTER} --replay cap-${ID}.jsonl.gz
${esc(out)}</pre>
          <pre style="font-size:18px">${python(['from traffic_studio.gym import TrafficSignalEnv', '', 'env = TrafficSignalEnv(studio, scenario_id, adapter_id="rl", adapter_key=key,', '                       nats_url=url, nats_user=user, nats_password=password, reward="queue")', 'obs, info = env.reset()  # starts a headless lockstep run', 'obs, reward, done, truncated, info = env.step(action)  # a stage per intersection'])}</pre>`);
      } },
    { id: 'next2', say: 'Whatever you build, test it the same way: register it, add it as a variant, and compare it with the baseline and the built-in strategies over several seeds, reading the notes before the averages.' },

    { id: 'outro', say: 'That completes the series: from an empty map, through the road network, intersections and detectors, to a baseline, control strategies, incidents, and an algorithm of your own. Everything is reproducible, so build on it: calibrate the demand with real counts, and put your ideas to a fair test.',
      async do(t) {
        await t.wait(1500);
        await t.card(card('Traffic Studio tutorials', 'Thank you for watching', `<ul>
          <li>1 · Choosing and importing an area · 2 · Fixing the road geometry · 3 · Intersections</li>
          <li>4 · Detectors · 5 · Scenarios and a baseline · 6 · Running a simulation</li>
          <li>7 · Comparing control strategies · 8 · Incidents · 9 · Improving control algorithms</li></ul>`));
        if (adapter) { adapter.kill(); adapter = null; }
      },
      hold: 3000 },
  ],
};
