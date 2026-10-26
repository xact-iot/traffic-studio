/* Traffic Studio dashboard widgets for ordinary XACT dashboards (XI-09):
 * intersection status, corridor travel time, network KPI tiles and a compact
 * time-space diagram. Each polls the service's `dashboard` operation through
 * XACT application requests: live values while a simulation runs on the
 * network, otherwise the last completed run. Install next to
 * traffic-studio.js in XACT's PLUGIN_DIR/widgets/. */
(function () {
  'use strict';
  if (!window.XACT) { console.error('[traffic-dashboards] window.XACT bridge not found'); return; }
  const APP = 'traffic';
  const esc = v => String(v ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const fmt = (v, d = 0) => Number.isFinite(v) ? Number(v).toLocaleString(undefined, { maximumFractionDigits: d, minimumFractionDigits: d }) : '–';
  const clock = s => { s = Math.max(0, Math.floor(s)) % 86400; return [s / 3600 | 0, (s % 3600) / 60 | 0].map(n => String(n).padStart(2, '0')).join(':'); };
  const mmss = s => Number.isFinite(s) ? `${Math.floor(s / 60)}:${String(Math.round(s % 60)).padStart(2, '0')}` : '–';
  const ttiColor = t => !(t > 0) ? '#94a3b8' : t < 1.2 ? '#16a34a' : t < 1.6 ? '#ca8a04' : t < 2.5 ? '#ea580c' : '#dc2626';
  const SIG = { G: '#16a34a', g: '#4ade80', y: '#f59e0b', r: '#dc2626', s: '#dc2626', u: '#f97316', o: '#facc15', O: '#6b7280' };

  const BASE_CSS = `
    :host{display:block;height:100%;font:13px/1.35 var(--font-family,system-ui,sans-serif);color:var(--content-text,#0f172a)}
    .w{height:100%;display:flex;flex-direction:column;padding:8px 10px;box-sizing:border-box;gap:6px;overflow:hidden}
    .h{display:flex;align-items:baseline;gap:8px;min-width:0} .h b{font-size:14px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .src{margin-left:auto;font-size:11px;color:var(--muted-text,#64748b);white-space:nowrap}
    .src .dot{display:inline-block;width:7px;height:7px;border-radius:50%;margin-right:4px;background:#94a3b8;vertical-align:middle} .src .dot.live{background:#22c55e;animation:p 1.4s infinite}
    @keyframes p{50%{opacity:.35}}
    .err{color:var(--error-color,#b91c1c);font-size:12px} .muted{color:var(--muted-text,#64748b);font-size:12px}
  `;

  // Shared base: configuration, polling while attached, service calls.
  class Base extends HTMLElement {
    constructor() { super(); this.attachShadow({ mode: 'open' }); this.config = { ...this.constructor.defaults }; this.data = null; this.error = ''; }
    setConfig(c) { this.config = { ...this.constructor.defaults, ...(c || {}) }; this.data = null; if (this.isConnected) this.poll(); }
    getConfig() { return { ...this.config }; }
    rerender() { this.render(); }
    connectedCallback() { this.render(); this.poll(); }
    disconnectedCallback() { clearTimeout(this.timer); this.timer = 0; }
    async poll() {
      clearTimeout(this.timer);
      try {
        if (!window.XACT.applications) throw new Error('XACT application integration is not installed.');
        const payload = { network: this.config.network || '', parts: this.parts(), ...this.extra() };
        const res = await window.XACT.applications.request(APP, 'dashboard', payload, { scope: this.config.scope || 'default', timeoutMs: 15000 });
        this.data = res.data; this.error = '';
      } catch (e) { this.error = e.message || String(e); }
      this.render();
      if (!this.isConnected) return;
      const live = !!this.data?.live;
      const every = Math.max(1, Number(this.config.refresh_s) || (live ? 2 : 15));
      this.timer = setTimeout(() => this.poll(), (live ? Math.min(every, 5) : Math.max(every, 10)) * 1000);
    }
    extra() { return {}; }
    source() {
      const d = this.data;
      if (!d) return '';
      if (d.live) return `<span class="src"><span class="dot live"></span>${esc(d.live_scenario || 'Live')} · ${clock(d.live.sim_time)}</span>`;
      if (d.last_run) return `<span class="src"><span class="dot"></span>Last run · ${esc(d.last_run.scenario)}</span>`;
      return '<span class="src">No runs yet</span>';
    }
    frame(title, body) {
      this.shadowRoot.innerHTML = `<style>${BASE_CSS}${this.constructor.css || ''}</style><div class="w"><div class="h"><b>${esc(title)}</b>${this.source()}</div>${this.error ? `<div class="err">${esc(this.error)}</div>` : ''}${body}</div>`;
    }
  }
  const common = [
    { name: 'network', type: 'string', label: 'Network', description: 'Traffic Studio network name (empty: the first network).', default: '' },
    { name: 'scope', type: 'string', label: 'Application scope', default: 'default' },
  ];

  // ---------- Intersection status ----------
  class IntersectionStatus extends Base {
    static defaults = { network: '', intersection: '', scope: 'default' };
    static getPropertySchema() { return [...common, { name: 'intersection', type: 'string', label: 'Intersection', description: 'Name or XACT device name of the intersection.', default: '' }]; }
    static css = `
      .stage{display:flex;align-items:center;gap:10px} .big{font-size:28px;font-weight:700;font-variant-numeric:tabular-nums}
      .heads{display:flex;gap:2px;flex-wrap:wrap} .heads i{width:9px;height:9px;border-radius:50%;display:inline-block}
      .meta{font-size:12px;color:var(--muted-text,#64748b)} .ring{flex:none}
      .q{display:grid;grid-template-columns:minmax(60px,40%) 1fr 30px;gap:3px 6px;align-items:center;font-size:12px;overflow:auto}
      .q span{white-space:nowrap;overflow:hidden;text-overflow:ellipsis} .bar{height:8px;border-radius:3px;background:#3b82f6} .q .n{text-align:right;font-variant-numeric:tabular-nums}
      .los{display:inline-block;min-width:16px;text-align:center;border-radius:3px;color:#fff;padding:0 3px} .los-A,.los-B{background:#16a34a} .los-C{background:#65a30d} .los-D{background:#d97706} .los-E{background:#ea580c} .los-F{background:#dc2626}`;
    parts() { return ['intersections']; }
    extra() { return { intersection: this.config.intersection || '' }; }
    render() {
      const list = this.data?.intersections || [];
      const it = list[0];
      if (!this.config.intersection && list.length > 1) { this.frame('Intersection status', '<div class="muted">Set the intersection in the widget properties.</div>'); return; }
      if (!it) { this.frame('Intersection status', this.error ? '' : '<div class="muted">Loading…</div>'); return; }
      const live = !!this.data.live_detail;
      const cyc = it.cycle_s > 0 ? it.cycle_second / it.cycle_s : 0;
      const ring = `<svg class="ring" width="54" height="54" viewBox="0 0 54 54"><circle cx="27" cy="27" r="22" fill="none" stroke="color-mix(in srgb,currentColor 12%,transparent)" stroke-width="6"/>
        <circle cx="27" cy="27" r="22" fill="none" stroke="var(--accent-color,#2563eb)" stroke-width="6" stroke-dasharray="${(cyc * 138.2).toFixed(1)} 200" transform="rotate(-90 27 27)"/>
        <text x="27" y="31" text-anchor="middle" font-size="11" fill="currentColor">${it.cycle_s ? Math.round(it.cycle_second) + 's' : ''}</text></svg>`;
      const heads = (it.state || '').split('').map(c => `<i style="background:${SIG[c] || '#94a3b8'}"></i>`).join('');
      const max = Math.max(5, ...(it.approaches || []).map(a => a.queue_veh));
      const queues = (it.approaches || []).map(a => `<span title="${esc(a.name)}">${esc(a.name)}</span><div class="bar" style="width:${(a.queue_veh / max * 100).toFixed(0)}%;${a.queue_veh ? '' : 'background:transparent'}"></div><span class="n">${a.queue_veh}</span>`).join('');
      const body = live ? `
        <div class="stage">${ring}<div><div class="big">${esc(it.stage_name || it.stage || '–')} <span style="font-size:15px;font-weight:500">${fmt(it.elapsed_s)} s</span></div>
          <div class="meta">${esc(it.plan ? 'Plan ' + it.plan : '')}${it.mode ? ' · ' + esc(it.mode) : ''}${it.cycle_s ? ' · cycle ' + fmt(it.cycle_s) + ' s' : ''}</div><div class="heads">${heads}</div></div></div>
        <div class="meta">Queues (vehicles stopped): ${fmt(it.queue_veh)}</div><div class="q">${queues}</div>`
        : `<div class="stage"><div class="big">${it.los ? `<span class="los los-${esc(it.los)}">${esc(it.los)}</span>` : '–'}</div><div><div>Mean delay ${fmt(it.delay_s, 1)} s</div><div class="meta">${this.data.live ? 'The running simulation has no live view (batch or headless run);' : 'No simulation is running;'} values are from the last run.</div></div></div>`;
      this.frame(it.name, body);
    }
  }

  // ---------- Corridor travel time ----------
  class CorridorTravelTime extends Base {
    static defaults = { network: '', corridor: '', scope: 'default' };
    static getPropertySchema() { return [...common, { name: 'corridor', type: 'string', label: 'Corridor', description: 'Corridor name (empty: all corridors).', default: '' }]; }
    static css = `
      .one{display:flex;align-items:center;gap:12px;flex:1} .tt{font-size:34px;font-weight:700;font-variant-numeric:tabular-nums}
      .pill{padding:2px 8px;border-radius:10px;color:#fff;font-size:12px;font-weight:600} .sub{font-size:12px;color:var(--muted-text,#64748b)}
      table{width:100%;border-collapse:collapse;font-size:12px} td{padding:3px 4px;border-bottom:1px solid color-mix(in srgb,currentColor 10%,transparent)} td.n{text-align:right;font-variant-numeric:tabular-nums}
      .sw{display:inline-block;width:8px;height:8px;border-radius:2px;margin-right:5px}`;
    parts() { return ['corridors']; }
    extra() { return { corridor: this.config.corridor || '' }; }
    render() {
      const list = this.data?.corridors;
      if (!list) { this.frame('Corridor travel time', this.error ? '' : '<div class="muted">Loading…</div>'); return; }
      if (!list.length) { this.frame('Corridor travel time', `<div class="muted">${this.config.corridor ? 'No corridor matches “' + esc(this.config.corridor) + '”.' : 'The network has no corridors; create one in Traffic Studio.'}</div>`); return; }
      if (list.length === 1) {
        const c = list[0];
        this.frame(c.name, `<div class="one"><div class="tt">${mmss(c.travel_time_s)}</div><div>
          <span class="pill" style="background:${ttiColor(c.tti)}">TTI ${fmt(c.tti, 2)}</span>
          <div class="sub">${fmt(c.speed_kmh, 0)} km/h · free flow ${mmss(c.free_flow_s)} · ${fmt(c.length_m / 1000, 1)} km</div></div></div>`);
        return;
      }
      this.frame('Corridor travel times', `<table>${list.map(c => `<tr><td><span class="sw" style="background:${esc(c.color || '#7c3aed')}"></span>${esc(c.name)}</td><td class="n">${mmss(c.travel_time_s)}</td><td class="n" style="color:${ttiColor(c.tti)}">${fmt(c.tti, 2)}</td><td class="n">${fmt(c.speed_kmh)} km/h</td></tr>`).join('')}</table>`);
    }
  }

  // ---------- Network KPI tiles ----------
  class NetworkKPIs extends Base {
    static defaults = { network: '', scope: 'default' };
    static getPropertySchema() { return common; }
    static css = `
      .tiles{display:grid;grid-template-columns:repeat(auto-fit,minmax(110px,1fr));gap:8px;flex:1;align-content:start}
      .t{border:1px solid color-mix(in srgb,currentColor 12%,transparent);border-radius:8px;padding:8px 10px}
      .t .v{font-size:22px;font-weight:700;font-variant-numeric:tabular-nums} .t .l{font-size:11px;color:var(--muted-text,#64748b);text-transform:uppercase;letter-spacing:.03em}
      .t .u{font-size:12px;font-weight:500;margin-left:3px;color:var(--muted-text,#64748b)}`;
    parts() { return ['status']; }
    render() {
      const d = this.data;
      if (!d) { this.frame('Network', this.error ? '' : '<div class="muted">Loading…</div>'); return; }
      const tile = (l, v, u = '') => `<div class="t"><div class="l">${esc(l)}</div><div class="v">${v}<span class="u">${esc(u)}</span></div></div>`;
      let tiles = '';
      if (d.live) {
        const s = d.live;
        tiles = tile('Vehicles', fmt(s.running)) + tile('Mean speed', fmt(s.mean_speed_kmh, 1), 'km/h') + tile('Waiting to enter', fmt(s.waiting)) + tile('Arrived', fmt(s.arrived)) + tile('Teleports', fmt(s.teleports)) + tile('Real-time factor', fmt(s.real_time_factor, 1), '×');
      } else if (d.last_run?.summary) {
        const s = d.last_run.summary;
        tiles = tile('Mean delay', fmt(s.mean_delay_s, 0), 's') + tile('Mean travel time', fmt(s.mean_travel_time_s, 0), 's') + tile('Mean speed', fmt(s.mean_speed_kmh, 1), 'km/h') + tile('Trips', fmt(s.trips_measured)) + tile('Total delay', fmt(s.total_delay_hours, 1), 'veh·h') + (s.co2_kg ? tile('CO₂', fmt(s.co2_kg, 0), 'kg') : tile('Teleports', fmt(s.teleports)));
      } else tiles = '<div class="muted">No simulation has run on this network yet.</div>';
      this.frame(d.network.name, `<div class="tiles">${tiles}</div>`);
    }
  }

  // ---------- Compact time-space diagram ----------
  class TimeSpace extends Base {
    static defaults = { network: '', corridor: '', window_min: 15, scope: 'default' };
    static getPropertySchema() { return [...common, { name: 'corridor', type: 'string', label: 'Corridor', description: 'Corridor name (empty: the first corridor).', default: '' }, { name: 'window_min', type: 'number', label: 'Minutes shown', default: 15 }]; }
    static css = `svg{flex:1;width:100%;min-height:0} svg text{font-size:10px;fill:var(--muted-text,#64748b)} .tr{fill:none;stroke:var(--content-text,#0f172a);stroke-opacity:.45;stroke-width:.8}`;
    parts() { return ['timespace']; }
    extra() { return { corridor: this.config.corridor || '' }; }
    render() {
      const ts = this.data?.timespace;
      if (!ts) { this.frame('Time-space', this.error ? '' : `<div class="muted">${this.data ? 'No corridor time-space data yet: run a simulation on a network with a corridor.' : 'Loading…'}</div>`); return; }
      const d = ts.data, trajs = d.trajectories || [];
      let tmax = 0;
      for (const t of trajs) if (t.length) tmax = Math.max(tmax, t[t.length - 1][0]);
      const win = Math.max(2, Number(this.config.window_min) || 15) * 60, t0 = tmax - win;
      const W = 600, H = 260, L = 34, B = 18, T = 6, R = 6, len = d.length_m || 1;
      const x = t => L + (t - t0) / win * (W - L - R), y = m => H - B - m / len * (H - B - T);
      let svg = '';
      (d.greens || []).forEach((iv, i) => {
        const m = (d.intersection_m || [])[i];
        if (!Number.isFinite(m)) return;
        svg += `<line x1="${L}" x2="${W - R}" y1="${y(m)}" y2="${y(m)}" stroke="#dc2626" stroke-width="3" stroke-opacity=".55"/>`;
        for (const [a, b] of iv || []) { if (b < t0 || a > tmax) continue; svg += `<line x1="${x(Math.max(a, t0))}" x2="${x(Math.min(b, tmax))}" y1="${y(m)}" y2="${y(m)}" stroke="#16a34a" stroke-width="3"/>`; }
      });
      for (const t of trajs) {
        const pts = t.filter(p => p[0] >= t0).map(p => `${x(p[0]).toFixed(1)},${y(p[1]).toFixed(1)}`);
        if (pts.length > 1) svg += `<polyline class="tr" points="${pts.join(' ')}"/>`;
      }
      for (let k = 0; k <= 4; k++) { const tt = t0 + k * win / 4; svg += `<text x="${x(tt)}" y="${H - 4}" text-anchor="middle">${clock(tt)}</text>`; }
      svg += `<text x="2" y="${y(0)}">0</text><text x="2" y="${y(len) + 8}">${fmt(len / 1000, 1)}km</text>`;
      this.frame(ts.corridor, `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">${svg}</svg>`);
    }
  }

  const reg = (type, name, icon, w, h, klass, fullscreen = false) => window.XACT.registerWidget({ type, name, icon, defaultW: w, defaultH: h, minW: 3, minH: 3, fullscreen }, klass);
  reg('traffic-intersection-status', 'Traffic: intersection status', '🚦', 6, 7, IntersectionStatus);
  reg('traffic-corridor-time', 'Traffic: corridor travel time', '⏱', 6, 4, CorridorTravelTime);
  reg('traffic-network-kpis', 'Traffic: network KPIs', '📊', 8, 4, NetworkKPIs);
  reg('traffic-time-space', 'Traffic: time-space diagram', '📈', 8, 6, TimeSpace, true);
})();
