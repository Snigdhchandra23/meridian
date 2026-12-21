// Package memory is an in-memory embed.Index using exact cosine similarity.
package memory

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"

	"github.com/akhiljns/meridian/embed"
)

type key struct{ name, version, model string }

// Index keeps vectors in memory. It is safe for concurrent use.
type Index struct {
	mu   sync.Mutex
	data map[key]map[string][]float32
}

var _ embed.Index = (*Index)(nil)

// New returns an empty Index.
func New() *Index { return &Index{data: map[key]map[string][]float32{}} }

// Upsert implements embed.Index.
func (x *Index) Upsert(_ context.Context, name, version, model string, items []embed.Item) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	k := key{name, version, model}
	m := x.data[k]
	if m == nil {
		m = map[string][]float32{}
		x.data[k] = m
	}
	for _, it := range items {
		for _, f := range it.Vector {
			if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
				return fmt.Errorf("node %q: vector has a non-finite value", it.NodeID)
			}
		}
		m[it.NodeID] = append([]float32(nil), it.Vector...)
	}
	return nil
}

// Search implements embed.Index.
func (x *Index) Search(_ context.Context, name, version, model string, query []float32, k int) ([]embed.Match, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []embed.Match
	for id, v := range x.data[key{name, version, model}] {
		if len(v) != len(query) {
			return nil, fmt.Errorf("query has %d dimensions, node %q has %d", len(query), id, len(v))
		}
		out = append(out, embed.Match{NodeID: id, Score: cosine(query, v)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].NodeID < out[j].NodeID
	})
	if k >= 0 && len(out) > k {
		out = out[:k]
	}
	return out, nil
}

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
