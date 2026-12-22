const test = require('node:test');
const assert = require('node:assert/strict');
const M = require('../web/model.js');

const base = () => ({
  name: 'g', version: '2', schema: { x: 'int', f: 'double', b: 'bool', tags: 'list<string>' },
  nodes: [
    { id: 'a', entry: true, weights: { impact: '10', effort: '2' } },
    { id: 'b', weights: { impact: '5', effort: '1' } },
  ],
  edges: [{ from: 'a', to: 'b', type: 'next', weight: 0.8 }],
});

test('operations never mutate their input', () => {
  const d = base();
  const snapshot = JSON.stringify(d);
  M.addNode(d); M.removeNode(d, 'a'); M.renameNode(d, 'a', 'z'); M.updateNode(d, 'a', { kind: 'k' });
  M.addEdge(d, { from: 'b', to: 'a', type: 'next' }); M.updateEdge(d, 0, { when: 'x > 1' }); M.removeEdge(d, 0);
  M.updateGraph(d, { scorer: 'impact / effort' });
  assert.equal(JSON.stringify(d), snapshot);
});

test('new node copies the weight dimensions in use', () => {
  const { doc, id } = M.addNode(base());
  assert.equal(id, 'new_node');
  assert.deepEqual(doc.nodes.at(-1).weights, { effort: '1', impact: '1' });
  assert.equal(M.addNode(doc).id, 'new_node_2');
});

test('new node in an empty graph gets a score weight', () => {
  assert.deepEqual(M.addNode({ name: 'g', version: '1', nodes: [] }).doc.nodes[0].weights, { score: '1' });
});

test('removing a node removes its edges, and the edges key when none are left', () => {
  const d = M.removeNode(base(), 'a');
  assert.equal(d.nodes.length, 1);
  assert.equal('edges' in d, false);
});

test('rename updates edges and rejects duplicates and empties', () => {
  const r = M.renameNode(base(), 'a', 'start');
  assert.equal(r.doc.edges[0].from, 'start');
  assert.match(M.renameNode(base(), 'a', 'b').error, /already exists/);
  assert.match(M.renameNode(base(), 'a', '  ').error, /empty/);
  assert.equal(M.renameNode(base(), 'a', 'a').doc.nodes[0].id, 'a');
});

test('update drops empty optional fields', () => {
  const d = M.updateNode(base(), 'a', { entry: false, kind: '', tags: [], applies_when: 'x > 1', effects: {} });
  const a = d.nodes[0];
  assert.equal('entry' in a, false);
  assert.equal('kind' in a, false);
  assert.equal('tags' in a, false);
  assert.equal(a.applies_when, 'x > 1');
  assert.equal('effects' in a, false);
  assert.deepEqual(a.weights, { impact: '10', effort: '2' });
});

test('edge rules mirror the server: no duplicates, no self requires, boosts get a factor', () => {
  assert.match(M.addEdge(base(), { from: 'a', to: 'b', type: 'next' }).error, /already/);
  assert.match(M.addEdge(base(), { from: 'a', to: 'a', type: 'requires' }).error, /itself/);
  assert.equal(M.addEdge(base(), { from: 'a', to: 'a', type: 'next' }).error, undefined);
  const r = M.addEdge(base(), { from: 'a', to: 'b', type: 'boosts' });
  assert.equal(r.doc.edges[r.index].weight, 1.5);
});

test('changing an edge to requires drops its weight; to boosts adds one', () => {
  const asRequires = M.updateEdge(base(), 0, { type: 'requires' }).doc.edges[0];
  assert.equal('weight' in asRequires, false);
  const asBoost = M.updateEdge(M.updateEdge(base(), 0, { weight: 0 }).doc, 0, { type: 'boosts' }).doc.edges[0];
  assert.equal(asBoost.weight, 1.5);
});

test('updateEdge refuses to create a duplicate', () => {
  let d = M.addEdge(base(), { from: 'a', to: 'b', type: 'requires' }).doc;
  assert.match(M.updateEdge(d, 1, { type: 'next' }).error, /already/);
});

test('settings with zero or empty values are removed', () => {
  const d = M.updateGraph(base(), { settings: { max_depth: 3, beam_width: 0, aggregate: '' } });
  assert.deepEqual(d.settings, { max_depth: 3 });
  assert.equal('settings' in M.updateGraph(d, { settings: { max_depth: 0 } }), false);
});

test('nextVersion', () => {
  assert.equal(M.nextVersion('2'), '3');
  assert.equal(M.nextVersion('v9'), 'v10');
  assert.equal(M.nextVersion('1.4'), '1.5');
  assert.equal(M.nextVersion('007'), '008');
  assert.equal(M.nextVersion('beta'), 'beta.1');
});

test('factsPayload: blanks are omitted, types are checked', () => {
  const schema = { x: 'int', f: 'double', b: 'bool', s: 'string', tags: 'list<string>' };
  const ok = M.factsPayload(schema, { x: '3', f: '', b: true, s: 'hi', tags: '["a"]' });
  assert.deepEqual(ok.facts, { x: 3, b: true, s: 'hi', tags: ['a'] });
  assert.deepEqual(ok.problems, []);
  const bad = M.factsPayload(schema, { x: '1.5', f: 'abc', tags: '[oops' });
  assert.equal(bad.problems.length, 3);
});

test('history: undo, redo, and a new edit clears redo', () => {
  const h = new M.History();
  h.push({ v: 1 }); h.push({ v: 2 });
  assert.deepEqual(h.undo({ v: 3 }), { v: 2 });
  assert.deepEqual(h.redo({ v: 2 }), { v: 3 });
  h.undo({ v: 3 });
  h.push({ v: 9 });
  assert.equal(h.canRedo, false);
  assert.equal(new M.History().undo({}), null);
});

test('numeric facts default to 0 so a first view is not a wall of errors; saved values are kept', () => {
  const schema = { n: 'int', d: 'double', b: 'bool', s: 'string', l: 'list<string>' };
  assert.deepEqual(M.defaultFacts(schema), { n: '0', d: '0', b: false, s: '', l: '' });
  assert.deepEqual(M.defaultFacts(schema, { n: '5', gone: 'x' }), { n: '5', d: '0', b: false, s: '', l: '' });
});
