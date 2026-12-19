/* Catalogd dashboard - dependency-free single page app. */
(function () {
  'use strict';

  // ---------------------------------------------------------------------------
  // Icons (static SVG path data)
  // ---------------------------------------------------------------------------
  const ICONS = {
    overview: '<rect x="3" y="3" width="7" height="9" rx="1.5"/><rect x="14" y="3" width="7" height="5" rx="1.5"/><rect x="14" y="12" width="7" height="9" rx="1.5"/><rect x="3" y="16" width="7" height="5" rx="1.5"/>',
    table: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 10h18M3 15h18M9 4v16"/>',
    search: '<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>',
    lineage: '<circle cx="6" cy="6" r="2.5"/><circle cx="6" cy="18" r="2.5"/><circle cx="18" cy="12" r="2.5"/><path d="M8.5 6h3a3 3 0 0 1 3 3v0M8.5 18h3a3 3 0 0 0 3-3v0M15.5 12h0"/>',
    shield: '<path d="M12 3 4.5 6v6c0 4.5 3 7.5 7.5 9 4.5-1.5 7.5-4.5 7.5-9V6L12 3Z"/><path d="m9 12 2 2 4-4"/>',
    lock: '<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>',
    audit: '<path d="M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01"/>',
    code: '<path d="m8 16-4-4 4-4M16 8l4 4-4 4M13.5 5l-3 14"/>',
    grid: '<rect x="3" y="3" width="8" height="8" rx="2"/><rect x="13" y="3" width="8" height="8" rx="2"/><rect x="3" y="13" width="8" height="8" rx="2"/><rect x="13" y="13" width="8" height="8" rx="2"/>',
    layers: '<path d="m12 3 9 5-9 5-9-5 9-5ZM3 13l9 5 9-5M3 17l9 5 9-5"/>',
    alert: '<path d="M12 9v4M12 17h.01"/><path d="M10.3 4.2 2.8 17.5A1.8 1.8 0 0 0 4.4 20h15.2a1.8 1.8 0 0 0 1.6-2.5L13.7 4.2a2 2 0 0 0-3.4 0Z"/>',
    users: '<circle cx="9" cy="8" r="3.2"/><path d="M2.8 20a6.2 6.2 0 0 1 12.4 0"/><path d="M16 5.2a3.2 3.2 0 0 1 0 5.6M17.5 14.5A6.2 6.2 0 0 1 21.2 20"/>',
    check: '<path d="m5 12 5 5 9-10"/>',
    x: '<path d="M6 6l12 12M18 6 6 18"/>',
    arrow: '<path d="M5 12h14M13 6l6 6-6 6"/>',
    external: '<path d="M14 4h6v6M20 4l-9 9M18 14v4a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4"/>',
    refresh: '<path d="M20 11a8 8 0 0 0-14.9-3M4 4v4h4M4 13a8 8 0 0 0 14.9 3M20 20v-4h-4"/>',
    edit: '<path d="M4 20h4L19 9l-4-4L4 16v4ZM13.5 6.5l4 4"/>',
    copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/>',
    bolt: '<path d="M13 2 4 14h6l-1 8 9-12h-6l1-8Z"/>',
    plus: '<path d="M12 5v14M5 12h14"/>',
    chevron: '<path d="m9 6 6 6-6 6"/>',
    key: '<circle cx="8" cy="15" r="4"/><path d="m11 12 9-9M17 6l3 3M14 9l2 2"/>',
    doc: '<path d="M6 3h8l4 4v14H6V3Z"/><path d="M14 3v4h4M9 12h6M9 16h6"/>',
  };

  const TYPE_COLORS = { table: '#4f46e5', dashboard: '#7c3aed', model: '#d97706', agent: '#0d9488', skill: '#0891b2', dataset: '#059669', file: '#64748b' };
  const HEALTH_COLORS = { healthy: '#059669', failing: '#dc2626', pending: '#d97706', unknown: '#94a3b8' };
  const ASSET_TYPES = ['table', 'file', 'dataset', 'dashboard', 'model', 'agent', 'skill'];
  const HEALTHS = ['healthy', 'failing', 'pending', 'unknown'];
  const CHECK_KINDS = ['not_null', 'unique', 'row_count', 'freshness', 'accepted_values', 'expression', 'custom'];
  const ROLES = ['admin', 'editor', 'viewer'];

  // ---------------------------------------------------------------------------
  // State + tiny DOM helpers
  // ---------------------------------------------------------------------------
  const state = { token: localStorage.getItem('catalogd_token') || '', me: null, namespaces: null };
  const app = document.getElementById('app');
  const toastRoot = document.getElementById('toasts');
  const modalRoot = document.getElementById('modal-root');
  const SVGNS = 'http://www.w3.org/2000/svg';

  function append(el, kids) {
    for (const k of kids.flat(Infinity)) {
      if (k === null || k === undefined || k === false || k === true) continue;
      el.append(k instanceof Node ? k : document.createTextNode(String(k)));
    }
  }
  function h(tag, attrs, ...kids) {
    const el = document.createElement(tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        if (v === null || v === undefined || v === false) continue;
        if (k === 'class') el.className = v;
        else if (k === 'dataset') Object.assign(el.dataset, v);
        else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
        else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2).toLowerCase(), v);
        else if (v === true) el.setAttribute(k, '');
        else el.setAttribute(k, v);
      }
    }
    append(el, kids);
    return el;
  }
  function sv(tag, attrs, ...kids) {
    const el = document.createElementNS(SVGNS, tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        if (v === null || v === undefined || v === false) continue;
        if (k === 'text') el.textContent = v;
        else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2).toLowerCase(), v);
        else el.setAttribute(k, v);
      }
    }
    append(el, kids);
    return el;
  }
  function icon(name, size) {
    const s = size || 16;
    const span = document.createElement('span');
    span.className = 'icon';
    span.style.display = 'inline-flex';
    span.innerHTML = '<svg viewBox="0 0 24 24" width="' + s + '" height="' + s + '" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + (ICONS[name] || '') + '</svg>';
    return span;
  }

  // ---------------------------------------------------------------------------
  // API
  // ---------------------------------------------------------------------------
  class ApiError extends Error {
    constructor(status, code, message) { super(message); this.status = status; this.code = code; }
  }
  async function api(path, opts) {
    opts = opts || {};
    const headers = Object.assign({ Accept: 'application/json' }, opts.headers || {});
    if (state.token) headers.Authorization = 'Bearer ' + state.token;
    let body = opts.body;
    if (body !== undefined && body !== null && typeof body !== 'string') {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(body);
    }
    let res;
    try {
      res = await fetch(path, { method: opts.method || 'GET', headers, body });
    } catch (e) {
      throw new ApiError(0, 'network', 'Cannot reach the Catalogd server. Is it running?');
    }
    if (res.status === 401 && !opts.noAuthRedirect) {
      logout();
      throw new ApiError(401, 'unauthorized', 'Your session expired. Sign in again.');
    }
    if (opts.raw) return res;
    const text = await res.text();
    let data = null;
    if (text) { try { data = JSON.parse(text); } catch (e) { data = null; } }
    if (!res.ok) {
      const err = data && data.error ? data.error : { code: 'error', message: res.statusText };
      throw new ApiError(res.status, err.code, err.message || 'Request failed');
    }
    return data;
  }

  // ---------------------------------------------------------------------------
  // Formatting
  // ---------------------------------------------------------------------------
  function esc(s) { return String(s === null || s === undefined ? '' : s); }
  function fmtNum(n) { return Number(n || 0).toLocaleString('en-US'); }
  function fmtDate(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '-';
    return d.toLocaleString('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: '2-digit', minute: '2-digit' });
  }
  function timeAgo(iso) {
    if (!iso) return '';
    const t = new Date(iso).getTime();
    if (isNaN(t)) return '';
    const s = Math.max(0, Math.round((Date.now() - t) / 1000));
    if (s < 60) return s + 's ago';
    const m = Math.round(s / 60);
    if (m < 60) return m + 'm ago';
    const h = Math.round(m / 60);
    if (h < 24) return h + 'h ago';
    const d = Math.round(h / 24);
    if (d < 30) return d + 'd ago';
    return fmtDate(iso).split(',')[0];
  }
  function truncate(s, n) {
    s = String(s || '');
    if (s.length <= n) return s;
    return s.slice(0, n - 1) + '…';
  }
  function plural(n, word) { return fmtNum(n) + ' ' + word + (n === 1 ? '' : 's'); }
  function initials(name) { return String(name || '?').slice(0, 2).toUpperCase(); }

  function healthBadge(health) {
    const hv = health || 'unknown';
    return h('span', { class: 'badge health-' + hv }, h('span', { class: 'dot' }), hv);
  }
  function typeBadge(type) {
    return h('span', { class: 'badge type-' + type }, type);
  }
  function statusBadge(status) {
    const map = { pass: 'green', warn: 'amber', fail: 'red', error: 'red' };
    const label = status ? status : 'not run';
    return h('span', { class: 'badge badge-' + (map[status] || 'slate') }, h('span', { class: 'dot' }), label);
  }
  function tagChip(tag, onClick) {
    return h(onClick ? 'button' : 'span', { class: 'tag' + (onClick ? ' tag-btn' : ''), onclick: onClick, type: onClick ? 'button' : null }, tag);
  }
  function spinner() { return h('div', { class: 'spinner', role: 'status', 'aria-label': 'Loading' }); }
  function emptyState(title, text, action) {
    return h('div', { class: 'empty' }, h('strong', null, title), h('span', null, text || ''), action ? h('div', { class: 'mt-12' }, action) : null);
  }
  function errorCard(err) {
    return h('div', { class: 'card card-pad' }, h('div', { class: 'notice notice-warn' }, h('b', null, 'Something went wrong. '), esc(err && err.message ? err.message : String(err))));
  }
  function toast(msg, kind) {
    const t = h('div', { class: 'toast ' + (kind || '') }, msg);
    toastRoot.append(t);
    setTimeout(() => t.remove(), 3800);
  }
  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(() => toast('Copied to clipboard', 'success')).catch(() => toast('Copy failed', 'error'));
    } else {
      toast('Clipboard not available', 'error');
    }
  }
  function navigate(hash) {
    if (location.hash === hash) render(); else location.hash = hash;
  }
  function assetHref(fqn) {
    const i = fqn.indexOf('.');
    return '#/assets/' + encodeURIComponent(fqn.slice(0, i)) + '/' + encodeURIComponent(fqn.slice(i + 1));
  }
  function lineageHref(fqn, extra) {
    const i = fqn.indexOf('.');
    const base = '#/lineage/' + encodeURIComponent(fqn.slice(0, i)) + '/' + encodeURIComponent(fqn.slice(i + 1));
    return base + (extra ? '?' + extra : '');
  }
  function canWrite(asset) {
    if (!state.me) return false;
    if (state.me.role === 'admin') return true;
    if (String(state.me.username).toLowerCase() === String(asset.owner || '').toLowerCase()) return true;
    const scope = (asset.namespace + '.' + asset.name).toLowerCase();
    for (const g of state.me.grants || []) {
      const rank = { read: 1, write: 2, admin: 3 }[g.permission] || 0;
      if (rank < 2) continue;
      if (g.scopeType === 'asset' && g.scope.toLowerCase() === scope) return true;
      if (g.scopeType === 'namespace' && g.scope.toLowerCase() === asset.namespace.toLowerCase()) return true;
    }
    return state.me.role === 'editor' && asset.visibility !== 'restricted';
  }

  // ---------------------------------------------------------------------------
  // Modal helper
  // ---------------------------------------------------------------------------
  function openModal(title, bodyEl, footEl) {
    const close = () => modalRoot.replaceChildren();
    const backdrop = h('div', { class: 'modal-backdrop', onclick: (e) => { if (e.target === backdrop) close(); } },
      h('div', { class: 'modal', role: 'dialog', 'aria-modal': 'true' },
        h('div', { class: 'modal-head' }, h('h3', { class: 'modal-title' }, title), h('button', { class: 'btn btn-ghost btn-sm', onclick: close, 'aria-label': 'Close' }, icon('x', 15))),
        h('div', { class: 'modal-body' }, bodyEl, footEl ? h('div', { class: 'modal-foot' }, footEl) : null)));
    modalRoot.replaceChildren(backdrop);
    return close;
  }

  // ---------------------------------------------------------------------------
  // Auth + shell
  // ---------------------------------------------------------------------------
  function logout() {
    state.token = '';
    state.me = null;
    state.namespaces = null;
    localStorage.removeItem('catalogd_token');
    renderLogin();
  }

  function renderLogin(message) {
    const input = h('input', { class: 'input', type: 'password', placeholder: 'Paste your API token (cd_...)', autocomplete: 'off', 'aria-label': 'API token' });
    const errBox = h('div', { class: 'login-error hidden' });
    const btn = h('button', { class: 'btn btn-primary', type: 'submit', style: { width: '100%', height: '42px' } }, 'Sign in');
    const form = h('form', {
      onsubmit: async (e) => {
        e.preventDefault();
        const tok = input.value.trim();
        if (!tok) { errBox.textContent = 'Enter an API token.'; errBox.classList.remove('hidden'); return; }
        btn.disabled = true; btn.textContent = 'Signing in…';
        try {
          const me = await api('/api/v1/me', { headers: { Authorization: 'Bearer ' + tok }, noAuthRedirect: true });
          state.token = tok;
          state.me = me;
          localStorage.setItem('catalogd_token', tok);
          navigate('#/overview');
        } catch (err) {
          errBox.textContent = err.message || 'Sign in failed.'; errBox.classList.remove('hidden');
          btn.disabled = false; btn.textContent = 'Sign in';
        }
      }
    }, input, h('div', { class: 'mt-12' }, btn));
    if (message) { errBox.textContent = message; errBox.classList.remove('hidden'); }
    const mark = h('div', { class: 'brand-mark' });
    mark.append(icon('layers', 20));
    mark.firstChild.style.color = '#fff';
    app.className = '';
    app.replaceChildren(h('div', { class: 'login-wrap' },
      h('div', { class: 'login-card' },
        h('div', { class: 'login-brand' }, mark, h('div', null, h('div', { class: 'login-title' }, 'Catalogd'), h('div', { class: 'brand-sub', style: { color: 'var(--muted)' } }, 'Data & AI asset catalog'))),
        h('p', { class: 'login-sub' }, 'Sign in with an API token to browse assets, lineage, quality checks and governance.'),
        errBox, form,
        h('div', { class: 'login-note' }, 'Tokens are created with ', h('code', null, 'catalogd token create'), ' or ', h('code', null, 'catalogd seed'), '. The token stays in this browser only.'),
        h('div', { class: 'login-foot' }, h('a', { href: '/docs', target: '_blank', rel: 'noopener' }, 'API docs'), h('a', { href: '/openapi.yaml', target: '_blank', rel: 'noopener' }, 'OpenAPI spec')))));
    input.focus();
  }

  const NAV = [
    { group: 'Catalog' },
    { id: 'overview', label: 'Overview', hash: '#/overview', icon: 'overview' },
    { id: 'assets', label: 'Assets', hash: '#/assets', icon: 'table' },
    { id: 'search', label: 'Search', hash: '#/search', icon: 'search' },
    { id: 'lineage', label: 'Lineage', hash: '#/lineage', icon: 'lineage' },
    { group: 'Govern' },
    { id: 'quality', label: 'Quality', hash: '#/quality', icon: 'shield' },
    { id: 'governance', label: 'Access', hash: '#/governance', icon: 'lock' },
    { id: 'audit', label: 'Audit log', hash: '#/audit', icon: 'audit' },
    { id: 'api', label: 'API & docs', hash: '#/api', icon: 'code' },
  ];

  function renderShell(active, content) {
    const mark = h('div', { class: 'brand-mark' });
    mark.append(icon('layers', 19));
    mark.firstChild.style.color = '#fff';
    const nav = h('nav', { class: 'nav', 'aria-label': 'Main' },
      NAV.map((n) => n.group ? h('div', { class: 'nav-section' }, n.group) : h('a', { href: n.hash, class: n.id === active ? 'active' : '' }, icon(n.icon, 17), h('span', null, n.label))));
    const me = state.me || { username: '', role: '' };
    const sidebar = h('aside', { class: 'sidebar' },
      h('div', { class: 'brand' }, mark, h('div', null, h('div', { class: 'brand-name' }, 'Catalogd'), h('div', { class: 'brand-sub' }, 'Data & AI catalog'))),
      nav,
      h('div', { class: 'side-foot' },
        h('div', { class: 'user-card' }, h('div', { class: 'avatar' }, initials(me.username)), h('div', { class: 'grow' }, h('div', { class: 'user-name' }, me.username || ''), h('div', { class: 'user-role' }, me.role || ''))),
        h('button', { class: 'signout', onclick: logout }, 'Sign out')));
    const searchInput = h('input', { type: 'search', placeholder: 'Search assets, columns, tags, owners…', 'aria-label': 'Global search' });
    const topbar = h('header', { class: 'topbar' },
      h('form', { class: 'top-search', onsubmit: (e) => { e.preventDefault(); const q = searchInput.value.trim(); navigate('#/search' + (q ? '?q=' + encodeURIComponent(q) : '')); } }, icon('search', 16), searchInput),
      h('div', { class: 'top-links' },
        h('span', { class: 'env-pill' }, h('span', { class: 'dot' }), 'API v1'),
        h('a', { href: '/docs', target: '_blank', rel: 'noopener' }, 'Docs'),
        h('a', { href: '/openapi.yaml', target: '_blank', rel: 'noopener' }, 'OpenAPI')));
    app.className = 'app-shell';
    app.replaceChildren(sidebar, h('div', { class: 'main' }, topbar, h('main', { class: 'content' }, content)));
  }

  // ---------------------------------------------------------------------------
  // Router
  // ---------------------------------------------------------------------------
  function parseHash() {
    const raw = location.hash.replace(/^#\/?/, '');
    const qi = raw.indexOf('?');
    const path = qi >= 0 ? raw.slice(0, qi) : raw;
    const query = {};
    if (qi >= 0) new URLSearchParams(raw.slice(qi + 1)).forEach((v, k) => { query[k] = v; });
    return { segs: path.split('/').filter(Boolean).map(decodeURIComponent), query };
  }

  let renderSeq = 0;
  async function render() {
    const seq = ++renderSeq;
    if (!state.token) { renderLogin(); return; }
    if (!state.me) {
      app.className = '';
    app.replaceChildren(h('div', { class: 'login-wrap' }, spinner()));
      try {
        state.me = await api('/api/v1/me');
      } catch (e) {
        if (seq === renderSeq) renderLogin(e.message);
        return;
      }
    }
    if (seq !== renderSeq) return;
    const { segs, query } = parseHash();
    const content = h('div', null, spinner());
    const route = segs[0] || 'overview';
    const activeMap = { overview: 'overview', assets: 'assets', search: 'search', lineage: 'lineage', quality: 'quality', governance: 'governance', audit: 'audit', api: 'api' };
    renderShell(activeMap[route] || 'overview', content);
    try {
      let view;
      switch (route) {
        case 'overview': view = await viewOverview(); break;
        case 'assets':
          if (segs.length >= 3) view = await viewAssetDetail(segs[1], segs[2], query);
          else view = await viewAssets(segs[1] || '', query);
          break;
        case 'search': view = await viewSearch(query); break;
        case 'lineage': view = await viewLineage(segs.length >= 3 ? segs[1] + '.' + segs[2] : '', query); break;
        case 'quality': view = await viewQuality(); break;
        case 'governance': view = await viewGovernance(query); break;
        case 'audit': view = await viewAudit(query); break;
        case 'api': view = await viewAPI(); break;
        default: view = emptyState('Page not found', 'The page you asked for does not exist.', h('a', { class: 'btn', href: '#/overview' }, 'Back to overview'));
      }
      if (seq !== renderSeq) return;
      content.replaceChildren(view);
      const topInput = document.querySelector('.top-search input');
      if (topInput && route === 'search' && query.q) topInput.value = query.q;
    } catch (err) {
      if (seq !== renderSeq) return;
      content.replaceChildren(errorCard(err));
    }
  }

  // ---------------------------------------------------------------------------
  // Overview
  // ---------------------------------------------------------------------------
  function statCard(label, value, hint, iconName, accent) {
    const ic = h('div', { class: 'accent accent-' + accent });
    ic.append(icon(iconName, 17));
    return h('div', { class: 'card stat' }, ic, h('div', { class: 'label' }, label), h('div', { class: 'value' }, value), hint ? h('div', { class: 'hint' }, hint) : null);
  }

  async function viewOverview() {
    const [stats, failing, recent] = await Promise.all([
      api('/api/v1/stats'),
      api('/api/v1/checks/failing?limit=6'),
      api('/api/v1/assets?limit=7&sort=updated'),
    ]);
    const total = stats.assets || 1;
    const statsRow = h('div', { class: 'grid stats-grid' },
      statCard('Assets', fmtNum(stats.assets), plural(stats.namespaces, 'namespace'), 'layers', 'indigo'),
      statCard('Columns', fmtNum(stats.columns), 'documented fields', 'table', 'sky'),
      statCard('Lineage edges', fmtNum(stats.lineageEdges), 'table + column flows', 'lineage', 'violet'),
      statCard('Quality checks', fmtNum(stats.checks), fmtNum(stats.failingChecks) + ' failing · ' + fmtNum(stats.pendingChecks) + ' pending', 'shield', stats.failingChecks > 0 ? 'red' : 'green'),
      statCard('Owners', fmtNum(stats.owners), plural(stats.users, 'user'), 'users', 'amber'),
      statCard('Audit entries', fmtNum(stats.auditEntries), plural(stats.grants, 'grant'), 'audit', 'green'));

    // Assets by type
    const maxType = Math.max(1, ...Object.values(stats.byType || {}));
    const typeBars = Object.entries(stats.byType || {}).sort((a, b) => b[1] - a[1]).map(([t, n]) =>
      h('div', { class: 'bar-row' },
        h('div', { class: 'bar-label' }, typeBadge(t)),
        h('div', { class: 'bar-track' }, h('div', { class: 'bar-fill', style: { width: Math.max(3, (n / maxType) * 100) + '%', background: TYPE_COLORS[t] || '#6366f1' } })),
        h('div', { class: 'bar-val' }, fmtNum(n))));
    const typeCard = h('div', { class: 'card' }, h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Assets by type'), h('p', { class: 'card-sub' }, 'Tables, files, datasets, dashboards, models, agents and skills'))),
      h('div', { class: 'card-body' }, typeBars));

    // Health donut
    const healthOrder = ['healthy', 'failing', 'pending', 'unknown'];
    const healthCounts = healthOrder.map((k) => [k, (stats.byHealth || {})[k] || 0]);
    let offset = 0;
    const r = 54, c = 2 * Math.PI * r;
    const segs = healthCounts.filter(([, n]) => n > 0).map(([k, n]) => {
      const len = (n / total) * c;
      const seg = sv('circle', { cx: 70, cy: 70, r: r, fill: 'none', stroke: HEALTH_COLORS[k], 'stroke-width': 16, 'stroke-dasharray': len + ' ' + (c - len), 'stroke-dashoffset': -offset, transform: 'rotate(-90 70 70)' });
      offset += len;
      return seg;
    });
    const donut = sv('svg', { viewBox: '0 0 140 140', width: 150, height: 150, role: 'img', 'aria-label': 'Asset health distribution' },
      sv('circle', { cx: 70, cy: 70, r: r, fill: 'none', stroke: '#eef2f7', 'stroke-width': 16 }), ...segs,
      sv('text', { x: 70, y: 68, 'text-anchor': 'middle', class: 'donut-center', text: fmtNum(stats.assets) }),
      sv('text', { x: 70, y: 84, 'text-anchor': 'middle', class: 'donut-center-sub', text: 'assets' }));
    const legend = h('div', { class: 'legend' }, healthCounts.map(([k, n]) =>
      h('div', { class: 'legend-item' }, h('span', { class: 'swatch', style: { background: HEALTH_COLORS[k] } }), k, h('span', { class: 'n' }, fmtNum(n)))));
    const healthCard = h('div', { class: 'card' }, h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Data health'), h('p', { class: 'card-sub' }, 'Derived from the latest run of each quality check'))),
      h('div', { class: 'card-body' }, h('div', { class: 'donut-wrap' }, donut, legend)));

    // Failing checks list
    const failingItems = (failing.items || []).length === 0
      ? emptyState('All checks pass', 'No failing quality checks right now.')
      : h('div', { class: 'list' }, failing.items.map((f) => h('a', { class: 'list-item', href: assetHref(f.asset) },
        h('span', { class: 'badge badge-red', style: { marginTop: '2px' } }, h('span', { class: 'dot' }), f.status),
        h('div', { class: 'li-main' }, h('div', { class: 'li-title' }, f.asset), h('div', { class: 'li-sub' }, f.check + ' · ' + truncate(f.message || f.kind, 64))),
        h('div', { class: 'li-side' }, timeAgo(f.lastRunAt)))));
    const failingCard = h('div', { class: 'card' }, h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Failing checks'), h('p', { class: 'card-sub' }, 'Latest run failed or errored')), h('a', { class: 'btn btn-ghost btn-sm', href: '#/quality' }, 'View all ', icon('arrow', 13))), h('div', { style: { marginTop: '10px' } }, failingItems));

    // Recent assets
    const recentItems = h('div', { class: 'list' }, (recent.items || []).map((a) => h('a', { class: 'list-item', href: assetHref(a.fullName) },
      h('span', { class: 'badge type-' + a.type, style: { marginTop: '1px' } }, a.type),
      h('div', { class: 'li-main' }, h('div', { class: 'li-title' }, a.fullName), h('div', { class: 'li-sub' }, a.owner + ' · v' + a.version + ' · ' + truncate(a.description, 52))),
      h('div', { class: 'li-side' }, healthBadge(a.health), h('div', { style: { marginTop: '3px' } }, timeAgo(a.updatedAt))))));
    const recentCard = h('div', { class: 'card' }, h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Recently updated'), h('p', { class: 'card-sub' }, 'Newest changes across the catalog')), h('a', { class: 'btn btn-ghost btn-sm', href: '#/assets' }, 'All assets ', icon('arrow', 13))), h('div', { style: { marginTop: '10px' } }, recentItems));

    // Namespaces
    const nss = state.namespaces || (state.namespaces = await api('/api/v1/namespaces')).items || [];
    const nsCard = h('div', { class: 'card section' }, h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Namespaces'), h('p', { class: 'card-sub' }, 'Domains and layers in this catalog'))),
      h('div', { class: 'card-body' }, h('div', { class: 'ns-grid' }, nss.map((ns) => h('a', { class: 'ns-card', href: '#/assets?namespace=' + encodeURIComponent(ns.name) },
        h('div', { class: 'ns-name' }, ns.name, ns.visibility === 'restricted' ? h('span', { class: 'badge badge-amber' }, 'restricted') : null),
        h('div', { class: 'ns-meta' }, plural(ns.assetCount, 'asset') + ' · owner ' + (ns.owner || '-')))))));

    return h('div', null,
      h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'Overview'), h('p', { class: 'page-sub' }, 'Everything your team has cataloged, how it connects, and whether it is healthy.'))),
      statsRow,
      h('div', { class: 'grid grid-2' }, typeCard, healthCard),
      h('div', { class: 'grid grid-2 section' }, failingCard, recentCard),
      nsCard);
  }

  // ---------------------------------------------------------------------------
  // Assets list
  // ---------------------------------------------------------------------------
  async function viewAssets(_unused, query) {
    const filter = { namespace: query.namespace || '', type: query.type || '', owner: query.owner || '', health: query.health || '', tag: query.tag || '', sort: query.sort || 'updated', page: Math.max(1, parseInt(query.page || '1', 10) || 1) };
    const limit = 25;
    const qs = new URLSearchParams();
    if (filter.namespace) qs.set('namespace', filter.namespace);
    if (filter.type) qs.set('type', filter.type);
    if (filter.owner) qs.set('owner', filter.owner);
    if (filter.health) qs.set('health', filter.health);
    if (filter.tag) qs.set('tag', filter.tag);
    qs.set('sort', filter.sort); qs.set('limit', limit); qs.set('offset', (filter.page - 1) * limit);
    const [res, nsRes] = await Promise.all([api('/api/v1/assets?' + qs.toString()), api('/api/v1/namespaces')]);
    state.namespaces = nsRes;
    const namespaces = nsRes.items || [];
    function apply(next) {
      const p = new URLSearchParams();
      const merged = Object.assign({}, filter, next);
      if (merged.namespace) p.set('namespace', merged.namespace);
      if (merged.type) p.set('type', merged.type);
      if (merged.owner) p.set('owner', merged.owner);
      if (merged.health) p.set('health', merged.health);
      if (merged.tag) p.set('tag', merged.tag);
      if (merged.sort && merged.sort !== 'updated') p.set('sort', merged.sort);
      if (merged.page && merged.page > 1) p.set('page', String(merged.page));
      navigate('#/assets' + (p.toString() ? '?' + p.toString() : ''));
    }
    const nsSel = h('select', { class: 'select', onchange: (e) => apply({ namespace: e.target.value, page: 1 }) },
      h('option', { value: '' }, 'All namespaces'), namespaces.map((n) => h('option', { value: n.name, selected: n.name === filter.namespace }, n.name + ' (' + n.assetCount + ')')));
    const typeSel = h('select', { class: 'select', onchange: (e) => apply({ type: e.target.value, page: 1 }) },
      h('option', { value: '' }, 'All types'), ASSET_TYPES.map((t) => h('option', { value: t, selected: t === filter.type }, t)));
    const healthSel = h('select', { class: 'select', onchange: (e) => apply({ health: e.target.value, page: 1 }) },
      h('option', { value: '' }, 'Any health'), HEALTHS.map((t) => h('option', { value: t, selected: t === filter.health }, t)));
    const sortSel = h('select', { class: 'select', onchange: (e) => apply({ sort: e.target.value, page: 1 }) },
      [['updated', 'Recently updated'], ['name', 'Name A-Z'], ['created', 'Newest created'], ['version', 'Most versions']].map(([v, l]) => h('option', { value: v, selected: v === filter.sort }, l)));
    const ownerInput = h('input', { class: 'input', placeholder: 'Filter by owner…', value: filter.owner, onkeydown: (e) => { if (e.key === 'Enter') apply({ owner: ownerInput.value.trim(), page: 1 }); } });
    const clearBtn = (filter.namespace || filter.type || filter.owner || filter.health || filter.tag) ? h('button', { class: 'btn btn-ghost', onclick: () => navigate('#/assets') }, 'Clear filters') : null;
    const toolbar = h('div', { class: 'toolbar' }, nsSel, typeSel, healthSel, ownerInput, sortSel, clearBtn,
      filter.tag ? h('span', { class: 'row' }, h('span', { class: 'muted small' }, 'tag:'), tagChip(filter.tag, () => apply({ tag: '', page: 1 }))) : null);
    const rows = (res.items || []).map((a) => h('tr', { class: 'clickable', onclick: (e) => { if (e.target.closest('a,button')) return; navigate(assetHref(a.fullName)); } },
      h('td', null, h('div', { class: 'cell-name' }, h('a', { href: assetHref(a.fullName) }, a.fullName)), h('div', { class: 'cell-sub' }, truncate(a.description, 84))),
      h('td', null, typeBadge(a.type)),
      h('td', null, a.owner || '-'),
      h('td', null, h('div', { class: 'chips' }, (a.tags || []).slice(0, 3).map((t) => tagChip(t, () => apply({ tag: t, page: 1 }))), (a.tags || []).length > 3 ? h('span', { class: 'muted small' }, '+' + (a.tags.length - 3)) : null)),
      h('td', null, healthBadge(a.health)),
      h('td', { class: 'nowrap' }, 'v' + a.version),
      h('td', { class: 'nowrap muted small' }, timeAgo(a.updatedAt))));
    const table = h('div', { class: 'card' },
      h('div', { class: 'table-wrap' }, h('table', { class: 'data' },
        h('thead', null, h('tr', null, ['Asset', 'Type', 'Owner', 'Tags', 'Health', 'Version', 'Updated'].map((t) => h('th', null, t)))),
        h('tbody', null, rows.length ? rows : h('tr', null, h('td', { colspan: '7' }, emptyState('No assets found', 'Try a different filter or create an asset with the CLI or API.')))))),
      h('div', { class: 'pager' },
        h('span', null, 'Showing ' + (res.total === 0 ? 0 : (filter.page - 1) * limit + 1) + '–' + Math.min(res.total, filter.page * limit) + ' of ' + fmtNum(res.total) + ' assets'),
        h('div', { class: 'row' },
          h('button', { class: 'btn btn-sm', disabled: filter.page <= 1, onclick: () => apply({ page: filter.page - 1 }) }, 'Previous'),
          h('span', null, 'Page ' + filter.page),
          h('button', { class: 'btn btn-sm', disabled: filter.page * limit >= res.total, onclick: () => apply({ page: filter.page + 1 }) }, 'Next'))));
    return h('div', null,
      h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'Assets'), h('p', { class: 'page-sub' }, 'Tables, files, datasets, dashboards, models, agents and skills with owners, tags and health.')),
        h('a', { class: 'btn', href: '#/search' }, icon('search', 15), 'Search instead')),
      toolbar, table);
  }

  // ---------------------------------------------------------------------------
  // Asset detail
  // ---------------------------------------------------------------------------
  async function viewAssetDetail(ns, name, query) {
    const base = '/api/v1/assets/' + encodeURIComponent(ns) + '/' + encodeURIComponent(name);
    const [asset, versionsRes, checksRes, graph] = await Promise.all([
      api(base), api(base + '/versions'), api(base + '/checks'),
      api(base + '/lineage?direction=both&depth=1').catch(() => null),
    ]);
    const checks = checksRes.items || [];
    const versions = versionsRes.items || [];
    function reload() { render(); }

    const actions = h('div', { class: 'row wrap' },
      h('a', { class: 'btn', href: lineageHref(asset.fullName) }, icon('lineage', 15), 'Explore lineage'),
      canWrite(asset) ? h('button', { class: 'btn', onclick: () => openEditAsset(asset, reload) }, icon('edit', 15), 'Edit') : null,
      state.me.role === 'admin' || String(asset.owner).toLowerCase() === String(state.me.username).toLowerCase() ? h('button', { class: 'btn btn-danger', onclick: () => confirmDelete(asset) }, 'Delete') : null);

    const metaRow = h('div', { class: 'meta-row' },
      h('span', null, h('b', null, 'Owner '), asset.owner || '-'),
      h('span', null, h('b', null, 'Version '), 'v' + asset.version),
      h('span', null, h('b', null, 'Visibility '), asset.visibility + (asset.visibility === 'restricted' ? ' (grant required)' : '')),
      asset.format ? h('span', null, h('b', null, 'Format '), asset.format) : null,
      h('span', null, h('b', null, 'Updated '), fmtDate(asset.updatedAt)),
      h('span', null, h('b', null, 'Created by '), asset.createdBy || '-'));

    const headerCard = h('div', { class: 'card card-pad' },
      h('div', { class: 'detail-head' },
        h('div', { class: 'grow' },
          h('div', { class: 'crumbs' }, h('a', { href: '#/assets' }, 'Assets'), h('span', { class: 'sep' }, '/'), h('a', { href: '#/assets?namespace=' + encodeURIComponent(asset.namespace) }, asset.namespace), h('span', { class: 'sep' }, '/'), h('span', null, asset.name)),
          h('h1', { class: 'detail-title' }, asset.fullName, typeBadge(asset.type), healthBadge(asset.health)),
          h('p', { class: 'detail-desc' }, asset.description || 'No description yet.'),
          h('div', { class: 'chips mt-12' }, (asset.tags || []).map((t) => tagChip(t, () => navigate('#/assets?tag=' + encodeURIComponent(t))))),
          metaRow),
        actions));

    // Columns
    const colsTable = (asset.columns || []).length === 0
      ? h('div', { class: 'card-body' }, emptyState('No columns registered', 'Add columns in the asset editor, import a database, or attach SQL that produces columns.'))
      : h('div', { class: 'table-wrap' }, h('table', { class: 'data' },
        h('thead', null, h('tr', null, ['#', 'Column', 'Type', 'Key', 'Description'].map((t) => h('th', null, t)))),
        h('tbody', null, asset.columns.map((c, i) => h('tr', null,
          h('td', { class: 'muted small' }, String(i + 1)),
          h('td', null, h('span', { class: 'cell-name mono' }, c.name)),
          h('td', null, h('span', { class: 'mono small' }, c.type || '-')),
          h('td', null, c.primaryKey ? h('span', { class: 'badge badge-amber' }, 'PK') : (c.nullable === false ? h('span', { class: 'badge badge-slate' }, 'NOT NULL') : h('span', { class: 'muted small' }, 'nullable'))),
          h('td', { class: 'muted' }, c.description || '-'))))));
    const colCount = (asset.columns || []).length;
    const columnsCard = h('div', { class: 'card' },
      h('div', { class: 'card-head' }, h('h3', { class: 'card-title' }, 'Columns ', h('span', { class: 'count' }, colCount)), h('span', { class: 'muted small' }, 'Schema and descriptions')),
      h('div', { style: { marginTop: '8px' } }, colsTable));

    // Definition
    const defCard = asset.definition ? h('div', { class: 'card', style: { marginTop: '16px' } },
      h('div', { class: 'card-head' }, h('h3', { class: 'card-title' }, asset.type === 'table' || /^\s*(select|with|create|insert)/i.test(asset.definition) ? 'SQL definition' : 'Definition'), h('button', { class: 'btn btn-sm btn-ghost', onclick: () => copyText(asset.definition) }, icon('copy', 13), 'Copy')),
      h('div', { class: 'card-body' }, h('pre', { class: 'code' }, asset.definition))) : null;

    // Lineage mini graph
    let lineCard;
    if (graph && graph.nodes && graph.nodes.length > 1) {
      const counts = { up: (graph.upstream || []).length, down: (graph.downstream || []).length, nodes: graph.nodes.length, edges: graph.edges.length };
      const box = h('div', { class: 'graph-shell', style: { minHeight: '240px' } });
      box.append(renderLineageSVG(graph, asset.fullName, 220, (fqn) => navigate(lineageHref(fqn)), { mini: true }));
      lineCard = h('div', { class: 'card', style: { marginTop: '16px' } },
        h('div', { class: 'card-head' },
          h('div', null, h('h3', { class: 'card-title' }, 'Lineage'), h('p', { class: 'card-sub' }, counts.up + ' upstream · ' + counts.down + ' downstream · ' + plural(counts.edges, 'edge') + ' at depth 1')),
          h('a', { class: 'btn btn-sm', href: lineageHref(asset.fullName) }, icon('lineage', 13), 'Open explorer')),
        h('div', { class: 'card-body' }, box));
    } else {
      lineCard = h('div', { class: 'card', style: { marginTop: '16px' } },
        h('div', { class: 'card-head' }, h('h3', { class: 'card-title' }, 'Lineage'), h('a', { class: 'btn btn-sm', href: lineageHref(asset.fullName) }, icon('lineage', 13), 'Open explorer')),
        h('div', { class: 'card-body' }, h('p', { class: 'muted', style: { margin: 0 } }, 'No lineage edges yet. Add a SQL definition (CREATE TABLE AS, VIEW or INSERT ... SELECT) or import a database with foreign keys to see upstream and downstream assets.')));
    }

    // Checks
    const checkRows = checks.map((c) => h('div', { class: 'check-row' },
      h('div', { class: 'chk-main' },
        h('div', { class: 'chk-name' }, c.name, h('span', { class: 'kind-pill' }, c.kind), !c.enabled ? h('span', { class: 'badge badge-slate' }, 'disabled') : null, statusBadge(c.lastStatus)),
        c.description ? h('div', { class: 'chk-desc' }, c.description) : null,
        h('div', { class: 'chk-msg' }, c.lastStatus ? [c.lastMessage || '', h('span', { class: 'muted' }, ' · ' + timeAgo(c.lastRunAt) + ' · ' + c.lastDurationMs + ' ms · ' + plural(c.runCount, 'run'))] : 'No runs recorded yet.')),
      h('div', { class: 'check-actions' },
        canWrite(asset) ? h('button', { class: 'btn btn-sm', onclick: () => recordRun(asset, c, 'pass', reload) }, icon('check', 13), 'Record pass') : null,
        canWrite(asset) ? h('button', { class: 'btn btn-sm btn-danger', onclick: () => recordRun(asset, c, 'fail', reload) }, 'Record fail') : null)));
    const checksCard = h('div', { class: 'card', style: { marginTop: '16px' } },
      h('div', { class: 'card-head' },
        h('div', null, h('h3', { class: 'card-title' }, 'Quality checks ', h('span', { class: 'count' }, checks.length)), h('p', { class: 'card-sub' }, 'Record a run result to update asset health')),
        canWrite(asset) ? h('button', { class: 'btn btn-sm btn-primary', onclick: () => openAddCheck(asset, reload) }, icon('plus', 13), 'Add check') : null),
      h('div', { style: { marginTop: '8px' } }, checks.length ? checkRows : h('div', { class: 'card-body' }, emptyState('No quality checks yet', 'Attach not_null, unique, freshness or custom checks to track this asset\'s health.'))));

    // Versions
    const versionsCard = h('div', { class: 'card', style: { marginTop: '16px' } },
      h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Version history ', h('span', { class: 'count' }, versions.length)), h('p', { class: 'card-sub' }, 'Every change is snapshotted and audited'))),
      h('div', { class: 'card-body' }, h('div', { class: 'timeline' }, versions.slice(0, 12).map((v) => h('div', { class: 'tl-item' },
        h('div', { class: 'tl-dot' }, 'v' + v.version),
        h('div', { class: 'tl-main' }, h('div', { class: 'tl-title' }, v.message || (v.version === 1 ? 'Initial version' : 'Updated')),
          h('div', { class: 'tl-sub' }, (v.createdBy || 'system') + ' · ' + fmtDate(v.createdAt))))))));

    return h('div', null, headerCard,
      h('div', { class: 'section' }, columnsCard),
      defCard, lineCard,
      h('div', { class: 'grid grid-main section', style: { alignItems: 'start' } }, checksCard, versionsCard));
  }

  async function recordRun(asset, check, status, reload) {
    try {
      await api('/api/v1/assets/' + encodeURIComponent(asset.namespace) + '/' + encodeURIComponent(asset.name) + '/checks/' + check.id + '/runs', {
        method: 'POST', body: { status, message: status === 'pass' ? 'Marked as passing from the dashboard.' : 'Marked as failing from the dashboard.', durationMs: Math.floor(Math.random() * 400) + 20 },
      });
      toast('Recorded ' + status + ' for ' + check.name, status === 'pass' ? 'success' : 'error');
      reload();
    } catch (e) { toast(e.message, 'error'); }
  }

  function openEditAsset(asset, reload) {
    const desc = h('textarea', { class: 'textarea', rows: 3, style: { fontFamily: 'inherit', fontSize: '13px' } }, asset.description || '');
    const owner = h('input', { class: 'input', value: asset.owner || '' });
    const tags = h('input', { class: 'input', value: (asset.tags || []).join(', ') });
    const vis = h('select', { class: 'select' }, ['public', 'restricted'].map((v) => h('option', { value: v, selected: v === asset.visibility }, v)));
    const def = h('textarea', { class: 'textarea', rows: 8 }, asset.definition || '');
    const msg = h('input', { class: 'input', placeholder: 'Describe what changed (version message)' });
    const body = h('div', { class: 'form-grid' },
      h('div', { class: 'field span-2' }, h('label', null, 'Description'), desc),
      h('div', { class: 'field' }, h('label', null, 'Owner'), owner),
      h('div', { class: 'field' }, h('label', null, 'Visibility'), vis),
      h('div', { class: 'field span-2' }, h('label', null, 'Tags (comma separated)'), tags),
      h('div', { class: 'field span-2' }, h('label', null, 'SQL definition (SQL updates lineage automatically)'), def),
      h('div', { class: 'field span-2' }, h('label', null, 'Version message'), msg));
    const close = openModal('Edit ' + asset.fullName, body,
      [h('button', { class: 'btn', onclick: () => close() }, 'Cancel'),
        h('button', { class: 'btn btn-primary', onclick: async (e) => {
          const btn = e.currentTarget; btn.disabled = true;
          try {
            await api('/api/v1/assets/' + encodeURIComponent(asset.namespace) + '/' + encodeURIComponent(asset.name), {
              method: 'PATCH',
              body: { description: desc.value, owner: owner.value.trim(), tags: tags.value.split(',').map((t) => t.trim()).filter(Boolean), visibility: vis.value, definition: def.value, message: msg.value.trim() },
            });
            toast('Asset updated', 'success');
            close(); reload();
          } catch (err) { toast(err.message, 'error'); btn.disabled = false; }
        } }, 'Save changes')]);
  }

  function openAddCheck(asset, reload) {
    const name = h('input', { class: 'input', placeholder: 'e.g. not_null_order_id' });
    const kind = h('select', { class: 'select' }, CHECK_KINDS.map((k) => h('option', { value: k }, k)));
    const desc = h('input', { class: 'input', placeholder: 'What does this check verify?' });
    const config = h('textarea', { class: 'textarea', rows: 4 }, '{\n  "column": "order_id"\n}');
    const body = h('div', { class: 'form-grid' },
      h('div', { class: 'field' }, h('label', null, 'Check name'), name),
      h('div', { class: 'field' }, h('label', null, 'Kind'), kind),
      h('div', { class: 'field span-2' }, h('label', null, 'Description'), desc),
      h('div', { class: 'field span-2' }, h('label', null, 'Config (JSON)'), config));
    const close = openModal('Add quality check to ' + asset.fullName, body,
      [h('button', { class: 'btn', onclick: () => close() }, 'Cancel'),
        h('button', { class: 'btn btn-primary', onclick: async (e) => {
          const btn = e.currentTarget; btn.disabled = true;
          let cfg = {};
          try { cfg = JSON.parse(config.value || '{}'); } catch (err) { toast('Config must be valid JSON', 'error'); btn.disabled = false; return; }
          try {
            await api('/api/v1/assets/' + encodeURIComponent(asset.namespace) + '/' + encodeURIComponent(asset.name) + '/checks', { method: 'POST', body: { name: name.value.trim(), kind: kind.value, description: desc.value.trim(), config: cfg } });
            toast('Check added', 'success'); close(); reload();
          } catch (err) { toast(err.message, 'error'); btn.disabled = false; }
        } }, 'Add check')]);
  }

  function confirmDelete(asset) {
    const close = openModal('Delete ' + asset.fullName + '?',
      h('p', { class: 'muted', style: { margin: 0 } }, 'This removes the asset, its columns, checks, versions and lineage edges. The audit log keeps a record of the deletion.'),
      [h('button', { class: 'btn', onclick: () => close() }, 'Cancel'),
        h('button', { class: 'btn btn-danger', onclick: async () => {
          try {
            await api('/api/v1/assets/' + encodeURIComponent(asset.namespace) + '/' + encodeURIComponent(asset.name), { method: 'DELETE' });
            toast('Deleted ' + asset.fullName, 'success'); close(); navigate('#/assets');
          } catch (err) { toast(err.message, 'error'); }
        } }, 'Delete asset')]);
  }

  // ---------------------------------------------------------------------------
  // Lineage explorer + SVG renderer
  // ---------------------------------------------------------------------------
  function renderLineageSVG(graph, rootFqn, maxNodes, onNodeClick, opts) {
    opts = opts || {};
    const nodes = (graph.nodes || []).slice().sort((a, b) => Math.abs(a.depth) - Math.abs(b.depth) || a.asset.localeCompare(b.asset));
    const keep = new Set();
    for (const n of nodes) { if (keep.size < (maxNodes || 200)) keep.add(n.asset); }
    if (graph.root) keep.add(graph.root);
    const visNodes = nodes.filter((n) => keep.has(n.asset));
    const edges = (graph.edges || []).filter((e) => keep.has(e.source) && keep.has(e.target) && e.kind !== 'column');
    const columnEdges = (graph.edges || []).filter((e) => keep.has(e.source) && keep.has(e.target) && e.kind === 'column');

    const layers = new Map();
    for (const n of visNodes) { const l = n.depth; if (!layers.has(l)) layers.set(l, []); layers.get(l).push(n); }
    const layerKeys = Array.from(layers.keys()).sort((a, b) => a - b);
    const maxRows = Math.max(1, ...layerKeys.map((l) => layers.get(l).length));
    const nodeW = opts.mini ? 204 : 248, nodeH = opts.mini ? 46 : 52, colGap = opts.mini ? 64 : 92, rowGap = 14, pad = 26;
    const height = pad * 2 + maxRows * nodeH + (maxRows - 1) * rowGap;
    const width = pad * 2 + layerKeys.length * nodeW + Math.max(0, layerKeys.length - 1) * colGap;
    const pos = new Map();
    layerKeys.forEach((layer, li) => {
      const arr = layers.get(layer).slice().sort((a, b) => (a.asset === rootFqn ? -1 : b.asset === rootFqn ? 1 : a.asset.localeCompare(b.asset)));
      const totalH = arr.length * nodeH + (arr.length - 1) * rowGap;
      const startY = (height - totalH) / 2;
      arr.forEach((n, i) => pos.set(n.asset, { x: pad + li * (nodeW + colGap), y: startY + i * (nodeH + rowGap) }));
    });

    const svg = sv('svg', { width: Math.max(width, 320), height: Math.max(height, opts.mini ? 200 : 400), viewBox: '0 0 ' + Math.max(width, 320) + ' ' + Math.max(height, opts.mini ? 200 : 400), role: 'img', 'aria-label': 'Lineage graph for ' + rootFqn });
    const edgeLayer = sv('g');
    const nodeLayer = sv('g');
    svg.append(edgeLayer, nodeLayer);

    // Aggregate edges by asset pair
    const pairCounts = new Map();
    for (const e of edges) {
      const k = e.source + '\u0000' + e.target;
      const cur = pairCounts.get(k) || { src: e.source, dst: e.target, table: 0, reference: 0, cols: 0 };
      if (e.kind === 'reference') cur.reference++; else if (e.kind === 'table') cur.table++;
      pairCounts.set(k, cur);
    }
    for (const e of columnEdges) { const cur = pairCounts.get(e.source + '\u0000' + e.target); if (cur) cur.cols++; }
    for (const p of pairCounts.values()) {
      const a = pos.get(p.src), b = pos.get(p.dst);
      if (!a || !b) continue;
      const x1 = a.x + nodeW, y1 = a.y + nodeH / 2, x2 = b.x, y2 = b.y + nodeH / 2;
      let d;
      const dx = Math.max(36, Math.abs(x2 - x1) / 2);
      if (x2 > x1) d = 'M' + x1 + ' ' + y1 + ' C' + (x1 + dx) + ' ' + y1 + ', ' + (x2 - dx) + ' ' + y2 + ', ' + x2 + ' ' + y2;
      else d = 'M' + x1 + ' ' + y1 + ' C' + (x1 + 70) + ' ' + (y1 + 46) + ', ' + (x2 - 70) + ' ' + (y2 + 46) + ', ' + x2 + ' ' + y2;
      const isRef = p.table === 0 && p.reference > 0;
      const isRootEdge = p.src === rootFqn || p.dst === rootFqn;
      edgeLayer.append(sv('path', { d, fill: 'none', stroke: isRootEdge ? '#818cf8' : '#94a3b8', 'stroke-width': isRootEdge ? 1.8 : 1.3, 'stroke-dasharray': isRef ? '5 4' : null, 'marker-end': 'url(#arrow)' }));
      const label = p.cols > 0 ? (p.cols + (p.cols === 1 ? ' col' : ' cols')) : (p.reference > 0 ? 'ref' : '');
      if (label && !opts.mini) {
        const mx = (x1 + x2) / 2, my = (y1 + y2) / 2;
        const w = label.length * 5.6 + 14;
        edgeLayer.append(sv('g', null,
          sv('rect', { x: mx - w / 2, y: my - 9, width: w, height: 18, rx: 9, class: 'edge-label-bg' }),
          sv('text', { x: mx, y: my + 3.5, 'text-anchor': 'middle', class: 'edge-label-text', text: label })));
      }
    }
    // Arrow marker
    const defs = sv('defs', null, sv('marker', { id: 'arrow', viewBox: '0 0 10 10', refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: 'auto-start-reverse' }, sv('path', { d: 'M0 0 L10 5 L0 10 z', fill: '#94a3b8' })));
    svg.prepend(defs);

    for (const n of visNodes) {
      const p = pos.get(n.asset);
      if (!p) continue;
      const isRoot = n.asset === rootFqn;
      const g = sv('g', { class: 'graph-node', transform: 'translate(' + p.x + ',' + p.y + ')', onclick: () => onNodeClick && onNodeClick(n.asset), tabindex: 0, role: 'button', 'aria-label': n.asset });
      g.append(sv('title', { text: n.asset + ' (' + n.type + ', ' + (n.health || 'unknown') + ')' }));
      g.append(sv('rect', { class: 'node-box', x: 0, y: 0, width: nodeW, height: nodeH, rx: 11, fill: isRoot ? '#eef2ff' : '#ffffff', stroke: isRoot ? '#4f46e5' : '#cbd5e1', 'stroke-width': isRoot ? 2 : 1.2 }));
      g.append(sv('rect', { x: 0, y: 0, width: 5, height: nodeH, rx: 2.5, fill: TYPE_COLORS[n.type] || '#6366f1' }));
      const lim = opts.mini ? 25 : 31;
      const dispName = n.asset.length > lim ? n.asset.slice(0, lim - 1) + '…' : n.asset;
      g.append(sv('text', { x: 16, y: opts.mini ? 20 : 22, 'font-size': opts.mini ? 11 : 12, 'font-weight': 650, fill: '#0f172a', text: dispName }));
      g.append(sv('text', { x: 16, y: opts.mini ? 36 : 40, 'font-size': 10.5, fill: '#64748b', text: n.type + ' · ' + (n.owner || 'unowned') }));
      g.append(sv('circle', { cx: nodeW - 15, cy: 15, r: 4.5, fill: HEALTH_COLORS[n.health] || '#94a3b8' }));
      nodeLayer.append(g);
    }
    if (opts.mini) svg.setAttribute('style', 'width:100%;height:auto;max-height:340px');
    return svg;
  }

  async function viewLineage(fqn, query) {
    const direction = query.direction || 'both';
    const depth = Math.min(5, Math.max(1, parseInt(query.depth || '2', 10) || 2));
    const columns = query.columns === '1' || query.columns === 'true';
    if (!fqn) {
      const res = await api('/api/v1/assets?limit=1000&sort=name');
      const items = res.items || [];
      const input = h('input', { class: 'input', placeholder: 'Filter assets by name, namespace or owner…' });
      const list = h('div', { class: 'list', style: { marginTop: '10px' } });
      function paint() {
        const q = input.value.trim().toLowerCase();
        const matches = items.filter((a) => !q || a.fullName.toLowerCase().includes(q) || (a.owner || '').toLowerCase().includes(q) || (a.tags || []).join(' ').includes(q)).slice(0, 40);
        list.replaceChildren(...(matches.length ? matches.map((a) => h('a', { class: 'list-item', href: lineageHref(a.fullName) },
          h('span', { class: 'badge type-' + a.type, style: { marginTop: '1px' } }, a.type),
          h('div', { class: 'li-main' }, h('div', { class: 'li-title' }, a.fullName), h('div', { class: 'li-sub' }, a.owner + ' · ' + truncate(a.description, 70))),
          h('div', { class: 'li-side' }, healthBadge(a.health)))) : [emptyState('No matching assets', 'Try another name.')]));
      }
      input.addEventListener('input', paint);
      paint();
      const suggestions = ['analytics.fct_orders', 'analytics.mart_revenue_monthly', 'analytics.dim_customers', 'dashboards.exec_revenue_overview', 'ml.model_churn_xgboost', 'datasets.customer_features_v3'];
      return h('div', null,
        h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'Lineage explorer'), h('p', { class: 'page-sub' }, 'Pick an asset to see what feeds it and what depends on it, up to column level.'))),
        h('div', { class: 'card card-pad mb-16' },
          h('div', { class: 'chips mb-12' }, h('span', { class: 'muted small', style: { alignSelf: 'center' } }, 'Try:'), suggestions.map((s) => h('a', { class: 'tag tag-btn', href: lineageHref(s) }, s))),
          input),
        h('div', { class: 'card' }, list));
    }
    if (!state.namespaces) state.namespaces = await api('/api/v1/namespaces');
    const qs = new URLSearchParams({ direction, depth: String(depth) });
    if (columns) qs.set('columns', 'true');
    const graph = await api('/api/v1/assets/' + encodeURIComponent(fqn.split('.')[0]) + '/' + encodeURIComponent(fqn.split('.').slice(1).join('.')) + '/lineage?' + qs.toString());
    const ns = fqn.split('.')[0];
    function go(next) {
      const p = new URLSearchParams();
      if (next.direction && next.direction !== 'both') p.set('direction', next.direction);
      if (next.depth && next.depth !== 2) p.set('depth', String(next.depth));
      if (next.columns) p.set('columns', '1');
      navigate(lineageHref(fqn, p.toString()));
    }
    const dirSel = h('select', { class: 'select', onchange: (e) => go({ direction: e.target.value, depth, columns }) },
      [['both', 'Upstream & downstream'], ['upstream', 'Upstream only'], ['downstream', 'Downstream only']].map(([v, l]) => h('option', { value: v, selected: v === direction }, l)));
    const depthSel = h('select', { class: 'select', onchange: (e) => go({ direction, depth: parseInt(e.target.value, 10), columns }) },
      [1, 2, 3, 4].map((d) => h('option', { value: d, selected: d === depth }, 'Depth ' + d)));
    const colChk = h('label', { class: 'row small', style: { gap: '6px', fontWeight: '600', color: 'var(--ink-2)' } },
      h('input', { type: 'checkbox', checked: columns, onchange: (e) => go({ direction, depth, columns: e.target.checked }) }), 'Column-level lineage');
    const picker = h('select', { class: 'select', onchange: (e) => { if (e.target.value) navigate(lineageHref(e.target.value, new URLSearchParams(Object.assign({}, query)).toString())); } },
      h('option', { value: '' }, 'Switch asset…'),
      (graph.nodes || []).slice().sort((a, b) => a.asset.localeCompare(b.asset)).map((n) => h('option', { value: n.asset }, n.asset)));
    const toolbar = h('div', { class: 'graph-toolbar' },
      h('a', { class: 'btn btn-sm', href: assetHref(fqn) }, icon('arrow', 13), 'Asset details'), picker, dirSel, depthSel, colChk,
      h('span', { class: 'grow' }),
      h('div', { class: 'legend-inline' }, Object.entries(TYPE_COLORS).map(([t, c]) => h('span', { class: 'li' }, h('span', { class: 'sw', style: { background: c } }), t))));

    const shell = h('div', { class: 'graph-shell' });
    const maxNodes = 56;
    const compact = (graph.nodes || []).length > maxNodes;
    const svg = renderLineageSVG(graph, graph.root, compact ? maxNodes : 240, (target) => navigate(lineageHref(target)));
    shell.append(svg);
    const truncNote = compact ? h('div', { class: 'notice notice-info', style: { marginTop: '10px' } }, 'Showing the nearest ' + maxNodes + ' of ' + graph.nodes.length + ' nodes at depth ' + depth + '. Reduce depth for a clearer picture, or click a node to re-center on it.') : null;

    // Flow panel
    const tableEdges = (graph.edges || []).filter((e) => e.kind !== 'column');
    const columnEdges = (graph.edges || []).filter((e) => e.kind === 'column');
    let panel;
    if (columns) {
      const groups = new Map();
      for (const e of columnEdges) {
        const k = e.source + ' → ' + e.target;
        if (!groups.has(k)) groups.set(k, { src: e.source, dst: e.target, rows: [] });
        groups.get(k).rows.push(e);
      }
      const gEls = Array.from(groups.values()).sort((a, b) => (a.src + a.dst).localeCompare(b.src + b.dst)).map((g) => h('div', { class: 'flow-group' },
        h('div', { class: 'flow-group-head' }, h('a', { href: assetHref(g.src) }, g.src), h('span', { class: 'muted' }, '→'), h('a', { href: assetHref(g.dst) }, g.dst), h('span', { class: 'kind-pill kind-column', style: { marginLeft: 'auto' } }, g.rows.length + ' cols')),
        g.rows.slice(0, 40).map((e) => h('div', { class: 'flow-row' },
          h('span', { class: 'flow-col', title: e.sourceColumn }, e.sourceColumn || '*'),
          h('span', { class: 'flow-arrow' }, '→'),
          h('span', { class: 'flow-col', title: e.targetColumn }, e.targetColumn || '*'),
          e.transform ? h('span', { class: 'flow-transform', title: e.transform }, 'expr: ' + e.transform) : null)),
        g.rows.length > 40 ? h('div', { class: 'flow-row muted small' }, '+ ' + (g.rows.length - 40) + ' more column mappings') : null));
      panel = h('div', { class: 'card', style: { alignSelf: 'start' } },
        h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Column flows ', h('span', { class: 'count' }, columnEdges.length)), h('p', { class: 'card-sub' }, 'Source column → target column with transform'))),
        h('div', { class: 'card-body' }, gEls.length ? h('div', { class: 'flow-list' }, gEls) : h('p', { class: 'muted', style: { margin: 0 } }, 'No column-level edges in this view.')));
    } else {
      const rows = tableEdges.map((e) => h('div', { class: 'flow-group' },
        h('div', { class: 'flow-row', style: { borderTop: 'none' } },
          h('a', { class: 'flow-col', href: assetHref(e.source), title: e.source }, e.source),
          h('span', { class: 'flow-arrow' }, '→'),
          h('a', { class: 'flow-col', href: assetHref(e.target), title: e.target }, e.target),
          h('span', { class: 'kind-pill kind-' + e.kind, style: { gridColumn: '1 / -1', justifySelf: 'start' } }, e.kind))));
      panel = h('div', { class: 'card', style: { alignSelf: 'start' } },
        h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Table edges ', h('span', { class: 'count' }, tableEdges.length)), h('p', { class: 'card-sub' }, 'Turn on column-level lineage to see field mappings'))),
        h('div', { class: 'card-body' }, rows.length ? h('div', { class: 'flow-list' }, rows) : h('p', { class: 'muted', style: { margin: 0 } }, 'No table-level edges in this view.')));
    }

    const stats = [h('span', { class: 'badge badge-outline' }, plural((graph.nodes || []).length, 'node')), h('span', { class: 'badge badge-outline' }, plural(tableEdges.length, 'table edge')), h('span', { class: 'badge badge-outline' }, plural(columnEdges.length, 'column edge')), h('span', { class: 'badge badge-outline' }, (graph.upstream || []).length + ' upstream'), h('span', { class: 'badge badge-outline' }, (graph.downstream || []).length + ' downstream')];
    return h('div', null,
      h('div', { class: 'page-head' },
        h('div', null,
          h('div', { class: 'crumbs' }, h('a', { href: '#/lineage' }, 'Lineage explorer'), h('span', { class: 'sep' }, '/'), h('a', { href: '#/assets?namespace=' + encodeURIComponent(ns) }, ns), h('span', { class: 'sep' }, '/'), h('span', null, fqn.split('.').slice(1).join('.'))),
          h('h1', { class: 'page-title' }, fqn),
          h('div', { class: 'row wrap mt-8' }, stats)),
        h('div', { class: 'row wrap' }, h('a', { class: 'btn', href: lineageHref(fqn, 'columns=1&direction=both&depth=2') }, icon('table', 15), 'Column view'), h('a', { class: 'btn btn-primary', href: assetHref(fqn) }, icon('doc', 15), 'Asset details'))),
      h('div', { class: 'card card-pad mb-16' }, toolbar),
      truncNote ? h('div', { class: 'mb-12' }, truncNote) : null,
      h('div', { class: 'lineage-layout' }, h('div', null, shell), panel));
  }

  // ---------------------------------------------------------------------------
  // Search
  // ---------------------------------------------------------------------------
  async function viewSearch(query) {
    const q = query.q || '';
    const types = (query.type || '').split(',').filter(Boolean);
    const health = query.health || '';
    const namespace = query.namespace || '';
    const owner = query.owner || '';
    const tag = query.tag || '';
    function go(next) {
      const merged = Object.assign({ q, type: types.join(','), health, namespace, owner, tag }, next);
      const p = new URLSearchParams();
      for (const [k, v] of Object.entries(merged)) if (v) p.set(k, v);
      navigate('#/search' + (p.toString() ? '?' + p.toString() : ''));
    }
    const input = h('input', { type: 'search', placeholder: 'Search assets, columns, tags, owners… try: revenue, owner:maya, tag:finance, churn', value: q, 'aria-label': 'Search query' });
    const form = h('form', { class: 'search-big', onsubmit: (e) => { e.preventDefault(); go({ q: input.value.trim() }); } }, icon('search', 18), input);
    const p = new URLSearchParams();
    if (q) p.set('q', q);
    if (types.length) p.set('type', types.join(','));
    if (health) p.set('health', health);
    if (namespace) p.set('namespace', namespace);
    if (owner) p.set('owner', owner);
    if (tag) p.set('tag', tag);
    p.set('limit', '30');
    const res = await api('/api/v1/search?' + p.toString());
    const facets = res.facets || { types: {}, namespaces: {}, owners: {}, tags: {}, health: {} };

    function facetBlock(title, map, active, onPick, limit) {
      const entries = Object.entries(map || {}).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, limit || 12);
      if (!entries.length) return null;
      return h('div', { class: 'facet-block' }, h('div', { class: 'facet-title' }, title),
        entries.map(([k, n]) => h('button', { class: 'facet-opt' + (active(k) ? ' active' : ''), onclick: () => onPick(k), type: 'button' }, h('span', null, k), h('span', { class: 'n' }, fmtNum(n)))));
    }
    const sidebar = h('div', { class: 'card' },
      h('div', { class: 'facet-block' }, h('div', { class: 'facet-title' }, 'Filters'),
        h('div', { class: 'chips' },
          types.map((t) => h('button', { class: 'tag tag-btn', type: 'button', onclick: () => go({ type: types.filter((x) => x !== t).join(',') }) }, t + ' ×')),
          health ? h('button', { class: 'tag tag-btn', type: 'button', onclick: () => go({ health: '' }) }, health + ' ×') : null,
          namespace ? h('button', { class: 'tag tag-btn', type: 'button', onclick: () => go({ namespace: '' }) }, 'ns:' + namespace + ' ×') : null,
          owner ? h('button', { class: 'tag tag-btn', type: 'button', onclick: () => go({ owner: '' }) }, 'owner:' + owner + ' ×') : null,
          tag ? h('button', { class: 'tag tag-btn', type: 'button', onclick: () => go({ tag: '' }) }, 'tag:' + tag + ' ×') : null,
          (!types.length && !health && !namespace && !owner && !tag) ? h('span', { class: 'muted small' }, 'No filters applied') : null)),
      facetBlock('Type', facets.types, (k) => types.includes(k), (k) => go({ type: types.includes(k) ? types.filter((x) => x !== k).join(',') : types.concat(k).join(',') })),
      facetBlock('Health', facets.health, (k) => health === k, (k) => go({ health: health === k ? '' : k })),
      facetBlock('Namespace', facets.namespaces, (k) => namespace === k, (k) => go({ namespace: namespace === k ? '' : k })),
      facetBlock('Owner', facets.owners, (k) => owner === k, (k) => go({ owner: owner === k ? '' : k })),
      facetBlock('Tags', facets.tags, (k) => tag === k, (k) => go({ tag: tag === k ? '' : k })));

    const hits = (res.hits || []).map((hit, i) => {
      const a = hit.asset;
      return h('div', { class: 'hit' },
        h('div', { class: 'hit-rank' }, String(i + 1)),
        h('div', { class: 'hit-main' },
          h('div', { class: 'hit-title' }, h('a', { href: assetHref(a.fullName) }, a.fullName), typeBadge(a.type), healthBadge(a.health), h('span', { class: 'muted small' }, 'v' + a.version)),
          hit.snippet ? h('div', { class: 'hit-desc' }, hit.snippet) : null,
          h('div', { class: 'hit-meta' },
            h('span', null, 'owner ', h('b', null, a.owner || '-')),
            h('span', null, a.namespace),
            (a.tags || []).slice(0, 5).map((t) => tagChip(t, () => go({ tag: t }))),
            (hit.matchedColumns || []).length ? h('span', null, 'matched columns: ', h('b', null, hit.matchedColumns.slice(0, 6).join(', '))) : null,
            h('span', null, 'matched in: ' + (hit.matchedFields || []).join(', '))),
          h('div', { class: 'row mt-8' }, h('a', { class: 'btn btn-sm', href: assetHref(a.fullName) }, 'Open asset'), h('a', { class: 'btn btn-sm', href: lineageHref(a.fullName) }, icon('lineage', 13), 'Lineage'))),
        h('div', { class: 'hit-score' }, h('div', null, 'score'), h('b', null, Number(hit.score || 0).toFixed(2))));
    });
    const results = h('div', { class: 'card' },
      hits.length ? h('div', null, hits) : h('div', { class: 'card-body' }, emptyState('No results', 'Try fewer words, a different spelling, or remove a filter. You can also search inline with type:, tag:, owner:, ns: and health:.')));
    return h('div', null,
      h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'Search'), h('p', { class: 'page-sub' }, 'Full-text search across asset names, columns, descriptions, tags and owners, ranked by relevance.')), form),
      res.warning ? h('div', { class: 'notice notice-warn mb-12' }, res.warning) : null,
      h('div', { class: 'search-layout' }, h('div', null, h('div', { class: 'row wrap mb-12 muted small' }, h('span', null, q ? 'Results for “' + q + '”' : 'All assets'), h('span', null, '·'), h('span', null, fmtNum(res.total) + ' matches'), h('span', null, '·'), h('span', null, 'took ' + Number(res.tookMs || 0).toFixed(2) + ' ms')), results), sidebar));
  }

  // ---------------------------------------------------------------------------
  // Quality
  // ---------------------------------------------------------------------------
  async function viewQuality() {
    const [stats, failing] = await Promise.all([api('/api/v1/stats'), api('/api/v1/checks/failing?limit=100')]);
    const items = failing.items || [];
    const cards = h('div', { class: 'grid stats-grid-4' },
      statCard('Quality checks', fmtNum(stats.checks), 'attached to assets', 'shield', 'indigo'),
      statCard('Failing', fmtNum(stats.failingChecks), 'latest run failed', 'alert', 'red'),
      statCard('Pending', fmtNum(stats.pendingChecks), 'never run yet', 'refresh', 'amber'),
      statCard('Healthy assets', fmtNum((stats.byHealth || {}).healthy || 0), 'of ' + fmtNum(stats.assets) + ' assets', 'check', 'green'));
    const rows = items.map((f) => h('tr', { class: 'clickable', onclick: (e) => { if (e.target.closest('a')) return; navigate(assetHref(f.asset)); } },
      h('td', null, h('div', { class: 'cell-name' }, h('a', { href: assetHref(f.asset) }, f.asset)), h('div', { class: 'cell-sub' }, typeBadge(f.assetType), ' owner ' + (f.assetOwner || '-'))),
      h('td', null, h('div', { class: 'cell-name' }, f.check), h('div', { class: 'cell-sub' }, f.kind)),
      h('td', null, statusBadge(f.status)),
      h('td', { class: 'cell-desc' }, f.message || '-'),
      h('td', { class: 'nowrap muted small' }, timeAgo(f.lastRunAt))));
    const tableCard = h('div', { class: 'card' },
      h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Failing checks ', h('span', { class: 'count' }, items.length)), h('p', { class: 'card-sub' }, 'Open an asset to inspect the check, see its upstream lineage, or record a new run'))),
      h('div', { class: 'table-wrap', style: { marginTop: '10px' } }, items.length ? h('table', { class: 'data' },
        h('thead', null, h('tr', null, ['Asset', 'Check', 'Status', 'Message', 'Last run'].map((t) => h('th', null, t)))),
        h('tbody', null, rows)) : h('div', { class: 'card-body' }, emptyState('No failing checks', 'Every quality check is passing or has not run yet.'))));
    return h('div', null,
      h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'Data quality'), h('p', { class: 'page-sub' }, 'Attach checks to assets, record the result of each run, and track asset health from the overview.'))),
      cards,
      tableCard);
  }

  // ---------------------------------------------------------------------------
  // Governance (grants, users, tokens, namespaces)
  // ---------------------------------------------------------------------------
  async function viewGovernance(query) {
    const tab = ['grants', 'users', 'tokens', 'namespaces'].includes(query.tab) ? query.tab : 'grants';
    const tabs = h('div', { class: 'tabs' }, [['grants', 'Grants'], ['users', 'Users'], ['tokens', 'API tokens'], ['namespaces', 'Namespaces']].map(([id, label]) =>
      h('a', { class: 'tab-btn' + (id === tab ? ' active' : ''), href: '#/governance?tab=' + id, style: { textDecoration: 'none' } }, label)));
    const isAdmin = state.me.role === 'admin';
    let body;
    if (tab === 'grants') {
      const res = await api('/api/v1/grants');
      const items = res.items || [];
      const form = isAdmin ? h('div', { class: 'card card-pad mb-16' },
        h('h3', { class: 'card-title mb-8' }, 'Add a grant'),
        h('p', { class: 'card-sub mb-12' }, 'Grants give a user or a role read, write or admin access to a restricted asset or namespace, even when their global role is viewer.'),
        (() => {
          const st = h('select', { class: 'select' }, [['user', 'User'], ['role', 'Role']].map(([v, l]) => h('option', { value: v }, l)));
          const subj = h('input', { class: 'input', placeholder: 'username or role' });
          const sct = h('select', { class: 'select' }, [['asset', 'Asset'], ['namespace', 'Namespace']].map(([v, l]) => h('option', { value: v }, l)));
          const scope = h('input', { class: 'input', placeholder: 'namespace.asset or namespace' });
          const perm = h('select', { class: 'select' }, ['read', 'write', 'admin'].map((p) => h('option', { value: p }, p)));
          return h('div', { class: 'form-row' },
            h('div', { class: 'field' }, h('label', null, 'Subject type'), st),
            h('div', { class: 'field grow' }, h('label', null, 'Subject'), subj),
            h('div', { class: 'field' }, h('label', null, 'Scope type'), sct),
            h('div', { class: 'field grow' }, h('label', null, 'Scope'), scope),
            h('div', { class: 'field' }, h('label', null, 'Permission'), perm),
            h('button', { class: 'btn btn-primary', onclick: async () => {
              try { await api('/api/v1/grants', { method: 'POST', body: { subjectType: st.value, subject: subj.value.trim(), scopeType: sct.value, scope: scope.value.trim(), permission: perm.value } }); toast('Grant created', 'success'); render(); }
              catch (e) { toast(e.message, 'error'); }
            } }, icon('plus', 14), 'Add grant'));
        })()) : null;
      const rows = items.map((g) => h('tr', null,
        h('td', null, h('span', { class: 'cell-name' }, g.subjectType + ':' + g.subject)),
        h('td', null, g.scopeType + ':' + g.scope),
        h('td', null, h('span', { class: 'badge badge-' + ({ read: 'sky', write: 'indigo', admin: 'amber' }[g.permission] || 'slate') }, g.permission)),
        h('td', { class: 'muted small' }, g.createdBy || '-'),
        h('td', { class: 'muted small nowrap' }, timeAgo(g.createdAt)),
        h('td', { class: 'right' }, isAdmin ? h('button', { class: 'btn btn-sm btn-danger', onclick: async () => { try { await api('/api/v1/grants/' + g.id, { method: 'DELETE' }); toast('Grant removed', 'success'); render(); } catch (e) { toast(e.message, 'error'); } } }, 'Remove') : h('span', { class: 'muted small' }, '-'))));
      body = h('div', null, form, h('div', { class: 'card' }, h('div', { class: 'table-wrap' }, h('table', { class: 'data' },
        h('thead', null, h('tr', null, ['Subject', 'Scope', 'Permission', 'Created by', 'Created', ''].map((t) => h('th', null, t)))),
        h('tbody', null, rows.length ? rows : h('tr', null, h('td', { colspan: '6' }, emptyState('No grants', 'No fine-grained grants yet.'))))))));
    } else if (tab === 'users') {
      if (!isAdmin) { body = h('div', { class: 'card card-pad' }, h('div', { class: 'notice notice-warn' }, 'Only admins can view and manage users. You are signed in as ' + state.me.role + '.')); }
      else {
        const res = await api('/api/v1/users');
        const items = res.items || [];
        const uname = h('input', { class: 'input', placeholder: 'username (lowercase)' });
        const role = h('select', { class: 'select' }, ROLES.map((r) => h('option', { value: r, selected: r === 'editor' }, r)));
        const form = h('div', { class: 'card card-pad mb-16' }, h('h3', { class: 'card-title mb-8' }, 'Create user'),
          h('div', { class: 'form-row' }, h('div', { class: 'field grow' }, h('label', null, 'Username'), uname), h('div', { class: 'field' }, h('label', null, 'Role'), role),
            h('button', { class: 'btn btn-primary', onclick: async () => { try { await api('/api/v1/users', { method: 'POST', body: { username: uname.value.trim(), role: role.value } }); toast('User created', 'success'); render(); } catch (e) { toast(e.message, 'error'); } } }, icon('plus', 14), 'Create user')));
        const rows = items.map((u) => h('tr', null,
          h('td', null, h('span', { class: 'cell-name' }, u.username), String(u.username) === String(state.me.username) ? h('span', { class: 'badge badge-indigo', style: { marginLeft: '6px' } }, 'you') : null),
          h('td', null, h('span', { class: 'badge badge-' + ({ admin: 'amber', editor: 'indigo', viewer: 'slate' }[u.role] || 'slate') }, u.role)),
          h('td', { class: 'muted small nowrap' }, fmtDate(u.createdAt)),
          h('td', { class: 'right' }, String(u.username) === String(state.me.username) ? h('span', { class: 'muted small' }, '-') : h('button', { class: 'btn btn-sm btn-danger', onclick: async () => { try { await api('/api/v1/users/' + encodeURIComponent(u.username), { method: 'DELETE' }); toast('User deleted', 'success'); render(); } catch (e) { toast(e.message, 'error'); } } }, 'Delete'))));
        body = h('div', null, form, h('div', { class: 'card' }, h('div', { class: 'table-wrap' }, h('table', { class: 'data' },
          h('thead', null, h('tr', null, ['User', 'Role', 'Created', ''].map((t) => h('th', null, t)))),
          h('tbody', null, rows)))));
      }
    } else if (tab === 'tokens') {
      const res = await api('/api/v1/tokens');
      const items = res.items || [];
      const tname = h('input', { class: 'input', placeholder: 'token name (e.g. ci-pipeline)' });
      const tuser = h('input', { class: 'input', placeholder: isAdmin ? 'user (leave empty for yourself)' : 'yourself only' , disabled: !isAdmin });
      const createdBox = h('div');
      const form = h('div', { class: 'card card-pad mb-16' }, h('h3', { class: 'card-title mb-8' }, 'Create API token'),
        h('p', { class: 'card-sub mb-12' }, 'Tokens are shown once. Only a hash and a lookup prefix are stored on the server.'),
        h('div', { class: 'form-row' }, h('div', { class: 'field grow' }, h('label', null, 'Name'), tname), h('div', { class: 'field grow' }, h('label', null, 'User'), tuser),
          h('button', { class: 'btn btn-primary', onclick: async () => {
            try {
              const t = await api('/api/v1/tokens', { method: 'POST', body: { name: tname.value.trim(), user: tuser.value.trim() } });
              createdBox.replaceChildren(h('div', { class: 'notice notice-good mt-12' }, h('b', null, 'New token for ' + t.user + ' (' + t.name + '): '), h('code', { style: { wordBreak: 'break-all' } }, t.secret), h('button', { class: 'btn btn-sm copy-btn', onclick: () => copyText(t.secret) }, icon('copy', 13), 'Copy'), h('div', { class: 'small mt-8' }, 'Copy it now. It will not be shown again.')));
              tname.value = '';
              toast('Token created', 'success');
              render().catch(() => {});
              setTimeout(() => { const btn = document.querySelector('#token-fresh'); if (btn && btn.parentElement) btn.parentElement.replaceWith(createdBox); }, 0);
            } catch (e) { toast(e.message, 'error'); }
          } }, icon('key', 14), 'Create token')), h('div', { id: 'token-fresh-slot' }, createdBox));
      const rows = items.map((t) => h('tr', null,
        h('td', null, h('span', { class: 'cell-name' }, t.name), h('div', { class: 'cell-sub mono' }, 'cd_' + t.prefix + '_…')),
        h('td', null, t.user),
        h('td', null, t.revokedAt ? h('span', { class: 'badge badge-red' }, 'revoked') : h('span', { class: 'badge badge-green' }, 'active')),
        h('td', { class: 'muted small nowrap' }, t.lastUsedAt ? timeAgo(t.lastUsedAt) : 'never'),
        h('td', { class: 'muted small nowrap' }, timeAgo(t.createdAt)),
        h('td', { class: 'right' }, !t.revokedAt ? h('button', { class: 'btn btn-sm btn-danger', onclick: async () => { try { await api('/api/v1/tokens/' + t.id, { method: 'DELETE' }); toast('Token revoked', 'success'); render(); } catch (e) { toast(e.message, 'error'); } } }, 'Revoke') : h('span', { class: 'muted small' }, '-'))));
      body = h('div', null, form, h('div', { class: 'card' }, h('div', { class: 'table-wrap' }, h('table', { class: 'data' },
        h('thead', null, h('tr', null, ['Token', 'User', 'Status', 'Last used', 'Created', ''].map((t) => h('th', null, t)))),
        h('tbody', null, rows.length ? rows : h('tr', null, h('td', { colspan: '6' }, emptyState('No tokens', 'Create a token to call the API.'))))))));
    } else {
      const res = await api('/api/v1/namespaces');
      const items = res.items || [];
      const canCreate = state.me.role === 'admin' || state.me.role === 'editor';
      const nn = h('input', { class: 'input', placeholder: 'namespace (lowercase, e.g. marketing)' });
      const nd = h('input', { class: 'input', placeholder: 'description' });
      const nv = h('select', { class: 'select' }, ['public', 'restricted'].map((v) => h('option', { value: v }, v)));
      const form = canCreate ? h('div', { class: 'card card-pad mb-16' }, h('h3', { class: 'card-title mb-8' }, 'Create namespace'),
        h('div', { class: 'form-row' }, h('div', { class: 'field' }, h('label', null, 'Name'), nn), h('div', { class: 'field grow' }, h('label', null, 'Description'), nd), h('div', { class: 'field' }, h('label', null, 'Visibility'), nv),
          h('button', { class: 'btn btn-primary', onclick: async () => { try { await api('/api/v1/namespaces', { method: 'POST', body: { name: nn.value.trim(), description: nd.value.trim(), visibility: nv.value } }); state.namespaces = null; toast('Namespace created', 'success'); render(); } catch (e) { toast(e.message, 'error'); } } }, icon('plus', 14), 'Create namespace'))) : null;
      const rows = items.map((n) => h('tr', null,
        h('td', null, h('a', { class: 'cell-name', href: '#/assets?namespace=' + encodeURIComponent(n.name) }, n.name), h('div', { class: 'cell-sub' }, truncate(n.description, 80))),
        h('td', null, plural(n.assetCount || 0, 'asset')),
        h('td', null, n.owner || '-'),
        h('td', null, h('span', { class: 'badge badge-' + (n.visibility === 'restricted' ? 'amber' : 'slate') }, n.visibility)),
        h('td', { class: 'right' }, canWrite({ namespace: n.name, name: '', owner: n.owner, visibility: n.visibility }) && n.name !== 'default' && n.assetCount === 0 ? h('button', { class: 'btn btn-sm btn-danger', onclick: async () => { try { await api('/api/v1/namespaces/' + encodeURIComponent(n.name), { method: 'DELETE' }); state.namespaces = null; toast('Namespace deleted', 'success'); render(); } catch (e) { toast(e.message, 'error'); } } }, 'Delete') : h('span', { class: 'muted small' }, '-'))));
      body = h('div', null, form, h('div', { class: 'card' }, h('div', { class: 'table-wrap' }, h('table', { class: 'data' },
        h('thead', null, h('tr', null, ['Namespace', 'Assets', 'Owner', 'Visibility', ''].map((t) => h('th', null, t)))),
        h('tbody', null, rows)))));
    }
    return h('div', null,
      h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'Access control'), h('p', { class: 'page-sub' }, 'Role-based access (admin, editor, viewer), fine-grained grants on assets and namespaces, users and API tokens.'))),
      tabs, body);
  }

  // ---------------------------------------------------------------------------
  // Audit
  // ---------------------------------------------------------------------------
  async function viewAudit(query) {
    const p = new URLSearchParams();
    if (query.actor) p.set('actor', query.actor);
    if (query.action) p.set('action', query.action);
    p.set('limit', '60');
    let res;
    let forbidden = false;
    try { res = await api('/api/v1/audit?' + p.toString()); } catch (e) { if (e.status === 403) forbidden = true; else throw e; }
    if (forbidden) return h('div', null, h('div', { class: 'page-head' }, h('h1', { class: 'page-title' }, 'Audit log')), h('div', { class: 'card card-pad' }, h('div', { class: 'notice notice-warn' }, 'The audit log is available to editors and admins. You are signed in as ' + state.me.role + '.')));
    const actorIn = h('input', { class: 'input', placeholder: 'Filter by actor…', value: query.actor || '', onkeydown: (e) => { if (e.key === 'Enter') go({ actor: actorIn.value.trim(), action: query.action || '' }); } });
    const actions = ['', 'asset.create', 'asset.update', 'asset.delete', 'lineage.apply', 'check.create', 'check.run', 'grant.create', 'grant.delete', 'user.create', 'token.create', 'token.revoke', 'import.run', 'namespace.create'];
    const actionSel = h('select', { class: 'select', onchange: (e) => go({ actor: query.actor || '', action: e.target.value }) }, actions.map((a) => h('option', { value: a, selected: a === (query.action || '') }, a || 'All actions')));
    function go(next) {
      const np = new URLSearchParams();
      if (next.actor) np.set('actor', next.actor);
      if (next.action) np.set('action', next.action);
      navigate('#/audit' + (np.toString() ? '?' + np.toString() : ''));
    }
    const items = res.items || [];
    const summarize = (d) => {
      if (!d || typeof d !== 'object') return '';
      return Object.entries(d).map(([k, v]) => k + '=' + (typeof v === 'string' ? v : JSON.stringify(v))).join('  ');
    };
    const clip = { overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' };
    const rows = items.map((e) => h('tr', null,
      h('td', { class: 'nowrap small muted' }, fmtDate(e.time)),
      h('td', null, h('span', { class: 'cell-name' }, e.actor), h('div', { class: 'cell-sub' }, e.actorType)),
      h('td', null, h('span', { class: 'kind-pill' }, e.action)),
      h('td', { class: 'mono small', style: clip, title: e.resourceType + ':' + e.resourceId }, e.resourceType + ':' + e.resourceId),
      h('td', { class: 'small muted', title: summarize(e.details), style: clip }, summarize(e.details) || '-')));
    return h('div', null,
      h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'Audit log'), h('p', { class: 'page-sub' }, 'Every change is recorded with actor, action, resource and details. Showing the newest ' + items.length + ' of ' + fmtNum(res.total) + ' entries.'))),
      h('div', { class: 'toolbar' }, actorIn, actionSel, h('button', { class: 'btn', onclick: () => go({ actor: actorIn.value.trim(), action: query.action || '' }) }, icon('search', 14), 'Filter')),
      h('div', { class: 'card' }, h('div', { class: 'table-wrap' }, h('table', { class: 'data audit-table' },
        h('colgroup', null, h('col', { style: { width: '148px' } }), h('col', { style: { width: '104px' } }), h('col', { style: { width: '136px' } }), h('col', { style: { width: '32%' } }), h('col')),
        h('thead', null, h('tr', null, ['Time', 'Actor', 'Action', 'Resource', 'Details'].map((t) => h('th', null, t)))),
        h('tbody', null, rows.length ? rows : h('tr', null, h('td', { colspan: '5' }, emptyState('No audit entries', 'No changes match these filters.'))))))));
  }

  // ---------------------------------------------------------------------------
  // API reference
  // ---------------------------------------------------------------------------
  async function viewAPI() {
    const origin = location.origin;
    const sample = 'curl -s -H "Authorization: Bearer $CATALOGD_TOKEN" ' + origin + '/api/v1/stats';
    const endpoints = [
      ['GET', '/healthz', 'Liveness and version (public)'],
      ['GET', '/api/v1/meta', 'API metadata (public)'],
      ['GET', '/api/v1/me', 'Current user, role, grants and permissions'],
      ['GET', '/api/v1/stats', 'Catalog overview counts'],
      ['GET', '/api/v1/assets', 'List assets (namespace, type, owner, tag, health, sort, limit, offset)'],
      ['POST', '/api/v1/assets', 'Create an asset (SQL definitions build lineage automatically)'],
      ['GET', '/api/v1/assets/{namespace}/{name}', 'Get an asset with columns and health'],
      ['PATCH', '/api/v1/assets/{namespace}/{name}', 'Update an asset, bump version, audit'],
      ['DELETE', '/api/v1/assets/{namespace}/{name}', 'Delete an asset and its edges'],
      ['GET', '/api/v1/assets/{ns}/{name}/versions', 'Version history'],
      ['GET', '/api/v1/assets/{ns}/{name}/lineage', 'Upstream / downstream graph (direction, depth, columns)'],
      ['POST', '/api/v1/lineage/sql', 'Parse SQL and store table + column lineage'],
      ['GET', '/api/v1/search', 'Ranked full-text search with filters and facets'],
      ['GET', '/api/v1/assets/{ns}/{name}/checks', 'List quality checks'],
      ['POST', '/api/v1/assets/{ns}/{name}/checks', 'Attach a quality check'],
      ['POST /assets/{ns}/{name}/checks/{id}/runs', 'Record a check run (pass, warn, fail, error)'],
      ['GET', '/api/v1/checks/failing', 'Failing checks for the dashboard'],
      ['GET', '/api/v1/namespaces', 'List namespaces'],
      ['GET', '/api/v1/grants', 'List grants (admins manage them)'],
      ['POST', '/api/v1/grants', 'Create a fine-grained grant'],
      ['GET', '/api/v1/audit', 'Audit log (editor or admin)'],
      ['POST', '/api/v1/import', 'Import PostgreSQL tables, columns and foreign keys'],
      ['POST', '/api/v1/import/sqlite', 'Upload a SQLite file and import its tables'],
    ];
    return h('div', null,
      h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'page-title' }, 'API & docs'), h('p', { class: 'page-sub' }, 'Everything in the dashboard is available through the HTTP API, the Go client and the TypeScript client.')),
        h('div', { class: 'row wrap' }, h('a', { class: 'btn', href: '/docs', target: '_blank', rel: 'noopener' }, icon('doc', 15), 'API guide'), h('a', { class: 'btn btn-primary', href: '/openapi.yaml', target: '_blank', rel: 'noopener' }, icon('external', 15), 'OpenAPI 3.1 spec'))),
      h('div', { class: 'grid grid-main' },
        h('div', { class: 'card' }, h('div', { class: 'card-head' }, h('div', null, h('h3', { class: 'card-title' }, 'Endpoints'), h('p', { class: 'card-sub' }, 'All endpoints except /healthz, /api/v1/meta and /openapi.yaml require a bearer token'))),
          h('div', { class: 'table-wrap', style: { marginTop: '10px' } }, h('table', { class: 'data' },
            h('thead', null, h('tr', null, ['Method', 'Path', 'Description'].map((t) => h('th', null, t)))),
            h('tbody', null, endpoints.map(([m, path, desc]) => h('tr', null, h('td', null, h('span', { class: 'badge badge-' + (m === 'GET' ? 'sky' : m === 'POST' ? 'green' : m === 'DELETE' ? 'red' : 'amber') }, m)), h('td', null, h('span', { class: 'mono small' }, path)), h('td', { class: 'muted' }, desc))))))),
        h('div', null,
          h('div', { class: 'card card-pad' }, h('h3', { class: 'card-title mb-8' }, 'Quick start'),
            h('p', { class: 'card-sub mb-12' }, 'Set your token and call the API:'),
            h('pre', { class: 'code' }, 'export CATALOGD_URL=' + origin + '\nexport CATALOGD_TOKEN=<your token>\n\n' + sample),
            h('div', { class: 'row mt-12 wrap' }, h('button', { class: 'btn btn-sm', onclick: () => copyText(sample) }, icon('copy', 13), 'Copy curl'), h('a', { class: 'btn btn-sm', href: '#/api' }, 'CLI: catalogd --help'))),
          h('div', { class: 'card card-pad mt-16' }, h('h3', { class: 'card-title mb-8' }, 'Clients'),
            h('p', { class: 'card-sub' }, 'Go: ', h('code', null, 'github.com/auzzybuilds/catalogd/client'), ' — TypeScript: ', h('code', null, 'clients/typescript/catalogd.ts'), '. The single binary also ships the ', h('code', null, 'catalogd'), ' CLI for assets, lineage, search, grants, audit and database import.')))));
  }

  // ---------------------------------------------------------------------------
  // Boot
  // ---------------------------------------------------------------------------
  if (!location.hash) location.hash = '#/overview';
  window.addEventListener('hashchange', render);
  render();
})();
