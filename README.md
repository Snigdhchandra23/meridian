# Meridian

A domain-agnostic decision graph library for Go. Describe options as a weighted graph, give it facts about the current situation, and get back a decision tree: what can be done now, what each choice opens up, and which paths matter most.

Meridian knows nothing about any domain. The example in [examples/credit](examples/credit) models "what can someone do to improve a credit profile", but the same engine works for any "what should happen next" problem.

Status: early but working. The evaluator, all four edge types, effects, weight sets, a storage abstraction with a conformance suite, and a PostgreSQL + pgvector backend are built and tested. See [DESIGN.md](DESIGN.md).

## Idea

- **Facts** are a typed map you pass in.
- **Nodes** are options. Each has an `applies_when` condition and named **weights** (for example `impact` and `effort`) that are constants or expressions over the facts. A **scorer** combines them (`impact / effort`).
- **Edges** say how options relate: `next` (taking one opens another), `requires` (blocked until a prerequisite is on the path), `excludes` (cannot share a path) and `boosts` (raises another option's score). Each can carry a condition.
- **Effects** let a node predict how the facts change if it is taken, so later steps on that path are judged against the changed facts ("clear overdue" makes "apply for a card" possible).
- A **weight set** overrides node weights without changing the graph version, so weights can be tuned (by hand or by a model) and audited separately.
- Expressions are [CEL](https://cel.dev): typed, deterministic, and checked when the graph is loaded.
- The result is a **forest**: several entry points, branches, ranked paths, plus the list of options actionable right now. Every node and edge decision is recorded in a trace.
- Same facts and same graph version always give the same result. Evaluation does no I/O.
- A graph version is identified by a content digest (`sha256:...`).

## Use

```go
f, _ := os.Open("graph.json")
doc, _ := graph.Parse(f)
eng, err := engine.Compile(doc) // every expression is type-checked here
res, err := eng.Evaluate(ctx, map[string]any{
    "overdue_amount": 5000, "card_utilisation_pct": 80, // ...
})
for _, n := range res.Next { fmt.Println(n.ID, n.Score, n.Best) }
```

## CLI

```
go run ./cmd/meridian validate examples/credit/graph.json
go run ./cmd/meridian digest   examples/credit/graph.json
go run ./cmd/meridian test     examples/credit/graph.json examples/credit/cases.json
go run ./cmd/meridian eval     examples/credit/graph.json facts.json
```

Golden cases (facts plus expected decisions) make a graph or weight change visible in review.

## Storage

Evaluation never touches storage: load a graph version, compile it, evaluate in memory. Storage is a set of small capability interfaces, so you choose where things live and can mix backends:

| Capability | Interface |
| --- | --- |
| Graph versions (required) | `store.Store` |
| Listing versions | `store.Lister` |
| Weight sets | `store.WeightSetStore` |
| Decision records (ids, inputs hash, trace; never facts) | `store.DecisionLog` |
| Graph analysis: downstream, upstream, cycles, unreachable nodes, diff | `analysis.Analyzer` |
| Vector search over nodes | `embed.Index` |

Included: `store/memory`, `store/file`, and [pgstore](pgstore), a separate module for plain PostgreSQL (including Amazon RDS) with optional pgvector and no graph extension. Backends for Apache AGE or Amazon Neptune can be written against the same interfaces; `storetest` is the conformance suite a backend must pass.

```go
pool, _ := pgxpool.New(ctx, dsn)
pg, _ := pgstore.New(pool, pgstore.WithSchema("meridian"), pgstore.WithEmbeddings(1536))
_ = pg.Migrate(ctx)

digest, _ := pg.Put(ctx, doc)                      // immutable, identified by digest
doc, _ = pg.Get(ctx, "credit-roadmap", digest)     // by version or digest
eng, _ := engine.Compile(doc)
res, _ := eng.Evaluate(ctx, facts)

rec, _ := engine.DecisionOf(res)                   // ids, inputs hash, trace
_, _ = pg.RecordDecision(ctx, rec)

impact, _ := pg.Downstream(ctx, "credit-roadmap", digest, "clear_overdue") // recursive CTE
```

## Testing

```
make test       # core: no dependencies
make test-pg    # starts a pgvector Postgres in Docker and runs the pgstore tests
```

## Licence

Apache-2.0. See [LICENSE](LICENSE).

## Viewer and editor

```
meridian serve examples/credit/graph.json
```

Opens a local page (127.0.0.1:8787) where you enter facts, see the ranked paths, "do next" list and trace on the graph, compare weight sets (`-weights file`), and edit the graph. Edits are checked live by the same compiler the engine uses; saving writes an immutable version to the store, and "Write file" updates the JSON file you started from. The server only accepts loopback connections unless you pass `-allow-remote`, and it has no authentication, so do not expose it. Use `-readonly` to disable editing.

`meridian graph [-format mermaid|dot] [-facts f.json] graph.json` prints a diagram for docs.

## Building graphs with an AI

[USAGE.md](USAGE.md) is a self-contained guide for AI agents (and people) on how to write a graph, test it with golden cases and what the engine cannot do. Give it to an agent together with your request.
