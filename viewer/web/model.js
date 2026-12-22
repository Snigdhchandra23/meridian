// Pure edit operations on a Meridian graph document, plus undo history.
// Every function returns a new document and never mutates its input.
(function (root) {
  'use strict';

  const clone = (d) => JSON.parse(JSON.stringify(d));
  const EDGE_TYPES = ['next', 'requires', 'excludes', 'boosts'];

  function isEmpty(v) {
    if (v === undefined || v === null || v === false || v === '') return true;
    if (Array.isArray(v)) return v.length === 0;
    if (typeof v === 'object') return Object.keys(v).length === 0;
    return false;
  }

  // Drop empty optional fields so the document stays minimal (they are omitempty on the server).
  function cleanNode(n) {
    const out = { id: n.id };
    for (const k of Object.keys(n)) {
      if (k === 'id') continue;
      if (k === 'entry') { if (n.entry === true) out.entry = true; continue; }
      if (!isEmpty(n[k])) out[k] = n[k];
    }
    return out;
  }

  function cleanEdge(e) {
    const out = { from: e.from, to: e.to, type: e.type };
    if (e.when) out.when = e.when;
    if (e.weight !== undefined && e.weight !== null && e.weight !== '' && Number(e.weight) !== 0) out.weight = Number(e.weight);
    return out;
  }

  function uniqueId(doc, base) {
    const ids = new Set((doc.nodes || []).map((n) => n.id));
    if (!ids.has(base)) return base;
    for (let i = 2; ; i++) if (!ids.has(`${base}_${i}`)) return `${base}_${i}`;
  }

  function weightDims(doc) {
    const dims = new Set();
    for (const n of doc.nodes || []) for (const d of Object.keys(n.weights || {})) dims.add(d);
    return [...dims].sort();
  }

  // A new node gets weight 1 in every dimension in use, so a scorer such as
  // "impact / effort" does not divide by a missing (zero) dimension.
  function addNode(doc, wantedId) {
    const d = clone(doc);
    const id = uniqueId(d, (wantedId || 'new_node').trim() || 'new_node');
    const dims = weightDims(d);
    const weights = {};
    for (const dim of dims.length ? dims : ['score']) weights[dim] = '1';
    d.nodes = [...(d.nodes || []), { id, kind: 'action', weights }];
    return { doc: d, id };
  }

  function removeNode(doc, id) {
    const d = clone(doc);
    d.nodes = (d.nodes || []).filter((n) => n.id !== id);
    d.edges = (d.edges || []).filter((e) => e.from !== id && e.to !== id);
    if (!d.edges.length) delete d.edges;
    return d;
  }

  function renameNode(doc, from, to) {
    to = (to || '').trim();
    if (!to) return { doc, error: 'id cannot be empty' };
    if (to === from) return { doc };
    if ((doc.nodes || []).some((n) => n.id === to)) return { doc, error: `a node named "${to}" already exists` };
    const d = clone(doc);
    for (const n of d.nodes) if (n.id === from) n.id = to;
    for (const e of d.edges || []) {
      if (e.from === from) e.from = to;
      if (e.to === from) e.to = to;
    }
    return { doc: d };
  }

  function updateNode(doc, id, patch) {
    const d = clone(doc);
    d.nodes = d.nodes.map((n) => (n.id === id ? cleanNode({ ...n, ...patch, id: n.id }) : n));
    return d;
  }

  function addEdge(doc, edge) {
    const e = cleanEdge(edge);
    if (e.from === e.to && e.type !== 'next') return { doc, error: `${e.type} edge cannot point at itself` };
    if ((doc.edges || []).some((x) => x.from === e.from && x.to === e.to && x.type === e.type)) {
      return { doc, error: `there is already a ${e.type} edge from ${e.from} to ${e.to}` };
    }
    if (e.type === 'boosts' && !e.weight) e.weight = 1.5;
    const d = clone(doc);
    d.edges = [...(d.edges || []), e];
    return { doc: d, index: d.edges.length - 1 };
  }

  function updateEdge(doc, index, patch) {
    const merged = cleanEdge({ ...doc.edges[index], ...patch });
    if (merged.type === 'requires' || merged.type === 'excludes') delete merged.weight;
    if (merged.type === 'boosts' && !merged.weight) merged.weight = 1.5;
    const dup = (doc.edges || []).some((x, i) => i !== index && x.from === merged.from && x.to === merged.to && x.type === merged.type);
    if (dup) return { doc, error: `there is already a ${merged.type} edge from ${merged.from} to ${merged.to}` };
    if (merged.from === merged.to && merged.type !== 'next') return { doc, error: `${merged.type} edge cannot point at itself` };
    const d = clone(doc);
    d.edges[index] = merged;
    return { doc: d };
  }

  function removeEdge(doc, index) {
    const d = clone(doc);
    d.edges.splice(index, 1);
    if (!d.edges.length) delete d.edges;
    return d;
  }

  function updateGraph(doc, patch) {
    const d = { ...clone(doc), ...clone(patch) };
    if (patch.settings) {
      const s = {};
      for (const [k, v] of Object.entries(d.settings)) if (!isEmpty(v) && v !== 0) s[k] = v;
      d.settings = s;
    }
    for (const k of ['description', 'scorer']) if (isEmpty(d[k])) delete d[k];
    if (d.schema && isEmpty(d.schema)) delete d.schema;
    if (d.settings && isEmpty(d.settings)) delete d.settings;
    return d;
  }

  function nextVersion(v) {
    const m = /^(.*?)(\d+)$/.exec(v || '');
    if (!m) return (v || '1') + '.1';
    return m[1] + String(Number(m[2]) + 1).padStart(m[2].length, '0');
  }

  // Facts: the form keeps raw strings; blank means "not provided".
  function factsPayload(schema, raw) {
    const facts = {};
    const problems = [];
    for (const [name, type] of Object.entries(schema || {})) {
      const v = raw[name];
      if (type === 'bool') { facts[name] = v === true || v === 'true'; continue; }
      if (v === undefined || v === null || String(v).trim() === '') continue;
      if (type === 'int' || type === 'double') {
        const n = Number(v);
        if (!Number.isFinite(n)) { problems.push(`${name}: enter a number`); continue; }
        if (type === 'int' && !Number.isInteger(n)) { problems.push(`${name}: enter a whole number`); continue; }
        facts[name] = n;
      } else if (type === 'string') {
        facts[name] = String(v);
      } else {
        try { facts[name] = JSON.parse(v); } catch (e) { problems.push(`${name}: not valid JSON`); }
      }
    }
    return { facts, problems };
  }

  function defaultFacts(schema, previous) {
    const out = {};
    for (const [name, type] of Object.entries(schema || {})) {
      if (previous && previous[name] !== undefined) out[name] = previous[name];
      else if (type === 'bool') out[name] = false;
      else if (type === 'int' || type === 'double') out[name] = '0';
      else out[name] = '';
    }
    return out;
  }

  // Undo history of whole documents. Callers push the document as it was
  // before an edit; edits made close together are coalesced by the caller.
  class History {
    constructor(limit = 100) { this.past = []; this.future = []; this.limit = limit; }
    push(doc) {
      this.past.push(clone(doc));
      if (this.past.length > this.limit) this.past.shift();
      this.future = [];
    }
    undo(current) {
      if (!this.past.length) return null;
      this.future.push(clone(current));
      return this.past.pop();
    }
    redo(current) {
      if (!this.future.length) return null;
      this.past.push(clone(current));
      return this.future.pop();
    }
    get canUndo() { return this.past.length > 0; }
    get canRedo() { return this.future.length > 0; }
    clear() { this.past = []; this.future = []; }
  }

  const api = {
    EDGE_TYPES, clone, cleanNode, cleanEdge, uniqueId, weightDims, addNode, removeNode, renameNode,
    updateNode, addEdge, updateEdge, removeEdge, updateGraph, nextVersion, factsPayload, defaultFacts, History,
  };
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  else root.MeridianModel = api;
})(typeof self !== 'undefined' ? self : this);
