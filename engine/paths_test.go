package engine_test

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
)

// Reference ranking deliberately visits every leaf and uses a stable full sort.
func exhaustivePaths(forest []*engine.TreeNode, limit int) []engine.Path {
	var paths []engine.Path
	var visit func(*engine.TreeNode, []string)
	visit = func(n *engine.TreeNode, prefix []string) {
		ids := append(prefix, n.ID)
		if len(n.Children) == 0 {
			paths = append(paths, engine.Path{IDs: slices.Clone(ids), Score: n.PathScore})
		}
		for _, child := range n.Children {
			visit(child, ids)
		}
	}
	for _, root := range forest {
		visit(root, nil)
	}
	sort.SliceStable(paths, func(i, j int) bool {
		if paths[i].Score != paths[j].Score {
			return paths[i].Score > paths[j].Score
		}
		return strings.Join(paths[i].IDs, "/") < strings.Join(paths[j].IDs, "/")
	})
	return paths[:min(limit, len(paths))]
}

func TestRankedPathsMatchExhaustive(t *testing.T) {
	// The highest prefix can lead to a lower-ranked leaf. "a/b" and
	// ["a", "b"] collide on the joined key, and "a!" sorts before "a/b".
	doc := &graph.Document{
		Name: "paths", Version: "1",
		Nodes: []graph.Node{
			nd("high", true, "20"), nd("low", false, "-16"),
			nd("a", true, "5"), nd("b", false, "0"),
			nd("a/b", true, "5"), nd("a!", true, "5"),
			nd("mid", true, "3"), nd("end", false, "6"),
		},
		Edges: []graph.Edge{next("high", "low"), next("a", "b"), next("mid", "end")},
	}
	for _, agg := range []string{graph.AggSum, graph.AggMean, graph.AggMax} {
		doc.Settings = graph.Settings{DepthDiscount: 1, MinScore: -20, Aggregate: agg}
		var unbounded *engine.Result
		for _, limit := range []int{100, 1, 2, 3, 4, 5} {
			doc.Settings.MaxPaths = limit
			got := eval(t, compile(t, doc), nil)
			if unbounded == nil {
				unbounded = got
			}
			want := exhaustivePaths(unbounded.Forest, limit)
			if !reflect.DeepEqual(got.Paths, want) {
				t.Fatalf("%s limit %d: got %+v, want %+v", agg, limit, got.Paths, want)
			}
			if !reflect.DeepEqual(got.Forest, unbounded.Forest) || !reflect.DeepEqual(got.Trace, unbounded.Trace) {
				t.Fatalf("%s limit %d changed the forest or trace", agg, limit)
			}
		}
	}
}
