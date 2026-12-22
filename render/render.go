// Package render turns a graph document into Mermaid or Graphviz DOT text,
// for READMEs, pull requests and docs. Pass an evaluation result to mark
// which nodes were reached.
//
// All text taken from the document is escaped for the target syntax, so an
// odd id or expression cannot break out of a label.
package render

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/trace"
)

// Options tune the output. The zero value renders the bare graph.
type Options struct {
	// Result, if set, marks nodes by what happened in that evaluation.
	Result *engine.Result
}

// state is how a node fared in the result.
type state int

const (
	stNone state = iota
	stReached
	stCut // eligible but cut by depth or beam limits
	stOut // not applicable, below min score, or error
)

func states(r *engine.Result) map[string]state {
	if r == nil {
		return nil
	}
	m := make(map[string]state, len(r.Trace.Nodes))
	for _, n := range r.Trace.Nodes {
		switch {
		case n.Reached:
			m[n.ID] = stReached
		case n.Outcome == trace.Eligible:
			m[n.ID] = stCut
		default:
			m[n.ID] = stOut
		}
	}
	return m
}

func sortedNodes(doc *graph.Document) []graph.Node {
	c, err := doc.Canonical()
	if err != nil {
		return append([]graph.Node(nil), doc.Nodes...)
	}
	return c.Nodes
}

func sortedEdges(doc *graph.Document) []graph.Edge {
	c, err := doc.Canonical()
	if err != nil {
		return append([]graph.Edge(nil), doc.Edges...)
	}
	return c.Edges
}

func edgeLabel(e graph.Edge) string {
	var parts []string
	if e.Type != graph.EdgeNext {
		parts = append(parts, string(e.Type))
	}
	if e.When != "" {
		parts = append(parts, "if "+e.When)
	}
	if e.Weight != 0 && (e.Type == graph.EdgeNext || e.Type == graph.EdgeBoosts) {
		parts = append(parts, "×"+strconv.FormatFloat(e.Weight, 'g', -1, 64))
	}
	return strings.Join(parts, " ")
}

// Mermaid renders a flowchart. Nodes get generated ids (n0, n1, ...) so any
// document id is safe; the real id is the label.
func Mermaid(doc *graph.Document, opt Options) string {
	nodes := sortedNodes(doc)
	ids := make(map[string]string, len(nodes))
	for i, n := range nodes {
		ids[n.ID] = "n" + strconv.Itoa(i)
	}
	st := states(opt.Result)

	var b strings.Builder
	b.WriteString("flowchart LR\n")
	for _, n := range nodes {
		label := mmText(n.ID)
		if n.Kind != "" {
			label += "<br/>" + mmText(n.Kind)
		}
		if n.Entry {
			fmt.Fprintf(&b, "    %s([\"%s\"])\n", ids[n.ID], label) // stadium = entry
		} else {
			fmt.Fprintf(&b, "    %s[\"%s\"]\n", ids[n.ID], label)
		}
	}
	for _, e := range sortedEdges(doc) {
		from, to := ids[e.From], ids[e.To]
		l := edgeLabel(e)
		var arrow string
		switch e.Type {
		case graph.EdgeRequires:
			arrow = fmt.Sprintf("-. %s .->", quoteOrEmpty(l))
		case graph.EdgeExcludes:
			arrow = fmt.Sprintf("-. %s .-", quoteOrEmpty(l))
		case graph.EdgeBoosts:
			arrow = fmt.Sprintf("== %s ==>", quoteOrEmpty(l))
		default:
			if l == "" {
				arrow = "-->"
			} else {
				arrow = fmt.Sprintf("-- %s -->", quoteOrEmpty(l))
			}
		}
		fmt.Fprintf(&b, "    %s %s %s\n", from, arrow, to)
	}
	if st != nil {
		b.WriteString("    classDef reached fill:#d7f5dd,stroke:#2e8b3d,stroke-width:2px\n")
		b.WriteString("    classDef cut fill:#fff3cd,stroke:#b08900\n")
		b.WriteString("    classDef out fill:#eeeeee,stroke:#999999,color:#777777\n")
		for name, s := range map[string]state{"reached": stReached, "cut": stCut, "out": stOut} {
			var list []string
			for _, n := range nodes {
				if st[n.ID] == s {
					list = append(list, ids[n.ID])
				}
			}
			if len(list) > 0 {
				fmt.Fprintf(&b, "    class %s %s\n", strings.Join(list, ","), name)
			}
		}
	}
	return b.String()
}

