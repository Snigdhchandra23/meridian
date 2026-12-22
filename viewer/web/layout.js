// Layered left-to-right layout for a Meridian graph document. Pure: no DOM.
//
// Flow edges (next, requires, boosts) decide the layers; excludes is drawn
// but does not move anything. Cycles are handled by ignoring the edge that
// closes them when layering, then drawing it as a curve under the nodes.
(function (root) {
  'use strict';

  const NODE_W = 168;
  const NODE_H = 48;
  const GAP_X = 150;
  const GAP_Y = 28;
  const PAD = 40;
  const FLOW = new Set(['next', 'requires', 'boosts']);

  function layout(doc) {
    const ids = (doc.nodes || []).map((n) => n.id).sort();
    const known = new Set(ids);
    const edges = doc.edges || [];

    const succ = new Map(ids.map((id) => [id, []]));
    const pred = new Map(ids.map((id) => [id, []]));
    const seenPair = new Set();
    for (const e of edges) {
      if (!FLOW.has(e.type) || e.from === e.to || !known.has(e.from) || !known.has(e.to)) continue;
      const k = e.from + '\u0000' + e.to;
      if (seenPair.has(k)) continue;
      seenPair.add(k);
      succ.get(e.from).push(e.to);
    }
    for (const id of ids) succ.get(id).sort();

    // Find edges that close a cycle (depth-first, deterministic order).
    const mark = new Map();
    const back = new Set();
    const finish = [];
    const startOrder = ids
      .filter((id) => ![...succ.entries()].some(([, ts]) => ts.includes(id)))
      .concat(ids);
    function visit(id) {
      mark.set(id, 1);
      for (const to of succ.get(id)) {
        if (!mark.has(to)) visit(to);
        else if (mark.get(to) === 1) back.add(id + '\u0000' + to);
      }
      mark.set(id, 2);
      finish.push(id);
    }
    for (const id of startOrder) if (!mark.has(id)) visit(id);

    const dagSucc = new Map(ids.map((id) => [id, []]));
    for (const id of ids) {
      for (const to of succ.get(id)) {
        if (back.has(id + '\u0000' + to)) continue;
        dagSucc.get(id).push(to);
        pred.get(to).push(id);
      }
    }

    // Longest-path layering over the acyclic edges (reverse finishing order is topological).
    const layerOf = new Map(ids.map((id) => [id, 0]));
    for (const id of finish.slice().reverse()) {
      for (const to of dagSucc.get(id)) {
        layerOf.set(to, Math.max(layerOf.get(to), layerOf.get(id) + 1));
      }
    }
    const nLayers = ids.length ? Math.max(...layerOf.values()) + 1 : 0;
    const layers = Array.from({ length: nLayers }, () => []);
    for (const id of ids) layers[layerOf.get(id)].push(id);

    // Reduce crossings: a few barycenter sweeps.
    const posIn = () => {
      const m = new Map();
      for (const l of layers) l.forEach((id, i) => m.set(id, l.length > 1 ? i / (l.length - 1) : 0.5));
      return m;
    };
    function sweep(neighbours, order) {
      for (const li of order) {
        const pos = posIn();
        const l = layers[li];
        const key = new Map();
        l.forEach((id, i) => {
          const ns = neighbours.get(id);
          key.set(id, ns.length ? ns.reduce((a, n) => a + pos.get(n), 0) / ns.length : pos.get(id));
        });
        l.sort((a, b) => key.get(a) - key.get(b) || l.indexOf(a) - l.indexOf(b) || (a < b ? -1 : 1));
      }
    }
    const down = Array.from({ length: nLayers - 1 }, (_, i) => i + 1);
    const up = Array.from({ length: nLayers - 1 }, (_, i) => nLayers - 2 - i);
    for (let i = 0; i < 4; i++) {
      sweep(pred, down);
      sweep(dagSucc, up);
    }

    // Edges between two nodes in the same layer bulge out to the left, so make room for them.
    let hasSide = false;
    for (const e of edges) {
      if (e.from !== e.to && known.has(e.from) && known.has(e.to) && layerOf.get(e.from) === layerOf.get(e.to)) hasSide = true;
    }
    const X0 = PAD + (hasSide ? 90 : 0);

    // Coordinates.
    const heights = layers.map((l) => l.length * NODE_H + Math.max(0, l.length - 1) * GAP_Y);
    const maxH = Math.max(0, ...heights);
    const nodes = {};
    layers.forEach((l, li) => {
      const x = X0 + li * (NODE_W + GAP_X);
      let y = PAD + (maxH - heights[li]) / 2;
      l.forEach((id, order) => {
        nodes[id] = { id, x, y, w: NODE_W, h: NODE_H, layer: li, order };
        y += NODE_H + GAP_Y;
      });
    });

    // Group parallel edges so they fan out instead of overlapping.
    const groups = new Map();
    edges.forEach((e, i) => {
      if (!nodes[e.from] || !nodes[e.to]) return;
      const k = [e.from, e.to].sort().join('\u0000');
      if (!groups.has(k)) groups.set(k, []);
      groups.get(k).push(i);
    });

    const out = [];
    let extraBottom = 0;
    for (const members of groups.values()) {
      members.forEach((i, k) => {
        const e = edges[i];
        const a = nodes[e.from];
        const b = nodes[e.to];
        const spread = (k - (members.length - 1) / 2) * 20;
        let P;
        let isBack = false;
        let isSide = false;
        if (a === b) {
          const x = a.x + a.w * 0.35;
          const x2 = a.x + a.w * 0.65;
          P = [[x, a.y], [x, a.y - 36 - k * 10], [x2, a.y - 36 - k * 10], [x2, a.y]];
        } else if (b.layer > a.layer && !back.has(e.from + '\u0000' + e.to)) {
          const sy = a.y + a.h / 2 + clamp(spread, -22, 22);
          const ey = b.y + b.h / 2 + clamp(spread, -22, 22);
          const sx = a.x + a.w;
          const c = Math.max(40, (b.x - sx) / 2);
          P = [[sx, sy], [sx + c, sy], [b.x - c, ey], [b.x, ey]];
        } else if (b.layer === a.layer) {
          isSide = true;
          const bulge = clamp(Math.abs(a.y - b.y) * 0.22, 46, 120) + k * 16;
          const sy = a.y + a.h / 2;
          const ey = b.y + b.h / 2;
          P = [[a.x, sy], [a.x - bulge, sy], [b.x - bulge, ey], [b.x, ey]];
        } else {
          isBack = true;
          const dy = 54 + k * 18 + Math.abs(a.layer - b.layer) * 4;
          extraBottom = Math.max(extraBottom, dy);
          const sx = a.x + a.w / 2 + clamp(spread, -20, 20);
          const ex = b.x + b.w / 2 + clamp(spread, -20, 20);
          const sy = a.y + a.h;
          const ey = b.y + b.h;
          P = [[sx, sy], [sx, sy + dy], [ex, ey + dy], [ex, ey]];
        }
        const mid = [
          (P[0][0] + 3 * P[1][0] + 3 * P[2][0] + P[3][0]) / 8,
          (P[0][1] + 3 * P[1][1] + 3 * P[2][1] + P[3][1]) / 8,
        ];
        out.push({
          index: i,
          d: `M${r(P[0][0])},${r(P[0][1])} C${r(P[1][0])},${r(P[1][1])} ${r(P[2][0])},${r(P[2][1])} ${r(P[3][0])},${r(P[3][1])}`,
          lx: r(mid[0]),
          ly: r(mid[1]),
          back: isBack,
          side: isSide,
          self: a === b,
        });
      });
    }
    out.sort((x, y) => x.index - y.index);

    return {
      nodes,
      edges: out,
      width: nLayers ? X0 - PAD + PAD * 2 + nLayers * NODE_W + (nLayers - 1) * GAP_X : PAD * 2,
      height: PAD * 2 + maxH + extraBottom,
    };
  }

  function clamp(v, lo, hi) { return Math.max(lo, Math.min(hi, v)); }
  function r(v) { return Math.round(v * 10) / 10; }

  const api = { layout, NODE_W, NODE_H };
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  else root.MeridianLayout = api;
})(typeof self !== 'undefined' ? self : this);
