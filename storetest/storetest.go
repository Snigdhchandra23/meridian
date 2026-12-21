// Package storetest is the conformance suite for Meridian backends. A backend
// is correct when it passes the suite for each capability it implements:
//
//	storetest.Store(t, newStore)             // required
//	storetest.Versions(t, newStore)          // store.Lister
//	storetest.WeightSets(t, newStore)        // store.WeightSetStore
//	storetest.Decisions(t, newStore)         // store.DecisionLog
//	storetest.Analyzer(t, newStore, analyzer) // analysis.Analyzer
//	storetest.Index(t, newStore, newIndex, dims) // embed.Index
//
// Each constructor must return an empty, isolated backend (a fresh schema or
// database), because the suites reuse the same graph names.
package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/akhiljns/meridian/analysis"
	"github.com/akhiljns/meridian/embed"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
)

var ctx = context.Background()

func doc(name, version string, nodes ...graph.Node) *graph.Document {
	return &graph.Document{Name: name, Version: version, Nodes: nodes}
}

// Store checks store.Store.
func Store[S store.Store](t *testing.T, newStore func(t *testing.T) S) {
	t.Run("put_get_by_version_and_digest", func(t *testing.T) {
		s := newStore(t)
		d := doc("g", "1", graph.Node{ID: "b", Tags: []string{"z", "a"}, Payload: json.RawMessage(`{"k": 1, "a": [1, 2]}`)}, graph.Node{ID: "a", Entry: true})
		d.Edges = []graph.Edge{{From: "a", To: "b", Type: graph.EdgeNext, Weight: 0.5}}
		dg, err := d.Digest()
		if err != nil {
			t.Fatal(err)
		}
		pd, err := s.Put(ctx, d)
		if err != nil || pd != dg {
			t.Fatalf("Put = %q, %v; want digest %q", pd, err, dg)
		}
		for _, ref := range []string{"1", dg} {
			g, err := s.Get(ctx, "g", ref)
			if err != nil {
				t.Fatalf("Get(%q): %v", ref, err)
			}
			gd, err := g.Digest()
			if err != nil || gd != dg {
				t.Errorf("Get(%q) digest = %q, %v; content changed in storage", ref, gd, err)
			}
			if len(g.Nodes) != 2 || len(g.Edges) != 1 {
				t.Errorf("Get(%q) = %d nodes, %d edges", ref, len(g.Nodes), len(g.Edges))
			}
		}
	})

	t.Run("put_is_idempotent_and_immutable", func(t *testing.T) {
		s := newStore(t)
		a := doc("g", "1", graph.Node{ID: "a"})
		d1, err := s.Put(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if d2, err := s.Put(ctx, a); err != nil || d2 != d1 {
			t.Errorf("second identical Put = %q, %v", d2, err)
		}
		if _, err := s.Put(ctx, doc("g", "1", graph.Node{ID: "different"})); !errors.Is(err, store.ErrImmutable) {
			t.Errorf("changed content under same version: err = %v, want ErrImmutable", err)
		}
		g, err := s.Get(ctx, "g", "1")
		if err != nil {
			t.Fatal(err)
		}
		if g.Nodes[0].ID != "a" {
			t.Error("rejected Put must leave the stored version untouched")
		}
	})

	t.Run("not_found", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(ctx, "nope", "1"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown graph: err = %v, want ErrNotFound", err)
		}
		if _, err := s.Put(ctx, doc("g", "1", graph.Node{ID: "a"})); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, "g", "2"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown version: err = %v, want ErrNotFound", err)
		}
		if _, err := s.Get(ctx, "g", "sha256:00"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown digest: err = %v, want ErrNotFound", err)
		}
	})

	t.Run("rejects_invalid_documents", func(t *testing.T) {
		s := newStore(t)
		bad := doc("g", "1", graph.Node{ID: "a"}, graph.Node{ID: "a"})
		if _, err := s.Put(ctx, bad); err == nil {
			t.Error("duplicate node ids must be rejected")
		}
		if _, err := s.Get(ctx, "g", "1"); !errors.Is(err, store.ErrNotFound) {
			t.Error("a rejected document must not be stored")
		}
	})

	t.Run("get_returns_independent_copies", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Put(ctx, doc("g", "1", graph.Node{ID: "a"})); err != nil {
			t.Fatal(err)
		}
		g1 := get(t, s, "g", "1")
		g1.Nodes[0].ID = "mutated"
		g2 := get(t, s, "g", "1")
		if g2.Nodes[0].ID != "a" {
			t.Error("mutating a returned document must not change the store")
		}
	})

	t.Run("two_graphs_do_not_mix", func(t *testing.T) {
		s := newStore(t)
		for _, n := range []string{"g1", "g2"} {
			if _, err := s.Put(ctx, doc(n, "1", graph.Node{ID: n + "-node"})); err != nil {
				t.Fatal(err)
			}
		}
		for _, n := range []string{"g1", "g2"} {
			g := get(t, s, n, "1")
			if g.Nodes[0].ID != n+"-node" {
				t.Errorf("%s returned %q", n, g.Nodes[0].ID)
			}
		}
	})
}

