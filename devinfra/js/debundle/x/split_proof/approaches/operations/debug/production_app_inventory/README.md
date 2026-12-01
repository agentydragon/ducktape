# Operations CLI on a private production app

Measurements, 2026-11-30: the [operations CLI](../../README.md) on a private
production app (Vite build, `browser-page` host profile). This report keeps the
measurements; open work lives in [PLAN.md](../../PLAN.md#reach-production-scale-application-bundles).
The harness and per-chunk detail (real names, snippets) live in the private repo
beside the app snapshot; this report names no app chunks or identifiers.

| Run     | Ducktape                                      | Includes                                                                   |
| ------- | --------------------------------------------- | -------------------------------------------------------------------------- |
| current | `eb16667a34` (#21112 tip; devel `1810c1f664`) | #21105 retained declarations, #21108 `new.target`, #21112 tagged templates |
| before  | `cdf8302bfa` (devel)                          | —                                                                          |

Landed after `1810c1f664`, not measured here: #21114 (any single-name
declaration whose initializer lowers moves), #21117 (destructuring declarations
move), #21118 (class expressions and effectful class definitions move), #21121
(allocation-only declarations that read bindings cross effects). All target
retained-declaration shapes or peel refusals below.

## Latest run: devel `ba1432d497`

Includes everything since `1810c1f664`: #21114/#21117/#21118 more movable
declarations, #21119 dynamic-import step 2, #21120 retained statements, #21121
and the no-throw stack #21135–#21161, #21122 concrete expression statements,
#21128 statements before `super()`, #21152/#21158 private names and `super` in
private members, the profiling speedups #21124–#21141.

