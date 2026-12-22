const test = require('node:test');
const assert = require('node:assert/strict');
const { layout, NODE_W, NODE_H } = require('../web/layout.js');

const n = (id) => ({ id });
const e = (from, to, type = 'next') => ({ from, to, type });

function overlaps(a, b) {
  return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
}

test('chain gets increasing layers', () => {
  const L = layout({ nodes: [n('a'), n('b'), n('c')], edges: [e('a', 'b'), e('b', 'c')] });
  assert.deepEqual([L.nodes.a.layer, L.nodes.b.layer, L.nodes.c.layer], [0, 1, 2]);
  assert.ok(L.nodes.a.x < L.nodes.b.x && L.nodes.b.x < L.nodes.c.x);
});

test('diamond puts the join after both branches', () => {
  const L = layout({ nodes: ['a', 'b', 'c', 'd'].map(n), edges: [e('a', 'b'), e('a', 'c'), e('b', 'd'), e('c', 'd')] });
  assert.equal(L.nodes.d.layer, 2);
  assert.equal(L.nodes.b.layer, L.nodes.c.layer);
});

test('long path pushes a node further right than its other predecessor', () => {
  const L = layout({ nodes: ['a', 'b', 'c', 'd'].map(n), edges: [e('a', 'b'), e('b', 'c'), e('c', 'd'), e('a', 'd')] });
  assert.equal(L.nodes.d.layer, 3);
});

test('a cycle terminates, the closing edge is drawn as a back edge', () => {
  const L = layout({ nodes: ['a', 'b', 'c'].map(n), edges: [e('a', 'b'), e('b', 'c'), e('c', 'a')] });
  assert.deepEqual([L.nodes.a.layer, L.nodes.b.layer, L.nodes.c.layer], [0, 1, 2]);
  assert.equal(L.edges.find((x) => x.index === 2).back, true);
  assert.equal(L.edges.find((x) => x.index === 0).back, false);
});

test('a cycle with no entry point still lays out', () => {
  const L = layout({ nodes: [n('f'), n('g')], edges: [e('f', 'g'), e('g', 'f')] });
  assert.equal(Object.keys(L.nodes).length, 2);
  assert.ok(L.edges.every((x) => x.d.startsWith('M')));
});

test('no two nodes overlap and everything is inside the bounds', () => {
  const nodes = Array.from({ length: 14 }, (_, i) => n('n' + i));
  const edges = [];
  for (let i = 0; i < 14; i++) for (const j of [(i * 3 + 1) % 14, (i * 5 + 2) % 14]) if (i !== j) edges.push(e('n' + i, 'n' + j));
  const L = layout({ nodes, edges });
  const all = Object.values(L.nodes);
  for (let i = 0; i < all.length; i++) {
    assert.ok(all[i].x + NODE_W <= L.width && all[i].y + NODE_H <= L.height);
    for (let j = i + 1; j < all.length; j++) assert.ok(!overlaps(all[i], all[j]), `${all[i].id} overlaps ${all[j].id}`);
  }
});

test('layout is deterministic and independent of node order in the document', () => {
  const doc = { nodes: ['a', 'b', 'c', 'd', 'e'].map(n), edges: [e('a', 'c'), e('b', 'c'), e('c', 'd'), e('c', 'e')] };
  const shuffled = { nodes: ['e', 'c', 'a', 'd', 'b'].map(n), edges: doc.edges };
  assert.deepEqual(layout(doc), layout(doc));
  assert.deepEqual(layout(doc).nodes, layout(shuffled).nodes);
});

test('excludes does not affect layering; requires and boosts do', () => {
  const L = layout({ nodes: ['a', 'b', 'c'].map(n), edges: [e('a', 'b', 'excludes'), e('a', 'c', 'requires')] });
  assert.equal(L.nodes.b.layer, 0);
  assert.equal(L.nodes.c.layer, 1);
});

test('parallel edges between one pair get different curves', () => {
  const L = layout({ nodes: [n('a'), n('b')], edges: [e('a', 'b', 'next'), e('a', 'b', 'boosts'), e('a', 'b', 'requires')] });
  assert.equal(new Set(L.edges.map((x) => x.d)).size, 3);
});

test('self loops, unknown endpoints and empty graphs are safe', () => {
  assert.doesNotThrow(() => layout({ nodes: [], edges: [] }));
  const L = layout({ nodes: [n('a')], edges: [e('a', 'a'), e('a', 'ghost')] });
  assert.equal(L.edges.length, 1);
  assert.equal(L.edges[0].self, true);
});

test('an edge between two nodes in one layer bulges left instead of crossing the nodes between them', () => {
  // a, b, c share layer 0; the excludes edge joins the outer two with b between them.
  const L = layout({ nodes: ['a', 'b', 'c'].map(n), edges: [e('a', 'c', 'excludes')] });
  const edge = L.edges[0];
  assert.equal(edge.side, true);
  assert.equal(edge.back, false);
  const xs = [...edge.d.matchAll(/(-?\d+(?:\.\d+)?),(-?\d+(?:\.\d+)?)/g)].map((m) => Number(m[1]));
  const left = Math.min(...Object.values(L.nodes).map((nn) => nn.x));
  assert.ok(Math.min(...xs) < left, 'the curve must swing out to the left of the column');
  assert.ok(Math.min(...xs) >= 0, 'and stay inside the drawing');
  const L2 = layout({ nodes: ['a', 'b'].map(n), edges: [e('a', 'b')] });
  assert.ok(L.nodes.a.x > L2.nodes.a.x, 'room is made on the left only when a same-layer edge needs it');
});
