package engine_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/trace"
)

func w(dims ...any) map[string]graph.Weight {
	m := map[string]graph.Weight{}
	for i := 0; i < len(dims); i += 2 {
		m[dims[i].(string)] = graph.Weight(dims[i+1].(string))
	}
	return m
}

func compile(t *testing.T, d *graph.Document) *engine.Engine {
	t.Helper()
	e, err := engine.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func eval(t *testing.T, e *engine.Engine, facts map[string]any) *engine.Result {
	t.Helper()
	r, err := e.Evaluate(context.Background(), facts)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func ids(ts []*engine.TreeNode) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

func TestCompileReportsAllExpressionErrors(t *testing.T) {
	_, err := engine.Compile(&graph.Document{
		Name: "g", Version: "1",
		Schema: map[string]string{"x": "int"},
		Nodes: []graph.Node{
			{ID: "a", AppliesWhen: "x +", Weights: w("v", "1")},
			{ID: "b", AppliesWhen: "x", Weights: w("v", "x > 1")}, // wrong result types
		},
		Edges: []graph.Edge{{From: "a", To: "b", Type: graph.EdgeNext, When: "x"}},
	})
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{`node "a" applies_when`, `node "b" applies_when`, `node "b" weight "v"`, "edge a -next-> b when"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%v", want, err)
		}
	}
}

func TestCycleIsWalkedOncePerPath(t *testing.T) {
	e := compile(t, &graph.Document{
		Name: "g", Version: "1",
		Settings: graph.Settings{MaxDepth: 10, DepthDiscount: 1},
		Nodes: []graph.Node{
			{ID: "a", Entry: true, Weights: w("v", "1")},
			{ID: "b", Weights: w("v", "1")},
			{ID: "c", Weights: w("v", "1")},
		},
		Edges: []graph.Edge{
			{From: "a", To: "b", Type: graph.EdgeNext},
			{From: "b", To: "c", Type: graph.EdgeNext},
			{From: "c", To: "a", Type: graph.EdgeNext},
		},
	})
	r := eval(t, e, nil)
	if len(r.Paths) != 1 || !reflect.DeepEqual(r.Paths[0].IDs, []string{"a", "b", "c"}) {
		t.Fatalf("paths = %+v", r.Paths)
	}
	if r.Paths[0].Score != 3 {
		t.Errorf("score = %v, want 3", r.Paths[0].Score)
	}
}

func TestBeamAndDepthLimits(t *testing.T) {
	nodes := []graph.Node{{ID: "root", Entry: true, Weights: w("v", "1")}}
	var edges []graph.Edge
	for _, id := range []string{"c1", "c2", "c3"} {
		nodes = append(nodes, graph.Node{ID: id, Weights: w("v", map[string]string{"c1": "30", "c2": "20", "c3": "10"}[id])})
		edges = append(edges, graph.Edge{From: "root", To: id, Type: graph.EdgeNext})
	}
	nodes = append(nodes, graph.Node{ID: "deep", Weights: w("v", "99")})
	edges = append(edges, graph.Edge{From: "c1", To: "deep", Type: graph.EdgeNext})

	e := compile(t, &graph.Document{Name: "g", Version: "1",
		Settings: graph.Settings{MaxDepth: 1, BeamWidth: 2, DepthDiscount: 1}, Nodes: nodes, Edges: edges})
	r := eval(t, e, nil)

	if got := ids(r.Forest[0].Children); !reflect.DeepEqual(got, []string{"c1", "c2"}) {
		t.Errorf("children = %v, want [c1 c2]", got)
	}
	if len(r.Forest[0].Children[0].Children) != 0 {
		t.Error("max_depth 1 should stop below the children")
	}
	reached := map[string]bool{}
	for _, n := range r.Trace.Nodes {
		reached[n.ID] = n.Reached
	}
	if reached["c3"] || reached["deep"] || !reached["c2"] {
		t.Errorf("reached = %v", reached)
	}
}

func TestErrorsAreTracedNotFatal(t *testing.T) {
	e := compile(t, &graph.Document{
		Name: "g", Version: "1",
		Schema: map[string]string{"x": "int", "y": "int"},
		Nodes: []graph.Node{
			{ID: "ok", Entry: true, Weights: w("v", "1")},
			{ID: "needs_y", Entry: true, AppliesWhen: "y > 0", Weights: w("v", "1")},
		},
	})
	r := eval(t, e, map[string]any{"x": 1})
	if got := ids(r.Forest); !reflect.DeepEqual(got, []string{"ok"}) {
		t.Errorf("forest = %v", got)
	}
	for _, n := range r.Trace.Nodes {
		if n.ID == "needs_y" && (n.Outcome != trace.Error || n.Error == "") {
			t.Errorf("needs_y trace = %+v", n)
		}
	}
}

func TestWrongFactTypeIsAnError(t *testing.T) {
	e := compile(t, &graph.Document{Name: "g", Version: "1",
		Schema: map[string]string{"x": "bool"}, Nodes: []graph.Node{{ID: "a", Entry: true, Weights: w("v", "1")}}})
	if _, err := e.Evaluate(context.Background(), map[string]any{"x": "yes"}); err == nil {
		t.Fatal("want error")
	}
}

func TestMinScorePrunes(t *testing.T) {
	e := compile(t, &graph.Document{Name: "g", Version: "1", Settings: graph.Settings{MinScore: 5},
		Nodes: []graph.Node{{ID: "hi", Entry: true, Weights: w("v", "10")}, {ID: "lo", Entry: true, Weights: w("v", "1")}}})
	r := eval(t, e, nil)
	if got := ids(r.Forest); !reflect.DeepEqual(got, []string{"hi"}) {
		t.Errorf("forest = %v", got)
	}
}

func TestDeterministic(t *testing.T) {
	var nodes []graph.Node
	var edges []graph.Edge
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} { // equal scores: ties break by id
		nodes = append(nodes, graph.Node{ID: id, Entry: id < "d", Weights: w("v", "1")})
	}
	edges = append(edges, graph.Edge{From: "a", To: "d", Type: graph.EdgeNext}, graph.Edge{From: "b", To: "e", Type: graph.EdgeNext},
		graph.Edge{From: "c", To: "f", Type: graph.EdgeNext})
	e := compile(t, &graph.Document{Name: "g", Version: "1", Nodes: nodes, Edges: edges})
	first, _ := json.Marshal(eval(t, e, nil))
	for i := 0; i < 50; i++ {
		got, _ := json.Marshal(eval(t, e, nil))
		if string(got) != string(first) {
			t.Fatalf("run %d differs", i)
		}
	}
}
