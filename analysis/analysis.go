// Package analysis answers structural questions about stored graphs: what is
// downstream of a node, where the cycles are, what changed between two
// versions. These are authoring and review tools; evaluation never uses them.
//
// A backend with a native graph query language (recursive SQL, Cypher,
// Gremlin) implements Analyzer itself. Any backend without one gets the same
// answers from Reference, which loads the document and runs in memory. The
// two must agree; package storetest checks that.
package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
)

// ErrUnknownNode is returned when the named node is not in the graph version.
var ErrUnknownNode = errors.New("unknown node")

// Reach is a node found by a traversal.
type Reach struct {
	ID string `json:"id"`
	// Depth is the length of the shortest path from the start node, in edges.
	Depth int `json:"depth"`
}

// EdgeRef identifies an edge.
type EdgeRef struct {
	From string         `json:"from"`
	To   string         `json:"to"`
	Type graph.EdgeType `json:"type"`
}

// Diff is the difference between two versions of a graph. All slices are
// sorted (nodes by id, edges by from, to, type). Meta lists which of
// "schema", "scorer" and "settings" changed.
type Diff struct {
	NodesAdded   []string  `json:"nodes_added,omitempty"`
	NodesRemoved []string  `json:"nodes_removed,omitempty"`
	NodesChanged []string  `json:"nodes_changed,omitempty"`
	EdgesAdded   []EdgeRef `json:"edges_added,omitempty"`
	EdgesRemoved []EdgeRef `json:"edges_removed,omitempty"`
	EdgesChanged []EdgeRef `json:"edges_changed,omitempty"`
	Meta         []string  `json:"meta,omitempty"`
}

// Empty reports whether the two versions are identical in meaning.
func (d *Diff) Empty() bool {
	return len(d.NodesAdded)+len(d.NodesRemoved)+len(d.NodesChanged)+
		len(d.EdgesAdded)+len(d.EdgesRemoved)+len(d.EdgesChanged)+len(d.Meta) == 0
}

// Analyzer is the optional analysis capability of a backend.
type Analyzer interface {
	// Downstream returns the nodes reachable from node by following edges of
	// the given types (all types if none are given), excluding node itself,
	// ordered by Depth then id.
	Downstream(ctx context.Context, name, ref, node string, types ...graph.EdgeType) ([]Reach, error)
	// Upstream is Downstream against the direction of the edges.
	Upstream(ctx context.Context, name, ref, node string, types ...graph.EdgeType) ([]Reach, error)
	// CycleNodes returns, sorted, every node that lies on a cycle of next edges.
	CycleNodes(ctx context.Context, name, ref string) ([]string, error)
	// Unreachable returns, sorted, the nodes no root can reach through next
	// edges. A root is an entry node or a node with no incoming next edge.
	Unreachable(ctx context.Context, name, ref string) ([]string, error)
	// Diff compares two versions of the same graph.
	Diff(ctx context.Context, name, refA, refB string) (*Diff, error)
}

// Reference implements Analyzer for any store by loading the documents and
// working in memory.
func Reference(s store.Store) Analyzer { return reference{s} }

type reference struct{ s store.Store }

func (r reference) Downstream(ctx context.Context, name, ref, node string, types ...graph.EdgeType) ([]Reach, error) {
	d, err := r.s.Get(ctx, name, ref)
	if err != nil {
		return nil, err
	}
	return Downstream(d, node, types...)
}

func (r reference) Upstream(ctx context.Context, name, ref, node string, types ...graph.EdgeType) ([]Reach, error) {
	d, err := r.s.Get(ctx, name, ref)
	if err != nil {
		return nil, err
	}
	return Upstream(d, node, types...)
}

func (r reference) CycleNodes(ctx context.Context, name, ref string) ([]string, error) {
	d, err := r.s.Get(ctx, name, ref)
	if err != nil {
		return nil, err
	}
	return CycleNodes(d), nil
}

func (r reference) Unreachable(ctx context.Context, name, ref string) ([]string, error) {
	d, err := r.s.Get(ctx, name, ref)
	if err != nil {
		return nil, err
	}
	return Unreachable(d), nil
}

func (r reference) Diff(ctx context.Context, name, refA, refB string) (*Diff, error) {
	a, err := r.s.Get(ctx, name, refA)
	if err != nil {
		return nil, err
	}
	b, err := r.s.Get(ctx, name, refB)
	if err != nil {
		return nil, err
	}
	return Compare(a, b)
}

// Downstream is the in-memory traversal behind Reference.
func Downstream(d *graph.Document, node string, types ...graph.EdgeType) ([]Reach, error) {
	return walk(d, node, types, false)
}

// Upstream is the in-memory traversal behind Reference.
func Upstream(d *graph.Document, node string, types ...graph.EdgeType) ([]Reach, error) {
	return walk(d, node, types, true)
}

