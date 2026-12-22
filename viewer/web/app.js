// Meridian viewer and editor. Vanilla JS, no dependencies.
//
// Safety rule: text that comes from a graph document (ids, expressions,
// payloads) is only ever inserted with textContent / text nodes, never as HTML.
(function () {
  'use strict';

  const { layout, NODE_W, NODE_H } = MeridianLayout;
  const M = MeridianModel;
  const SVGNS = 'http://www.w3.org/2000/svg';
  const FACT_TYPES = ['int', 'double', 'bool', 'string', 'list<string>', 'list<int>', 'list<double>', 'map', 'dyn'];
  const EDGE_TYPES = M.EDGE_TYPES;

  const state = {
    doc: null, baseline: null, digest: '', readOnly: false, canSave: false, canWrite: false, filePath: '',
    weightSets: [], versions: [], weightSet: '',
    edit: false, connect: null, // connect: null | {from: id|null}
    sel: { type: 'graph' }, highlight: null,
    facts: {}, factProblems: [],
    problems: [], warnings: [], result: null, evalError: '', diff: null,
    tab: 'forest', view: { x: 20, y: 20, k: 1 }, layout: null,
    checkSeq: 0, lastEditAt: 0, history: new M.History(),
  };

  // ---------- small helpers ----------
  const $ = (sel) => document.querySelector(sel);

  function append(el, kids) {
    for (const k of kids.flat(Infinity)) {
      if (k === null || k === undefined || k === false) continue;
      el.append(k instanceof Node ? k : document.createTextNode(String(k)));
    }
    return el;
  }

  function h(tag, props, ...kids) {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (v === null || v === undefined || v === false) continue;
      if (k === 'class') el.className = v;
      else if (k.startsWith('on')) el.addEventListener(k.slice(2).toLowerCase(), v);
      else if (k === 'value' || k === 'checked' || k === 'disabled' || k === 'selected') el[k] = v;
      else el.setAttribute(k, v === true ? '' : v);
    }
    return append(el, kids);
  }

  function s(tag, props, ...kids) {
    const el = document.createElementNS(SVGNS, tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (v === null || v === undefined || v === false) continue;
      el.setAttribute(k, v === true ? '' : String(v));
    }
    return append(el, kids);
  }

  // rc replaces an element's children, skipping null/false/undefined (replaceChildren would print "null").
  function rc(el, ...kids) {
    el.replaceChildren();
    return append(el, kids);
  }

  const trunc = (str, n) => (str.length > n ? str.slice(0, n - 1) + '…' : str);
  const fmt = (n) => (Number.isFinite(n) ? String(Math.round(n * 100) / 100) : String(n));
  const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
  const isDirty = () => JSON.stringify(state.doc) !== JSON.stringify(state.baseline);
  const nodeById = (id) => (state.doc.nodes || []).find((n) => n.id === id);

  async function api(path, body) {
    const opts = body === undefined ? {} : {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Meridian': '1' },
      body: JSON.stringify(body),
    };
    try {
      const r = await fetch(path, opts);
      const data = await r.json().catch(() => ({}));
      return { ok: r.ok, status: r.status, data };
    } catch (e) {
      return { ok: false, status: 0, data: { errors: ['cannot reach the Meridian server: ' + e.message] } };
    }
  }

  let toastTimer;
  function toast(msg, kind) {
    const t = $('#toast');
    t.textContent = msg;
    t.className = 'toast ' + (kind || '');
    t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, kind === 'bad' ? 7000 : 3500);
  }

  // ---------- boot ----------
  async function boot() {
    const r = await api('/api/state');
    if (!r.ok) {
      rc(document.body, h('p', { class: 'err-text' }, 'Could not load the graph: ' + (r.data.errors || []).join('; ')));
      return;
    }
    const d = r.data;
    state.doc = d.document;
    state.baseline = M.clone(d.document);
    state.digest = d.digest;
    state.readOnly = d.read_only;
    state.canSave = d.can_save;
    state.canWrite = d.can_write;
    state.filePath = d.file_path;
    state.weightSets = d.weight_sets || [];
    state.versions = d.versions || [];
    loadFacts();
    renderAll();
    fit();
    scheduleCheck(0);
  }

  function factsKey() { return 'meridian:facts:' + state.doc.name; }
  function loadFacts() {
    let saved = {};
    try { saved = JSON.parse(localStorage.getItem(factsKey()) || '{}'); } catch (e) { /* ignore */ }
    state.facts = M.defaultFacts(state.doc.schema, saved);
  }
  function saveFacts() { try { localStorage.setItem(factsKey(), JSON.stringify(state.facts)); } catch (e) { /* ignore */ } }

  // ---------- checking (validate, evaluate, diff) ----------
  let checkTimer;
  function scheduleCheck(delay) {
    clearTimeout(checkTimer);
    checkTimer = setTimeout(runCheck, delay === undefined ? 300 : delay);
  }

  async function runCheck() {
    const seq = ++state.checkSeq;
    const doc = state.doc;
    const v = await api('/api/validate', { document: doc });
    if (seq !== state.checkSeq) return;
    let valid = false;
    if (v.ok) {
      state.problems = v.data.errors || [];
      state.warnings = v.data.warnings || [];
      valid = v.data.ok;
      if (valid) state.digest = v.data.digest;
    } else {
      state.problems = v.data.errors || ['validation request failed'];
      state.warnings = [];
    }
    state.result = null;
    state.evalError = '';
    if (valid) {
      const { facts, problems } = M.factsPayload(doc.schema, state.facts);
      state.factProblems = problems;
      const e = await api('/api/eval', { document: doc, facts, weight_set: state.weightSet });
      if (seq !== state.checkSeq) return;
      if (e.ok) state.result = e.data;
      else state.evalError = (e.data.errors || ['evaluation failed']).join('; ');
    }
    state.diff = null;
    if (isDirty()) {
      const d = await api('/api/diff', { base: state.baseline, document: doc });
      if (seq !== state.checkSeq) return;
      if (d.ok) state.diff = d.data.diff;
    }
    renderToolbar();
    renderCanvas();
    renderResults();
    renderBottom();
    renderInspector(true);
  }

  // ---------- editing ----------
  // edit applies fn to the document. Edits made within 700ms of each other
  // share one undo step.
  function edit(fn, opts) {
    const o = opts || {};
    const before = state.doc;
    const after = fn(before);
    if (!after || after === before) return;
    const now = Date.now();
    if (now - state.lastEditAt > 700) state.history.push(before);
    state.lastEditAt = now;
    state.doc = after;
    afterEdit(before, o.rebuild);
  }

  function afterEdit(before, rebuild) {
    if (JSON.stringify(before.schema) !== JSON.stringify(state.doc.schema)) {
      state.facts = M.defaultFacts(state.doc.schema, state.facts);
      renderFacts();
    }
    if (state.sel.type === 'node' && !nodeById(state.sel.id)) state.sel = { type: 'graph' };
    if (state.sel.type === 'edge' && !(state.doc.edges || [])[state.sel.index]) state.sel = { type: 'graph' };
    state.highlight = null;
    renderCanvas();
    renderToolbar();
    if (rebuild) renderInspectorNow();
    scheduleCheck();
  }

  function undo() {
    const prev = state.history.undo(state.doc);
    if (!prev) return;
    const before = state.doc;
    state.doc = prev;
    state.lastEditAt = 0;
    afterEdit(before, true);
  }
  function redo() {
    const next = state.history.redo(state.doc);
    if (!next) return;
    const before = state.doc;
    state.doc = next;
    state.lastEditAt = 0;
    afterEdit(before, true);
  }

  function applyResult(r, rebuild) {
    if (r.error) { toast(r.error, 'bad'); return false; }
    edit(() => r.doc, { rebuild });
    return true;
  }

  // ---------- rendering: everything ----------
  function renderAll() {
    renderToolbar();
    renderFacts();
    renderResults();
    renderCanvas();
    renderInspectorNow();
    renderBottom();
  }

  // ---------- toolbar ----------
  function renderToolbar() {
    const t = $('#toolbar');
    const doc = state.doc;
    const dirty = isDirty();
    const canEdit = !state.readOnly;

    const versionOpts = state.versions.map((v) => h('option', { value: v.version, selected: v.version === doc.version && !dirty }, 'v' + v.version));
    const picker = state.versions.length
      ? h('select', {
          title: 'Open a saved version',
          onchange: (e) => openVersion(e.target.value),
        }, !state.versions.some((v) => v.version === doc.version) || dirty
          ? h('option', { value: '', selected: true }, dirty ? `v${doc.version} (edited)` : `v${doc.version} (unsaved)`)
          : null, versionOpts)
      : h('span', { class: 'badge' }, 'v' + doc.version);

    const problems = state.problems.length;
    const chip = problems
      ? h('span', { class: 'chip bad', title: 'Show problems', onclick: () => setTab('problems') }, `${problems} problem${problems > 1 ? 's' : ''}`)
      : state.warnings.length
        ? h('span', { class: 'chip warn', title: 'Show warnings', onclick: () => setTab('problems') }, `valid · ${state.warnings.length} warning${state.warnings.length > 1 ? 's' : ''}`)
        : h('span', { class: 'chip ok' }, 'valid');

    rc(t, 
      h('span', { class: 'brand' }, 'Meridian'),
      h('span', { class: 'name' }, doc.name),
      picker,
      h('span', { class: 'digest', title: state.digest }, state.digest ? state.digest.slice(0, 15) + '…' : ''),
      dirty ? h('span', { class: 'chip dirty' }, 'unsaved changes') : null,
      chip,
      h('span', { class: 'sep' }),
      canEdit ? h('button', { class: state.edit ? 'on' : '', onclick: toggleEdit, title: 'Turn editing on or off' }, state.edit ? 'Editing' : 'Edit') : h('span', { class: 'badge' }, 'read only'),
      state.edit ? h('button', { onclick: addNodeClicked, title: 'Add a node' }, '+ Node') : null,
      state.edit ? h('button', { class: state.connect ? 'on' : '', onclick: toggleConnect, title: 'Click a source node, then a target node' }, 'Connect') : null,
      state.edit ? h('button', { onclick: undo, disabled: !state.history.canUndo, title: 'Undo (Ctrl/Cmd+Z)' }, 'Undo') : null,
      state.edit ? h('button', { onclick: redo, disabled: !state.history.canRedo, title: 'Redo (Shift+Ctrl/Cmd+Z)' }, 'Redo') : null,
      h('span', { class: 'spacer' }),
      state.canSave ? h('button', { class: 'primary', onclick: saveVersion, disabled: problems > 0 || !dirty, title: 'Save as a new immutable version' }, 'Save version…') : null,
      state.canWrite ? h('button', { onclick: writeFile, disabled: problems > 0 || !dirty, title: 'Overwrite ' + state.filePath }, 'Write ' + state.filePath) : null,
      h('button', { onclick: downloadJSON, title: 'Download the document as JSON' }, 'Download JSON'),
      h('button', { onclick: exportSVG, title: 'Download the drawing as SVG' }, 'Export SVG'),
    );
  }

  function toggleEdit() {
    state.edit = !state.edit;
    state.connect = null;
    renderToolbar();
    renderInspectorNow();
    renderHint();
  }

  function toggleConnect() {
    state.connect = state.connect ? null : { from: null };
    renderToolbar();
    renderHint();
    renderCanvas();
  }

  function renderHint() {
    const hint = $('#hint');
    $('#stage').classList.toggle('connecting', !!state.connect);
    if (state.connect) {
      hint.hidden = false;
      hint.textContent = state.connect.from ? `From "${state.connect.from}": click the target node (Esc to cancel)` : 'Click the source node (Esc to cancel)';
    } else hint.hidden = true;
  }

  function addNodeClicked() {
    const id = prompt('Name of the new node', 'new_node');
    if (id === null) return;
    const r = M.addNode(state.doc, id);
    edit(() => r.doc, { rebuild: true });
    state.sel = { type: 'node', id: r.id };
    renderCanvas();
    renderInspectorNow();
  }

  async function openVersion(version) {
    if (!version) return;
    if (isDirty() && !confirm('Discard your unsaved changes and open version ' + version + '?')) { renderToolbar(); return; }
    const r = await api(`/api/document?name=${encodeURIComponent(state.doc.name)}&ref=${encodeURIComponent(version)}`);
    if (!r.ok) { toast((r.data.errors || ['could not open version']).join('; '), 'bad'); renderToolbar(); return; }
    state.doc = r.data.document;
    state.baseline = M.clone(r.data.document);
    state.history.clear();
    state.sel = { type: 'graph' };
    state.highlight = null;
    loadFacts();
    renderAll();
    fit();
    scheduleCheck(0);
    toast('Opened version ' + version, 'ok');
  }

  async function saveVersion() {
    const version = prompt('Version label for this save (saved versions are immutable)', M.nextVersion(state.doc.version));
    if (!version) return;
    const doc = { ...M.clone(state.doc), version: version.trim() };
    const r = await api('/api/save', { document: doc });
    if (!r.ok) { toast((r.data.errors || ['save failed']).join('; '), 'bad'); return; }
    state.doc = doc;
    state.baseline = M.clone(doc);
    state.digest = r.data.digest;
    const st = await api('/api/state');
    if (st.ok) state.versions = st.data.versions || [];
    toast(`Saved version ${doc.version}`, 'ok');
    renderAll();
    scheduleCheck(0);
  }

  async function writeFile() {
    if (!confirm('Overwrite ' + state.filePath + ' with the current graph?')) return;
    const r = await api('/api/write-file', { document: state.doc });
    if (!r.ok) { toast((r.data.errors || ['write failed']).join('; '), 'bad'); return; }
    state.baseline = M.clone(state.doc);
    toast('Wrote ' + r.data.file + '. Commit it when you are happy.', 'ok');
    renderToolbar();
    scheduleCheck(0);
  }

  function download(name, text, type) {
    const a = h('a', { href: URL.createObjectURL(new Blob([text], { type })), download: name });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  }
  function downloadJSON() { download(`${state.doc.name}-v${state.doc.version}.json`, JSON.stringify(state.doc, null, 2) + '\n', 'application/json'); }

  async function exportSVG() {
    const L = state.layout;
    const css = await (await fetch('style.css')).text();
    const svg = $('#canvas').cloneNode(true);
    svg.setAttribute('xmlns', SVGNS);
    svg.setAttribute('width', L.width);
    svg.setAttribute('height', L.height);
    svg.setAttribute('viewBox', `0 0 ${L.width} ${L.height}`);
    svg.removeAttribute('id');
    svg.querySelector('#viewport').removeAttribute('transform');
    svg.querySelector('#viewport').removeAttribute('id');
    svg.insertBefore(s('style', {}, css), svg.firstChild);
    download(`${state.doc.name}-v${state.doc.version}.svg`, new XMLSerializer().serializeToString(svg), 'image/svg+xml');
  }

  // ---------- facts and results (left panel) ----------
  function renderFacts() {
    renderLeft();
  }

  function renderLeft() {
    const left = $('#left');
    const schema = state.doc.schema || {};
    const names = Object.keys(schema).sort();
    const form = names.length
      ? names.map((name) => factField(name, schema[name]))
      : [h('p', { class: 'note' }, 'This graph declares no facts. Add some under Graph settings > Facts.')];

    rc(left, 
      h('h3', {}, 'Try facts'),
      state.weightSets.length
        ? h('label', { class: 'field' }, h('span', { class: 'lbl' }, 'Weight set'),
            h('select', { onchange: (e) => { state.weightSet = e.target.value; scheduleCheck(0); } },
              h('option', { value: '', selected: !state.weightSet }, 'graph defaults'),
              state.weightSets.map((w) => h('option', { value: w.key, selected: state.weightSet === w.key }, w.key))))
        : null,
      ...form,
      h('p', { class: 'note' }, 'Leave a field blank to leave that fact out.'),
      h('div', { id: 'results' }),
    );
    renderResults();
  }

  function factField(name, type) {
    const v = state.facts[name];
    let control;
    if (type === 'bool') {
      control = h('input', { type: 'checkbox', checked: v === true, onchange: (e) => setFact(name, e.target.checked) });
      return h('label', { class: 'field row check' }, control, h('span', {}, `${name} `, h('span', { class: 'badge' }, type)));
    }
    if (type === 'int' || type === 'double') {
      control = h('input', { type: 'text', inputmode: 'decimal', value: v ?? '', placeholder: type, oninput: (e) => setFact(name, e.target.value) });
    } else if (type === 'string') {
      control = h('input', { type: 'text', value: v ?? '', oninput: (e) => setFact(name, e.target.value) });
    } else {
      control = h('input', { type: 'text', class: 'mono', value: v ?? '', placeholder: type === 'map' ? '{"k": 1}' : '["a", "b"]', oninput: (e) => setFact(name, e.target.value) });
    }
    return h('label', { class: 'field' }, h('span', { class: 'lbl' }, `${name} `, h('span', { class: 'badge' }, type)), control);
  }

  function setFact(name, value) {
    state.facts[name] = value;
    saveFacts();
    scheduleCheck(250);
  }

  function renderResults() {
    const box = $('#results');
    if (!box) return;
    const r = state.result;
    const children = [];
    if (state.factProblems.length) children.push(...state.factProblems.map((p) => h('p', { class: 'warn-text' }, p)));
    if (state.evalError) children.push(h('p', { class: 'err-text' }, state.evalError));
    if (state.problems.length) children.push(h('p', { class: 'err-text' }, 'Fix the problems to see results.'));
    if (r) {
      children.push(h('h3', {}, 'Do next'));
      children.push(r.next.length
        ? h('ul', { class: 'list' }, r.next.map((n, i) => h('li', {
            class: isActive('root', i) ? 'active' : '',
            title: 'Highlight everything this opens',
            onclick: () => highlightRoot(i),
          }, h('span', {}, `${i + 1}. ${n.id}`), h('span', { class: 'score' }, fmt(n.best)))))
        : h('p', { class: 'empty' }, 'Nothing applies to these facts.'));
      children.push(h('h3', {}, 'Paths'));
      children.push(r.paths.length
        ? h('ul', { class: 'list' }, r.paths.map((p, i) => h('li', {
            class: isActive('path', i) ? 'active' : '',
            onclick: () => highlightPath(i),
          }, h('span', { class: 'path' }, p.ids.join(' → ')), h('span', { class: 'score' }, fmt(p.score)))))
        : h('p', { class: 'empty' }, 'No paths.'));
      if (r.weight_set) children.push(h('p', { class: 'note' }, 'Using weight set ' + r.weight_set.name + '@' + r.weight_set.version));
    }
    rc(box, ...children);
  }

  const isActive = (kind, i) => state.highlight && state.highlight.kind === kind && state.highlight.i === i;

  function highlightRoot(i) {
    if (isActive('root', i)) { state.highlight = null; } else {
      const nodes = new Set();
      const edges = new Set();
      (function walk(t) {
        nodes.add(t.id);
        for (const c of t.children || []) { edges.add(t.id + '>' + c.id); walk(c); }
      })(state.result.forest[i]);
      state.highlight = { kind: 'root', i, nodes, edges };
    }
    renderResults();
    renderCanvas();
  }

  function highlightPath(i) {
    if (isActive('path', i)) { state.highlight = null; } else {
      const ids = state.result.paths[i].ids;
      const edges = new Set();
      for (let k = 0; k + 1 < ids.length; k++) edges.add(ids[k] + '>' + ids[k + 1]);
      state.highlight = { kind: 'path', i, nodes: new Set(ids), edges };
    }
    renderResults();
    renderCanvas();
  }

  // ---------- canvas ----------
  function nodeStates() {
    const m = {};
    if (!state.result) return m;
    for (const n of state.result.trace.nodes) {
      let cls = 'out';
      if (n.reached) cls = 'reached';
      else if (n.outcome === 'eligible') cls = 'cut';
      else if (n.outcome === 'error') cls = 'err';
      m[n.id] = { cls, outcome: n.outcome, score: n.score, error: n.error };
    }
    return m;
  }

  function edgeLabelText(e) {
    const parts = [];
    if (e.type !== 'next') parts.push(e.type);
    if (e.when) parts.push('if ' + e.when);
    if (e.weight && (e.type === 'next' || e.type === 'boosts')) parts.push('×' + e.weight);
    return trunc(parts.join(' '), 30);
  }

  function edgeFullText(e) {
    return [`${e.from} -${e.type}-> ${e.to}`, e.when ? 'only when ' + e.when : '', e.weight ? (e.type === 'boosts' ? 'factor ' : 'weight ') + e.weight : ''].filter(Boolean).join('\n');
  }

  function renderCanvas() {
    const doc = state.doc;
    const L = layout(doc);
    state.layout = L;
    const vp = $('#viewport');
    const ns = nodeStates();
    const hl = state.highlight;

    const fired = new Map();
    if (state.result) {
      for (const te of state.result.trace.edges || []) {
        const k = `${te.from}>${te.to}>${te.type}`;
        fired.set(k, fired.get(k) || te.fired);
      }
    }

    const labelEls = [];
    const edgeEls = L.edges.map((le) => {
      const e = doc.edges[le.index];
      const key = `${e.from}>${e.to}`;
      let cls = `edge type-${e.type}`;
      if (fired.has(`${key}>${e.type}`) && !fired.get(`${key}>${e.type}`)) cls += ' off';
      if (hl) {
        const on = e.type === 'next' ? hl.edges.has(key) : hl.nodes.has(e.from) && hl.nodes.has(e.to);
        cls += on ? ' hl' : ' dim';
      }
      if (state.sel.type === 'edge' && state.sel.index === le.index) cls += ' selected';
      const label = edgeLabelText(e);
      if (label) {
        labelEls.push(s('g', { class: cls + ' lbl', 'data-edge': le.index },
          s('title', {}, edgeFullText(e)),
          s('text', { class: 'label', x: le.lx, y: le.ly + 3 }, label)));
      }
      return s('g', { class: cls, 'data-edge': le.index },
        s('title', {}, edgeFullText(e)),
        s('path', { class: 'hit', d: le.d }),
        s('path', { class: 'line', d: le.d }));
    });

    const nodeEls = (doc.nodes || []).map((n) => {
      const p = L.nodes[n.id];
      const st = ns[n.id];
      let cls = 'node';
      if (st) cls += ' ' + st.cls;
      if (hl && !hl.nodes.has(n.id)) cls += ' dim';
      if (state.sel.type === 'node' && state.sel.id === n.id) cls += ' selected';
      if (state.connect && state.connect.from === n.id) cls += ' from';
      let sub = n.kind || '';
      if (st && st.outcome === 'eligible') sub = `score ${fmt(st.score)}`;
      else if (st && st.outcome === 'not_applicable') sub = 'not applicable';
      else if (st && st.outcome === 'below_min_score') sub = 'below min score';
      else if (st && st.outcome === 'error') sub = /no such attribute|undeclared/.test(st.error || '') ? 'missing fact' : 'error';
      const tip = [n.id, n.kind, st ? st.outcome : '', st && st.error ? st.error : ''].filter(Boolean).join(' · ');
      return s('g', { class: cls, 'data-node': n.id, transform: `translate(${p.x},${p.y})` },
        s('title', {}, tip),
        s('rect', { class: 'box', width: NODE_W, height: NODE_H, rx: 9 }),
        n.entry ? s('circle', { class: 'entry-dot', cx: 12, cy: 12, r: 4.5 }) : null,
        s('text', { class: 'id', x: NODE_W / 2, y: sub ? 21 : 29, 'text-anchor': 'middle' }, trunc(n.id, 22)),
        sub ? s('text', { class: 'sub', x: NODE_W / 2, y: 37, 'text-anchor': 'middle' }, trunc(sub, 26)) : null);
    });

    rc(vp, edgeEls, nodeEls, labelEls);
    applyView();
  }

  function applyView() {
    const v = state.view;
    $('#viewport').setAttribute('transform', `translate(${v.x},${v.y}) scale(${v.k})`);
  }

  function fit() {
    const stage = $('#stage').getBoundingClientRect();
    const L = state.layout;
    if (!L || !stage.width) return;
    // Leave room at the bottom for the legend.
    const k = clamp(Math.min((stage.width - 40) / L.width, (stage.height - 110) / L.height), 0.25, 1.2);
    state.view = { k, x: Math.max(10, (stage.width - L.width * k) / 2), y: Math.max(10, (stage.height - 50 - L.height * k) / 2) };
    applyView();
  }

  function zoomAt(px, py, factor) {
    const v = state.view;
    const k = clamp(v.k * factor, 0.2, 3);
    state.view = { k, x: px - (px - v.x) * (k / v.k), y: py - (py - v.y) * (k / v.k) };
    applyView();
  }

  function setupCanvas() {
    const svg = $('#canvas');
    svg.addEventListener('wheel', (e) => {
      e.preventDefault();
      const r = svg.getBoundingClientRect();
      zoomAt(e.clientX - r.left, e.clientY - r.top, Math.exp(-e.deltaY * 0.0015));
    }, { passive: false });

    let drag = null;
    svg.addEventListener('pointerdown', (e) => {
      if (e.button !== 0) return;
      drag = { x: e.clientX, y: e.clientY, vx: state.view.x, vy: state.view.y, moved: false };
    });
    svg.addEventListener('pointermove', (e) => {
      if (!drag) return;
      const dx = e.clientX - drag.x;
      const dy = e.clientY - drag.y;
      if (!drag.moved && Math.hypot(dx, dy) < 4) return;
      if (!drag.moved) { try { svg.setPointerCapture(e.pointerId); } catch (_) {} }
      drag.moved = true;
      svg.classList.add('panning');
      state.view.x = drag.vx + dx;
      state.view.y = drag.vy + dy;
      applyView();
    });
    svg.addEventListener('pointerup', (e) => {
      const wasDrag = drag && drag.moved;
      drag = null;
      svg.classList.remove('panning');
      if (wasDrag) return;
      // Capture is only taken once a pan starts, so e.target is the element under the pointer.
      const t = e.target.closest && e.target.closest('[data-node],[data-edge]') ? e.target : (document.elementFromPoint(e.clientX, e.clientY) || e.target);
      const nodeEl = t.closest('[data-node]');
      const edgeEl = t.closest('[data-edge]');
      if (nodeEl) clickNode(nodeEl.getAttribute('data-node'));
      else if (edgeEl) select({ type: 'edge', index: Number(edgeEl.getAttribute('data-edge')) });
      else { state.connect && state.connect.from ? (state.connect.from = null, renderHint(), renderCanvas()) : select({ type: 'graph' }); }
    });

    $('#zoom-in').addEventListener('click', () => { const r = svg.getBoundingClientRect(); zoomAt(r.width / 2, r.height / 2, 1.25); });
    $('#zoom-out').addEventListener('click', () => { const r = svg.getBoundingClientRect(); zoomAt(r.width / 2, r.height / 2, 0.8); });
    $('#zoom-fit').addEventListener('click', fit);
  }

  function clickNode(id) {
    if (state.connect) {
      if (!state.connect.from) { state.connect.from = id; renderHint(); renderCanvas(); return; }
      const r = M.addEdge(state.doc, { from: state.connect.from, to: id, type: 'next' });
      state.connect = { from: null };
      renderHint();
      if (r.error) { toast(r.error, 'bad'); renderCanvas(); return; }
      edit(() => r.doc, { rebuild: true });
      state.sel = { type: 'edge', index: r.index };
      renderCanvas();
      renderInspectorNow();
      return;
    }
    select({ type: 'node', id });
  }

  function select(sel) {
    state.sel = sel;
    renderCanvas();
    renderInspectorNow();
  }

  // ---------- inspector (right panel) ----------
  let inspectorTimer;
  function renderInspector(soft) {
    // After a background check, refresh only the read-only evaluation info so typing is not interrupted.
    if (soft) {
      const info = $('#eval-info');
      if (info) info.replaceWith(evalInfo());
      return;
    }
    clearTimeout(inspectorTimer);
    inspectorTimer = setTimeout(renderInspectorNow, 0);
  }

  function renderInspectorNow() {
    const right = $('#right');
    const sel = state.sel;
    let body;
    if (sel.type === 'node' && nodeById(sel.id)) body = inspectNode(nodeById(sel.id));
    else if (sel.type === 'edge' && (state.doc.edges || [])[sel.index]) body = inspectEdge(sel.index);
    else body = inspectGraph();
    rc(right, ...body);
  }

  const ro = () => !state.edit;

  function field(label, control, hint) {
    return h('label', { class: 'field' }, h('span', { class: 'lbl' }, label), control, hint ? h('small', {}, hint) : null);
  }

  function textInput(value, onInput, opts) {
    const o = opts || {};
    const i = h('input', { type: 'text', value: value ?? '', placeholder: o.placeholder, class: o.mono ? 'mono' : '', disabled: ro() });
    if (onInput) i.addEventListener('input', () => onInput(i.value, i));
    if (o.onChange) i.addEventListener('change', () => o.onChange(i.value, i));
    return i;
  }

  function areaInput(value, onInput, rows) {
    const a = h('textarea', { class: 'mono', rows: rows || 2, disabled: ro() });
    a.value = value ?? '';
    a.addEventListener('input', () => onInput(a.value, a));
    return a;
  }

  function selectInput(options, value, onChange) {
    return h('select', { disabled: ro(), onchange: (e) => onChange(e.target.value) },
      options.map((o) => h('option', { value: o, selected: o === value }, o === '' ? '(none)' : o)));
  }

  // kvEditor edits a string map (weights, effects, schema) as rows.
  function kvEditor(opts) {
    const { obj, onChange, keyOptions, valOptions, newKey, newVal, mono, keyHint } = opts;
    const entries = Object.entries(obj || {});
    const rows = entries.map(([k, v]) => {
      const keyCtl = keyOptions
        ? selectInput(keyOptions, k, (nk) => onChange(renameKey(obj, k, nk), true))
        : textInput(k, null, { mono, onChange: (nk) => {
            if (nk === k) return;
            if (!nk.trim()) { toast('name cannot be empty', 'bad'); renderInspectorNow(); return; }
            if (nk in obj) { toast(`"${nk}" is already used`, 'bad'); renderInspectorNow(); return; }
            onChange(renameKey(obj, k, nk.trim()), true);
          } });
      const valCtl = valOptions
        ? selectInput(valOptions, v, (nv) => onChange({ ...obj, [k]: nv }, false))
        : textInput(v, (nv) => onChange({ ...obj, [k]: nv }, false), { mono: true });
      return h('div', { class: 'row' }, keyCtl, valCtl,
        state.edit ? h('button', { class: 'icon danger', title: 'Remove', onclick: () => { const o = { ...obj }; delete o[k]; onChange(o, true); } }, '×') : null);
    });
    return h('div', {}, rows, state.edit ? h('button', { class: 'kv-add', onclick: () => {
      let k = newKey(obj);
      onChange({ ...obj, [k]: newVal(k) }, true);
    } }, '+ add') : null, keyHint ? h('small', { class: 'note' }, keyHint) : null);
  }

  function renameKey(obj, from, to) {
    const out = {};
    for (const [k, v] of Object.entries(obj)) out[k === from ? to : k] = v;
    return out;
  }

  function uniqueKey(obj, base) {
    if (!(base in obj)) return base;
    for (let i = 2; ; i++) if (!((base + '_' + i) in obj)) return base + '_' + i;
  }

  function evalInfo() {
    const box = h('div', { id: 'eval-info' });
    if (state.sel.type === 'node' && state.result) {
      const tn = state.result.trace.nodes.find((n) => n.id === state.sel.id);
      if (tn) {
        box.append(
          h('h3', {}, 'With the facts on the left'),
          h('p', {}, h('span', { class: 'badge ' + (tn.reached ? 'ok' : tn.outcome === 'eligible' ? 'warn' : tn.outcome === 'error' ? 'bad' : '') }, tn.reached ? 'reached' : tn.outcome === 'eligible' ? 'eligible, cut by depth/beam' : tn.outcome.replaceAll('_', ' ')),
            tn.outcome === 'eligible' ? ` score ${fmt(tn.score)}` : ''),
          tn.error ? h('p', { class: 'err-text' }, tn.error) : null,
          tn.weights ? h('p', { class: 'note mono' }, Object.entries(tn.weights).map(([k, v]) => `${k}=${fmt(v)}`).join('  ')) : null,
          state.doc.nodes.find((n) => n.id === tn.id && n.effects) && !tn.reached ? h('p', { class: 'note' }, 'Outcomes describe the initial facts. With effects, a node can become available later on a path.') : null,
        );
      }
    }
    return box;
  }

  function inspectNode(n) {
    const id = n.id;
    const patch = (p, rebuild) => edit((d) => M.updateNode(d, id, p), { rebuild });
    const incident = (state.doc.edges || []).map((e, i) => ({ e, i })).filter(({ e }) => e.from === id || e.to === id);
    const schemaFacts = Object.keys(state.doc.schema || {}).sort();
    let payloadText = n.payload === undefined ? '' : JSON.stringify(n.payload, null, 2);
    const payloadErr = h('div', { class: 'err-text', hidden: true }, 'Not valid JSON');

    return [
      h('h3', {}, 'Node'),
      field('id', textInput(id, null, { onChange: (v) => {
        const r = M.renameNode(state.doc, id, v);
        if (r.error) { toast(r.error, 'bad'); renderInspectorNow(); return; }
        edit(() => r.doc, { rebuild: true });
        state.sel = { type: 'node', id: v.trim() };
        renderCanvas();
        renderInspectorNow();
      } })),
      field('kind', textInput(n.kind, (v) => patch({ kind: v }))),
      field('tags', textInput((n.tags || []).join(', '), (v) => patch({ tags: v.split(',').map((x) => x.trim()).filter(Boolean) })), 'comma separated'),
      h('label', { class: 'field row check' },
        h('input', { type: 'checkbox', checked: !!n.entry, disabled: ro(), onchange: (e) => patch({ entry: e.target.checked }) }),
        h('span', {}, 'entry node (can start a path)')),
      field('applies when', areaInput(n.applies_when || '', (v) => patch({ applies_when: v })), 'CEL; empty means always'),
      h('h3', {}, 'Weights'),
      kvEditor({ obj: n.weights || {}, mono: true, newKey: (o) => uniqueKey(o, M.weightDims(state.doc)[0] ? 'dimension' : 'score'), newVal: () => '1',
        onChange: (w, rb) => patch({ weights: w }, rb) }),
      h('p', { class: 'note' }, 'Each value is a number or a CEL expression over the facts.'),
      h('h3', {}, 'Effects'),
      schemaFacts.length
        ? kvEditor({ obj: n.effects || {}, mono: true, keyOptions: schemaFacts, newKey: (o) => schemaFacts.find((f) => !(f in o)) || schemaFacts[0], newVal: (k) => k,
            onChange: (ef, rb) => patch({ effects: ef }, rb) })
        : h('p', { class: 'note' }, 'Declare facts in Graph settings to add effects.'),
      h('p', { class: 'note' }, 'How the facts change if this node is taken. Later steps on the path see the new values.'),
      h('h3', {}, 'Payload'),
      (() => {
        const a = areaInput(payloadText, (v, el) => {
          if (v.trim() === '') { el.classList.remove('invalid'); payloadErr.hidden = true; patch({ payload: undefined }); return; }
          try { const parsed = JSON.parse(v); el.classList.remove('invalid'); payloadErr.hidden = true; patch({ payload: parsed }); } catch (e) { el.classList.add('invalid'); payloadErr.hidden = false; }
        }, 4);
        return a;
      })(),
      payloadErr,
      h('p', { class: 'note' }, 'Opaque JSON returned with the node; Meridian never reads it.'),
      h('h3', {}, 'Connections'),
      incident.length
        ? h('ul', { class: 'list' }, incident.map(({ e, i }) => h('li', { onclick: () => select({ type: 'edge', index: i }) },
            h('span', {}, e.from === id ? `${e.type} → ${e.to}` : `${e.from} → ${e.type}`))))
        : h('p', { class: 'empty' }, 'No edges.'),
      evalInfo(),
      state.edit ? h('p', {}, h('button', { class: 'danger', onclick: () => { if (confirm(`Delete node "${id}" and its edges?`)) { edit((d) => M.removeNode(d, id), { rebuild: true }); state.sel = { type: 'graph' }; renderCanvas(); renderInspectorNow(); } } }, 'Delete node')) : null,
    ];
  }

  function inspectEdge(index) {
    const e = state.doc.edges[index];
    const ids = (state.doc.nodes || []).map((n) => n.id);
    const patch = (p, rebuild) => {
      const r = M.updateEdge(state.doc, index, p);
      if (r.error) { toast(r.error, 'bad'); renderInspectorNow(); return; }
      edit(() => r.doc, { rebuild });
    };
    const usesWeight = e.type === 'next' || e.type === 'boosts';
    const typeHelp = {
      next: 'Taking the source opens the target. Weight multiplies the target’s contribution (blank means 1).',
      requires: 'The target is blocked on a path until the source is on that path. A false condition waives it.',
      excludes: 'The two cannot share a path. Whichever comes first blocks the other.',
      boosts: 'With the source on the path, the target’s score is multiplied by the weight.',
    }[e.type];
    return [
      h('h3', {}, 'Edge'),
      field('from', selectInput(ids, e.from, (v) => patch({ from: v }, true))),
      field('to', selectInput(ids, e.to, (v) => patch({ to: v }, true))),
      field('type', selectInput(EDGE_TYPES, e.type, (v) => patch({ type: v }, true)), typeHelp),
      field('only when', areaInput(e.when || '', (v) => patch({ when: v })), 'CEL; empty means always'),
      usesWeight ? field(e.type === 'boosts' ? 'factor' : 'weight', textInput(e.weight ?? '', (v) => {
        if (v.trim() === '') return patch({ weight: 0 });
        const n = Number(v);
        if (Number.isFinite(n) && n >= 0) patch({ weight: n });
      }, { placeholder: e.type === 'boosts' ? '1.5' : '1' })) : null,
      state.edit ? h('p', {}, h('button', { class: 'danger', onclick: () => { edit((d) => M.removeEdge(d, index), { rebuild: true }); state.sel = { type: 'graph' }; renderCanvas(); renderInspectorNow(); } }, 'Delete edge')) : null,
    ];
  }

  function inspectGraph() {
    const d = state.doc;
    const set = (p, rebuild) => edit((doc) => M.updateGraph(doc, p), { rebuild });
    const st = d.settings || {};
    const num = (key, label, hint) => field(label, textInput(st[key] ?? '', (v) => {
      const n = v.trim() === '' ? 0 : Number(v);
      if (Number.isFinite(n) && n >= 0) set({ settings: { ...st, [key]: n } });
    }, { placeholder: hint }));
    return [
      h('h3', {}, 'Graph'),
      field('name', textInput(d.name, (v) => set({ name: v })), 'Changing the name makes it a different graph'),
      field('version', textInput(d.version, (v) => set({ version: v })), 'Saved versions are immutable'),
      field('description', areaInput(d.description || '', (v) => set({ description: v }), 3)),
      field('scorer', textInput(d.scorer || '', (v) => set({ scorer: v }), { mono: true, placeholder: 'impact / effort' }), 'CEL over the weight names; empty means their sum'),
      h('h3', {}, 'Search settings'),
      num('max_depth', 'max depth', '4'),
      num('beam_width', 'beam width', '5'),
      num('min_score', 'min score', '0'),
      num('depth_discount', 'depth discount', '0.8'),
      num('max_paths', 'max paths', '50'),
      field('aggregate', selectInput(['', 'sum', 'max', 'mean'], st.aggregate || '', (v) => set({ settings: { ...st, aggregate: v } }))),
      h('h3', {}, 'Facts'),
      kvEditor({ obj: d.schema || {}, mono: true, valOptions: FACT_TYPES, newKey: (o) => uniqueKey(o, 'fact'), newVal: () => 'int',
        onChange: (sch, rb) => set({ schema: sch }, rb) }),
      h('p', { class: 'note' }, 'The facts expressions can read. Their types are checked when the graph loads.'),
    ];
  }

  // ---------- bottom panel ----------
  function setTab(t) { state.tab = t; renderBottom(); }

  function renderBottom() {
    const b = $('#bottom');
    const tabs = [
      ['forest', 'Forest'],
      ['trace', 'Trace'],
      ['problems', `Problems${state.problems.length + state.warnings.length ? ` (${state.problems.length + state.warnings.length})` : ''}`],
      ['changes', `Changes${state.diff && !isEmptyDiff(state.diff) ? ' •' : ''}`],
    ];
    const pane = h('div', { class: 'pane' });
    if (state.tab === 'forest') pane.append(forestPane());
    else if (state.tab === 'trace') pane.append(tracePane());
    else if (state.tab === 'problems') pane.append(problemsPane());
    else pane.append(changesPane());
    rc(b, 
      h('div', { class: 'tabs', role: 'tablist' }, tabs.map(([k, label]) => h('button', { class: 'tab' + (state.tab === k ? ' active' : ''), role: 'tab', onclick: () => setTab(k) }, label))),
      pane,
    );
  }

  function forestPane() {
    const r = state.result;
    if (!r) return h('p', { class: 'empty' }, state.problems.length ? 'Fix the problems to see the decision tree.' : 'No result yet.');
    if (!r.forest.length) return h('p', { class: 'empty' }, 'Nothing applies to these facts.');
    const li = (t) => h('li', {},
      h('strong', {}, t.id), ' ',
      h('span', { class: 'badge' }, 'score ' + fmt(t.score)),
      t.boost ? h('span', { class: 'badge ok' }, '×' + fmt(t.boost)) : null,
      ' ', h('span', { class: 'note', style: 'display:inline' }, 'path ' + fmt(t.path_score)),
      t.children && t.children.length ? h('ul', {}, t.children.map(li)) : null);
    return h('ul', { class: 'tree' }, r.forest.map(li));
  }

  function tracePane() {
    const r = state.result;
    if (!r) return h('p', { class: 'empty' }, 'No result yet.');
    const t = r.trace;
    return h('div', {},
      h('table', { class: 't' },
        h('thead', {}, h('tr', {}, ['node', 'outcome', 'weights', 'score', 'in tree'].map((x) => h('th', {}, x)))),
        h('tbody', {}, t.nodes.map((n) => h('tr', {},
          h('td', {}, n.id),
          h('td', {}, h('span', { class: 'badge ' + (n.outcome === 'eligible' ? 'ok' : n.outcome === 'error' ? 'bad' : '') }, n.outcome.replaceAll('_', ' ')), n.error ? h('div', { class: 'err-text' }, n.error) : null),
          h('td', { class: 'mono' }, n.weights ? Object.entries(n.weights).map(([k, v]) => `${k}=${fmt(v)}`).join(' ') : ''),
          h('td', {}, n.outcome === 'eligible' ? fmt(n.score) : ''),
          h('td', {}, n.reached ? 'yes' : '')))),
      ),
      (t.edges || []).length ? h('h3', {}, 'Edge conditions') : null,
      (t.edges || []).length ? h('table', { class: 't' },
        h('thead', {}, h('tr', {}, ['edge', 'type', 'held'].map((x) => h('th', {}, x)))),
        h('tbody', {}, t.edges.map((e) => h('tr', {}, h('td', {}, `${e.from} → ${e.to}`), h('td', {}, e.type), h('td', {}, e.error ? h('span', { class: 'err-text' }, e.error) : e.fired ? 'yes' : 'no'))))) : null,
      (t.warnings || []).length ? h('h3', {}, 'Warnings') : null,
      ...(t.warnings || []).map((w) => h('p', { class: 'warn-text' }, w)),
    );
  }

  function problemsPane() {
    if (!state.problems.length && !state.warnings.length) return h('p', { class: 'empty' }, 'No problems. The graph compiles.');
    return h('div', {},
      ...state.problems.map((p) => h('p', { class: 'err-text mono' }, p)),
      ...state.warnings.map((w) => h('p', { class: 'warn-text' }, w)));
  }

  const isEmptyDiff = (d) => !d || !['nodes_added', 'nodes_removed', 'nodes_changed', 'edges_added', 'edges_removed', 'edges_changed', 'meta'].some((k) => (d[k] || []).length);

  function changesPane() {
    if (!isDirty()) return h('p', { class: 'empty' }, 'No changes since the version you opened.');
    if (!state.diff) return h('p', { class: 'empty' }, state.problems.length ? 'Fix the problems to compare.' : 'Comparing…');
    if (isEmptyDiff(state.diff)) return h('p', { class: 'empty' }, 'Edited, but identical in meaning to the opened version.');
    const d = state.diff;
    const edge = (e) => `${e.from} -${e.type}-> ${e.to}`;
    const group = (title, items, fmtFn, cls) => (items || []).length ? h('div', {}, h('h3', {}, title), h('ul', {}, items.map((x) => h('li', { class: cls }, fmtFn(x))))) : null;
    return h('div', {},
      h('p', { class: 'note' }, `Compared with version ${state.baseline.version} as opened.`),
      group('Nodes added', d.nodes_added, (x) => x), group('Nodes removed', d.nodes_removed, (x) => x), group('Nodes changed', d.nodes_changed, (x) => x),
      group('Edges added', d.edges_added, edge), group('Edges removed', d.edges_removed, edge), group('Edges changed', d.edges_changed, edge),
      group('Graph settings changed', d.meta, (x) => x));
  }

  // ---------- keyboard ----------
  document.addEventListener('keydown', (e) => {
    const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement && document.activeElement.tagName);
    const mod = e.metaKey || e.ctrlKey;
    if (mod && e.key.toLowerCase() === 'z' && !typing && state.edit) { e.preventDefault(); if (e.shiftKey) redo(); else undo(); return; }
    if (e.key === 'Escape' && state.connect) { state.connect = null; renderToolbar(); renderHint(); renderCanvas(); return; }
    if ((e.key === 'Delete' || e.key === 'Backspace') && !typing && state.edit) {
      if (state.sel.type === 'node') { const id = state.sel.id; if (confirm(`Delete node "${id}" and its edges?`)) { edit((d) => M.removeNode(d, id), { rebuild: true }); state.sel = { type: 'graph' }; renderCanvas(); renderInspectorNow(); } }
      else if (state.sel.type === 'edge') { const i = state.sel.index; edit((d) => M.removeEdge(d, i), { rebuild: true }); state.sel = { type: 'graph' }; renderCanvas(); renderInspectorNow(); }
    }
  });

  window.addEventListener('beforeunload', (e) => { if (state.doc && isDirty()) { e.preventDefault(); e.returnValue = ''; } });
  window.addEventListener('resize', () => { if (state.layout) fit(); });

  setupCanvas();
  boot();

  // Exposed for tests only.
  window.__meridian = { state };
})();
