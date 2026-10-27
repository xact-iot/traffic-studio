// Episode 2: fixing the road geometry (Cape Town CBD).
// Starts from the network episode 1 imported, with no draft. The example is
// a Bree Street block that OpenStreetMap gives no lane count: the importer
// fell back to one lane, although the way records a 9.5 m carriageway and
// the blocks either side have two lanes.
'use strict';

const NAME = 'Cape Town CBD';
const ROAD = '425009058#0', NEXT = '425009060#0';
const ROAD_MID = [-33.919176, 18.420367];          // the one-lane block
const UPSTREAM_MID = [-33.918816, 18.420719];      // two lanes, before it
const VIEW = [-33.91905, 18.42050];   // map centre, at zoom 17.5

const card = (kicker, title, body) => `<div class="kicker">${kicker}</div><h1>${title}</h1>${body}`;
const editor = t => t.$('.ts-work');

module.exports = {
  id: '02-geometry',
  title: 'Fixing the road geometry',
  url: 'http://127.0.0.1:8094/traffic/dev/',

  async setup(t) {
    const problem = await t.eval(async (w, [name, road]) => {
      await w.refreshNetworks();
      const n = w.networks.find(n => n.name === name);
      if (!n) return `There is no "${name}" network: build episode 1 first.`;
      if (n.draft_version) await w.api.call('discard_draft', { network_id: n.id });
      await w.openNetwork(n.id);
      const e = await w.api.call('get_edge', { network_id: n.id, version: 0, id: road });
      if (e.lanes.length !== 1) return `${road} already has ${e.lanes.length} lanes: rebuild episode 1 for a fresh import.`;
      w.map.options.zoomSnap = 0.25;
      w.map.setView([-33.92255, 18.42205], 14.75, { animate: false });
      return '';
    }, [NAME, ROAD]);
    if (problem) throw new Error(problem);
    await t.card(card('Traffic Studio tutorials · Episode 2', 'Fixing the road geometry', '<p>Checking lanes against the street, and correcting them in the network editor</p>'));
  },

  steps: [
    { id: 'intro', say: 'In the last episode, we imported the Cape Town city centre from OpenStreetMap. Before we touch the traffic signals, we check the roads themselves: how many lanes each one has, how wide they are, and which turns each lane can make.' },
    { id: 'why1', say: 'Why the roads first? Because lanes set capacity. A missing lane on a signal approach can halve the traffic that gets through on each green, and no amount of signal tuning will make up for it.',
      async do(t) { await t.wait(2000); await t.hideCard(); } },
    { id: 'why2', say: 'And there is a practical reason too. When an edit changes the movements at a signal, the Studio regenerates that intersection\'s plan, and any stages you had defined there are replaced. So fix the geometry first, and the intersections after.' },

    { id: 'where', say: 'Where should you look? Start with the signalised approaches, especially the last hundred metres or so before each stop line, where turn pockets and lane drops decide how the queue forms. Then check lane drops and merges between junctions, and the speed limits.',
      async do(t) { await t.flyTo(VIEW[0], VIEW[1], 17.5, 4); } },
    { id: 'zoom', say: 'Zoom in on the approach you are checking, and click each block in turn. Here we are on Bree Street, approaching its signal at Strand Street.',
      async do(t) { await t.wait(4500); await t.moveTo(ROAD_MID, 1500); } },

    { id: 'inspect1', say: 'Click it, and the inspector shows one lane.',
      async do(t) { await t.click(ROAD_MID, { ms: 500 }); await t.wait(600); await t.highlight(t.$('.ts-inspector dl'), '', { soft: true, pad: 2 }); } },
    { id: 'inspect2', say: 'The block before it has two.',
      async do(t) { await t.clearHighlights(); await t.click(UPSTREAM_MID, { ms: 900 }); await t.wait(600); await t.highlight(t.$('.ts-inspector dl'), '', { soft: true, pad: 2 }); } },
    { id: 'cause', say: 'The reason is in the map data. OpenStreetMap has no lane count for this block, so the importer fell back to a default of one lane. Yet the same data records the road as nine and a half metres wide, which is room for two or three lanes. So the model is very likely wrong here.',
      async do(t) { await t.clearHighlights(); await t.moveTo(ROAD_MID, 1200); } },
    { id: 'truth', say: 'Very likely is not certain, though. Confirm it against recent aerial imagery, street-level photos, or a site visit before you change anything. The model should match the street, not our guess about it.' },

    { id: 'open', say: 'To edit the road, choose File, then Network editor. The editor opens beside the map. Click a road, and its details appear in the editor.',
      async do(t) {
        await t.menu('File', 'Network editor');
        await t.wait(1500);
        await t.flyTo(VIEW[0], VIEW[1], 17.5, 1.5);
        await t.click(ROAD_MID, { ms: 900 });
        await t.$('.ne-lanes').waitFor();
      } },
    { id: 'form', say: 'You can change the number of lanes, the speed limit, the name and the priority of the road. Below that are the width and the vehicle classes allowed in each lane, the turns from each lane, and the type of junction at the end of the road.',
      async do(t) {
        await t.highlight(t.$('.ne-lanes'), 'Lanes', { place: 'right' }); await t.wait(2200);
        await t.clearHighlights(); await t.highlight(t.$('.ne-lw'), 'Lane width', { place: 'right' }); await t.wait(2600);
        await t.clearHighlights(); await t.highlight(t.$('[data-act=ne-turn-del]'), 'Turns', { place: 'right' }); await t.wait(2600);
        await t.clearHighlights();
      } },

    { id: 'lanes', say: 'Set the lanes to two, and click Add road changes.',
      async do(t) { await t.type(t.$('.ne-lanes'), '2'); await t.wait(400); await t.click(t.$('[data-act=ne-edge-add]')); } },
    { id: 'pending', say: 'The change is listed as pending. Nothing is regenerated yet, so you can collect several edits, remove one, or undo, before you apply them together.',
      async do(t) { await t.highlight(t.$('.ts-work .ts-list'), 'Pending changes', { soft: true, pad: 4 }); } },
    { id: 'apply', say: 'Click Apply to draft. The Studio rebuilds the network with your edits, re-checks its health, and records the result as a draft version. The published version, and every scenario that uses it, are untouched until you publish.',
      async do(t) {
        await t.clearHighlights();
        await t.click(t.$('[data-act=ne-apply]'));
        await t.eval(w => new Promise(done => { const tick = () => w.network?.draft_version && w.work?.versions?.draft ? done() : setTimeout(tick, 300); tick(); }));
        await t.wait(800);
        await t.highlight(t.$('.ts-work details'), 'Draft', { soft: true, pad: 4 });
      } },

    { id: 'check1', say: 'Always look at the road again after an edit. Click it.',
      async do(t) { await t.clearHighlights(); await t.click(ROAD_MID, { ms: 900 }); await t.$('.ne-lw[data-index="1"]').waitFor(); } },
    { id: 'check2', say: 'There are two problems. The new lane copied the old width, so this is now two lanes of nine and a half metres each. And look at the turns: both of them start from lane zero. The new lane, lane one, has no turn at all, so it leads nowhere, and every vehicle in it would have to change lanes before the junction.',
      async do(t) {
        await t.highlight(t.$('.ts-work .ts-table'), '', { soft: true, pad: 2 }); await t.wait(5500);
        await t.clearHighlights();
        const turns = t.$('.ts-work table:has([data-act=ne-turn-del])');
        await t.highlight(turns, '', { soft: true, pad: 2 });
      } },
    { id: 'width', say: 'Set both lanes to three point two metres, a typical city lane, and add the change.',
      async do(t) {
        await t.clearHighlights();
        await t.type(t.$('.ne-lw[data-index="0"]'), '3.2');
        await t.type(t.$('.ne-lw[data-index="1"]'), '3.2');
        await t.wait(300);
        await t.click(t.$('[data-act=ne-edge-add]'));
      } },
    { id: 'turns', say: 'Then fix the turns. Remove the turn from lane zero into lane one, and add one from lane one instead: lane one, to the road this one leads into, lane one. The road\'s ID is shown in the turn list.',
      async do(t) {
        await t.click(t.$(`[data-act=ne-turn-del][data-from-lane="0"][data-to-lane="1"]`));
        await t.wait(600);
        await t.type(t.$('.ne-t-fl'), '1');
        await t.type(t.$('.ne-t-to'), NEXT, { delay: 45 });
        await t.type(t.$('.ne-t-tl'), '1');
        await t.wait(300);
        await t.click(t.$('[data-act=ne-turn-add]'));
      } },
    { id: 'apply2', say: 'Three changes are pending. Apply them to the draft.',
      async do(t) {
        await t.highlight(t.$('.ts-work .ts-list'), '', { soft: true, pad: 4 }); await t.wait(1800); await t.clearHighlights();
        await t.click(t.$('[data-act=ne-apply]'));
        await t.eval(w => new Promise(done => { const tick = () => !w.work?.patch?.edges?.length && !w.work?.patch?.connections?.length && w.work?.versions ? done() : setTimeout(tick, 300); tick(); }));
        await t.wait(800);
      } },
    { id: 'diff', say: 'The draft lists every change, and the differences from the published version: one road now has two lanes, and one turn was added and one removed. If an edit had changed the movements at a signal, it would be listed here too, as a plan that needs review.',
      async do(t) { await t.highlight(t.$('.ts-work details'), '', { soft: true, pad: 4 }); } },

    { id: 'remove', say: 'Removing a lane works the same way. For example, where the kerb lane is used for parking all day, lower the lane count, then check the turns of the lanes that remain. And to reserve a lane, say for buses, list the vehicle classes allowed in it.',
      async do(t) { await t.clearHighlights(); await t.click(ROAD_MID, { ms: 900 }); await t.wait(800); await t.highlight(t.$('.ne-la'), 'Allowed classes', { place: 'right' }); } },
    { id: 'junction', say: 'At the end of the form, you can change the junction itself, for instance to remove a signal that no longer exists, or to join two signals that one controller runs together.',
      async do(t) { await t.clearHighlights(); await t.highlight(t.$('.ne-jtype'), 'Junction type', { place: 'right' }); } },

    { id: 'publish1', say: 'When the draft is right, publish it. Leave Move scenarios ticked, so the default scenario runs on the corrected network. Runs that already happened keep the version they used, so their results can always be reproduced.',
      async do(t) {
        await t.clearHighlights();
        await t.highlight(t.$('.ne-move'), 'Move scenarios', { place: 'right', pad: 4 });
        await t.wait(4000);
        await t.clearHighlights();
        await t.click(t.$('[data-act=ne-publish]'));
        await t.eval(w => new Promise(done => { const tick = () => w.network?.active_version >= 2 && !w.network?.draft_version ? done() : setTimeout(tick, 300); tick(); }));
      } },
    { id: 'publish2', say: 'Confirm, and version two becomes the active network. Your edits are stored as changes to the original import, so if you later refresh the network from newer OpenStreetMap data, they are applied again.',
      async do(t) { await t.wait(1000); await t.highlight(t.$('.ts-work .ts-subh + p'), '', { soft: true, pad: 3 }); } },

    { id: 'outro', say: 'So: check the lanes on every signalised approach against the street, fix the lane count, the widths and the turns together, apply them to a draft, check it, and publish. Next time, with the roads right, we will define the signal groups, stages and intergreens at each intersection.',
      async do(t) {
        await t.clearHighlights();
        await t.wait(6000);
        await t.card(card('Next · Episode 3', 'Intersections: signal groups, stages and intergreens', '<ul><li>Signal groups and the movements they control</li><li>The conflict matrix and intergreen times</li><li>Stages, and marking an intersection reviewed</li></ul>'));
      },
      hold: 2500 },
  ],
};
