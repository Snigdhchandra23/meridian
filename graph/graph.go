// Package graph defines the Meridian decision graph document: nodes, edges,
// settings, validation, and a canonical form with a content digest.
//
// The package is domain-agnostic. Node payloads are opaque JSON.
package graph

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// EdgeType is the relationship an edge expresses.
type EdgeType string

const (
	// EdgeNext means taking From opens To.
	EdgeNext EdgeType = "next"
	// EdgeRequires means To is blocked on a path until From is on that path.
	// When is optional; if present and false, the requirement is waived.
	EdgeRequires EdgeType = "requires"
	// EdgeExcludes means From and To cannot share a path (symmetric). Whichever
	// is taken first blocks the other.
	EdgeExcludes EdgeType = "excludes"
	// EdgeBoosts means that with From on the path, To's score is multiplied by
	// the edge Weight (a factor; below 1 is a penalty).
	EdgeBoosts EdgeType = "boosts"
)

func (t EdgeType) valid() bool {
	switch t {
	case EdgeNext, EdgeRequires, EdgeExcludes, EdgeBoosts:
		return true
	}
	return false
}

// Default settings applied by Canonical.
const (
	DefaultMaxDepth      = 4
	DefaultBeamWidth     = 5
	DefaultDepthDiscount = 0.8
	DefaultMaxPaths      = 50
	DefaultAggregate     = AggSum
)

// Path aggregates: how step contributions combine into a path score.
const (
	// AggSum adds the discounted contributions.
	AggSum = "sum"
	// AggMax takes the largest single discounted contribution.
	AggMax = "max"
	// AggMean averages the discounted contributions.
	AggMean = "mean"
)

// Weight is a CEL expression yielding a number. In JSON it may be written as
// a bare number (100, 0.5) or as a string expression ("overdue_amount > 0 ? 100 : 0").
type Weight string

// UnmarshalJSON accepts a JSON number or string.
func (w *Weight) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*w = Weight(s)
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var n json.Number
	if err := dec.Decode(&n); err != nil {
		return fmt.Errorf("weight must be a number or an expression string: %s", string(b))
	}
	*w = Weight(n.String())
	return nil
}

// Settings bound the search. Zero values take the defaults on Canonical.
type Settings struct {
	// MaxDepth is the maximum number of next-steps from a root.
	MaxDepth int `json:"max_depth,omitempty"`
	// BeamWidth is the maximum number of children kept per node.
	BeamWidth int `json:"beam_width,omitempty"`
	// MinScore prunes nodes scoring below it.
	MinScore float64 `json:"min_score,omitempty"`
	// DepthDiscount multiplies the contribution of each step by DepthDiscount^depth.
	// Use 1 for no discount.
	DepthDiscount float64 `json:"depth_discount,omitempty"`
	// MaxPaths caps the flat path list in a result.
	MaxPaths int `json:"max_paths,omitempty"`
	// Aggregate is "sum" (default), "max" or "mean".
	Aggregate string `json:"aggregate,omitempty"`
}

