# Meridian: repo context

Read this first. It is kept current by the rule at the bottom.

## What this is

Meridian is an Apache-2.0, domain-agnostic decision graph library in Go (`github.com/akhiljns/meridian`). Callers describe options as a weighted graph, pass facts, and get back a decision forest (ranked paths, a "do next" list, and a trace). The core must never contain domain vocabulary; credit appears only in `examples/credit`. The repo is public, so keep private or employer-specific details out of every file.

AI-readable authoring guide for building graphs: [USAGE.md](USAGE.md) (keep it in step with the document format). Plan and decisions: [DESIGN.md](DESIGN.md). User-facing intro: [README.md](README.md).

## Invariants (do not break)

1. **Evaluation is pure.** `engine.Evaluate` does no network, database, clock or randomness. Same facts + same graph digest = same result, byte for byte (ties break by node id; sums run in sorted order).
2. **Load-time failure.** Every expression is type-checked in `engine.Compile`. A bad graph must fail there, not at evaluation.
3. **Versions are immutable.** A graph version is identified by the digest of its canonical form. A store never overwrites a version with different content.
4. **No silent ignoring.** A feature the engine does not support is a compile error, never a no-op.
5. **Facts are never stored** by the library. Only graph definitions, embeddings and (later) decision records with `inputs_hash` and trace.
6. **Core has no database dependency.** Backends are separate modules behind the capability interfaces in `store/`, `analysis/` and `embed/`. A backend never changes evaluation results, because the engine runs on an in-memory snapshot. Any backend must pass `storetest`. The Postgres target is plain tables + pgvector (RDS has no AGE); AGE and Neptune backends are possible later against the same interfaces.
7. Expressions are CEL via `cel.dev/cel-go` (not `github.com/google/cel-go`, which no longer resolves).

## Layout

| Path | Role |
| --- | --- |
| `graph/` | Document model, validation, canonical form, digest, WeightSet |
| `expr/` | CEL wrapper: schema, typed compile, fact coercion |
| `engine/` | `Compile`, `WithWeightSet`, `Evaluate`, `DecisionOf`, `InputsHash` |
| `trace/` | Trace types |
| `store/` | Capability interfaces: Store, Lister, WeightSetStore, DecisionLog |
| `store/memory/`, `store/file/` | Reference backends |
| `analysis/` | `Analyzer` interface and in-memory `Reference` |
| `embed/`, `embed/memory/` | `Embedder` and `Index` interfaces; in-memory exact index |
| `storetest/` | Conformance suites. Every backend must pass them |
| `meridiantest/` | Golden-case runner (facts to expected decisions) |
| `render/` | Mermaid and DOT export of a graph, optionally marked with an evaluation result |
| `viewer/` | `meridian serve`: local HTTP API + embedded vanilla-JS viewer/editor (`web/`), JS unit tests (`jstest/`), optional headless-Chrome test (`e2e/`) |
| `cmd/meridian/` | CLI: validate, digest, test, eval, graph, serve |
| `examples/credit/` | Example graph, cases, weight set, tests. Data only |
| `pgstore/` | Separate module: Postgres + pgvector backend (recursive CTEs, no AGE) |

## Commands

```
make test       # JS unit tests + core: go vet + go test
make e2e        # optional: viewer in headless Chrome (needs Node and Chrome)
meridian serve examples/credit/graph.json   # viewer/editor on 127.0.0.1:8787
make test-pg    # Docker pgvector Postgres, then pgstore tests (MERIDIAN_PG_DSN)
make pg-down    # remove the test container
go run ./cmd/meridian test examples/credit/graph.json examples/credit/cases.json
```

pgstore is its own module, so `go test ./...` at the root does not run it; use `make test-pg`. Without `MERIDIAN_PG_DSN` its tests skip. Run vet and tests before saying anything is done. Changing a weight or edge in the credit example needs a deliberate golden-case update, never a blind one.

## Conventions

