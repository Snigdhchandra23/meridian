package graph_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akhiljns/meridian/graph"
)

func doc(nodes ...graph.Node) *graph.Document {
	return &graph.Document{Name: "g", Version: "1", Nodes: nodes}
}

func TestDigestIgnoresOrderWhitespaceAndDefaults(t *testing.T) {
	a := doc(
		graph.Node{ID: "x", Tags: []string{"b", "a"}, Payload: json.RawMessage(`{"k": 1,  "j": 2}`)},
		graph.Node{ID: "y"},
	)
	a.Edges = []graph.Edge{{From: "x", To: "y", Type: graph.EdgeNext}}
	b := doc(
		graph.Node{ID: "y"},
		graph.Node{ID: "x", Tags: []string{"a", "b"}, Payload: json.RawMessage(`{"j":2,"k":1}`)},
	)
	b.Edges = a.Edges
	b.Settings = graph.Settings{}.WithDefaults()

	da, err := a.Digest()
	if err != nil {
		t.Fatal(err)
	}
	db, _ := b.Digest()
	if da != db {
		t.Errorf("digests differ: %s vs %s", da, db)
	}
	b.Nodes[0].Weights = map[string]graph.Weight{"v": "1"}
	if dc, _ := b.Digest(); dc == da {
		t.Error("digest should change when content changes")
	}
}

func TestValidate(t *testing.T) {
	d := doc(graph.Node{ID: "a"}, graph.Node{ID: "a"})
	d.Edges = []graph.Edge{{From: "a", To: "zzz", Type: "weird"}}
	err := d.Validate()
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"duplicate id", "unknown type", `unknown to "zzz"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

func TestParseRejectsUnknownFieldsAndAcceptsNumericWeights(t *testing.T) {
	if _, err := graph.Parse(strings.NewReader(`{"name":"g","version":"1","nodes":[{"id":"a","wieghts":{}}]}`)); err == nil {
		t.Error("typo in field name should fail")
	}
	d, err := graph.Parse(strings.NewReader(`{"name":"g","version":"1","nodes":[{"id":"a","weights":{"v":0.5,"w":"1 + 1"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if d.Nodes[0].Weights["v"] != "0.5" || d.Nodes[0].Weights["w"] != "1 + 1" {
		t.Errorf("weights = %v", d.Nodes[0].Weights)
	}
}

func TestValidateEdgeRules(t *testing.T) {
	d := doc(graph.Node{ID: "a"}, graph.Node{ID: "b"})
	d.Edges = []graph.Edge{
		{From: "a", To: "b", Type: graph.EdgeBoosts},              // needs a weight
		{From: "a", To: "b", Type: graph.EdgeRequires, Weight: 2}, // weight not allowed
		{From: "a", To: "a", Type: graph.EdgeExcludes},            // self
		{From: "b", To: "a", Type: graph.EdgeBoosts, Weight: 1.2}, // fine
		{From: "a", To: "b", Type: graph.EdgeNext, Weight: 0.5},   // fine
	}
	d.Settings.Aggregate = "median"
	err := d.Validate()
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"boosts edge needs a weight", "weight is not used by requires", "cannot point at itself", "unknown aggregate"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in\n%v", want, err)
		}
	}
	if strings.Count(err.Error(), "edges[") != 3 {
		t.Errorf("valid edges must not be reported:\n%v", err)
	}
}

func TestWeightSetDigestAndValidation(t *testing.T) {
	a := &graph.WeightSet{Graph: "g", Name: "n", Version: "1", Overrides: map[string]map[string]graph.Weight{"x": {"i": "1", "e": "2"}, "y": {"i": "3"}}}
	b := &graph.WeightSet{Graph: "g", Name: "n", Version: "1", Overrides: map[string]map[string]graph.Weight{"y": {"i": "3"}, "x": {"e": "2", "i": "1"}}}
	da, _ := a.Digest()
	db, _ := b.Digest()
	if da != db {
		t.Error("digest must not depend on map order")
	}
	if err := (&graph.WeightSet{}).Validate(); err == nil {
		t.Error("empty weight set must be invalid")
	}
	if _, err := graph.ParseWeightSet(strings.NewReader(`{"graph":"g","name":"n","version":"1","overrides":{"x":{"i":0.5}},"extra":1}`)); err == nil {
		t.Error("unknown field must be rejected")
	}
	ws, err := graph.ParseWeightSet(strings.NewReader(`{"graph":"g","name":"n","version":"1","overrides":{"x":{"i":0.5}}}`))
	if err != nil || ws.Overrides["x"]["i"] != "0.5" {
		t.Errorf("parse: %v %+v", err, ws)
	}
}
