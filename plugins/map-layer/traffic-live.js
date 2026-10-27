/* traffic-live: the Traffic Studio live module and Area Map layer (XI-08).
 *
 * Shared by the Traffic Studio widget and XACT's Area Map: one stream
 * client (single-use tickets, viewport subscription, snapshot interpolation)
 * and one renderer for vehicles, signal heads, congestion and incidents.
 * The widget uses window.TrafficLive; this file also registers the
 * "traffic-live" Area Map layer type. Data comes from the live WebSocket,
 * not from XACT's RTDB (§4.7). */
(function () {
  'use strict';
  if (window.TrafficLive) return;
  const APP = 'traffic';
  const VEHICLE_ZOOM = 15, DETAIL_ZOOM = 17;
  const CLASS_COLORS = { passenger: '#3b82f6', taxi: '#eab308', delivery: '#94a3b8', truck: '#ea580c', bus: '#16a34a', motorcycle: '#a855f7', emergency: '#ef4444', incident: '#111827' };
  const SIGNAL_COLORS = { G: '#16a34a', g: '#4ade80', y: '#f59e0b', r: '#dc2626', u: '#f97316', s: '#dc2626', o: '#facc15', O: '#6b7280' };
  const INCIDENT_ICONS = { lane_closure: '⛔', road_closure: '🚧', speed_restriction: '⚠', accident: '💥', stalled_vehicle: '🚗', signal_failure: '🚦', detector_fault: '📟', comms_failure: '📡', demand_surge: '📈', weather: '🌧', emergency_vehicle: '🚑' };

  // ---------- Service access ----------
  class Api {
    constructor(host) { this.host = host; }
    get scope() { return this.host.config?.scope || 'default'; }
    async session() {
      if (!window.XACT?.applications) throw new Error('XACT application integration is not installed.');
      return window.XACT.applications.session(APP);
    }
    async call(op, payload = {}, requestId) {
      if (!window.XACT?.applications) throw new Error('XACT application integration is not installed.');
      const res = await window.XACT.applications.request(APP, op, payload, { scope: this.scope, requestId, timeoutMs: 25000 });
      return res.data;
    }
    token() {
      try {
        const embedded = new URLSearchParams(location.search).get('embedded') === 'dashboard';
        return (embedded ? sessionStorage : localStorage).getItem('xact_auth_token');
      } catch { return null; }
    }
    async rest(path, init = {}) {
      let res;
      if (typeof window.XACT?.applications?.fetch === 'function') res = await window.XACT.applications.fetch(APP, path, init);
      else {
        const headers = new Headers(init.headers || {});
        const tok = this.token();
        if (tok) headers.set('Authorization', 'Bearer ' + tok);
        res = await fetch('/xact/traffic' + path, { ...init, headers, cache: 'no-store' });
      }
      if (!res.ok) {
        let msg = `Request failed (${res.status})`;
        // Service errors are {error:{message}}; XACT proxy errors are {error, message}.
        try { const j = await res.json(); msg = j?.error?.message || j?.message || msg; } catch { /* not JSON */ }
        throw new Error(msg);
      }
      return res;
    }
    wsURL(info) {
      const q = '?ticket=' + encodeURIComponent(info.ticket);
      if (info.url && /^wss?:/i.test(info.url)) return info.url + q;
      if (typeof window.XACT?.applications?.proxyUrl === 'function') return window.XACT.applications.proxyUrl(APP, (info.path || '/ws') + q);
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      return `${proto}//${location.host}${info.url && info.url.startsWith('/') ? info.url : '/xact/traffic/ws'}${q}`;
    }
  }

  // ---------- Live stream client with interpolation (UI-07, UI-25) ----------
  class LiveClient {
    constructor(owner) {
      this.owner = owner; this.ws = null; this.types = []; this.names = new Map(); this.vehicles = new Map();
      this.signals = {}; this.links = new Map(); this.incidents = []; this.status = null; this.closed = false; this.retry = 0;
      this.lastFrameAt = 0; this.origin = [0, 0];
    }
    async connect(runId) {
      this.runId = runId; this.closed = false;
      let info;
      try { info = await this.owner.api.call('open_stream', { run_id: runId }); }
      catch (e) { this.owner.setConn('error', e.message); this.schedule(); return; }
      if (this.closed) return;
      const ws = new WebSocket(this.owner.api.wsURL(info));
      this.ws = ws;
      this.owner.setConn('connecting');
      let opened = false;
      ws.onopen = () => { opened = true; this.retry = 0; this.failures = 0; this.owner.setConn('live'); this.sendViewport(true); };
      ws.onmessage = e => { try { this.onMessage(JSON.parse(e.data)); } catch (err) { console.warn('traffic-studio: bad message', err); } };
      ws.onclose = ev => {
        if (this.ws !== ws) return;
        this.ws = null;
        if (this.closed) return;
        if (ev.code === 4001) { this.owner.setConn('error', 'Session expired; sign in again.'); return; }
        // Browsers give no reason for a refused WebSocket; after two refusals
        // say so plainly instead of silently showing an empty map.
        if (!opened && ++this.failures === 2) this.owner.flash('The live view could not connect to the traffic service, so vehicles and live signals are not shown. The run continues; the traffic service log gives the cause.', true);
        this.owner.setConn(opened ? 'reconnecting' : 'error', opened ? '' : 'Live view could not connect');
        this.schedule();
      };
    }
    schedule() {
      if (this.closed) return;
      const delay = Math.min(15000, 500 * 2 ** this.retry++);
      clearTimeout(this.timer);
      this.timer = setTimeout(() => { if (!this.closed && this.runId) this.connect(this.runId); }, delay);
    }
    close() { this.closed = true; clearTimeout(this.timer); if (this.ws) { const w = this.ws; this.ws = null; w.close(); } this.vehicles.clear(); this.links.clear(); this.signals = {}; }
    sendViewport(subscribe) {
      const map = this.owner.map;
      if (!this.ws || this.ws.readyState !== 1 || !map) return;
      // Following a vehicle pans every frame; send at most ~4 updates a second.
      const now = performance.now();
      if (!subscribe && now - (this.lastVP || 0) < 250) {
        clearTimeout(this.vpTimer);
        this.vpTimer = setTimeout(() => this.sendViewport(false), 260);
        return;
      }
      this.lastVP = now;
      const b = map.getBounds();
      this.ws.send(JSON.stringify({ t: subscribe ? 'subscribe' : 'viewport', vp: [b.getWest(), b.getSouth(), b.getEast(), b.getNorth()], z: map.getZoom(), hz: this.owner.streamHz || 4 }));
    }
    onMessage(m) {
      const now = performance.now();
      switch (m.t) {
        case 'types': this.types = m.types || []; break;
        case 'dict': for (const [k, id, t] of m.veh || []) this.names.set(k, { id, type: t }); break;
        case 'veh': {
          // Snapshot interpolation: each vehicle keeps a few positions stamped
          // with simulation time, and drawing follows a playback clock a
          // little behind the newest frame (see advance). Uneven frame
          // delivery is absorbed by that buffer instead of causing stops.
          const T = m.time;
          if (!Number.isFinite(this.simLatest) || T > this.simLatest) {
            // Map arrival time to simulation time from the last few frames.
            // A jump that does not fit (speed change, seek, reconnect) starts
            // the history afresh.
            const H = this.hist || (this.hist = []);
            const dSim = Number.isFinite(this.simLatest) ? T - this.simLatest : 0;
            const predicted = this.fit ? this.fit.a + this.fit.b * now : T;
            const jump = H.length && Math.abs(T - predicted) > 4 * (this.gapSim || 1);
            if (jump) { H.length = 0; this.renderSim = NaN; }
            else if (H.length && dSim > 0) this.gapSim = this.gapSim ? 0.7 * this.gapSim + 0.3 * dSim : dSim;
            H.push([now, T]);
            if (H.length > 10) H.shift();
            this.fit = fitLine(H);
            this.simLatest = T;
          }
          if (!Number.isFinite(this.renderSim)) this.renderSim = T - 1.2 * (this.gapSim || 0);
          if (m.key) {
            const keep = new Set(m.k || []);
            for (const k of this.vehicles.keys()) if (!keep.has(k)) this.vehicles.delete(k);
          }
          const o = m.o || this.origin; this.origin = o;
          const ks = m.k || [];
          const gap = this.gapSim || 0.5;
          for (let i = 0; i < ks.length; i++) {
            const lon = o[0] + m.x[i] / 1e6, lat = o[1] + m.y[i] / 1e6, h = m.h[i], s = m.s[i] / 10, f = m.f[i];
            let v = this.vehicles.get(ks[i]);
            if (!v) { v = { samples: [] }; this.vehicles.set(ks[i], v); }
            const last = v.samples[v.samples.length - 1];
            // A vehicle not mentioned for a while was standing still: hold it
            // there until one frame before this one, so it does not glide.
            if (last && T - last.t > 1.5 * gap) v.samples.push({ t: T - gap, lon: last.lon, lat: last.lat, h: last.h });
            if (last && last.t === T) v.samples.pop();
            v.samples.push({ t: T, lon, lat, h });
            if (v.samples.length > 6) v.samples.splice(0, v.samples.length - 6);
            Object.assign(v, { lon, lat, h, s, f });
          }
          for (const k of m.rm || []) this.vehicles.delete(k);
          break;
        }
        case 'sig': Object.assign(this.signals, m.tl || {}); this.owner.onSignals(); break;
        case 'links': {
          this.links.clear();
          (m.e || []).forEach((e, i) => this.links.set(e, { r: m.r[i] / 100, n: m.n[i], q: m.q[i] }));
          break;
        }
        case 'status': this.status = m.status; this.owner.onStatus(m.status); break;
        case 'event': this.owner.onEvent(m.event); break;
        case 'inc': this.incidents = m.incidents || []; this.owner.onIncidents?.(this.incidents); break;
      }
    }
    // Position at render time: interpolate between the previous and newest
    // frame, then extrapolate along the heading for at most one interval.
    // Advance the playback clock once per drawn frame: at the measured
    // simulation rate, eased towards about 1.2 frames behind the newest data,
    // and never past it (vehicles rest at their last position when paused).
    advance(now) {
      if (!Number.isFinite(this.simLatest) || !Number.isFinite(this.renderSim)) return;
      const dt = Math.min(250, Math.max(0, now - (this.lastAdvance || now)));
      this.lastAdvance = now;
      const gap = this.gapSim || 0.5;
      const f = this.fit;
      let t = this.renderSim;
      if (f && f.b > 0) {
        // Run at the fitted rate, nudged by at most ±30% towards 1.2 frames
        // behind the fitted present; never backwards.
        const target = f.a + f.b * now - 1.2 * gap;
        const adj = Math.max(-0.3, Math.min(0.3, (target - t) / gap));
        t += f.b * dt * (1 + adj);
      }
      if (t < this.simLatest - 4 * gap) t = this.simLatest - 1.2 * gap;
      this.renderSim = Math.min(Math.max(t, this.renderSim), this.simLatest);
    }
    position(v) {
      const S = v.samples, t = this.renderSim;
      if (!S || !S.length) return { lon: v.lon, lat: v.lat, h: v.h };
      if (!(t > S[0].t)) return S[0];
      for (let i = S.length - 1; i > 0; i--) {
        const a = S[i - 1], b = S[i];
        if (t >= a.t && t <= b.t) {
          const u = b.t > a.t ? (t - a.t) / (b.t - a.t) : 1;
          const dh = ((b.h - a.h + 540) % 360) - 180;
          return { lon: a.lon + (b.lon - a.lon) * u, lat: a.lat + (b.lat - a.lat) * u, h: (a.h + dh * u + 360) % 360 };
        }
      }
      return S[S.length - 1];
    }
  }

  function metersPerPixel(map, lat) { return 40075016.686 * Math.cos(lat * Math.PI / 180) / Math.pow(2, map.getZoom() + 8); }
  function roundRect(ctx, x, y, w, h, r) { ctx.beginPath(); ctx.moveTo(x + r, y); ctx.arcTo(x + w, y, x + w, y + h, r); ctx.arcTo(x + w, y + h, x, y + h, r); ctx.arcTo(x, y + h, x, y, r); ctx.arcTo(x, y, x + w, y, r); ctx.closePath(); }
  // Least-squares line through [wall ms, sim s] points: sim ≈ a + b·wall.
  function fitLine(points) {
    const n = points.length;
    if (n < 2) return n ? { a: points[0][1], b: 0 } : null;
    const x0 = points[0][0];
    let sx = 0, sy = 0, sxx = 0, sxy = 0;
    for (const [x, y] of points) { const u = x - x0; sx += u; sy += y; sxx += u * u; sxy += u * y; }
    const d = n * sxx - sx * sx;
    if (d <= 0) return { a: points[n - 1][1], b: 0 };
    const b = (n * sxy - sx * sy) / d;
    return { a: (sy - b * sx) / n - b * x0, b };
  }

  // drawLive renders a live client onto a canvas over a Leaflet map:
  // congestion on links, signal heads at stop lines, vehicles and incident
  // icons. opts: layers {vehicles, signals, congestion, incidents},
  // selectedKey, followKey, highlight (edge index set). Returns the followed
  // vehicle's position, if any.
  function drawLive(ctx, map, lv, geometry, opts = {}) {
    const layers = opts.layers || { vehicles: true, signals: true, congestion: true, incidents: true };
    const z = map.getZoom(), now = performance.now();
    lv.advance(now);
    const pt = (lat, lon) => map.latLngToContainerPoint([lat, lon]);
    let follow = null;
    if (layers.congestion && lv.links.size && geometry) {
      ctx.lineCap = 'round'; ctx.lineJoin = 'round';
      for (const [ei, l] of lv.links) {
        const e = geometry.edges[ei];
        if (!e) continue;
        ctx.strokeStyle = l.r >= 0.7 ? 'rgba(34,197,94,.85)' : l.r >= 0.4 ? 'rgba(234,179,8,.9)' : l.r >= 0.2 ? 'rgba(249,115,22,.9)' : 'rgba(220,38,38,.95)';
        ctx.lineWidth = z >= DETAIL_ZOOM ? 3 : Math.max(2.5, Math.min(7, e.lanes * 1.8));
        ctx.globalAlpha = z >= VEHICLE_ZOOM ? 0.45 : 1;
        ctx.beginPath();
        e.shape.forEach((p, i) => { const q = pt(p[1], p[0]); i ? ctx.lineTo(q.x, q.y) : ctx.moveTo(q.x, q.y); });
        ctx.stroke();
      }
      ctx.globalAlpha = 1;
    }
    if (layers.signals && z >= DETAIL_ZOOM && geometry) drawSignalBars(ctx, map, lv, geometry, pt);
    if (layers.vehicles && z >= VEHICLE_ZOOM && lv.vehicles.size) {
      const b = map.getBounds().pad(0.05);
      const detail = z >= DETAIL_ZOOM;
      const mpp = metersPerPixel(map, b.getCenter().lat);
      const flashOn = (now / 400 | 0) % 2 === 0;
      for (const [key, v] of lv.vehicles) {
        const p = lv.position(v);
        if (!b.contains([p.lat, p.lon])) continue;
        const q = pt(p.lat, p.lon);
        const info = lv.names.get(key), type = lv.types[info?.type ?? 0] || { class: 'passenger', length: 4.5, width: 1.8 };
        const color = (v.f & 4) ? (flashOn ? '#ef4444' : '#2563eb') : (CLASS_COLORS[type.class] || '#3b82f6');
        ctx.save();
        ctx.translate(q.x, q.y);
        ctx.rotate(p.h * Math.PI / 180);
        if (detail) {
          const L = Math.max(4, type.length / mpp), W = Math.max(2.5, type.width / mpp);
          ctx.fillStyle = color; ctx.strokeStyle = 'rgba(15,23,42,.8)'; ctx.lineWidth = 1;
          roundRect(ctx, -W / 2, -L / 2, W, L, Math.min(W, L) * 0.25); ctx.fill(); ctx.stroke();
          ctx.fillStyle = 'rgba(15,23,42,.55)'; ctx.fillRect(-W / 2 + 1, -L / 2 + L * 0.12, W - 2, L * 0.18);
          if (v.f & 1) { ctx.fillStyle = '#ff2d2d'; ctx.fillRect(-W / 2, L / 2 - 1.5, W, 1.5); }
        } else {
          ctx.fillStyle = color; ctx.strokeStyle = 'rgba(15,23,42,.7)'; ctx.lineWidth = 0.75;
          ctx.beginPath(); ctx.moveTo(0, -5); ctx.lineTo(3.5, 4); ctx.lineTo(-3.5, 4); ctx.closePath(); ctx.fill(); ctx.stroke();
        }
        if (opts.followKey === key || opts.selectedKey === key) {
          ctx.strokeStyle = '#f43f5e'; ctx.lineWidth = 2; ctx.beginPath(); ctx.arc(0, 0, detail ? 12 : 9, 0, Math.PI * 2); ctx.stroke();
        }
        ctx.restore();
        if (opts.followKey === key) follow = [p.lat, p.lon];
      }
    }
    if (layers.incidents !== false && lv.incidents?.length) {
      ctx.font = '18px system-ui, sans-serif'; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
      for (const inc of lv.incidents) {
        if (inc.state === 'ended') continue;
        const q = pt(inc.lat, inc.lon);
        ctx.globalAlpha = inc.state === 'pending' ? 0.45 : 1;
        ctx.fillStyle = 'rgba(255,255,255,.9)'; ctx.beginPath(); ctx.arc(q.x, q.y, 13, 0, Math.PI * 2); ctx.fill();
        ctx.strokeStyle = '#dc2626'; ctx.lineWidth = 2; ctx.stroke();
        ctx.fillStyle = '#111'; ctx.fillText(INCIDENT_ICONS[inc.type] || '!', q.x, q.y + 1);
      }
      ctx.globalAlpha = 1;
    }
    return follow;
  }
  function drawSignalBars(ctx, map, lv, geometry, pt) {
    const sigs = geometry.signals || {};
    const mpp = metersPerPixel(map, map.getCenter().lat);
    for (const tl in sigs) {
      const st = lv.signals[tl]?.s;
      if (!st) continue;
      const byLane = new Map();
      for (const s of sigs[tl]) { const k = s.lane >= 0 ? s.lane : `${s.lon},${s.lat}`; (byLane.get(k) || byLane.set(k, []).get(k)).push(s); }
      for (const list of byLane.values()) {
        const s0 = list[0], q = pt(s0.lat, s0.lon);
        const w = Math.max(6, s0.w / mpp), seg = w / list.length;
        ctx.save(); ctx.translate(q.x, q.y); ctx.rotate(s0.h * Math.PI / 180);
        list.forEach((s, i) => { ctx.fillStyle = SIGNAL_COLORS[st[s.i]] || '#6b7280'; ctx.fillRect(-w / 2 + i * seg, -2, seg - 0.5, 4); });
        ctx.restore();
      }
    }
  }

  // ---------- Area Map layer: "traffic-live" ----------
  // Shows the live run of one network on any Area Map. The layer finds the
  // network's running simulation (the live binding) and reconnects when a
  // new run starts.
  class TrafficLayer {
    constructor(ctx) {
      this.context = ctx; this.map = ctx.map; this.L = ctx.L; this.config = { ...LAYER_DEFAULTS, ...(ctx.config || {}) };
      this.api = new Api({ config: { scope: this.config.scope || 'default' } });
      this.streamHz = 4; this.active = true;
      const self = this;
      const Canvas = this.L.Layer.extend({
        onAdd(map) {
          this._canvas = self.L.DomUtil.create('canvas', 'traffic-live-layer');
          Object.assign(this._canvas.style, { position: 'absolute', left: 0, top: 0, pointerEvents: 'none' });
          map.getContainer().appendChild(this._canvas);
          this._canvas.style.zIndex = 450;
        },
        onRemove() { this._canvas?.remove(); },
      });
      this.layer = new Canvas();
      this.layer.addTo(this.map);
      this.onMove = () => this.live?.sendViewport(false);
      this.map.on('moveend', this.onMove);
      this.loop = () => { if (!this.active) return; this.raf = requestAnimationFrame(this.loop); this.draw(); };
      this.loop();
      this.find();
      this.findTimer = setInterval(() => this.find(), 15000);
    }
    // Owner interface used by LiveClient.
    setConn() {}
    flash(msg) { console.warn('traffic-live:', msg); }
    onSignals() {}
    onStatus(st) { if (st && ['completed', 'failed', 'interrupted'].includes(st.state)) { this.live?.close(); this.live = null; this.runId = null; } }
    onEvent() {}
    onIncidents() {}
    async find() {
      try {
        const nets = (await this.api.call('list_networks')).networks || [];
        const want = String(this.config.network || '').trim().toLowerCase();
        const net = nets.find(n => n.name.toLowerCase() === want || n.id === this.config.network || n.device_name.toLowerCase() === want) || (want ? null : nets[0]);
        if (!net) return;
        // Reload after a publish; the versioned URL keeps the cached
        // response of an older version from being reused.
        if (!this.geometry || this.netId !== net.id || this.netVersion !== net.active_version) {
          const res = await this.api.rest(`/api/v1/networks/${net.id}/geometry${net.active_version ? `?version=${net.active_version}` : ''}`);
          this.geometry = await res.json();
          this.netId = net.id;
          this.netVersion = net.active_version;
        }
        const st = await this.api.call('get_status');
        const run = (st.sessions || []).find(s => s.network_id === net.id && (s.state === 'running' || s.state === 'paused'));
        if (run && run.run_id !== this.runId) {
          this.live?.close();
          this.runId = run.run_id;
          this.live = new LiveClient(this);
          this.live.connect(run.run_id);
        }
      } catch (e) { /* the service may be unreachable; try again later */ }
    }
    draw() {
      const cv = this.layer._canvas;
      if (!cv) return;
      const s = this.map.getSize(), dpr = window.devicePixelRatio || 1;
      if (cv.width !== s.x * dpr || cv.height !== s.y * dpr) { cv.width = s.x * dpr; cv.height = s.y * dpr; cv.style.width = s.x + 'px'; cv.style.height = s.y + 'px'; }
      const ctx = cv.getContext('2d');
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, s.x, s.y);
      if (!this.live || !this.geometry) return;
      drawLive(ctx, this.map, this.live, this.geometry, { layers: { vehicles: this.config.vehicles, signals: this.config.signals, congestion: this.config.congestion, incidents: this.config.incidents } });
    }
    updateDevices() {}
    setConfig(c) { this.config = { ...LAYER_DEFAULTS, ...c }; this.geometry = null; this.runId = null; this.live?.close(); this.live = null; this.find(); }
    remove() {
      this.active = false; cancelAnimationFrame(this.raf); clearInterval(this.findTimer);
      this.map.off('moveend', this.onMove); this.live?.close(); this.layer.remove();
    }
  }
  const LAYER_DEFAULTS = { network: '', scope: 'default', vehicles: true, signals: true, congestion: true, incidents: true };

  window.TrafficLive = { VERSION: 1, APP, Api, LiveClient, drawLive, metersPerPixel, VEHICLE_ZOOM, DETAIL_ZOOM, CLASS_COLORS, SIGNAL_COLORS, INCIDENT_ICONS };
  window.dispatchEvent(new Event('traffic-live-ready'));

  if (window.XACT?.registerMapLayerType) {
    window.XACT.registerMapLayerType('traffic-live', {
      name: 'Traffic (live simulation)',
      defaultConfig: LAYER_DEFAULTS,
      getPropertySchema: () => [
        { name: 'network', type: 'string', label: 'Network', description: 'Traffic Studio network name. Its running simulation is shown.', default: '' },
        { name: 'scope', type: 'string', label: 'Application scope', default: 'default' },
        { name: 'vehicles', type: 'boolean', label: 'Vehicles (zoom 15+)', default: true },
        { name: 'signals', type: 'boolean', label: 'Signal heads (zoom 17+)', default: true },
        { name: 'congestion', type: 'boolean', label: 'Congestion', default: true },
        { name: 'incidents', type: 'boolean', label: 'Incidents', default: true },
      ],
      create: ctx => new TrafficLayer(ctx),
    });
  }
})();
