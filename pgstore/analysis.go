package pgstore

import (
	"context"
	"fmt"

	"github.com/akhiljns/meridian/analysis"
	"github.com/akhiljns/meridian/graph"
)

// All ordering uses COLLATE "C" so results sort by bytes, like the in-memory
// reference, whatever the database collation is.

func typeNames(types []graph.EdgeType) []string {
	out := make([]string, len(types))
	for i, t := range types {
		out[i] = string(t)
	}
	return out
}

// Downstream implements analysis.Analyzer with a recursive CTE.
func (s *Store) Downstream(ctx context.Context, name, ref, node string, types ...graph.EdgeType) ([]analysis.Reach, error) {
	return s.walk(ctx, name, ref, node, types, "from_id", "to_id")
}

// Upstream implements analysis.Analyzer.
func (s *Store) Upstream(ctx context.Context, name, ref, node string, types ...graph.EdgeType) ([]analysis.Reach, error) {
	return s.walk(ctx, name, ref, node, types, "to_id", "from_id")
}

// walk is a breadth-first closure. Rows are (node, depth) pairs under UNION,
// so the set is bounded by nodes x nodes and cycles terminate; the shortest
// depth is the minimum per node.
func (s *Store) walk(ctx context.Context, name, ref, start string, types []graph.EdgeType, fromCol, toCol string) ([]analysis.Reach, error) {
	vid, err := s.versionID(ctx, s.db, name, ref)
	if err != nil {
		return nil, err
	}
	var exists bool
	if err := s.db.QueryRow(ctx, s.q(`SELECT EXISTS (SELECT 1 FROM {s}.nodes WHERE version_id = $1 AND node_id = $2)`), vid, start).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w %q", analysis.ErrUnknownNode, start)
	}
	sql := s.q(`
		WITH RECURSIVE walk(node_id, depth) AS (
			SELECT ` + toCol + `, 1 FROM {s}.edges
			WHERE version_id = $1 AND ` + fromCol + ` = $2 AND (cardinality($3::text[]) = 0 OR type = ANY($3::text[]))
			UNION
			SELECT e.` + toCol + `, w.depth + 1 FROM walk w
			JOIN {s}.edges e ON e.version_id = $1 AND e.` + fromCol + ` = w.node_id
				AND (cardinality($3::text[]) = 0 OR e.type = ANY($3::text[]))
			WHERE w.depth < (SELECT count(*) FROM {s}.nodes WHERE version_id = $1)
		)
		SELECT node_id, min(depth)::int FROM walk WHERE node_id <> $2
		GROUP BY node_id ORDER BY min(depth), node_id COLLATE "C"`)
	rows, err := s.db.Query(ctx, sql, vid, start, typeNames(types))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []analysis.Reach
	for rows.Next() {
		var r analysis.Reach
		if err := rows.Scan(&r.ID, &r.Depth); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CycleNodes implements analysis.Analyzer. It computes the transitive closure
// of next edges as (start, node) pairs; a node is on a cycle if it reaches itself.
func (s *Store) CycleNodes(ctx context.Context, name, ref string) ([]string, error) {
	vid, err := s.versionID(ctx, s.db, name, ref)
	if err != nil {
		return nil, err
	}
	return s.strings(ctx, `
		WITH RECURSIVE tc(start_id, node_id) AS (
			SELECT from_id, to_id FROM {s}.edges WHERE version_id = $1 AND type = 'next'
			UNION
			SELECT tc.start_id, e.to_id FROM tc
			JOIN {s}.edges e ON e.version_id = $1 AND e.from_id = tc.node_id AND e.type = 'next'
		)
		SELECT start_id FROM tc WHERE start_id = node_id GROUP BY start_id ORDER BY start_id COLLATE "C"`, vid)
}

// Unreachable implements analysis.Analyzer. Roots are entry nodes and nodes
// with no incoming next edge.
func (s *Store) Unreachable(ctx context.Context, name, ref string) ([]string, error) {
	vid, err := s.versionID(ctx, s.db, name, ref)
	if err != nil {
		return nil, err
	}
	return s.strings(ctx, `
		WITH RECURSIVE reach(node_id) AS (
			SELECT n.node_id FROM {s}.nodes n WHERE n.version_id = $1 AND (n.entry OR NOT EXISTS (
				SELECT 1 FROM {s}.edges e WHERE e.version_id = $1 AND e.to_id = n.node_id AND e.type = 'next'))
			UNION
			SELECT e.to_id FROM reach r
			JOIN {s}.edges e ON e.version_id = $1 AND e.from_id = r.node_id AND e.type = 'next'
		)
		SELECT node_id FROM {s}.nodes WHERE version_id = $1 AND node_id NOT IN (SELECT node_id FROM reach)
		ORDER BY node_id COLLATE "C"`, vid)
}

func (s *Store) strings(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := s.db.Query(ctx, s.q(sql), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Diff implements analysis.Analyzer with full outer joins over the projection.
func (s *Store) Diff(ctx context.Context, name, refA, refB string) (*analysis.Diff, error) {
	a, err := s.versionID(ctx, s.db, name, refA)
	if err != nil {
		return nil, err
	}
	b, err := s.versionID(ctx, s.db, name, refB)
	if err != nil {
		return nil, err
	}
	d := &analysis.Diff{}

	rows, err := s.db.Query(ctx, s.q(`
		SELECT COALESCE(a.node_id, b.node_id),
		       CASE WHEN a.node_id IS NULL THEN 'added' WHEN b.node_id IS NULL THEN 'removed' ELSE 'changed' END
		FROM (SELECT node_id, body FROM {s}.nodes WHERE version_id = $1) a
		FULL OUTER JOIN (SELECT node_id, body FROM {s}.nodes WHERE version_id = $2) b ON a.node_id = b.node_id
		WHERE a.node_id IS NULL OR b.node_id IS NULL OR a.body <> b.body
		ORDER BY COALESCE(a.node_id, b.node_id) COLLATE "C"`), a, b)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			rows.Close()
			return nil, err
		}
		switch kind {
		case "added":
			d.NodesAdded = append(d.NodesAdded, id)
		case "removed":
			d.NodesRemoved = append(d.NodesRemoved, id)
		default:
			d.NodesChanged = append(d.NodesChanged, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = s.db.Query(ctx, s.q(`
		SELECT COALESCE(a.from_id, b.from_id), COALESCE(a.to_id, b.to_id), COALESCE(a.type, b.type),
		       CASE WHEN a.from_id IS NULL THEN 'added' WHEN b.from_id IS NULL THEN 'removed' ELSE 'changed' END
		FROM (SELECT from_id, to_id, type, body FROM {s}.edges WHERE version_id = $1) a
		FULL OUTER JOIN (SELECT from_id, to_id, type, body FROM {s}.edges WHERE version_id = $2) b
		  ON a.from_id = b.from_id AND a.to_id = b.to_id AND a.type = b.type
		WHERE a.from_id IS NULL OR b.from_id IS NULL OR a.body <> b.body
		ORDER BY COALESCE(a.from_id, b.from_id) COLLATE "C", COALESCE(a.to_id, b.to_id) COLLATE "C", COALESCE(a.type, b.type) COLLATE "C"`), a, b)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e analysis.EdgeRef
		var typ, kind string
		if err := rows.Scan(&e.From, &e.To, &typ, &kind); err != nil {
			rows.Close()
			return nil, err
		}
		e.Type = graph.EdgeType(typ)
		switch kind {
		case "added":
			d.EdgesAdded = append(d.EdgesAdded, e)
		case "removed":
			d.EdgesRemoved = append(d.EdgesRemoved, e)
		default:
			d.EdgesChanged = append(d.EdgesChanged, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	d.Meta, err = s.strings(ctx, `
		SELECT f.name FROM (VALUES ('schema'), ('scorer'), ('settings')) AS f(name)
		WHERE (SELECT document::jsonb -> f.name FROM {s}.graph_versions WHERE id = $1)
		      IS DISTINCT FROM (SELECT document::jsonb -> f.name FROM {s}.graph_versions WHERE id = $2)
		ORDER BY f.name COLLATE "C"`, a, b)
	if err != nil {
		return nil, err
	}
	return d, nil
}