- Graph documents are JSON, parsed with unknown fields rejected. Weights are CEL numeric expressions; a bare JSON number is allowed.
- Facts are declared in the document `schema` (`int`, `double`, `bool`, `string`, `list<...>`, `map`, `dyn`). Int/double comparison is allowed; arithmetic is strict.
- A missing fact drops the nodes/edges that read it and is recorded in the trace; a wrongly typed fact fails the evaluation.
- Edge `weight` 0 means 1 for `next`; `boosts` needs a weight above 0; `requires`/`excludes` take none. `max_depth` counts next-steps from a root.
- `requires`/`excludes`/`boosts` are decided per path. `effects` read the pre-state, apply together, and are per path; the caller's facts are never modified.
- SQL backends must order with byte order (`COLLATE "C"`) to match Go. Expected values in `storetest` are worked out by hand; do not copy them from a backend's output.
- Table-driven tests, stdlib `testing` only. Wrap errors with context; return, do not log.

## Status

Done: viewer (read-only: facts form, live eval, trace, weight-set compare, Mermaid/DOT export) and editor (edit nodes/edges/weights/effects/schema, live validation via `engine.Compile`, undo, immutable save, write-file); phase 1 (core evaluator, file store, CLI, golden cases); phase 2 (requires, excludes, boosts, effects, aggregates, WeightSets); phase 3 (capability interfaces, conformance suite, memory and file backends, `pgstore` on PostgreSQL 16 + pgvector, tested with a randomised SQL-vs-reference analysis check).

Next, in order:
1. CLI: `diff`, release check, weight set support in `eval`/`test`.
2. Policy (guardrail) hook in the engine.
3. `agestore` and `neptunestore` modules against the same interfaces and `storetest`.
4. Model re-ranking inside the allowed set, shadow mode first.

## Open points

- Whether to tag the core so `pgstore` can drop its local `replace` directive.
- Default path aggregate is `sum` with depth discount 0.8; revisit with real usage.
- Not yet committed or pushed: nothing is committed until the owner says so.

## Change log

Newest first. One line per change: date, what, why if not obvious.

- 2026-12-22: `USAGE.md`: full authoring guide written for AI agents (format, semantics, CEL gotchas, procedure, limits). Its example was run through the CLI. Fixed viewer connect bug (pointer capture swallowed node clicks); e2e now uses real mouse clicks.

- 2026-12-22: Viewer and editor. `render/` (Mermaid, DOT), `viewer/` (loopback-only server with Host check, `X-Meridian` header on writes, body cap, CSP; UI built with textContent only), CLI `graph` and `serve` plus `-weights` on `eval`/`test`. Default store `.meridian/store` (git-ignored). No auth by design; SVG export only from the page. Weight sets are selectable, not editable, in the UI. Mermaid/DOT output not validated with the real tools.

- 2026-12-21: Phase 2 and 3. Edge types requires/excludes/boosts, node effects, aggregates, WeightSets. Storage split into capability interfaces (`store`, `analysis`, `embed`) with memory/file backends and the `storetest` conformance suite. New `pgstore` module (plain Postgres + pgvector, recursive-CTE analysis, migrations). Credit example now uses effects, requires and boosts. Makefile and Docker-based pg tests. Mutation-checked: removing `COLLATE "C"` makes the randomised SQL-vs-reference test fail.
- 2026-12-21: Phase 1 scaffold. Graph model, digest, CEL engine with `next` edges, trace, file store, golden runner, CLI, credit example, tests. Added `CLAUDE.md`.

## Keeping this file current (rule for any agent working here)

After every change that touches code, layout, behaviour, a decision or the plan, update this file in the same piece of work:

- add a line to the **Change log** (newest first, with the date);
- move items in **Status** and **Next** when a phase or step is done;
- add or remove **Invariants** and **Conventions** if a decision changed them;
- keep the **Layout** table matching the real directories;
- resolve or add **Open points**.

Keep it short. Do not paste code or long explanations here; link to DESIGN.md or the file instead. If DESIGN.md and this file disagree, fix both.