func get(t *testing.T, s store.Store, name, ref string) *graph.Document {
	t.Helper()
	d, err := s.Get(ctx, name, ref)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Versions checks store.Lister.
func Versions[S interface {
	store.Store
	store.Lister
}](t *testing.T, newStore func(t *testing.T) S) {
	s := newStore(t)
	if _, err := s.Versions(ctx, "g"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown graph: err = %v, want ErrNotFound", err)
	}
	d1 := doc("g", "1", graph.Node{ID: "a"})
	d2 := doc("g", "2", graph.Node{ID: "a"}, graph.Node{ID: "b"})
	dg1, err := s.Put(ctx, d1)
	if err != nil {
		t.Fatal(err)
	}
	dg2, err := s.Put(ctx, d2)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := s.Versions(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].Version != "1" || vs[0].Digest != dg1 || vs[1].Version != "2" || vs[1].Digest != dg2 {
		t.Errorf("Versions = %+v, want [1 %s] [2 %s] oldest first", vs, dg1, dg2)
	}
	if vs[0].CreatedAt.IsZero() {
		t.Error("CreatedAt must be set")
	}
}

// WeightSets checks store.WeightSetStore.
func WeightSets[S store.WeightSetStore](t *testing.T, newStore func(t *testing.T) S) {
	s := newStore(t)
	ws := &graph.WeightSet{Graph: "g", Name: "tuned", Version: "1",
		Overrides: map[string]map[string]graph.Weight{"a": {"impact": "50", "effort": "x > 1 ? 2 : 3"}}}
	dg, err := ws.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.PutWeightSet(ctx, ws); err != nil || got != dg {
		t.Fatalf("PutWeightSet = %q, %v; want %q", got, err, dg)
	}
	if got, err := s.PutWeightSet(ctx, ws); err != nil || got != dg {
		t.Errorf("identical second put = %q, %v", got, err)
	}
	got, err := s.GetWeightSet(ctx, "g", "tuned", "1")
	if err != nil {
		t.Fatal(err)
	}
	if gd, _ := got.Digest(); gd != dg {
		t.Errorf("round trip changed the weight set: %+v", got)
	}
	changed := &graph.WeightSet{Graph: "g", Name: "tuned", Version: "1",
		Overrides: map[string]map[string]graph.Weight{"a": {"impact": "51"}}}
	if _, err := s.PutWeightSet(ctx, changed); !errors.Is(err, store.ErrImmutable) {
		t.Errorf("changed content: err = %v, want ErrImmutable", err)
	}
	for _, c := range [][3]string{{"g", "tuned", "2"}, {"g", "other", "1"}, {"h", "tuned", "1"}} {
		if _, err := s.GetWeightSet(ctx, c[0], c[1], c[2]); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get%v: err = %v, want ErrNotFound", c, err)
		}
	}
	if _, err := s.PutWeightSet(ctx, &graph.WeightSet{}); err == nil {
		t.Error("an invalid weight set must be rejected")
	}
}

