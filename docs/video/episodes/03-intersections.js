// Episode 3: signal groups, the conflict matrix, intergreens and stages,
// at Riebeek Street / Long Street. Starts from the network as episode 2
// published it (version 2, no draft).
//
// The generated design: group A is Riebeek Street north-westbound (through
// and left into Long Street), B is Long Street south-westbound, C is
// Riebeek Street south-eastbound (through and right into Long Street).
// Stages: S1 = A + C (C's right turns filter), S2 = C alone (protected
// right turn), S3 = B. Every pair of groups conflicts.
'use strict';

const NAME = 'Cape Town CBD';
const ISECT = 'Riebeek Street / Long Street';
const AT = [-33.919439, 18.42244];

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
const tab = name => `.ts-work [data-act=ie-tab][data-id=${name}]`;
const groupRow = i => `.ts-work .ts-table tr:nth-child(${i + 2})`;
// A point on a movement's arrow in the diagram (by movement number).
const move = (t, n) => t.onPath(t.$(`.ts-schem path[data-id="${n}"]`));

module.exports = {
  id: '03-intersections',
  title: 'Intersections: signal groups, stages and intergreens',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, [name, isect]) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episodes 1 and 2 first.`;
      if (n.active_version < 2) return 'The network has no published version 2: build episode 2 first.';
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      await w.openNetwork(n.id);
      const s = w.intersections.find(i => i.name === isect);
      const i = await w.api.call('get_intersection', { network_id: n.id, version: 0, id: s.id });
      if (i.signal_groups.length !== 3 || i.verified) return `${isect} has already been edited: rebuild episodes 1 and 2 first.`;
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.9200, 18.4210], 15.5, { animate: false });
      return '';
    }, [NAME, ISECT]);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 3', 'Intersections: signal groups, stages and intergreens', '<p>Reviewing and correcting a signal design in the intersection editor</p>'));
  },

  steps: [
    { id: 'intro', say: 'With the roads checked, we can turn to the signals. The import generated a signal design for every intersection, from the road layout alone. In this episode, we review one, correct it, and mark it as reviewed.' },
    { id: 'terms1', say: 'First, the vocabulary. A movement is one path through the junction, from an incoming lane to an outgoing lane. A signal group is a set of movements that always show the same light, usually because they share one set of signal heads.',
      async do(t) { await t.wait(1500); await t.hideCard(); } },
    { id: 'terms2', say: 'A stage is a set of signal groups that run green together. The intergreen is the safety gap between one group\'s green ending and a conflicting group\'s green starting. And a plan says how long each stage runs, and in what order.' },

    { id: 'find', say: 'We will work on Riebeek Street at Long Street. Long Street is one-way, south-westbound, and Riebeek Street carries traffic both ways. Click the intersection, and choose Edit intersection.',
      async do(t) {
        await t.flyTo(AT[0], AT[1], 17, 3);
        await t.click(AT, { ms: 1200 });
        await t.$('[data-act=open-intersection]').waitFor();
        await t.wait(1500);
        await t.click(t.$('[data-act=open-intersection]'));
        await t.$('.ts-schem').waitFor();
      } },
    { id: 'diagram', say: 'On the left is the movement diagram. Each arrow is a movement, numbered, and coloured by its signal group. The import made three groups: A, Riebeek Street north-westbound; B, Long Street; and C, Riebeek Street south-eastbound, including its right turns into Long Street.',
      async do(t) { await t.highlight(t.$('.ts-schem'), 'Movements', { place: 'right' }); } },

    { id: 'names1', say: 'Give each group a name that says what it controls, so that anyone reading a plan or a result later knows which approach is meant.',
      async do(t) {
        await t.clearHighlights();
        await t.type(t.$('[data-bind="signal_groups.0.name"]'), 'Riebeek NW-bound');
        await t.type(t.$('[data-bind="signal_groups.1.name"]'), 'Long SW-bound');
        await t.type(t.$('[data-bind="signal_groups.2.name"]'), 'Riebeek SE-bound');
        await t.click(t.$('.ts-work .ts-tabpane p.muted'), { ms: 500 });
      } },
    { id: 'split1', say: 'Now, a correction. At many junctions like this one, the right turn has its own signal head: an arrow, which can stay green after the opposing traffic has stopped. If the timing sheet shows a right-turn arrow here, it must be its own signal group, so that it can be timed and controlled separately.' },
    { id: 'split2', say: 'Click Add group, select the new group, and then click the two right-turn movements, nine and ten, to move them into it.',
      async do(t) {
        await t.click(t.$('[data-act=ie-add-group]'));
        await t.wait(500);
        await t.type(t.$('[data-bind="signal_groups.3.name"]'), 'Riebeek SE right arrow');
        await t.click(t.$('[data-act=ie-group][data-index="3"]'));
        await t.wait(400);
        await t.click(await move(t, 9), { ms: 900 });
        await t.wait(400);
        await t.click(await move(t, 10), { ms: 600 });
        await t.wait(600);
        await t.highlight(t.$(`${groupRow(3)}`), '', { soft: true, pad: 2 });
        await t.wait(1500);
        await t.click(t.$('[data-act=ie-group][data-index="3"]'), { ms: 500 }); // deselect
      } },

    { id: 'stages1', say: 'Now the Stages tab. Stage one runs both Riebeek Street directions. Click the eye to see it in the diagram.',
      async do(t) { await t.clearHighlights(); await t.click(t.$(tab('stages'))); await t.wait(600); await t.click(t.$('[data-act=ie-stage-view][data-index="0"]')); } },
    { id: 'stages2', say: 'The new right-turn group must join stage one, where it filters: the right turns give way to oncoming traffic. And it must join stage two, where oncoming traffic is stopped, and the arrow gives the turn protected green.',
      async do(t) {
        await t.click(t.$('[data-bind-set="stages.0.groups"][value="G4"]'), { ms: 900 });
        await t.wait(500);
        await t.click(t.$('[data-bind-set="stages.1.groups"][value="G4"]'), { ms: 700 });
        await t.wait(500);
        await t.click(t.$('[data-act=ie-stage-view][data-index="1"]'));
      } },
    { id: 'stages3', say: 'You never decide which turns give way. Within a stage, the Studio gives protected green to the movements that conflict with nothing, and makes turns across traffic give way. What it does not allow is two conflicting movements that both have protected green.',
      async do(t) { await t.wait(1500); await t.click(t.$('[data-act=ie-stage-view][data-index="1"]')); } },
    { id: 'reject1', say: 'Watch what happens if we add Long Street to stage one, and save.',
      async do(t) {
        await t.click(t.$('[data-bind-set="stages.0.groups"][value="B"]'), { ms: 900 });
        await t.wait(500);
        await t.click(t.$('[data-act=ie-save]'));
      } },
    { id: 'reject2', say: 'The Studio refuses, and lists every pair of movements that would get protected green at the same time. Click Undo, or press Control Z.',
      async do(t) { await t.wait(4500); await t.click(t.$('[data-act=ie-undo]')); } },

    { id: 'save1', say: 'Now click Save to draft. The Studio checks the whole design, and works out the conflicts for the new group, which we need for the next step.',
      async do(t) {
        await t.click(t.$('[data-act=ie-save]'));
        await t.eval(w => new Promise(done => { const tick = () => w.work?.orig?.signal_groups?.length === 4 ? done() : setTimeout(tick, 300); tick(); }));
      } },

    { id: 'conf1', say: 'Next, the Intergreens tab, which is also the conflict matrix. A number field means the two groups conflict: some of their movements cross, or merge into the same lane. A dot means they never meet. The Studio works the conflicts out from the geometry, so you do not enter them; you check them. Notice that groups A and C no longer conflict: it was only the right turns that crossed.',
      async do(t) { await t.clearHighlights(); await t.click(t.$(tab('intergreens'))); await t.wait(800); await t.highlight(t.$('.ts-work .ts-tabpane table'), 'Conflict matrix', { place: 'right' }); } },
    { id: 'conf2', say: 'Empty fields use the scenario\'s amber plus its minimum all-red: four seconds plus one, so five. That is fine for a narrow crossing. Where vehicles have further to go, the intergreen must give the last one time to clear before conflicting traffic arrives.' },
    { id: 'conf3', say: 'Long Street traffic crosses about twenty-one metres of junction. With a car length added, at about fifty kilometres an hour, that takes around two seconds. So the intergreen from Long Street to each Riebeek Street group is the four-second amber, plus two, which makes six.',
      async do(t) {
        await t.clearHighlights();
        for (const to of ['A', 'C', 'G4']) {
          const f = t.$(`.ts-work input[data-bind="intergreens.B.${to}"]`);
          if (await f.count()) await t.type(f, '6');
        }
        await t.click(t.$('.ts-work .ts-tabpane p'), { ms: 500 });
      } },


    { id: 'seq', say: 'The Sequence tab lists which stage may follow which. By default, any move is permitted. Restrict it to match the controller, for instance if stage two may only follow stage one.',
      async do(t) { await t.click(t.$(tab('sequence'))); await t.wait(600); await t.highlight(t.$('.ts-work .ts-tabpane table'), '', { soft: true, pad: 3 }); } },
    { id: 'plans', say: 'The Plans tab shows the fixed-time plan as a timing bar: each stage\'s green, and the interstage between stages, which comes from the intergreens. Its greens are still the import\'s first guess. We will build a proper baseline plan in episode five.',
      async do(t) { await t.clearHighlights(); await t.click(t.$(tab('plans'))); await t.wait(600); await t.highlight(t.$('.ts-work .ts-timing'), 'Plan P1', { place: 'right', pad: 4 }); } },

    { id: 'review', say: 'Finally, on the General tab, tick that you have reviewed the intersection against the field, and click Save to draft. The Studio checks the whole design again before it saves.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$(tab('general')));
        await t.wait(600);
        await t.click(t.$('.ie-confirm'), { ms: 800 });
        await t.wait(500);
        await t.click(t.$('[data-act=ie-save]'));
        await t.eval(w => new Promise(done => { const tick = () => w.work?.orig?.verified ? done() : setTimeout(tick, 300); tick(); }));
      } },
    { id: 'saved', say: 'It is now marked verified, and the interstages in the plan are recalculated from the new intergreens.',
      async do(t) { await t.click(t.$(tab('plans'))); await t.wait(800); await t.highlight(t.$('.ts-work .ts-plan table'), '', { soft: true, pad: 3 }); } },
    { id: 'publish', say: 'As with road edits, the change is in a draft. Publish it from the network editor, and the scenarios move to the new version.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=w-close]'));
        await t.wait(600);
        await t.menu('File', 'Network editor');
        await t.click(t.$('[data-act=ne-publish]'));
        await t.eval(w => new Promise(done => { const tick = () => w.network?.active_version >= 3 && !w.network?.draft_version ? done() : setTimeout(tick, 300); tick(); }));
      } },

    { id: 'outro', say: 'So: name the groups, give each separately signalled movement its own group, check the conflicts and set the intergreens from the clearing distances, build the stages, and mark the intersection reviewed. Repeat this for every signal in the study area. Next time, we look at the detectors that tell the controllers where the traffic is.',
      async do(t) {
        await t.wait(7000);
        await t.card(card('Next · Episode 4', 'Detectors', '<ul><li>Why detector position matters for each strategy</li><li>Checking the generated detectors</li><li>Adding, moving and removing detectors</li></ul>'));
      },
      hold: 2500 },
  ],
};
