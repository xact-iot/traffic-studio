// Episode 4: detectors, at Riebeek Street / Long Street. Starts from the
// network as episode 3 published it (version 3, no draft).
//
// The import placed, on every approach lane, a 20 m stop-line lane-area
// detector (E2) and, where the lane is at least 45 m long, an advance loop
// (E1) 40 m before the stop line. Riebeek Street south-eastbound is only
// 22 m long here, so it has stop-line zones and no advance loops.
// Detector rows (index): Riebeek NW-bound SL/AD lanes 0-1 (0-3), Long
// Street SL/AD lanes 0-2 (4-9), Riebeek SE-bound SL lanes 0-1 (10-11).
'use strict';

const NAME = 'Cape Town CBD';
const ISECT = 'Riebeek Street / Long Street';
const AT = [-33.919439, 18.42244];
const VIEW = [-33.91928, 18.42262];
const LONG_AD1 = [-33.919104, 18.42281], LONG_SL1 = [-33.9193, 18.422594];

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
const tab = name => `.ts-work [data-act=ie-tab][data-id=${name}]`;
const row = i => `.ts-work .ts-tabpane .ts-table tr:nth-child(${i + 2})`;
const field = (i, f) => `.ts-work [data-bind="detectors.${i}.${f}"]`;

module.exports = {
  id: '04-detectors',
  title: 'Detectors',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, [name, isect]) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episodes 1 to 3 first.`;
      if (n.active_version < 3) return 'The network has no published version 3: build episode 3 first.';
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      await w.openNetwork(n.id);
      const s = w.intersections.find(i => i.name === isect);
      const i = await w.api.call('get_intersection', { network_id: n.id, version: 0, id: s.id });
      if (!i.verified || i.detectors.length !== 12 || i.detectors[7].id !== 'AD_426101380#4_1') return `${isect} is not as episode 3 left it: rebuild episodes 1 to 3.`;
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.9200, 18.4210], 15.5, { animate: false });
      return '';
    }, [NAME, ISECT]);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 4', 'Detectors', '<p>What the controllers can see, and making it match the street</p>'));
  },

  steps: [
    { id: 'intro', say: 'A controller only knows what its detectors tell it. In the simulation, detectors measure exactly where you put them, so if they are in the wrong place, or there are more of them than on the street, an actuated or adaptive strategy will look better, or worse, than it ever could in reality.' },
    { id: 'why1', say: 'What each strategy needs is different. Fixed-time control ignores detectors altogether. The vehicle-actuated strategy uses them to call stages that have waiting traffic, and to extend a green while vehicles keep arriving.',
      async do(t) { await t.wait(2500); await t.hideCard(); } },
    { id: 'why2', say: 'The Studio\'s SCATS-style and SCOOT-style strategies judge how busy each stage is from the stop-line detectors\' occupancy during green. And max-pressure compares the waiting traffic on each approach.' },

    { id: 'map1', say: 'Zoom in to the Riebeek and Long Street intersection we worked on last time. From zoom seventeen, the detectors are drawn on the map. Blue marks a stop-line detector, purple an advance loop. Hover over one to see its name.',
      async do(t) {
        await t.flyTo(VIEW[0], VIEW[1], 18, 4);
        await t.moveTo(LONG_SL1, 1500);
        await t.wait(1800);
        await t.moveTo(LONG_AD1, 900);
      } },
    { id: 'map2', say: 'The import placed a twenty-metre stop-line zone on every approach lane, and an advance loop forty metres back, where the lane is long enough. The Riebeek Street approach from the north-west is only twenty-two metres long, so it has stop-line zones only.',
      async do(t) { await t.wait(3500); await t.moveTo([-33.91922, 18.42222], 1500); } },

    { id: 'principle', say: 'So what is right? If you are modelling an existing controller, give the model the detectors that are actually on site, where they actually are: take them from the controller\'s configuration or a site survey. If you are testing a new algorithm, place what it needs, but record it, because the result depends on it.' },

    { id: 'open', say: 'Open the intersection, and go to the Detectors tab.',
      async do(t) {
        await t.click(AT, { ms: 900 });
        await t.$('[data-act=open-intersection]').waitFor();
        await t.wait(800);
        await t.click(t.$('[data-act=open-intersection]'));
        await t.$('.ts-schem').waitFor();
        await t.click(t.$(tab('detectors')));
        await t.wait(600);
      } },
    { id: 'types', say: 'Each detector has a type and a purpose. An E1 loop detects vehicles passing a point: it counts them, and shows presence. An E2 lane-area detector covers a length of lane, and measures occupancy and queues along it. E3 measures between an entry and an exit point, and push buttons are for pedestrians.',
      async do(t) { await t.highlight(t.$(field(0, 'type')), 'Type', { place: 'right' }); await t.wait(5000); await t.clearHighlights(); await t.highlight(t.$(field(0, 'purpose')), 'Purpose', { place: 'right' }); } },

    { id: 'move1', say: 'To move a detector, change its position. Positions are measured from the start of the lane, not back from the stop line. This Long Street lane is about fifty-eight metres long, so the advance loop at seventeen point six is forty metres before the stop line.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$(row(7)), '', { soft: true, pad: 2 }); await t.moveTo(t.$(field(7, 'pos_m')), 1200); } },
    { id: 'move2', say: 'Suppose the survey finds the loops forty-five metres back. Enter twelve point six.',
      async do(t) { await t.type(t.$(field(7, 'pos_m')), '12.6'); await t.wait(400); await t.type(t.$(field(9, 'pos_m')), '12.6'); await t.click(t.$('.ts-work .ts-tabpane'), { ms: 400 }); } },
    { id: 'remove', say: 'And if a detector the import created does not exist on the street, say the advance loop in Long Street\'s kerb lane, delete it.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$(row(5)), '', { soft: true, pad: 2 }); await t.wait(1500); await t.click(t.$(`${row(5)} [data-act=ie-del]`)); await t.clearHighlights(); } },

    { id: 'add1', say: 'Adding one works the other way round. Detectors are not only for control: a count detector just past the junction gives you counts to compare with the field, when we calibrate demand later. Click Add detector.',
      async do(t) { await t.click(t.$('[data-act=ie-add-det]')); await t.wait(600); await t.highlight(t.$(row(11)), '', { soft: true, pad: 2 }); } },
    { id: 'add2', say: 'Give it an ID and a name, keep it an E1 loop, set its purpose to exit, and put it on the first lane of Long Street beyond the junction, fifteen metres along. On the street, you would put one in every lane.',
      async do(t) {
        await t.type(t.$(field(11, 'id')), 'EX_213194729#0_0', { delay: 45 });
        await t.type(t.$(field(11, 'name')), 'Long St SW exit L0');
        await t.moveTo(t.$(field(11, 'purpose')), 600); await t.$(field(11, 'purpose')).selectOption('exit'); await t.wait(500);
        await t.moveTo(t.$(field(11, 'lane')), 600); await t.$(field(11, 'lane')).selectOption('213194729#0_0'); await t.wait(500);
        await t.type(t.$(field(11, 'pos_m')), '15');
        await t.click(t.$('.ts-work .ts-tabpane'), { ms: 400 });
        await t.clearHighlights();
      } },

    { id: 'ext1', say: 'One more setting matters a great deal for actuated control: which detectors extend each stage\'s green. If none are chosen, every detector of the stage extends it, including the twenty-metre stop-line zones.',
      async do(t) { await t.click(t.$(tab('stages'))); await t.wait(600); await t.highlight(t.$('.ts-work .ts-tabpane .ts-table tr:nth-child(4) td:nth-child(8)'), 'Extension detectors', { place: 'above', pad: 3 }); } },
    { id: 'ext2', say: 'A vehicle takes over a second to cross a twenty-metre zone, and that time is added to every gap, so the green runs on longer than the gap you set. Real controllers usually extend on loops. For the Long Street stage, tick its two advance loops, and set a three-second gap.',
      async do(t) {
        await t.wait(4000);
        await t.clearHighlights();
        for (const d of ['AD_426101380#4_1', 'AD_426101380#4_2']) {
          await t.click(t.$(`[data-bind-set="stages.2.extension_detectors"][value="${d}"]`), { ms: 700 });
          await t.wait(300);
        }
        await t.type(t.$('[data-bind="stages.2.gap_s"]'), '3');
        await t.click(t.$('.ts-work .ts-tabpane p'), { ms: 400 });
      } },
    { id: 'ext3', say: 'Where an approach has no loops, like Riebeek Street from the north-west, its stop-line zones are all there is.' },

    { id: 'save', say: 'Save to the draft. The Studio checks that every detector fits on its lane, and that every stage refers to detectors that exist.',
      async do(t) {
        await t.click(t.$('[data-act=ie-save]'));
        await t.eval(w => new Promise(done => { const tick = () => w.work?.orig?.detectors?.length === 12 && w.work.orig.detectors.some(d => d.purpose === 'exit') ? done() : setTimeout(tick, 300); tick(); }));
      } },
    { id: 'publish', say: 'Then publish it from the network editor, and look at the map: the advance loops have moved back, the kerb-lane loop is gone, and the new exit detector is just past the junction.',
      async do(t) {
        await t.click(t.$('[data-act=w-close]'));
        await t.wait(600);
        await t.menu('File', 'Network editor');
        await t.click(t.$('[data-act=ne-publish]'));
        await t.eval(w => new Promise(done => { const tick = () => w.network?.active_version >= 4 && !w.network?.draft_version ? done() : setTimeout(tick, 300); tick(); }));
        await t.wait(1000);
        await t.click(t.$('[data-act=w-close]'));
        await t.flyTo(-33.91935, 18.42262, 18.5, 1.5);
        await t.moveTo([-33.91907, 18.42282], 1200);
      } },

    { id: 'outro', say: 'So: find out which detectors the site really has, match their positions, delete the ones that do not exist, add counting detectors where you will want counts, and choose which detectors extend each green. Then repeat for every intersection. Next time, we set up a scenario, and build a sensible fixed-time baseline to compare everything else against.',
      async do(t) {
        await t.wait(8000);
        await t.card(card('Next · Episode 5', 'Scenarios and a baseline fixed-time plan', '<ul><li>Scenario time window, demand and seed</li><li>A sensible fixed-time baseline: cycle, splits and offsets</li><li>Checking it with the optimizer and the green-wave view</li></ul>'));
      },
      hold: 2500 },
  ],
};