// Decisions checks store.DecisionLog.
func Decisions[S store.DecisionLog](t *testing.T, newStore func(t *testing.T) S) {
	s := newStore(t)
	rec := func(graphName, hash string, next ...string) string {
		id, err := s.RecordDecision(ctx, store.Decision{
			GraphName: graphName, Version: "1", Digest: "sha256:aa", InputsHash: hash,
			Next: next, Trace: json.RawMessage(`{"nodes":[{"id":"a","outcome":"eligible"}]}`),
		})
		if err != nil || id == "" {
			t.Fatalf("RecordDecision = %q, %v", id, err)
		}
		return id
	}
	id1 := rec("g", "h1", "a")
	id2 := rec("g", "h1", "a", "b")
	rec("g", "h2", "c")
	rec("other", "h1", "z")
	if id1 == id2 {
		t.Error("ids must be unique")
	}

	got, err := s.FindDecisions(ctx, "g", "h1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != id2 || got[1].ID != id1 {
		t.Fatalf("FindDecisions = %+v, want [%s %s] newest first", got, id2, id1)
	}
	if !reflect.DeepEqual(got[0].Next, []string{"a", "b"}) || got[0].CreatedAt.IsZero() || got[0].Digest != "sha256:aa" {
		t.Errorf("record fields lost: %+v", got[0])
	}
	var tr struct{ Nodes []struct{ ID string } }
	if err := json.Unmarshal(got[0].Trace, &tr); err != nil || len(tr.Nodes) != 1 || tr.Nodes[0].ID != "a" {
		t.Errorf("trace did not round trip: %s (%v)", got[0].Trace, err)
	}
	if lim, _ := s.FindDecisions(ctx, "g", "h1", 1); len(lim) != 1 || lim[0].ID != id2 {
		t.Errorf("limit 1 = %+v, want newest only", lim)
	}
	if none, err := s.FindDecisions(ctx, "g", "nope", 0); err != nil || len(none) != 0 {
		t.Errorf("unknown hash = %+v, %v", none, err)
	}
	if _, err := s.RecordDecision(ctx, store.Decision{}); err == nil {
		t.Error("a decision without graph and inputs hash must be rejected")
	}
}

// fixture is a graph with a diamond, a cycle reachable from the entry, a
// cycle no root reaches, and every edge type.
//
//	next:      a→b a→c b→d c→d d→e e→b   f→g g→f
//	boosts:    b→j (1.5)      requires: a→j      excludes: h→i
//	entry: a
func fixture(version string) *graph.Document {
	n := func(id string, entry bool) graph.Node {
		return graph.Node{ID: id, Entry: entry, Weights: map[string]graph.Weight{"v": "1"}}
	}
	d := &graph.Document{
		Name: "fx", Version: version,
		Schema: map[string]string{"x": "int"},
		Nodes: []graph.Node{n("a", true), n("b", false), n("c", false), n("d", false), n("e", false),
			n("f", false), n("g", false), n("h", false), n("i", false), n("j", false)},
		Edges: []graph.Edge{
			{From: "a", To: "b", Type: graph.EdgeNext}, {From: "a", To: "c", Type: graph.EdgeNext},
			{From: "b", To: "d", Type: graph.EdgeNext}, {From: "c", To: "d", Type: graph.EdgeNext},
			{From: "d", To: "e", Type: graph.EdgeNext}, {From: "e", To: "b", Type: graph.EdgeNext},
			{From: "f", To: "g", Type: graph.EdgeNext}, {From: "g", To: "f", Type: graph.EdgeNext},
			{From: "b", To: "j", Type: graph.EdgeBoosts, Weight: 1.5},
			{From: "a", To: "j", Type: graph.EdgeRequires},
			{From: "h", To: "i", Type: graph.EdgeExcludes},
		},
	}
	return d
}

// fixtureV2 changes fixture: adds node k and edge d→k, removes node i and
// the edges g→f and h→i, changes node b and edge a→b, and changes the scorer.
func fixtureV2() *graph.Document {
	d := fixture("2")
	var nodes []graph.Node
	for _, n := range d.Nodes {
		switch n.ID {
		case "i":
			continue
		case "b":
			n.Weights = map[string]graph.Weight{"v": "2"}
		}
		nodes = append(nodes, n)
	}
	d.Nodes = append(nodes, graph.Node{ID: "k", Weights: map[string]graph.Weight{"v": "1"}})
	var edges []graph.Edge
	for _, e := range d.Edges {
		switch {
		case e.From == "g" && e.To == "f", e.From == "h" && e.To == "i":
			continue
		case e.From == "a" && e.To == "b":
			e.Weight = 0.5
		}
		edges = append(edges, e)
	}
	d.Edges = append(edges, graph.Edge{From: "d", To: "k", Type: graph.EdgeNext})
	d.Scorer = "v"
	return d
}

func reach(pairs ...any) []analysis.Reach {
	var out []analysis.Reach
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, analysis.Reach{ID: pairs[i].(string), Depth: pairs[i+1].(int)})
	}
	return out
}

func sameReach(a, b []analysis.Reach) bool {
	return len(a) == 0 && len(b) == 0 || reflect.DeepEqual(a, b)
}

func sameStrings(a, b []string) bool {
	return len(a) == 0 && len(b) == 0 || reflect.DeepEqual(a, b)
}

