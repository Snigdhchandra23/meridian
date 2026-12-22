# Meridian usage guide (written for AI agents and for humans)

This file tells you how to design and write a Meridian decision graph. Read it from top to bottom before writing a graph. Every rule below comes from the code, and the examples in sections 3 and 14 were validated with the real CLI.

If you are an AI agent that was asked "build a graph for X", jump to [section 12 (the build procedure)](#12-the-procedure-for-building-a-graph-from-a-request) and use the rest as reference.

---

## 1. What Meridian is

Meridian takes a **graph of options** and a set of **facts** and returns a **decision forest**: the options a subject can take now, the follow-up steps each opens, ranked paths, and a trace that explains every inclusion and exclusion.

- You describe options as **nodes** and relationships as **edges**. Both can have conditions and weights written as expressions.
- Callers pass **facts** (plain JSON values about the subject, such as `{"overdue_amount": 5000}`).
- The engine is **pure and deterministic**. The same facts and the same graph always give the same result. It does no network calls, database reads, clock reads or random choices.
- The graph is **domain-agnostic**. The engine knows nothing about credit, support tickets, deployments or onboarding. All domain meaning lives in your JSON graph file (the node ids, the fact names, the `payload`).
- The engine **ranks and filters**. It does not *do* anything. Your service reads the result and acts on it (shows the "do next" list, sends a message, and so on).

The result answers: *"Given these facts, what can this subject do next, how much does each choice matter, and what could follow it?"*

## 2. How you use it (three ways)

| You want to | Use |
| --- | --- |
| Author and check a graph | the CLI: `meridian validate`, `meridian test`, `meridian eval` |
| Look at it, try facts, tweak it by hand | the viewer/editor: `meridian serve graph.json` |
| Call it from a service | the Go library: `graph.Parse` → `engine.Compile` → `Evaluate` |

The graph is **one JSON file**. An AI agent builds a graph by writing that file (and a cases file, section 9), then running the CLI to prove it is valid and behaves as intended.

Install the CLI from the repo root:

```
go install ./cmd/meridian        # puts `meridian` in $(go env GOPATH)/bin
# or, without installing:
go run ./cmd/meridian <command> ...
```

## 3. A complete, minimal example

A small generic graph. Domain: getting a service ready to release. (It is only an example; the engine does not know what a "release" is.)

`graph.json`

```json
{
  "name": "release-readiness",
  "version": "1",
  "description": "What a team can do to get a service ready to release.",
  "schema": {
    "failing_tests": "int",
    "coverage_pct": "double",
    "has_runbook": "bool",
    "open_blockers": "int"
  },
  "scorer": "impact / effort",
  "settings": { "max_depth": 3, "beam_width": 4 },
  "nodes": [
    {
      "id": "fix_failing_tests",
      "kind": "action",
      "entry": true,
      "payload": { "label": "Fix the failing tests" },
      "applies_when": "failing_tests > 0",
      "weights": { "impact": "failing_tests > 5 ? 90 : 60", "effort": 3 },
      "effects": { "failing_tests": "0" }
    },
    {
      "id": "close_blockers",
      "kind": "action",
      "entry": true,
      "payload": { "label": "Close open blockers" },
      "applies_when": "open_blockers > 0",
      "weights": { "impact": 100, "effort": 4 },
      "effects": { "open_blockers": "0" }
    },
    {
      "id": "raise_coverage",
      "kind": "action",
      "entry": true,
      "payload": { "label": "Raise test coverage to 80%" },
      "applies_when": "coverage_pct < 80.0",
      "weights": { "impact": 30, "effort": 5 },
      "effects": { "coverage_pct": "80.0" }
    },
    {
      "id": "write_runbook",
      "kind": "action",
      "entry": true,
      "payload": { "label": "Write the runbook" },
      "applies_when": "!has_runbook",
      "weights": { "impact": 40, "effort": 2 },
      "effects": { "has_runbook": "true" }
    },
    {
      "id": "run_release",
      "kind": "action",
      "payload": { "label": "Run the release" },
      "applies_when": "failing_tests == 0 && open_blockers == 0",
      "weights": { "impact": 100, "effort": 1 }
    }
  ],
  "edges": [
    { "from": "fix_failing_tests", "to": "run_release", "type": "next" },
    { "from": "close_blockers", "to": "run_release", "type": "next" },
    { "from": "write_runbook", "to": "run_release", "type": "next", "weight": 0.6 },
    { "from": "write_runbook", "to": "run_release", "type": "boosts", "weight": 1.2 }
  ]
}
```

`facts.json`

```json
{ "failing_tests": 8, "coverage_pct": 71.5, "has_runbook": false, "open_blockers": 0 }
```

Run it:

```
meridian validate graph.json                 # structure + every expression type-checked
meridian eval graph.json facts.json          # prints the result as JSON
meridian graph graph.json                    # Mermaid diagram (add -format dot for Graphviz)
meridian serve graph.json                    # visual viewer/editor at http://127.0.0.1:8787
```

Reading the result for these facts: the "next" list holds `fix_failing_tests`, `write_runbook` and `raise_coverage` (the entry nodes whose `applies_when` is true). `close_blockers` is absent because `open_blockers` is 0. `run_release` appears *under* `fix_failing_tests` because that node's **effect** sets `failing_tests` to 0 for the rest of that path, which makes `run_release.applies_when` true. It does not appear under `write_runbook`, because on that path `failing_tests` is still 8.

## 4. The document format (every field)

A graph is one JSON object. **Unknown fields are rejected**, so a typo is an error, not a silent no-op.

### 4.1 Top level

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | yes | Graph name. Identifies the graph in stores and results. |
| `version` | yes | Version string you choose (`"1"`, `"2"`, `"2026-01-15"`). |
| `description` | no | Free text for humans. |
| `schema` | no, but needed for any fact an expression reads | Map of fact name → type (section 5). |
| `scorer` | no | CEL expression over the weight **dimension names** that yields a node's score. Empty means the **sum of all the node's dimensions**. |
| `settings` | no | Search limits (4.2). |
| `nodes` | yes, at least one | Array of nodes (4.3). |
| `edges` | no | Array of edges (4.4). |

### 4.2 `settings`

All optional. Zero or missing means the default.

| Field | Default | Meaning |
| --- | --- | --- |
| `max_depth` | 4 | Maximum number of `next` steps below a root. `0` in the file means "use the default", it does not mean "no follow-ups". |
| `beam_width` | 5 | Maximum children kept per node (the best ones, by `best` score). |
| `min_score` | 0 | Drop any node whose score (after boosts) is below this. |
| `depth_discount` | 0.8 | Each step's contribution is multiplied by `depth_discount ^ depth`. Use `1` for no discount. |
| `max_paths` | 50 | Cap on the flat `paths` list in the result. |
| `aggregate` | `"sum"` | How step contributions combine into a path score: `sum`, `max` or `mean`. |

### 4.3 Nodes

| Field | Required | Meaning |
| --- | --- | --- |
| `id` | yes | Unique within the graph. Use stable `snake_case`. Ids are how edges, cases and your service refer to the node. They also break score ties (alphabetical, byte order). |
| `kind` | no | Free label for your service (`action`, `question`, `check`). The engine only echoes it back. |
| `tags` | no | Array of free labels. Echoed in the document, not used in scoring. |
| `payload` | no | Any JSON object. **The engine never reads it.** Put whatever your service needs to render or execute the option: a display key, copy, a URL, a template id. Prefer keys (`"text_key"`) over long copy so the graph stays about decisions, not wording. |
| `entry` | no | `true` makes the node a possible starting point (a root). See 6.1. |
| `applies_when` | no | Boolean CEL expression. If false, the node is not applicable (not offered). Missing means always applicable. |
| `weights` | no | Map of **dimension name → number or CEL expression**. These feed the score. |
| `effects` | no | Map of **fact name → CEL expression**: how taking this node is predicted to change the facts for the rest of the path (section 8). |

### 4.4 Edges

| Field | Required | Meaning |
| --- | --- | --- |
| `from` | yes | Source node id (must exist). |
| `to` | yes | Target node id (must exist). |
| `type` | yes | `next`, `requires`, `excludes` or `boosts`. |
| `when` | no | Boolean CEL expression. The edge applies only when true. |
| `weight` | depends | See the table below. Never negative. |

| `type` | Meaning | `weight` |
| --- | --- | --- |
| `next` | Taking `from` opens `to` as a follow-up step. | Multiplier on the target's contribution. Missing or `0` means `1`. |
| `requires` | `to` is blocked on a path until `from` is on that path. If `when` is present and **false**, the requirement is waived. | Must not be set. |
| `excludes` | `from` and `to` cannot share a path (symmetric). Whichever is taken first on the path blocks the other. | Must not be set. |
| `boosts` | With `from` on the path, `to`'s score is multiplied by `weight`. Below 1 is a penalty. | **Required, above 0** (the factor). |

Other structural rules: no two edges with the same `from`, `to` and `type`; `requires`, `excludes` and `boosts` edges cannot point at their own source.

### 4.5 Weights: bare number or expression

A weight is either a JSON number (`100`, `0.5`) or a string holding a CEL numeric expression (`"card_utilisation_pct > 60.0 ? 80 : 50"`). Dimension names are yours (`impact`, `effort`, `urgency`, `risk`). Use as many as you like. Different nodes may define different dimensions; a dimension a node omits counts as `0` when a `scorer` is used.

## 5. Facts and the schema

Every fact an expression reads must be declared in `schema`. Types:

| Type | JSON value you pass |
| --- | --- |
| `int` | a whole number (`3`; `3.0` is accepted, `3.5` is an error) |
| `double` | any number |
| `bool` | `true` / `false` |
| `string` | a string |
| `list<string>`, `list<int>`, `list<double>` | a JSON array |
| `map` | a JSON object (string keys, any values) |
| `dyn` | anything |

Rules the engine enforces:

- **A wrongly typed fact fails the whole evaluation** (e.g. a string for an `int`).
- **A missing fact does not fail it.** Any node, edge or effect whose expression reads the missing fact is dropped for that evaluation, and the reason is recorded in the trace. A missing fact never means `0` or `false`.
- Extra facts that are not in the schema are ignored.
- `int` vs `double` **comparison** is allowed: `overdue_amount > 0` works for a `double` fact. **Arithmetic is strict**: `coverage_pct + 1` fails to compile for a `double` fact (use `coverage_pct + 1.0`), and `failing_tests * 0.5` fails for an `int` fact. When in doubt, write literals with the same type as the fact (`0.0` for doubles, `0` for ints).
- The library never stores facts.

## 6. How evaluation works

### 6.1 Roots (where the forest starts)

A node is a **root** (appears in `next`) if it is applicable and either:

- it has `"entry": true`, **or**
- it has **no incoming `next` edge** at all.

A node that is the target of a `next` edge and is not marked `entry` is only reachable as a follow-up. Mark the options a subject can start with as `entry: true`. Leave follow-up-only nodes unmarked.

### 6.2 Admitting a node onto a path

A node joins a path only if all of these hold, evaluated against the facts **as they are on that path** (after earlier effects):

1. `applies_when` is true (or absent).
2. Its weights evaluate without error.
3. Every `requires` edge into it is satisfied (the source is already on the path), or waived because its `when` is false.
4. No node already on the path has an `excludes` edge with it.
5. Its score, after boosts, is not below `min_score`.

A node never appears twice on one path (no cycles inside a path). Cycles in the graph are tolerated for that reason.

### 6.3 Scoring

1. Node score = `scorer` over its dimension values; with no `scorer`, the sum of its dimensions.
2. Boosts: for each `boosts` edge into the node whose source is on the path (and whose `when` holds), multiply the score by `weight`.
3. Step contribution = `depth_discount ^ depth × next-edge weight × score`. The root has depth 0 and edge weight 1.
4. Path score = the `aggregate` (`sum`, `max`, `mean`) of the contributions from root to this node.
5. A node's `best` = the highest path score in its subtree. Siblings are ordered by `best` (highest first), ties by id. At most `beam_width` children are kept.

### 6.4 Effects

Taking a node changes the facts for the **rest of that path only**. See section 8.

## 7. Expressions (CEL)

Conditions (`applies_when`, `when`) must be **boolean**. Weights and the `scorer` must be **numeric**. Expressions are [CEL](https://cel.dev). They are type-checked when the graph is compiled, so errors show up in `meridian validate`, never at evaluation time.

Useful forms:

```
overdue_amount > 0                                  comparison
active_loans < 3 && overdue_amount == 0.0           and / or / not  (&&  ||  !)
!has_runbook
region in ["IN", "SG"]                              membership in a literal list
size(tags) > 0                                      list size
tier == "gold"                                      string equality
status.startsWith("pre")                            string functions
score > 60.0 ? 80 : 50                              ternary (both branches must be numbers for a weight)
profile.age > 30                                    map access (fact declared as `map`)
impact / effort                                     scorer over dimension names
```

Gotchas:

- Inside a `scorer`, the variable names are the **weight dimensions**, not facts. Only dimensions that some node defines exist. `scorer: "impact / effort"` divides, so make sure `effort` is never `0` (a division by zero drops that node, noted in the trace).
- Quote JSON properly. An expression is a JSON string, so a CEL string literal inside it needs escaped quotes: `"applies_when": "tier == \"gold\""`.
- A weight expression whose branches mix int and double (`x ? 1 : 2.5`) can fail to compile. Make both branches the same type (`x ? 1.0 : 2.5`).
- Conditions on facts that may be absent: the node silently disappears for that evaluation. If you want "absent means a default", make the caller send the default; the engine will not invent one.

## 8. Effects (predicting what changes)

`effects` is `{ "<fact>": "<CEL expression>" }`.

- Every effect expression reads the facts **before** this node's effects; they are then applied **together** (so two effects that swap values work).
- Effects change the facts only for **descendants on the same path**. The caller's facts are never modified.
- Only `int`, `double`, `bool` and `string` facts can be changed, and the fact must be in `schema`. The expression must produce a compatible type (an `int` result may be stored in a `double` fact).
- A failing effect (for example it reads a missing fact) drops that node on that path and adds a warning to the trace.

Use effects when taking one step makes a later step possible or pointless: "paying the overdue amount sets it to 0, so applying for a new card becomes valid". Without effects, follow-up eligibility would be judged against the original facts and would be wrong.

## 9. Golden cases (how a graph is tested)

A cases file is a JSON array. Each case is facts plus what you expect. **Always write cases**: they are how a person (or another AI) confirms the graph does what was asked.

```json
[
  {
    "name": "failing_tests_come_first_and_unlock_release",
    "facts": { "failing_tests": 8, "coverage_pct": 71.5, "has_runbook": false, "open_blockers": 0 },
    "expect": {
      "next": ["fix_failing_tests", "write_runbook"],
      "absent": ["close_blockers"],
      "paths": [["fix_failing_tests", "run_release"]]
    }
  }
]
```

| `expect` field | Passes when |
| --- | --- |
| `next` | these ids equal the **first N** ids of the ranked `next` list, in that order |
| `absent` | none of these ids appears **anywhere** in the forest (root or follow-up) |
| `paths` | each listed id sequence appears as an exact path in `paths` |

Empty or missing fields assert nothing. Unknown fields are rejected. Run: `meridian test graph.json cases.json`. A non-zero exit code means a case failed, and each failed assertion is printed.

Write cases for: each entry node being offered, each entry node being hidden, each `requires` (blocked and waived), each `excludes`, each `boosts` (rank changes), each effect that unlocks a follow-up, and a missing-fact case.

## 10. Weight sets (tuning without changing the graph)

A weight set overrides node weights while the graph version and digest stay the same. Use one to tune from product feedback or a learned model.

```json
{
  "graph": "release-readiness",
  "name": "blockers-first",
  "version": "1",
  "overrides": {
    "close_blockers": { "impact": 150 }
  }
}
```

Rules: `graph` must match the graph's `name`; every override node and dimension must already exist in the graph; at least one override; replacements are numbers or expressions. Use it: `meridian eval -weights ws.json graph.json facts.json` (also `test`, `graph`, and `serve -weights ws.json`). The weight set has its own digest, recorded in the result.

## 11. Output (what your service receives)

`meridian eval` prints this JSON (the Go type is `engine.Result`):

```
{
  "graph_name": "...", "version": "...", "digest": "sha256:...",
  "weight_set": { "name", "version", "digest" },     // only when one was used
  "inputs_hash": "sha256:...",                        // hash of the facts the graph reads
  "next":  [ { "id", "score", "best" } ],             // root options, best first. THE "DO NEXT" LIST
  "forest":[ { "id", "kind", "payload", "score", "boost"?, "path_score", "best", "depth",
               "children": [ ...same shape... ] } ],  // free-flowing decision tree, one tree per root
  "paths": [ { "ids": ["a","b"], "score": 123.4 } ],  // every root-to-leaf route, best first
  "trace": {
    "nodes": [ { "id", "outcome", "weights", "score", "reached", "error"? } ],
    "edges": [ { "from", "to", "type", "fired", "error"? } ],
    "warnings": [ "..." ]
  }
}
```

Trace node `outcome` values: `eligible`, `not_applicable` (applies_when was false), `below_min_score`, `error` (an expression failed; the node was dropped, `error` says why). `reached: false` on an `eligible` node means depth or beam limits cut it. If a node is missing from `forest`, **read the trace to find out why** before changing the graph.

Your service should use `payload` to render each node. It should store `digest` and `inputs_hash` (not the facts) if it logs decisions.

## 12. The procedure for building a graph from a request

Follow these steps in order. Do not skip step 1 or step 8.

1. **Write down the subject, the facts and the goal.** What does a subject (a user, a ticket, a service) look like, which facts are known at decision time, and what are "good outcomes"? List the facts with a type each. If a fact will not exist at decision time, do not use it.
2. **List candidate actions as nodes.** One node per thing the subject can do. Name ids with `snake_case` verbs. Keep the core of each node domain-neutral in structure; put wording in `payload`.
3. **Choose weight dimensions.** Typically `impact` (how much it helps) and `effort`/`cost`/`risk` (how hard), with `"scorer": "impact / effort"`, or just one dimension called `impact`. Use constants first; use expressions only when the fact genuinely changes the importance.
4. **Decide the starting points.** Mark `entry: true` on everything a subject can do right now, in isolation. Do not mark follow-up-only steps.
5. **Add `applies_when`** so a node is only offered when it makes sense ("overdue > 0" for "pay overdue"). Prefer one clear condition per node.
6. **Add `next` edges** for follow-ups ("after A you can do B"). Use `weight` below 1 for a follow-up that matters less than a standalone option.
7. **Add the constraints** only when needed:
   - B must come after A: `requires` (A → B), with `when` if it only applies sometimes.
   - A and B are alternatives: `excludes`.
   - A makes B more valuable (or less, with a factor below 1): `boosts`.
   - Taking A changes a fact that B depends on: `effects` on A.
8. **Validate and test.** Run `meridian validate graph.json`; fix every error. Write `cases.json` (section 9) from the *request's own examples* ("a user with X should be told to do Y first") and run `meridian test graph.json cases.json`. Run `meridian eval` on a few facts and read the `trace`. Optionally open `meridian serve graph.json` to look at it.
9. **Report** the graph file, cases file, facts you assumed, and any request item you could not express and why (section 13).

A good graph is small and legible: usually 5 to 40 nodes. If you need hundreds, the graph is probably encoding data that belongs in the caller.

## 13. What Meridian cannot do (be honest about these)

If the request needs one of these, say so instead of faking it. **An unsupported feature must never be written as a no-op.** The engine rejects unknown fields on purpose.

- No loops over a collection of subjects, no time, no dates unless you pass them as facts (the engine reads no clock).
- No random choices, no probabilities beyond numeric weights you provide.
- No network, database or model calls inside an expression.
- Effects only change `int`, `double`, `bool` and `string` facts, not lists or maps.
- Expressions cannot read `payload`.
- No "or" between prerequisites. `requires` edges into one node are all required (each can be waived by its own `when`). Model "A or B" with a `when` that tests the fact set, or with separate nodes.
- No per-edge dimension weights: a `next` edge has one multiplier.
- The engine ranks; it does not execute. Execution belongs to the caller.

## 14. Worked patterns

### Prerequisite that only applies sometimes (`requires` + `when`)

"A new card needs card usage reduced, but only when utilisation is above 60%."

```json
{ "from": "reduce_card_usage", "to": "apply_new_card", "type": "requires", "when": "card_utilisation_pct > 60.0" }
```

If `when` is false, the requirement is waived and `apply_new_card` can stand alone.

### Alternatives (`excludes`)

```json
{ "from": "refund_order", "to": "replace_order", "type": "excludes" }
```

Both can be offered as roots, but one path never contains both.

### One step makes another more valuable (`boosts`)

```json
{ "from": "write_runbook", "to": "run_release", "type": "boosts", "weight": 1.2 }
```

`run_release` scores 20% higher on any path that already has `write_runbook`.

### A step changes the facts (`effects`)

```json
{ "id": "clear_overdue", "entry": true, "applies_when": "overdue_amount > 0",
  "weights": { "impact": 100, "effort": 1 },
  "effects": { "overdue_amount": "0.0" } }
```

### Computed effect from the pre-state

```json
"effects": { "balance": "balance - payment", "payment": "0.0" }
```

Both expressions read the facts before this node; they are applied together.

### Weight that depends on facts

```json
"weights": { "impact": "utilisation > 60.0 ? 80 : 50", "effort": 3 }
```

### A gated follow-up with a condition on the edge

```json
{ "from": "clear_overdue", "to": "apply_new_card", "type": "next", "when": "enquiries_6m < 3", "weight": 0.8 }
```

### Domain-agnostic payload

```json
"payload": { "text_key": "pay_on_time", "cta": "open_payments", "icon": "calendar" }
```

The graph returns the payload untouched. Your service owns what the keys mean.

## 15. Using the Go library

```go
import (
    "context"
    "os"

    "github.com/akhiljns/meridian/engine"
    "github.com/akhiljns/meridian/graph"
)

f, _ := os.Open("graph.json")
doc, err := graph.Parse(f)          // structure check; unknown fields rejected
if err != nil { /* fail startup */ }

eng, err := engine.Compile(doc)     // type-checks every expression; fails here, not later
if err != nil { /* fail startup */ }

res, err := eng.Evaluate(context.Background(), map[string]any{
    "failing_tests": 8, "coverage_pct": 71.5, "has_runbook": false, "open_blockers": 0,
})
// res.Next, res.Forest, res.Paths, res.Trace
```

- `engine.Engine` is immutable and safe for concurrent use. Compile once at startup and reuse it.
- `eng.WithWeightSet(ws)` returns a new engine with overrides; `eng.Digest()` and `eng.InputsHash(facts)` give stable identities.
- `engine.DecisionOf(res)` builds a record (ids, hashes, next list, trace, **no facts**) for a `store.DecisionLog`.
- Graph storage is optional and pluggable: `store/memory`, `store/file` and the separate `pgstore` module all implement `store.Store`. A graph version is identified by the digest of its canonical form and is **immutable**: saving different content under an existing version is an error. To change a graph, bump `version`.
- Golden cases can run as Go tests with `meridiantest`: `meridiantest.Run(t, eng, cases)`.

## 16. The viewer/editor

`meridian serve graph.json` opens a local page on `127.0.0.1:8787`.

- **View:** a facts form on the left, the ranked results and trace, the graph drawn with reached/cut/not-applicable states, and a path highlight. A weight set can be picked to compare rankings.
- **Edit:** turn on **Edit**, then add and edit nodes, edges, weights, effects and the schema. Edits are checked live with the real compiler. **Connect** lets you click a source node and then a target to add an edge (it stays on until Esc). Undo/redo work.
- **Save:** *Save version…* stores an immutable version in the store (`.meridian/store` by default). *Write file* overwrites the JSON file you started with. *Download JSON* saves a copy. *Export SVG* downloads the drawing.
- The viewer only accepts loopback connections unless you pass `-allow-remote`, and has **no authentication**. Do not expose it. `-readonly` turns editing off.

An AI agent writing a graph does not need the viewer; it is for people to review the result.

## 17. Common errors and fixes

| Error shows | Cause | Fix |
| --- | --- | --- |
| `unknown field "x"` | A typo or an unsupported field in the JSON | Use only the fields in section 4 |
| `name is required` / `version is required` | Missing top-level field | Add it |
| `duplicate id "x"` | Two nodes share an id | Make ids unique |
| `unknown from/to "x"` | An edge points at a missing node | Fix the id or add the node |
| `boosts edge needs a weight above 0` | A `boosts` edge without `weight` | Set `weight` to a factor such as `1.25` |
| `weight is not used by requires edges` | `weight` on `requires`/`excludes` | Remove it |
| `duplicate edge` | Same `from`, `to`, `type` twice | Merge them |
| `undeclared reference to 'x'` | An expression reads a fact missing from `schema` | Add the fact to `schema` |
| `expression ... has type double, want bool` | A condition is not boolean | Fix the expression |
| `no matching overload for '+' ...` | Int/double arithmetic mix | Use matching literals (`1.0` vs `1`) |
| `effect "x": fact is not in the schema` | An effect targets an undeclared fact | Declare it, or fix the name |
| `fact "x": want int, got ...` (at eval) | The caller sent the wrong type | Fix the caller |
| A node you expect is missing from `forest` | See the trace outcome for that id | Missing fact, false `applies_when`, an unmet `requires`, an `excludes`, or cut by `max_depth`/`beam_width`/`min_score` |
| `meridian: command not found` | Not installed | `go install ./cmd/meridian` and put `$(go env GOPATH)/bin` on your PATH |

## 18. Rules for an AI agent writing graphs

1. Output a **complete JSON file**, not fragments. Always include `name`, `version`, `schema`, `nodes`, `edges`.
2. Declare **every** fact an expression reads in `schema`, with the right type.
3. Write literals to match fact types (`0.0` for a `double`, `0` for an `int`).
4. Use **only** the fields in section 4. Never invent a field to express an idea. If the engine cannot express something, say so (section 13).
5. Keep domain wording in `payload` or in the node ids. Never change the engine to add domain terms.
6. **Never skip validation.** A graph is not done until `meridian validate` passes and `meridian test` passes on cases written from the request.
7. Do not edit an existing published version's content. Bump `version`; a version with different content is refused by the stores.
8. Never put real personal data in a graph or in cases; use made-up facts.
9. When you change weights or edges on an existing graph with golden cases, update the cases deliberately and tell the user what changed in the ranking. Do not edit expectations just to make tests pass.
10. State your assumptions (fact names, units, thresholds, what each weight means) in `description` and in your reply, so a person can correct them.
