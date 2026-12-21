package pgstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/store"
)

// Put implements store.Store. The canonical document is stored as hashed and
// projected into the nodes and edges tables in the same transaction.
func (s *Store) Put(ctx context.Context, doc *graph.Document) (digest string, err error) {
	if err = doc.Validate(); err != nil {
		return "", err
	}
	if digest, err = doc.Digest(); err != nil {
		return "", err
	}
	canon, err := doc.Canonical()
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(canon)
	if err != nil {
		return "", err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after Commit

	var graphID int64
	if err = tx.QueryRow(ctx, s.q(`
		INSERT INTO {s}.graphs (name) VALUES ($1)
		ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING id`), doc.Name).Scan(&graphID); err != nil {
		return "", err
	}

	var versionID int64
	err = tx.QueryRow(ctx, s.q(`
		INSERT INTO {s}.graph_versions (graph_id, version, digest, document)
		VALUES ($1, $2, $3, $4::text::json)
		ON CONFLICT (graph_id, version) DO NOTHING RETURNING id`),
		graphID, doc.Version, digest, string(body)).Scan(&versionID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The version exists (or a concurrent writer just created it).
		var have string
		if err = tx.QueryRow(ctx, s.q(`SELECT digest FROM {s}.graph_versions WHERE graph_id = $1 AND version = $2`),
			graphID, doc.Version).Scan(&have); err != nil {
			return "", err
		}
		if have != digest {
			return "", store.ErrImmutable
		}
		return digest, tx.Commit(ctx)
	}
	if err != nil {
		return "", err
	}

	batch := &pgx.Batch{}
	for _, n := range canon.Nodes {
		nb, err := json.Marshal(n)
		if err != nil {
			return "", err
		}
		tags := n.Tags
		if tags == nil {
			tags = []string{}
		}
		batch.Queue(s.q(`INSERT INTO {s}.nodes (version_id, node_id, kind, tags, entry, body)
			VALUES ($1, $2, $3, $4, $5, $6::text::jsonb)`), versionID, n.ID, n.Kind, tags, n.Entry, string(nb))
	}
	for _, e := range canon.Edges {
		eb, err := json.Marshal(e)
		if err != nil {
			return "", err
		}
		batch.Queue(s.q(`INSERT INTO {s}.edges (version_id, from_id, to_id, type, body)
			VALUES ($1, $2, $3, $4, $5::text::jsonb)`), versionID, e.From, e.To, string(e.Type), string(eb))
	}
	res := tx.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err = res.Exec(); err != nil {
			_ = res.Close()
			return "", err
		}
	}
	if err = res.Close(); err != nil {
		return "", err
	}
	return digest, tx.Commit(ctx)
}

// Get implements store.Store. ref is a version or a digest; a version wins if
// both match.
func (s *Store) Get(ctx context.Context, name, ref string) (*graph.Document, error) {
	var doc string
	err := s.db.QueryRow(ctx, s.q(`
		SELECT v.document::text FROM {s}.graph_versions v JOIN {s}.graphs g ON g.id = v.graph_id
		WHERE g.name = $1 AND (v.version = $2 OR v.digest = $2)
		ORDER BY (v.version = $2) DESC, v.created_at, v.id LIMIT 1`), name, ref).Scan(&doc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return graph.Parse(bytes.NewReader([]byte(doc)))
}

// Versions implements store.Lister.
func (s *Store) Versions(ctx context.Context, name string) ([]store.VersionInfo, error) {
	rows, err := s.db.Query(ctx, s.q(`
		SELECT v.version, v.digest, v.created_at FROM {s}.graph_versions v
		JOIN {s}.graphs g ON g.id = v.graph_id WHERE g.name = $1 ORDER BY v.created_at, v.id`), name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.VersionInfo
	for rows.Next() {
		var vi store.VersionInfo
		if err := rows.Scan(&vi.Version, &vi.Digest, &vi.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, vi)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, store.ErrNotFound
	}
	return out, nil
}