// Analyzer checks an analysis.Analyzer against answers worked out by hand on a
// fixture graph that it stores through s. Run it for the native analyzer of a
// backend; also run it for analysis.Reference to validate the reference.
func Analyzer[S store.Store](t *testing.T, newStore func(t *testing.T) S, newAnalyzer func(t *testing.T, s S) analysis.Analyzer) {
	s := newStore(t)
	an := newAnalyzer(t, s)
	if _, err := s.Put(ctx, fixture("1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, fixtureV2()); err != nil {
		t.Fatal(err)
	}
	next, boosts := graph.EdgeNext, graph.EdgeBoosts

	down := []struct {
		name  string
		node  string
		types []graph.EdgeType
		want  []analysis.Reach
	}{
		{"all types from a", "a", nil, reach("b", 1, "c", 1, "j", 1, "d", 2, "e", 3)},
		{"next from a", "a", []graph.EdgeType{next}, reach("b", 1, "c", 1, "d", 2, "e", 3)},
		{"next from b leaves a cycle", "b", []graph.EdgeType{next}, reach("d", 1, "e", 2)},
		{"boosts from a", "a", []graph.EdgeType{boosts}, nil},
		{"boosts and next from b", "b", []graph.EdgeType{next, boosts}, reach("d", 1, "j", 1, "e", 2)},
		{"excludes from h", "h", []graph.EdgeType{graph.EdgeExcludes}, reach("i", 1)},
		{"leaf", "j", nil, nil},
	}
	for _, c := range down {
		t.Run("downstream/"+c.name, func(t *testing.T) {
			got, err := an.Downstream(ctx, "fx", "1", c.node, c.types...)
			if err != nil {
				t.Fatal(err)
			}
			if !sameReach(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}

	up := []struct {
		name  string
		node  string
		types []graph.EdgeType
		want  []analysis.Reach
	}{
		{"next into d", "d", []graph.EdgeType{next}, reach("b", 1, "c", 1, "a", 2, "e", 2)},
		{"all into j", "j", nil, reach("a", 1, "b", 1, "e", 2, "d", 3, "c", 4)},
		{"excludes into i", "i", []graph.EdgeType{graph.EdgeExcludes}, reach("h", 1)},
		{"root", "a", []graph.EdgeType{next}, nil},
	}
	for _, c := range up {
		t.Run("upstream/"+c.name, func(t *testing.T) {
			got, err := an.Upstream(ctx, "fx", "1", c.node, c.types...)
			if err != nil {
				t.Fatal(err)
			}
			if !sameReach(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}

	t.Run("unknown_node", func(t *testing.T) {
		if _, err := an.Downstream(ctx, "fx", "1", "zzz"); !errors.Is(err, analysis.ErrUnknownNode) {
			t.Errorf("Downstream: err = %v, want ErrUnknownNode", err)
		}
		if _, err := an.Upstream(ctx, "fx", "1", "zzz"); !errors.Is(err, analysis.ErrUnknownNode) {
			t.Errorf("Upstream: err = %v, want ErrUnknownNode", err)
		}
	})
	t.Run("unknown_graph", func(t *testing.T) {
		if _, err := an.CycleNodes(ctx, "nope", "1"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("addressable_by_digest", func(t *testing.T) {
		dg, err := fixture("1").Digest()
		if err != nil {
			t.Fatal(err)
		}
		got, err := an.CycleNodes(ctx, "fx", dg)
		if err != nil || !sameStrings(got, []string{"b", "d", "e", "f", "g"}) {
			t.Errorf("by digest: %v, %v", got, err)
		}
	})

	t.Run("cycle_nodes", func(t *testing.T) {
		got, err := an.CycleNodes(ctx, "fx", "1")
		if err != nil || !sameStrings(got, []string{"b", "d", "e", "f", "g"}) {
			t.Errorf("v1 = %v, %v; want b d e f g", got, err)
		}
		got, err = an.CycleNodes(ctx, "fx", "2") // g→f removed: f,g no longer a cycle
		if err != nil || !sameStrings(got, []string{"b", "d", "e"}) {
			t.Errorf("v2 = %v, %v; want b d e", got, err)
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		// f and g only reach each other and neither is an entry node.
		got, err := an.Unreachable(ctx, "fx", "1")
		if err != nil || !sameStrings(got, []string{"f", "g"}) {
			t.Errorf("v1 = %v, %v; want f g", got, err)
		}
		// v2 removes g→f, so f has no incoming next edge and becomes a root.
		got, err = an.Unreachable(ctx, "fx", "2")
		if err != nil || len(got) != 0 {
			t.Errorf("v2 = %v, %v; want none", got, err)
		}
	})

	t.Run("diff", func(t *testing.T) {
		got, err := an.Diff(ctx, "fx", "1", "2")
		if err != nil {
			t.Fatal(err)
		}
		want := &analysis.Diff{
			NodesAdded:   []string{"k"},
			NodesRemoved: []string{"i"},
			NodesChanged: []string{"b"},
			EdgesAdded:   []analysis.EdgeRef{{From: "d", To: "k", Type: next}},
			EdgesRemoved: []analysis.EdgeRef{{From: "g", To: "f", Type: next}, {From: "h", To: "i", Type: graph.EdgeExcludes}},
			EdgesChanged: []analysis.EdgeRef{{From: "a", To: "b", Type: next}},
			Meta:         []string{"scorer"},
		}
		if !diffEqual(got, want) {
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(want)
			t.Errorf("got  %s\nwant %s", gj, wj)
		}
		same, err := an.Diff(ctx, "fx", "1", "1")
		if err != nil || !same.Empty() {
			t.Errorf("a version against itself: %+v, %v", same, err)
		}
		if _, err := an.Diff(ctx, "fx", "1", "9"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown version: err = %v, want ErrNotFound", err)
		}
	})
}

func diffEqual(a, b *analysis.Diff) bool {
	aj, _ := json.Marshal(a) // omitempty makes nil and empty slices equal
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

// Index checks embed.Index. newStore is used to create the graph version the
// vectors belong to, because some backends require it to exist. dims is the
// vector length the backend was configured for (at least 3).
func Index[S store.Store, X embed.Index](t *testing.T, newStore func(t *testing.T) S, newIndex func(t *testing.T, s S) X, dims int) {
	s := newStore(t)
	idx := newIndex(t, s)
	for _, v := range []string{"1", "2"} {
		if _, err := s.Put(ctx, doc("g", v, graph.Node{ID: "n1"}, graph.Node{ID: "n2"}, graph.Node{ID: "n3"})); err != nil {
			t.Fatal(err)
		}
	}
	vec := func(a, b, c float32) []float32 {
		v := make([]float32, dims)
		v[0], v[1], v[2] = a, b, c
		return v
	}
	items := []embed.Item{
		{NodeID: "n1", Vector: vec(1, 0, 0)},
		{NodeID: "n2", Vector: vec(0, 1, 0)},
		{NodeID: "n3", Vector: vec(0.9, 0.1, 0)},
	}
	if err := idx.Upsert(ctx, "g", "1", "m", items); err != nil {
		t.Fatal(err)
	}
	approx := func(a, b float64) bool { return math.Abs(a-b) < 1e-5 }

	got, err := idx.Search(ctx, "g", "1", "m", vec(1, 0, 0), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].NodeID != "n1" || got[1].NodeID != "n3" || !approx(got[0].Score, 1) || !approx(got[1].Score, 0.99388) {
		t.Errorf("search = %+v, want n1 (1.0) then n3 (~0.994)", got)
	}
	if all, _ := idx.Search(ctx, "g", "1", "m", vec(1, 0, 0), 10); len(all) != 3 || all[2].NodeID != "n2" {
		t.Errorf("k above the count: %+v", all)
	}

	// Upsert replaces an existing vector.
	if err := idx.Upsert(ctx, "g", "1", "m", []embed.Item{{NodeID: "n2", Vector: vec(0.95, 0.05, 0)}}); err != nil {
		t.Fatal(err)
	}
	got, _ = idx.Search(ctx, "g", "1", "m", vec(1, 0, 0), 3)
	if len(got) != 3 || got[0].NodeID != "n1" || got[1].NodeID != "n2" || got[2].NodeID != "n3" {
		t.Errorf("after replacing n2: %+v, want n1 n2 n3", got)
	}

	// Other models and other versions are separate.
	if other, err := idx.Search(ctx, "g", "1", "other-model", vec(1, 0, 0), 3); err != nil || len(other) != 0 {
		t.Errorf("other model: %+v, %v", other, err)
	}
	if other, err := idx.Search(ctx, "g", "2", "m", vec(1, 0, 0), 3); err != nil || len(other) != 0 {
		t.Errorf("other version: %+v, %v", other, err)
	}

	// Equal scores order by node id.
	if err := idx.Upsert(ctx, "g", "2", "m", []embed.Item{{NodeID: "n3", Vector: vec(0, 1, 0)}, {NodeID: "n2", Vector: vec(0, 1, 0)}}); err != nil {
		t.Fatal(err)
	}
	if tie, _ := idx.Search(ctx, "g", "2", "m", vec(0, 1, 0), 2); len(tie) != 2 || tie[0].NodeID != "n2" || tie[1].NodeID != "n3" {
		t.Errorf("ties = %+v, want n2 then n3", tie)
	}
}
