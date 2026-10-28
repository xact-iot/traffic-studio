/* Traffic Simulation Studio widget for XACT (docs/feature-specification.md §5.15).
 * Plain JavaScript custom element. Talks to the traffic-studio service through
 * XACT application requests (NATS), the XACT application proxy (REST) and a
 * live WebSocket that bypasses XACT's NATS and RTDB (§4.7). */
(function () {
  'use strict';
  const APP = 'traffic';
  const VEHICLE_ZOOM = 15, DETAIL_ZOOM = 17;
  const SPEEDS = [0.25, 0.5, 1, 2, 5, 10, 20, 0];
  const esc = v => String(v ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const clock = s => { s = Math.max(0, Math.floor(s)) % 86400; return [s / 3600 | 0, (s % 3600) / 60 | 0, s % 60].map(n => String(n).padStart(2, '0')).join(':'); };
  const fmt = (v, d = 0) => Number.isFinite(v) ? Number(v).toLocaleString(undefined, { maximumFractionDigits: d, minimumFractionDigits: d }) : '–';
  const speedLabel = s => s > 0 ? `${s}×` : 'Max';
  const CLASS_COLORS = { passenger: '#3b82f6', taxi: '#eab308', delivery: '#94a3b8', truck: '#ea580c', bus: '#16a34a', motorcycle: '#a855f7', emergency: '#ef4444' };
  const SIGNAL_COLORS = { G: '#16a34a', g: '#4ade80', y: '#f59e0b', r: '#dc2626', u: '#f97316', s: '#dc2626', o: '#9ca3af', O: '#6b7280' };

  // The stream client, service access and live drawing are shared with the
  // Area Map layer (plugins/map-layer/traffic-live.js, XI-08), which XACT
  // loads alongside this widget.
  let TL = window.TrafficLive || null;
  function trafficLive() {
    if (TL) return Promise.resolve(TL);
    return new Promise((resolve, reject) => {
      const done = () => { TL = window.TrafficLive; resolve(TL); };
      window.addEventListener('traffic-live-ready', done, { once: true });
      setTimeout(() => { if (window.TrafficLive) done(); else reject(new Error('The traffic-live plugin is not installed (plugins/map-layer/traffic-live.js). Install it with the widget.')); }, 10000);
    });
  }

  // ---------- The widget ----------
  class TrafficStudio extends HTMLElement {
    constructor() {
      super();
      this.attachShadow({ mode: 'open' });
      this.config = { scope: 'default' };
      this.api = null; // set in init() from the shared module
      this.permissions = {}; this.status = null; this.networks = []; this.network = null; this.detail = null;
      this.geometry = null; this.intersections = []; this.selected = null; this.live = null; this.runStatus = null;
      this.events = []; this.layers = { vehicles: true, signals: true, congestion: true, detectors: true, intersections: true, incidents: true };
      this.tool = null; this.drawn = null; this.importDraft = null; this.followKey = null; this.bottomTab = 'events';
      this.timers = []; this.raf = 0; this.conn = { state: 'idle', msg: '' }; this.service = { state: 'unknown', msg: 'Checking the traffic service…' }; this.message = ''; this.error = false;
    }
    static getPropertySchema() { return [{ name: 'scope', type: 'string', label: 'Application scope', default: 'default' }]; }
    setConfig(c) { this.config = { scope: 'default', ...c }; }
    getConfig() { return { ...this.config }; }

    connectedCallback() {
      if (this.started) { this.resume(); return; }
      this.started = true;
      this.renderShell();
      this.init();
      this.keyHandler = e => this.onKey(e);
      this.addEventListener('keydown', this.keyHandler);
      this.tabIndex = 0;
    }
    // Switching dashboard tabs detaches the widget. Keep the map and state,
    // pause timers, drawing and the live stream, and pick up again on return.
    disconnectedCallback() {
      this.saveView();
      this.timers.forEach(clearInterval); this.timers = [];
      cancelAnimationFrame(this.raf); this.raf = 0;
      clearTimeout(this.jobTimer);
      this.resumeRunId = this.live ? this.runId : null;
      if (this.live) { this.live.close(); this.live = null; }
      clearInterval(this.statusPoll);
    }
    resume() {
      if (!this.map) return;
      this.startTimers();
      this.startLoop();
      if (this.resumeRunId) { this.watchRun(this.resumeRunId); this.resumeRunId = null; }
      if (this.detail?.job && ['queued', 'running'].includes(this.detail.job.state)) this.watchJob(this.detail.job.id);
      this.fitPending = true;
      requestAnimationFrame(() => this.refit());
    }
    startTimers() {
      this.timers.forEach(clearInterval);
      this.timers = [
        setInterval(() => this.pollService(), 10000),
        setInterval(() => { if (this.service.state !== 'down') this.refreshNetworks(true); }, 15000),
      ];
    }
    startLoop() {
      cancelAnimationFrame(this.raf);
      const loop = () => { this.raf = requestAnimationFrame(loop); this.drawLive(); };
      loop();
    }
    get storageKey() { return 'traffic-studio:' + (this.config.scope || 'default'); }
    // Remember the open network and view for this browser tab, in case XACT
    // rebuilds the widget instead of re-attaching it.
    saveView() {
      if (!this.map) return;
      const el = this.$('.ts-map');
      if (el && el.clientWidth >= 50 && el.clientHeight >= 50) {
        const c = this.map.getCenter();
        this.savedView = { lat: c.lat, lng: c.lng, zoom: this.map.getZoom() };
      }
      try { sessionStorage.setItem(this.storageKey, JSON.stringify({ network: this.network?.id || null, view: this.savedView || null })); } catch { /* storage unavailable */ }
    }
    // Fit the map to what the user is working on: the drawn area, else the
    // open network, else the last view. A hidden map has no size, and fitting
    // it then shows the whole world, so wait until it is visible.
    refit() {
      if (!this.map) return;
      const el = this.$('.ts-map');
      if (!el || el.clientWidth < 50 || el.clientHeight < 50) { this.fitPending = true; return; }
      this.map.invalidateSize();
      this.fitPending = false;
      this.sizeCanvas();
      const L = window.L;
      if (this.drawn?.ring) this.map.fitBounds(L.latLngBounds(this.drawn.ring.map(p => [p[1], p[0]])), { padding: [30, 30], animate: false });
      else if (this.geometry) { const b = this.geometry.bbox; this.map.fitBounds([[b[1], b[0]], [b[3], b[2]]], { padding: [20, 20], animate: false }); }
      else if (this.savedView) this.map.setView([this.savedView.lat, this.savedView.lng], this.savedView.zoom, { animate: false });
      else if (this.initialBounds) this.map.fitBounds(this.initialBounds, { animate: false });
      else this.map.setView([-33.93, 18.45], 12, { animate: false });
      this.lastFit = { w: el.clientWidth, h: el.clientHeight };
    }

    $(sel) { return this.shadowRoot.querySelector(sel); }
    can(p) { const r = { view: 1, operate: 2, engineer: 3, admin: 4 }; return Object.entries(this.permissions).some(([k, v]) => v && r[k] >= r[p]); }
    flash(msg, isError = false) {
      this.message = msg; this.error = isError;
      const el = this.$('.ts-msg');
      if (el) { el.textContent = msg; el.className = 'ts-msg' + (isError ? ' err' : ''); }
      clearTimeout(this.flashTimer);
      if (!isError) this.flashTimer = setTimeout(() => { if (this.message === msg) { this.message = ''; const e = this.$('.ts-msg'); if (e) e.textContent = ''; } }, 6000);
    }

    // In-widget replacement for prompt(): native dialogs block the page and
    // look foreign inside a dashboard. Resolves with the text, or null when
    // cancelled.
    ask(message, value = '') {
      this.$('.ts-ask')?.remove();
      return new Promise(done => {
        this.$('.ts-root').insertAdjacentHTML('beforeend', `<div class="ts-ask" role="dialog" aria-modal="true"><form><p>${esc(message)}</p><input name="v" value="${esc(value)}">
          <div class="ts-actions"><button type="button" data-ask="cancel">Cancel</button><button class="primary" type="submit">OK</button></div></form></div>`);
        const box = this.$('.ts-ask'), input = box.querySelector('input');
        const close = v => { box.remove(); done(v); };
        box.querySelector('form').addEventListener('submit', e => { e.preventDefault(); close(input.value); });
        box.querySelector('[data-ask=cancel]').addEventListener('click', e => { e.stopPropagation(); close(null); });
        box.addEventListener('keydown', e => { if (e.key === 'Escape') { e.stopPropagation(); close(null); } });
        input.focus(); input.select();
      });
    }

    async init() {
      try {
        await trafficLive();
        this.api = new TL.Api(this);
        const sess = await this.api.session();
        this.permissions = sess.permissions || {};
        if (!this.can('view')) throw new Error('You need the view permission for Traffic Studio.');
        await this.initMap();
      } catch (e) {
        this.flash(e.message || String(e), true);
        this.renderAll();
        return;
      }
      // The service check runs now and every 10 s; the widget loads its data
      // once the service answers, and recovers on its own after an outage.
      await this.pollService();
      this.startTimers();
      // Reopen the network that was open before the widget was rebuilt.
      if (!this.network && this.restore?.network && this.networks.some(n => n.id === this.restore.network)) await this.openNetwork(this.restore.network);
      this.renderAll();
    }

    // Service availability indicator (shown in the menu bar).
    async pollService() {
      const before = this.service?.state;
      try {
        const st = await Promise.race([
          this.api.call('get_status'),
          new Promise((_, fail) => setTimeout(() => fail(new Error('no answer within 8 s')), 8000)),
        ]);
        this.status = st;
        this.streamHz = st.stream_hz || 4;
        this.permissions = st.permissions || this.permissions;
        const bad = Object.entries(st.checks || {}).filter(([, v]) => !String(v).startsWith('ok'));
        this.service = st.ready
          ? { state: 'ok', msg: `Traffic service ${st.service_version} connected · SUMO ${st.sumo_version}` }
          : { state: 'degraded', msg: 'Traffic service not ready: ' + bad.map(([k, v]) => `${k}: ${v}`).join('; ') };
      } catch (e) {
        this.service = { state: 'down', msg: 'Traffic service unreachable: ' + (e.message || e) };
      }
      this.service.checked = new Date();
      this.renderService();
      if (this.service.state !== 'down' && before !== 'ok' && before !== 'degraded') {
        // First contact, or back after an outage: (re)load everything.
        await this.refreshNetworks();
        if (this.status?.sessions?.length && !this.network) this.flash(`${this.status.sessions.length} simulation(s) running. Open a network to watch.`);
        this.renderAll();
      }
    }
    renderService() {
      const el = this.$('.ts-svc');
      if (!el) return;
      const s = this.service || { state: 'unknown', msg: 'Checking the traffic service…' };
      const label = { ok: 'Service connected', degraded: 'Service not ready', down: 'Service unreachable', unknown: 'Checking service…' }[s.state];
      el.className = 'ts-svc ' + s.state;
      el.title = s.msg + (s.checked ? ` (checked ${s.checked.toLocaleTimeString()})` : '');
      el.innerHTML = `<span class="ts-svc-dot"></span>${label}`;
    }

    // ---------- Map ----------
    adoptLeafletCSS() {
      if (this.$('style[data-leaflet]')) return;
      let css = '';
      for (const sheet of Array.from(document.styleSheets)) {
        let rules; try { rules = sheet.cssRules; } catch { continue; }
        for (const r of Array.from(rules || [])) if (r.cssText && r.cssText.includes('leaflet')) css += r.cssText + '\n';
      }
      const style = document.createElement('style');
      style.dataset.leaflet = '1';
      style.textContent = css || LEAFLET_FALLBACK_CSS;
      this.shadowRoot.prepend(style);
    }
    async initMap() {
      await window.XACT.loadLeaflet();
      this.adoptLeafletCSS();
      const L = window.L;
      const el = this.$('.ts-map');
      for (const ev of ['mousedown', 'pointerdown', 'touchstart', 'wheel']) el.addEventListener(ev, e => e.stopPropagation(), { passive: ev !== 'wheel' });
      // As in XACT's Area Map: no attribution control, a zoom level pill instead.
      const map = L.map(el, { zoomControl: true, preferCanvas: true, worldCopyJump: true, attributionControl: false });
      // Give the map a view at once. Leaflet only refreshes its cached size
      // for a map that has a view, and in XACT the panel can still be 0×0
      // here; without a view the map would stay blank and dragging it throws
      // "Set map center and zoom first". refit() moves it to the real area.
      map.setView([-33.93, 18.45], 12);
      this.map = map;
      this.tiles = L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', { maxZoom: 20, maxNativeZoom: 19 }).addTo(map);
      const zoomPill = document.createElement('div');
      zoomPill.className = 'ts-zoom';
      el.appendChild(zoomPill);
      const showZoom = () => { zoomPill.textContent = Number.isFinite(map.getZoom()) ? `Z ${map.getZoom()}` : ''; };
      map.on('zoomend', showZoom);
      try { this.restore = JSON.parse(sessionStorage.getItem(this.storageKey) || 'null'); } catch { this.restore = null; }
      this.savedView = this.restore?.view || null;
      // Roads, intersections and detectors share one canvas in their own
      // pane. A canvas takes every click over its whole area, so with two
      // canvases only the top one's layers could be clicked (which one
      // depended on whether an import area had been drawn first). In one
      // canvas the markers, drawn after the roads, win where they overlap.
      map.createPane('ts-network').style.zIndex = 410;
      this.baseRenderer = L.canvas({ padding: 0.3, pane: 'ts-network' });
      this.networkLayer = L.layerGroup().addTo(map);
      this.junctionLayer = L.layerGroup().addTo(map);
      this.detectorLayer = L.layerGroup().addTo(map);
      this.drawLayer = L.layerGroup().addTo(map);
      // Live canvas above the map panes.
      const canvas = document.createElement('canvas');
      canvas.className = 'ts-live';
      el.appendChild(canvas);
      this.canvas = canvas;
      map.on('zoomstart', () => { canvas.style.opacity = '0'; });
      map.on('zoomend', () => { canvas.style.opacity = '1'; this.styleNetwork(); });
      map.on('moveend', () => { this.live?.sendViewport(false); this.updateZoomLayers(); this.saveView(); });
      map.on('click', e => { this.closeContext(); this.onMapClick(e); });
      map.on('contextmenu', e => this.openContext(e));
      map.on('mousemove', e => this.onMapMove(e));
      map.on('mousedown', e => this.onMapDown(e));
      map.on('mouseup', e => this.onMapUp(e));
      map.on('dblclick', e => { if (this.tool === 'polygon') { L.DomEvent.stop(e); this.finishPolygon(); } });
      let area = null;
      try { area = typeof window.XACT.getOrganisationArea === 'function' ? await window.XACT.getOrganisationArea() : null; } catch { area = null; }
      const ok = a => a && [a.north, a.south, a.east, a.west].every(Number.isFinite) && a.north > a.south && a.east > a.west;
      if (ok(area)) this.initialBounds = [[area.south, area.west], [area.north, area.east]];
      this.fitPending = true;
      requestAnimationFrame(() => { this.refit(); showZoom(); });
      // Until the user moves the map, keep it fitted while the dashboard
      // settles its layout (the first fit may see an intermediate size).
      for (const ev of ['mousedown', 'wheel', 'touchstart']) el.addEventListener(ev, () => { this.userMoved = true; }, { passive: true });
      this.onPanelResize = () => {
        if (!this.map) return;
        map.invalidateSize(); this.sizeCanvas();
        const f = this.lastFit, w = el.clientWidth, h = el.clientHeight;
        const changed = !f || Math.abs(w - f.w) > 0.2 * Math.max(f.w, 1) || Math.abs(h - f.h) > 0.2 * Math.max(f.h, 1);
        if (this.fitPending || (changed && !this.userMoved)) this.refit();
      };
      this.resizeObs = new ResizeObserver(() => this.onPanelResize());
      this.resizeObs.observe(el);
      // Belt and braces for layouts that settle without a resize notification.
      window.addEventListener('resize', () => this.onPanelResize());
      document.addEventListener('visibilitychange', () => { if (!document.hidden && this.isConnected) this.onPanelResize(); });
      this.sizeCanvas();
      this.startLoop();
    }
    sizeCanvas() {
      if (!this.canvas || !this.map) return;
      const s = this.map.getSize(), dpr = window.devicePixelRatio || 1;
      this.canvas.width = s.x * dpr; this.canvas.height = s.y * dpr;
      this.canvas.style.width = s.x + 'px'; this.canvas.style.height = s.y + 'px';
    }
    metersPerPixel(lat) { return 40075016.686 * Math.cos(lat * Math.PI / 180) / Math.pow(2, this.map.getZoom() + 8); }

    // ---------- Networks ----------
    async refreshNetworks(quiet) {
      try {
        const data = await this.api.call('list_networks');
        this.networks = data.networks || [];
        if (this.network) {
          const fresh = this.networks.find(n => n.id === this.network.id);
          if (!fresh) { this.closeNetwork(); }
          else if (fresh.revision !== this.network.revision || fresh.status !== this.network.status) await this.openNetwork(fresh.id, true);
          else if (quiet) await this.loadDetail(true);
        }
        this.renderTree();
      } catch (e) { if (!quiet) this.flash(e.message, true); }
    }
    async openNetwork(id, keepView) {
      const prev = this.network?.id;
      await this.loadDetail(false, id);
      if (!this.network) return;
      if (prev !== id) { this.selected = { kind: 'network' }; this.geometry = null; this.closeLive(); }
      if (this.network.status === 'ready' && (!this.geometry || prev !== id)) await this.loadGeometry(!keepView || prev !== id);
      if (this.network.status === 'importing' && this.detail.job) this.watchJob(this.detail.job.id);
      const active = (this.status?.sessions || []).concat(this.detail.runs || []).find(r => (r.network_id === id) && (r.state === 'running' || r.state === 'paused'));
      if (active && !this.live) this.watchRun(active.run_id || active.id);
      this.renderAll();
    }
    async loadDetail(quiet, id) {
      try {
        this.detail = await this.api.call('get_network', { id: id || this.network.id });
        this.network = this.detail.network;
        // Menus depend on the runs too (Results explorer, Compare runs), so
        // a quiet refresh after a run ends must redraw them as well.
        if (!quiet) this.renderAll(); else { this.renderTree(); this.renderInspector(); this.renderMenu(); }
      } catch (e) { this.flash(e.message, true); }
    }
    closeNetwork() {
      this.closeLive(); this.network = null; this.detail = null; this.geometry = null; this.intersections = [];
      this.networkLayer?.clearLayers(); this.junctionLayer?.clearLayers(); this.detectorLayer?.clearLayers();
      this.selected = null; this.renderAll(); this.saveView();
    }
    async loadGeometry(fit) {
      try {
        // Ask for the version explicitly: the response is cached for an hour,
        // so an unversioned URL would keep showing the version that was
        // active before a publish. Published versions never change.
        const v = this.network.active_version;
        const res = await this.api.rest(`/api/v1/networks/${this.network.id}/geometry${v ? `?version=${v}` : ''}`);
        this.geometry = await res.json();
        const ints = await this.api.call('list_intersections', { network_id: this.network.id });
        this.intersections = ints.intersections || [];
        this.drawNetwork();
        if (fit) { this.userMoved = false; this.refit(); }
        this.saveView();
      } catch (e) { this.flash('Could not load the network geometry: ' + e.message, true); }
    }
    drawNetwork() {
      const L = window.L, g = this.geometry;
      this.networkLayer.clearLayers(); this.junctionLayer.clearLayers(); this.detectorLayer.clearLayers();
      if (!g) return;
      this.edgeIdx = null;
      this.edgeLines = g.edges.map((e, i) => {
        const line = L.polyline(e.shape.map(p => [p[1], p[0]]), { renderer: this.baseRenderer, color: '#64748b', weight: 2, opacity: 0.55, interactive: true });
        line.on('click', ev => this.layerClick(ev, 'edge', i, () => this.select({ kind: 'edge', index: i })));
        line.addTo(this.networkLayer);
        return line;
      });
      this.junctionMarkers = new Map();
      for (const j of g.junctions || []) {
        const info = this.intersections.find(x => x.tl_id === j.tl);
        const m = L.circleMarker([j.lat, j.lon], { renderer: this.baseRenderer, radius: 7, color: '#0f172a', weight: 1.5, fillColor: info && !info.controllable ? '#9ca3af' : '#22c55e', fillOpacity: 0.9 });
        m.bindTooltip(esc(j.name), { direction: 'top' });
        m.on('click', ev => this.layerClick(ev, 'intersection', j.tl, () => this.select({ kind: 'intersection', tl: j.tl })));
        m.addTo(this.junctionLayer);
        this.junctionMarkers.set(j.tl, m);
      }
      for (const d of g.detectors || []) {
        const m = L.circleMarker([d.lat, d.lon], { renderer: this.baseRenderer, radius: 3, color: d.purpose === 'stop_line' ? '#0ea5e9' : '#6366f1', weight: 1, fillOpacity: 0.7 });
        m.bindTooltip(`${esc(d.name)}<br>${d.type === 'e2' ? 'Stop-line detector' : 'Advance loop'}`);
        m.on('click', ev => this.layerClick(ev, 'detector', d));
        m.addTo(this.detectorLayer);
      }
      this.styleNetwork(); this.updateZoomLayers();
    }
    styleNetwork() {
      if (!this.edgeLines || !this.geometry || !this.map) return;
      const z = this.map.getZoom();
      const c = this.geometry.bbox, mpp = this.metersPerPixel((c[1] + c[3]) / 2);
      this.geometry.edges.forEach((e, i) => {
        const w = z >= DETAIL_ZOOM ? Math.max(3, (e.lanes * 3.2) / mpp) : Math.max(1.5, Math.min(6, e.lanes * (z >= 15 ? 1.6 : 1)));
        this.edgeLines[i].setStyle({ weight: w, opacity: z >= DETAIL_ZOOM ? 0.35 : 0.55, color: z >= DETAIL_ZOOM ? '#94a3b8' : '#64748b' });
      });
    }
    updateZoomLayers() {
      if (!this.map) return;
      const z = this.map.getZoom();
      const showDet = this.layers.detectors && z >= DETAIL_ZOOM, showJ = this.layers.intersections;
      if (showDet && !this.map.hasLayer(this.detectorLayer)) this.detectorLayer.addTo(this.map);
      if (!showDet && this.map.hasLayer(this.detectorLayer)) this.map.removeLayer(this.detectorLayer);
      if (showJ && !this.map.hasLayer(this.junctionLayer)) this.junctionLayer.addTo(this.map);
      if (!showJ && this.map.hasLayer(this.junctionLayer)) this.map.removeLayer(this.junctionLayer);
      // Close in, the signal heads show the state, so the junction marker
      // shrinks and fades to stay clickable without covering them.
      const close = z >= DETAIL_ZOOM;
      for (const m of this.junctionMarkers?.values() || []) m.setStyle({ radius: close ? 4 : 7, fillOpacity: close ? 0.35 : 0.9, opacity: close ? 0.5 : 1 });
    }
    onSignals() {
      if (!this.junctionMarkers || !this.live) return;
      for (const [tl, m] of this.junctionMarkers) {
        const s = this.live.signals[tl];
        if (!s) continue;
        m.setStyle({ fillColor: s.m === 'native' ? '#9ca3af' : s.m === 'fault' ? '#dc2626' : s.m === 'manual' ? '#f59e0b' : '#22c55e' });
      }
      if (this.selected?.kind === 'intersection') this.renderLiveSignal();
      this.recordSignals();
    }

    // ---------- Live drawing ----------
    drawLive() {
      const cv = this.canvas, map = this.map;
      if (!cv || !map) return;
      const ctx = cv.getContext('2d'), dpr = window.devicePixelRatio || 1;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, cv.width / dpr, cv.height / dpr);
      this.drawOverlay(ctx);
      const lv = this.live;
      if (lv && this.geometry && TL) {
        const follow = TL.drawLive(ctx, map, lv, this.geometry, { layers: this.layers,
          followKey: this.followKey, selectedKey: this.selected?.kind === 'vehicle' ? this.selected.key : undefined });
        if (follow && !this.dragging) map.panTo(follow, { animate: false });
      }
      this.drawDrawing(ctx);
    }
    drawDrawing(ctx) {
      // Rubber band for polygon drawing.
      if (this.tool === 'polygon' && this.polyPoints?.length && this.mouseLatLng) {
        const a = this.map.latLngToContainerPoint(this.polyPoints[this.polyPoints.length - 1]);
        const b = this.map.latLngToContainerPoint(this.mouseLatLng);
        ctx.setLineDash([6, 4]); ctx.strokeStyle = '#2563eb'; ctx.lineWidth = 2;
        ctx.beginPath(); ctx.moveTo(a.x, a.y); ctx.lineTo(b.x, b.y); ctx.stroke(); ctx.setLineDash([]);
      }
    }

    // ---------- Map interaction: drawing and selection ----------
    setTool(tool) {
      this.tool = tool;
      this.polyPoints = []; this.rectStart = null;
      if (this.map) {
        if (tool) { this.map.dragging.disable(); this.map.doubleClickZoom.disable(); this.$('.ts-map').classList.add('drawing'); }
        else { this.map.dragging.enable(); this.map.doubleClickZoom.enable(); this.$('.ts-map').classList.remove('drawing'); }
      }
      this.renderToolbar();
    }
    onMapDown(e) {
      if (this.tool !== 'rect') return;
      this.rectStart = e.latlng;
      this.drawLayer.clearLayers();
      this.rectShape = window.L.rectangle([e.latlng, e.latlng], { color: '#2563eb', weight: 2, fillOpacity: 0.1 }).addTo(this.drawLayer);
    }
    onMapMove(e) {
      this.mouseLatLng = e.latlng;
      if (this.tool === 'rect' && this.rectStart && this.rectShape) {
        this.rectShape.setBounds([this.rectStart, e.latlng]);
        this.showArea(window.L.latLngBounds(this.rectStart, e.latlng));
      }
    }
    onMapUp(e) {
      if (this.tool !== 'rect' || !this.rectStart) return;
      const b = window.L.latLngBounds(this.rectStart, e.latlng);
      this.rectStart = null;
      if (Math.abs(b.getEast() - b.getWest()) < 1e-4 || Math.abs(b.getNorth() - b.getSouth()) < 1e-4) { this.flash('Drag to draw an area.'); return; }
      this.setDrawn({ type: 'bbox', coordinates: [[b.getWest(), b.getSouth()], [b.getEast(), b.getNorth()]] }, ringOfBounds(b));
    }
    onMapClick(e) {
      if (this.tool === 'polygon') {
        const pts = this.polyPoints;
        if (pts.length >= 3) {
          const first = this.map.latLngToContainerPoint(pts[0]), here = this.map.latLngToContainerPoint(e.latlng);
          if (first.distanceTo(here) < 10) { this.finishPolygon(); return; }
        }
        pts.push(e.latlng);
        this.drawLayer.clearLayers();
        window.L.polyline(pts, { color: '#2563eb', weight: 2 }).addTo(this.drawLayer);
        pts.forEach(p => window.L.circleMarker(p, { radius: 4, color: '#2563eb', fillOpacity: 1 }).addTo(this.drawLayer));
        if (pts.length >= 3) this.showArea(null, pts);
        return;
      }
      if (this.tool) return;
      this.selectVehicleAt(e.latlng);
    }
    // Selects the vehicle nearest a click (within 12 px), if any.
    selectVehicleAt(latlng) {
      if (!this.live || this.map.getZoom() < VEHICLE_ZOOM) return false;
      const here = this.map.latLngToContainerPoint(latlng);
      let best = null, bestD = 12;
      for (const [k, v] of this.live.vehicles) {
        const p = this.live.position(v), q = this.map.latLngToContainerPoint([p.lat, p.lon]);
        const d = q.distanceTo(here);
        if (d < bestD) { best = k; bestD = d; }
      }
      if (best === null) return false;
      this.select({ kind: 'vehicle', key: best });
      return true;
    }
    // Clicks on roads, intersections and detectors stop there, so the map's
    // own click (drawing an area, picking a vehicle) never runs. Give the
    // drawing tool the click first; pick modes come next (onPick), then a
    // vehicle near the click, then the clicked object itself.
    layerClick(ev, kind, data, select) {
      window.L.DomEvent.stopPropagation(ev);
      if (this.tool) { this.onMapClick(ev); return; }
      if (this.onPick(kind, data)) return;
      // A vehicle on a road or detector is the more specific target; the
      // intersection marker is chosen deliberately, so it wins.
      if (kind !== 'intersection' && this.selectVehicleAt(ev.latlng)) return;
      select?.();
    }
    finishPolygon() {
      const pts = this.polyPoints;
      if (pts.length < 3) { this.flash('A polygon needs at least three points.'); return; }
      const ring = pts.map(p => [p.lng, p.lat]);
      this.setDrawn({ type: 'polygon', coordinates: ring }, ring);
    }
    setDrawn(area, ring) {
      const L = window.L;
      this.drawLayer.clearLayers();
      const closed = ring.length > 1 && ring[0][0] === ring[ring.length - 1][0] && ring[0][1] === ring[ring.length - 1][1];
      const pts = (closed ? ring.slice(0, -1) : ring).map(p => L.latLng(p[1], p[0]));
      const shape = L.polygon(pts, { color: '#2563eb', weight: 2, fillOpacity: 0.12 }).addTo(this.drawLayer);
      this.drawn = { area, km2: areaKm2(ring), ring: pts.map(p => [p.lng, p.lat]).concat([[pts[0].lng, pts[0].lat]]) };
      this.addHandles(area.type, pts, shape);
      this.setTool(null);
      this.renderImportPanel();
    }
    // Drag handles adjust the area after drawing: rectangle corners keep the
    // opposite corner fixed; polygon handles move one vertex.
    addHandles(type, pts, shape) {
      const L = window.L;
      const icon = L.divIcon({ className: 'ts-handle', iconSize: [12, 12] });
      const markers = pts.map(p => L.marker(p, { icon, draggable: true, keyboard: false, bubblingMouseEvents: false }).addTo(this.drawLayer));
      const update = final => {
        const ring = pts.map(p => [p.lng, p.lat]);
        ring.push(ring[0]);
        shape.setLatLngs(pts);
        this.drawn.ring = ring;
        this.drawn.km2 = areaKm2(ring);
        if (type === 'bbox') {
          const b = L.latLngBounds(pts);
          this.drawn.area = { type: 'bbox', coordinates: [[b.getWest(), b.getSouth()], [b.getEast(), b.getNorth()]] };
        } else this.drawn.area = { type: 'polygon', coordinates: ring.slice(0, -1) };
        const el = this.$('.ts-area-readout');
        if (el) el.textContent = `${fmt(this.drawn.km2, 2)} km²`;
        if (final) this.renderImportPanel();
      };
      markers.forEach((m, i) => {
        m.on('drag', () => {
          const p = m.getLatLng();
          if (type === 'bbox') {
            // Corners are SW, SE, NE, NW; the opposite corner stays put.
            const o = pts[(i + 2) % 4];
            const w = Math.min(p.lng, o.lng), e = Math.max(p.lng, o.lng), sLat = Math.min(p.lat, o.lat), n = Math.max(p.lat, o.lat);
            const corners = [[sLat, w], [sLat, e], [n, e], [n, w]];
            corners.forEach((c, j) => { pts[j] = L.latLng(c[0], c[1]); if (j !== i) markers[j].setLatLng(pts[j]); });
            pts[i] = p;
          } else pts[i] = p;
          update(false);
        });
        m.on('dragend', () => {
          if (type === 'bbox') { const b = L.latLngBounds(pts); [b.getSouthWest(), b.getSouthEast(), b.getNorthEast(), b.getNorthWest()].forEach((c, j) => { pts[j] = c; markers[j].setLatLng(c); }); }
          update(true);
        });
      });
    }
    showArea(bounds, pts) {
      const ring = pts ? pts.map(p => [p.lng, p.lat]) : ringOfBounds(bounds);
      const el = this.$('.ts-area-readout');
      if (el) el.textContent = `${fmt(areaKm2(ring), 2)} km²`;
    }

    select(sel) {
      this.selected = sel;
      if (sel.kind === 'vehicle' && this.followKey !== null && this.followKey !== sel.key) this.followKey = null;
      this.renderInspector();
      if (sel.kind === 'intersection') this.loadIntersection(sel.tl);
    }
    async loadIntersection(tl) {
      try {
        const data = await this.api.call('get_intersection', { network_id: this.network.id, id: tl });
        if (this.selected?.kind === 'intersection' && this.selected.tl === tl) { this.selected.data = data; this.renderInspector(); }
      } catch (e) { this.flash(e.message, true); }
    }

    // ---------- Import ----------
    startImport(source) {
      if (!this.can('engineer')) return;
      this.importDraft = { source, name: '', driving_side: 'auto', region: this.status?.default_region || 'za', upload: null };
      this.drawn = null; this.drawLayer.clearLayers();
      this.bottomTab = 'import';
      this.renderAll();
      if (source === 'overpass') { this.setTool('rect'); this.flash('Drag on the map to choose the area, or switch to polygon.'); }
    }
    cancelImportDraft() { this.importDraft = null; this.drawn = null; this.drawLayer.clearLayers(); this.setTool(null); this.renderAll(); }
    async uploadFile(file) {
      const max = (this.status?.max_upload_mb || 200) * 1024 * 1024;
      if (file.size > max) { this.flash(`The file is larger than ${this.status.max_upload_mb} MB.`, true); return; }
      this.flash('Uploading ' + file.name + '…');
      try {
        const res = await this.api.rest('/api/v1/uploads?filename=' + encodeURIComponent(file.name), { method: 'POST', body: file, headers: { 'Content-Type': 'application/octet-stream' } });
        const info = await res.json();
        this.importDraft.upload = info;
        if (!this.importDraft.name) this.importDraft.name = file.name.replace(/\.(osm|xml|gz)/gi, '').replace(/[._-]+/g, ' ').trim();
        const [w, s, e, n] = info.bounds;
        this.map.fitBounds([[s, w], [n, e]]);
        const ring = [[w, s], [e, s], [e, n], [w, n], [w, s]];
        this.setDrawn({ type: 'bbox', coordinates: [[w, s], [e, n]] }, ring);
        this.flash(`Uploaded ${fmt(info.bytes / 1e6, 1)} MB (${fmt(info.nodes)} nodes). Draw a smaller area to clip, or import it all.`);
      } catch (e) { this.flash(e.message, true); }
    }
    async submitImport() {
      const d = this.importDraft;
      const name = (this.$('[name=ts-net-name]')?.value || '').trim();
      d.name = name;
      d.driving_side = this.$('[name=ts-side]')?.value || 'auto';
      if (!name) { this.flash('Give the network a name.', true); return; }
      if (!this.drawn) { this.flash('Draw the area on the map first.', true); return; }
      if (d.source === 'upload' && !d.upload) { this.flash('Upload an OSM file first.', true); return; }
      const payload = { name, area: this.drawn.area, driving_side: d.driving_side, region: d.region, source: d.source };
      if (d.source === 'upload') payload.upload_id = d.upload.upload_id;
      try {
        const res = await this.api.call('import_network', payload, crypto.randomUUID());
        this.importDraft = null; this.drawn = null; this.drawLayer.clearLayers();
        this.flash(`Importing ${res.network.name}…`);
        await this.refreshNetworks();
        await this.openNetwork(res.network.id, true);
        this.bottomTab = 'import';
        this.watchJob(res.job.id);
      } catch (e) { this.flash(e.message, true); }
    }
    watchJob(id) {
      clearTimeout(this.jobTimer);
      const poll = async () => {
        try {
          const job = await this.api.call('get_job', { id });
          if (this.detail) this.detail.job = job;
          this.renderBottom();
          if (job.state === 'queued' || job.state === 'running') { this.jobTimer = setTimeout(poll, 1000); return; }
          if (job.state === 'completed') { this.flash('Import finished. The default scenario is ready to run.'); await this.refreshNetworks(); if (this.network) await this.openNetwork(this.network.id); }
          else this.flash(job.error || 'Import ' + job.state, true);
        } catch (e) { this.jobTimer = setTimeout(poll, 3000); }
      };
      poll();
    }

    // ---------- Simulation ----------
    get activeRun() { return this.runStatus && (this.runStatus.state === 'running' || this.runStatus.state === 'paused') ? this.runStatus : null; }
    scenarioId() { return this.$('[name=ts-scenario]')?.value || this.network?.default_scenario; }
    async startSim() {
      if (!this.can('operate') || !this.network || this.network.status !== 'ready') return;
      try {
        const speed = this.pendingSpeed ?? 1;
        const run = await this.api.call('start_session', { scenario_id: this.scenarioId(), speed }, crypto.randomUUID());
        this.flash('Simulation started.');
        this.events = [];
        this.watchRun(run.id);
        this.loadDetail(true);
      } catch (e) { this.flash(e.message, true); }
    }
    watchRun(runId) {
      this.closeLive();
      this.runId = runId;
      this.live = new TL.LiveClient(this);
      this.live.connect(runId);
      // While the live view is not connected, keep the status bar current by polling.
      clearInterval(this.statusPoll);
      this.statusPoll = setInterval(() => {
        if (!this.live || this.conn.state === 'live') return;
        this.api.call('get_run', { id: runId }).then(d => {
          if (d.live) this.onStatus(d.live);
          else if (d.run && this.runStatus && this.runStatus.state !== d.run.state) this.onStatus({ ...this.runStatus, state: d.run.state, error: d.run.error });
        }).catch(() => {});
      }, 3000);
      this.api.call('get_run', { id: runId }).then(d => { this.events = (d.events || []).slice(-200); this.runStatus = d.live || this.runStatus; this.renderBottom(); this.renderStatusBar(); }).catch(() => {});
      this.renderAll();
    }
    closeLive() { clearInterval(this.statusPoll); if (this.live) { this.live.close(); this.live = null; } this.runStatus = null; this.followKey = null; this.setConn('idle'); }
    async control(action, speed) {
      const run = this.runId;
      if (!run || !this.can('operate')) return;
      try {
        const st = await this.api.call('control_session', { run_id: run, action, speed: speed ?? 0 });
        if (st && st.run_id) this.onStatus(st);
        if (action === 'stop') this.flash('Stopping and computing results…');
      } catch (e) { this.flash(e.message, true); }
    }
    togglePause() { const r = this.activeRun; if (!r) { this.startSim(); return; } this.control(r.state === 'paused' ? 'resume' : 'pause'); }
    changeSpeed(dir) {
      const cur = this.activeRun ? this.activeRun.speed : (this.pendingSpeed ?? 1);
      let i = SPEEDS.indexOf(cur); if (i < 0) i = 2;
      i = Math.max(0, Math.min(SPEEDS.length - 1, i + dir));
      this.setSpeed(SPEEDS[i]);
    }
    setSpeed(s) { if (this.activeRun) this.control('speed', s); else { this.pendingSpeed = s; this.renderToolbar(); } }
    onStatus(st) {
      const was = this.runStatus?.state;
      this.runStatus = st;
      this.renderStatusBar(); this.renderToolbar();
      if (st.state !== was) {
        if (['completed', 'failed', 'interrupted'].includes(st.state)) {
          this.flash(st.state === 'completed' ? 'Run finished. Results are in the run summary.' : `Run ${st.state}: ${st.error || ''}`, st.state !== 'completed');
          this.loadDetail(true).then(() => { this.selected = { kind: 'run', id: st.run_id }; this.renderInspector(); this.bottomTab = 'summary'; this.renderBottom(); });
        }
      }
    }
    onEvent(e) { this.events.push(e); if (this.events.length > 300) this.events.shift(); if (this.bottomTab === 'events') this.renderBottom(); }
    setConn(state, msg) { this.conn = { state, msg: msg || '' }; this.renderStatusBar(); }

    onKey(e) {
      // Inside a shadow root the event target is the host; check the real origin.
      if (e.composedPath()[0]?.matches?.('input,select,textarea')) return;
      if ((e.ctrlKey || e.metaKey) && this.work) {
        const k = e.key.toLowerCase();
        if (k === 'z' || k === 'y') {
          e.preventDefault();
          if (this.work.mode === 'intersection') (k === 'z' && !e.shiftKey ? this.undo() : this.redo());
          if (this.work.mode === 'network') this.onClickP2(k === 'z' && !e.shiftKey ? 'ne-undo' : 'ne-redo', { dataset: {} });
          return;
        }
      }
      if (e.key === 'Escape' && (this.pickMode || this.work)) { if (this.pickMode) this.setPick(null); else this.closeWork(); return; }
      switch (e.key) {
        case ' ': e.preventDefault(); this.togglePause(); break;
        case '.': this.control('step'); break;
        case '+': case '=': this.changeSpeed(1); break;
        case '-': this.changeSpeed(-1); break;
        case 'f': case 'F': if (this.selected?.kind === 'vehicle') { this.followKey = this.followKey === this.selected.key ? null : this.selected.key; this.renderInspector(); } break;
        case 'Escape': if (this.tool) this.setTool(null); else if (this.importDraft) this.cancelImportDraft(); break;
      }
    }

    // ---------- Rendering ----------
    renderShell() {
      this.shadowRoot.innerHTML = `<style>${STYLE}</style>
        <div class="ts-root">
          <nav class="ts-menubar" role="menubar"></nav>
          <div class="ts-main">
            <aside class="ts-left"><div class="ts-tree"></div><div class="ts-layers"></div></aside>
            <section class="ts-center"><div class="ts-toolbar"></div><div class="ts-map" tabindex="-1"></div></section>
            <aside class="ts-right"><div class="ts-inspector"></div></aside>
            <div class="ts-work" hidden></div>
          </div>
          <section class="ts-bottom"></section>
          <footer class="ts-status"></footer>
          <div class="ts-msg" role="status" aria-live="polite"></div>
        </div>`;
      this.$('.ts-map').insertAdjacentHTML('beforeend', '<div class="ts-ctx" hidden></div>');
      this.shadowRoot.addEventListener('click', e => this.onClick(e));
      // XACT's dashboard grid (GridStack) cancels mousedown inside widgets
      // unless the target is a form control, but from inside a shadow root it
      // only sees the host element, so inputs could not take focus and
      // dropdowns would not open. Keep pointer-down events inside the widget.
      const root = this.$('.ts-root');
      for (const ev of ['mousedown', 'pointerdown', 'touchstart']) root.addEventListener(ev, e => e.stopPropagation(), { passive: true });
      // Typing in fields must not reach dashboard or widget shortcuts.
      root.addEventListener('keydown', e => { if (e.composedPath()[0]?.matches?.('input,select,textarea')) e.stopPropagation(); });
      this.shadowRoot.addEventListener('change', e => this.onChange(e));
      this.shadowRoot.addEventListener('focusout', () => { if (this.toolbarPending) setTimeout(() => this.renderToolbar(), 0); });
      this.shadowRoot.addEventListener('input', e => { if (e.target.name === 'ts-net-name' && this.importDraft) this.importDraft.name = e.target.value; this.onInputP2(e.target); });
    }
    renderAll() { this.renderMenu(); this.renderTree(); this.renderLayers(); this.renderToolbar(); this.renderInspector(); this.renderBottom(); this.renderStatusBar(); this.updateZoomLayers(); }

    renderMenu() {
      const eng = this.can('engineer'), op = this.can('operate'), admin = this.can('admin'), ready = this.network?.status === 'ready';
      const run = this.activeRun;
      const item = (act, label, enabled = true, key = '') => `<button class="ts-mi" data-act="${act}" ${enabled ? '' : 'disabled'}><span>${label}</span><kbd>${key}</kbd></button>`;
      const menus = [
        ['File', [eng && item('new-map', 'New network from map…'), eng && item('new-upload', 'Import OSM file…'),
          this.network && item('props', 'Network properties'), ready && item('open-network', this.network?.draft_version ? `Network editor (draft v${this.network.draft_version})` : 'Network editor…'), ready && item('dl-csv', 'Download signal audit (CSV)'),
          ready && item('dl-geojson', 'Download signal audit (GeoJSON)'), eng && ready && item('open-refresh', 'Refresh from OpenStreetMap…'),
          admin && item('open-promotion', 'Promotion packages…'), this.network && item('close', 'Close network'),
          admin && this.network && item('delete-net', 'Delete network…')]],
        ['View', [item('toggle-vehicles', (this.layers.vehicles ? '✓ ' : '') + 'Vehicles'), item('toggle-signals', (this.layers.signals ? '✓ ' : '') + 'Signals'),
          item('toggle-congestion', (this.layers.congestion ? '✓ ' : '') + 'Congestion'), item('toggle-detectors', (this.layers.detectors ? '✓ ' : '') + 'Detectors'),
          item('toggle-intersections', (this.layers.intersections ? '✓ ' : '') + 'Intersections'), this.geometry && item('fit', 'Fit network')]],
        ['Simulate', [item('start', 'Start', op && ready && !run, ''), item('pause', run?.state === 'paused' ? 'Resume' : 'Pause', op && !!run, 'Space'),
          item('step', 'Step', op && !!run, '.'), item('step-n', 'Step N seconds…', op && !!run), item('jump', 'Jump to time…', op && !!run), item('stop', 'Stop', op && !!run),
          item('open-batches', 'Run batch…', op && ready), item('open-scenario', 'Scenario editor…', ready), item('open-od', 'OD matrix and calibration…', ready),
          item('open-optimizer', 'Optimize signal timing…', op && ready),
          ...SPEEDS.map(s => item('speed-' + s, `Speed ${speedLabel(s)}${(run ? run.speed : (this.pendingSpeed ?? 1)) === s ? ' ✓' : ''}`, op))]],
        ['Analyze', [item('summary', 'Run summary', !!this.detail?.runs?.length), item('open-results', 'Results explorer…', !!this.detail?.runs?.length), item('open-compare', 'Compare runs…', !!this.detail?.runs?.length),
          item('open-corridor', 'Corridors: green wave, time-space, coordination…', ready), item('open-batches', 'Batch runs', ready), item('health', 'Network health report', !!this.detail?.versions?.length), admin && item('open-audit', 'Audit log')]],
        ['Control', [item('open-adapters', 'Control adapters…'), ready && item('open-scenario', 'Control assignment (scenario editor)…'), item('open-templates', 'Incident templates…')]],
        ['Help', [item('shortcuts', 'Keyboard shortcuts'), item('about', 'About')]],
      ];
      const drops = menus.map(([, items]) => items.filter(Boolean).join('') || '<span class="ts-mempty">Nothing available</span>');
      // Background refreshes re-render the menus: update the items in place,
      // so a menu the user has open (by hover or focus) stays open.
      const bar = this.$('.ts-menubar'), titles = [...bar.querySelectorAll('.ts-mtitle')].map(b => b.textContent);
      if (titles.join() === menus.map(m => m[0]).join()) {
        bar.querySelectorAll('.ts-mdrop').forEach((d, i) => { if (d.innerHTML !== drops[i]) d.innerHTML = drops[i]; });
      } else {
        bar.innerHTML = menus.map(([name], i) => `<div class="ts-menu"><button class="ts-mtitle" aria-haspopup="true">${name}</button><div class="ts-mdrop" role="menu">${drops[i]}</div></div>`).join('')
          + `<div class="ts-mspacer"></div><span class="ts-svc" role="status"></span><span class="ts-brand">Traffic Studio</span>`;
      }
      this.renderService();
    }

    renderTree() {
      const el = this.$('.ts-tree');
      if (!el) return;
      const nets = this.networks.map(n => {
        const open = this.network?.id === n.id;
        const badge = n.status === 'ready' ? '' : `<span class="ts-badge ${n.status}">${esc(n.status)}</span>`;
        let inner = '';
        if (open && this.detail) {
          const sc = (this.detail.scenarios || []).map(s => `<li class="${this.selected?.kind === 'scenario' && this.selected.id === s.id ? 'sel' : ''}"><button class="ts-link" data-act="sel-scenario" data-id="${s.id}">▸ ${esc(s.name)}</button></li>`).join('');
          const canDelete = this.can('engineer');
          const runs = (this.detail.runs || []).slice(0, 12).map(r => {
            const active = ['queued', 'starting', 'running', 'paused'].includes(r.state);
            const del = canDelete && !active ? `<button class="ts-del" data-act="delete-run" data-id="${r.id}" title="Delete this run" aria-label="Delete run of ${esc(new Date(r.created_at).toLocaleString())}">${TRASH_ICON}</button>` : '';
            return `<li class="ts-run ${this.selected?.kind === 'run' && this.selected.id === r.id ? 'sel' : ''}"><button class="ts-link" data-act="sel-run" data-id="${r.id}" title="${esc(r.scenario_name)} · ${esc(r.state)} · ${esc(new Date(r.created_at).toLocaleString())}"><span class="ts-dot ${r.state}"></span>${esc(shortTime(r.created_at))}</button>${del}</li>`;
          }).join('');
          inner = `<div class="ts-sub"><div class="ts-subh">Scenarios</div><ul>${sc || '<li class="muted">None</li>'}</ul>
            <div class="ts-subh">Runs</div><ul>${runs || '<li class="muted">No runs yet</li>'}</ul></div>`;
        }
        return `<li class="${open ? 'open' : ''}"><button class="ts-net" data-act="open-net" data-id="${n.id}">${esc(n.name)} ${badge}</button>${inner}</li>`;
      }).join('');
      el.innerHTML = `<div class="ts-panelh">Networks ${this.can('engineer') ? '<button class="ts-icon" data-act="new-map" title="New network from map">＋</button>' : ''}</div>
        <ul class="ts-nets">${nets || `<li class="muted ts-empty">No networks yet.${this.can('engineer') ? ' Use <b>File → New network from map</b>.' : ''}</li>`}</ul>`;
    }

    renderLayers() {
      const el = this.$('.ts-layers');
      if (!el) return;
      const row = (k, label) => `<label><input type="checkbox" data-layer="${k}" ${this.layers[k] ? 'checked' : ''}> ${label}</label>`;
      el.innerHTML = `<div class="ts-panelh">Layers</div>${row('vehicles', 'Vehicles (zoom 15+)')}${row('signals', 'Signal heads (zoom 17+)')}${row('congestion', 'Congestion')}${row('detectors', 'Detectors (zoom 17+)')}${row('intersections', 'Intersections')}${row('incidents', 'Incidents')}
        <div class="ts-legend"><span style="--c:#22c55e"></span>free <span style="--c:#eab308"></span>slow <span style="--c:#f97316"></span>congested <span style="--c:#dc2626"></span>queued</div>`;
    }

    renderToolbar() {
      const el = this.$('.ts-toolbar');
      if (!el) return;
      const run = this.activeRun, op = this.can('operate'), ready = this.network?.status === 'ready';
      let html = '';
      if (this.tool || this.importDraft) {
        html = `<span class="ts-tool-label">${this.importDraft?.source === 'upload' ? 'Clip area (optional):' : 'Area:'}</span>
          <button class="${this.tool === 'rect' ? 'on' : ''}" data-act="tool-rect">▭ Rectangle</button>
          <button class="${this.tool === 'polygon' ? 'on' : ''}" data-act="tool-polygon">⬠ Polygon</button>
          ${this.tool === 'polygon' ? '<span class="muted">Click points; double-click or click the first point to finish.</span>' : ''}
          <span class="ts-area-readout">${this.drawn ? fmt(this.drawn.km2, 2) + ' km²' : ''}</span>`;
      } else if (this.network) {
        const scs = this.detail?.scenarios || [];
        const curSpeed = run ? run.speed : (this.pendingSpeed ?? 1);
        html = `<select name="ts-scenario" ${run ? 'disabled' : ''} title="Scenario">${scs.map(s => `<option value="${s.id}">${esc(s.name)}</option>`).join('')}</select>
          ${run ? `<button data-act="pause" ${op ? '' : 'disabled'} title="Pause or resume (Space)">${run.state === 'paused' ? '▶ Resume' : '❚❚ Pause'}</button>
                   <button data-act="step" ${op ? '' : 'disabled'} title="Step one control interval (.)">⏭ Step</button>
                   <button data-act="stop" ${op ? '' : 'disabled'} title="Stop and compute results">■ Stop</button>`
            : `<button class="primary" data-act="start" ${op && ready ? '' : 'disabled'} title="Start a simulation">▶ Start</button>`}
          <label class="ts-speed">Speed <select name="ts-speed" ${op ? '' : 'disabled'}>${SPEEDS.map(s => `<option value="${s}" ${s === curSpeed ? 'selected' : ''}>${speedLabel(s)}</option>`).join('')}</select></label>`;
      } else html = `<span class="muted">Open a network from the list${this.can('engineer') ? ', or create one with File → New network from map' : ''}.</span>`;
      // Live status arrives about once a second. Rebuilding the toolbar each
      // time would close an open dropdown, so only rebuild when its content
      // changed, and wait while one of its controls has focus.
      if (html === this.toolbarHTML) return;
      if (el.contains(this.shadowRoot.activeElement) && this.shadowRoot.activeElement.tagName === 'SELECT') {
        this.toolbarPending = true;
        return;
      }
      this.toolbarHTML = html;
      this.toolbarPending = false;
      el.innerHTML = html;
      const sel = this.$('[name=ts-scenario]');
      if (sel && this.runStatus?.scenario_id) sel.value = this.runStatus.scenario_id;
    }

    renderImportPanel() { this.renderToolbar(); if (this.bottomTab === 'import') this.renderBottom(); this.renderMenu(); }

    renderInspector() {
      const el = this.$('.ts-inspector');
      if (!el) return;
      const s = this.selected;
      let html = '';
      if (!this.network) html = `<div class="ts-panelh">Inspector</div><p class="muted">Select a network, an intersection, a road or a vehicle.</p>`;
      else if (!s || s.kind === 'network') html = this.networkInspector();
      else if (s.kind === 'intersection') html = this.intersectionInspector(s);
      else if (s.kind === 'edge') html = this.edgeInspector(s);
      else if (s.kind === 'vehicle') html = this.vehicleInspector(s);
      else if (s.kind === 'scenario') html = this.scenarioInspector(s);
      else if (s.kind === 'run') html = this.runInspector(s);
      el.innerHTML = html;
    }
    networkInspector() {
      const n = this.network, v = (this.detail?.versions || []).slice(-1)[0];
      const st = v?.stats;
      return `<div class="ts-panelh">${esc(n.name)}</div>
        <div class="ts-actions">${n.status === 'ready' ? `<button data-act="open-network">${n.draft_version ? `Network editor (draft v${n.draft_version})` : 'Network editor…'}</button>` : ''} <button data-act="open-adapters">Adapters…</button> ${n.status === 'ready' ? '<button data-act="open-batches">Batches…</button>' : ''}</div>
        <dl class="ts-kv"><dt>Status</dt><dd>${esc(n.status)}</dd><dt>Version</dt><dd>${n.active_version}${n.draft_version ? ` (draft ${n.draft_version})` : ''}</dd><dt>Area</dt><dd>${fmt(n.area_km2, 2)} km²</dd>
        <dt>Driving side</dt><dd>${esc(n.driving_side)} (${esc(n.driving_side_source)}${n.country ? ', ' + esc(n.country) : ''})</dd>
        <dt>Region profile</dt><dd>${esc(n.region)}</dd><dt>RTDB name</dt><dd><code>TRAFFIC.${esc(n.device_name)}</code></dd>
        ${st ? `<dt>Roads</dt><dd>${fmt(st.edges)} edges, ${fmt(st.lane_km, 1)} lane-km</dd><dt>Signals</dt><dd>${st.intersections} intersections (${st.controllable} converted)</dd>
        <dt>Detectors</dt><dd>${fmt(st.detectors)}</dd><dt>Default demand</dt><dd>${fmt(st.routed_vehicles)} vehicles</dd><dt>SUMO</dt><dd>${esc(v.sumo_version)}</dd>` : ''}</dl>
        ${n.description ? `<p>${esc(n.description)}</p>` : ''}
        ${v ? `<p class="muted">Signals, detectors and demand were generated automatically and are unverified.</p>` : ''}
        <p class="ts-attr">Map data © OpenStreetMap contributors (ODbL)</p>`;
    }
    intersectionInspector(s) {
      const d = s.data, sum = this.intersections.find(x => x.tl_id === s.tl);
      if (!d) return `<div class="ts-panelh">${esc(sum?.name || 'Intersection')}</div><p class="muted">Loading…</p>`;
      const plan = d.plans?.[0];
      return `<div class="ts-panelh">${esc(d.name)}</div>
        <dl class="ts-kv"><dt>Signal ID</dt><dd><code>${esc(d.tl_id)}</code></dd><dt>RTDB name</dt><dd><code>${esc(d.device_name)}</code></dd>
        <dt>Control</dt><dd>${d.controllable ? 'Fixed time (virtual controller)' : 'SUMO original program'}</dd>
        <dt>Status</dt><dd>${d.verified ? 'Verified' : 'Auto-generated, unverified'}</dd></dl>
        ${d.conversion_error ? `<p class="warn">${esc(d.conversion_error)}</p>` : ''}
        <div class="ts-live-signal"></div>
        ${this.manualControlHTML(d)}
        <div class="ts-actions"><button data-act="open-intersection" data-id="${d.id}">${this.can('engineer') ? 'Edit intersection…' : 'Open in editor'}</button>${d.controllable && this.can('engineer') ? ` <button data-act="open-copy" data-id="${d.id}">Copy definitions to…</button>` : ''}</div>
        ${d.controllable ? `<div class="ts-subh">Stages (${esc(plan?.name || '')}, offset ${fmt(plan?.offset_s)} s)</div>
        <table class="ts-table"><tr><th>Stage</th><th>Groups</th><th>Green</th></tr>${(plan?.stages || []).map(ps => { const st = d.stages.find(x => x.id === ps.stage); return `<tr><td>${esc(ps.stage)}</td><td>${esc((st?.groups || []).join(', '))}</td><td>${fmt(ps.green_s)} s</td></tr>`; }).join('')}</table>
        <div class="ts-subh">Signal groups</div>
        <table class="ts-table"><tr><th>Group</th><th>Movements</th></tr>${d.signal_groups.map(g => `<tr><td>${esc(g.id)}</td><td>${g.links.map(i => { const l = d.links.find(x => x.index === i); return l ? esc(l.dir) : i; }).join(' ')}</td></tr>`).join('')}</table>` : ''}
        <div class="ts-subh">Detectors (${d.detectors.length})</div>
        <ul class="ts-list">${d.detectors.map(x => `<li>${x.type === 'e2' ? '▭' : '●'} ${esc(x.name)}</li>`).join('')}</ul>`;
    }
    renderLiveSignal() {
      const box = this.$('.ts-live-signal'), s = this.selected;
      if (!box || !s?.data || !this.live) return;
      const sig = this.live.signals[s.tl];
      if (!sig) { box.innerHTML = ''; return; }
      box.innerHTML = `<div class="ts-subh">Live</div><dl class="ts-kv"><dt>Stage</dt><dd>${esc(sig.st || '–')} ${sig.m === 'native' ? '(SUMO program)' : ''}</dd>
        <dt>Plan / cycle</dt><dd>${esc(sig.p || '–')} ${sig.c ? fmt(sig.c) + ' s' : ''}</dd>
        <dt>Aspects</dt><dd class="ts-aspects">${[...(sig.s || '')].map(c => `<span style="background:${SIGNAL_COLORS[c] || '#888'}" title="${c}"></span>`).join('')}</dd></dl>`;
    }
    edgeInspector(s) {
      const e = this.geometry?.edges[s.index];
      if (!e) return '';
      const l = this.live?.links.get(s.index);
      return `<div class="ts-panelh">${esc(e.name || 'Unnamed road')}</div>
        <dl class="ts-kv"><dt>Edge</dt><dd><code>${esc(e.id)}</code></dd><dt>Type</dt><dd>${esc(e.type || '–')}</dd><dt>Lanes</dt><dd>${e.lanes}</dd>
        <dt>Speed limit</dt><dd>${fmt(e.speed * 3.6)} km/h</dd>
        ${l ? `<dt>Vehicles</dt><dd>${l.n} (${l.q} queued)</dd><dt>Speed</dt><dd>${fmt(l.r * 100)}% of limit</dd>` : ''}</dl>`;
    }
    vehicleInspector(s) {
      const lv = this.live, v = lv?.vehicles.get(s.key), info = lv?.names.get(s.key);
      if (!v) return `<div class="ts-panelh">Vehicle</div><p class="muted">The vehicle has left the network or the view.</p>`;
      const type = lv.types[info?.type ?? 0];
      return `<div class="ts-panelh">Vehicle ${esc(info?.id || s.key)}</div>
        <dl class="ts-kv"><dt>Type</dt><dd>${esc(type?.id || '–')} (${esc(type?.class || '')})</dd><dt>Speed</dt><dd>${fmt(v.s * 3.6)} km/h</dd>
        <dt>Heading</dt><dd>${fmt(v.h)}°</dd><dt>State</dt><dd>${v.f & 2 ? 'stopped' : 'moving'}${v.f & 1 ? ', braking' : ''}</dd></dl>
        <button data-act="follow">${this.followKey === s.key ? 'Stop following' : 'Follow (F)'}</button>`;
    }
    scenarioInspector(s) {
      const sc = (this.detail?.scenarios || []).find(x => x.id === s.id);
      if (!sc) return '';
      const eng = this.can('engineer'), t = sc.timing, dis = eng ? '' : 'disabled';
      const num = (name, val, step, unit) => `<label class="ts-field"><span>${name}</span><input type="number" step="${step}" data-timing="${name}" value="${val}" ${dis}> ${unit}</label>`;
      return `<div class="ts-panelh">${esc(sc.name)}</div>
        <dl class="ts-kv"><dt>Window</dt><dd>${esc(sc.start_time)} for ${fmt(sc.duration_s / 60)} min, ${fmt(sc.warmup_s / 60)} min warm-up</dd>
        <dt>Day type</dt><dd>${esc(sc.day_type)}${sc.date ? ' (' + esc(sc.date) + ')' : ''}</dd><dt>Demand</dt><dd>${fmt(sc.demand.vehicles)} vehicles, ${esc(sc.demand.method)}, ${sc.demand.calibrated ? 'calibrated' : 'uncalibrated'}</dd>
        <dt>Revision</dt><dd>${sc.revision}</dd></dl>
        <form class="ts-form" data-scenario="${sc.id}" data-revision="${sc.revision}">
          <div class="ts-subh">Signal timing defaults</div>
          ${num('amber_s', t.amber_s, 0.5, 's')}${num('all_red_min_s', t.all_red_min_s, 0.5, 's')}${num('min_green_s', t.min_green_s, 1, 's')}
          ${num('ped_walk_min_s', t.ped_walk_min_s, 1, 's')}${num('ped_clearance_min_s', t.ped_clearance_min_s, 1, 's')}${num('ped_walking_speed_mps', t.ped_walking_speed_mps, 0.1, 'm/s')}
          <div class="ts-subh">Simulation</div>
          <label class="ts-field"><span>Seed</span><input type="number" name="seed" value="${sc.sim.seed}" ${dis}></label>
          <label class="ts-field"><span>Step length</span><input type="number" step="0.1" name="step" value="${sc.sim.step_length_s}" ${dis}> s</label>
          ${eng ? '<button class="primary" data-act="save-scenario" type="button">Save as new revision</button>' : ''}
        </form>
        <div class="ts-actions"><button data-act="open-scenario" data-id="${sc.id}">Open scenario editor…</button> ${this.can('operate') ? `<button data-act="open-batches" data-id="${sc.id}">Run batch…</button>` : ''}</div>
        ${sc.parent_id ? '<p class="muted">Derived scenario: open the editor to see inherited settings.</p>' : ''}${(sc.tags || []).length ? `<p>${sc.tags.map(t => `<span class="ts-chip">${esc(t)}</span>`).join(' ')}</p>` : ''}`;
    }
    runInspector(s) {
      const r = (this.detail?.runs || []).find(x => x.id === s.id);
      if (!r) return '';
      const live = r.state === 'running' || r.state === 'paused';
      return `<div class="ts-panelh">Run ${esc(new Date(r.created_at).toLocaleString())}</div>
        <dl class="ts-kv"><dt>Scenario</dt><dd>${esc(r.scenario_name)} (rev ${r.scenario_revision})</dd><dt>State</dt><dd><span class="ts-dot ${r.state}"></span>${esc(r.state)}</dd>
        <dt>Seed</dt><dd>${r.seed}</dd><dt>Started by</dt><dd>${esc(r.created_by)}</dd></dl>
        ${r.error ? `<p class="warn">${esc(r.error)}</p>` : ''}
        ${live ? `<button data-act="watch" data-id="${r.id}">Watch live</button>` : ''}
        ${r.summary ? summaryHTML(r.summary) : ''}
        <p><button class="ts-link" data-act="dl-manifest" data-id="${r.id}">Download run manifest</button>${r.summary ? ` · <button class="ts-link" data-act="run-report" data-id="${r.id}">PDF report</button>` : ''}</p>
        ${live && this.can('operate') ? `<div class="ts-actions"><button data-act="run-save-state" data-id="${r.id}">Save state now</button> <span class="muted">Fork later from this moment to compare what-ifs.</span></div>` : ''}
        ${(r.states || []).length ? `<div class="ts-subh">Saved states</div><ul class="ts-list">${r.states.map(st => `<li>${clock(st.sim_time)} <span class="muted">by ${esc(st.saved_by)}</span> ${this.can('operate') ? `<button data-act="run-fork" data-id="${r.id}" data-state="${esc(st.id)}">Fork…</button>` : ''}</li>`).join('')}</ul>` : ''}
        ${r.fork_of ? `<p class="muted">Forked from run ${esc(r.fork_of.run_id.slice(-8))} at ${clock(r.fork_of.sim_time)}.</p>` : ''}
        ${r.on_draft ? '<p class="warn">Ran against an unpublished draft network version.</p>' : ''}${r.variant ? `<p>Variant <b>${esc(r.variant)}</b> (batch run)</p>` : ''}
        <div class="ts-actions">${r.state === 'completed' ? `<button data-act="open-results" data-id="${r.id}">Results…</button> <button data-act="open-compare" data-id="${r.id}">Compare…</button>` : ''}
          ${!live && this.can('operate') ? `<button data-act="run-rerun" data-id="${r.id}">Re-run</button>` : ''}
          ${!live && this.can('operate') ? `<button data-act="run-pin" data-id="${r.id}" data-pinned="${r.pinned ? 1 : 0}">${r.pinned ? 'Unpin' : 'Pin (keep)'}</button>` : ''}
          ${!live && this.can('engineer') ? `<button data-act="run-purge" data-id="${r.id}">Purge raw outputs</button>` : ''}
          ${(r.incidents || []).length && this.can('engineer') ? `<button data-act="run-save-inc" data-id="${r.id}">Save ${r.incidents.length} incident(s) as scenario…</button>` : ''}</div>
        ${!live && this.can('engineer') ? `<button data-act="delete-run" data-id="${r.id}">Delete run</button>` : ''}`;
    }

    renderBottom() {
      const el = this.$('.ts-bottom');
      if (!el) return;
      const tabs = [['events', 'Events'], ['incidents', 'Incidents'], ['import', 'Jobs'], ['health', 'Health'], ['summary', 'Run summary']];
      let body = '';
      if (this.bottomTab === 'events') body = this.events.length ? `<ul class="ts-events">${this.events.slice().reverse().map(e => `<li><span class="t">${clock(e.sim_time)}</span><span class="k ${esc(e.kind)}">${esc(e.kind)}</span> ${esc(e.message)}${e.actor ? ` <span class="muted">— ${esc(e.actor)}</span>` : ''}</li>`).join('')}</ul>` : '<p class="muted">Run events appear here.</p>';
      else if (this.bottomTab === 'import') body = this.importBody();
      else if (this.bottomTab === 'incidents') body = this.incidentsBody();
      else if (this.bottomTab === 'health') body = this.healthBody();
      else body = this.summaryBody();
      el.innerHTML = `<div class="ts-tabs">${tabs.map(([k, l]) => `<button class="${this.bottomTab === k ? 'on' : ''}" data-tab="${k}">${l}</button>`).join('')}</div><div class="ts-tabbody">${body}</div>`;
    }
    importBody() {
      const d = this.importDraft;
      if (d) {
        const sides = [['auto', 'Detect automatically'], ['left', 'Left-hand traffic'], ['right', 'Right-hand traffic']];
        const tooBig = d.source === 'overpass' && this.drawn && this.drawn.km2 > (this.status?.max_import_km2 || 25);
        return `<div class="ts-import">
          <label class="ts-field"><span>Name</span><input name="ts-net-name" value="${esc(d.name)}" placeholder="e.g. Rondebosch Main Road" maxlength="120"></label>
          ${d.source === 'upload' ? `<label class="ts-field"><span>OSM file</span><input type="file" name="ts-file" accept=".osm,.xml,.gz"> ${d.upload ? `<span class="muted">${fmt(d.upload.bytes / 1e6, 1)} MB uploaded</span>` : ''}</label>` : ''}
          <label class="ts-field"><span>Driving side</span><select name="ts-side">${sides.map(([v, l]) => `<option value="${v}" ${d.driving_side === v ? 'selected' : ''}>${l}</option>`).join('')}</select></label>
          <p>${this.drawn ? `Area: <b>${fmt(this.drawn.km2, 2)} km²</b>` : 'Draw the area on the map.'} ${tooBig ? `<span class="warn">Downloads are limited to ${this.status.max_import_km2} km²; choose a smaller area or upload an OSM file.</span>` : ''}</p>
          <div class="ts-actions"><button class="primary" data-act="submit-import" ${this.drawn && !tooBig ? '' : 'disabled'}>Import</button> <button data-act="cancel-draft">Cancel</button></div>
          <p class="muted">Road data comes from OpenStreetMap (© OpenStreetMap contributors, ODbL). Signals, detectors and traffic are generated automatically; review them before relying on results.</p></div>`;
      }
      const job = this.detail?.job;
      if (!job) return '<p class="muted">No import for this network.</p>';
      return `<div class="ts-job"><p><b>${esc(job.state)}</b>${job.error ? ` — <span class="warn">${esc(job.error)}</span>` : ''}
        ${(job.state === 'running' || job.state === 'queued') && this.can('engineer') ? ` <button data-act="cancel-job" data-id="${job.id}">Cancel</button>` : ''}</p>
        <ol class="ts-steps">${job.steps.map(s => `<li class="${s.state}"><span class="ts-step-i"></span><b>${esc(s.label)}</b> ${s.detail ? `<span class="muted">${esc(s.detail)}</span>` : ''}</li>`).join('')}</ol>
        ${job.log_excerpt ? `<details><summary>Technical detail</summary><pre>${esc(job.log_excerpt)}</pre></details>` : ''}</div>`;
    }
    healthBody() {
      const v = (this.detail?.versions || []).slice(-1)[0];
      if (!v) return '<p class="muted">No network version yet.</p>';
      const items = v.health?.items || [];
      return `<p>${items.length} findings: ${Object.entries(v.health?.counts || {}).map(([k, n]) => `${n} ${k}`).join(', ')}</p>
        <ul class="ts-health">${items.map((h, i) => `<li class="${esc(h.severity)}"><span class="sev">${esc(h.severity)}</span> ${esc(h.message)} ${h.lat ? `<button class="ts-link" data-act="goto" data-i="${i}">Show</button>` : ''}</li>`).join('')}</ul>`;
    }
    summaryBody() {
      const r = (this.detail?.runs || []).find(x => x.summary);
      if (!r) return '<p class="muted">Finished runs show their results here.</p>';
      return `<p><b>${esc(r.scenario_name)}</b> — ${esc(new Date(r.created_at).toLocaleString())} (${esc(r.state)})</p>${summaryHTML(r.summary)}`;
    }

    renderStatusBar() {
      const el = this.$('.ts-status');
      if (!el) return;
      const st = this.runStatus;
      const conn = { idle: '', connecting: 'connecting…', live: 'live', reconnecting: 'reconnecting…', error: 'error' }[this.conn.state] || '';
      el.innerHTML = st ? `<span class="ts-clock">${clock(st.sim_time)}</span>
        <span>${st.state === 'paused' ? '❚❚ paused' : st.state === 'running' ? '▶ ' + speedLabel(st.speed) : esc(st.state)}${st.state === 'running' ? ` (${fmt(st.real_time_factor, 1)}× actual)` : ''}</span>
        <span>${st.sim_time < st.measure_s ? 'warm-up' : 'measuring'}</span>
        <span>${fmt(st.running)} running · ${fmt(st.inserted)} in · ${fmt(st.arrived)} arrived · ${fmt(st.waiting)} waiting</span>
        <span>${fmt(st.teleports)} teleports</span><span>${fmt(st.mean_speed_kmh, 1)} km/h</span>
        ${(st.controllers || []).map(c => `<span class="ts-ctl ${c.state}" title="${esc(c.name)}: ${c.sites} intersections, ${c.missed} missed deadlines, ${c.interventions} interventions">⚙ ${esc(c.name)} ${c.state === 'ok' ? fmt(c.latency_ms, 1) + ' ms' : esc(c.state)}</span>`).join('')}
        <span class="ts-spacer"></span><span class="ts-conn ${this.conn.state}" title="${esc(this.conn.msg)}">● ${conn}</span><span>${st.viewers || 0} viewing</span>`
        : `<span>${this.network ? esc(this.network.name) : 'No network open'}</span><span class="ts-spacer"></span><span class="ts-conn ${this.conn.state}" title="${esc(this.conn.msg)}">${conn ? '● ' + conn : ''}</span>
           <span class="muted">${this.status ? `service ${esc(this.status.service_version)} · SUMO ${esc(this.status.sumo_version || '?')}` : ''}</span>`;
    }

    // ---------- Events ----------
    onChange(e) {
      const t = e.target;
      if (this.onChangeP3(t)) return;
      if (this.onChangeP2(t)) return;
      if (t.dataset.layer) { this.layers[t.dataset.layer] = t.checked; this.updateZoomLayers(); this.renderMenu(); return; }
      if (t.name === 'ts-speed') { this.setSpeed(Number(t.value)); return; }
      if (t.name === 'ts-file' && t.files?.[0]) { this.uploadFile(t.files[0]); return; }
      if (t.name === 'ts-net-name' && this.importDraft) this.importDraft.name = t.value;
      if (t.name === 'ts-side' && this.importDraft) this.importDraft.driving_side = t.value;
    }
    onClick(e) {
      const tab = e.target.closest('[data-tab]');
      if (tab) { this.bottomTab = tab.dataset.tab; this.renderBottom(); return; }
      const b = e.target.closest('[data-act]');
      if (!b || b.disabled) return;
      const act = b.dataset.act, id = b.dataset.id;
      if (b.classList.contains('ts-mi')) this.shadowRoot.activeElement?.blur(); // close the menu
      if (act.startsWith('speed-')) { this.setSpeed(Number(act.slice(6))); return; }
      if (this.onClickP2(act, b, e)) return;
      if (this.onClickP3(act, b, e)) return;
      if (act.startsWith('toggle-')) { const k = act.slice(7); this.layers[k] = !this.layers[k]; this.updateZoomLayers(); this.renderMenu(); this.renderLayers(); return; }
      switch (act) {
        case 'new-map': this.startImport('overpass'); break;
        case 'new-upload': this.startImport('upload'); break;
        case 'tool-rect': this.setTool('rect'); break;
        case 'tool-polygon': this.setTool('polygon'); this.drawLayer.clearLayers(); break;
        case 'submit-import': this.submitImport(); break;
        case 'cancel-draft': this.cancelImportDraft(); break;
        case 'cancel-job': this.api.call('cancel_import', { id }).then(() => this.flash('Cancelling import…')).catch(err => this.flash(err.message, true)); break;
        case 'open-net': this.openNetwork(id); break;
        case 'close': this.closeNetwork(); break;
        case 'props': this.select({ kind: 'network' }); break;
        case 'fit': if (this.geometry) { const g = this.geometry.bbox; this.map.fitBounds([[g[1], g[0]], [g[3], g[2]]]); } break;
        case 'sel-scenario': this.select({ kind: 'scenario', id }); break;
        case 'sel-run': this.select({ kind: 'run', id }); break;
        case 'start': this.startSim(); break;
        case 'pause': this.togglePause(); break;
        case 'step': this.control('step'); break;
        case 'stop': if (confirm('Stop the simulation and compute results?')) this.control('stop'); break;
        case 'watch': this.watchRun(id); break;
        case 'follow': this.followKey = this.followKey === this.selected.key ? null : this.selected.key; this.renderInspector(); break;
        case 'save-scenario': this.saveScenario(b.closest('form')); break;
        case 'summary': { const r = (this.detail?.runs || []).find(x => x.summary); if (r) this.select({ kind: 'run', id: r.id }); this.bottomTab = 'summary'; this.renderBottom(); break; }
        case 'health': this.bottomTab = 'health'; this.renderBottom(); break;
        case 'goto': { const h = (this.detail.versions.slice(-1)[0].health.items || [])[Number(b.dataset.i)]; if (h) this.map.setView([h.lat, h.lon], 18); break; }
        case 'dl-csv': this.download(`/api/v1/networks/${this.network.id}/signals.csv`, 'traffic-signals.csv'); break;
        case 'dl-geojson': this.download(`/api/v1/networks/${this.network.id}/signals.geojson`, 'traffic-signals.geojson'); break;
        case 'dl-manifest': this.download(`/api/v1/runs/${id}/manifest`, `run-${id}.json`); break;
        case 'delete-run': {
          const r = (this.detail?.runs || []).find(x => x.id === id);
          const label = r ? `${r.scenario_name}, ${new Date(r.created_at).toLocaleString()}` : 'this run';
          if (!confirm(`Delete the run "${label}" and its results? This cannot be undone.`)) break;
          this.api.call('delete_run', { id }).then(() => {
            if (this.selected?.kind === 'run' && this.selected.id === id) this.selected = { kind: 'network' };
            this.flash('Run deleted.');
            this.loadDetail();
          }).catch(err => this.flash(err.message, true));
          break;
        }
        case 'delete-net': if (confirm(`Delete network "${this.network.name}", its scenarios and runs? This cannot be undone.`)) this.api.call('delete_network', { id: this.network.id }, crypto.randomUUID()).then(() => { this.closeNetwork(); this.refreshNetworks(); this.flash('Network deleted.'); }).catch(err => this.flash(err.message, true)); break;
        case 'shortcuts': alert('Space: start, pause or resume\n.  : step one control interval\n+ / - : faster / slower\nF : follow the selected vehicle\nEsc : cancel the current drawing tool'); break;
        case 'inc-goto': this.map.setView([Number(b.dataset.lat), Number(b.dataset.lon)], 18); break;
        case 'about': alert(`Traffic Simulation Studio\nService ${this.status?.service_version || '?'} · SUMO ${this.status?.sumo_version || '?'}\n\nMap data © OpenStreetMap contributors (ODbL).\nSimulation by Eclipse SUMO (EPL-2.0).`); break;
      }
    }
    async saveScenario(form) {
      const sc = (this.detail?.scenarios || []).find(x => x.id === form.dataset.scenario);
      if (!sc) return;
      const timing = { ...sc.timing };
      form.querySelectorAll('[data-timing]').forEach(i => { timing[i.dataset.timing] = Number(i.value); });
      const changes = { timing, seed: Number(form.querySelector('[name=seed]').value), step_length_s: Number(form.querySelector('[name=step]').value) };
      try {
        await this.api.call('update_scenario', { id: sc.id, revision: Number(form.dataset.revision), changes }, crypto.randomUUID());
        this.flash('Scenario saved as a new revision.');
        await this.loadDetail(true);
        this.renderInspector();
      } catch (e) { this.flash(e.message, true); }
    }
    async download(path, name) {
      try {
        const res = await this.api.rest(path);
        const url = URL.createObjectURL(await res.blob());
        const a = document.createElement('a'); a.href = url; a.download = name; document.body.appendChild(a); a.click(); a.remove();
        setTimeout(() => URL.revokeObjectURL(url), 5000);
      } catch (e) { this.flash(e.message, true); }
    }
  }

  function summaryHTML(s) {
    return `<dl class="ts-kv ts-summary">
      <dt>Measured</dt><dd>${s.measure_to_s > s.measure_from_s ? `${clock(s.measure_from_s)}–${clock(s.measure_to_s)}${s.partial ? ' (partial)' : ''}` : `not reached: the run ended during warm-up, before ${clock(s.measure_from_s)}`}</dd>
      <dt>Trips</dt><dd>${fmt(s.trips_measured)} completed</dd>
      <dt>Mean travel time</dt><dd>${fmt(s.mean_travel_time_s)} s (85th pct ${fmt(s.p85_travel_time_s)} s)</dd>
      <dt>Mean delay</dt><dd>${fmt(s.mean_delay_s)} s per trip</dd><dt>Mean waiting</dt><dd>${fmt(s.mean_waiting_s)} s</dd>
      <dt>Mean speed</dt><dd>${fmt(s.mean_speed_kmh, 1)} km/h</dd>
      <dt>Vehicle-km / hours</dt><dd>${fmt(s.vehicle_km)} km / ${fmt(s.vehicle_hours, 1)} h</dd><dt>Total delay</dt><dd>${fmt(s.total_delay_hours, 1)} h</dd>
      <dt>Vehicles</dt><dd>${fmt(s.inserted)} inserted, ${fmt(s.running_at_end)} still running, ${fmt(s.waiting_to_insert_at_end)} waiting</dd>
      ${s.co2_kg ? `<dt>Emissions</dt><dd>${fmt(s.co2_kg)} kg CO₂, ${fmt(s.fuel_l)} l fuel, ${fmt(s.nox_g)} g NOx, ${fmt(s.pmx_g, 1)} g PM</dd>` : ''}
      <dt>Teleports</dt><dd>${fmt(s.teleports)}</dd><dt>Wall time</dt><dd>${fmt(s.wall_s, 1)} s (${fmt(s.mean_real_time_factor)}× real time)</dd>
    </dl>${(s.data_quality_notes || []).map(n => `<p class="warn">${esc(n)}</p>`).join('')}`;
  }
  // Compact run label for the narrow tree, e.g. "25 Oct, 09:42".
  function shortTime(iso) {
    const d = new Date(iso);
    return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' }) + ', ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false });
  }
  function ringOfBounds(b) { return [[b.getWest(), b.getSouth()], [b.getEast(), b.getSouth()], [b.getEast(), b.getNorth()], [b.getWest(), b.getNorth()], [b.getWest(), b.getSouth()]]; }
  function areaKm2(ring) {
    if (!ring || ring.length < 3) return 0;
    const lat0 = ring.reduce((a, p) => a + p[1], 0) / ring.length, lon0 = ring.reduce((a, p) => a + p[0], 0) / ring.length;
    const kx = Math.cos(lat0 * Math.PI / 180) * 111.32, ky = 110.574;
    let sum = 0;
    for (let i = 0; i < ring.length; i++) { const a = ring[i], b = ring[(i + 1) % ring.length]; sum += (a[0] - lon0) * kx * (b[1] - lat0) * ky - (b[0] - lon0) * kx * (a[1] - lat0) * ky; }
    return Math.abs(sum) / 2;
  }

  const TRASH_ICON = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M19 6l-1 14H6L5 6"/><path d="M10 11v6M14 11v6"/></svg>';
  const LEAFLET_FALLBACK_CSS = `.leaflet-pane,.leaflet-tile,.leaflet-marker-icon,.leaflet-marker-shadow,.leaflet-tile-container,.leaflet-pane>svg,.leaflet-pane>canvas,.leaflet-zoom-box,.leaflet-image-layer,.leaflet-layer{position:absolute;left:0;top:0}.leaflet-container{overflow:hidden}.leaflet-tile{user-select:none;visibility:hidden}.leaflet-tile-loaded{visibility:inherit}.leaflet-container img.leaflet-tile{max-width:none!important}.leaflet-pane{z-index:400}.leaflet-tile-pane{z-index:200}.leaflet-overlay-pane{z-index:400}.leaflet-marker-pane{z-index:600}.leaflet-tooltip-pane{z-index:650}.leaflet-popup-pane{z-index:700}.leaflet-control{position:relative;z-index:800;pointer-events:auto}.leaflet-top,.leaflet-bottom{position:absolute;z-index:1000;pointer-events:none}.leaflet-top{top:0}.leaflet-right{right:0}.leaflet-bottom{bottom:0}.leaflet-left{left:0}.leaflet-control-zoom a{display:block;width:30px;height:30px;line-height:30px;text-align:center;background:#fff;color:#000;text-decoration:none;font:bold 18px monospace}.leaflet-left .leaflet-control{margin-left:10px}.leaflet-top .leaflet-control{margin-top:10px}.leaflet-control-attribution{background:rgba(255,255,255,.8);padding:0 5px;font-size:11px}.leaflet-tooltip{position:absolute;padding:4px 6px;background:#fff;border:1px solid #ccc;border-radius:3px;white-space:nowrap;pointer-events:none}`;

  // ---------- P2: workspace views ----------
  // Larger tools open in a workspace over the map and inspector: adapters,
  // scenario editor, batches, results, comparison, intersection and network
  // editors, audit log. Each view renders HTML from state; buttons carry
  // data-act and are handled in onClickP2.

  // Small SVG line chart: series [{label, values, color}], x labels from
  // start/interval. Returns markup.
  function lineChart(series, opts = {}) {
    series = series.map(s => ({ ...s, values: s.values || [] }));
    const W = opts.width || 640, H = opts.height || 180, P = { l: 44, r: 10, t: 10, b: 24 };
    const all = series.flatMap(s => s.values.filter(Number.isFinite));
    if (!all.length) return '<p class="muted">No data.</p>';
    const n = Math.max(...series.map(s => s.values.length));
    let lo = Math.min(0, ...all), hi = Math.max(...all);
    if (hi === lo) hi = lo + 1;
    const x = i => P.l + (W - P.l - P.r) * (n <= 1 ? 0 : i / (n - 1));
    const y = v => H - P.b - (H - P.t - P.b) * (v - lo) / (hi - lo);
    const ticks = 4, grid = [];
    for (let k = 0; k <= ticks; k++) {
      const v = lo + (hi - lo) * k / ticks;
      grid.push(`<line x1="${P.l}" x2="${W - P.r}" y1="${y(v)}" y2="${y(v)}" class="g"/><text x="${P.l - 4}" y="${y(v) + 4}" text-anchor="end">${fmt(v, hi - lo < 10 ? 1 : 0)}</text>`);
    }
    const step = Math.max(1, Math.ceil(n / 8));
    for (let i = 0; i < n; i += step) grid.push(`<text x="${x(i)}" y="${H - 6}" text-anchor="middle">${clock((opts.start || 0) + i * (opts.interval || 60)).slice(0, 5)}</text>`);
    if (Number.isFinite(opts.markAt)) grid.push(`<line x1="${x(opts.markAt)}" x2="${x(opts.markAt)}" y1="${P.t}" y2="${H - P.b}" class="m"/>`);
    const paths = series.map(s => {
      const d = s.values.map((v, i) => Number.isFinite(v) ? `${i ? 'L' : 'M'}${x(i).toFixed(1)},${y(v).toFixed(1)}` : '').join('');
      return `<path d="${d}" fill="none" stroke="${s.color}" stroke-width="2"/>`;
    }).join('');
    const legend = series.length > 1 ? `<div class="ts-legend2">${series.map(s => `<span><i style="background:${s.color}"></i>${esc(s.label)}</span>`).join('')}</div>` : '';
    return `<svg class="ts-chart" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">${grid.join('')}${paths}</svg>${legend}`;
  }
  function barChart(groups, opts = {}) {
    groups = groups.map(g => ({ ...g, counts: g.counts || [] }));
    // groups: [{label, color, counts}] drawn as overlaid outlines per bin.
    const W = opts.width || 640, H = opts.height || 150, P = { l: 36, r: 8, t: 8, b: 22 };
    const n = Math.max(1, ...groups.map(g => g.counts.length));
    const hi = Math.max(1, ...groups.flatMap(g => g.counts));
    const bw = (W - P.l - P.r) / n;
    const parts = groups.map((g, gi) => g.counts.map((c, i) => `<rect x="${P.l + i * bw + gi * bw / groups.length}" y="${H - P.b - (H - P.t - P.b) * c / hi}" width="${Math.max(1, bw / groups.length - 1)}" height="${(H - P.t - P.b) * c / hi}" fill="${g.color}" opacity=".75"/>`).join('')).join('');
    const labels = [];
    const step = Math.max(1, Math.ceil(n / 10));
    for (let i = 0; i < n; i += step) labels.push(`<text x="${P.l + i * bw}" y="${H - 6}">${fmt(i * (opts.bin || 30) / 60, 1)}′</text>`);
    return `<svg class="ts-chart" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">${parts}${labels.join('')}<text x="${P.l}" y="${P.t + 8}">${fmt(hi)}</text></svg>`;
  }
  const PALETTE = ['#2563eb', '#dc2626', '#16a34a', '#d97706', '#7c3aed', '#0891b2'];
  const SERIES_LABEL = { delay_veh_h: 'Delay (vehicle-hours)', delay_s: 'Delay (s per vehicle)', queue_veh: 'Queue (vehicles)', travel_time_s: 'Travel time (s)', volume_vph: 'Volume (veh/h)' };
  const SECTION_LABEL = { window: 'time window', demand: 'demand', timing: 'signal timing', sim: 'simulation settings', control: 'control', incidents: 'incidents', observability: 'observability', variants: 'variants' };
  const INCIDENT_TYPES = [
    ['lane_closure', 'Lane closure'], ['road_closure', 'Road closure'], ['speed_restriction', 'Speed restriction / roadworks'], ['accident', 'Accident'],
    ['stalled_vehicle', 'Stalled vehicle'], ['signal_failure', 'Signal failure'], ['detector_fault', 'Detector fault'], ['comms_failure', 'Communications failure'],
    ['demand_surge', 'Demand surge'], ['weather', 'Weather'], ['emergency_vehicle', 'Emergency vehicle'],
  ];
  const parseSeeds = text => {
    const out = new Set();
    for (const part of String(text).split(/[,\s]+/).filter(Boolean)) {
      const m = part.match(/^(\d+)-(\d+)$/);
      if (m) for (let i = +m[1]; i <= +m[2] && out.size < 200; i++) out.add(i);
      else if (/^\d+$/.test(part)) out.add(+part);
    }
    return [...out];
  };
  const hhmmToS = v => { const m = String(v).match(/^(\d{1,2}):(\d{2})$/); return m ? +m[1] * 3600 + +m[2] * 60 : NaN; };
  const deepCopy = v => JSON.parse(JSON.stringify(v));

  const P2 = {
    // ----- workspace frame -----
    openWork(mode, state = {}) {
      this.work = { mode, ...state };
      this.renderWork();
      if (this.workLoaders[mode]) this.workLoaders[mode].call(this);
    },
    closeWork() { this.work = null; this.highlight = null; this.heat = null; this.diffMap = null; this.pickMode = null; this.odLines = null; this.renderWork(); },
    renderWork() {
      const el = this.$('.ts-work');
      if (!el) return;
      if (!this.work) { el.hidden = true; el.innerHTML = ''; return; }
      const r = this.workViews[this.work.mode];
      const title = { adapters: 'Control adapters', scenario: 'Scenario editor', batches: 'Batch runs', results: 'Results explorer', compare: 'Compare runs', intersection: 'Intersection editor', network: 'Network editor', audit: 'Audit log' }[this.work.mode] || '';
      // Editors that use the map keep it visible: the workspace docks right.
      el.classList.toggle('dock', !!this.work.dock);
      el.hidden = false;
      el.innerHTML = `<div class="ts-workh"><b>${esc(this.work.title || title)}</b>${this.work.dock ? `<button data-act="w-undock" title="Enlarge">⤢</button>` : this.work.canDock ? `<button data-act="w-dock" title="Show the map">◧ Map</button>` : ''}<button data-act="w-close" title="Close (Esc)">✕</button></div><div class="ts-workb">${r ? this.safeView(r) : ''}</div>`;
    },
    safeView(r) { try { return r.call(this); } catch (e) { console.error('traffic-studio view', e); return `<p class="warn">This view failed to render: ${esc(e.message)}</p>`; } },
    async callOk(op, payload, msg) {
      try { const r = await this.api.call(op, payload, crypto.randomUUID()); if (msg) this.flash(msg); return r; } catch (e) { this.flash(e.message, true); return null; }
    },

    // ----- adapters (CTL-12) -----
    workLoaders: {
      async adapters() { this.work.data = await this.api.call('list_adapters').catch(e => ({ error: e.message })); this.renderWork(); },
      async batches() { await this.loadBatches(); },
      async results() { await this.loadResults(); },
      async compare() { await this.loadCompare(); },
      async audit() { this.work.data = await this.api.call('get_audit', { limit: 300 }).catch(e => ({ error: e.message })); this.renderWork(); },
      async scenario() { await this.loadScenarioWork(); },
      async intersection() { await this.loadIntersectionWork(); },
      async network() { await this.loadNetworkWork(); },
    },
    workViews: {
      adapters() {
        const d = this.work.data;
        if (!d) return '<p class="muted">Loading…</p>';
        if (d.error) return `<p class="warn">${esc(d.error)}</p>`;
        const admin = this.can('admin');
        const rows = d.adapters.map(a => {
          const h = a.health || {};
          return `<tr><td><b>${esc(a.id)}</b><br><span class="muted">${esc(a.name)}</span></td><td>${a.enabled ? 'enabled' : '<span class="warn">disabled</span>'}</td>
            <td><span class="ts-dot ${h.connected ? 'running' : 'failed'}"></span>${h.connected ? 'connected' : 'not connected'}${h.version ? `<br><span class="muted">${esc(h.name || '')} ${esc(h.version)}</span>` : ''}</td>
            <td>${fmt(h.latency_ms, 2)} ms</td><td>${fmt(h.missed_deadlines)}</td><td>${fmt(h.interventions)}</td><td>${fmt(h.active_runs)}</td>
            <td>${admin ? `<button data-act="ad-toggle" data-id="${esc(a.id)}">${a.enabled ? 'Disable' : 'Enable'}</button> <button data-act="ad-rotate" data-id="${esc(a.id)}">Rotate key</button> <button data-act="ad-delete" data-id="${esc(a.id)}">Delete</button>` : ''}</td></tr>`;
        }).join('');
        const created = this.work.created ? `<div class="ts-callout"><b>Adapter key for ${esc(this.work.created.adapter.id)}</b> — shown once; store it like a password:<pre class="ts-key">${esc(this.work.created.key)}</pre>
          ${this.work.created.setup ? `<p>${esc(this.work.created.setup.note)}</p><pre>${esc(JSON.stringify(this.work.created.setup.manifest_service, null, 2))}</pre>` : ''}</div>` : '';
        const dev = d.dev_nats ? `<div class="ts-callout">Development: adapters connect to the built-in NATS server at <code>${esc(d.dev_nats.url)}</code> as <code>${esc(d.dev_nats.user)}</code> with password <code>${esc(d.dev_nats.password)}</code>, whatever their ID. In production they use XACT's NATS with their own account.</div>` : '';
        return `${created}${dev}<p>Built-in strategies: ${d.builtins.map(esc).join(', ')}. External adapters speak the Control Adapter Protocol over NATS (see docs/cap/README.md).${d.nats ? '' : ' <span class="warn">The service has no NATS connection, so external adapters cannot connect.</span>'}</p>
          <table class="ts-table wide"><tr><th>Adapter</th><th>State</th><th>Connection</th><th>Latency</th><th>Missed</th><th>Interventions</th><th>Runs</th><th></th></tr>${rows || '<tr><td colspan="8" class="muted">No adapters registered.</td></tr>'}</table>
          ${admin ? `<form class="ts-inline" data-form="ad-new"><b>Register</b> <input name="id" placeholder="id, e.g. maxpressure" pattern="[a-z][a-z0-9_]{1,39}" required> <input name="name" placeholder="Name"> <input name="description" placeholder="Description" size="30"> <button class="primary" data-act="ad-create" type="button">Register</button></form>` : ''}`;
      },
      audit() {
        const d = this.work.data;
        if (!d) return '<p class="muted">Loading…</p>';
        if (d.error) return `<p class="warn">${esc(d.error)}</p>`;
        return `<table class="ts-table wide"><tr><th>Time</th><th>User</th><th>Operation</th><th>Object</th><th>Outcome</th><th>Detail</th></tr>${(d.entries || []).map(a => `<tr><td>${esc(new Date(a.created_at).toLocaleString())}</td><td>${esc(a.actor)}</td><td>${esc(a.operation)}</td><td><code>${esc(String(a.object_id).slice(-8))}</code></td><td>${esc(a.outcome)}</td><td>${esc(a.detail)}</td></tr>`).join('')}</table>`;
      },
      batches() { return this.batchesView(); },
      results() { return this.resultsView(); },
      compare() { return this.compareView(); },
      scenario() { return this.scenarioView(); },
      intersection() { return this.intersectionView(); },
      network() { return this.networkView(); },
    },

    // ----- batches (SIM-06) -----
    async loadBatches() {
      if (!this.network) return;
      try { this.work.list = (await this.api.call('list_batches', { network_id: this.network.id })).batches || []; } catch (e) { this.work.error = e.message; }
      this.renderWork();
      clearTimeout(this.batchTimer);
      if (this.work?.mode === 'batches' && (this.work.list || []).some(b => b.state === 'queued' || b.state === 'running')) this.batchTimer = setTimeout(() => this.work?.mode === 'batches' && this.loadBatches(), 2000);
    },
    batchesView() {
      const w = this.work, scs = this.detail?.scenarios || [];
      const sc = scs.find(s => s.id === (w.scenarioId || scs[0]?.id));
      const variants = sc?.variants || [];
      const form = this.can('operate') ? `<form class="ts-form" data-form="batch-new"><div class="ts-subh">New batch</div>
        <label class="ts-field"><span>Scenario</span><select name="scenario" data-change="batch-scenario">${scs.map(s => `<option value="${s.id}" ${s.id === sc?.id ? 'selected' : ''}>${esc(s.name)}</option>`).join('')}</select></label>
        <label class="ts-field"><span>Seeds</span><input name="seeds" value="${esc(w.seeds || '1-5')}" placeholder="e.g. 1-5 or 3,7,11"></label>
        <div class="ts-field"><span>Control</span><span><label><input type="checkbox" name="variant" value="" checked> scenario's own control</label>
          ${variants.map(v => `<label><input type="checkbox" name="variant" value="${esc(v.name)}" checked> ${esc(v.name)}</label>`).join('')}
          ${variants.length ? '' : '<span class="muted">Add control variants in the scenario editor to compare strategies.</span>'}</span></div>
        <label class="ts-field"><span>Name</span><input name="name" placeholder="${esc(sc?.name || '')}"></label>
        <button class="primary" type="button" data-act="batch-start">Queue batch</button>
        <span class="muted">Each variant runs with the same seeds (common random numbers), headless and as fast as possible, ${this.status?.batch_workers || ''} at a time.</span></form>` : '';
      const list = (w.list || []).map(b => {
        const pct = b.total ? Math.round(100 * (b.items.reduce((a, it) => a + (it.state === 'completed' || it.state === 'failed' || it.state === 'cancelled' ? 1 : it.progress || 0), 0)) / b.total) : 0;
        const active = b.state === 'queued' || b.state === 'running';
        return `<div class="ts-batch"><div><b>${esc(b.name)}</b> <span class="ts-badge ${b.state}">${esc(b.state)}</span> ${b.done}/${b.total} runs
          ${active && b.queue_position ? ` · ${b.queue_position} batch(es) ahead` : ''}${active && b.remaining_s ? ` · about ${fmt(b.remaining_s / 60, 1)} min left` : ''}
          <span class="ts-spacer"></span>${active && this.can('operate') ? `<button data-act="batch-cancel" data-id="${b.id}">Cancel</button>` : ''}
          ${b.done >= 2 ? `<button data-act="batch-compare" data-id="${b.id}">Compare</button>` : ''}${!active && this.can('engineer') ? `<button class="ts-del" data-act="batch-del" data-id="${b.id}" title="Delete the batch and its runs">${TRASH_ICON}</button>` : ''}</div>
          <div class="ts-progress"><i style="width:${pct}%"></i></div>
          <details><summary>${b.items.length} runs</summary><table class="ts-table"><tr><th>Variant</th><th>Seed</th><th>State</th><th>Progress</th></tr>${b.items.map(it => `<tr><td>${esc(it.variant || 'scenario control')}</td><td>${it.seed}</td><td>${esc(it.state)}${it.error ? ` <span class="warn" title="${esc(it.error)}">⚠</span>` : ''}</td><td>${Math.round((it.progress || 0) * 100)}%</td></tr>`).join('')}</table></details></div>`;
      }).join('');
      return `${form}<div class="ts-subh">Batches</div>${w.error ? `<p class="warn">${esc(w.error)}</p>` : ''}${list || '<p class="muted">No batches yet.</p>'}`;
    },
    async startBatch(form) {
      const variants = [...form.querySelectorAll('[name=variant]:checked')].map(i => i.value);
      const seeds = parseSeeds(form.querySelector('[name=seeds]').value);
      if (!seeds.length || !variants.length) { this.flash('Choose at least one seed and one control variant.', true); return; }
      const r = await this.callOk('start_batch', { scenario_id: form.querySelector('[name=scenario]').value, seeds, variants, name: form.querySelector('[name=name]').value }, `Queued ${seeds.length * variants.length} runs.`);
      if (r) this.loadBatches();
    },

    // ----- results explorer (RES-02, KPI-09, UI-19) -----
    async loadResults() {
      const w = this.work;
      if (!w.runId) { const r = (this.detail?.runs || []).find(x => x.state === 'completed'); w.runId = r?.id; }
      if (!w.runId) { this.renderWork(); return; }
      w.loading = true; this.renderWork();
      try {
        w.overview = await this.api.call('get_results', { run_id: w.runId, interval_s: w.interval || 60 });
        if (w.object && w.object !== 'network') w.detail = await this.api.call('get_results', { run_id: w.runId, object: w.object, id: w.objectId, interval_s: w.interval || 60 });
        else w.detail = w.overview;
        if (w.heatOn) await this.loadHeat();
        w.error = null;
      } catch (e) { w.error = e.message; w.overview = null; }
      w.loading = false;
      this.renderWork();
    },
    async loadHeat() {
      const w = this.work;
      const h = await this.api.call('get_results', { run_id: w.runId, object: 'heatmap', id: w.heatMetric || 'speed_kmh', interval_s: w.interval || 60 });
      const idx = new Map(this.geometry.edges.map((e, i) => [e.id, i]));
      this.heat = { ...h, index: h.edges.map(e => idx.get(e)), t: w.heatT ?? Math.floor(h.values[0]?.length / 2 || 0) };
    },
    resultsView() {
      const w = this.work, runs = (this.detail?.runs || []).filter(r => r.state === 'completed');
      if (!runs.length) return '<p class="muted">Results appear here when a run completes.</p>';
      const head = `<div class="ts-inline"><label>Run <select data-change="res-run">${runs.map(r => `<option value="${r.id}" ${r.id === w.runId ? 'selected' : ''}>${esc(r.scenario_name)}${r.variant ? ' · ' + esc(r.variant) : ''} · seed ${r.seed} · ${esc(shortTime(r.created_at))}</option>`).join('')}</select></label>
        <label>Interval <select data-change="res-interval"><option value="60" ${w.interval !== 900 ? 'selected' : ''}>1 min</option><option value="900" ${w.interval === 900 ? 'selected' : ''}>15 min</option></select></label>
        <span class="ts-spacer"></span>${['network', 'approaches', 'links', 'detectors', 'trips'].map(k => `<button data-act="res-csv" data-kind="${k}">${k} CSV</button>`).join(' ')}</div>`;
      if (w.loading && !w.overview) return head + '<p class="muted">Loading…</p>';
      if (w.error) return head + `<p class="warn">${esc(w.error)}</p>`;
      const o = w.overview;
      if (!o) return head;
      const sel = w.object && w.object !== 'network' ? `${w.object} ${esc(w.objectName || w.objectId)}` : 'Network';
      const ser = w.detail?.series || {};
      const names = Object.keys(ser);
      const metric = names.includes(w.metric) ? w.metric : names[0];
      const chart = metric ? lineChart([{ label: metric, values: ser[metric], color: PALETTE[0] }].concat(metric === 'queue_veh' && ser.est_queue_veh_detectors ? [{ label: 'detector estimate', values: ser.est_queue_veh_detectors, color: PALETTE[3] }] : []), { start: w.detail.start_s, interval: w.detail.interval_s, markAt: (o.measure_from_s - o.start_s) / (w.detail.interval_s || 60) }) : '';
      const inters = (o.intersections || []).map(r => `<tr class="ts-click" data-act="res-select" data-object="intersection" data-id="${r.id}" data-name="${esc(r.name)}"><td>${esc(r.name)}</td><td><b class="los los-${r.los}">${r.los}</b></td><td>${fmt(r.delay_s, 1)}</td><td>${fmt(r.throughput)}</td><td>${fmt(r.cycle_failures)}</td><td>${fmt(r.max_queue_veh)}</td></tr>`).join('');
      const apps = (o.approaches || []).slice().sort((a, b) => b.delay_s - a.delay_s).slice(0, 40).map(a => `<tr class="ts-click" data-act="res-select" data-object="approach" data-id="${esc(a.edge)}" data-name="${esc(a.edge)}"><td><code>${esc(a.edge)}</code></td><td>${fmt(a.delay_s, 1)}</td><td>${fmt(a.queue_veh, 1)}</td><td>${fmt(a.max_queue_veh)}${a.spillback ? ' <span class="warn">spillback</span>' : ''}</td><td>${fmt(a.volume_vph)}</td><td>${fmt(a.dos, 2)}</td><td>${fmt(a.green_util, 2)}</td><td>${fmt(a.stops_per_veh, 2)}</td><td>${a.arrivals ? `${fmt(a.percent_on_green)}% · ${fmt(a.platoon_ratio, 2)}` : ''}</td></tr>`).join('');
      const links = (o.links || []).slice(0, 25).map(l => `<tr class="ts-click" data-act="res-select" data-object="link" data-id="${esc(l.edge)}" data-name="${esc(l.edge)}"><td><code>${esc(l.edge)}</code></td><td>${fmt(l.travel_time_s, 1)}</td><td>${fmt(l.free_flow_s, 1)}</td><td>${fmt(l.tti, 2)}</td><td>${fmt(l.speed_kmh, 1)}</td><td>${fmt(l.volume_vph)}</td></tr>`).join('');
      const t = o.trips;
      const trips = t ? `<table class="ts-table"><tr><th>Class</th><th>Trips</th><th>Mean / median / 85th / 95th travel (s)</th><th>Mean / 95th delay (s)</th></tr>
        ${[['all', t.all]].concat(Object.entries(t.by_class || {})).map(([k, d]) => `<tr><td>${esc(k)}</td><td>${fmt(d.n)}</td><td>${fmt(d.mean_travel_s)} / ${fmt(d.median_travel_s)} / ${fmt(d.p85_travel_s)} / ${fmt(d.p95_travel_s)}</td><td>${fmt(d.mean_delay_s)} / ${fmt(d.p95_delay_s)}</td></tr>`).join('')}</table>
        ${barChart([{ label: 'trips', color: PALETTE[0], counts: t.histogram || [] }], { bin: t.bin_s })}` : '';
      const heat = this.heat;
      const heatCtl = `<div class="ts-inline"><label><input type="checkbox" data-change="res-heat" ${w.heatOn ? 'checked' : ''}> Heat map on the map</label>
        ${w.heatOn ? `<select data-change="res-heat-metric">${['speed_kmh', 'tti', 'volume_vph', 'density_veh_km'].map(m => `<option ${m === (w.heatMetric || 'speed_kmh') ? 'selected' : ''}>${m}</option>`).join('')}</select>
        ${heat ? `<input type="range" min="0" max="${Math.max(0, (heat.values[0]?.length || 1) - 1)}" value="${heat.t}" data-input="res-heat-t" style="width:240px"> <span class="ts-heat-t">${clock(heat.start_s + heat.t * heat.interval_s).slice(0, 5)}</span> <button data-act="res-heat-play">${this.heatPlay ? '❚❚' : '▶'}</button>` : ''}` : ''}</div>`;
      return `${head}${heatCtl}
        <div class="ts-subh">${sel} ${w.object && w.object !== 'network' ? '<button class="ts-link" data-act="res-select" data-object="network">back to network</button>' : ''}</div>
        <div class="ts-inline">${names.map(n => `<button class="${n === metric ? 'on' : ''}" data-act="res-metric" data-id="${n}">${esc(n.replace(/_/g, ' '))}</button>`).join('')}</div>
        ${chart}
        <div class="ts-cols"><div><div class="ts-subh">Intersections (measurement period)</div><table class="ts-table"><tr><th>Intersection</th><th>LOS</th><th>Delay s/veh</th><th>Throughput</th><th>Cycle failures</th><th>Max queue</th></tr>${inters}</table></div>
        <div><div class="ts-subh">Trips</div>${trips}</div></div>
        <div class="ts-subh">Approaches (worst 40 by delay)</div><table class="ts-table wide"><tr><th>Edge</th><th>Delay s/veh</th><th>Mean queue</th><th>Max queue</th><th>Volume veh/h</th><th>DoS</th><th>Green use</th><th>Stops/veh</th><th title="Arrivals on green and platoon ratio (KPI-07)">On green · PR</th></tr>${apps}</table>
        <p class="muted">Purdue coordination diagrams and time-space diagrams: Analyze ▸ Corridors. <button class="ts-link" data-act="run-report" data-id="${w.runId}">PDF report of this run</button></p>
        <div class="ts-subh">Links (highest travel time index)</div><table class="ts-table wide"><tr><th>Edge</th><th>Travel s</th><th>Free flow s</th><th>TTI</th><th>Speed km/h</th><th>Volume veh/h</th></tr>${links}</table>`;
    },

    // ----- comparison (RES-03..05, UI-21) -----
    async loadCompare() {
      const w = this.work;
      try {
        w.saved = (await this.api.call('list_comparisons', { network_id: this.network.id })).comparisons || [];
        if ((w.runIds?.length || 0) >= 2 || w.batchId) {
          w.result = await this.api.call('compare_runs', { run_ids: w.batchId ? [] : w.runIds, batch_id: w.batchId || '', baseline: w.baseline || '', object: w.object || '', id: w.objectId || '' });
          w.baseline = w.result.baseline;
          this.applyDiffMap();
        }
        w.error = null;
      } catch (e) { w.error = e.message; w.result = null; }
      this.renderWork();
    },
    applyDiffMap() {
      const w = this.work, r = w.result;
      if (!r || !this.geometry) return;
      const other = r.groups.find(g => g.key !== r.baseline);
      const diffs = (r.difference_map || {})[w.diffKey || other?.key] || [];
      const idx = new Map(this.geometry.edges.map((e, i) => [e.id, i]));
      this.diffMap = w.showDiff ? diffs.map(d => [idx.get(d.edge), d.delta_pct]).filter(d => d[0] !== undefined) : null;
    },
    compareView() {
      const w = this.work, runs = (this.detail?.runs || []).filter(r => r.state === 'completed');
      const pick = `<details ${w.result ? '' : 'open'}><summary>Runs (${(w.runIds || []).length} selected${w.batchId ? ', or a batch' : ''})</summary>
        <div class="ts-picklist">${runs.map(r => `<label><input type="checkbox" data-change="cmp-run" value="${r.id}" ${(w.runIds || []).includes(r.id) ? 'checked' : ''}> ${esc(r.scenario_name)}${r.variant ? ' · ' + esc(r.variant) : ''} · seed ${r.seed} · ${esc(shortTime(r.created_at))}</label>`).join('')}</div>
        <button class="primary" data-act="cmp-run-go">Compare selected</button></details>`;
      const saved = (w.saved || []).length ? `<div class="ts-inline"><b>Saved:</b> ${w.saved.map(c => `<button data-act="cmp-open" data-id="${c.id}">${esc(c.name)}</button><button class="ts-del" data-act="cmp-del" data-id="${c.id}" title="Delete">${TRASH_ICON}</button>`).join(' ')}</div>` : '';
      if (w.error) return saved + pick + `<p class="warn">${esc(w.error)}</p>`;
      const r = w.result;
      if (!r) return saved + pick + '<p class="muted">Choose 2 to 6 runs, or open a batch from Batch runs and press Compare.</p>';
      const color = i => PALETTE[i % PALETTE.length];
      const groups = r.groups.map((g, i) => `<th><i class="ts-sw" style="background:${color(i)}"></i>${esc(g.label)}<br><span class="muted">${g.run_ids.length} run(s)${g.key === r.baseline ? ' · baseline' : ` · <button class="ts-link" data-act="cmp-base" data-id="${esc(g.key)}">make baseline</button>`}</span></th>`).join('');
      const rows = r.table.map(row => `<tr><td>${esc(row.label)}${row.unit ? ` <span class="muted">(${esc(row.unit)})</span>` : ''}</td>${row.groups.map((v, i) => {
        const base = r.groups[i].key === r.baseline;
        const better = !v.diff ? null : row.better === 'lower' ? v.diff < 0 : row.better === 'higher' ? v.diff > 0 : null;
        return `<td><b>${fmt(v.mean, 1)}</b>${v.ci95 ? ` ± ${fmt(v.ci95, 1)}` : ''}${base ? '' : `<br><span class="${better === null ? '' : better ? 'good' : 'warn'}">${v.diff > 0 ? '+' : ''}${fmt(v.diff, 1)} (${v.diff_pct > 0 ? '+' : ''}${fmt(v.diff_pct, 1)}%)</span>${v.significant ? ' <b title="p = ' + v.p + '">*</b>' : v.p < 1 ? ` <span class="muted" title="p = ${v.p}">n.s.</span>` : ''}`}</td>`;
      }).join('')}</tr>`).join('');
      const s = r.series;
      const chart = lineChart(s.groups.map((g, i) => ({ label: r.groups[i].label, values: g.values, color: color(i) })), { start: s.start_s, interval: s.interval_s });
      const hist = barChart(r.trip_histograms.map((h, i) => ({ label: r.groups[i].label, color: color(i), counts: h.counts })), { bin: 30 });
      return `${saved}${pick}${(r.warnings || []).length ? `<div class="ts-callout warn">${r.warnings.map(esc).join('<br>')}</div>` : ''}
        <table class="ts-table wide"><tr><th>Measure</th>${groups}</tr>${rows}</table>
        <p class="muted">Mean ± 95% confidence interval over seeds; * = significant difference from the baseline (Welch's t-test, p &lt; 0.05).</p>
        <div class="ts-subh">${esc(SERIES_LABEL[s.name] || s.name.replace(/_/g, ' '))} over time ${s.object ? `(${esc(s.object)} ${esc(s.id)})` : '(network)'}</div>${chart}
        <div class="ts-subh">Trip travel time distribution (minutes)</div>${hist}
        <div class="ts-inline"><label><input type="checkbox" data-change="cmp-diff" ${w.showDiff ? 'checked' : ''}> Difference map: links coloured by change in travel time</label>
          ${r.groups.length > 2 ? `<select data-change="cmp-diff-key">${r.groups.filter(g => g.key !== r.baseline).map(g => `<option value="${esc(g.key)}" ${g.key === w.diffKey ? 'selected' : ''}>${esc(g.label)}</option>`).join('')}</select>` : ''}
          ${w.showDiff ? '<span class="ts-legend"><span style="--c:#16a34a"></span>faster <span style="--c:#dc2626"></span>slower</span>' : ''}</div>
        <div class="ts-inline">${this.can('operate') ? `<form class="ts-inline" data-form="cmp-save"><input name="name" placeholder="Name this comparison"> <button data-act="cmp-save" type="button">Save comparison</button></form>` : ''} <button data-act="cmp-report">PDF report</button></div>`;
    },
  };
  // Generic binding for editor forms: data-bind="a.0.b" sets the value at
  // that path in the object being edited (numbers stay numbers).
  function getPath(obj, path) { return path.split('.').reduce((o, k) => (o == null ? o : o[k]), obj); }
  function setPath(obj, path, value) {
    const keys = path.split('.');
    let o = obj;
    for (let i = 0; i < keys.length - 1; i++) {
      if (o[keys[i]] == null) o[keys[i]] = /^\d+$/.test(keys[i + 1]) ? [] : {};
      o = o[keys[i]];
    }
    o[keys[keys.length - 1]] = value;
  }
  const bindVal = (el) => el.type === 'checkbox' ? el.checked : el.type === 'number' ? (el.value === '' ? 0 : Number(el.value)) : el.value;
  const inp = (path, val, attrs = '') => `<input data-bind="${path}" value="${esc(val ?? '')}" ${attrs}>`;
  const num = (path, val, attrs = '') => `<input type="number" data-bind="${path}" value="${Number.isFinite(val) ? val : ''}" ${attrs}>`;
  const chk = (path, val) => `<input type="checkbox" data-bind="${path}" ${val ? 'checked' : ''}>`;
  const tabsHTML = (tabs, cur, act) => `<div class="ts-tabs ts-wtabs">${tabs.map(([k, l]) => `<button class="${cur === k ? 'on' : ''}" data-act="${act}" data-id="${k}">${l}</button>`).join('')}</div>`;

  Object.assign(P2, {
    // ----- scenario editor (SCN-02..08, CTL-14, INC-01, DEM-06..12) -----
    async loadScenarioWork() {
      const w = this.work;
      try {
        const [view, ad, tpl] = await Promise.all([this.api.call('get_scenario', { id: w.id }), this.api.call('list_adapters').catch(() => ({ adapters: [], builtins: ['fixed_time'] })),
          this.api.call('list_incident_templates').catch(() => ({ templates: [] }))]);
        w.view = view; w.controllers = ad.builtins.concat((ad.adapters || []).map(a => a.id));
        w.descriptions = { ...(ad.descriptions || {}), ...Object.fromEntries((ad.adapters || []).map(a => [a.id, `External adapter: ${a.name}${a.description ? ' — ' + a.description : ''}`])) };
        w.templates = tpl.templates || [];
        w.edit = deepCopy(view.effective);
        w.edit.name = view.name; w.edit.description = view.description; w.edit.tags = view.tags || [];
        w.error = null;
      } catch (e) { w.error = e.message; }
      this.renderWork();
    },
    scenarioView() {
      const w = this.work;
      if (w.error) return `<p class="warn">${esc(w.error)}</p>`;
      if (!w.edit) return '<p class="muted">Loading…</p>';
      const v = w.view, e = w.edit, eng = this.can('engineer');
      const inh = new Set(v.inherited || []);
      const mark = sec => v.parent_id ? (inh.has(sec) ? `<span class="ts-inh" title="Inherited from ${esc(v.parent_name)}">inherited</span>` : `<span class="ts-ovr">overridden</span> <button class="ts-link" data-act="sc-inherit" data-id="${sec}">inherit again</button>`) : '';
      const tab = w.tab || 'general';
      const tabs = tabsHTML([['general', 'General'], ['control', 'Control'], ['variants', 'Variants'], ['incidents', 'Incidents'], ['demand', 'Demand'], ['timing', 'Timing & simulation']], tab, 'sc-tab');
      let body = '';
      if (tab === 'general') {
        body = `<label class="ts-field"><span>Name</span>${inp('name', e.name, 'maxlength="120"')}</label>
          <label class="ts-field"><span>Description</span><textarea data-bind="description" rows="2">${esc(e.description || '')}</textarea></label>
          <label class="ts-field"><span>Tags</span><input data-bind-tags="tags" value="${esc((e.tags || []).join(', '))}" placeholder="AM, weekend, roadworks"></label>
          <div class="ts-subh">Time window ${mark('window')}</div>
          <dl class="ts-kv"><dt>Window</dt><dd>${esc(e.start_time)} for ${fmt(e.duration_s / 60)} min after ${fmt(e.warmup_s / 60)} min warm-up <span class="muted">(change it by regenerating demand, Demand tab)</span></dd></dl>
          <label class="ts-field"><span>Day type</span><select data-bind="day_type">${['weekday', 'saturday', 'sunday', 'holiday'].map(d => `<option ${d === e.day_type ? 'selected' : ''}>${d}</option>`).join('')}</select></label>
          <label class="ts-field"><span>Date</span>${inp('date', e.date, 'placeholder="YYYY-MM-DD (optional)"')}</label>
          <div class="ts-subh">Observability ${mark('observability')}</div>
          <label class="ts-field"><span>Adapters see</span><select data-bind="observability"><option value="detectors_only" ${e.observability !== 'ground_truth' ? 'selected' : ''}>Detectors only (realistic)</option><option value="ground_truth" ${e.observability === 'ground_truth' ? 'selected' : ''}>Ground truth (research upper bound)</option></select></label>
          ${v.parent_id ? `<p>Derived from <b>${esc(v.parent_name)}</b>. Sections it does not override follow the parent.</p>` : ''}
          ${(v.children || []).length ? `<p class="muted">Derived scenarios: ${v.children.map(esc).join(', ')}</p>` : ''}`;
      } else if (tab === 'control') {
        const c = e.control || (e.control = {});
        const opts = cur => w.controllers.map(x => `<option ${x === (cur || 'fixed_time') ? 'selected' : ''}>${esc(x)}</option>`).join('');
        const asg = new Map((c.assignments || []).map(a => [a.intersection, a.controller]));
        const rows = this.intersections.map(i => `<tr><td><input type="checkbox" class="sc-isel" value="${i.id}"></td><td>${esc(i.name)}${i.controllable ? '' : ' <span class="muted">(SUMO program)</span>'}</td><td>${esc(asg.get(i.id) || '(default)')}</td></tr>`).join('');
        body = `<div class="ts-subh">Control ${mark('control')}</div>
          <label class="ts-field"><span>Default</span><select data-bind="control.default" data-rerender="1">${opts(c.default)}</select></label>
          ${w.descriptions?.[c.default || 'fixed_time'] ? `<p class="muted">${esc(w.descriptions[c.default || 'fixed_time'])}</p>` : ''}
          <details><summary>About the built-in strategies</summary><dl class="ts-kv">${Object.entries(w.descriptions || {}).filter(([k]) => !k.includes('_') || ['fixed_time', 'max_pressure', 'ds_split', 'cyclic_optimizer', 'sumo_actuated', 'sumo_delay_based'].includes(k)).map(([k, v]) => `<dt>${esc(k)}</dt><dd>${esc(v)}</dd>`).join('')}</dl>
          <p class="muted">The SCATS-, SCOOT- and MOVA-style strategies are open approximations for comparison studies, not the commercial products.</p></details>
          <label class="ts-field"><span>Synchronization</span><select data-bind="control.sync"><option value="lockstep" ${c.sync !== 'realtime' ? 'selected' : ''}>Lockstep (deterministic)</option><option value="realtime" ${c.sync === 'realtime' ? 'selected' : ''}>Real time</option></select></label>
          <label class="ts-field"><span>Deadline</span>${num('control.deadline_s', c.deadline_s || 2, 'step="0.1" min="0.1"')} s per tick</label>
          <label class="ts-field"><span>Fallback after</span>${num('control.missed_limit', c.missed_limit || 3, 'min="1"')} missed deadlines</label>
          <div class="ts-subh">Per intersection</div>
          <div class="ts-inline"><button data-act="sc-selall">Select all</button> Assign selected to <select class="sc-assign-to">${opts('fixed_time')}<option value="">(default)</option></select> <button data-act="sc-assign">Assign</button></div>
          <table class="ts-table"><tr><th></th><th>Intersection</th><th>Controller</th></tr>${rows}</table>`;
      } else if (tab === 'variants') {
        const vs = e.variants || (e.variants = []);
        body = `<div class="ts-subh">Control variants ${mark('variants')}</div><p class="muted">Variants are compared by Run batch with the same seeds for each.</p>
          <table class="ts-table"><tr><th>Name</th><th>Default controller</th><th>Sync</th><th></th></tr>${vs.map((x, i) => `<tr><td>${inp(`variants.${i}.name`, x.name)}</td>
          <td><select data-bind="variants.${i}.control.default">${w.controllers.map(c => `<option ${c === (x.control?.default || 'fixed_time') ? 'selected' : ''}>${esc(c)}</option>`).join('')}</select></td>
          <td><select data-bind="variants.${i}.control.sync"><option value="lockstep">lockstep</option><option value="realtime" ${x.control?.sync === 'realtime' ? 'selected' : ''}>real time</option></select></td>
          <td><button data-act="sc-del" data-list="variants" data-index="${i}">Remove</button></td></tr>`).join('')}</table>
          <button data-act="sc-add-variant">Add variant</button>`;
      } else if (tab === 'incidents') {
        const list = e.incidents || (e.incidents = []);
        const where = x => x.intersection ? (this.intersections.find(i => i.id === x.intersection)?.name || 'intersection') : x.detector ? 'detector ' + x.detector : (x.lanes || []).length ? 'lane ' + x.lanes.join(', ') : (x.edges || []).length ? 'road ' + x.edges.join(' → ') + (x.to_edge ? ' → ' + x.to_edge : '') : 'whole network';
        body = `<div class="ts-subh">Planned incidents ${mark('incidents')}</div>
          <table class="ts-table wide"><tr><th>Type</th><th>Name</th><th>Start (min after measurement start)</th><th>Duration (min, 0 = to end)</th><th>Where</th><th>Value</th><th></th></tr>
          ${list.map((x, i) => `<tr><td>${esc(INCIDENT_TYPES.find(t => t[0] === x.type)?.[1] || x.type)}</td><td>${inp(`incidents.${i}.name`, x.name)}</td>
            <td><input type="number" data-bind-min="incidents.${i}.start_s" value="${(x.start_s || 0) / 60}" step="1"></td><td><input type="number" data-bind-min="incidents.${i}.duration_s" value="${(x.duration_s || 0) / 60}" step="1" min="0"></td>
            <td>${esc(where(x))}</td><td>${this.incidentValueFields(x, `incidents.${i}`)}</td><td><button data-act="sc-del" data-list="incidents" data-index="${i}">Remove</button> <button class="ts-link" data-act="sc-tpl-save" data-index="${i}" title="Save to the organisation's template library">Save as template</button></td></tr>`).join('') || '<tr><td colspan="7" class="muted">No planned incidents.</td></tr>'}</table>
          ${(w.templates || []).length ? `<div class="ts-inline">From template <select class="sc-tpl">${w.templates.map(t => `<option value="${esc(t.id)}">${esc(t.category ? t.category + ': ' : '')}${esc(t.name)}</option>`).join('')}</select> <button data-act="sc-tpl-add">Place on the map</button> <button class="ts-link" data-act="open-templates">Manage templates…</button></div>` : ''}
          <div class="ts-inline">Add <select class="sc-inc-type">${INCIDENT_TYPES.map(([k, l]) => `<option value="${k}">${l}</option>`).join('')}</select>
          <button data-act="sc-inc-pick">Pick location on the map</button> ${this.pickMode?.purpose === 'scenario-incident' ? `<span class="ts-hint">${esc(this.pickMode.hint)}</span> <button data-act="pick-cancel">Cancel</button>` : ''}</div>`;
      } else if (tab === 'demand') {
        const d = e.demand, types = this.vehicleTypeIds(e);
        const intervals = Math.ceil(((e.warmup_s || 0) + e.duration_s) / 900);
        body = `<div class="ts-subh">Run-time demand ${mark('demand')}</div>
          <label class="ts-field"><span>Global scale</span><input type="number" data-bind-pct="demand.run_scale" value="${Math.round((d.run_scale || 1) * 100)}" min="10" max="500" step="5"> % (sensitivity tests)</label>
          <label class="ts-field"><span>Rerouting share</span><input type="number" data-bind-pct="sim.rerouting_share" value="${Math.round((e.sim.rerouting_share || 0) * 100)}" min="0" max="100" step="5"> % of vehicles reroute around congestion ${mark('sim')}</label>
          <div class="ts-subh">Routes (${(d.routes || []).length})</div>
          <table class="ts-table wide"><tr><th>Name</th><th>Roads</th><th>Type</th><th>Vehicles per hour per 15 min (${intervals} values)</th><th></th></tr>
          ${(d.routes || []).map((r, i) => `<tr class="ts-click" data-act="sc-route-show" data-index="${i}"><td>${inp(`demand.routes.${i}.name`, r.name)}</td><td>${r.edges.length} roads</td>
            <td><select data-bind="demand.routes.${i}.type">${types.map(t => `<option ${t === (r.type || 'passenger') ? 'selected' : ''}>${esc(t)}</option>`).join('')}</select></td>
            <td><input data-bind-list-num="demand.routes.${i}.vph" value="${(r.vph || []).join(', ')}" size="40"></td><td><button data-act="sc-del" data-list="demand.routes" data-index="${i}">Remove</button></td></tr>`).join('')}</table>
          <div class="ts-inline">${this.pickMode?.purpose === 'route' ? `<span class="ts-hint">Click roads in order (${this.pickMode.edges.length} so far). SUMO routes between them.</span> <button class="primary" data-act="sc-route-done">Finish route</button> <button data-act="pick-cancel">Cancel</button>` : '<button data-act="sc-route-draw">Draw a route on the map</button>'}</div>
          <div class="ts-subh">Entry flows (${(d.entries || []).length})</div>
          <table class="ts-table wide"><tr><th>Entry road</th><th>Type</th><th>To (optional)</th><th>Vehicles per hour per 15 min</th><th></th></tr>
          ${(d.entries || []).map((x, i) => `<tr><td><code>${esc(x.edge)}</code></td><td><select data-bind="demand.entries.${i}.type">${types.map(t => `<option ${t === (x.type || 'passenger') ? 'selected' : ''}>${esc(t)}</option>`).join('')}</select></td>
            <td>${inp(`demand.entries.${i}.to`, x.to, 'placeholder="any exit"')}</td><td><input data-bind-list-num="demand.entries.${i}.vph" value="${(x.vph || []).join(', ')}" size="40"></td><td><button data-act="sc-del" data-list="demand.entries" data-index="${i}">Remove</button></td></tr>`).join('')}</table>
          <div class="ts-inline">${this.pickMode?.purpose === 'entry' ? '<span class="ts-hint">Click the entry road on the map.</span> <button data-act="pick-cancel">Cancel</button>' : '<button data-act="sc-entry-pick">Add an entry flow (pick road)</button>'}</div>
          <div class="ts-subh">Vehicle types</div>
          <table class="ts-table wide"><tr><th>ID</th><th>Class</th><th>Length m</th><th>Width m</th><th>Max km/h</th><th>Accel</th><th>Decel</th><th>Imperfection</th><th>Emission class</th><th></th></tr>
          ${(d.vehicle_types || []).map((t, i) => `<tr><td>${inp(`demand.vehicle_types.${i}.id`, t.id, 'size="10"')}</td><td>${inp(`demand.vehicle_types.${i}.class`, t.class, 'size="9"')}</td><td>${num(`demand.vehicle_types.${i}.length_m`, t.length_m, 'step="0.1"')}</td><td>${num(`demand.vehicle_types.${i}.width_m`, t.width_m, 'step="0.1"')}</td>
            <td><input type="number" data-bind-kmh="demand.vehicle_types.${i}.max_speed_ms" value="${Math.round(t.max_speed_ms * 3.6)}"></td><td>${num(`demand.vehicle_types.${i}.accel`, t.accel, 'step="0.1"')}</td><td>${num(`demand.vehicle_types.${i}.decel`, t.decel, 'step="0.1"')}</td><td>${num(`demand.vehicle_types.${i}.sigma`, t.sigma, 'step="0.05" min="0" max="1"')}</td><td>${inp(`demand.vehicle_types.${i}.emission_class`, t.emission_class, 'size="10"')}</td>
            <td><button data-act="sc-del" data-list="demand.vehicle_types" data-index="${i}">Remove</button></td></tr>`).join('') || '<tr><td colspan="10" class="muted">Default types: passenger, minibus_taxi, light_goods, heavy, bus, motorcycle. Add a row to change one (same ID) or add a type.</td></tr>'}</table>
          <button data-act="sc-add-type">Add or override a type</button>
          <div class="ts-subh">Regenerate demand</div>
          <form class="ts-form" data-form="sc-regen"><p class="muted">Generates new traffic for a new window, mix or profile, saved as a new scenario revision. The quick method spreads trips by land use and road class; the OD method builds a zone matrix with a gravity model that you can edit. <button class="ts-link" type="button" data-act="open-od" data-id="${v.id}">OD matrix and calibration…</button></p>
            <label class="ts-field"><span>Method</span><select name="method"><option value="quick" ${d.method !== 'od' ? 'selected' : ''}>Quick (land use and road classes)</option><option value="od" ${d.method === 'od' ? 'selected' : ''}>Origin-destination matrix (gravity model)</option></select></label>
            <label class="ts-field"><span>OD zones</span><input type="number" name="od_cell" value="${d.od_cell_m || 400}" min="150" max="2000" step="50"> m grid, deterrence <input type="number" name="od_beta" value="${d.od_beta || 0.08}" min="0.01" max="0.5" step="0.01"> per minute</label>
            <label class="ts-field"><span>Measurement start</span><input name="start_time" value="${esc(e.start_time)}" placeholder="HH:MM"></label>
            <label class="ts-field"><span>Duration</span><input type="number" name="duration" value="${e.duration_s / 60}" min="1"> min, warm-up <input type="number" name="warmup" value="${e.warmup_s / 60}" min="0"> min</label>
            <label class="ts-field"><span>Through traffic</span><input type="number" name="through" value="${Math.round((d.through_share || 0) * 100)}" min="0" max="100"> %</label>
            <label class="ts-field"><span>Target v/c</span><input type="number" name="target_vc" value="${d.target_vc || 0.7}" step="0.05" min="0.1" max="1.5"></label>
            <label class="ts-field"><span>Vehicle mix</span><input name="mix" value="${esc((d.vehicle_mix || []).map(m => `${m.type}:${Math.round(m.share * 100)}`).join(', '))}" size="60"></label>
            <label class="ts-field"><span>Time-of-day profile</span><input name="profile" value="${esc((d.profile || []).join(', '))}" placeholder="factor per 15 min, e.g. 0.6, 0.9, 1.2, 1.2, 1" size="50"></label>
            <label class="ts-field"><span></span><label><input type="checkbox" name="load_test" checked> Load-test the demand level in SUMO (recommended; avoids gridlock)</label></label>
            ${eng ? '<button type="button" data-act="sc-regen">Regenerate demand</button>' : ''}</form>`;
      } else if (tab === 'timing') {
        const t = e.timing;
        body = `<div class="ts-subh">Signal timing defaults ${mark('timing')}</div>
          ${[['amber_s', 'Amber', 's', 0.5], ['all_red_min_s', 'All-red minimum', 's', 0.5], ['red_amber_s', 'Red-amber', 's', 0.5], ['min_green_s', 'Minimum green', 's', 1], ['ped_walk_min_s', 'Pedestrian walk minimum', 's', 1], ['ped_clearance_min_s', 'Pedestrian clearance minimum', 's', 1], ['ped_walking_speed_mps', 'Pedestrian walking speed', 'm/s', 0.1]]
            .map(([k, l, u, s]) => `<label class="ts-field"><span>${l}</span>${num('timing.' + k, t[k], `step="${s}"`)} ${u}</label>`).join('')}
          <div class="ts-subh">Simulation ${mark('sim')}</div>
          <label class="ts-field"><span>Seed</span>${num('sim.seed', e.sim.seed)}</label>
          <label class="ts-field"><span>Step length</span>${num('sim.step_length_s', e.sim.step_length_s, 'step="0.1" min="0.1" max="1"')} s</label>
          <label class="ts-field"><span>Control interval</span>${num('sim.control_interval_s', e.sim.control_interval_s, 'step="0.5" min="0.1" max="5"')} s</label>
          <label class="ts-field"><span>Teleport after</span>${num('sim.time_to_teleport_s', e.sim.time_to_teleport_s, 'min="0"')} s stuck</label>
          <label class="ts-field"><span>Emissions</span><label>${chk('sim.emissions', e.sim.emissions)} record CO₂, NOx, particulates and fuel per trip (HBEFA; slower runs)</label></label>`;
      }
      const actions = eng ? `<div class="ts-actions"><button class="primary" data-act="sc-save">Save as revision ${v.revision + 1}</button>
        <button data-act="sc-dup">Duplicate…</button> <button data-act="sc-derive">Derive…</button> <button data-act="sc-delete">Delete…</button>
        <span class="muted">Revision ${v.revision}. Past runs keep the revision they used.</span></div>` : '';
      return tabs + `<div class="ts-tabpane">${body}</div>` + actions;
    },
    incidentValueFields(x, p) {
      switch (x.type) {
        case 'speed_restriction': return `<input type="number" data-bind-kmh="${p}.speed_ms" value="${Math.round((x.speed_ms || 0) * 3.6)}" size="4"> km/h`;
        case 'accident': return `nearby <input type="number" data-bind-kmh="${p}.speed_ms" value="${Math.round((x.speed_ms || 0) * 3.6)}" size="4"> km/h`;
        case 'signal_failure': return `<select data-bind="${p}.mode"><option value="dark">dark</option><option value="flashing" ${x.mode === 'flashing' ? 'selected' : ''}>flashing</option></select>`;
        case 'detector_fault': return `<select data-bind="${p}.mode">${['stuck_on', 'stuck_off', 'intermittent', 'noisy', 'bias'].map(m => `<option ${m === x.mode ? 'selected' : ''}>${m}</option>`).join('')}</select> ${num(p + '.value', x.value, 'step="0.1" title="bias %, noise or drop probability"')}`;
        case 'demand_surge': return `${num(p + '.veh_per_hour', x.veh_per_hour)} veh/h`;
        case 'weather': return `speed ×${num(p + '.value', x.value, 'step="0.05"')} headway ×${num(p + '.headway_factor', x.headway_factor, 'step="0.05"')}`;
      }
      return '';
    },
    vehicleTypeIds(e) {
      const ids = ['passenger', 'minibus_taxi', 'light_goods', 'heavy', 'bus', 'motorcycle'];
      for (const t of e.demand.vehicle_types || []) if (!ids.includes(t.id)) ids.push(t.id);
      return ids;
    },
    scenarioChanges() {
      const w = this.work, e = w.edit, v = w.view;
      const ch = { name: e.name, description: e.description || '', tags: e.tags || [], day_type: e.day_type, date: e.date || '', observability: e.observability || 'detectors_only' };
      const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
      const eff = v.effective;
      if (!same(e.control, eff.control)) ch.control = e.control;
      if (!same(e.variants, eff.variants)) ch.variants = e.variants || [];
      if (!same(e.incidents, eff.incidents)) ch.incidents = e.incidents || [];
      if (!same(e.timing, eff.timing)) ch.timing = e.timing;
      if (e.sim.seed !== eff.sim.seed) ch.seed = e.sim.seed;
      if (e.sim.step_length_s !== eff.sim.step_length_s) ch.step_length_s = e.sim.step_length_s;
      if (e.sim.control_interval_s !== eff.sim.control_interval_s) ch.control_interval_s = e.sim.control_interval_s;
      if (e.sim.time_to_teleport_s !== eff.sim.time_to_teleport_s) ch.time_to_teleport_s = e.sim.time_to_teleport_s;
      if ((e.sim.rerouting_share || 0) !== (eff.sim.rerouting_share || 0)) ch.rerouting_share = e.sim.rerouting_share || 0;
      if (!!e.sim.emissions !== !!eff.sim.emissions) ch.emissions = !!e.sim.emissions;
      if ((e.demand.run_scale || 1) !== (eff.demand.run_scale || 1)) ch.demand_scale = e.demand.run_scale || 1;
      if (!same(e.demand.vehicle_types, eff.demand.vehicle_types)) ch.vehicle_types = e.demand.vehicle_types || [];
      if (!same(e.demand.routes, eff.demand.routes)) ch.routes = e.demand.routes || [];
      if (!same(e.demand.entries, eff.demand.entries)) ch.entries = e.demand.entries || [];
      if ((e.observability || 'detectors_only') === (eff.observability || 'detectors_only')) delete ch.observability;
      if (e.day_type === eff.day_type) delete ch.day_type;
      if ((e.date || '') === (eff.date || '')) delete ch.date;
      return ch;
    },
    async saveScenarioWork(extra = {}) {
      const w = this.work;
      const view = await this.callOk('update_scenario', { id: w.view.id, revision: w.view.revision, changes: { ...this.scenarioChanges(), ...extra } }, 'Scenario saved as a new revision.');
      if (view) { await this.loadDetail(true); await this.loadScenarioWork(); }
    },
    async regenerateDemand(form) {
      const w = this.work, f = n => form.querySelector(`[name=${n}]`);
      const mix = f('mix').value.split(',').map(s => s.trim()).filter(Boolean).map(s => { const [type, share] = s.split(':'); return { type: type.trim(), share: Number(share) / 100 }; });
      const profile = f('profile').value.split(',').map(s => s.trim()).filter(Boolean).map(Number);
      if (mix.some(m => !Number.isFinite(m.share)) || profile.some(x => !Number.isFinite(x))) { this.flash('Check the mix (type:percent, …) and profile (numbers).', true); return; }
      if (!confirm('Regenerate demand for this scenario? This takes a minute or two and saves a new revision.')) return;
      // Changing the zones or deterrence rebuilds the matrix, losing edits; send them only when changed.
      const dem = w.edit.demand, odParams = {};
      if (Number(f('od_cell').value) !== (dem.od_cell_m || 400)) odParams.od_cell_m = Number(f('od_cell').value);
      if (Number(f('od_beta').value) !== (dem.od_beta || 0.08)) odParams.od_beta = Number(f('od_beta').value);
      const job = await this.callOk('regenerate_demand', { scenario_id: w.view.id, revision: w.view.revision, start_time: f('start_time').value, duration_s: Math.round(Number(f('duration').value) * 60),
        warmup_s: Math.round(Number(f('warmup').value) * 60), through_share: Number(f('through').value) / 100, target_vc: Number(f('target_vc').value), vehicle_mix: mix, profile, load_test: f('load_test').checked,
        method: f('method').value, ...odParams }, 'Regenerating demand…');
      if (job) this.watchWorkJob(job.id, async () => { await this.loadDetail(true); await this.loadScenarioWork(); });
    },
    watchWorkJob(id, done) {
      const poll = async () => {
        try {
          const job = await this.api.call('get_job', { id });
          if (this.detail) this.detail.job = job;
          this.bottomTab = 'import'; this.renderBottom();
          if (job.state === 'running' || job.state === 'queued') { setTimeout(poll, 1000); return; }
          if (job.state === 'completed') { this.flash('Done.'); done && done(); } else this.flash(job.error || job.state, true);
        } catch { setTimeout(poll, 3000); }
      };
      poll();
    },

    // ----- intersection editor (INT-01..09, UI-04) -----
    async loadIntersectionWork() {
      const w = this.work;
      const version = this.network.draft_version || 0;
      try {
        const [inter, det] = await Promise.all([
          this.api.call('get_intersection', { network_id: this.network.id, version, id: w.id }),
          this.api.call('intersection_details', { network_id: this.network.id, version, id: w.id }),
        ]);
        w.orig = inter; w.details = det;
        if (!w.edit) { w.edit = deepCopy(inter); w.history = [JSON.stringify(inter)]; w.future = []; }
        w.error = null;
      } catch (e) { w.error = e.message; }
      this.renderWork();
    },
    editChanged() {
      const w = this.work;
      const snap = JSON.stringify(w.edit);
      if (w.history[w.history.length - 1] !== snap) { w.history.push(snap); if (w.history.length > 100) w.history.shift(); w.future = []; }
    },
    undo() { const w = this.work; if (!w?.history || w.history.length < 2) return; w.future.push(w.history.pop()); w.edit = JSON.parse(w.history[w.history.length - 1]); this.renderWork(); },
    redo() { const w = this.work; if (!w?.future?.length) return; const s = w.future.pop(); w.history.push(s); w.edit = JSON.parse(s); this.renderWork(); },
    schematic(e, det) {
      // Movements drawn from their real paths, coloured by signal group.
      const moves = det.movements || [];
      const pts = moves.flatMap(m => m.path);
      if (!pts.length) return '';
      const lon0 = Math.min(...pts.map(p => p[0])), lon1 = Math.max(...pts.map(p => p[0])), lat0 = Math.min(...pts.map(p => p[1])), lat1 = Math.max(...pts.map(p => p[1]));
      const kx = Math.cos((lat0 + lat1) / 2 * Math.PI / 180);
      const sx = (lon1 - lon0) * kx || 1e-5, sy = (lat1 - lat0) || 1e-5, S = 300 / Math.max(sx, sy);
      const X = p => 10 + (p[0] - lon0) * kx * S, Y = p => 10 + (lat1 - p[1]) * S;
      const groupOf = new Map();
      e.signal_groups.forEach((g, gi) => g.links.forEach(l => groupOf.set(l, gi)));
      const selG = this.work.group;
      const stage = this.work.stageView != null ? e.stages[this.work.stageView] : null;
      const inStage = gi => stage && stage.groups.includes(e.signal_groups[gi]?.id);
      const lines = moves.map(m => {
        const gi = groupOf.get(m.index);
        const color = gi == null ? '#9ca3af' : PALETTE[gi % PALETTE.length];
        const dim = (selG != null && gi !== selG) || (stage && !inStage(gi));
        const d = m.path.map((p, i) => `${i ? 'L' : 'M'}${X(p).toFixed(1)},${Y(p).toFixed(1)}`).join('');
        const end = m.path[m.path.length - 1];
        return `<path class="ts-mv" data-act="ie-move" data-id="${m.index}" d="${d}" stroke="${color}" opacity="${dim ? 0.15 : 0.9}" stroke-width="${stage && inStage(gi) ? 5 : 3}" fill="none" marker-end="url(#ah)"><title>Movement ${m.index}: ${esc(m.from_lane)} → ${esc(m.to_lane)} (${esc(m.dir)}), group ${esc(e.signal_groups[gi]?.id || 'none')}</title></path>
          <text x="${X(end) + 2}" y="${Y(end) - 2}" class="ts-mvl">${m.index}</text>`;
      }).join('');
      return `<svg class="ts-schem" viewBox="0 0 ${20 + sx * S} ${20 + sy * S}"><defs><marker id="ah" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5" markerHeight="5" orient="auto"><path d="M0,0L10,5L0,10z" fill="#475569"/></marker></defs>${lines}</svg>`;
    },
    intersectionView() {
      const w = this.work;
      if (w.error) return `<p class="warn">${esc(w.error)}</p>`;
      if (!w.edit) return '<p class="muted">Loading…</p>';
      const e = w.edit, det = w.details, eng = this.can('engineer');
      const tab = w.tab || 'groups';
      const tabs = tabsHTML([['general', 'General'], ['groups', 'Signal groups'], ['stages', 'Stages'], ['sequence', 'Sequence'], ['intergreens', 'Intergreens'], ['detectors', 'Detectors'], ['plans', 'Plans'], ['schedule', 'Schedule']], tab, 'ie-tab');
      const gids = e.signal_groups.map(g => g.id), sids = e.stages.map(s => s.id), dids = e.detectors.map(d => d.id);
      let body = '';
      if (tab === 'general') {
        body = `<label class="ts-field"><span>Name</span>${inp('name', e.name)}</label><label class="ts-field"><span>External reference</span>${inp('external_ref', e.external_ref, 'placeholder="controller ID or UTMC SCN"')}</label>
          <dl class="ts-kv"><dt>Signal ID</dt><dd><code>${esc(e.tl_id)}</code></dd><dt>RTDB name</dt><dd><code>${esc(e.device_name)}</code></dd><dt>Movements</dt><dd>${e.links.length}</dd><dt>Status</dt><dd>${e.verified ? 'Verified' : 'Unverified'}</dd></dl>
          <label class="ts-field"><span></span><label><input type="checkbox" class="ie-confirm" ${w.confirm ? 'checked' : ''}> I have reviewed this intersection against the field (marks it verified)</label></label>`;
      } else if (tab === 'groups') {
        body = `<p class="muted">Select a group, then click movements in the diagram to move them into it.</p>
          <table class="ts-table wide"><tr><th></th><th>ID</th><th>Name</th><th>Type</th><th>Min green s</th><th>Amber s</th><th>Ped clearance s</th><th>Movements</th><th></th></tr>
          ${e.signal_groups.map((g, i) => `<tr class="${w.group === i ? 'sel' : ''}"><td><button data-act="ie-group" data-index="${i}" title="Select to assign movements"><i class="ts-sw" style="background:${PALETTE[i % PALETTE.length]}"></i></button></td>
            <td>${inp(`signal_groups.${i}.id`, g.id, 'size="4"')}</td><td>${inp(`signal_groups.${i}.name`, g.name, 'size="12"')}</td>
            <td><select data-bind="signal_groups.${i}.type">${['traffic', 'filter', 'indicative', 'pedestrian', 'bicycle'].map(t => `<option ${t === g.type ? 'selected' : ''}>${t}</option>`).join('')}</select></td>
            <td>${num(`signal_groups.${i}.min_green_s`, g.min_green_s || null, 'step="1" placeholder="default"')}</td><td>${num(`signal_groups.${i}.amber_s`, g.amber_s || null, 'step="0.5" placeholder="default"')}</td><td>${num(`signal_groups.${i}.clearance_s`, g.clearance_s || null, 'step="1" placeholder="—"')}</td>
            <td>${g.links.join(', ')}</td><td><button data-act="ie-del" data-list="signal_groups" data-index="${i}">Delete</button></td></tr>`).join('')}</table>
          <button data-act="ie-add-group">Add group</button>`;
      } else if (tab === 'stages') {
        body = `<p class="muted">Click a stage's eye to highlight its movements ("physical traffic flows") in the diagram.</p>
          <table class="ts-table wide"><tr><th></th><th>ID</th><th>Name</th><th>Groups</th><th>Min / max green s</th><th>Demand-dependent</th><th>Demand detectors</th><th>Extension detectors, gap s</th><th></th></tr>
          ${e.stages.map((s, i) => `<tr class="${w.stageView === i ? 'sel' : ''}"><td><button data-act="ie-stage-view" data-index="${i}" title="Show in diagram">👁</button></td><td>${inp(`stages.${i}.id`, s.id, 'size="4"')}</td><td>${inp(`stages.${i}.name`, s.name, 'size="10"')}</td>
            <td>${gids.map(g => `<label class="ts-chip"><input type="checkbox" data-bind-set="stages.${i}.groups" value="${esc(g)}" ${s.groups.includes(g) ? 'checked' : ''}>${esc(g)}</label>`).join('')}</td>
            <td>${num(`stages.${i}.min_green_s`, s.min_green_s || null, 'size="3" placeholder="def"')} / ${num(`stages.${i}.max_green_s`, s.max_green_s || null, 'size="3" placeholder="120"')}</td>
            <td>${chk(`stages.${i}.demand_dependent`, s.demand_dependent)}</td>
            <td>${dids.map(d => `<label class="ts-chip"><input type="checkbox" data-bind-set="stages.${i}.demand_detectors" value="${esc(d)}" ${(s.demand_detectors || []).includes(d) ? 'checked' : ''}>${esc(d.slice(-10))}</label>`).join('')}</td>
            <td>${dids.map(d => `<label class="ts-chip"><input type="checkbox" data-bind-set="stages.${i}.extension_detectors" value="${esc(d)}" ${(s.extension_detectors || []).includes(d) ? 'checked' : ''}>${esc(d.slice(-10))}</label>`).join('')} ${num(`stages.${i}.gap_s`, s.gap_s || null, 'step="0.5" size="3" placeholder="gap"')}</td>
            <td><button data-act="ie-del" data-list="stages" data-index="${i}">Delete</button></td></tr>`).join('')}</table>
          <button data-act="ie-add-stage">Add stage</button>`;
      } else if (tab === 'sequence') {
        const tr = e.transitions || {};
        const all = !Object.keys(tr).length;
        body = `<p>Permitted stage moves ${all ? '(none listed: every move is permitted)' : ''}. The interstage time of each move comes from the intergreens.</p>
          <table class="ts-table"><tr><th>From \\ to</th>${sids.map(s => `<th>${esc(s)}</th>`).join('')}</tr>${sids.map(a => `<tr><th>${esc(a)}</th>${sids.map(b => a === b ? '<td>—</td>' : `<td><input type="checkbox" data-act-change="ie-trans" data-from="${esc(a)}" data-to="${esc(b)}" ${all || (tr[a] || []).includes(b) ? 'checked' : ''}></td>`).join('')}</tr>`).join('')}</table>
          <button data-act="ie-trans-all">Permit all moves</button>`;
      } else if (tab === 'intergreens') {
        const conf = det.group_conflicts || {};
        body = `<p>Minimum time (s) from the end of a group's green to the start of a conflicting group's green. Empty cells use amber + all-red from the scenario. Conflicts are derived from the movement geometry.</p>
          <table class="ts-table"><tr><th>From \\ to</th>${gids.map(g => `<th>${esc(g)}</th>`).join('')}</tr>${gids.map(a => `<tr><th>${esc(a)}</th>${gids.map(b => a === b ? '<td>—</td>' : conf[a]?.[b] ? `<td><input type="number" class="ts-ig" data-bind="intergreens.${a}.${b}" value="${e.intergreens?.[a]?.[b] ?? ''}" step="0.5" min="0" max="30" placeholder="auto"></td>` : '<td class="muted">·</td>').join('')}</tr>`).join('')}</table>`;
      } else if (tab === 'detectors') {
        body = `<table class="ts-table wide"><tr><th>ID</th><th>Name</th><th>Type</th><th>Purpose</th><th>Lane</th><th>Position m</th><th>Length m</th><th></th></tr>
          ${e.detectors.map((d, i) => `<tr><td>${inp(`detectors.${i}.id`, d.id, 'size="14"')}</td><td>${inp(`detectors.${i}.name`, d.name, 'size="14"')}</td>
            <td><select data-bind="detectors.${i}.type">${[['e1', 'E1 loop'], ['e2', 'E2 lane area'], ['e3', 'E3 entry-exit'], ['button', 'push button']].map(([k, l]) => `<option value="${k}" ${k === d.type ? 'selected' : ''}>${l}</option>`).join('')}</select></td>
            <td><select data-bind="detectors.${i}.purpose">${['stop_line', 'advance', 'exit', 'count', 'queue', 'presence'].map(p => `<option ${p === d.purpose ? 'selected' : ''}>${p}</option>`).join('')}</select></td>
            <td><select data-bind="detectors.${i}.lane">${[...new Set(e.links.map(l => l.from_lane).concat(e.links.map(l => l.to_lane)))].map(l => `<option ${l === d.lane ? 'selected' : ''}>${esc(l)}</option>`).join('')}</select></td>
            <td>${num(`detectors.${i}.pos_m`, d.pos_m, 'step="0.5"')}</td><td>${num(`detectors.${i}.length_m`, d.length_m || 0, 'step="0.5"')}</td>
            <td><button data-act="ie-del" data-list="detectors" data-index="${i}">Delete</button></td></tr>`).join('')}</table>
          <button data-act="ie-add-det">Add detector</button>`;
      } else if (tab === 'plans') {
        body = e.plans.map((p, pi) => {
          const info = (det.plans || []).find(x => x.id === p.id);
          const inter = info?.interstages_s || [];
          const total = p.stages.reduce((a, s, i) => a + s.green_s + (inter[i] || 0), 0) || 1;
          let acc = 0;
          const bars = p.stages.map((s, i) => { const g = `<rect x="${acc / total * 600}" y="0" width="${s.green_s / total * 600}" height="22" fill="${PALETTE[i % PALETTE.length]}"/><text x="${(acc + s.green_s / 2) / total * 600}" y="15" text-anchor="middle" fill="#fff">${esc(s.stage)} ${fmt(s.green_s)}s</text>`; acc += s.green_s; const t = `<rect x="${acc / total * 600}" y="0" width="${(inter[i] || 0) / total * 600}" height="22" fill="#94a3b8"/>`; acc += inter[i] || 0; return g + t; }).join('');
          return `<div class="ts-plan"><div class="ts-inline"><b>Plan</b> ${inp(`plans.${pi}.id`, p.id, 'size="5"')} ${inp(`plans.${pi}.name`, p.name, 'size="14"')} offset ${num(`plans.${pi}.offset_s`, p.offset_s, 'step="1" min="0"')} s
            <span class="muted">cycle ${info?.cycle_s ? fmt(info.cycle_s) + ' s (saved values)' : '—'}</span> <button data-act="ie-del" data-list="plans" data-index="${pi}">Delete plan</button></div>
            <svg class="ts-timing" viewBox="0 0 600 22">${bars}</svg>
            <table class="ts-table"><tr><th>Stage</th><th>Green s</th><th>Interstage after s</th><th></th></tr>${p.stages.map((s, si) => `<tr><td><select data-bind="plans.${pi}.stages.${si}.stage">${sids.map(x => `<option ${x === s.stage ? 'selected' : ''}>${esc(x)}</option>`).join('')}</select></td><td>${num(`plans.${pi}.stages.${si}.green_s`, s.green_s, 'step="1" min="1"')}</td><td>${fmt(inter[si] ?? NaN, 1)}</td><td><button data-act="ie-del" data-list="plans.${pi}.stages" data-index="${si}">Remove</button></td></tr>`).join('')}</table>
            <button data-act="ie-add-planstage" data-index="${pi}">Add stage to plan</button>${info?.warnings?.length ? `<p class="warn">${info.warnings.map(esc).join('<br>')}</p>` : ''}</div>`;
        }).join('') + '<button data-act="ie-add-plan">Add plan</button>';
      } else if (tab === 'schedule') {
        body = `<table class="ts-table"><tr><th>Start</th><th>Day types</th><th>Plan</th><th></th></tr>${(e.schedule || []).map((s, i) => `<tr><td>${inp(`schedule.${i}.start`, s.start, 'size="5" placeholder="HH:MM"')}</td>
          <td>${['weekday', 'saturday', 'sunday', 'holiday'].map(d => `<label class="ts-chip"><input type="checkbox" data-bind-set="schedule.${i}.day_types" value="${d}" ${(s.day_types || []).includes(d) ? 'checked' : ''}>${d}</label>`).join('')}</td>
          <td><select data-bind="schedule.${i}.plan">${e.plans.map(p => `<option ${p.id === s.plan ? 'selected' : ''}>${esc(p.id)}</option>`).join('')}</select></td><td><button data-act="ie-del" data-list="schedule" data-index="${i}">Remove</button></td></tr>`).join('')}</table>
          <button data-act="ie-add-sched">Add schedule entry</button>`;
      }
      const problems = det.problems || [];
      return `<div class="ts-iecols"><div>${this.schematic(e, det)}${problems.length ? `<div class="ts-callout warn"><b>${problems.length} problem(s) in the saved version</b><br>${problems.map(esc).join('<br>')}</div>` : ''}</div>
        <div>${tabs}<div class="ts-tabpane">${body}</div></div></div>
        ${eng ? `<div class="ts-actions"><button class="primary" data-act="ie-save">Save to draft</button> <button data-act="ie-undo" ${w.history.length > 1 ? '' : 'disabled'}>Undo (Ctrl+Z)</button> <button data-act="ie-redo" ${w.future.length ? '' : 'disabled'}>Redo (Ctrl+Y)</button> <button data-act="ie-reset">Discard edits</button>
          <span class="muted">${this.network.draft_version ? `Editing draft version ${this.network.draft_version}.` : 'Saving creates a draft network version; publish it from the network editor.'}</span></div>` : ''}`;
    },
    async saveIntersectionWork() {
      const w = this.work;
      const r = await this.callOk('edit_intersection', { network_id: this.network.id, intersection: w.edit, confirm_review: !!w.confirm }, 'Saved to the draft.');
      if (r) {
        await this.loadDetail(true);
        w.edit = deepCopy(r.intersection); w.history = [JSON.stringify(w.edit)]; w.future = [];
        await this.loadIntersectionWork();
      }
    },

    // ----- network editor (NET-01..09) -----
    async loadNetworkWork() {
      const w = this.work;
      try {
        w.versions = await this.api.call('list_versions', { network_id: this.network.id });
        w.patch = w.patch || { edges: [], junctions: [], connections: [] };
        w.history = w.history || [JSON.stringify(w.patch)]; w.future = w.future || [];
        w.error = null;
      } catch (e) { w.error = e.message; }
      this.renderWork();
    },
    patchChanged() {
      const w = this.work, s = JSON.stringify(w.patch);
      if (w.history[w.history.length - 1] !== s) { w.history.push(s); w.future = []; }
      this.renderWork();
    },
    networkView() {
      const w = this.work;
      if (w.error) return `<p class="warn">${esc(w.error)}</p>`;
      if (!w.versions) return '<p class="muted">Loading…</p>';
      const vs = w.versions, draft = vs.versions.find(v => v.number === vs.draft), eng = this.can('engineer');
      const p = w.patch;
      const pending = [...p.edges.map((x, i) => [`Road ${x.id}: ${[x.num_lanes && x.num_lanes + ' lanes', x.speed_ms && Math.round(x.speed_ms * 3.6) + ' km/h', x.name != null && 'name', x.priority != null && 'priority', x.lanes?.length && x.lanes.length + ' lane edits'].filter(Boolean).join(', ')}`, 'edges', i]),
        ...p.junctions.map((x, i) => [`Junction ${x.id}: ${x.type.replace(/_/g, ' ')}${x.tl_cluster ? ' (cluster ' + x.tl_cluster + ')' : ''}`, 'junctions', i]),
        ...p.connections.map((x, i) => [`Turn ${x.from}_${x.from_lane} → ${x.to}_${x.to_lane} ${x.delete ? 'removed' : 'added'}`, 'connections', i])];
      const edge = w.edge;
      const edgeForm = edge ? `<div class="ts-subh">Road <code>${esc(edge.id)}</code> ${esc(edge.name || '')}</div>
        <div class="ts-form"><label class="ts-field"><span>Lanes</span><input type="number" class="ne-lanes" value="${edge.lanes.length}" min="1" max="8"></label>
        <label class="ts-field"><span>Speed limit</span><input type="number" class="ne-speed" value="${Math.round(edge.speed_ms * 3.6)}"> km/h</label>
        <label class="ts-field"><span>Name</span><input class="ne-name" value="${esc(edge.name)}"></label>
        <label class="ts-field"><span>Priority</span><input type="number" class="ne-prio" value="${edge.priority}"></label>
        <table class="ts-table"><tr><th>Lane</th><th>Width m</th><th>Allowed classes</th></tr>${edge.lanes.map(l => `<tr><td>${l.index}</td><td><input type="number" class="ne-lw" data-index="${l.index}" value="${l.width_m || 3.2}" step="0.1"></td><td><input class="ne-la" data-index="${l.index}" value="${esc(l.allow)}" placeholder="${l.disallow ? 'all except ' + esc(l.disallow) : 'all'}" size="30"></td></tr>`).join('')}</table>
        <div class="ts-subh">Turns from this road</div><table class="ts-table">${edge.turns.map(t => `<tr><td>lane ${t.from_lane} → <code>${esc(t.to)}</code> lane ${t.to_lane} (${esc(t.dir)})</td><td><button data-act="ne-turn-del" data-from-lane="${t.from_lane}" data-to="${esc(t.to)}" data-to-lane="${t.to_lane}">Remove turn</button></td></tr>`).join('')}</table>
        <div class="ts-inline">Add turn: lane <input type="number" class="ne-t-fl" value="0" min="0" size="2"> → road <input class="ne-t-to" size="14"> lane <input type="number" class="ne-t-tl" value="0" min="0" size="2"> <button data-act="ne-turn-add">Add</button></div>
        ${edge.to_junction ? `<div class="ts-inline">Junction at the end (<code>${esc(edge.to_junction.id)}</code>, ${esc(edge.to_junction.type)}): <select class="ne-jtype">${['traffic_light', 'priority', 'right_before_left', 'allway_stop', 'priority_stop'].map(t => `<option ${t === edge.to_junction.type ? 'selected' : ''}>${t}</option>`).join('')}</select> cluster <input class="ne-jcl" size="10" placeholder="join signals"> <button data-act="ne-junction">Change junction</button></div>` : ''}
        <button class="primary" data-act="ne-edge-add">Add road changes</button></div>` : '<p class="muted">Click a road on the map to edit it.</p>';
      const corridors = (this.network.corridors || []).map(c => `<li><i class="ts-sw" style="background:${esc(c.color || '#7c3aed')}"></i><button class="ts-link" data-act="ne-cor-show" data-id="${c.id}">${esc(c.name)}</button> ${c.intersections.length} intersections, ${fmt(c.length_m / 1000, 2)} km, ${fmt(c.free_flow_s)} s free flow ${eng ? `<button class="ts-del" data-act="ne-cor-del" data-id="${c.id}">${TRASH_ICON}</button>` : ''}</li>`).join('');
      const pick = this.pickMode?.purpose === 'corridor' ? `<span class="ts-hint">Click intersections in order (${this.pickMode.list.length}).</span> <input class="ne-cor-name" placeholder="Corridor name"> <button class="primary" data-act="ne-cor-create">Create</button> <button data-act="pick-cancel">Cancel</button>` : (eng ? '<button data-act="ne-cor-new">New corridor…</button>' : '');
      return `<div class="ts-subh">Versions</div><p>Active: version ${vs.active}. ${draft ? `<b>Draft: version ${draft.number}</b> (from ${draft.base_number}).` : 'No draft: the first change creates one.'}</p>
        ${draft ? `<details open><summary>Draft changes (${(draft.changes || []).length}) and differences from version ${draft.base_number}</summary><ul>${(draft.changes || []).map(c => `<li>${esc(c)}</li>`).join('')}</ul>${(draft.diff || []).length ? `<b>Differences</b><ul>${draft.diff.map(d => `<li>${esc(d)}</li>`).join('')}</ul>` : ''}
          <p>Health: ${Object.entries(draft.health?.counts || {}).map(([k, n]) => `${n} ${k}`).join(', ')}</p></details>
          ${eng ? `<div class="ts-actions"><label><input type="checkbox" class="ne-move" checked> Move scenarios to the new version</label> <button class="primary" data-act="ne-publish">Publish version ${draft.number}</button> <button data-act="ne-discard">Discard draft</button></div>` : ''}` : ''}
        ${eng ? `${edgeForm}<div class="ts-subh">Pending road changes (${pending.length})</div><ul class="ts-list">${pending.map(([t, list, i]) => `<li>${esc(t)} <button class="ts-del" data-act="ne-pending-del" data-list="${list}" data-index="${i}">${TRASH_ICON}</button></li>`).join('') || '<li class="muted">None</li>'}</ul>
        <div class="ts-actions"><button class="primary" data-act="ne-apply" ${pending.length ? '' : 'disabled'}>Apply to draft (regenerate)</button> <button data-act="ne-undo" ${w.history.length > 1 ? '' : 'disabled'}>Undo</button> <button data-act="ne-redo" ${w.future.length ? '' : 'disabled'}>Redo</button></div>` : ''}
        <div class="ts-subh">Corridors</div><ul class="ts-list">${corridors || '<li class="muted">None</li>'}</ul><div class="ts-inline">${pick}</div>
        <div class="ts-subh">Properties</div><div class="ts-form"><label class="ts-field"><span>Name</span><input class="ne-pname" value="${esc(this.network.name)}"></label><label class="ts-field"><span>Description</span><input class="ne-pdesc" value="${esc(this.network.description || '')}" size="40"></label>
        <label class="ts-field"><span>Time zone</span><input class="ne-ptz" value="${esc(this.network.time_zone)}"></label>${eng ? '<button data-act="ne-props">Save properties</button>' : ''}</div>`;
    },
  });
  Object.assign(P2, {
    // ----- clicks inside workspace and P2 inspector additions -----
    onClickP2(act, b) {
      const w = this.work, id = b.dataset.id;
      const list = b.dataset.list, index = Number(b.dataset.index);
      switch (act) {
        case 'w-close': this.closeWork(); return true;
        case 'w-dock': w.dock = true; this.renderWork(); requestAnimationFrame(() => this.onPanelResize?.()); return true;
        case 'w-undock': w.dock = false; this.renderWork(); return true;
        case 'open-adapters': this.openWork('adapters'); return true;
        case 'open-audit': this.openWork('audit'); return true;
        case 'open-batches': this.openWork('batches', { scenarioId: b.dataset.id }); return true;
        case 'open-results': this.openWork('results', { runId: id, canDock: true }); return true;
        case 'open-compare': this.openWork('compare', { runIds: id ? [id] : [], canDock: true }); return true;
        case 'open-scenario': this.openWork('scenario', { id: id || this.scenarioId(), canDock: true }); return true;
        case 'open-intersection': this.openWork('intersection', { id, canDock: true }); return true;
        case 'open-network': this.openWork('network', { dock: true }); return true;
        // adapters
        case 'ad-create': {
          const f = b.closest('form');
          const fv = n => f.querySelector(`[name=${n}]`).value.trim();
          this.callOk('create_adapter', { id: fv('id'), name: fv('name'), description: fv('description') }, 'Adapter registered.').then(r => { if (r) { w.created = r; this.workLoaders.adapters.call(this); } });
          return true;
        }
        case 'ad-toggle': { const a = w.data.adapters.find(x => x.id === id); this.callOk('update_adapter', { id, enabled: !a.enabled }).then(() => this.workLoaders.adapters.call(this)); return true; }
        case 'ad-rotate': if (confirm(`Issue a new key for ${id}? The old key stops working at once.`)) this.callOk('rotate_adapter_key', { id }, 'New key issued.').then(r => { if (r) { w.created = { adapter: r.adapter, key: r.key }; this.workLoaders.adapters.call(this); } }); return true;
        case 'ad-delete': if (confirm(`Delete adapter ${id}? Scenarios that use it will not start until reassigned.`)) this.callOk('delete_adapter', { id }, 'Adapter deleted.').then(() => this.workLoaders.adapters.call(this)); return true;
        // batches
        case 'batch-start': this.startBatch(b.closest('form')); return true;
        case 'batch-cancel': if (confirm('Cancel this batch? Running runs stop; queued runs are cancelled.')) this.callOk('cancel_batch', { id }, 'Batch cancelled.').then(() => this.loadBatches()); return true;
        case 'batch-compare': this.openWork('compare', { batchId: id, canDock: true }); return true;
        case 'batch-del': if (confirm('Delete this batch and all its runs? Their results cannot be recovered.')) this.callOk('delete_batch', { id }, 'Batch deleted.').then(() => { this.loadBatches(); this.loadDetail(true); }); return true;
        // results
        case 'res-select': w.object = b.dataset.object; w.objectId = id; w.objectName = b.dataset.name; w.metric = null; this.highlightObject(w.object, id); this.loadResults(); return true;
        case 'res-metric': w.metric = id; this.renderWork(); return true;
        case 'res-csv': this.download(`/api/v1/runs/${w.runId}/export/${b.dataset.kind}`, `run-${String(w.runId).slice(-8)}-${b.dataset.kind}.csv`); return true;
        case 'res-heat-play': this.toggleHeatPlay(); return true;
        // compare
        case 'cmp-run-go': w.batchId = ''; w.baseline = ''; this.loadCompare(); return true;
        case 'cmp-base': w.baseline = id; this.loadCompare(); return true;
        case 'cmp-save': { const name = b.closest('form').querySelector('[name=name]').value.trim(); this.callOk('save_comparison', { network_id: this.network.id, name, run_ids: w.runIds || [], batch_id: w.batchId || '', baseline: w.baseline || '' }, 'Comparison saved.').then(() => this.loadCompare()); return true; }
        case 'cmp-open': { const c = w.saved.find(x => x.id === id); Object.assign(w, { runIds: c.run_ids || [], batchId: c.batch_id || '', baseline: c.baseline || '' }); this.loadCompare(); return true; }
        case 'cmp-del': this.callOk('delete_comparison', { id }).then(() => this.loadCompare()); return true;
        // scenario editor
        case 'sc-tab': w.tab = id; this.renderWork(); return true;
        case 'sc-save': this.saveScenarioWork(); return true;
        case 'sc-inherit': if (confirm(`Use the parent's ${SECTION_LABEL[id]} again? This scenario's own values for it are dropped.`)) this.saveScenarioWork({ inherit: [id] }); return true;
        case 'sc-del': { const arr = getPath(w.edit, list); arr.splice(index, 1); this.renderWork(); return true; }
        case 'sc-add-variant': (w.edit.variants = w.edit.variants || []).push({ name: `Variant ${w.edit.variants.length + 1}`, control: { default: 'fixed_time' } }); this.renderWork(); return true;
        case 'sc-add-type': (w.edit.demand.vehicle_types = w.edit.demand.vehicle_types || []).push({ id: 'passenger', class: 'passenger', length_m: 4.5, width_m: 1.8, max_speed_ms: 50, accel: 2.6, decel: 4.5, sigma: 0.5 }); this.renderWork(); return true;
        case 'sc-selall': this.shadowRoot.querySelectorAll('.sc-isel').forEach(c => { c.checked = true; }); return true;
        case 'sc-assign': {
          const to = this.$('.sc-assign-to').value, c = w.edit.control = w.edit.control || {};
          const sel = [...this.shadowRoot.querySelectorAll('.sc-isel:checked')].map(x => x.value);
          c.assignments = (c.assignments || []).filter(a => !sel.includes(a.intersection));
          if (to) for (const i of sel) c.assignments.push({ intersection: i, controller: to });
          this.renderWork(); return true;
        }
        case 'sc-inc-pick': {
          const type = this.$('.sc-inc-type').value;
          const target = { signal_failure: 'intersection', comms_failure: 'intersection', detector_fault: 'detector', weather: 'none' }[type] || 'edge';
          if (target === 'none') { (w.edit.incidents = w.edit.incidents || []).push({ type, name: 'Weather', start_s: 0, duration_s: 1800, value: 0.85, headway_factor: 1.2 }); this.renderWork(); return true; }
          const second = type === 'demand_surge' || type === 'emergency_vehicle';
          this.setPick({ purpose: 'scenario-incident', type, target, second, hint: target === 'intersection' ? 'Click an intersection.' : target === 'detector' ? 'Click a detector (zoom 17+).' : second ? 'Click the start road, then the destination road.' : 'Click a road.' });
          return true;
        }
        case 'sc-route-draw': this.setPick({ purpose: 'route', edges: [] }); return true;
        case 'sc-route-done': {
          const pm = this.pickMode;
          if (pm.edges.length < 2) { this.flash('Click at least two roads.', true); return true; }
          const n = Math.ceil(((w.edit.warmup_s || 0) + w.edit.duration_s) / 900);
          (w.edit.demand.routes = w.edit.demand.routes || []).push({ name: `Route ${w.edit.demand.routes.length + 1}`, edges: pm.edges.map(i => this.geometry.edges[i].id), type: 'passenger', vph: Array(n).fill(100) });
          this.setPick(null); return true;
        }
        case 'sc-route-show': { const r = w.edit.demand.routes[index]; this.highlight = new Set(r.edges.map(e => this.edgeIndex(e))); return false; }
        case 'sc-entry-pick': this.setPick({ purpose: 'entry' }); return true;
        case 'sc-regen': this.regenerateDemand(b.closest('form')); return true;
        case 'sc-dup': case 'sc-derive': {
          this.ask(act === 'sc-dup' ? 'Name of the copy' : 'Name of the derived scenario (it follows this one except where you override)', w.view.name + (act === 'sc-dup' ? ' (copy)' : ' + ')).then(name => name && this.callOk('create_scenario', { from: w.view.id, derive: act === 'sc-derive', name }, 'Scenario created.').then(async r => { if (r) { await this.loadDetail(true); this.openWork('scenario', { id: r.id, canDock: true }); } }));
          return true;
        }
        case 'sc-delete': {
          if (!confirm(`Delete scenario "${w.view.name}"?`)) return true;
          this.api.call('delete_scenario', { id: w.view.id }, crypto.randomUUID()).catch(async e => {
            if (/runs use/.test(e.message) && confirm(e.message + ' Delete the scenario and its runs?')) return this.api.call('delete_scenario', { id: w.view.id, delete_runs: true }, crypto.randomUUID());
            throw e;
          }).then(async r => { if (r) { this.flash('Scenario deleted.'); this.closeWork(); await this.loadDetail(); } }).catch(e => this.flash(e.message, true));
          return true;
        }
        case 'pick-cancel': this.setPick(null); return true;
        // intersection editor
        case 'ie-tab': w.tab = id; this.renderWork(); return true;
        case 'ie-group': w.group = w.group === index ? null : index; this.renderWork(); return true;
        case 'ie-stage-view': w.stageView = w.stageView === index ? null : index; this.renderWork(); return true;
        case 'ie-move': {
          if (w.group == null) { this.flash('Select a signal group first (Signal groups tab).'); return true; }
          const m = Number(id);
          w.edit.signal_groups.forEach(g => { g.links = g.links.filter(l => l !== m); });
          w.edit.signal_groups[w.group].links.push(m);
          w.edit.signal_groups[w.group].links.sort((a, b2) => a - b2);
          this.editChanged(); this.renderWork(); return true;
        }
        case 'ie-del': { getPath(w.edit, list).splice(index, 1); this.editChanged(); this.renderWork(); return true; }
        case 'ie-add-group': w.edit.signal_groups.push({ id: 'G' + (w.edit.signal_groups.length + 1), name: '', type: 'traffic', links: [] }); this.editChanged(); this.renderWork(); return true;
        case 'ie-add-stage': w.edit.stages.push({ id: 'S' + (w.edit.stages.length + 1), name: '', groups: [], green_state: '' }); this.editChanged(); this.renderWork(); return true;
        case 'ie-add-det': { const lane = w.edit.links[0]?.from_lane; w.edit.detectors.push({ id: 'D' + (w.edit.detectors.length + 1) + '_' + lane, name: '', type: 'e1', purpose: 'count', lane, pos_m: 1 }); this.editChanged(); this.renderWork(); return true; }
        case 'ie-add-plan': w.edit.plans.push({ id: 'P' + (w.edit.plans.length + 1), name: '', offset_s: 0, stages: w.edit.stages.map(s => ({ stage: s.id, green_s: 20 })), source: 'user' }); this.editChanged(); this.renderWork(); return true;
        case 'ie-add-planstage': w.edit.plans[index].stages.push({ stage: w.edit.stages[0]?.id, green_s: 10 }); this.editChanged(); this.renderWork(); return true;
        case 'ie-add-sched': (w.edit.schedule = w.edit.schedule || []).push({ start: '06:00', day_types: ['weekday'], plan: w.edit.plans[0]?.id }); this.editChanged(); this.renderWork(); return true;
        case 'ie-trans-all': w.edit.transitions = {}; this.editChanged(); this.renderWork(); return true;
        case 'ie-save': this.saveIntersectionWork(); return true;
        case 'ie-undo': this.undo(); return true;
        case 'ie-redo': this.redo(); return true;
        case 'ie-reset': w.edit = deepCopy(w.orig); w.history = [JSON.stringify(w.edit)]; w.future = []; this.renderWork(); return true;
        // network editor
        case 'ne-edge-add': this.addEdgeChanges(); return true;
        case 'ne-turn-del': this.addPatch('connections', { from: w.edge.id, from_lane: Number(b.dataset.fromLane), to: b.dataset.to, to_lane: Number(b.dataset.toLane), delete: true }); return true;
        case 'ne-turn-add': { const to = this.$('.ne-t-to').value.trim(); if (to) this.addPatch('connections', { from: w.edge.id, from_lane: Number(this.$('.ne-t-fl').value), to, to_lane: Number(this.$('.ne-t-tl').value) }); return true; }
        case 'ne-junction': this.addPatch('junctions', { id: w.edge.to_junction.id, type: this.$('.ne-jtype').value, tl_cluster: this.$('.ne-jcl').value.trim() }); return true;
        case 'ne-pending-del': w.patch[list].splice(index, 1); this.patchChanged(); return true;
        case 'ne-undo': if (w.history.length > 1) { w.future.push(w.history.pop()); w.patch = JSON.parse(w.history[w.history.length - 1]); this.renderWork(); } return true;
        case 'ne-redo': if (w.future.length) { const s = w.future.pop(); w.history.push(s); w.patch = JSON.parse(s); this.renderWork(); } return true;
        case 'ne-apply': this.applyPatch(); return true;
        case 'ne-publish': {
          if (!confirm('Publish the draft? It becomes the active network version.')) return true;
          this.callOk('publish_version', { network_id: this.network.id, move_scenarios: this.$('.ne-move').checked }).then(async r => { if (r) { this.flash(`Version ${r.version.number} published; ${r.scenarios_moved} scenario(s) moved.`); await this.openNetwork(this.network.id, true); await this.loadGeometry(false); this.loadNetworkWork(); } });
          return true;
        }
        case 'ne-discard': if (confirm('Discard the draft and all its edits?')) this.callOk('discard_draft', { network_id: this.network.id }, 'Draft discarded.').then(async () => { await this.loadDetail(true); await this.loadGeometry(false); this.loadNetworkWork(); }); return true;
        case 'ne-cor-new': this.setPick({ purpose: 'corridor', list: [] }); return true;
        case 'ne-cor-create': {
          const pm = this.pickMode, name = this.$('.ne-cor-name').value.trim();
          if (pm.list.length < 2 || !name) { this.flash('Name the corridor and click at least two intersections.', true); return true; }
          this.callOk('create_corridor', { network_id: this.network.id, name, intersections: pm.list, color: PALETTE[(this.network.corridors || []).length % PALETTE.length] }, 'Corridor created.').then(async r => { if (r) { this.setPick(null); await this.loadDetail(true); this.highlight = new Set(r.edges.map(e => this.edgeIndex(e))); this.renderWork(); } });
          return true;
        }
        case 'ne-cor-show': { const c = this.network.corridors.find(x => x.id === id); this.highlight = new Set(c.edges.map(e => this.edgeIndex(e))); return true; }
        case 'ne-cor-del': if (confirm('Delete this corridor?')) this.callOk('delete_corridor', { network_id: this.network.id, id }).then(async () => { await this.loadDetail(true); this.renderWork(); }); return true;
        case 'ne-props': this.callOk('update_network', { id: this.network.id, revision: this.network.revision, name: this.$('.ne-pname').value, description: this.$('.ne-pdesc').value, time_zone: this.$('.ne-ptz').value }, 'Properties saved.').then(() => this.refreshNetworks()); return true;
        // live control and incidents
        case 'mc': this.manualCommand(b.dataset.action, b.dataset.stage); return true;
        case 'inc-clear': this.callOk('incident', { run_id: this.runId, action: 'clear', incident: { id } }, 'Incident cleared.'); return true;
        case 'inc-extend': this.callOk('incident', { run_id: this.runId, action: 'extend', incident: { id, duration_s: 300 } }, 'Extended by 5 minutes.'); return true;
        case 'ctx-inc': this.addLiveIncident(b.dataset.type); return true;
        case 'ctx-close': this.closeContext(); return true;
        case 'run-rerun': this.callOk('rerun', { run_id: id, speed: this.pendingSpeed ?? 1 }, 'Re-running with the same revision and seed.').then(r => { if (r) { this.events = []; this.watchRun(r.id); this.loadDetail(true); } }); return true;
        case 'run-pin': { const r = (this.detail?.runs || []).find(x => x.id === id); this.callOk('pin_run', { id, pinned: b.dataset.pinned !== '1' }, 'Updated.').then(() => this.loadDetail(true)); return !!r; }
        case 'run-purge': if (confirm('Delete the raw SUMO outputs of this run? Results, manifest and summary are kept.')) this.callOk('purge_run_outputs', { id }).then(r => r && this.flash(`Freed ${fmt(r.freed_bytes / 1e6, 1)} MB.`)); return true;
        case 'run-save-inc': this.ask('Name of the new scenario with this run\'s incidents').then(name => { if (name !== null) this.callOk('save_run_incidents', { run_id: id, name }, 'Scenario created with the run\'s incidents.').then(() => this.loadDetail(true)); }); return true;
        case 'jump': this.ask('Jump to time of day (HH:MM). The run fast-forwards without drawing, then pauses.').then(t => { const s = hhmmToS(t); if (Number.isFinite(s)) this.control('jump', s); }); return true;
        case 'step-n': this.ask('Step how many seconds?', '10').then(v => { const n = Number(v); if (v !== null && n > 0) this.control('step', n); }); return true;
      }
      return false;
    },
    onChangeP2(t) {
      const w = this.work;
      if (!w) return false;
      const ch = t.dataset.change;
      if (ch) {
        switch (ch) {
          case 'batch-scenario': w.scenarioId = t.value; this.renderWork(); return true;
          case 'res-run': w.runId = t.value; this.heat = null; this.loadResults(); return true;
          case 'res-interval': w.interval = Number(t.value); this.loadResults(); return true;
          case 'res-heat': w.heatOn = t.checked; if (!t.checked) { this.heat = null; this.heatPlay = false; } this.loadResults(); return true;
          case 'res-heat-metric': w.heatMetric = t.value; this.loadResults(); return true;
          case 'cmp-run': { const set = new Set(w.runIds || []); t.checked ? set.add(t.value) : set.delete(t.value); w.runIds = [...set]; return true; }
          case 'cmp-diff': w.showDiff = t.checked; this.applyDiffMap(); this.renderWork(); return true;
          case 'cmp-diff-key': w.diffKey = t.value; this.applyDiffMap(); return true;
        }
      }
      if (t.dataset.actChange === 'ie-trans') {
        const e = w.edit, sids = e.stages.map(s => s.id);
        if (!e.transitions || !Object.keys(e.transitions).length) e.transitions = Object.fromEntries(sids.map(a => [a, sids.filter(b2 => b2 !== a)]));
        const arr = e.transitions[t.dataset.from] = e.transitions[t.dataset.from] || [];
        if (t.checked && !arr.includes(t.dataset.to)) arr.push(t.dataset.to);
        if (!t.checked) e.transitions[t.dataset.from] = arr.filter(x => x !== t.dataset.to);
        this.editChanged(); return true;
      }
      if (t.classList.contains('ie-confirm')) { w.confirm = t.checked; return true; }
      const target = w.edit;
      if (!target) return false;
      const done = () => { if (w.mode === 'intersection') this.editChanged(); return true; };
      if (t.dataset.bind) {
        let v = bindVal(t);
        if (t.classList.contains('ts-ig')) { if (t.value === '') { const m = target.intergreens?.[t.dataset.bind.split('.')[1]]; if (m) delete m[t.dataset.bind.split('.')[2]]; return done(); } }
        setPath(target, t.dataset.bind, v); if (t.dataset.rerender) this.renderWork(); return done();
      }
      if (t.dataset.bindSet) { const arr = getPath(target, t.dataset.bindSet) || []; const next = t.checked ? [...new Set(arr.concat(t.value))] : arr.filter(x => x !== t.value); setPath(target, t.dataset.bindSet, next); return done(); }
      if (t.dataset.bindTags) { setPath(target, t.dataset.bindTags, t.value.split(',').map(s => s.trim()).filter(Boolean)); return true; }
      if (t.dataset.bindMin) { setPath(target, t.dataset.bindMin, Number(t.value) * 60); return true; }
      if (t.dataset.bindPct) { setPath(target, t.dataset.bindPct, Number(t.value) / 100); return true; }
      if (t.dataset.bindKmh) { setPath(target, t.dataset.bindKmh, Number(t.value) / 3.6); return true; }
      if (t.dataset.bindListNum) { setPath(target, t.dataset.bindListNum, t.value.split(',').map(s => Number(s.trim())).filter(Number.isFinite)); return true; }
      return false;
    },
    onInputP2(t) {
      if (t.dataset.input === 'res-heat-t' && this.heat) { this.heat.t = Number(t.value); this.work.heatT = this.heat.t; const el = this.$('.ts-heat-t'); if (el) el.textContent = clock(this.heat.start_s + this.heat.t * this.heat.interval_s).slice(0, 5); }
    },
    toggleHeatPlay() {
      this.heatPlay = !this.heatPlay;
      clearInterval(this.heatTimer);
      if (this.heatPlay) this.heatTimer = setInterval(() => {
        if (!this.heat || !this.heatPlay) { clearInterval(this.heatTimer); return; }
        this.heat.t = (this.heat.t + 1) % (this.heat.values[0]?.length || 1);
        const r = this.$('[data-input=res-heat-t]'); if (r) r.value = this.heat.t;
        this.onInputP2({ dataset: { input: 'res-heat-t' }, value: this.heat.t });
      }, 500);
      this.renderWork();
    },
    edgeIndex(id) { if (!this.edgeIdx) this.edgeIdx = new Map((this.geometry?.edges || []).map((e, i) => [e.id, i])); return this.edgeIdx.get(id); },
    highlightObject(kind, id) {
      if (!this.geometry) return;
      if (kind === 'link' || kind === 'approach') this.highlight = new Set([this.edgeIndex(id)]);
      else if (kind === 'intersection') { const s = this.intersections.find(i => i.id === id); if (s) { this.highlight = null; this.map.setView([s.lat, s.lon], Math.max(this.map.getZoom(), 17)); } }
      else this.highlight = null;
    },

    // ----- picking on the map -----
    setPick(pm) { this.pickMode = pm; this.$('.ts-map')?.classList.toggle('picking', !!pm); if (pm && this.work) { this.work.dock = true; } this.renderWork(); },
    // Called by map clicks on edges, intersections and detectors; returns
    // true when a pick consumed the click.
    onPick(kind, data) {
      const pm = this.pickMode, w = this.work;
      if (!pm) {
        if (w?.mode === 'network' && kind === 'edge') { this.api.call('get_edge', { network_id: this.network.id, version: this.network.draft_version || 0, id: this.geometry.edges[data].id }).then(e => { w.edge = e; this.highlight = new Set([data]); this.renderWork(); }).catch(err => this.flash(err.message, true)); return true; }
        return false;
      }
      if (pm.purpose === 'template') {
        const want = pm.placement === 'lanes' || pm.placement === 'edges' ? 'edge' : pm.placement;
        if (kind !== want) return false;
        const where = {};
        if (kind === 'edge') { const e = this.geometry.edges[data]; if (pm.placement === 'lanes') where.lanes = [e.id + '_0']; else where.edges = [e.id]; where.name = e.name || ''; }
        else if (kind === 'intersection') where.intersection = this.intersections.find(i => i.tl_id === data)?.id;
        else if (kind === 'detector') where.detector = data.id;
        this.placeTemplate(where);
        return true;
      }
      if (pm.purpose === 'route' && kind === 'edge') { pm.edges.push(data); this.highlight = new Set(pm.edges); this.renderWork(); return true; }
      if (pm.purpose === 'entry' && kind === 'edge') {
        const n = Math.ceil(((w.edit.warmup_s || 0) + w.edit.duration_s) / 900);
        (w.edit.demand.entries = w.edit.demand.entries || []).push({ edge: this.geometry.edges[data].id, type: 'passenger', vph: Array(n).fill(200) });
        this.setPick(null); return true;
      }
      if (pm.purpose === 'corridor' && kind === 'intersection') { const s = this.intersections.find(i => i.tl_id === data); if (s && !pm.list.includes(s.id)) pm.list.push(s.id); this.renderWork(); return true; }
      if (pm.purpose === 'scenario-incident' || pm.purpose === 'live-incident') {
        if (kind !== pm.target && !(pm.target === 'edge' && kind === 'edge')) return false;
        const inc = pm.inc || { type: pm.type, name: '', start_s: 0, duration_s: 1800 };
        if (kind === 'edge') {
          const e = this.geometry.edges[data];
          if (pm.second && pm.first) { inc.to_edge = e.id; if (pm.type === 'emergency_vehicle') inc.edges = [pm.first, e.id]; }
          else if (pm.second) { pm.first = e.id; inc.edges = [e.id]; pm.inc = inc; this.flash('Now click the destination road.'); return true; }
          else if (['lane_closure', 'accident', 'stalled_vehicle'].includes(pm.type)) inc.lanes = [e.id + '_0'];
          else inc.edges = [e.id];
          if (pm.type === 'speed_restriction') inc.speed_ms ||= 30 / 3.6;
          if (pm.type === 'accident') inc.speed_ms ||= 20 / 3.6;
          if (pm.type === 'demand_surge') inc.veh_per_hour ||= 600;
          inc.name = inc.name || (e.name || e.id);
        } else if (kind === 'intersection') { const s = this.intersections.find(i => i.tl_id === data); inc.intersection = s.id; inc.name = inc.name || s.name; if (pm.type === 'signal_failure') inc.mode ||= 'dark'; }
        else if (kind === 'detector') { inc.detector = data.id; inc.name = inc.name || data.name; inc.mode ||= 'stuck_on'; }
        if (pm.purpose === 'scenario-incident') { (w.edit.incidents = w.edit.incidents || []).push(inc); this.setPick(null); }
        else { this.setPick(null); this.submitLiveIncident(inc); }
        return true;
      }
      return false;
    },

    // ----- live incidents (INC-01, INC-04) and manual control (SIM-11) -----
    openContext(e) {
      if (!this.activeRun || !this.can('operate')) return;
      const box = this.$('.ts-ctx');
      const q = this.map.latLngToContainerPoint(e.latlng);
      this.ctxAt = e.latlng;
      box.innerHTML = `<div class="ts-subh">Add incident here</div>${INCIDENT_TYPES.map(([k, l]) => `<button class="ts-mi" data-act="ctx-inc" data-type="${k}">${TL.INCIDENT_ICONS[k] || ''} ${l}</button>`).join('')}<button class="ts-mi" data-act="ctx-close">Cancel</button>`;
      box.style.left = Math.min(q.x, this.$('.ts-map').clientWidth - 230) + 'px'; box.style.top = Math.max(0, q.y - 40) + 'px';
      box.hidden = false;
    },
    closeContext() { const box = this.$('.ts-ctx'); if (box) box.hidden = true; },
    nearestEdge(latlng) {
      let best = -1, bestD = 25;
      const here = this.map.latLngToContainerPoint(latlng);
      this.geometry.edges.forEach((e, i) => {
        for (let k = 1; k < e.shape.length; k++) {
          const a = this.map.latLngToContainerPoint([e.shape[k - 1][1], e.shape[k - 1][0]]), b2 = this.map.latLngToContainerPoint([e.shape[k][1], e.shape[k][0]]);
          const dx = b2.x - a.x, dy = b2.y - a.y, len = dx * dx + dy * dy || 1;
          const u = Math.max(0, Math.min(1, ((here.x - a.x) * dx + (here.y - a.y) * dy) / len));
          const d = Math.hypot(here.x - a.x - u * dx, here.y - a.y - u * dy);
          if (d < bestD) { bestD = d; best = i; }
        }
      });
      return best;
    },
    async addLiveIncident(type) {
      this.closeContext();
      const target = { signal_failure: 'intersection', comms_failure: 'intersection', detector_fault: 'detector', weather: 'none' }[type] || 'edge';
      const answer = await this.ask('Duration in minutes (0 = until the end of the run)', '15');
      const dur = Number(answer);
      if (answer === null || !Number.isFinite(dur)) return;
      const inc = { type, duration_s: dur * 60, name: '' };
      if (target === 'none') { inc.value = 0.85; inc.headway_factor = 1.2; this.submitLiveIncident(inc); return; }
      if (target === 'edge') {
        const ei = this.nearestEdge(this.ctxAt);
        if (ei < 0) { this.flash('Right-click on a road.', true); return; }
        const second = type === 'demand_surge' || type === 'emergency_vehicle';
        if (second) { this.setPick({ purpose: 'live-incident', type, target: 'edge', second: true, inc }); this.onPick('edge', ei); return; }
        this.pickMode = { purpose: 'live-incident', type, target: 'edge', inc };
        this.onPick('edge', ei);
        return;
      }
      if (target === 'intersection') {
        let best = null, bestD = 40;
        const here = this.map.latLngToContainerPoint(this.ctxAt);
        for (const s of this.intersections) { const d = this.map.latLngToContainerPoint([s.lat, s.lon]).distanceTo(here); if (d < bestD) { best = s; bestD = d; } }
        if (!best) { this.flash('Right-click on an intersection.', true); return; }
        this.pickMode = { purpose: 'live-incident', type, target: 'intersection', inc };
        this.onPick('intersection', best.tl_id);
        return;
      }
      this.flash('Click the detector on the map (zoom 17+).');
      this.setPick({ purpose: 'live-incident', type, target: 'detector', inc });
    },
    async submitLiveIncident(inc) {
      const r = await this.callOk('incident', { run_id: this.runId, action: 'add', incident: inc }, 'Incident started.');
      if (r) { this.bottomTab = 'incidents'; this.renderBottom(); }
    },
    onIncidents() { if (this.bottomTab === 'incidents') this.renderBottom(); },
    incidentsBody() {
      const list = this.live?.incidents || [];
      if (!this.live) return '<p class="muted">Incidents of the running simulation appear here. Right-click the map during a run to add one.</p>';
      if (!list.length) return '<p class="muted">No incidents. Right-click a road or intersection on the map to add one.</p>';
      return `<table class="ts-table wide"><tr><th></th><th>Incident</th><th>State</th><th>From</th><th>Until</th><th></th></tr>${list.map(i => `<tr><td>${TL.INCIDENT_ICONS[i.type] || ''}</td><td>${esc(i.name || i.type)} <span class="muted">${esc(i.type.replace(/_/g, ' '))} · ${esc(i.source)}</span></td><td>${esc(i.state)}</td><td>${clock(i.from_s)}</td><td>${i.to_s ? clock(i.to_s) : 'end'}</td>
        <td>${i.state !== 'ended' && this.can('operate') ? `<button data-act="inc-clear" data-id="${i.id}">Clear</button> ${i.to_s ? `<button data-act="inc-extend" data-id="${i.id}">+5 min</button>` : ''}` : ''}${i.state === 'active' ? ` <button class="ts-link" data-act="inc-goto" data-lat="${i.lat}" data-lon="${i.lon}">Show</button>` : ''}</td></tr>`).join('')}</table>`;
    },
    async manualCommand(action, stage) {
      const s = this.selected;
      if (!s?.data || !this.runId) return;
      const r = await this.callOk('signal_command', { run_id: this.runId, intersection: s.data.id, action, stage: stage || '' });
      if (r) this.flash(r.status === 'accepted' ? 'Command accepted.' : `Command ${r.status}${r.reason ? ': ' + r.reason.replace(/_/g, ' ') : ''}${r.applies_in_s ? ` (in ${fmt(r.applies_in_s, 1)} s)` : ''}.`, r.status === 'rejected');
    },
    manualControlHTML(d) {
      if (!this.activeRun || !d.controllable) return '';
      const sig = this.live?.signals[d.tl_id];
      const op = this.can('operate');
      return `<div class="ts-subh">Manual control</div><p class="muted">Mode: <b>${esc(sig?.m || '–')}</b>. Commands pass the safety rules (minimum green, intergreens).</p>
        <div class="ts-inline">${d.stages.map(st => `<button data-act="mc" data-action="goto_stage" data-stage="${esc(st.id)}" ${op ? '' : 'disabled'} class="${sig?.st === st.id ? 'on' : ''}">${esc(st.id)}</button>`).join('')}</div>
        <div class="ts-inline"><button data-act="mc" data-action="hold" ${op ? '' : 'disabled'}>Hold</button><button data-act="mc" data-action="release" ${op ? '' : 'disabled'}>Release</button></div>
        <canvas class="ts-sigline" width="270" height="${Math.max(30, d.signal_groups.length * 10 + 14)}" title="Signal group aspects, last 2 minutes"></canvas>`;
    },
    // UI-16: a strip of each signal group's aspect over the last two minutes.
    recordSignals() {
      if (!this.live) return;
      const t = this.live.renderSim || this.runStatus?.sim_time || 0;
      const hist = this.sigHist || (this.sigHist = new Map());
      for (const [tl, s] of Object.entries(this.live.signals)) {
        const h = hist.get(tl) || hist.set(tl, []).get(tl);
        if (!h.length || h[h.length - 1].s !== s.s || h[h.length - 1].m !== s.m) h.push({ t, s: s.s, m: s.m });
        while (h.length > 2 && h[1].t < t - 150) h.shift();
      }
      const c = this.$('.ts-sigline'), sel = this.selected;
      if (!c || !sel?.data) return;
      const h = hist.get(sel.data.tl_id) || [], ctx = c.getContext('2d'), W = c.width, H = c.height;
      ctx.clearRect(0, 0, W, H);
      const t0 = t - 120, x = tt => Math.max(0, (tt - t0) / 120 * W);
      sel.data.signal_groups.forEach((g, gi) => {
        for (let k = 0; k < h.length; k++) {
          const a = h[k], b2 = h[k + 1];
          const ch = a.s[g.links[0]] || 'r';
          ctx.fillStyle = SIGNAL_COLORS[ch] || '#888';
          ctx.fillRect(x(a.t), 4 + gi * 10, Math.max(1, x(b2 ? b2.t : t) - x(a.t)), 8);
          if (k && a.m !== h[k - 1].m) { ctx.fillStyle = '#111'; ctx.fillRect(x(a.t), 0, 1, H); }
        }
        ctx.fillStyle = 'rgba(0,0,0,.6)'; ctx.font = '9px sans-serif'; ctx.fillText(g.id, 2, 11 + gi * 10);
      });
    },

    // ----- map overlay: highlights, heat map, difference map, picks -----
    drawOverlay(ctx) {
      if (!this.geometry || !this.map) return;
      const pt = (lat, lon) => this.map.latLngToContainerPoint([lat, lon]);
      const stroke = (i, color, width) => {
        const e = this.geometry.edges[i];
        if (!e) return;
        ctx.strokeStyle = color; ctx.lineWidth = width; ctx.lineCap = 'round';
        ctx.beginPath(); e.shape.forEach((p, k) => { const q = pt(p[1], p[0]); k ? ctx.lineTo(q.x, q.y) : ctx.moveTo(q.x, q.y); }); ctx.stroke();
      };
      if (this.heat) {
        const h = this.heat, isSpeed = h.metric === 'speed_kmh', vals = h.values.map(v => v[h.t] || 0);
        const hi = Math.max(1, ...vals);
        h.index.forEach((ei, k) => {
          const v = vals[k];
          if (ei === undefined || !v) return;
          let r = isSpeed ? v / Math.max(1, h.free_flow_kmh[k]) : 1 - v / hi;
          if (h.metric === 'tti') r = 1 / Math.max(1, v);
          stroke(ei, r >= 0.7 ? '#22c55e' : r >= 0.45 ? '#eab308' : r >= 0.25 ? '#f97316' : '#dc2626', 4);
        });
      }
      if (this.diffMap) for (const [ei, pct] of this.diffMap) { if (Math.abs(pct) < 2) continue; stroke(ei, pct < 0 ? `rgba(22,163,74,${Math.min(1, 0.3 + Math.abs(pct) / 50)})` : `rgba(220,38,38,${Math.min(1, 0.3 + pct / 50)})`, 4); }
      if (this.highlight) for (const i of this.highlight) stroke(i, 'rgba(124,58,237,.85)', 7);
      if (this.odLines) this.drawOD(ctx, pt);
      if (this.pickMode?.purpose === 'corridor') for (const id of this.pickMode.list) { const s = this.intersections.find(i => i.id === id); if (s) { const q = pt(s.lat, s.lon); ctx.fillStyle = '#7c3aed'; ctx.beginPath(); ctx.arc(q.x, q.y, 9, 0, 7); ctx.fill(); } }
    },
    addEdgeChanges() {
      const w = this.work, e = w.edge, $ = s => this.$(s);
      const ep = { id: e.id };
      const lanes = Number($('.ne-lanes').value), speed = Number($('.ne-speed').value) / 3.6, name = $('.ne-name').value, prio = Number($('.ne-prio').value);
      if (lanes !== e.lanes.length) ep.num_lanes = lanes;
      if (Math.abs(speed - e.speed_ms) > 0.1) ep.speed_ms = Math.round(speed * 100) / 100;
      if (name !== e.name) ep.name = name;
      if (prio !== e.priority) ep.priority = prio;
      const lp = [];
      this.shadowRoot.querySelectorAll('.ne-lw').forEach(i => { const l = e.lanes[Number(i.dataset.index)], wv = Number(i.value); const allow = this.$(`.ne-la[data-index="${i.dataset.index}"]`).value.trim(); const ch = {}; if (Math.abs(wv - (l.width_m || 3.2)) > 0.01) ch.width_m = wv; if (allow !== (l.allow || '')) ch.allow = allow.split(/\s+/).filter(Boolean); if (Object.keys(ch).length) lp.push({ index: l.index, ...ch }); });
      if (lp.length) ep.lanes = lp;
      if (Object.keys(ep).length === 1) { this.flash('Nothing changed on this road.'); return; }
      this.addPatch('edges', ep);
    },
    addPatch(list, item) {
      const w = this.work, key = x => list === 'connections' ? `${x.from}|${x.from_lane}|${x.to}|${x.to_lane}` : x.id;
      w.patch[list] = w.patch[list].filter(x => key(x) !== key(item)).concat(item);
      this.patchChanged();
    },
    async applyPatch() {
      const w = this.work;
      const job = await this.callOk('patch_network', { network_id: this.network.id, patch: w.patch }, 'Regenerating the network with your changes…');
      if (job) this.watchWorkJob(job.id, async () => { w.patch = { edges: [], junctions: [], connections: [] }; w.history = [JSON.stringify(w.patch)]; w.future = []; w.edge = null; await this.loadDetail(true); await this.loadGeometry(false); this.loadNetworkWork(); });
    },
  });
  Object.assign(TrafficStudio.prototype, P2);

  // ---------- P3: corridors, optimizer, demand, templates, promotion ----------
  // Time-space diagram (UI-14): trajectories as distance over time, with the
  // signal greens each corridor intersection shows its through traffic.
  function timeSpaceSVG(d, opts = {}) {
    const trajs = d.trajectories || [];
    if (!trajs.length) return '<p class="muted">No vehicles were recorded on this corridor.</p>';
    let t0 = Infinity, t1 = -Infinity;
    for (const t of trajs) for (const p of t) { t0 = Math.min(t0, p[0]); t1 = Math.max(t1, p[0]); }
    if (opts.from != null) t0 = Math.max(t0, opts.from);
    if (opts.window) t1 = Math.min(t1, t0 + opts.window);
    const W = 760, H = 300, L = 120, B = 22, T = 8, R = 8, len = d.length_m || 1;
    const x = t => L + (t - t0) / Math.max(1, t1 - t0) * (W - L - R), y = m => H - B - m / len * (H - B - T);
    let s = '';
    (d.intersection_m || []).forEach((m, i) => {
      s += `<line x1="${L}" x2="${W - R}" y1="${y(m)}" y2="${y(m)}" stroke="#dc2626" stroke-width="3" stroke-opacity=".5"/>`;
      for (const [a, b] of (d.greens || [])[i] || []) if (b >= t0 && a <= t1) s += `<line x1="${x(Math.max(a, t0))}" x2="${x(Math.min(b, t1))}" y1="${y(m)}" y2="${y(m)}" stroke="#16a34a" stroke-width="3"/>`;
      s += `<text x="${L - 4}" y="${y(m) + 3}" text-anchor="end">${esc((opts.names || [])[i] || '')}</text>`;
    });
    for (const t of trajs) {
      const pts = t.filter(p => p[0] >= t0 && p[0] <= t1).map(p => `${x(p[0]).toFixed(1)},${y(p[1]).toFixed(1)}`);
      if (pts.length > 1) s += `<polyline points="${pts.join(' ')}" fill="none" stroke="currentColor" stroke-opacity=".4" stroke-width=".8"/>`;
    }
    for (let k = 0; k <= 6; k++) { const tt = t0 + k * (t1 - t0) / 6; s += `<text x="${x(tt)}" y="${H - 6}" text-anchor="middle">${clock(tt)}</text>`; }
    return `<svg class="ts-chart ts-ts" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="max-height:340px">${s}</svg>`;
  }
  // Purdue coordination diagram (UI-17): each dot is an arrival, plotted by
  // cycle (x) and time in cycle (y); the green band shows when it was green.
  function pcdSVG(cycles) {
    if (!cycles?.length) return '<p class="muted">No cycles recorded.</p>';
    const W = 760, H = 260, L = 40, B = 22, T = 8, R = 8;
    const maxC = Math.max(...cycles.map(c => c.cycle_s));
    const x = i => L + i / cycles.length * (W - L - R), y = s => H - B - s / maxC * (H - B - T), cw = (W - L - R) / cycles.length;
    let s = '';
    cycles.forEach((c, i) => {
      s += `<rect x="${x(i)}" y="${y(c.cycle_s)}" width="${Math.max(1, cw)}" height="${y(c.green_start_s) - y(c.cycle_s)}" fill="#16a34a" opacity=".22"/>`;
      for (const a of c.arrivals || []) s += `<circle cx="${(x(i) + cw / 2).toFixed(1)}" cy="${y(a).toFixed(1)}" r="1.4" fill="${a >= c.green_start_s ? '#15803d' : '#b91c1c'}"/>`;
    });
    for (let k = 0; k <= 4; k++) { const v = maxC * k / 4; s += `<text x="${L - 4}" y="${y(v) + 3}" text-anchor="end">${fmt(v)}</text>`; }
    const step = Math.max(1, Math.ceil(cycles.length / 8));
    for (let i = 0; i < cycles.length; i += step) s += `<text x="${x(i)}" y="${H - 6}">${clock(cycles[i].start_s).slice(0, 5)}</text>`;
    return `<svg class="ts-chart" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none">${s}</svg><div class="ts-legend2"><span><i style="background:#16a34a;opacity:.4"></i>green</span><span><i style="background:#15803d"></i>arrival on green</span><span><i style="background:#b91c1c"></i>arrival on red</span><span class="muted">y: seconds since the start of red</span></div>`;
  }
  // Green wave (UI-15): one cycle-repeating band diagram per direction.
  function greenWaveSVG(g, offsets) {
    const stops = g.stops || [], C = g.cycle_s, v = g.speed_kmh / 3.6, len = g.length_m || stops[stops.length - 1]?.dist_m || 1;
    const W = 760, H = 300, L = 120, B = 22, T = 8, R = 8, span = 3 * C;
    const x = t => L + t / span * (W - L - R), y = m => H - B - m / len * (H - B - T);
    let s = '';
    stops.forEach((st, i) => {
      const off = offsets[i];
      s += `<line x1="${L}" x2="${W - R}" y1="${y(st.dist_m)}" y2="${y(st.dist_m)}" stroke="#dc2626" stroke-width="4" stroke-opacity=".55"/>`;
      for (let k = -1; k < 4; k++) for (const [a, b] of st.out || []) {
        const ga = off + a + k * C, gb = off + b + k * C;
        if (gb < 0 || ga > span) continue;
        s += `<line x1="${x(Math.max(0, ga))}" x2="${x(Math.min(span, gb))}" y1="${y(st.dist_m)}" y2="${y(st.dist_m)}" stroke="#16a34a" stroke-width="4"/>`;
      }
      s += `<text x="${L - 4}" y="${y(st.dist_m) + 3}" text-anchor="end">${esc(st.name)}</text>`;
    });
    const band = (bd, out, color) => {
      if (!bd?.valid || !(bd.width_s > 0)) return;
      for (let k = 0; k < 3; k++) {
        const t = bd.start_s + k * C, d0 = stops[0].dist_m, d1 = stops[stops.length - 1].dist_m, tt = (d1 - d0) / v;
        const [ya, yb] = out ? [y(d0), y(d1)] : [y(d1), y(d0)];
        s += `<polygon points="${x(t)},${ya} ${x(t + bd.width_s)},${ya} ${x(t + bd.width_s + tt)},${yb} ${x(t + tt)},${yb}" fill="${color}" opacity=".18" stroke="${color}"/>`;
      }
    };
    band(g.view?.outbound, true, '#2563eb');
    band(g.view?.inbound, false, '#7c3aed');
    for (let k = 0; k <= 6; k++) s += `<text x="${x(k * span / 6)}" y="${H - 6}" text-anchor="middle">${fmt(k * span / 6)} s</text>`;
    return `<svg class="ts-chart" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="max-height:340px">${s}</svg>`;
  }
  // GEH scatter (DEM-15): modelled against observed with the 1:1 line.
  function gehScatter(rows) {
    if (!rows?.length) return '<p class="muted">No counts could be compared with this run.</p>';
    const W = 360, H = 260, P = 34, hi = Math.max(1, ...rows.flatMap(r => [r.observed, r.modelled])) * 1.05;
    const x = v => P + v / hi * (W - P - 8), y = v => H - P + 8 - v / hi * (H - P - 8);
    let s = `<line x1="${x(0)}" y1="${y(0)}" x2="${x(hi)}" y2="${y(hi)}" stroke="#64748b" stroke-dasharray="4 3"/>`;
    for (const r of rows) s += `<circle cx="${x(r.observed)}" cy="${y(r.modelled)}" r="3" fill="${r.geh < 5 ? '#16a34a' : r.geh < 10 ? '#d97706' : '#dc2626'}"><title>${esc(r.site)} ${clock(r.start_s).slice(0, 5)}: observed ${r.observed}, modelled ${r.modelled}, GEH ${r.geh}</title></circle>`;
    s += `<text x="${W / 2}" y="${H - 4}" text-anchor="middle">observed</text><text x="10" y="${H / 2}" transform="rotate(-90 10 ${H / 2})" text-anchor="middle">modelled</text>`;
    return `<svg class="ts-chart" viewBox="0 0 ${W} ${H}" style="max-width:380px">${s}</svg>`;
  }
  const PLACEMENT_HINT = { lanes: 'Click the road to block (its first lane).', edges: 'Click the road.', intersection: 'Click the intersection.', detector: 'Click the detector (zoom in).', none: '' };

  const P3 = {
    p3Title: { corridor: 'Corridors: green wave, time-space and coordination', optimizer: 'Signal timing optimizer', od: 'Origin-destination demand and calibration', templates: 'Incident templates', promotion: 'Promotion packages', copy: 'Copy signal definitions', refresh: 'Refresh from OpenStreetMap' },

    // ----- corridors (UI-14, UI-15, UI-17) -----
    async loadCorridorWork() {
      const w = this.work, cors = this.network?.corridors || [];
      w.corridorId = w.corridorId || cors[0]?.id;
      w.tab = w.tab || 'wave';
      const runs = (this.detail?.runs || []).filter(r => r.state === 'completed');
      w.runId = w.runId || runs[0]?.id;
      if (!w.corridorId) { this.renderWork(); return; }
      const cor = cors.find(c => c.id === w.corridorId);
      this.highlight = cor ? new Set(cor.edges.map(e => this.edgeIndex(e))) : null;
      try {
        if (w.tab === 'wave') {
          const g = await this.api.call('green_wave', { network_id: this.network.id, version: this.network.draft_version || 0, corridor_id: w.corridorId, speed_kmh: w.speed || 50, offsets: w.offsets || {}, optimize: !!w.optimize });
          w.gw = g; w.optimize = false;
          w.gwOffsets = g.optimized ? g.optimized.offsets : g.offsets;
          g.view = g.optimized || g;
        } else if (w.tab === 'ts' && w.runId) {
          w.ts = await this.api.call('get_results', { run_id: w.runId, object: 'corridor', id: w.corridorId });
        } else if (w.tab === 'pcd' && w.runId) {
          const ov = await this.api.call('get_results', { run_id: w.runId, interval_s: 900 });
          w.approaches = (ov.approaches || []).filter(a => a.arrivals > 0);
          w.approach = w.approach && w.approaches.some(a => a.edge === w.approach) ? w.approach : w.approaches[0]?.edge;
          w.pcd = w.approach ? await this.api.call('get_results', { run_id: w.runId, object: 'pcd', id: w.approach }) : null;
        }
        w.error = null;
      } catch (e) { w.error = e.message; }
      this.renderWork();
    },
    corridorView() {
      const w = this.work, cors = this.network?.corridors || [];
      if (!cors.length) return '<p class="muted">This network has no corridors yet. Create one in the network editor (File ▸ Network editor ▸ Corridors).</p>';
      const runs = (this.detail?.runs || []).filter(r => r.state === 'completed');
      const head = `<div class="ts-inline"><label>Corridor <select data-change="cor-id">${cors.map(c => `<option value="${c.id}" ${c.id === w.corridorId ? 'selected' : ''}>${esc(c.name)}</option>`).join('')}</select></label>
        ${w.tab !== 'wave' ? `<label>Run <select data-change="cor-run">${runs.map(r => `<option value="${r.id}" ${r.id === w.runId ? 'selected' : ''}>${esc(r.scenario_name)}${r.variant ? ' · ' + esc(r.variant) : ''} · seed ${r.seed} · ${esc(shortTime(r.created_at))}</option>`).join('')}</select></label>` : ''}</div>`
        + tabsHTML([['wave', 'Green wave'], ['ts', 'Time-space diagram'], ['pcd', 'Purdue coordination diagram']], w.tab, 'cor-tab');
      if (w.error) return head + `<p class="warn">${esc(w.error)}</p>`;
      if (w.tab === 'wave') {
        const g = w.gw;
        if (!g) return head + '<p class="muted">Loading…</p>';
        const offs = w.gwOffsets || g.offsets;
        const view = { ...g, view: w.preview || g.view };
        const bw = b => b?.valid ? `${fmt(b.width_s, 1)} s (${fmt(b.width_s / g.cycle_s * 100)}% of the cycle)` : 'none';
        const rows = g.stops.map((st, i) => `<tr><td>${esc(st.name)}</td><td>${fmt(st.dist_m)} m</td><td>${fmt(st.cycle_s)} s</td><td><input type="number" class="gw-off" data-id="${st.id}" value="${fmt(offs[i], 0)}" min="0" max="${st.cycle_s}" step="1" style="width:70px"> s</td><td class="muted">${fmt(st.offset_s)} s</td></tr>`).join('');
        return head + `${(g.warnings || []).map(x => `<p class="warn">${esc(x)}</p>`).join('')}
          <div class="ts-inline"><label>Design speed <input type="number" class="gw-speed" value="${g.speed_kmh}" min="10" max="120" step="5" style="width:70px"> km/h</label>
            <button data-act="gw-eval">Evaluate offsets</button> <button class="primary" data-act="gw-opt">Optimize offsets</button>
            ${this.can('engineer') ? '<button data-act="gw-apply">Apply offsets to the draft</button>' : ''}</div>
          <p>Bandwidth outbound <b>${bw((w.preview || g.view).outbound)}</b>, inbound <b>${bw((w.preview || g.view).inbound)}</b>${g.optimized ? ` <span class="good">(optimized from ${bw(g.outbound)} / ${bw(g.inbound)})</span>` : ''}.</p>
          ${greenWaveSVG(view, offs)}
          <div class="ts-legend2"><span><i style="background:#16a34a"></i>green for the through movement</span><span><i style="background:#2563eb;opacity:.4"></i>outbound band</span><span><i style="background:#7c3aed;opacity:.4"></i>inbound band</span><span class="muted">Three cycles; distance up the corridor.</span></div>
          <table class="ts-table"><tr><th>Intersection</th><th>Distance</th><th>Cycle</th><th>Offset</th><th>Current</th></tr>${rows}</table>`;
      }
      if (!runs.length) return head + '<p class="muted">Run a simulation to record corridor trajectories and signal cycles.</p>';
      if (w.tab === 'ts') {
        const d = w.ts;
        if (!d) return head + '<p class="muted">Loading…</p>';
        const names = (d.intersections || []).map(id => this.intersections.find(i => i.id === id)?.name || '');
        const win = w.tsWindow || 900;
        let t0 = Infinity, t1 = -Infinity;
        for (const t of d.trajectories || []) for (const p of t) { t0 = Math.min(t0, p[0]); t1 = Math.max(t1, p[0]); }
        const from = Number.isFinite(w.tsFrom) ? w.tsFrom : Math.max(t0, t1 - win);
        return head + `<div class="ts-inline"><label>Window <select data-change="ts-window">${[[300, '5 min'], [900, '15 min'], [1800, '30 min'], [3600, '1 h'], [86400, 'all']].map(([v, l]) => `<option value="${v}" ${v === win ? 'selected' : ''}>${l}</option>`).join('')}</select></label>
          ${Number.isFinite(t0) ? `<input type="range" min="${Math.floor(t0)}" max="${Math.max(Math.floor(t0), Math.floor(t1 - Math.min(win, t1 - t0)))}" value="${Math.floor(from)}" data-change="ts-from" style="width:260px"> ${clock(from).slice(0, 5)}` : ''}
          <span class="muted">${(d.trajectories || []).length} vehicles, sampled every ${fmt(d.sample_s)} s</span></div>
          ${timeSpaceSVG(d, { from, window: win, names })}
          <div class="ts-legend2"><span><i style="background:#16a34a"></i>green</span><span><i style="background:#dc2626;opacity:.6"></i>red</span><span class="muted">Each line is a vehicle; flat parts are stops.</span></div>`;
      }
      const opts = (w.approaches || []).map(a => `<option value="${esc(a.edge)}" ${a.edge === w.approach ? 'selected' : ''}>${esc(this.intersections.find(i => i.id === a.intersection)?.name || a.intersection)} · ${esc(a.edge)} · ${fmt(a.percent_on_green)}% on green</option>`).join('');
      const t = w.pcd?.totals;
      return head + `${opts ? `<div class="ts-inline"><label>Approach <select data-change="pcd-approach">${opts}</select></label></div>` : '<p class="muted">No approach recorded arrivals in this run.</p>'}
        ${t ? `<p>Arrivals ${fmt(t.arrivals)} · on green <b>${fmt(t.percent_on_green)}%</b> · platoon ratio <b>${fmt(t.platoon_ratio, 2)}</b> <span class="muted">(above 1: progression helps; below 1: platoons meet red)</span></p>` : ''}
        ${w.pcd ? pcdSVG(w.pcd.cycles) : ''}`;
    },

    // ----- optimizer (UI-20) -----
    async loadOptimizerWork() {
      const w = this.work;
      if (w.batchId) {
        try { w.result = await this.api.call('optimizer_results', { batch_id: w.batchId }); w.error = null; } catch (e) { w.error = e.message; }
        clearTimeout(this.optTimer);
        if (w.result && ['queued', 'running'].includes(w.result.batch.state)) this.optTimer = setTimeout(() => this.work?.mode === 'optimizer' && this.loadOptimizerWork(), 2500);
      }
      this.renderWork();
    },
    optimizerView() {
      const w = this.work, scs = this.detail?.scenarios || [], cors = this.network?.corridors || [];
      const form = `<form class="ts-form" data-form="opt-new"><div class="ts-subh">Sweep signal timing</div>
        <p class="muted">Each combination runs as a batch variant with the same seeds and is ranked by the measure. Timings stay within the safety rules; apply the best one to the draft network for review.</p>
        <label class="ts-field"><span>Scenario</span><select name="scenario">${scs.map(s => `<option value="${s.id}">${esc(s.name)}</option>`).join('')}</select></label>
        <label class="ts-field"><span>Intersections</span><select name="target"><option value="">all controllable intersections</option>${cors.map(c => `<option value="cor:${c.id}">corridor ${esc(c.name)}</option>`).join('')}</select></label>
        <label class="ts-field"><span>Cycle lengths</span><input name="cycles" value="${esc(w.cycles || '60, 80, 100')}" placeholder="s, e.g. 60, 80, 100"></label>
        <label class="ts-field"><span>Split shifts</span><input name="splits" value="${esc(w.splits || '0')}" placeholder="s to the first stage, e.g. -6, 0, 6"></label>
        <label class="ts-field"><span>Offsets</span><input name="offsets" value="${esc(w.offsetsText || '0')}" placeholder="s, e.g. 0, 10, 20"></label>
        <label class="ts-field"><span>Seeds</span><input name="seeds" value="1-3"></label>
        <label class="ts-field"><span>Rank by</span><select name="measure">${[['mean_delay_s', 'mean delay per trip'], ['mean_travel_time_s', 'mean travel time'], ['total_delay_h', 'total delay'], ['trips', 'trips completed'], ['co2_kg', 'CO2 (emissions on)']].map(([k, l]) => `<option value="${k}">${l}</option>`).join('')}</select></label>
        ${this.can('operate') ? '<button class="primary" type="button" data-act="opt-start">Start optimizer</button>' : ''}</form>`;
      if (w.error) return form + `<p class="warn">${esc(w.error)}</p>`;
      const r = w.result;
      if (!r) return form;
      const b = r.batch;
      const rows = (r.rows || []).map((x, i) => `<tr ${i === 0 ? 'class="sel"' : ''}><td>${esc(x.variant)}</td><td>${esc(x.params)}</td><td><b>${fmt(x.mean, 1)}</b> ± ${fmt(x.ci95, 1)}</td><td>${x.variant === 'base' ? '' : `<span class="${(r.lower_is_better ? x.vs_base_pct < 0 : x.vs_base_pct > 0) ? 'good' : 'warn'}">${x.vs_base_pct > 0 ? '+' : ''}${fmt(x.vs_base_pct, 1)}%</span>${x.p < 0.05 ? ' *' : ''}`}</td><td>${x.runs}</td>
        <td>${x.variant !== 'base' && this.can('engineer') ? `<button data-act="opt-apply" data-id="${esc(x.variant)}">Apply to draft</button>` : ''}</td></tr>`).join('');
      return form + `<div class="ts-subh">${esc(b.name)}: ${esc(b.state)} (${b.done}/${b.total} runs${b.remaining_s ? `, about ${fmt(b.remaining_s / 60)} min left` : ''})</div>
        <div class="ts-progress"><i style="width:${b.total ? b.done / b.total * 100 : 0}%"></i></div>
        <table class="ts-table wide"><tr><th>Variant</th><th>Timing</th><th>${esc(r.measure.replace(/_/g, ' '))}</th><th>vs current</th><th>Runs</th><th></th></tr>${rows}</table>
        <p class="muted">* significant at p &lt; 0.05 (Welch's t-test). <button class="ts-link" data-act="open-compare-batch" data-id="${b.id}">Compare in detail…</button></p>`;
    },

    // ----- OD demand and calibration (DEM-03, DEM-08, DEM-13..15) -----
    async loadODWork() {
      const w = this.work;
      w.scenarioId = w.scenarioId || this.scenarioId();
      try {
        const [od, sc] = await Promise.all([this.api.call('get_od', { scenario_id: w.scenarioId }), this.api.call('get_scenario', { id: w.scenarioId })]);
        w.od = od; w.sc = sc; w.error = null;
        const runs = (this.detail?.runs || []).filter(r => r.state === 'completed' && r.scenario_id === w.scenarioId);
        w.runId = w.runId && runs.some(r => r.id === w.runId) ? w.runId : runs[0]?.id;
        w.report = w.runId && (sc.effective.demand.counts || []).length ? await this.api.call('calibration_report', { run_id: w.runId }).catch(e => ({ error: e.message })) : null;
        this.showDesireLines();
      } catch (e) { w.error = e.message; }
      this.renderWork();
    },
    showDesireLines() {
      const w = this.work, od = w?.od;
      if (!od) { this.odLines = null; return; }
      const lines = [];
      od.matrix.forEach((row, i) => row.forEach((v, j) => { if (i !== j && v > 0) lines.push([od.zones[i], od.zones[j], v]); }));
      lines.sort((a, b) => b[2] - a[2]);
      const top = lines.slice(0, w.lineCount || 150), hi = top[0]?.[2] || 1;
      this.odLines = { lines: top, hi, zones: od.zones, focus: w.focusZone };
    },
    odView() {
      const w = this.work, scs = this.detail?.scenarios || [];
      const head = `<div class="ts-inline"><label>Scenario <select data-change="od-scenario">${scs.map(s => `<option value="${s.id}" ${s.id === w.scenarioId ? 'selected' : ''}>${esc(s.name)}</option>`).join('')}</select></label></div>`;
      if (w.error) return head + `<p class="warn">${esc(w.error)}</p>`;
      const od = w.od;
      if (!od) return head + '<p class="muted">Loading…</p>';
      const eng = this.can('engineer'), d = w.sc.effective.demand;
      const tab = w.tab || 'matrix';
      const tabs = tabsHTML([['matrix', 'OD matrix'], ['counts', `Counts (${(d.counts || []).length})`], ['calibration', 'Calibration']], tab, 'od-tab');
      let body = '';
      if (tab === 'matrix') {
        const order = od.zones.map((z, i) => i).sort((a, b) => (od.zones[b].origins + od.zones[b].destinations) - (od.zones[a].origins + od.zones[a].destinations));
        const show = order.slice(0, w.showAll ? order.length : 14);
        const cell = (i, j) => eng ? `<input type="number" class="od-cell" data-from="${esc(od.zones[i].id)}" data-to="${esc(od.zones[j].id)}" value="${od.matrix[i][j] ? Math.round(od.matrix[i][j]) : ''}" min="0" step="1" style="width:56px">` : fmt(od.matrix[i][j]);
        body = `<p>${od.saved ? 'Saved matrix' : 'Matrix estimated now (not saved yet)'}: ${od.zones.length} zones, <b>${fmt(od.total)}</b> trips in the window. ${esc(od.note || '')}
          ${od.in_use ? '<span class="good">The scenario generates its demand from this matrix.</span>' : '<span class="muted">The scenario uses the quick method; regenerate with the OD method to use the matrix.</span>'}</p>
          <div class="ts-inline"><label>Desire lines <select data-change="od-lines">${[50, 150, 400, 2000].map(n => `<option ${n === (w.lineCount || 150) ? 'selected' : ''}>${n}</option>`).join('')}</select></label>
            <label>Focus <select data-change="od-focus"><option value="">all zones</option>${od.zones.map(z => `<option value="${esc(z.id)}" ${z.id === w.focusZone ? 'selected' : ''}>${esc(z.name)}${z.external ? ' (gateway)' : ''}</option>`).join('')}</select></label>
            <button data-act="od-csv">Download CSV</button> ${eng ? '<label class="ts-link">Upload CSV <input type="file" accept=".csv,text/csv" data-change="od-upload" hidden></label>' : ''}</div>
          <div style="overflow:auto;max-height:340px"><table class="ts-table"><tr><th>From \\ To (trips/h)</th>${show.map(j => `<th title="${esc(od.zones[j].name)}">${esc(od.zones[j].id)}</th>`).join('')}<th>Origins</th></tr>
          ${show.map(i => `<tr><th title="${esc(od.zones[i].name)}">${esc(od.zones[i].id)}</th>${show.map(j => `<td>${i === j ? '' : cell(i, j)}</td>`).join('')}<td>${fmt(od.zones[i].origins)}</td></tr>`).join('')}</table></div>
          <div class="ts-inline"><button class="ts-link" data-act="od-all">${w.showAll ? 'Show the busiest zones only' : `Show all ${od.zones.length} zones`}</button></div>
          ${eng ? `<div class="ts-actions"><button class="primary" data-act="od-save">Save edits</button> Scale all by <input type="number" class="od-scale" value="100" min="10" max="500" step="5" style="width:64px"> % <button data-act="od-scale">Scale</button>
            <button data-act="od-regen">Regenerate demand from the matrix</button></div>` : ''}`;
      } else if (tab === 'counts') {
        body = `<p class="muted">Counts per detector or road per interval, as CSV: <code>kind,site,start,minutes,count</code> where kind is <code>detector</code> or <code>edge</code> and start is HH:MM. Example: <code>detector,SL_123_0,07:00,15,182</code></p>
          <table class="ts-table"><tr><th>Kind</th><th>Site</th><th>Start</th><th>Minutes</th><th>Count</th></tr>${(d.counts || []).slice(0, 200).map(c => `<tr><td>${esc(c.kind)}</td><td><code>${esc(c.site)}</code></td><td>${clock(c.start_s).slice(0, 5)}</td><td>${fmt(c.duration_s / 60)}</td><td>${fmt(c.count)}</td></tr>`).join('') || '<tr><td colspan="5" class="muted">No counts imported.</td></tr>'}</table>
          ${eng ? `<textarea class="od-counts" rows="6" placeholder="detector,SL_..._0,07:00,15,182"></textarea>
          <div class="ts-inline"><label><input type="checkbox" class="od-replace"> Replace existing counts</label> <button class="primary" data-act="od-counts">Import counts</button></div>` : ''}`;
      } else {
        const cal = d.calibration;
        const runs = (this.detail?.runs || []).filter(r => r.state === 'completed' && r.scenario_id === w.scenarioId);
        const rep = w.report;
        body = `${cal ? `<p>Last calibration: ${fmt(cal.counts)} counts; GEH under 5 for <b>${fmt(cal.geh_under5_before_pct)}%</b> before and <b>${fmt(cal.geh_under5_after_pct)}%</b> after; ${fmt(cal.vehicles_in)} → ${fmt(cal.vehicles_out)} vehicles. ${esc(cal.note || '')}</p>` : '<p class="muted">Not calibrated yet.</p>'}
          ${eng ? `<div class="ts-actions"><button class="primary" data-act="od-calibrate" ${(d.counts || []).length ? '' : 'disabled'}>Calibrate routes to the counts</button><span class="muted">Re-weights and samples the routes so counted flows match (iterative proportional fitting); saved as a new revision.</span></div>` : ''}
          <div class="ts-subh">Check a run against the counts (GEH)</div>
          ${runs.length ? `<label>Run <select data-change="od-run">${runs.map(r => `<option value="${r.id}" ${r.id === w.runId ? 'selected' : ''}>${esc(shortTime(r.created_at))} · seed ${r.seed}</option>`).join('')}</select></label>` : '<p class="muted">Run the scenario to compare it with the counts.</p>'}
          ${rep?.error ? `<p class="warn">${esc(rep.error)}</p>` : rep ? `<p>GEH under 5 for <b class="${rep.meets_target ? 'good' : 'warn'}">${fmt(rep.geh_under5_pct, 1)}%</b> of ${rep.rows.length} counts (target ${rep.target_pct}%). ${(rep.notes || []).map(esc).join(' ')}</p>
            <div class="ts-cols"><div>${gehScatter(rep.rows)}</div><div style="max-height:280px;overflow:auto"><table class="ts-table"><tr><th>Site</th><th>Start</th><th>Observed</th><th>Modelled</th><th>GEH</th></tr>${rep.rows.slice().sort((a, b) => b.geh - a.geh).map(r => `<tr><td><code>${esc(r.site)}</code></td><td>${clock(r.start_s).slice(0, 5)}</td><td>${fmt(r.observed)}</td><td>${fmt(r.modelled)}</td><td class="${r.geh < 5 ? 'good' : 'warn'}">${fmt(r.geh, 1)}</td></tr>`).join('')}</table></div></div>` : ''}`;
      }
      return head + tabs + `<div class="ts-tabpane">${body}</div>`;
    },
    drawOD(ctx, pt) {
      const o = this.odLines;
      if (!o) return;
      const byId = new Map(o.zones.map(z => [z.id, z]));
      for (const [a, b, v] of o.lines) {
        if (o.focus && a.id !== o.focus && b.id !== o.focus) continue;
        const p = pt(a.lat, a.lon), q = pt(b.lat, b.lon);
        ctx.strokeStyle = `rgba(124,58,237,${0.15 + 0.6 * v / o.hi})`; ctx.lineWidth = 1 + 7 * v / o.hi; ctx.lineCap = 'round';
        ctx.beginPath(); ctx.moveTo(p.x, p.y);
        const mx = (p.x + q.x) / 2 - (q.y - p.y) * 0.15, my = (p.y + q.y) / 2 + (q.x - p.x) * 0.15;
        ctx.quadraticCurveTo(mx, my, q.x, q.y); ctx.stroke();
      }
      for (const z of o.zones) {
        const p = pt(z.lat, z.lon), r = 3 + Math.sqrt(z.origins + z.destinations) / 6;
        ctx.fillStyle = z.external ? '#ea580c' : '#7c3aed'; ctx.globalAlpha = z.id === o.focus ? 1 : 0.75;
        ctx.beginPath(); ctx.arc(p.x, p.y, Math.min(14, r), 0, 7); ctx.fill(); ctx.globalAlpha = 1;
      }
      void byId;
    },

    // ----- incident templates (INC-05) -----
    async loadTemplatesWork() {
      try { this.work.list = (await this.api.call('list_incident_templates')).templates; this.work.error = null; } catch (e) { this.work.error = e.message; }
      this.renderWork();
    },
    templatesView() {
      const w = this.work;
      if (w.error) return `<p class="warn">${esc(w.error)}</p>`;
      if (!w.list) return '<p class="muted">Loading…</p>';
      const eng = this.can('engineer'), scs = this.detail?.scenarios || [];
      const label = t => INCIDENT_TYPES.find(x => x[0] === t)?.[1] || t;
      const rows = w.list.map(t => `<tr><td><b>${esc(t.name)}</b>${t.description ? `<br><span class="muted">${esc(t.description)}</span>` : ''}</td><td>${esc(t.category || '')}</td><td>${esc(label(t.incident.type))}</td><td>${t.incident.duration_s ? fmt(t.incident.duration_s / 60) + ' min' : 'to the end'}</td><td>${t.builtin ? '<span class="muted">built in</span>' : esc(t.created_by || '')}</td>
        <td>${this.network && eng ? `<button data-act="tpl-apply" data-id="${esc(t.id)}">Apply to a scenario…</button>` : ''} ${!t.builtin && eng ? `<button data-act="tpl-edit" data-id="${esc(t.id)}">Edit</button> <button class="ts-del" data-act="tpl-del" data-id="${esc(t.id)}" title="Delete">${TRASH_ICON}</button>` : ''}</td></tr>`).join('');
      const ed = w.editing;
      const form = eng ? `<form class="ts-form" data-form="tpl"><div class="ts-subh">${ed?.id ? 'Edit template' : 'New template'}</div>
        <label class="ts-field"><span>Name</span><input name="name" value="${esc(ed?.name || '')}" maxlength="120"></label>
        <label class="ts-field"><span>Category</span><input name="category" value="${esc(ed?.category || '')}" placeholder="Crashes, Works, Events…"></label>
        <label class="ts-field"><span>Description</span><input name="description" value="${esc(ed?.description || '')}" size="50"></label>
        <label class="ts-field"><span>Type</span><select name="type">${INCIDENT_TYPES.map(([k, l]) => `<option value="${k}" ${k === ed?.incident?.type ? 'selected' : ''}>${l}</option>`).join('')}</select></label>
        <label class="ts-field"><span>Duration</span><input type="number" name="duration" value="${(ed?.incident?.duration_s || 1800) / 60}" min="0"> min (0 = to the end)</label>
        <label class="ts-field"><span>Speed limit</span><input type="number" name="speed" value="${ed?.incident?.speed_ms ? Math.round(ed.incident.speed_ms * 3.6) : ''}" placeholder="km/h, speed restrictions"></label>
        <label class="ts-field"><span>Mode</span><input name="mode" value="${esc(ed?.incident?.mode || '')}" placeholder="dark, flashing, stuck_on…"></label>
        <label class="ts-field"><span>Value</span><input type="number" name="value" value="${ed?.incident?.value ?? ''}" step="0.05" placeholder="weather speed factor, fault value"></label>
        <button class="primary" type="button" data-act="tpl-save">${ed?.id ? 'Save' : 'Add to library'}</button> ${ed ? '<button type="button" data-act="tpl-new">New</button>' : ''}</form>` : '';
      const pick = this.pickMode?.purpose === 'template' ? `<div class="ts-callout"><b>${esc(this.pickMode.tpl.name)}</b> → <select class="tpl-scenario">${scs.map(s => `<option value="${s.id}">${esc(s.name)}</option>`).join('')}</select> at <input type="number" class="tpl-start" value="10" min="0" style="width:60px"> min after measurement start. <span class="ts-hint">${esc(PLACEMENT_HINT[this.pickMode.placement] || '')}</span> ${this.pickMode.placement === 'none' ? '<button class="primary" data-act="tpl-place">Add</button>' : ''} <button data-act="pick-cancel">Cancel</button></div>` : '';
      return `${pick}<p class="muted">Templates are shared by everyone in the organisation. Apply one to place it in a scenario; the scenario keeps its own copy.</p>
        <table class="ts-table wide"><tr><th>Template</th><th>Category</th><th>Type</th><th>Duration</th><th>By</th><th></th></tr>${rows}</table>${form}`;
    },
    async placeTemplate(where) {
      const pm = this.pickMode, f = s => this.$(s);
      const payload = { scenario_id: f('.tpl-scenario').value, template_id: pm.tpl.id, start_s: Number(f('.tpl-start').value) * 60, ...where };
      this.setPick(null);
      const r = await this.callOk('apply_incident_template', payload, `${pm.tpl.name} added to the scenario.`);
      if (r) this.loadDetail(true);
    },

    // ----- promotion packages (SCN-07, PRM-01..09) -----
    async loadPromotionWork() {
      const w = this.work;
      try {
        const [p, nets, tpls] = await Promise.all([this.api.call('list_promotions'), this.api.call('list_networks'), this.api.call('list_incident_templates')]);
        w.list = p.promotions; w.networks = nets.networks.filter(n => n.status === 'ready'); w.templates = tpls.templates.filter(t => !t.builtin);
        w.scenarios = w.scenarios || {};
        for (const n of w.networks) if (!w.scenarios[n.id]) w.scenarios[n.id] = (await this.api.call('list_scenarios', { network_id: n.id })).scenarios;
        w.error = null;
      } catch (e) { w.error = e.message; }
      this.renderWork();
      clearTimeout(this.promTimer);
      if ((w.list || []).some(p => p.state === 'exporting')) this.promTimer = setTimeout(() => this.work?.mode === 'promotion' && this.loadPromotionWork(), 2000);
    },
    promotionView() {
      const w = this.work;
      if (!this.can('admin')) return '<p class="warn">Promotion packages need the admin permission.</p>';
      if (w.error) return `<p class="warn">${esc(w.error)}</p>`;
      if (!w.list) return '<p class="muted">Loading…</p>';
      const tab = w.tab || 'export';
      const tabs = tabsHTML([['export', 'Export'], ['import', 'Import'], ['history', `History (${w.list.length})`]], tab, 'prom-tab');
      let body = '';
      if (tab === 'export') {
        body = `<p class="muted">Choose scenarios or networks; everything they need is added: network versions with their OpenStreetMap snapshot and edits, intersections and plans, demand files, parent scenarios, region profile and adapter registrations (without keys). Runs, results, audit logs and secrets are never exported.</p>
          ${w.networks.map(n => `<div class="ts-batch"><label><input type="checkbox" class="prom-net" value="${n.id}"> <b>${esc(n.name)}</b> (active version ${n.active_version})</label>
            <div style="padding-left:22px">${(w.scenarios[n.id] || []).map(s => `<label style="display:block"><input type="checkbox" class="prom-sc" value="${s.id}"> ${esc(s.name)} <span class="muted">rev ${s.revision}</span></label>`).join('')}</div></div>`).join('')}
          ${w.templates.length ? `<div class="ts-subh">Incident templates</div>${w.templates.map(t => `<label style="display:block"><input type="checkbox" class="prom-tpl" value="${esc(t.id)}"> ${esc(t.name)}</label>`).join('')}` : ''}
          <div class="ts-actions"><button class="primary" data-act="prom-export">Export package</button></div>`;
      } else if (tab === 'import') {
        const p = w.current, rep = p && w.report;
        body = `<p class="muted">Upload a package exported from another installation of this organisation. A dry run shows what would change; nothing changes until you apply. Applying is all or nothing and can be rolled back.</p>
          <div class="ts-inline"><label class="ts-link"><b>Choose package…</b> <input type="file" accept=".tspkg,application/gzip" data-change="prom-upload" hidden></label></div>
          ${p ? `<div class="ts-callout"><b>${esc(p.filename || 'package')}</b> from <b>${esc(p.installation)}</b>, checksum <code>${esc(p.checksum.slice(0, 16))}…</code></div>` : ''}
          ${rep ? `${rep.warnings.map(x => `<p class="warn">${esc(x)}</p>`).join('')}
            <p>${['new', 'changed', 'unchanged', 'conflict'].map(k => `${rep.counts[k] || 0} ${k}`).join(' · ')}</p>
            <table class="ts-table wide"><tr><th>Object</th><th>Kind</th><th>Result</th><th>Details</th></tr>${rep.items.map(it => `<tr><td>${esc(it.name)}</td><td>${esc(it.kind.replace(/_/g, ' '))}</td><td><b class="${it.status === 'conflict' ? 'warn' : it.status === 'unchanged' ? 'muted' : 'good'}">${esc(it.status)}</b></td><td>${esc(it.note || '')}${(it.diff || []).length ? `<ul class="ts-list">${it.diff.map(d => `<li>${esc(d)}</li>`).join('')}</ul>` : ''}</td></tr>`).join('')}</table>
            ${rep.missing_secrets.length ? `<div class="ts-callout warn"><b>Set after applying:</b><ul>${rep.missing_secrets.map(s => `<li>${esc(s.name)}: ${esc(s.what)}</li>`).join('')}</ul></div>` : ''}
            <div class="ts-actions">${rep.can_apply ? '' : '<label><input type="checkbox" class="prom-overwrite"> Overwrite the conflicting objects</label>'}
              <button class="primary" data-act="prom-apply" ${p.state === 'applied' ? 'disabled' : ''}>Apply package</button></div>` : ''}`;
      } else {
        body = `<table class="ts-table wide"><tr><th>When</th><th>Direction</th><th>State</th><th>From</th><th>Checksum</th><th>By</th><th></th></tr>${w.list.map(p => `<tr><td>${esc(new Date(p.applied_at || p.created_at).toLocaleString())}</td><td>${esc(p.direction)}</td><td>${esc(p.state.replace('_', ' '))}${p.error ? ` <span class="warn" title="${esc(p.error)}">!</span>` : ''}</td><td>${esc(p.installation)}</td><td><code>${esc((p.checksum || '').slice(0, 12))}</code></td><td>${esc(p.applied_by || p.created_by)}</td>
          <td>${p.direction === 'export' && p.state === 'exported' ? `<button data-act="prom-dl" data-id="${p.id}">Download</button>` : ''}${p.direction === 'import' && p.state === 'uploaded' ? `<button data-act="prom-review" data-id="${p.id}">Dry run…</button>` : ''}${p.state === 'applied' ? `<button data-act="prom-rollback" data-id="${p.id}">Roll back…</button>` : ''}</td></tr>`).join('') || '<tr><td colspan="7" class="muted">No packages yet.</td></tr>'}</table>`;
      }
      return tabs + `<div class="ts-tabpane">${body}</div>`;
    },
    async promotionDryRun(id) {
      const w = this.work;
      w.current = (w.list || []).find(p => p.id === id) || w.current;
      w.report = await this.callOk('promotion_dry_run', { id });
      w.tab = 'import'; this.renderWork();
    },

    // ----- copy signal definitions (INT-10) -----
    copyView() {
      const w = this.work, src = this.intersections.find(i => i.id === w.sourceId);
      const targets = this.intersections.filter(i => i.controllable && i.id !== w.sourceId);
      const res = w.result;
      return `<p>Copy the signal groups, stages, plans, schedule, transitions and intergreens of <b>${esc(src?.name || '')}</b> to other intersections. Movements are matched by approach direction and turn; review each copy before publishing.</p>
        <div class="ts-picklist">${targets.map(i => `<label><input type="checkbox" class="cp-t" value="${i.id}" ${(w.targets || []).includes(i.id) ? 'checked' : ''}> ${esc(i.name)}</label>`).join('')}</div>
        <div class="ts-inline"><label>Turn the source by <select class="cp-rot"><option value="0">auto (best match)</option><option value="90">90°</option><option value="180">180°</option><option value="270">270°</option></select></label>
          <button data-act="cp-preview">Preview</button> ${this.can('engineer') ? '<button class="primary" data-act="cp-apply">Copy to the draft</button>' : ''}</div>
        ${res ? res.results.map(r => `<div class="ts-batch"><div><b>${esc(r.name || r.target_id)}</b> ${r.applied ? '<span class="good">copied</span>' : ''} ${r.error ? `<span class="warn">${esc(r.error)}</span>` : ''} <span class="muted">${r.matched ?? 0} of ${(r.movements || []).length} movements matched${r.rotate_deg ? `, turned ${r.rotate_deg}°` : ''}</span></div>
          ${(r.warnings || []).map(x => `<p class="muted">${esc(x)}</p>`).join('')}${(r.problems || []).map(x => `<p class="warn">${esc(x)}</p>`).join('')}</div>`).join('') : ''}`;
    },

    // ----- OSM refresh (NET-07) -----
    refreshView() {
      const w = this.work, job = w.job, res = job?.result;
      return `<p>Download the area again from OpenStreetMap (or upload a newer extract), rebuild the network in the draft and re-apply your road edits. Intersections whose movements did not change keep their signal plans. Edits that no longer fit are reported here and in the health report.</p>
        <div class="ts-inline"><label><input type="radio" name="rf-src" value="overpass" checked> Download from OpenStreetMap</label>
          <label><input type="radio" name="rf-src" value="upload"> Upload an OSM file <input type="file" class="rf-file" accept=".osm,.xml,.gz"></label>
          ${this.can('engineer') ? '<button class="primary" data-act="rf-start">Refresh the draft</button>' : ''}</div>
        ${job ? `<ul class="ts-steps">${job.steps.map(s => `<li class="${s.state}"><span class="ts-step-i"></span>${esc(s.label)} <span class="muted">${esc(s.detail || '')}</span></li>`).join('')}</ul>${job.error ? `<p class="warn">${esc(job.error)}</p>` : ''}` : ''}
        ${res ? `<div class="ts-subh">Draft version ${res.version.number}: ${res.reapplied} edits re-applied, ${res.conflicts.length} could not be</div>
          ${res.conflicts.length ? `<ul class="ts-list">${res.conflicts.map(c => `<li class="warn">${esc(c)}</li>`).join('')}</ul>` : '<p class="good">No conflicts.</p>'}
          <div class="ts-subh">Changes from version ${res.version.base_number}</div><ul class="ts-list">${(res.diff || []).slice(0, 80).map(d => `<li>${esc(d)}</li>`).join('') || '<li class="muted">None</li>'}</ul>
          <div class="ts-actions"><button data-act="open-network">Review in the network editor…</button></div>` : ''}`;
    },
    async startRefresh() {
      const w = this.work, src = this.$('[name=rf-src]:checked')?.value || 'overpass';
      let payload = { network_id: this.network.id, source: src };
      if (src === 'upload') {
        const file = this.$('.rf-file')?.files?.[0];
        if (!file) { this.flash('Choose an OSM file first.', true); return; }
        const res = await this.api.rest(`/api/v1/uploads?filename=${encodeURIComponent(file.name)}`, { method: 'POST', body: file }).catch(e => { this.flash(e.message, true); return null; });
        if (!res) return;
        payload.upload_id = (await res.json()).id;
      }
      const job = await this.callOk('refresh_network', payload, 'Refreshing from OpenStreetMap…');
      if (!job) return;
      const poll = async () => {
        try { w.job = await this.api.call('get_job', { id: job.id }); } catch { setTimeout(poll, 3000); return; }
        this.renderWork();
        if (['running', 'queued'].includes(w.job.state)) setTimeout(poll, 1500);
        else if (w.job.state === 'completed') { await this.loadDetail(true); await this.loadGeometry(false); this.flash('The draft was rebuilt from the new snapshot.'); this.renderWork(); }
      };
      poll();
    },

    // ----- dispatch -----
    onClickP3(act, b) {
      const w = this.work, id = b.dataset.id;
      switch (act) {
        case 'open-corridor': this.openWork('corridor', { canDock: true, dock: true, title: this.p3Title.corridor }); return true;
        case 'open-optimizer': this.openWork('optimizer', { title: this.p3Title.optimizer }); return true;
        case 'open-od': this.openWork('od', { canDock: true, dock: true, title: this.p3Title.od, scenarioId: id }); return true;
        case 'open-templates': this.openWork('templates', { canDock: true, title: this.p3Title.templates }); return true;
        case 'open-promotion': this.openWork('promotion', { title: this.p3Title.promotion }); return true;
        case 'open-refresh': this.openWork('refresh', { title: this.p3Title.refresh }); return true;
        case 'open-copy': this.openWork('copy', { title: this.p3Title.copy, sourceId: id }); return true;
        case 'open-compare-batch': this.openWork('compare', { batchId: id, canDock: true }); return true;
        case 'run-report': this.download(`/api/v1/runs/${id}/report.pdf`, `run-${id.slice(-8)}.pdf`); return true;
        case 'cmp-report': {
          const r = w?.result;
          const q = w.batchId ? `batch_id=${encodeURIComponent(w.batchId)}` : `run_ids=${encodeURIComponent((w.runIds || []).join(','))}`;
          if (r) this.download(`/api/v1/comparisons/report.pdf?${q}&baseline=${encodeURIComponent(r.baseline)}`, 'comparison.pdf');
          return true;
        }
        case 'run-save-state': this.callOk('save_state', { run_id: id }, 'State saved; fork from it in the run panel.').then(() => this.loadDetail(true)); return true;
        case 'run-fork': {
          this.ask('Fork from this state. Controller for the new run (fixed_time, actuated, max_pressure, ds_split, cyclic_optimizer, an adapter ID), or empty to keep the original control:', '').then(ctl => ctl !== null && this.callOk('fork_run', { run_id: id, state_id: b.dataset.state, control: ctl.trim() ? { default: ctl.trim() } : null, speed: this.pendingSpeed ?? 1 }, 'Forked run started.')
            .then(r => { if (r) { this.events = []; this.watchRun(r.id); this.loadDetail(true); } }));
          return true;
        }
        // corridors
        case 'cor-tab': w.tab = id; this.loadCorridorWork(); return true;
        case 'gw-eval': case 'gw-opt': {
          w.speed = Number(this.$('.gw-speed')?.value) || 50;
          w.offsets = Object.fromEntries([...this.shadowRoot.querySelectorAll('.gw-off')].map(i => [i.dataset.id, Number(i.value)]));
          w.optimize = act === 'gw-opt'; w.preview = null;
          if (w.optimize) w.offsets = {};
          this.loadCorridorWork(); return true;
        }
        case 'gw-apply': {
          const offs = Object.fromEntries([...this.shadowRoot.querySelectorAll('.gw-off')].map(i => [i.dataset.id, Number(i.value)]));
          if (confirm('Write these offsets into the active plan of each corridor intersection in the draft network?')) this.callOk('apply_offsets', { network_id: this.network.id, offsets: offs }, 'Offsets written to the draft.').then(() => this.loadDetail(true));
          return true;
        }
        // optimizer
        case 'opt-start': {
          const f = b.closest('form'), v = n => f.querySelector(`[name=${n}]`).value;
          const nums = s => s.split(/[,\s]+/).filter(Boolean).map(Number).filter(Number.isFinite);
          w.cycles = v('cycles'); w.splits = v('splits'); w.offsetsText = v('offsets');
          const target = v('target');
          const payload = { scenario_id: v('scenario'), cycles: nums(v('cycles')), split_shifts: nums(v('splits')), offsets: nums(v('offsets')), seeds: parseSeeds(v('seeds')), measure: v('measure') };
          if (target.startsWith('cor:')) payload.corridor_id = target.slice(4);
          this.callOk('start_optimizer', payload, 'Optimizer queued.').then(r => { if (r) { w.batchId = r.id; this.loadOptimizerWork(); } });
          return true;
        }
        case 'opt-apply': if (confirm(`Write the plans of ${id} into the draft network?`)) this.callOk('apply_optimizer', { batch_id: w.batchId, variant: id }, 'Plans written to the draft network; review and publish them in the network editor.').then(() => this.loadDetail(true)); return true;
        // OD
        case 'od-tab': w.tab = id; this.renderWork(); return true;
        case 'od-all': w.showAll = !w.showAll; this.renderWork(); return true;
        case 'od-csv': this.download(`/api/v1/scenarios/${w.scenarioId}/od.csv`, 'od-matrix.csv'); return true;
        case 'od-save': {
          const cells = [...this.shadowRoot.querySelectorAll('.od-cell')].filter(i => i.dataset.dirty).map(i => ({ from: i.dataset.from, to: i.dataset.to, trips_per_hour: Number(i.value) || 0 }));
          if (!cells.length) { this.flash('Nothing changed.'); return true; }
          this.callOk('update_od', { scenario_id: w.scenarioId, revision: w.sc.revision, cells }, 'Matrix saved. Regenerate demand to use it.').then(r => r && this.loadODWork());
          return true;
        }
        case 'od-scale': { const pct = Number(this.$('.od-scale').value); this.callOk('update_od', { scenario_id: w.scenarioId, revision: w.sc.revision, scale: pct / 100 }, `Matrix scaled to ${pct}%.`).then(r => r && this.loadODWork()); return true; }
        case 'od-regen': {
          if (!confirm('Regenerate the scenario\'s demand from the OD matrix? This takes a minute or two and saves a new revision.')) return true;
          this.callOk('regenerate_demand', { scenario_id: w.scenarioId, revision: w.sc.revision, method: 'od', load_test: true }, 'Generating trips from the matrix…').then(job => job && this.watchWorkJob(job.id, async () => { await this.loadDetail(true); this.loadODWork(); }));
          return true;
        }
        case 'od-counts': this.callOk('import_counts', { scenario_id: w.scenarioId, revision: w.sc.revision, csv: this.$('.od-counts').value, replace: this.$('.od-replace').checked }).then(r => { if (r) { this.flash(`Imported ${r.imported} counts${r.problems?.length ? `; ${r.problems.length} lines skipped: ${r.problems.slice(0, 3).join(' ')}` : ''}.`, !!r.problems?.length); this.loadODWork(); } }); return true;
        case 'od-calibrate': this.callOk('calibrate_demand', { scenario_id: w.scenarioId, revision: w.sc.revision }, 'Calibrating routes to the counts…').then(job => job && this.watchWorkJob(job.id, async () => { await this.loadDetail(true); w.tab = 'calibration'; this.loadODWork(); })); return true;
        // templates
        case 'tpl-new': w.editing = null; this.renderWork(); return true;
        case 'tpl-edit': w.editing = deepCopy(w.list.find(t => t.id === id)); this.renderWork(); return true;
        case 'tpl-del': if (confirm('Delete this template? Scenarios that used it keep their incidents.')) this.callOk('delete_incident_template', { id }, 'Template deleted.').then(() => this.loadTemplatesWork()); return true;
        case 'tpl-save': {
          const f = b.closest('form'), v = n => f.querySelector(`[name=${n}]`).value;
          const inc = { type: v('type'), duration_s: Number(v('duration')) * 60 };
          if (v('speed')) inc.speed_ms = Number(v('speed')) / 3.6;
          if (v('mode')) inc.mode = v('mode');
          if (v('value') !== '') inc.value = Number(v('value'));
          const t = { ...(w.editing || {}), name: v('name'), category: v('category'), description: v('description'), incident: inc };
          delete t.placement;
          this.callOk('save_incident_template', { template: t, revision: w.editing?.revision || 0 }, 'Template saved.').then(r => { if (r) { w.editing = null; this.loadTemplatesWork(); } });
          return true;
        }
        case 'tpl-apply': { const t = w.list.find(x => x.id === id); this.setPick({ purpose: 'template', tpl: t, placement: t.placement, target: t.placement === 'lanes' || t.placement === 'edges' ? 'edge' : t.placement }); this.renderWork(); return true; }
        case 'tpl-place': this.placeTemplate({}); return true;
        case 'sc-tpl-add': {
          const tid = this.$('.sc-tpl')?.value, t = (w.templates || []).find(x => x.id === tid);
          if (!t) return true;
          this.setPick({ purpose: 'scenario-incident', type: t.incident.type, target: { lanes: 'edge', edges: 'edge', intersection: 'intersection', detector: 'detector' }[t.placement] || 'edge', hint: PLACEMENT_HINT[t.placement], inc: { ...deepCopy(t.incident), name: t.name, start_s: 0 } });
          if (t.placement === 'none') { (w.edit.incidents = w.edit.incidents || []).push({ ...deepCopy(t.incident), name: t.name, start_s: 0 }); this.setPick(null); }
          this.renderWork(); return true;
        }
        case 'sc-tpl-save': {
          const inc = w.edit.incidents[Number(b.dataset.index)];
          this.ask('Template name', inc.name || '').then(name => name && this.callOk('save_incident_template', { template: { name, incident: inc } }, 'Saved to the template library.'));
          return true;
        }
        // promotion
        case 'prom-tab': w.tab = id; this.renderWork(); return true;
        case 'prom-export': {
          const vals = cls => [...this.shadowRoot.querySelectorAll(cls + ':checked')].map(i => i.value);
          const sel = { network_ids: vals('.prom-net'), scenario_ids: vals('.prom-sc'), template_ids: vals('.prom-tpl') };
          if (!sel.network_ids.length && !sel.scenario_ids.length && !sel.template_ids.length) { this.flash('Choose what to export.', true); return true; }
          this.callOk('export_package', sel, 'Exporting… the package appears under History.').then(r => { if (r) { w.tab = 'history'; this.loadPromotionWork(); } });
          return true;
        }
        case 'prom-dl': { const p = w.list.find(x => x.id === id); this.download(`/api/v1/packages/${id}`, p?.filename || 'package.tspkg'); return true; }
        case 'prom-review': this.promotionDryRun(id); return true;
        case 'prom-apply': {
          const p = w.current, over = !!this.$('.prom-overwrite')?.checked;
          if (!confirm(`Apply the package from ${p.installation} (checksum ${p.checksum.slice(0, 12)}…)? It is applied all or nothing and can be rolled back.`)) return true;
          this.callOk('apply_promotion', { id: p.id, overwrite_conflicts: over }, 'Applying…').then(r => {
            if (!r) return;
            const poll = async () => {
              const job = await this.api.call('get_job', { id: r.job.id }).catch(() => null);
              if (job && ['running', 'queued'].includes(job.state)) { setTimeout(poll, 1500); return; }
              if (job?.state === 'completed') this.flash('Package applied.'); else this.flash(job?.error || 'The package was not applied.', true);
              w.tab = 'history'; w.report = null; this.loadPromotionWork(); this.refreshNetworks();
            };
            poll();
          });
          return true;
        }
        case 'prom-rollback': if (confirm('Roll back this promotion? Objects it created are removed and changed ones get their previous content back as new revisions.')) this.callOk('rollback_promotion', { id }, 'Promotion rolled back.').then(() => { this.loadPromotionWork(); this.refreshNetworks(); }); return true;
        // copy
        case 'cp-preview': case 'cp-apply': {
          const targets = [...this.shadowRoot.querySelectorAll('.cp-t:checked')].map(i => i.value);
          if (!targets.length) { this.flash('Choose the intersections to copy to.', true); return true; }
          w.targets = targets;
          const apply = act === 'cp-apply';
          if (apply && !confirm(`Copy the definitions to ${targets.length} intersection(s) in the draft network?`)) return true;
          this.callOk('copy_intersection', { network_id: this.network.id, source_id: w.sourceId, target_ids: targets, rotate_deg: Number(this.$('.cp-rot').value), apply }, apply ? 'Copied to the draft.' : '')
            .then(r => { if (r) { w.result = r; this.renderWork(); if (apply) this.loadDetail(true); } });
          return true;
        }
        case 'rf-start': this.startRefresh(); return true;
      }
      return false;
    },
    onChangeP3(t) {
      const w = this.work, ch = t.dataset.change;
      if (!w || !ch) { if (t.classList?.contains('od-cell')) t.dataset.dirty = '1'; return false; }
      switch (ch) {
        case 'cor-id': w.corridorId = t.value; w.offsets = {}; w.gw = null; w.ts = null; this.loadCorridorWork(); return true;
        case 'cor-run': w.runId = t.value; this.loadCorridorWork(); return true;
        case 'ts-window': w.tsWindow = Number(t.value); w.tsFrom = undefined; this.renderWork(); return true;
        case 'ts-from': w.tsFrom = Number(t.value); this.renderWork(); return true;
        case 'pcd-approach': w.approach = t.value; this.loadCorridorWork(); return true;
        case 'od-scenario': w.scenarioId = t.value; w.od = null; this.loadODWork(); return true;
        case 'od-run': w.runId = t.value; this.loadODWork(); return true;
        case 'od-lines': w.lineCount = Number(t.value); this.showDesireLines(); return true;
        case 'od-focus': w.focusZone = t.value; this.showDesireLines(); return true;
        case 'od-upload': {
          const file = t.files?.[0];
          if (file) file.text().then(csv => this.callOk('update_od', { scenario_id: w.scenarioId, revision: w.sc.revision, csv, replace_all: confirm('Replace the whole matrix with the file? (Cancel: update only the pairs in the file.)') }, 'Matrix uploaded.')).then(r => r && this.loadODWork());
          return true;
        }
        case 'prom-upload': {
          const file = t.files?.[0];
          if (!file) return true;
          this.api.rest(`/api/v1/packages?filename=${encodeURIComponent(file.name)}`, { method: 'POST', body: file })
            .then(r => r.json()).then(async rec => { w.current = rec; await this.loadPromotionWork(); await this.promotionDryRun(rec.id); })
            .catch(e => this.flash(e.message, true));
          return true;
        }
      }
      return false;
    },
  };
  Object.assign(P2.workLoaders, {
    async corridor() { await this.loadCorridorWork(); },
    async optimizer() { await this.loadOptimizerWork(); },
    async od() { await this.loadODWork(); },
    async templates() { await this.loadTemplatesWork(); },
    async promotion() { await this.loadPromotionWork(); },
  });
  Object.assign(P2.workViews, {
    corridor() { return this.corridorView(); },
    optimizer() { return this.optimizerView(); },
    od() { return this.odView(); },
    templates() { return this.templatesView(); },
    promotion() { return this.promotionView(); },
    copy() { return this.copyView(); },
    refresh() { return this.refreshView(); },
  });
  Object.assign(TrafficStudio.prototype, P3);

  const STYLE = `
  :host{--ts-muted:color-mix(in srgb,var(--content-text,#0f172a) 78%,transparent);display:block;height:100%;min-height:480px;color:var(--content-text,#0f172a);font-family:var(--widget-font-family,system-ui,sans-serif);font-size:13px;outline:none}
  *{box-sizing:border-box}
  button{font:inherit;color:inherit;background:var(--input-bg,#fff);border:1px solid var(--border-color,#cbd5e1);border-radius:4px;padding:3px 9px;cursor:pointer}
  button:hover:not(:disabled){background:var(--sidebar-hover,#e2e8f0)} button:disabled{opacity:.45;cursor:default}
  button.primary{background:var(--accent-color,#2563eb);color:var(--accent-text,#fff);border-color:transparent}
  button.on{outline:2px solid var(--accent-color,#2563eb)}
  input,select{font:inherit;color:inherit;background:var(--input-bg,#fff);border:1px solid var(--border-color,#cbd5e1);border-radius:4px;padding:3px 6px}
  /* The option list is a separate popup with nothing behind it, so it needs an
     opaque colour; XACT's --input-bg is nearly transparent. */
  option{background:var(--widget-bg,#fff);color:var(--content-text,#0f172a)}
  input::placeholder{color:var(--content-text,#0f172a);opacity:.5}
  code{font-size:12px} .muted{color:var(--ts-muted)} .warn{color:var(--error-color,#b91c1c)}
  .ts-root{display:grid;grid-template-rows:auto 1fr auto auto;height:100%;background:var(--widget-bg,#fff);position:relative}
  .ts-menubar{display:flex;align-items:center;gap:2px;padding:2px 6px;background:var(--widget-header-bg,#f1f5f9);color:var(--widget-header-text,inherit);border-bottom:1px solid var(--border-color,#cbd5e1)}
  .ts-menu{position:relative} .ts-mtitle{border:0;background:transparent;padding:4px 10px}
  .ts-mdrop{display:none;position:absolute;left:0;top:100%;z-index:2000;min-width:240px;background:var(--widget-bg,#fff);border:1px solid var(--border-color,#cbd5e1);border-radius:6px;box-shadow:0 8px 24px rgba(0,0,0,.18);padding:4px}
  .ts-menu:hover .ts-mdrop,.ts-menu:focus-within .ts-mdrop{display:block}
  .ts-mi{display:flex;justify-content:space-between;width:100%;border:0;background:transparent;text-align:left;padding:6px 10px}
  .ts-mi kbd{font:11px monospace;color:var(--ts-muted)} .ts-mempty{display:block;padding:6px 10px;color:var(--ts-muted)}
  .ts-mspacer,.ts-spacer{flex:1} .ts-brand{font-weight:600;opacity:.7;padding-right:6px}
  .ts-svc{display:inline-flex;align-items:center;gap:6px;font-size:12px;margin-right:12px;padding:2px 8px;border-radius:10px;border:1px solid var(--border-color,#cbd5e1);cursor:help}
  .ts-svc-dot{width:9px;height:9px;border-radius:50%;background:#94a3b8}
  .ts-svc.ok .ts-svc-dot{background:#22c55e} .ts-svc.degraded .ts-svc-dot{background:#f59e0b}
  .ts-svc.down .ts-svc-dot{background:#dc2626;animation:pulse 1s infinite} .ts-svc.down{color:var(--error-color,#b91c1c)}
  .ts-main{display:grid;grid-template-columns:230px 1fr 300px;min-height:0}
  .ts-left,.ts-right{overflow:auto;border-right:1px solid var(--border-color,#cbd5e1);padding:8px}
  .ts-right{border-right:0;border-left:1px solid var(--border-color,#cbd5e1)}
  .ts-panelh{font-weight:600;font-size:14px;margin:2px 0 8px;display:flex;justify-content:space-between;align-items:center}
  .ts-icon{padding:0 7px}
  ul{list-style:none;margin:0;padding:0} .ts-nets>li{margin-bottom:4px}
  .ts-net{width:100%;text-align:left;border:0;background:transparent;padding:5px 6px;font-weight:500}
  .ts-nets>li.open>.ts-net{background:var(--sidebar-hover,#e2e8f0)}
  .ts-sub{padding:2px 0 6px 10px} .ts-subh{font-size:11px;text-transform:uppercase;letter-spacing:.04em;color:var(--ts-muted);margin:8px 0 3px}
  .ts-sub li.sel .ts-link{font-weight:600;text-decoration:underline}
  .ts-run{display:flex;align-items:center;gap:4px} .ts-run .ts-link{flex:1;min-width:0}
  .ts-del{border:0;background:transparent;padding:2px 4px;line-height:0;color:var(--ts-muted);opacity:.7}
  .ts-del:hover:not(:disabled){opacity:1;color:var(--error-color,#b91c1c);background:transparent}
  .ts-del svg{width:14px;height:14px}
  .ts-link{border:0;background:transparent;padding:2px 0;text-align:left;color:var(--accent-color,#2563eb)}
  .ts-badge{font-size:10px;border-radius:8px;padding:1px 6px;background:#fde68a;color:#78350f;margin-left:4px} .ts-badge.failed{background:#fecaca;color:#7f1d1d}
  .ts-empty{padding:6px}
  .ts-layers{margin-top:14px} .ts-layers label{display:block;padding:2px 0}
  .ts-legend{margin-top:6px;font-size:11px;color:var(--ts-muted)} .ts-legend span{display:inline-block;width:14px;height:4px;background:var(--c);margin:0 3px 2px 6px;vertical-align:middle}
  .ts-center{display:grid;grid-template-rows:auto 1fr;min-height:0}
  .ts-toolbar{display:flex;align-items:center;gap:6px;padding:5px 8px;border-bottom:1px solid var(--border-color,#cbd5e1);flex-wrap:wrap;min-height:38px}
  .ts-toolbar select[name=ts-scenario]{max-width:260px} .ts-speed{display:flex;gap:4px;align-items:center}
  .ts-area-readout{font-weight:600;margin-left:auto}
  .ts-map{position:relative;min-height:0;background:#dfe7ef} .ts-map.drawing{cursor:crosshair}
  .ts-zoom{position:absolute;bottom:8px;right:8px;z-index:1000;padding:2px 7px;border-radius:10px;background:rgba(20,20,20,.75);border:1px solid var(--border-color,#cbd5e1);color:#e0e0e0;font-size:11px;font-variant-numeric:tabular-nums;pointer-events:none}
  .ts-handle{background:#fff;border:2px solid #2563eb;border-radius:2px;cursor:move;box-shadow:0 1px 3px rgba(0,0,0,.4)}
  .ts-live{position:absolute;inset:0;pointer-events:none;z-index:450;transition:opacity .1s}
  .ts-kv{display:grid;grid-template-columns:auto minmax(0,1fr);gap:3px 10px;margin:0 0 8px} .ts-kv dt{color:var(--content-text,#0f172a);font-weight:500;opacity:.85} .ts-kv dd{margin:0;min-width:0;overflow-wrap:anywhere}
  .ts-table{width:100%;border-collapse:collapse;font-size:12px} .ts-table th,.ts-table td{text-align:left;padding:2px 4px;border-bottom:1px solid var(--border-color,#e2e8f0)}
  .ts-list li{padding:1px 0;font-size:12px;word-break:break-all}
  .ts-aspects span{display:inline-block;width:9px;height:14px;margin-right:2px;border-radius:2px}
  .ts-field{display:flex;align-items:center;gap:6px;margin:4px 0} .ts-field>span{min-width:150px;color:var(--content-text,#0f172a);font-weight:500} .ts-field input[type=number]{width:80px}
  .ts-import .ts-field input[name=ts-net-name]{width:320px}
  .ts-bottom{height:190px;border-top:1px solid var(--border-color,#cbd5e1);display:grid;grid-template-rows:auto 1fr;min-height:0}
  .ts-tabs{display:flex;gap:2px;padding:4px 6px 0;border-bottom:1px solid var(--border-color,#cbd5e1)} .ts-tabs button{border-bottom:0;border-radius:4px 4px 0 0}
  .ts-tabs button.on{outline:0;background:var(--widget-header-bg,#f1f5f9);font-weight:600}
  .ts-tabbody{overflow:auto;padding:6px 10px}
  .ts-events li{padding:1px 0;font-size:12px} .ts-events .t{font-family:monospace;margin-right:8px;color:var(--ts-muted)}
  .ts-events .k{display:inline-block;min-width:80px;font-weight:600} .ts-events .k.failed{color:var(--error-color,#b91c1c)}
  .ts-steps li{padding:2px 0;display:flex;gap:6px;align-items:center} .ts-step-i{width:10px;height:10px;border-radius:50%;background:#cbd5e1;flex:none}
  .ts-steps li.done .ts-step-i{background:#22c55e} .ts-steps li.running .ts-step-i{background:#3b82f6;animation:pulse 1s infinite} .ts-steps li.failed .ts-step-i{background:#dc2626}
  @keyframes pulse{50%{opacity:.3}}
  pre{white-space:pre-wrap;font-size:11px;max-height:160px;overflow:auto;background:var(--widget-header-bg,#f1f5f9);padding:6px}
  .ts-health li{padding:2px 0;font-size:12px} .ts-health .sev{display:inline-block;min-width:58px;font-weight:600} .ts-health li.warning .sev{color:#b45309} .ts-health li.error .sev{color:var(--error-color,#b91c1c)}
  .ts-status{display:flex;gap:14px;align-items:center;padding:4px 10px;border-top:1px solid var(--border-color,#cbd5e1);background:var(--widget-header-bg,#f1f5f9);font-size:12px;white-space:nowrap;overflow:hidden}
  .ts-clock{font-family:monospace;font-size:14px;font-weight:600}
  .ts-conn.live{color:#16a34a} .ts-conn.reconnecting,.ts-conn.connecting{color:#d97706} .ts-conn.error{color:var(--error-color,#b91c1c)}
  .ts-dot{display:inline-block;width:8px;height:8px;border-radius:50%;margin-right:5px;background:#94a3b8} .ts-dot.running{background:#22c55e} .ts-dot.paused{background:#f59e0b} .ts-dot.failed,.ts-dot.interrupted{background:#dc2626} .ts-dot.completed{background:#3b82f6}
  .ts-msg{position:absolute;left:50%;transform:translateX(-50%);bottom:40px;z-index:3000;max-width:70%;padding:0;border-radius:6px;font-size:13px}
  .ts-msg:not(:empty){padding:8px 14px;background:#0f172a;color:#fff;box-shadow:0 6px 20px rgba(0,0,0,.25)} .ts-msg.err:not(:empty){background:var(--error-color,#b91c1c)}
  .ts-attr{font-size:11px;color:var(--ts-muted)}
  @media (max-width:1100px){.ts-main{grid-template-columns:190px 1fr 250px}}
  .ts-main{position:relative}
  .ts-work{position:absolute;left:230px;right:0;top:0;bottom:0;z-index:1500;background:var(--widget-bg,#fff);border-left:1px solid var(--border-color,#cbd5e1);display:flex;flex-direction:column;box-shadow:-6px 0 18px rgba(0,0,0,.12)}
  .ts-work[hidden],.ts-ctx[hidden]{display:none}
  .ts-work.dock{left:auto;width:min(560px,55%)}
  .ts-workh{display:flex;align-items:center;gap:6px;padding:6px 10px;border-bottom:1px solid var(--border-color,#cbd5e1);background:var(--widget-header-bg,#f1f5f9)} .ts-workh b{flex:1}
  .ts-workb{overflow:auto;padding:10px 12px;flex:1}
  .ts-workb .ts-table th{position:sticky;top:-10px;z-index:1;background:var(--widget-bg,#fff)}
  .ts-table.wide{width:100%} .ts-table td,.ts-table th{padding:3px 6px;vertical-align:top} .ts-table tr.sel{background:color-mix(in srgb,var(--accent-color,#2563eb) 12%,transparent)}
  .ts-click{cursor:pointer} .ts-click:hover{background:var(--sidebar-hover,#e2e8f0)}
  .ts-inline{display:flex;flex-wrap:wrap;align-items:center;gap:6px;margin:6px 0}
  .ts-cols{display:grid;grid-template-columns:1fr 1fr;gap:14px} .ts-iecols{display:grid;grid-template-columns:minmax(220px,34%) 1fr;gap:12px}
  .ts-work.dock .ts-cols,.ts-work.dock .ts-iecols{grid-template-columns:1fr}
  .ts-chart{width:100%;height:auto;max-height:220px;background:color-mix(in srgb,var(--content-text,#0f172a) 3%,transparent);border-radius:4px}
  .ts-chart text{font-size:10px;fill:var(--ts-muted)} .ts-chart .g{stroke:color-mix(in srgb,var(--content-text,#0f172a) 12%,transparent)} .ts-chart .m{stroke:#64748b;stroke-dasharray:4 3}
  .ts-legend2{display:flex;gap:12px;flex-wrap:wrap;font-size:12px} .ts-legend2 i,.ts-sw{display:inline-block;width:10px;height:10px;border-radius:2px;margin-right:4px;vertical-align:middle}
  .ts-callout{border:1px solid var(--border-color,#cbd5e1);border-radius:6px;padding:8px;margin:8px 0;background:color-mix(in srgb,var(--accent-color,#2563eb) 6%,transparent)} .ts-callout.warn{background:color-mix(in srgb,#dc2626 7%,transparent)}
  .ts-key{user-select:all;font-size:12px;white-space:pre-wrap;word-break:break-all}
  .ts-batch{border:1px solid var(--border-color,#cbd5e1);border-radius:6px;padding:6px 8px;margin:6px 0} .ts-batch>div:first-child{display:flex;align-items:center;gap:6px;flex-wrap:wrap}
  .ts-progress{height:6px;background:color-mix(in srgb,var(--content-text,#0f172a) 10%,transparent);border-radius:3px;margin:5px 0;overflow:hidden} .ts-progress i{display:block;height:100%;background:var(--accent-color,#2563eb)}
  .ts-picklist{max-height:180px;overflow:auto;display:flex;flex-direction:column;gap:2px;margin:4px 0}
  .ts-wtabs{margin-bottom:8px} .ts-tabpane{min-height:120px}
  .ts-inh{font-size:11px;padding:0 6px;border-radius:8px;background:color-mix(in srgb,#64748b 18%,transparent)} .ts-ovr{font-size:11px;padding:0 6px;border-radius:8px;background:color-mix(in srgb,#d97706 25%,transparent)}
  .ts-chip{display:inline-flex;align-items:center;gap:2px;margin:1px 4px 1px 0;font-size:12px;white-space:nowrap}
  .ts-schem{width:100%;max-height:340px;background:color-mix(in srgb,var(--content-text,#0f172a) 3%,transparent);border-radius:6px} .ts-mv{cursor:pointer} .ts-mv:hover{stroke-width:6} .ts-mvl{font-size:8px;fill:var(--ts-muted)}
  .ts-timing{width:100%;height:24px;margin:4px 0} .ts-timing text{font-size:10px}
  .ts-plan{border:1px solid var(--border-color,#cbd5e1);border-radius:6px;padding:6px;margin:6px 0}
  .ts-hint{background:#fef3c7;color:#78350f;padding:2px 8px;border-radius:10px;font-size:12px}
  .ts-map.picking{cursor:crosshair}
  .ts-ask{position:absolute;inset:0;z-index:3000;background:rgba(15,23,42,.35);display:flex;align-items:center;justify-content:center}
  .ts-ask form{background:var(--widget-bg,#fff);border:1px solid var(--border-color,#cbd5e1);border-radius:8px;box-shadow:0 12px 32px rgba(0,0,0,.25);padding:14px 16px;width:min(420px,90%)}
  .ts-ask p{margin:0 0 8px} .ts-ask input{width:100%;box-sizing:border-box} .ts-ask .ts-actions{display:flex;justify-content:flex-end;gap:6px;margin-top:10px}
  .ts-ctx{position:absolute;z-index:1200;background:var(--widget-bg,#fff);border:1px solid var(--border-color,#cbd5e1);border-radius:6px;box-shadow:0 8px 24px rgba(0,0,0,.2);padding:4px;width:220px;max-height:360px;overflow:auto}
  .ts-ctx .ts-mi{width:100%;text-align:left}
  .ts-sigline{width:100%;height:auto;border:1px solid var(--border-color,#cbd5e1);border-radius:4px;margin-top:6px}
  .ts-ctl{padding:0 6px;border-radius:8px;background:color-mix(in srgb,#16a34a 18%,transparent)} .ts-ctl.fallback,.ts-ctl.error{background:color-mix(in srgb,#dc2626 25%,transparent)}
  .los{display:inline-block;width:18px;text-align:center;border-radius:3px;color:#fff} .los-A,.los-B{background:#16a34a} .los-C{background:#65a30d} .los-D{background:#d97706} .los-E{background:#ea580c} .los-F{background:#dc2626}
  .good{color:#15803d} .ts-actions{display:flex;flex-wrap:wrap;gap:6px;align-items:center;margin:8px 0}
  textarea{font:inherit;color:inherit;background:var(--input-bg,#fff);border:1px solid var(--border-color,#cbd5e1);border-radius:4px;width:100%}
  @media (max-width:1100px){.ts-work{left:190px}}
  `;

  // fullscreen: dashboards let viewers expand the Studio to full screen by default.
  window.XACT.registerWidget({ type: 'traffic-studio', name: 'Traffic Studio', icon: '🚦', defaultW: 24, defaultH: 22, minW: 10, minH: 12, fullscreen: true }, TrafficStudio);
})();
