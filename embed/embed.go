// Package embed defines vector search over graph nodes, independent of both
// the embedding model and the database. Meridian calls no model itself: you
// supply an Embedder. The Index can live in a different backend from the
// graph store (for example graph versions in a graph database and vectors in
// Postgres with pgvector).
package embed

import (
	"context"
	"fmt"
	"strings"

	"github.com/akhiljns/meridian/graph"
)

// Embedder turns text into vectors. Implementations wrap a model or API.
type Embedder interface {
	// Model names the model. Vectors from different models are never compared.
	Model() string
	// Dimensions is the length of every vector Embed returns.
	Dimensions() int
	// Embed returns one vector per text, in order.
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Item is one node's vector.
type Item struct {
	NodeID string
	Vector []float32
}

// Match is a search hit. Score is cosine similarity, higher is closer.
type Match struct {
	NodeID string  `json:"node_id"`
	Score  float64 `json:"score"`
}

// Index stores and searches node vectors for a graph version and model.
type Index interface {
	// Upsert stores or replaces the vectors. The graph version must exist in
	// the backend if it enforces that.
	Upsert(ctx context.Context, name, version, model string, items []Item) error
	// Search returns up to k nodes closest to query, best first, ties broken
	// by node id. A version or model with no vectors gives no matches.
	Search(ctx context.Context, name, version, model string, query []float32, k int) ([]Match, error)
}

// NodeText is the default text embedded for a node: id, kind, tags and payload.
func NodeText(n graph.Node) string {
	var b strings.Builder
	b.WriteString(n.ID)
	if n.Kind != "" {
		b.WriteString(" | " + n.Kind)
	}
	if len(n.Tags) > 0 {
		b.WriteString(" | " + strings.Join(n.Tags, " "))
	}
	if len(n.Payload) > 0 {
		b.WriteString(" | " + string(n.Payload))
	}
	return b.String()
}

// IndexNodes embeds every node of doc and stores the vectors. text may be nil
// to use NodeText. Texts are sent to the embedder in batches.
func IndexNodes(ctx context.Context, doc *graph.Document, emb Embedder, idx Index, text func(graph.Node) string) error {
	if text == nil {
		text = NodeText
	}
	const batch = 64
	var items []Item
	for start := 0; start < len(doc.Nodes); start += batch {
		end := min(start+batch, len(doc.Nodes))
		chunk := doc.Nodes[start:end]
		texts := make([]string, len(chunk))
		for i, n := range chunk {
			texts[i] = text(n)
		}
		vecs, err := emb.Embed(ctx, texts)
		if err != nil {
			return fmt.Errorf("embed nodes %d-%d: %w", start, end, err)
		}
		if len(vecs) != len(chunk) {
			return fmt.Errorf("embedder returned %d vectors for %d texts", len(vecs), len(chunk))
		}
		for i, v := range vecs {
			if len(v) != emb.Dimensions() {
				return fmt.Errorf("embedder returned %d dimensions for node %q, want %d", len(v), chunk[i].ID, emb.Dimensions())
			}
			items = append(items, Item{NodeID: chunk[i].ID, Vector: v})
		}
	}
	return idx.Upsert(ctx, doc.Name, doc.Version, emb.Model(), items)
}
