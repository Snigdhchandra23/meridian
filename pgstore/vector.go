package pgstore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/akhiljns/meridian/embed"
	"github.com/akhiljns/meridian/store"
)

// vectorText formats a vector as pgvector's text input, "[1,2,3]". Sending
// text with an explicit cast avoids registering pgvector types per connection.
func vectorText(v []float32) (string, error) {
	var b strings.Builder
	b.WriteByte('[')
	for i, f := range v {
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return "", errors.New("vector has a non-finite value")
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(f), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String(), nil
}

// Upsert implements embed.Index. The graph version and each node must exist.
func (s *Store) Upsert(ctx context.Context, name, version, model string, items []embed.Item) (err error) {
	if s.dims == 0 {
		return ErrEmbeddingsDisabled
	}
	vid, err := s.versionID(ctx, s.db, name, version)
	if err != nil {
		return fmt.Errorf("graph %q version %q: %w", name, version, err)
	}
	batch := &pgx.Batch{}
	for _, it := range items {
		if len(it.Vector) != s.dims {
			return fmt.Errorf("node %q: vector has %d dimensions, store is configured for %d", it.NodeID, len(it.Vector), s.dims)
		}
		vt, err := vectorText(it.Vector)
		if err != nil {
			return fmt.Errorf("node %q: %w", it.NodeID, err)
		}
		batch.Queue(s.q(`
			INSERT INTO {s}.node_embeddings (version_id, node_id, model, embedding)
			SELECT $1, n.node_id, $3, $4::text::vector FROM {s}.nodes n WHERE n.version_id = $1 AND n.node_id = $2
			ON CONFLICT (version_id, node_id, model) DO UPDATE SET embedding = EXCLUDED.embedding`),
			vid, it.NodeID, model, vt)
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	res := tx.SendBatch(ctx, batch)
	for _, it := range items {
		tag, execErr := res.Exec()
		if execErr != nil {
			_ = res.Close()
			return execErr
		}
		if tag.RowsAffected() == 0 {
			_ = res.Close()
			return fmt.Errorf("node %q is not in graph %q version %q", it.NodeID, name, version)
		}
	}
	if err = res.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Search implements embed.Index with cosine distance. An unknown version has
// no vectors, so it returns no matches rather than an error.
func (s *Store) Search(ctx context.Context, name, version, model string, query []float32, k int) ([]embed.Match, error) {
	if s.dims == 0 {
		return nil, ErrEmbeddingsDisabled
	}
	if len(query) != s.dims {
		return nil, fmt.Errorf("query has %d dimensions, store is configured for %d", len(query), s.dims)
	}
	vid, err := s.versionID(ctx, s.db, name, version)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	qt, err := vectorText(query)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, s.q(`
		SELECT node_id, 1 - (embedding <=> $1::text::vector)
		FROM {s}.node_embeddings WHERE version_id = $2 AND model = $3
		ORDER BY embedding <=> $1::text::vector, node_id COLLATE "C"
		LIMIT CASE WHEN $4::int < 0 THEN NULL ELSE $4::int END`), qt, vid, model, k)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []embed.Match
	for rows.Next() {
		var m embed.Match
		if err := rows.Scan(&m.NodeID, &m.Score); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
