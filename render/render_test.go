package render_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/render"
)

func creditDoc(t *testing.T) *graph.Document {
	t.Helper()
	f, err := os.Open("../examples/credit/graph.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := graph.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMermaidStructure(t *testing.T) {
	out := render.Mermaid(creditDoc(t), render.Options{})
	for _, want := range []string{
		"flowchart LR",
		`([`, // entry nodes are stadiums
		`"if enquiries_6m #lt; 3 ×0.8"`,
		`== "boosts ×1.25" ==>`,
		`-. "requires if card_utilisation_pct #gt; 60.0" .->`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "classDef") {
		t.Error("no result given, so no node classes")
	}
}

func TestOutputIsDeterministic(t *testing.T) {
	d := creditDoc(t)
	if render.Mermaid(d, render.Options{}) != render.Mermaid(d, render.Options{}) || render.DOT(d, render.Options{}) != render.DOT(d, render.Options{}) {
		t.Error("output must not depend on map order")
	}
}

func TestHostileTextCannotBreakOut(t *testing.T) {
	evil := `a"]; click n0 call alert() %% <script>|x`
	d := &graph.Document{Name: `g"; rm`, Version: "1",
		Nodes: []graph.Node{{ID: evil, Kind: "k\nline2"}, {ID: "b"}},
		Edges: []graph.Edge{{From: evil, To: "b", Type: graph.EdgeNext, When: `x == "q" || y > 1`}},
	}
	mm := render.Mermaid(d, render.Options{})
	if strings.Contains(mm, `a"]`) || strings.Contains(mm, "<script>") {
		t.Errorf("mermaid label not escaped:\n%s", mm)
	}
	// Every line is either structure we generate or an escaped label: no raw quote may appear inside a label.
	for _, line := range strings.Split(mm, "\n") {
		if strings.Count(line, `"`)%2 != 0 {
			t.Errorf("unbalanced quotes in %q", line)
		}
	}
	dot := render.DOT(d, render.Options{})
	if strings.Contains(dot, "\n  b\"") || !strings.Contains(dot, `digraph "g\"; rm"`) {
		t.Errorf("dot not escaped:\n%s", dot)
	}
	for _, line := range strings.Split(dot, "\n") {
		unescaped := strings.ReplaceAll(strings.ReplaceAll(line, `\\`, ""), `\"`, "")
		if strings.Count(unescaped, `"`)%2 != 0 {
			t.Errorf("unbalanced quotes in %q", line)
		}
	}
}

func TestResultMarksNodes(t *testing.T) {
	d := creditDoc(t)
	eng, err := engine.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	res, err := eng.Evaluate(context.Background(), map[string]any{"overdue_amount": 5000, "card_utilisation_pct": 80,
		"enquiries_6m": 4, "has_dormant_card": false, "active_loans": 1, "has_pay_in_3": false})
	if err != nil {
		t.Fatal(err)
	}
	mm := render.Mermaid(d, render.Options{Result: res})
	if !strings.Contains(mm, "classDef reached") || !strings.Contains(mm, "class ") {
		t.Errorf("mermaid classes missing:\n%s", mm)
	}
	dot := render.DOT(d, render.Options{Result: res})
	if !strings.Contains(dot, `fillcolor="#d7f5dd"`) || !strings.Contains(dot, `fillcolor="#eeeeee"`) {
		t.Errorf("dot colours missing:\n%s", dot)
	}
	// Graphviz warns when style repeats on one node.
	for _, line := range strings.Split(dot, "\n") {
		if strings.Count(line, "style=") > 1 && strings.Contains(line, "[label") {
			t.Errorf("repeated style on one node: %s", line)
		}
	}
}