// Node is a decision or action.
type Node struct {
	ID          string            `json:"id"`
	Kind        string            `json:"kind,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Payload     json.RawMessage   `json:"payload,omitempty"`
	Entry       bool              `json:"entry,omitempty"`
	AppliesWhen string            `json:"applies_when,omitempty"`
	Weights     map[string]Weight `json:"weights,omitempty"`
	// Effects predict how the facts change if this node is taken: fact name to
	// a CEL expression over the facts before the change. All expressions are
	// evaluated against the same pre-state, then applied together. Only int,
	// double, bool and string facts can be changed. Nodes and edges that
	// follow on the path see the changed facts.
	Effects map[string]string `json:"effects,omitempty"`
}

// Edge links two nodes.
type Edge struct {
	From string   `json:"from"`
	To   string   `json:"to"`
	Type EdgeType `json:"type"`
	// When is an optional CEL boolean expression; the edge is followed only if true.
	When string `json:"when,omitempty"`
	// Weight is the multiplier on the target's contribution for next edges
	// (zero means 1) and the score factor for boosts edges (required, above 0).
	// It must be unset for requires and excludes.
	Weight float64 `json:"weight,omitempty"`
}

// Document is a complete, versioned graph definition.
type Document struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	// Schema declares the type of every fact: int, double, bool, string,
	// list<string>, list<int>, list<double>, map, dyn.
	Schema map[string]string `json:"schema,omitempty"`
	// Scorer is a CEL expression over the weight dimension names yielding a
	// number. Empty means the sum of all dimensions.
	Scorer   string   `json:"scorer,omitempty"`
	Settings Settings `json:"settings,omitempty"`
	Nodes    []Node   `json:"nodes"`
	Edges    []Edge   `json:"edges,omitempty"`
}

// Parse reads and validates a document. Unknown fields are an error so typos
// are caught at load time.
func Parse(r io.Reader) (*Document, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var d Document
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("parse graph: %w", err)
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return &d, nil
}

// Validate checks structure only. Expressions are checked when the engine compiles.
func (d *Document) Validate() error {
	var errs []error
	if d.Name == "" {
		errs = append(errs, errors.New("name is required"))
	}
	if d.Version == "" {
		errs = append(errs, errors.New("version is required"))
	}
	if len(d.Nodes) == 0 {
		errs = append(errs, errors.New("at least one node is required"))
	}
	ids := make(map[string]bool, len(d.Nodes))
	for i, n := range d.Nodes {
		switch {
		case n.ID == "":
			errs = append(errs, fmt.Errorf("nodes[%d]: id is required", i))
		case ids[n.ID]:
			errs = append(errs, fmt.Errorf("nodes[%d]: duplicate id %q", i, n.ID))
		}
		ids[n.ID] = true
		if len(n.Payload) > 0 && !json.Valid(n.Payload) {
			errs = append(errs, fmt.Errorf("node %q: payload is not valid JSON", n.ID))
		}
	}
	seen := map[[3]string]bool{}
	for i, e := range d.Edges {
		if !e.Type.valid() {
			errs = append(errs, fmt.Errorf("edges[%d]: unknown type %q", i, e.Type))
		}
		if !ids[e.From] {
			errs = append(errs, fmt.Errorf("edges[%d]: unknown from %q", i, e.From))
		}
		if !ids[e.To] {
			errs = append(errs, fmt.Errorf("edges[%d]: unknown to %q", i, e.To))
		}
		if e.Weight < 0 {
			errs = append(errs, fmt.Errorf("edges[%d]: weight must not be negative", i))
		}
		switch e.Type {
		case EdgeRequires, EdgeExcludes, EdgeBoosts:
			if e.From == e.To {
				errs = append(errs, fmt.Errorf("edges[%d]: %s edge cannot point at itself", i, e.Type))
			}
		}
		switch e.Type {
		case EdgeRequires, EdgeExcludes:
			if e.Weight != 0 {
				errs = append(errs, fmt.Errorf("edges[%d]: weight is not used by %s edges", i, e.Type))
			}
		case EdgeBoosts:
			if e.Weight <= 0 {
				errs = append(errs, fmt.Errorf("edges[%d]: boosts edge needs a weight above 0 (the score factor)", i))
			}
		}
		k := [3]string{e.From, e.To, string(e.Type)}
		if seen[k] {
			errs = append(errs, fmt.Errorf("edges[%d]: duplicate edge %s -%s-> %s", i, e.From, e.Type, e.To))
		}
		seen[k] = true
	}
	s := d.Settings
	if s.MaxDepth < 0 || s.BeamWidth < 0 || s.MaxPaths < 0 || s.DepthDiscount < 0 {
		errs = append(errs, errors.New("settings must not be negative"))
	}
	switch s.Aggregate {
	case "", AggSum, AggMax, AggMean:
	default:
		errs = append(errs, fmt.Errorf("settings: unknown aggregate %q (sum, max, mean)", s.Aggregate))
	}
	return errors.Join(errs...)
}

// WithDefaults returns the settings with zero values replaced by defaults.
func (s Settings) WithDefaults() Settings {
	if s.MaxDepth == 0 {
		s.MaxDepth = DefaultMaxDepth
	}
	if s.BeamWidth == 0 {
		s.BeamWidth = DefaultBeamWidth
	}
	if s.DepthDiscount == 0 {
		s.DepthDiscount = DefaultDepthDiscount
	}
	if s.MaxPaths == 0 {
		s.MaxPaths = DefaultMaxPaths
	}
	if s.Aggregate == "" {
		s.Aggregate = DefaultAggregate
	}
	return s
}

// Canonical returns a deep copy in canonical form: defaults applied, nodes and
// edges sorted, tags sorted, payloads normalised. Two documents with the same
// meaning have the same canonical form.
func (d *Document) Canonical() (*Document, error) {
	c := *d
	c.Settings = d.Settings.WithDefaults()
	c.Nodes = make([]Node, len(d.Nodes))
	for i, n := range d.Nodes {
		n.Tags = append([]string(nil), n.Tags...)
		sort.Strings(n.Tags)
		if len(n.Tags) == 0 {
			n.Tags = nil
		}
		p, err := canonicalJSON(n.Payload)
		if err != nil {
			return nil, fmt.Errorf("node %q payload: %w", n.ID, err)
		}
		n.Payload = p
		c.Nodes[i] = n
	}
	sort.Slice(c.Nodes, func(i, j int) bool { return c.Nodes[i].ID < c.Nodes[j].ID })
	c.Edges = append([]Edge(nil), d.Edges...)
	sort.Slice(c.Edges, func(i, j int) bool {
		a, b := c.Edges[i], c.Edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Type < b.Type
	})
	return &c, nil
}

// Digest is the SHA-256 of the canonical form, prefixed "sha256:". It is the
// identity of a graph version.
func (d *Document) Digest() (string, error) {
	c, err := d.Canonical()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// canonicalJSON re-encodes JSON with sorted keys and no insignificant whitespace.
func canonicalJSON(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v) // map keys are sorted by encoding/json
}