|                                                     |     `cdf8302bfa` |                      `1810c1f664` |                  `ba1432d497` |
| --------------------------------------------------- | ---------------: | --------------------------------: | ----------------------------: |
| chunks accepting a trivial move, real input         |             8/84 |                              9/84 |                         79/84 |
| entry graph accepts a trivial move                  | after ~400 stubs |                     after 2 stubs | with no stubs (53 s, 2.4 GiB) |
| entry peel, units moved in one run (forward blocks) |                0 | 420 (at #21134 top, `e1f34954ec`) | 420 (5 blocks, 91 s, 2.4 GiB) |

Refused on real input at `ba1432d497`, each on its own units:

| Refusal                                                                               |                                     Chunks |
| ------------------------------------------------------------------------------------- | -----------------------------------------: |
| `opaque unit requires source-module or method context` (`super.x` in an IIFE wrapper) | 3 (1 lazy chunk, 2 classic-script workers) |
| direct `eval`                                                                         |                                          1 |
| `plan failed the placement, linkage or scope checks` (no unit named)                  |                                          1 |

No chunk is refused through the vendor chunk or the entry any more.

Accepted trivial moves, wall time and peak RSS:

| Graph                 | `1810c1f664`                        | `ba1432d497`                     |
| --------------------- | ----------------------------------- | -------------------------------- |
| entry + vendor        | 87–91 s, 3.3 GiB (after 2 stubs)    | 74 s, 2.4 GiB                    |
| lazy + entry + vendor | 113–182 s (median 125), 3.0–3.4 GiB | 51–81 s (median 68), 2.0–2.1 GiB |
| lazy + vendor         | 62–99 s (median 73), 1.8–2.3 GiB    | 36–68 s (median 40), 1.2–2.0 GiB |
| import-free           | 0.7–3.9 s                           | 0.5–8.7 s                        |

Counterfactual trials add nothing at `ba1432d497`: the entry graph needs no
stubs, so the 3 refused ES-module chunks refuse as on real input.

### Top blockers at `ba1432d497`

|   # | Blocker                                                                                                                                                                          | Extent                                                                                                          | PLAN item                                                                                              |
| --: | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
|   1 | entry peel: no cycle-free boundary across a lazy forward reference                                                                                                               | 1 reference spans 4,313 units; 244 lazy non-function forward reads in all; the peel stops after 420 units (~4%) | import cycles whose cross edges are hoisted functions or lazy reads                                    |
|   2 | units that use `import()` stay in their module; effectful units after them cannot run ahead of them (`may throw ahead`, `the linked state already exposes the region of unit N`) | 14 such units inside the span (lazy component loaders, async functions, 1 class); 41 in the entry               | dynamic-import step 3; initializers outside the proven fragment cannot run ahead; isolated read region |
|   3 | `super.x` in an IIFE wrapper (`opaque unit requires source-module or method context`)                                                                                            | 3 chunks: 1 lazy chunk, 2 classic-script workers                                                                | `super.x` in units that lower opaquely; classic scripts                                                |
|   4 | direct `eval`                                                                                                                                                                    | 1 chunk                                                                                                         | direct `eval`                                                                                          |
|   5 | `plan failed the placement, linkage or scope checks`, no unit named                                                                                                              | 1 import-free chunk                                                                                             | uninformative whole-plan refusals                                                                      |

Also refused while peeling: one top-level `if` statement inside the span
(`unsupported unit N`). With the reader of the long forward reference kept in
the entry, the next effectful units refuse to run ahead of it, one per run.

Sections below describe the `cdf8302bfa` and `1810c1f664` runs.

Input: 84 chunks, 46,977 top-level units (`topLevelStatements` ordinals).

- Entry: 9,709 units, ~7 MB. Statically imports a vendor chunk: 20,033 units, ~10 MB.
- Lazy chunks:
  - 52 are `import()` targets and 17 are their static dependencies.
  - 62 statically reach the vendor chunk; 19 of those also reach the entry.
  - No namespace imports or re-exports.
- 3 classic-script workers (IIFE).

Method:

- **Trial.** Move one chunk's first executable unit into a new worker, with
  the chunk's real static imports.
- **Stub loop (counterfactual).** On a copy of the entry graph, replace each
  refused unit with an inert placeholder that keeps its ordinal and declared
  names: initializer `null`, empty body, `class X {}`, `void 0;`. Tagged
  templates become `(0)`. Retry until accepted. After the first stub, results
  describe a modified program.
- **Counterfactual trials.** Trial every refused ES-module chunk again, against
  the entry graph with its lowering refusals stubbed.
- **Peel.** On the accepted entry state, move the first 500 executable entry
  units: front to back in 50-unit blocks, and as an eslint-scope-closed subset.
  The harness drops refused units and adopts the `importOrder` lists the CLI
  names.
- Runs: up to 6 parallel on a shared 32-core host. Times include contention.

## Headline

|                                                                                     |                                                        before | current |
| ----------------------------------------------------------------------------------- | ------------------------------------------------------------: | ------: |
| chunks accepting a trivial move, real input                                         |                                                          8/84 |    9/84 |
| entry-graph stubs before the entry accepts a trivial move                           | 12 lowering units + 51 tagged-template sites + 386 gate units | 2 units |
| refused ES-module chunks accepting with the entry graph's lowering refusals stubbed |                                                         47/71 |   66/71 |
| stubs in that counterfactual entry graph                                            |                           12 units + 51 tagged-template sites | 2 units |

All 9 chunks accepting on real input are import-free. The new one is a wasm
loader whose `let`/`const` declarations are now retained (#21105).

Every run lowers the whole static graph, not just the source chunk. So one
refused vendor unit refuses every chunk that reaches the vendor chunk.

## First refusal per chunk, real input

"via vendor" or "via entry" means the refusal is in that shared chunk, not the
trialled one.

| Category                                                                             | Shape                                                                                              |                       before |                                                            current |
| ------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------- | ---------------------------: | -----------------------------------------------------------------: |
| `super.x` in an opaque unit (`opaque unit requires source-module or method context`) | expression-statement wrapper holding a derived class; IIFE wrapper; class pinned for an `import()` |                        4 own | 65 via vendor, 1 via entry, 5 own (entry, 1 lazy chunk, 3 workers) |
| `new.target` (`closure unit requires…`)                                              | `Error` subclass constructor                                                                       |                62 via vendor |                                                     fixed (#21108) |
| subclass with `import()` in a method (`closure unit requires…`)                      | vendor as source: `super()` plus `import()`                                                        |                            — |                                                         1 (vendor) |
| computed class key                                                                   | well-known symbol method or getter                                                                 |           5 own, 1 via entry |                                                              fixed |
| source-module gate (`expected a supported declaration…`)                             | `let x = a.length`                                                                                 |                            1 |                                                     fixed (#21105) |
| `expected a static object pattern property`                                          | derived constructor with defaulted destructured parameters                                         | hidden behind a computed key |                                                                  1 |
| direct `eval`                                                                        | bundled library wrapper                                                                            |                            1 |                                                                  1 |
| `plan failed the placement, linkage or scope checks` (no unit named)                 | import-free polyfill-like chunk, any unit                                                          |                            1 |                                                                  1 |

The 4 classic-script and import-free refusals did not change: 3 workers plus
the uninformative chunk.

## Entry graph stub loop

Current, at `eb16667a34`: 2 refusals, then accepted.

1. Entry: a 9 KB subclass with `super.x` that is pinned because a method
   contains `import()`.
2. Vendor: an expression statement wrapping a derived class with `super.x`.

Before, at `cdf8302bfa`: 60 refusals and 3 bulk rounds, about 4% of the entry.

| Refusal                                                                                          |                                                   Units |
| ------------------------------------------------------------------------------------------------ | ------------------------------------------------------: |
| computed class key, well-known symbol (3 entry, 5 vendor; one also has an identifier-valued key) |                                                       8 |
| `new.target` in `Error` subclass constructors (vendor)                                           |                                                       2 |
| `super.x` in an opaque unit (as now)                                                             |                                                       2 |
| tagged templates, whole-module refusal                                                           | entry: 37 sites in 13 units; vendor: 14 sites in 1 unit |
| source-module gate                                                                               |                            386: 44 one by one, 342 bulk |

Shapes of the gate units in the entry:

- `const x = new C()`
- objects or arrays that are not allocation-only
- `function` expressions
- async arrows
- template literals with expressions
- `let` with a non-primitive initializer
- 28 sync arrows (of 659) whose body lowers opaquely

The 9 subclass refusals of an earlier probe (`super` in subclasses) were gone at
`cdf8302bfa`.

## Counterfactual chunk trials

Current: entry and vendor with the 2 units above stubbed.

- 66 of 71 refused ES-module chunks accept.
- Still refused:
  - vendor as source: subclass with `import()` in a method
  - 1 lazy chunk: `super.x` in an IIFE wrapper
  - 1 lazy chunk: defaulted object-pattern constructor parameters
  - direct `eval`
  - the uninformative chunk

Before: 12 lowering units plus the tagged templates stubbed.

- 47 of 71 accepted.
- 12 refused at the source-module gate.
- 9 refused at computed class keys.
- The other 3 were `eval`, `super.x` in an IIFE, and the uninformative chunk.

## Units by shape across all chunks

Static syntax census; the predictor matched the CLI's gate refusals in order on
the entry prefix it was checked against.

| Shape                                                                                                                                                                                                                                 |                                                Units | Chunks | Status at `eb16667a34`                       |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------: | -----: | -------------------------------------------- |
| declarations the gate cannot move: `new` 398, non-allocation-only object/array 186, `function` expression 109, async arrow 91, destructuring 52, `let` non-primitive ~61, template with expressions 24, conditional/logical/binary 80 |                                               ~1,010 |     19 | retained, cannot move (`unsupported unit N`) |
| sync const arrows whose body lowers opaquely                                                                                                                                                                                          |                   ~4% of 1,255 (28/659 in the entry) |      — | retained, cannot move                        |
| class with computed key                                                                                                                                                                                                               | 28 well-known symbol (10 chunks), 7 other (4 chunks) |  10–14 | decode, retained; cannot move                |
| class static block                                                                                                                                                                                                                    |                                                   41 |      8 | not reached by a trivial move                |
| tagged template                                                                                                                                                                                                                       |                                 51 sites in 14 units |      2 | linked (#21112)                              |
| `super.x` inside an opaque unit                                                                                                                                                                                                       |                   6, plus 1 that also has `import()` |      6 | refused                                      |
| `new.target`                                                                                                                                                                                                                          |                                                    3 |      2 | fixed (#21108)                               |
| units containing `import()`                                                                                                                                                                                                           |                                                   73 |      3 | pinned; no refusal of their own              |
| direct `eval`                                                                                                                                                                                                                         |                                                    1 |      1 | refused, by design                           |

## Peel, on the accepted entry state

Before, at `cdf8302bfa`:

- Front to back:
  - Block 1 refused: `unit 50 would introduce an assignment to imported binding`.
  - Blocks 2–7 refused as `cyclic static module request: <worker> imports <entry>`.
- Closed subset (492 of 500) as one move:
  - 2 refusals: `cannot exchange units N and M; unit M may throw ahead of units it follows`.
    These are opaque factory-call initializers crossing a retained effect.
  - Then a cycle.
- Closed subset in blocks:
  - Block 1 (50 units) passed.
  - Block 2 asked to import from the entry. The static closure shows no
    reference into the entry; not investigated.

At `eb16667a34`, first 15 runs per mode:

- Both modes spend most runs dropping retained declarations one at a time
  (`unsupported unit N: expected a supported declaration or top-level
expression statement`).
- In both block modes (plain and dependency-closed), blocks 1 and 2 each end
  with `cyclic static module request` after their retained units drop out.

### Why blocks cycle

Measured at devel `66b9d12ade` plus #21122 (local merge). Retained
declarations now move (#21114, #21117, #21118, #21120). One entry unit is
stubbed (a subclass pinned for `import()`, pending #21119). #21146 names the
bindings in the refusal.

The cycles are real dependencies, not a planner over-approximation:

- Block 2 imports the entry for one binding: a function declaration hoisted
  from block 3, read inside a block-2 function. With that block dropped, block
  3 reads block 2's bindings, and the refusals cascade.
- The dependency-closed selection was closed as a whole, not per block; its
  block 2 reads the same later function. Not a planner artifact.

Forward references in the entry (eslint-scope, module-level bindings):

| Target                       |  Refs | Eager | Span (units)               |
| ---------------------------- | ----: | ----: | -------------------------- |
| hoisted function declaration | 1,109 |     — | —                          |
| other binding                |   244 |     0 | median 2, p90 7, max 4,313 |

So the cycles involve only hoisted function declarations (initialized at
instantiation) and reads inside function bodies (live bindings, resolved at
call time). Real ESM handles exactly those cycles; the graph route refuses any
import cycle (acyclic graph required). PLAN.md: "Import cycles whose cross
edges are hoisted functions or lazy reads".

A source-order boundary before unit `p` is cycle-free iff no unit before `p`
reads a non-function binding at or after `p`. 4,434 of 9,708 boundaries
qualify. One gap spans 4,314 units: an early factory-call initializer lazily
reads a namespace object defined 4,313 units later.

### Peel results

| Strategy                                                                                                                                                   | Result                                                                                                                                                                                                                                           |
| ---------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| source-order blocks of 50                                                                                                                                  | block 1 moves; block 2 cycles; cascade                                                                                                                                                                                                           |
| topological blocks (readers after what they read, ties in source order)                                                                                    | no cycles; 8 blocks / 400 units in one accepted run (170 s, 2.4 GiB), then `cannot exchange units N and M`: the reorder put a `new Map()` declaration ahead of earlier effectful units (correct refusal)                                         |
| forward blocks (source order; forward-referenced function declarations pulled into the earlier block; boundary only where no forward reference is pending) | first 420 units in 5 blocks (45 functions pulled) accepted in one run, 122 s, 2.4 GiB, no `importOrder` round trips (predicted). At stack #21134 top `e1f34954ec` (#21119, #21122, #21128): same 420 units on the unstubbed entry, 93 s, 2.4 GiB |
| forward blocks across the 4,314-unit gap as one block (also at `e1f34954ec`)                                                                               | refused: units pinned for `import()` in the gap (14: lazy component loaders, async functions, 1 class) stay in the entry, and later effectful units cannot cross them (`cannot exchange units … may throw ahead`)                                |

The entry peels front to back up to the first unit whose lazy forward reference
spans the gap (~4% of the entry). Beyond it, either move units containing
literal `import()` (dynamic-import step 3) so the gap moves as one block, or
admit import cycles whose back edges are only read lazily.

## Timing and memory

Wall time and peak RSS per CLI run.

| Graph                 | before: refusal                    | before: accept         | current: refusal      | current: accept                     |
| --------------------- | ---------------------------------- | ---------------------- | --------------------- | ----------------------------------- |
| entry + vendor        | median 31 s (20–50), 1.64–1.74 GiB | 116 s, 3.1 GiB         | 20–35 s, 1.7 GiB      | 87–91 s, 3.3 GiB                    |
| lazy + entry + vendor | 20–37 s, ~2.0 GiB                  | 92–134 s, 3.2–3.4 GiB  | 26–45 s, ~2.0 GiB     | 113–182 s (median 125), 3.0–3.4 GiB |
| lazy + vendor         | 13–25 s, 1.2–1.35 GiB              | 57–115 s, 1.9–2.2 GiB  | 14–33 s, 1.2–1.36 GiB | 62–99 s (median 73), 1.8–2.3 GiB    |
| import-free           | ~1 s                               | 0.65–4.4 s, 65–180 MiB | 0.2–3 s               | 0.7–3.9 s, 65–178 MiB               |

A refusal still re-lowers the whole static graph. An accepted move roughly
doubles time and memory (relink, publish, reparse).
