// Records one tutorial episode from the development harness.
//
//   node record.js lines <episode.js> <lines.json>
//       Writes the episode's narration lines for narrate.py.
//   node record.js record <episode.js> <durations.json> <outdir>
//       Drives the Studio step by step, paced by the narration, and writes
//       <outdir>/frames/*.jpg, frames.ffconcat, timeline.json and
//       subtitles.srt for build.sh to assemble.
//
// Frames come from Chrome's screencast (one per repaint, with timestamps),
// so the video is as sharp as the page. Waits that are not worth watching
// (an import running) are cut with t.skipUntil(), which pauses the capture.
'use strict';
const fs = require('fs');
const path = require('path');
const { chromium } = require(process.env.TS_VIDEO_PLAYWRIGHT || path.join(process.env.HOME, '.local/share/ts-video/node/node_modules/playwright'));

const VIEW = { width: 1440, height: 810 }, SCALE = 4 / 3; // 1920x1080 frames
const GAP = 0.45; // seconds of silence after each narration line

const OVERLAY_SCRIPT = () => {
  const css = `
    body > header { display: none !important; } #host { top: 0 !important; }
    #tut-cursor { position: fixed; left: 0; top: 0; width: 22px; height: 22px; z-index: 2147483647; pointer-events: none;
      transform: translate(-100px, -100px); transition: none; filter: drop-shadow(0 1px 2px rgba(0,0,0,.45)); }
    #tut-cursor svg { display: block; }
    .tut-ripple { position: fixed; width: 36px; height: 36px; margin: -18px 0 0 -18px; border-radius: 50%; border: 3px solid #f59e0b;
      z-index: 2147483646; pointer-events: none; animation: tut-ripple .6s ease-out forwards; }
    @keyframes tut-ripple { from { transform: scale(.3); opacity: 1; } to { transform: scale(1.4); opacity: 0; } }
    .tut-hl { position: fixed; z-index: 2147483640; pointer-events: none; border: 3px solid #f59e0b; border-radius: 6px;
      box-shadow: 0 0 0 4000px rgba(15,23,42,.28); transition: opacity .3s; animation: tut-in .3s ease-out; }
    .tut-hl.soft { box-shadow: none; }
    .tut-hl span { position: absolute; left: -3px; top: calc(100% + 6px); background: #f59e0b; color: #111827; font: 600 15px/1.3 system-ui, sans-serif;
      padding: 5px 9px; border-radius: 5px; white-space: nowrap; }
    .tut-hl.above span { top: auto; bottom: calc(100% + 6px); }
    .tut-hl.right span { left: auto; right: -3px; }
    @keyframes tut-in { from { opacity: 0; transform: scale(1.04); } to { opacity: 1; transform: none; } }
    #tut-card { position: fixed; inset: 0; z-index: 2147483645; display: flex; flex-direction: column; justify-content: center; padding: 0 120px;
      background: radial-gradient(circle at 75% 30%, #1e3a8a 0%, #0f172a 60%); color: #e2e8f0; font-family: system-ui, sans-serif;
      opacity: 0; transition: opacity .6s; pointer-events: none; }
    #tut-card.on { opacity: 1; }
    body.tut-carded #tut-cursor { opacity: 0; }
    #tut-card .kicker { font-size: 20px; letter-spacing: .14em; text-transform: uppercase; color: #fbbf24; font-weight: 600; }
    #tut-card h1 { font-size: 58px; margin: 14px 0 18px; font-weight: 700; color: #fff; max-width: 1100px; line-height: 1.1; }
    #tut-card p { font-size: 24px; margin: 0; color: #cbd5e1; max-width: 1000px; line-height: 1.45; }
    #tut-card ul { font-size: 24px; color: #cbd5e1; line-height: 1.6; margin: 18px 0 0; padding-left: 28px; }
    #tut-card pre { font: 19px/1.5 ui-monospace, 'DejaVu Sans Mono', monospace; color: #e2e8f0; background: #0b1222; border: 1px solid #334155;
      border-radius: 8px; padding: 16px 22px; margin: 18px 0 0; max-width: 1240px; white-space: pre; overflow: hidden; }
    #tut-card pre .c { color: #94a3b8; } #tut-card pre .k { color: #f472b6; } #tut-card pre .s { color: #86efac; } #tut-card pre .p { color: #fbbf24; }
    #tut-card h1.small { font-size: 40px; margin: 10px 0 6px; }
    #tut-card .brand { position: absolute; left: 120px; bottom: 60px; font-size: 18px; color: #94a3b8; }
    #tut-badge { position: fixed; right: 24px; top: 60px; z-index: 2147483645; background: #0f172a; color: #fbbf24; font: 600 18px system-ui, sans-serif;
      padding: 8px 14px; border-radius: 8px; opacity: 0; transition: opacity .4s; pointer-events: none; }
    #tut-badge.on { opacity: .92; }`;
  const install = () => {
    const style = document.createElement('style'); style.textContent = css; document.head.appendChild(style);
    const cur = document.createElement('div'); cur.id = 'tut-cursor';
    cur.innerHTML = '<svg width="22" height="22" viewBox="0 0 22 22"><path d="M2 1 L2 18 L6.5 14 L9.5 21 L12.5 19.7 L9.6 13 L15.5 13 Z" fill="#fff" stroke="#111" stroke-width="1.4" stroke-linejoin="round"/></svg>';
    document.body.appendChild(cur);
    const card = document.createElement('div'); card.id = 'tut-card'; document.body.appendChild(card);
    const badge = document.createElement('div'); badge.id = 'tut-badge'; document.body.appendChild(badge);
    addEventListener('mousemove', e => { cur.style.transform = `translate(${e.clientX - 2}px, ${e.clientY - 1}px)`; }, true);
    addEventListener('mousedown', e => {
      const r = document.createElement('div'); r.className = 'tut-ripple'; r.style.left = e.clientX + 'px'; r.style.top = e.clientY + 'px';
      document.body.appendChild(r); setTimeout(() => r.remove(), 700);
    }, true);
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', install); else install();
};

const sleep = ms => new Promise(r => setTimeout(r, ms));
const ease = x => x < 0.5 ? 2 * x * x : 1 - Math.pow(-2 * x + 2, 2) / 2;

class Tutorial {
  constructor(page, capture, brand = 'Traffic Studio tutorials') { this.page = page; this.capture = capture; this.brand = brand; this.mouse = { x: VIEW.width * 0.6, y: VIEW.height * 0.5 }; }
  $(selector) { return this.page.locator('traffic-studio').locator(selector).first(); }
  wait(ms) { return sleep(ms); }
  eval(fn, arg) { return this.page.evaluate(([src, a]) => (0, eval)('(' + src + ')')(document.querySelector('traffic-studio'), a), [fn.toString(), arg]); }

  async point(target) {
    if (target && typeof target.x === 'number') return target;
    if (Array.isArray(target)) return this.latLng(target[0], target[1]);
    await target.waitFor({ state: 'visible', timeout: 30000 });
    await target.scrollIntoViewIfNeeded();
    const b = await target.boundingBox();
    return { x: b.x + b.width / 2, y: b.y + b.height / 2 };
  }
  // A point on an SVG path's stroke (its bounding box centre may miss a
  // curved path), as a page coordinate.
  async onPath(target, frac = 0.6) {
    await target.waitFor({ state: 'visible', timeout: 30000 });
    await target.scrollIntoViewIfNeeded();
    return target.evaluate((el, f) => {
      const p = el.getPointAtLength(el.getTotalLength() * f), m = el.getScreenCTM();
      return { x: m.a * p.x + m.c * p.y + m.e, y: m.b * p.x + m.d * p.y + m.f };
    }, frac);
  }
  async latLng(lat, lon) {
    return this.eval((w, [lat, lon]) => {
      const p = w.map.latLngToContainerPoint([lat, lon]), r = w.map.getContainer().getBoundingClientRect();
      return { x: r.left + p.x, y: r.top + p.y };
    }, [lat, lon]);
  }
  // Glides the cursor to a target over `ms`, easing in and out.
  async moveTo(target, ms = 700) {
    const to = await this.point(target), from = { ...this.mouse };
    const n = Math.max(8, Math.round(ms / 16));
    for (let i = 1; i <= n; i++) {
      const k = ease(i / n);
      await this.page.mouse.move(from.x + (to.x - from.x) * k, from.y + (to.y - from.y) * k);
      await sleep(ms / n);
    }
    this.mouse = to;
    return to;
  }
  async click(target, { ms = 700, pause = 250, button = 'left' } = {}) {
    await this.moveTo(target, ms);
    await sleep(pause);
    await this.page.mouse.down({ button }); await sleep(90); await this.page.mouse.up({ button });
    await sleep(300);
  }
  async drag(from, to, ms = 1600) {
    await this.moveTo(from);
    await sleep(200);
    await this.page.mouse.down();
    await this.moveTo(to, ms);
    await sleep(150);
    await this.page.mouse.up();
  }
  async type(target, text, { clear = true, delay = 70 } = {}) {
    await this.click(target);
    if (clear) { await this.page.keyboard.press('Control+A'); await this.page.keyboard.press('Delete'); }
    await this.page.keyboard.type(text, { delay });
  }
  async menu(name, item) {
    const title = await this.point(this.$(`.ts-mtitle:text-is("${name}")`));
    // Come up to the title from below, so the cursor does not slide along
    // the menu bar opening the other menus on its way.
    await this.moveTo({ x: title.x, y: title.y + 50 });
    await this.click(title, { ms: 300 });
    await sleep(500);
    // Menus open on hover: go straight down the menu's own column first, so
    // the cursor does not cross (and open) the neighbouring menu.
    const target = await this.point(this.$(`.ts-mdrop button.ts-mi:has-text("${item}")`));
    await this.moveTo({ x: title.x, y: target.y }, 400);
    await this.click(target, { ms: 400 });
    // Menus stay open while hovered: move off so the dropdown closes.
    await this.moveTo({ x: VIEW.width * 0.55, y: VIEW.height * 0.55 }, 500);
  }
  // Draws an outlined box (with an optional label) around a target or a
  // {x, y, width, height} rectangle. Returns a function that removes it.
  async highlight(target, label = '', { pad = 6, soft = false, place = '' } = {}) {
    let b = target;
    if (!(target && typeof target.width === 'number')) { await target.waitFor({ state: 'visible', timeout: 30000 }); await target.scrollIntoViewIfNeeded(); b = await target.boundingBox(); }
    const id = 'tut-hl-' + Math.random().toString(36).slice(2);
    await this.page.evaluate(([id, b, label, pad, cls]) => {
      const d = document.createElement('div'); d.className = 'tut-hl ' + cls; d.id = id;
      Object.assign(d.style, { left: b.x - pad + 'px', top: b.y - pad + 'px', width: b.width + 2 * pad + 'px', height: b.height + 2 * pad + 'px' });
      if (label) { const s = document.createElement('span'); s.textContent = label; d.appendChild(s); }
      document.body.appendChild(d);
    }, [id, b, label, pad, [soft ? 'soft' : '', place].join(' ')]);
    return () => this.page.evaluate(id => document.getElementById(id)?.remove(), id);
  }
  clearHighlights() { return this.page.evaluate(() => document.querySelectorAll('.tut-hl').forEach(e => e.remove())); }
  async card(html) {
    await this.page.evaluate(([html, brand]) => { const c = document.getElementById('tut-card'); c.innerHTML = html + `<div class="brand">${brand}</div>`; c.classList.add('on'); document.body.classList.add('tut-carded'); }, [html, this.brand]);
    await sleep(700);
  }
  async hideCard() { await this.page.evaluate(() => { document.getElementById('tut-card').classList.remove('on'); document.body.classList.remove('tut-carded'); }); await sleep(700); }
  async badge(text, ms = 2500) {
    await this.page.evaluate(t => { const b = document.getElementById('tut-badge'); b.textContent = t; b.classList.add('on'); }, text);
    setTimeout(() => this.page.evaluate(() => document.getElementById('tut-badge').classList.remove('on')).catch(() => {}), ms);
  }
  // Smoothly pans and zooms the map.
  async flyTo(lat, lon, zoom, seconds = 2.5) {
    // Wait for the animation to end: it can take longer than asked while
    // the screencast is busy, and clicks need the map to be still.
    await this.eval((w, [lat, lon, zoom, s]) => new Promise(done => { w.map.once('moveend', () => done()); w.map.flyTo([lat, lon], zoom, { duration: s }); }), [lat, lon, zoom, seconds]);
    await sleep(500);
  }
  // Fits the map to bounds; `right` keeps clear of a docked panel that
  // covers the right-hand side of the map.
  async flyToBounds(bounds, seconds = 2.5, right = 0) {
    await this.eval((w, [b, s, r]) => new Promise(done => { w.map.once('moveend', () => done()); w.map.flyToBounds(b, { duration: s, paddingTopLeft: [30, 30], paddingBottomRight: [30 + r, 30] }); }), [bounds, seconds, right]);
    await sleep(500);
  }
  // Pauses the capture until `check()` returns true, then shows how much
  // time was cut.
  // Waits until the video reaches `t` seconds (paused capture does not count).
  async untilVideo(t) { while (this.capture.rel() < t) await sleep(20); }
  async skipUntil(check, { poll = 1000, timeout = 15 * 60000 } = {}) {
    // Let the current line finish first: a cut mid-sentence would let the
    // next line start over its end.
    await this.untilVideo(this.speechEnd || 0);
    const t0 = Date.now();
    await this.capture.pause();
    while (!(await check())) {
      if (Date.now() - t0 > timeout) throw new Error('skipUntil timed out');
      await sleep(poll);
    }
    await sleep(600);
    await this.capture.resume();
    const s = Math.round((Date.now() - t0) / 1000);
    await this.badge(`⏩ ${s >= 90 ? Math.round(s / 60) + ' minutes' : s + ' seconds'} later`);
  }
}

class Capture {
  constructor(cdp, dir) { this.cdp = cdp; this.dir = dir; this.frames = []; this.skipped = 0; this.pausedAt = null; this.t0 = null; }
  now() { return Date.now() / 1000 - this.skipped; }
  async start() {
    fs.mkdirSync(this.dir, { recursive: true });
    this.cdp.on('Page.screencastFrame', async f => {
      this.cdp.send('Page.screencastFrameAck', { sessionId: f.sessionId }).catch(() => {});
      if (this.pausedAt !== null) return;
      const t = f.metadata.timestamp - this.skipped;
      if (this.t0 === null) this.t0 = t;
      const file = `f${String(this.frames.length).padStart(6, '0')}.jpg`;
      fs.writeFileSync(path.join(this.dir, file), Buffer.from(f.data, 'base64'));
      this.frames.push({ file, t: t - this.t0 });
    });
    await this.send(true);
    while (this.t0 === null) await sleep(50);
  }
  send(on) {
    return on ? this.cdp.send('Page.startScreencast', { format: 'jpeg', quality: 92, maxWidth: VIEW.width * SCALE, maxHeight: VIEW.height * SCALE, everyNthFrame: 1 })
      : this.cdp.send('Page.stopScreencast');
  }
  rel() { return this.now() - this.t0; } // seconds of video so far
  async pause() { await this.send(false); this.pausedAt = Date.now() / 1000; }
  async resume() { this.skipped += Date.now() / 1000 - this.pausedAt; this.pausedAt = null; await this.send(true); }
  async stop() { await this.send(false); }
}

function srt(clips, texts) {
  const ts = s => { const ms = Math.round(s * 1000); const p = (n, w = 2) => String(n).padStart(w, '0'); return `${p(ms / 3600000 | 0)}:${p((ms / 60000 | 0) % 60)}:${p((ms / 1000 | 0) % 60)},${p(ms % 1000, 3)}`; };
  const out = [];
  for (const c of clips) {
    // Split into subtitle-sized pieces at sentence or clause ends, timed by length.
    const words = texts[c.id].split(/\s+/), pieces = [];
    let cur = '';
    for (const w of words) {
      if (cur && (cur + ' ' + w).length > 84) { pieces.push(cur); cur = w; continue; }
      cur = cur ? cur + ' ' + w : w;
      if (/[.?!:;]$/.test(w) && cur.length > 40) { pieces.push(cur); cur = ''; }
    }
    if (cur) pieces.push(cur);
    const total = pieces.reduce((n, p) => n + p.length, 0);
    let at = c.at;
    for (const p of pieces) {
      const d = c.duration * p.length / total;
      const lines = p.length > 42 ? (() => { const i = p.lastIndexOf(' ', Math.ceil(p.length / 2) + 6); return [p.slice(0, i), p.slice(i + 1)]; })() : [p];
      out.push(`${out.length + 1}\n${ts(at)} --> ${ts(at + d - 0.05)}\n${lines.join('\n')}\n`);
      at += d;
    }
  }
  return out.join('\n');
}

async function record(episodeFile, durationsFile, outdir) {
  const ep = require(path.resolve(episodeFile));
  const durations = JSON.parse(fs.readFileSync(durationsFile, 'utf8'));
  fs.rmSync(path.join(outdir, 'frames'), { recursive: true, force: true });
  const browser = await chromium.launch({ executablePath: process.env.TS_VIDEO_CHROME || undefined });
  const ctx = await browser.newContext({ viewport: VIEW, deviceScaleFactor: SCALE, locale: 'en-ZA', timezoneId: 'Africa/Johannesburg' });
  await ctx.addInitScript(OVERLAY_SCRIPT);
  const page = await ctx.newPage();
  page.on('pageerror', e => console.error('page error:', e.message));
  // Confirmations (publish, discard) are native dialogs, which the
  // screencast does not show; the narration covers them.
  page.on('dialog', d => { console.error(`  dialog accepted: ${d.message()}`); d.accept(); });
  await page.goto(ep.url, { waitUntil: 'networkidle' });
  await page.waitForFunction(() => document.querySelector('traffic-studio')?.map, null, { timeout: 30000 });
  const capture = new Capture(await ctx.newCDPSession(page), path.join(outdir, 'frames'));
  const t = new Tutorial(page, capture, ep.brand);
  if (ep.setup) await ep.setup(t);
  await page.mouse.move(t.mouse.x, t.mouse.y);
  await capture.start();
  const clips = [], texts = {};
  for (const step of ep.steps) {
    // Dry runs can stop before a step that cannot be undone (publishing).
    if (step.id === process.env.TS_VIDEO_UNTIL) break;
    const at = capture.rel();
    const len = step.say ? durations[step.id] : 0;
    if (step.say) { clips.push({ id: step.id, at, duration: len }); texts[step.id] = step.say; }
    process.stderr.write(`  ${step.id} at ${at.toFixed(1)}s (${len.toFixed(1)}s narration)\n`);
    // Narration is timed on the video's clock, so time cut by skipUntil
    // does not count as spoken.
    t.speechEnd = at + len;
    const end = at + len + (step.say ? GAP : 0);
    if (step.after) await t.untilVideo(end);
    if (step.do) await step.do(t);
    await t.untilVideo(end);
    if (step.hold) await sleep(step.hold);
  }
  await sleep(500);
  await capture.stop();
  for (let i = 1; i < clips.length; i++) {
    const prev = clips[i - 1];
    if (prev.at + prev.duration > clips[i].at + 0.01) throw new Error(`Narration ${prev.id} overlaps ${clips[i].id}.`);
  }
  await browser.close();
  const end = capture.frames.length ? Math.max(capture.rel(), capture.frames[capture.frames.length - 1].t + 0.5) : capture.rel();
  // ffconcat: each frame lasts until the next one.
  const f = capture.frames, lines = ['ffconcat version 1.0'];
  f.forEach((fr, i) => { lines.push(`file 'frames/${fr.file}'`, `duration ${((i + 1 < f.length ? f[i + 1].t : end) - fr.t).toFixed(4)}`); });
  lines.push(`file 'frames/${f[f.length - 1].file}'`);
  fs.writeFileSync(path.join(outdir, 'frames.ffconcat'), lines.join('\n') + '\n');
  fs.writeFileSync(path.join(outdir, 'timeline.json'), JSON.stringify({ duration: end, clips }, null, 1));
  fs.writeFileSync(path.join(outdir, 'subtitles.srt'), srt(clips, texts));
  console.error(`  recorded ${f.length} frames, ${end.toFixed(1)}s`);
}

(async () => {
  const [cmd, ...args] = process.argv.slice(2);
  if (cmd === 'lines') {
    const ep = require(path.resolve(args[0]));
    const ids = new Set();
    const lines = ep.steps.filter(s => s.say).map(s => { if (ids.has(s.id)) throw new Error('duplicate step id ' + s.id); ids.add(s.id); return { id: s.id, text: s.say }; });
    fs.writeFileSync(args[1], JSON.stringify(lines, null, 1));
  } else if (cmd === 'record') await record(...args);
  else { console.error('usage: record.js lines|record ...'); process.exit(2); }
})().catch(e => { console.error(e.stack || e.message); process.exit(1); });