func walk(d *graph.Document, start string, types []graph.EdgeType, reverse bool) ([]Reach, error) {
	if !hasNode(d, start) {
		return nil, fmt.Errorf("%w %q", ErrUnknownNode, start)
	}
	adj := map[string][]string{}
	for _, e := range d.Edges {
		if !typeIn(e.Type, types) {
			continue
		}
		from, to := e.From, e.To
		if reverse {
			from, to = to, from
		}
		adj[from] = append(adj[from], to)
	}
	depth := map[string]int{start: 0}
	frontier := []string{start}
	for n := 1; len(frontier) > 0; n++ {
		var nextF []string
		for _, id := range frontier {
			for _, to := range adj[id] {
				if _, seen := depth[to]; !seen {
					depth[to] = n
					nextF = append(nextF, to)
				}
			}
		}
		frontier = nextF
	}
	var out []Reach
	for id, dp := range depth {
		if id != start {
			out = append(out, Reach{ID: id, Depth: dp})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Depth != out[j].Depth {
			return out[i].Depth < out[j].Depth
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// CycleNodes is the in-memory implementation behind Reference.
func CycleNodes(d *graph.Document) []string {
	adj := map[string][]string{}
	for _, e := range d.Edges {
		if e.Type == graph.EdgeNext {
			adj[e.From] = append(adj[e.From], e.To)
		}
	}
	var out []string
	for _, n := range d.Nodes {
		// n is on a cycle if it is reachable from its own successors.
		seen := map[string]bool{}
		stack := append([]string(nil), adj[n.ID]...)
		for len(stack) > 0 {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[id] {
				continue
			}
			seen[id] = true
			stack = append(stack, adj[id]...)
		}
		if seen[n.ID] {
			out = append(out, n.ID)
		}
	}
	sort.Strings(out)
	return out
}

// Unreachable is the in-memory implementation behind Reference.
func Unreachable(d *graph.Document) []string {
	hasIn := map[string]bool{}
	adj := map[string][]string{}
	for _, e := range d.Edges {
		if e.Type == graph.EdgeNext {
			hasIn[e.To] = true
			adj[e.From] = append(adj[e.From], e.To)
		}
	}
	seen := map[string]bool{}
	var stack []string
	for _, n := range d.Nodes {
		if n.Entry || !hasIn[n.ID] {
			stack = append(stack, n.ID)
		}
	}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		stack = append(stack, adj[id]...)
	}
	var out []string
	for _, n := range d.Nodes {
		if !seen[n.ID] {
			out = append(out, n.ID)
		}
	}
	sort.Strings(out)
	return out
}

// Compare is the in-memory diff behind Reference. Documents are compared in
// canonical form, so ordering and defaults never show up as changes.
func Compare(a, b *graph.Document) (*Diff, error) {
	ca, err := a.Canonical()
	if err != nil {
		return nil, err
	}
	cb, err := b.Canonical()
	if err != nil {
		return nil, err
	}
	diff := &Diff{}

	an, err := nodeBodies(ca)
	if err != nil {
		return nil, err
	}
	bn, err := nodeBodies(cb)
	if err != nil {
		return nil, err
	}
	for _, id := range sortedKeys(an) {
		if _, ok := bn[id]; !ok {
			diff.NodesRemoved = append(diff.NodesRemoved, id)
		} else if !reflect.DeepEqual(an[id], bn[id]) {
			diff.NodesChanged = append(diff.NodesChanged, id)
		}
	}
	for _, id := range sortedKeys(bn) {
		if _, ok := an[id]; !ok {
			diff.NodesAdded = append(diff.NodesAdded, id)
		}
	}

	ae, err := edgeBodies(ca)
	if err != nil {
		return nil, err
	}
	be, err := edgeBodies(cb)
	if err != nil {
		return nil, err
	}
	for _, k := range sortedEdgeKeys(ae) {
		if _, ok := be[k]; !ok {
			diff.EdgesRemoved = append(diff.EdgesRemoved, k)
		} else if !reflect.DeepEqual(ae[k], be[k]) {
			diff.EdgesChanged = append(diff.EdgesChanged, k)
		}
	}
	for _, k := range sortedEdgeKeys(be) {
		if _, ok := ae[k]; !ok {
			diff.EdgesAdded = append(diff.EdgesAdded, k)
		}
	}

	ma, err := metaFields(ca)
	if err != nil {
		return nil, err
	}
	mb, err := metaFields(cb)
	if err != nil {
		return nil, err
	}
	for _, f := range []string{"schema", "scorer", "settings"} {
		if !reflect.DeepEqual(ma[f], mb[f]) {
			diff.Meta = append(diff.Meta, f)
		}
	}
	return diff, nil
}

func hasNode(d *graph.Document, id string) bool {
	for _, n := range d.Nodes {
		if n.ID == id {
			return true
		}
	}
	return false
}

func typeIn(t graph.EdgeType, types []graph.EdgeType) bool {
	if len(types) == 0 {
		return true
	}
	for _, x := range types {
		if x == t {
			return true
		}
	}
	return false
}

// toAny round-trips v through JSON so equality ignores key order and
// formatting, as it would for a JSON column in a database.
func toAny(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	return out, json.Unmarshal(b, &out)
}

func nodeBodies(d *graph.Document) (map[string]any, error) {
	m := make(map[string]any, len(d.Nodes))
	for _, n := range d.Nodes {
		v, err := toAny(n)
		if err != nil {
			return nil, err
		}
		m[n.ID] = v
	}
	return m, nil
}

func edgeBodies(d *graph.Document) (map[EdgeRef]any, error) {
	m := make(map[EdgeRef]any, len(d.Edges))
	for _, e := range d.Edges {
		v, err := toAny(e)
		if err != nil {
			return nil, err
		}
		m[EdgeRef{From: e.From, To: e.To, Type: e.Type}] = v
	}
	return m, nil
}

func metaFields(d *graph.Document) (map[string]any, error) {
	v, err := toAny(d)
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedEdgeKeys(m map[EdgeRef]any) []EdgeRef {
	out := make([]EdgeRef, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Type < b.Type
	})
	return out
}
