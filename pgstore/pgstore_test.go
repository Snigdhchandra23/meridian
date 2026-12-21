package pgstore_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/akhiljns/meridian/analysis"
	"github.com/akhiljns/meridian/embed"
	"github.com/akhiljns/meridian/engine"
	"github.com/akhiljns/meridian/graph"
	"github.com/akhiljns/meridian/pgstore"
	"github.com/akhiljns/meridian/store"
	memstore "github.com/akhiljns/meridian/store/memory"
	"github.com/akhiljns/meridian/storetest"
)

// These tests need a PostgreSQL with the pgvector extension. Set
// MERIDIAN_PG_DSN, for example:
//
//	docker run -d -p 54329:5432 -e POSTGRES_PASSWORD=test -e POSTGRES_DB=meridian_test pgvector/pgvector:pg16
//	MERIDIAN_PG_DSN=postgres://postgres:test@localhost:54329/meridian_test go test ./...
//
// Each test uses its own schema and drops it afterwards.

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error
)

func getPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MERIDIAN_PG_DSN")
	if dsn == "" {
		t.Skip("MERIDIAN_PG_DSN not set")
	}
	poolOnce.Do(func() { pool, poolErr = pgxpool.New(context.Background(), dsn) })
	if poolErr != nil {
		t.Fatal(poolErr)
	}
	return pool
}

