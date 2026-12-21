package pgstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
)

// PutWeightSet implements store.WeightSetStore.
func (s *Store) PutWeightSet(ctx context.Context, ws *graph.WeightSet) (string, error) {
	if err := ws.Validate(); err != nil {
		return "", err
	}
	digest, err := ws.Digest()
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(ws)
	if err != nil {
		return "", err
	}
	var id int64
	err = s.db.QueryRow(ctx, s.q(`
		INSERT INTO {s}.weight_sets (graph, name, version, digest, document)
		VALUES ($1, $2, $3, $4, $5::text::jsonb)
		ON CONFLICT (graph, name, version) DO NOTHING RETURNING id`),
		ws.Graph, ws.Name, ws.Version, digest, string(body)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		var have string
		if err := s.db.QueryRow(ctx, s.q(`SELECT digest FROM {s}.weight_sets WHERE graph = $1 AND name = $2 AND version = $3`),
			ws.Graph, ws.Name, ws.Version).Scan(&have); err != nil {
			return "", err
		}
		if have != digest {
			return "", store.ErrImmutable
		}
		return digest, nil
	}
	return digest, err
}

// GetWeightSet implements store.WeightSetStore.
func (s *Store) GetWeightSet(ctx context.Context, graphName, name, version string) (*graph.WeightSet, error) {
	var doc string
	err := s.db.QueryRow(ctx, s.q(`SELECT document::text FROM {s}.weight_sets WHERE graph = $1 AND name = $2 AND version = $3`),
		graphName, name, version).Scan(&doc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return graph.ParseWeightSet(bytes.NewReader([]byte(doc)))
}

// RecordDecision implements store.DecisionLog.
func (s *Store) RecordDecision(ctx context.Context, d store.Decision) (string, error) {
	if d.GraphName == "" || d.InputsHash == "" {
		return "", fmt.Errorf("decision needs graph_name and inputs_hash")
	}
	next := d.Next
	if next == nil {
		next = []string{}
	}
	var trace *string
	if len(d.Trace) > 0 {
		t := string(d.Trace)
		trace = &t
	}
	var at *time.Time
	if !d.CreatedAt.IsZero() {
		at = &d.CreatedAt
	}
	var id string
	err := s.db.QueryRow(ctx, s.q(`
		INSERT INTO {s}.decisions (graph, version, digest, weight_set_digest, inputs_hash, next, trace, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::text::jsonb, COALESCE($8, now())) RETURNING id::text`),
		d.GraphName, d.Version, d.Digest, d.WeightSetDigest, d.InputsHash, next, trace, at).Scan(&id)
	return id, err
}

// FindDecisions implements store.DecisionLog.
func (s *Store) FindDecisions(ctx context.Context, graphName, inputsHash string, limit int) ([]store.Decision, error) {
	rows, err := s.db.Query(ctx, s.q(`
		SELECT id::text, graph, version, digest, weight_set_digest, inputs_hash, next, trace::text, created_at
		FROM {s}.decisions WHERE graph = $1 AND inputs_hash = $2
		ORDER BY created_at DESC, id DESC LIMIT NULLIF($3::int, 0)`), graphName, inputsHash, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Decision
	for rows.Next() {
		var d store.Decision
		var trace *string
		if err := rows.Scan(&d.ID, &d.GraphName, &d.Version, &d.Digest, &d.WeightSetDigest, &d.InputsHash, &d.Next, &trace, &d.CreatedAt); err != nil {
			return nil, err
		}
		if trace != nil {
			d.Trace = json.RawMessage(*trace)
		}
		if len(d.Next) == 0 {
			d.Next = nil
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
