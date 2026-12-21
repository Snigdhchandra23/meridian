package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// WeightSet overrides node weights without changing the graph. Use it to tune
// weights (by hand, by Product, or from a learned model) while the graph
// version, and so its digest, stays the same. A WeightSet has its own
// identity and its digest is recorded with every result that used it.
type WeightSet struct {
	// Graph is the name of the graph this set applies to.
	Graph   string `json:"graph"`
	Name    string `json:"name"`
	Version string `json:"version"`
	// Overrides maps node id to weight dimension to a replacement expression.
	// Both the node and the dimension must already exist in the graph.
	Overrides map[string]map[string]Weight `json:"overrides"`
}

// ParseWeightSet reads and validates a weight set. Unknown fields are an error.
func ParseWeightSet(r io.Reader) (*WeightSet, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var ws WeightSet
	if err := dec.Decode(&ws); err != nil {
		return nil, fmt.Errorf("parse weight set: %w", err)
	}
	if err := ws.Validate(); err != nil {
		return nil, err
	}
	return &ws, nil
}

// Validate checks structure only. The engine checks nodes, dimensions and
// expressions against the graph.
func (ws *WeightSet) Validate() error {
	var errs []error
	if ws.Graph == "" {
		errs = append(errs, errors.New("graph is required"))
	}
	if ws.Name == "" {
		errs = append(errs, errors.New("name is required"))
	}
	if ws.Version == "" {
		errs = append(errs, errors.New("version is required"))
	}
	if len(ws.Overrides) == 0 {
		errs = append(errs, errors.New("at least one override is required"))
	}
	for node, dims := range ws.Overrides {
		if len(dims) == 0 {
			errs = append(errs, fmt.Errorf("override for node %q has no dimensions", node))
		}
		for dim, w := range dims {
			if w == "" {
				errs = append(errs, fmt.Errorf("override %q.%q is empty", node, dim))
			}
		}
	}
	return errors.Join(errs...)
}

// Digest identifies the weight set content ("sha256:..."). encoding/json
// sorts map keys, so equal content gives an equal digest.
func (ws *WeightSet) Digest() (string, error) {
	b, err := json.Marshal(ws)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// Nodes returns the overridden node ids, sorted.
func (ws *WeightSet) Nodes() []string {
	ids := make([]string, 0, len(ws.Overrides))
	for id := range ws.Overrides {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
