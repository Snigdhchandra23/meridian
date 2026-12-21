// Package pgstore is a Meridian backend on plain PostgreSQL (including Amazon
// RDS) with optional pgvector. It needs no graph extension: graph structure
// lives in ordinary tables and analysis uses recursive CTEs.
//
// It implements store.Store, store.Lister, store.WeightSetStore,
// store.DecisionLog, analysis.Analyzer and embed.Index, and passes the shared
// conformance suites in package storetest.
//
// Evaluation never reads these tables: load a version with Get, compile it,
// and evaluate in memory.
package pgstore

import (
	"context"
	stdembed "embed"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/akhiljns/meridian/analysis"
	"github.com/akhiljns/meridian/embed"
	"github.com/akhiljns/meridian/store"
)

// DB is the part of pgx the store needs. *pgxpool.Pool and *pgx.Conn satisfy it.
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// querier is what both DB and pgx.Tx can do.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ErrEmbeddingsDisabled is returned by vector methods when the store was
// created without WithEmbeddings.
var ErrEmbeddingsDisabled = errors.New("pgstore: embeddings are not enabled; use WithEmbeddings(dims)")

// Store is the Postgres backend. It is safe for concurrent use.
type Store struct {
	db     DB
	schema string // validated, quoted
	dims   int
}

var (
	_ store.Store          = (*Store)(nil)
	_ store.Lister         = (*Store)(nil)
	_ store.WeightSetStore = (*Store)(nil)
	_ store.DecisionLog    = (*Store)(nil)
	_ analysis.Analyzer    = (*Store)(nil)
	_ embed.Index          = (*Store)(nil)
)

// Option configures a Store.
type Option func(*config)

type config struct {
	schema string
	dims   int
}

// WithSchema sets the Postgres schema that holds the tables (default
// "meridian"). It must be a lower-case identifier.
func WithSchema(name string) Option { return func(c *config) { c.schema = name } }

// WithEmbeddings enables pgvector storage for vectors of the given length.
// The length is fixed for the installation: it becomes the column type.
func WithEmbeddings(dims int) Option { return func(c *config) { c.dims = dims } }

var identRE = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,40}$`)

// New returns a Store over db. It does not touch the database; call Migrate.
func New(db DB, opts ...Option) (*Store, error) {
	c := config{schema: "meridian"}
	for _, o := range opts {
		o(&c)
	}
	if !identRE.MatchString(c.schema) {
		return nil, fmt.Errorf("pgstore: invalid schema name %q (lower-case letters, digits, underscore)", c.schema)
	}
	if c.dims < 0 || c.dims > 16000 {
		return nil, fmt.Errorf("pgstore: embedding dimensions %d out of range", c.dims)
	}
	return &Store{db: db, schema: `"` + c.schema + `"`, dims: c.dims}, nil
}

// q substitutes the quoted schema into a SQL template.
func (s *Store) q(sql string) string { return strings.ReplaceAll(sql, "{s}", s.schema) }

//go:embed migrations/*.sql
var migrationFS stdembed.FS

// Migrate creates or upgrades the schema. It is idempotent and safe to run
// from several processes at once (an advisory lock serialises them). The
// embeddings migration is applied only when WithEmbeddings was set; calling
// Migrate later with embeddings enabled applies it then.
func (s *Store) Migrate(ctx context.Context) (err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "meridian:"+s.schema); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, s.q(`CREATE SCHEMA IF NOT EXISTS {s}`)); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, s.q(`CREATE TABLE IF NOT EXISTS {s}.schema_migrations (
		version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`)); err != nil {
		return err
	}

	files, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })
	for _, f := range files {
		num, convErr := strconv.Atoi(strings.SplitN(f.Name(), "_", 2)[0])
		if convErr != nil {
			return fmt.Errorf("migration %q: name must start with a number", f.Name())
		}
		body, readErr := migrationFS.ReadFile("migrations/" + f.Name())
		if readErr != nil {
			return readErr
		}
		sql := string(body)
		if strings.Contains(sql, "{dims}") {
			if s.dims == 0 {
				continue // embeddings not enabled
			}
			sql = strings.ReplaceAll(sql, "{dims}", strconv.Itoa(s.dims))
		}
		var done bool
		if err = tx.QueryRow(ctx, s.q(`SELECT EXISTS (SELECT 1 FROM {s}.schema_migrations WHERE version = $1)`), num).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		if _, err = tx.Exec(ctx, s.q(sql)); err != nil {
			return fmt.Errorf("migration %s: %w", f.Name(), err)
		}
		if _, err = tx.Exec(ctx, s.q(`INSERT INTO {s}.schema_migrations (version) VALUES ($1)`), num); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// versionID resolves name and ref (version or digest) to a graph_versions id.
func (s *Store) versionID(ctx context.Context, q querier, name, ref string) (int64, error) {
	var id int64
	err := q.QueryRow(ctx, s.q(`
		SELECT v.id FROM {s}.graph_versions v JOIN {s}.graphs g ON g.id = v.graph_id
		WHERE g.name = $1 AND (v.version = $2 OR v.digest = $2)
		ORDER BY (v.version = $2) DESC, v.created_at, v.id LIMIT 1`), name, ref).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, store.ErrNotFound
	}
	return id, err
}