func quoteOrEmpty(s string) string {
	if s == "" {
		return `" "`
	}
	return `"` + mmText(s) + `"`
}

// mmText escapes text for use inside a quoted Mermaid label.
func mmText(s string) string {
	r := strings.NewReplacer(
		`"`, "#quot;", "<", "#lt;", ">", "#gt;", "&", "#amp;", "|", "#124;",
		"\n", " ", "\r", " ", "\t", " ", "`", "#96;",
	)
	return r.Replace(s)
}

// DOT renders Graphviz source (left to right).
func DOT(doc *graph.Document, opt Options) string {
	nodes := sortedNodes(doc)
	st := states(opt.Result)
	var b strings.Builder
	fmt.Fprintf(&b, "digraph %s {\n", dotQuote(doc.Name))
	b.WriteString("  rankdir=LR;\n  node [shape=box, style=\"rounded\", fontname=\"Helvetica\"];\n  edge [fontname=\"Helvetica\", fontsize=10];\n")
	for _, n := range nodes {
		label := dotEscape(n.ID)
		if n.Kind != "" {
			label += `\n` + dotEscape(n.Kind)
		}
		attrs := []string{`label="` + label + `"`}
		if n.Entry {
			attrs = append(attrs, `style="rounded,bold"`, `peripheries=2`)
		}
		switch st[n.ID] {
		case stReached:
			attrs = append(attrs, `style="rounded,filled"`, `fillcolor="#d7f5dd"`, `color="#2e8b3d"`)
		case stCut:
			attrs = append(attrs, `style="rounded,filled"`, `fillcolor="#fff3cd"`, `color="#b08900"`)
		case stOut:
			attrs = append(attrs, `style="rounded,filled"`, `fillcolor="#eeeeee"`, `color="#999999"`, `fontcolor="#777777"`)
		}
		fmt.Fprintf(&b, "  %s [%s];\n", dotQuote(n.ID), strings.Join(dedupeStyle(attrs), ", "))
	}
	for _, e := range sortedEdges(doc) {
		attrs := []string{}
		if l := edgeLabel(e); l != "" {
			attrs = append(attrs, `label="`+dotEscape(l)+`"`)
		}
		switch e.Type {
		case graph.EdgeRequires:
			attrs = append(attrs, `style=dashed`)
		case graph.EdgeExcludes:
			attrs = append(attrs, `style=dashed`, `dir=none`, `color="#c0392b"`)
		case graph.EdgeBoosts:
			attrs = append(attrs, `color="#2e8b3d"`, `penwidth=2`)
		}
		line := fmt.Sprintf("  %s -> %s", dotQuote(e.From), dotQuote(e.To))
		if len(attrs) > 0 {
			line += " [" + strings.Join(attrs, ", ") + "]"
		}
		b.WriteString(line + ";\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// dedupeStyle keeps the last style=... attribute, because Graphviz warns on
// repeats and the later one is the more specific.
func dedupeStyle(attrs []string) []string {
	last := -1
	for i, a := range attrs {
		if strings.HasPrefix(a, "style=") {
			last = i
		}
	}
	var out []string
	for i, a := range attrs {
		if strings.HasPrefix(a, "style=") && i != last {
			continue
		}
		out = append(out, a)
	}
	return out
}

func dotQuote(s string) string { return `"` + dotEscape(s) + `"` }

// dotEscape escapes text for a quoted DOT string. Real newlines become spaces;
// the two characters backslash-n are produced only by this package.
func dotEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ", "\r", " ", "\t", " ")
	return r.Replace(s)
}
