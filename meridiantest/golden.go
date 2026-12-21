// Package meridiantest runs golden cases against an engine. A golden case is
// facts plus the decisions you expect, so a graph or weight change that moves
// a recommendation shows up in review.
package meridiantest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/akhiljns/meridian/engine"
)

// Expect is what a case asserts. Empty fields assert nothing.
type Expect struct {
	// Next must equal the first len(Next) ids of Result.Next, in order.
	Next []string `json:"next,omitempty"`
	// Absent ids must not appear anywhere in the forest.
	Absent []string `json:"absent,omitempty"`
	// Paths must each appear in Result.Paths as an exact id sequence.
	Paths [][]string `json:"paths,omitempty"`
}

// Case is one golden case.
type Case struct {
	Name   string         `json:"name"`
	Facts  map[string]any `json:"facts"`
	Expect Expect         `json:"expect"`
}

// LoadCases reads a JSON array of cases.
func LoadCases(path string) ([]Case, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cs []Case
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cs); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cs, nil
}

// Check evaluates one case and returns a message per failed assertion.
func Check(ctx context.Context, eng *engine.Engine, c Case) []string {
	res, err := eng.Evaluate(ctx, c.Facts)
	if err != nil {
		return []string{"evaluate: " + err.Error()}
	}
	var fails []string

	var next []string
	for _, n := range res.Next {
		next = append(next, n.ID)
	}
	if want := c.Expect.Next; len(want) > 0 {
		got := next
		if len(got) > len(want) {
			got = got[:len(want)]
		}
		if !slices.Equal(got, want) {
			fails = append(fails, fmt.Sprintf("next: got %v, want prefix %v (all: %v)", got, want, next))
		}
	}

	in := map[string]bool{}
	var walk func(ts []*engine.TreeNode)
	walk = func(ts []*engine.TreeNode) {
		for _, t := range ts {
			in[t.ID] = true
			walk(t.Children)
		}
	}
	walk(res.Forest)
	for _, id := range c.Expect.Absent {
		if in[id] {
			fails = append(fails, fmt.Sprintf("absent: %q is in the forest", id))
		}
	}

	for _, want := range c.Expect.Paths {
		found := false
		for _, p := range res.Paths {
			if slices.Equal(p.IDs, want) {
				found = true
				break
			}
		}
		if !found {
			fails = append(fails, fmt.Sprintf("path %v not in result", want))
		}
	}
	return fails
}

// Run checks every case as a subtest.
func Run(t *testing.T, eng *engine.Engine, cases []Case) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			for _, f := range Check(context.Background(), eng, c) {
				t.Error(f)
			}
		})
	}
}