func newStoreOpts(t *testing.T, opts ...pgstore.Option) *pgstore.Store {
	t.Helper()
	p := getPool(t)
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	schema := "mt_" + hex.EncodeToString(b[:])
	s, err := pgstore.New(p, append([]pgstore.Option{pgstore.WithSchema(schema)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = p.Exec(context.Background(), `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`) })
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func newStore(t *testing.T) *pgstore.Store { return newStoreOpts(t, pgstore.WithEmbeddings(3)) }

func TestConformance(t *testing.T) {
	t.Run("Store", func(t *testing.T) { storetest.Store(t, newStore) })
	t.Run("Versions", func(t *testing.T) { storetest.Versions(t, newStore) })
	t.Run("WeightSets", func(t *testing.T) { storetest.WeightSets(t, newStore) })
	t.Run("Decisions", func(t *testing.T) { storetest.Decisions(t, newStore) })
	t.Run("Analyzer", func(t *testing.T) {
		storetest.Analyzer(t, newStore, func(_ *testing.T, s *pgstore.Store) analysis.Analyzer { return s })
	})
	t.Run("Index", func(t *testing.T) {
		storetest.Index(t, newStore, func(_ *testing.T, s *pgstore.Store) *pgstore.Store { return s }, 3)
	})
}

// randomDoc builds a valid graph with mixed-case ids (to expose collation
// differences between Go and Postgres) and every edge type.
func randomDoc(r *mrand.Rand, version string) *graph.Document {
	pool := []string{"a", "B", "_x", "a1", "A1", "z", "m-1", "Q", "b", "n_2", "C3", "k"}
	r.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	n := 3 + r.Intn(len(pool)-2)
	d := &graph.Document{Name: "rg", Version: version}
	for _, id := range pool[:n] {
		d.Nodes = append(d.Nodes, graph.Node{ID: id, Entry: r.Intn(4) == 0, Weights: map[string]graph.Weight{"v": graph.Weight(fmt.Sprint(1 + r.Intn(5)))}})
	}
	types := []graph.EdgeType{graph.EdgeNext, graph.EdgeNext, graph.EdgeNext, graph.EdgeRequires, graph.EdgeExcludes, graph.EdgeBoosts}
	seen := map[[3]string]bool{}
	for i := 0; i < n*2; i++ {
		from, to := d.Nodes[r.Intn(n)].ID, d.Nodes[r.Intn(n)].ID
		typ := types[r.Intn(len(types))]
		if from == to && typ != graph.EdgeNext {
			continue
		}
		k := [3]string{from, to, string(typ)}
		if seen[k] {
			continue
		}
		seen[k] = true
		e := graph.Edge{From: from, To: to, Type: typ}
		if typ == graph.EdgeBoosts {
			e.Weight = 1.5
		} else if typ == graph.EdgeNext && r.Intn(3) == 0 {
			e.Weight = 0.5
		}
		d.Edges = append(d.Edges, e)
	}
	if r.Intn(2) == 0 {
		d.Scorer = "v"
	}
	return d
}

func jsonEq(t *testing.T, what string, got, want any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("%s:\n  sql  %s\n  ref  %s", what, g, w)
	}
}

// The SQL analysis must agree with the in-memory reference on arbitrary graphs.
func TestAnalysisMatchesReferenceOnRandomGraphs(t *testing.T) {
	ctx := context.Background()
	pg := newStoreOpts(t)
	ref := memstore.New()
	refAn := analysis.Reference(ref)

	for seed := int64(1); seed <= 60; seed++ {
		r := mrand.New(mrand.NewSource(seed))
		d1, d2 := randomDoc(r, fmt.Sprintf("%d-a", seed)), randomDoc(r, fmt.Sprintf("%d-b", seed))
		d1.Name, d2.Name = fmt.Sprintf("rg%d", seed), fmt.Sprintf("rg%d", seed)
		for _, d := range []*graph.Document{d1, d2} {
			if _, err := pg.Put(ctx, d); err != nil {
				t.Fatalf("seed %d: pg put: %v", seed, err)
			}
			if _, err := ref.Put(ctx, d); err != nil {
				t.Fatalf("seed %d: ref put: %v", seed, err)
			}
		}
		name, v1, v2 := d1.Name, d1.Version, d2.Version

		gotC, err := pg.CycleNodes(ctx, name, v1)
		if err != nil {
			t.Fatal(err)
		}
		wantC, _ := refAn.CycleNodes(ctx, name, v1)
		jsonEq(t, fmt.Sprintf("seed %d cycles", seed), gotC, wantC)

		gotU, err := pg.Unreachable(ctx, name, v1)
		if err != nil {
			t.Fatal(err)
		}
		wantU, _ := refAn.Unreachable(ctx, name, v1)
		jsonEq(t, fmt.Sprintf("seed %d unreachable", seed), gotU, wantU)

		for _, n := range d1.Nodes {
			for _, types := range [][]graph.EdgeType{nil, {graph.EdgeNext}, {graph.EdgeBoosts, graph.EdgeRequires}} {
				gd, err := pg.Downstream(ctx, name, v1, n.ID, types...)
				if err != nil {
					t.Fatal(err)
				}
				wd, _ := refAn.Downstream(ctx, name, v1, n.ID, types...)
				jsonEq(t, fmt.Sprintf("seed %d downstream %s %v", seed, n.ID, types), gd, wd)
				gu, err := pg.Upstream(ctx, name, v1, n.ID, types...)
				if err != nil {
					t.Fatal(err)
				}
				wu, _ := refAn.Upstream(ctx, name, v1, n.ID, types...)
				jsonEq(t, fmt.Sprintf("seed %d upstream %s %v", seed, n.ID, types), gu, wu)
			}
		}

		gotD, err := pg.Diff(ctx, name, v1, v2)
		if err != nil {
			t.Fatal(err)
		}
		wantD, _ := refAn.Diff(ctx, name, v1, v2)
		jsonEq(t, fmt.Sprintf("seed %d diff", seed), gotD, wantD)
	}
}

func TestMigrateIsIdempotentAndSafeConcurrently(t *testing.T) {
	ctx := context.Background()
	s := newStoreOpts(t) // migrated once already
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	// Several processes migrating a fresh schema at once.
	p := getPool(t)
	schema := "mt_conc_" + fmt.Sprint(os.Getpid())
	t.Cleanup(func() { _, _ = p.Exec(ctx, `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`) })
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := pgstore.New(p, pgstore.WithSchema(schema), pgstore.WithEmbeddings(3))
			if err == nil {
				err = c.Migrate(ctx)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Migrate: %v", err)
		}
	}
	var n int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM "`+schema+`".schema_migrations`).Scan(&n); err != nil || n != 2 {
		t.Errorf("migrations recorded = %d, %v; want 2", n, err)
	}
}

func TestEmbeddingsCanBeEnabledLater(t *testing.T) {
	ctx := context.Background()
	p := getPool(t)
	schema := "mt_later_" + fmt.Sprint(os.Getpid())
	t.Cleanup(func() { _, _ = p.Exec(ctx, `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`) })

	plain, err := pgstore.New(p, pgstore.WithSchema(schema))
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := plain.Upsert(ctx, "g", "1", "m", nil); !errors.Is(err, pgstore.ErrEmbeddingsDisabled) {
		t.Errorf("Upsert without embeddings: err = %v", err)
	}
	if _, err := plain.Search(ctx, "g", "1", "m", []float32{1, 0, 0}, 1); !errors.Is(err, pgstore.ErrEmbeddingsDisabled) {
		t.Errorf("Search without embeddings: err = %v", err)
	}
	if _, err := plain.Put(ctx, &graph.Document{Name: "g", Version: "1", Nodes: []graph.Node{{ID: "a"}}}); err != nil {
		t.Fatal(err)
	}

	// Turn vectors on for the same schema; existing data stays.
	withVec, err := pgstore.New(p, pgstore.WithSchema(schema), pgstore.WithEmbeddings(3))
	if err != nil {
		t.Fatal(err)
	}
	if err := withVec.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := withVec.Upsert(ctx, "g", "1", "m", []embed.Item{{NodeID: "a", Vector: []float32{1, 0, 0}}}); err != nil {
		t.Fatal(err)
	}
	if got, err := withVec.Search(ctx, "g", "1", "m", []float32{1, 0, 0}, 1); err != nil || len(got) != 1 || got[0].NodeID != "a" {
		t.Errorf("search after enabling: %+v, %v", got, err)
	}
}

func TestVectorValidation(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.Put(ctx, &graph.Document{Name: "g", Version: "1", Nodes: []graph.Node{{ID: "a"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Upsert(ctx, "g", "1", "m", []embed.Item{{NodeID: "a", Vector: []float32{1, 2}}}); err == nil {
		t.Error("wrong dimensions must fail")
	}
	if err := s.Upsert(ctx, "g", "1", "m", []embed.Item{{NodeID: "ghost", Vector: []float32{1, 2, 3}}}); err == nil {
		t.Error("unknown node must fail")
	}
	if err := s.Upsert(ctx, "g", "9", "m", []embed.Item{{NodeID: "a", Vector: []float32{1, 2, 3}}}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown version: err = %v, want ErrNotFound", err)
	}
	nan := float32(0)
	nan = nan / nan
	if err := s.Upsert(ctx, "g", "1", "m", []embed.Item{{NodeID: "a", Vector: []float32{nan, 0, 0}}}); err == nil {
		t.Error("NaN must fail")
	}
	// A failed batch must not leave partial vectors behind.
	if err := s.Upsert(ctx, "g", "1", "m", []embed.Item{
		{NodeID: "a", Vector: []float32{1, 0, 0}},
		{NodeID: "ghost", Vector: []float32{1, 0, 0}},
	}); err == nil {
		t.Fatal("batch with an unknown node must fail")
	}
	if got, _ := s.Search(ctx, "g", "1", "m", []float32{1, 0, 0}, 5); len(got) != 0 {
		t.Errorf("partial batch persisted: %+v", got)
	}
	if got, err := s.Search(ctx, "nope", "1", "m", []float32{1, 0, 0}, 5); err != nil || len(got) != 0 {
		t.Errorf("unknown graph search: %+v, %v", got, err)
	}
}

func TestConcurrentPuts(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	same := &graph.Document{Name: "g", Version: "1", Nodes: []graph.Node{{ID: "a"}, {ID: "b"}}, Edges: []graph.Edge{{From: "a", To: "b", Type: graph.EdgeNext}}}
	var wg sync.WaitGroup
	res := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := s.Put(ctx, same); res <- err }()
	}
	wg.Wait()
	close(res)
	for err := range res {
		if err != nil {
			t.Errorf("identical concurrent put: %v", err)
		}
	}
	if got, _ := s.Get(ctx, "g", "1"); len(got.Nodes) != 2 || len(got.Edges) != 1 {
		t.Errorf("stored %d nodes %d edges; projection must not be duplicated", len(got.Nodes), len(got.Edges))
	}

	// Different content under one version: exactly one wins, the rest are ErrImmutable.
	res2 := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.Put(ctx, &graph.Document{Name: "h", Version: "1", Nodes: []graph.Node{{ID: fmt.Sprintf("n%d", i)}}})
			res2 <- err
		}(i)
	}
	wg.Wait()
	close(res2)
	ok, immutable := 0, 0
	for err := range res2 {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, store.ErrImmutable):
			immutable++
		default:
			t.Errorf("unexpected: %v", err)
		}
	}
	if ok != 1 || immutable != 7 {
		t.Errorf("winners = %d, immutable = %d; want 1 and 7", ok, immutable)
	}
}

func TestInvalidOptions(t *testing.T) {
	for _, name := range []string{"", "Bad", "has-dash", "a;drop", `q"`} {
		if _, err := pgstore.New(nil, pgstore.WithSchema(name)); err == nil {
			t.Errorf("schema %q must be rejected", name)
		}
	}
	if _, err := pgstore.New(nil, pgstore.WithEmbeddings(-1)); err == nil {
		t.Error("negative dimensions must be rejected")
	}
}

// The whole path: store a graph, load it by digest, evaluate, record the
// decision, and find it again by the inputs hash.
func TestEngineEndToEnd(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)

	f, err := os.Open("../examples/credit/graph.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := graph.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := s.Put(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := s.Get(ctx, doc.Name, digest)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Compile(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if eng.Digest() != digest {
		t.Fatalf("a graph read back from Postgres has a different digest: %s vs %s", eng.Digest(), digest)
	}

	// Same answer as compiling the original document.
	orig, err := engine.Compile(doc)
	if err != nil {
		t.Fatal(err)
	}
	facts := map[string]any{"overdue_amount": 5000, "card_utilisation_pct": 80, "enquiries_6m": 4,
		"has_dormant_card": false, "active_loans": 1, "has_pay_in_3": false}
	got, err := eng.Evaluate(ctx, facts)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := orig.Evaluate(ctx, facts)
	jsonEq(t, "evaluation of the stored graph", got, want)

	d, err := engine.DecisionOf(got)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	found, err := s.FindDecisions(ctx, doc.Name, got.InputsHash, 0)
	if err != nil || len(found) != 1 || found[0].Digest != digest || len(found[0].Next) == 0 {
		t.Errorf("FindDecisions = %+v, %v", found, err)
	}
}
