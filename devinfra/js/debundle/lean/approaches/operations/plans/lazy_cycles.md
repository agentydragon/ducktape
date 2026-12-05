# Lazy cycles between extracted modules

Goal: `--placements` output may contain import cycles among the moved owners, when every read that crosses the cycle "backwards" happens only after its binding is initialized. Tana web (gaffer-private draft #1548, data `/tmp/claude-agentydragon/agents/2026_12_05/tana-lean-run/out/`): 1,836 owners. After topological reordering, 1,191 `later` rows remain, all inside 13 owner SCCs (sizes 734, 8, 4, 3, 3, 2×8). One SCC is eager: `features/ai/conversation/generationcommands` ↔ `app/commands/rewrite/runrewrite`.

Paths relative to `devinfra/js/debundle/lean/`.

## Findings

1. **Semantics and proof already cover cyclic output.** The checker needs no new obligation, and `Preserves` and its premises are unchanged (§ Theorem). The gap is in emission: no request can give the module order that a cycle needs.
2. **Why Tana's cycles are refused today.** ESM evaluates an imported module before its importer unless the imported module is already on the DFS stack. When owner `o1` lazily reads `o2` (later in `import_order`), the importer of `o1` enters the SCC at `o1`. ESM then evaluates `o2` first, so every `o2` unit crosses every `o1` unit, and the schedule check refuses the crossings. This is the "back edge → import of a later block" item in [PLAN.md](../PLAN.md). Node check (`a.mjs` imports `isB`, `b.mjs` imports `isA`): with the entry importing only `a.mjs`, Node prints `b`, `a`. With `import "./b.mjs"` added first, it prints `a`, `b`.
3. **Fix: ordering imports.** Bare `import "./prev.mjs"` imports chain each run of owners in the requested order, and the importer enters the run at its last owner. DFS post-order then equals the requested order (§ Evaluation order). This is untrusted emission: a wrong chain only gives a different linked schedule, which the existing check refuses.
4. **DFS depth is a host limit.** Evaluating `s₁` first in an SCC `S` needs every later member of `S` on the DFS stack, so depth ≥ |S|. Node v24.22.3 overflows its default stack at about 735 nested modules: a [synthetic chain](../debug/module_depth/chain_depth.mjs) passes at 735 and fails at 740, the same RangeError at link time in `ModuleJob.syncLink`. An acyclic chain behaves the same: 600 passes, 900 fails. `--stack-size=4000` passes 2,000. In source-ordered `import_order`, Tana's 734-owner SCC spans owner positions 19–1763, so a chain that follows source order is about 1,745 deep. Browser limits are not measured.
5. **An eager cycle is never realizable.** If owners `u` and `v` each read the other during initialization (`Bundle.readsSet`), the owner that evaluates first runs its reading unit before the other owner's declaration. That is a TDZ throw the source does not have. The planner reports these as spec work; the checker refuses them in either order.

## Semantics (Q1)

- `CoreJS/Eval.lean` § Programs implements ECMA-262 InnerModuleLinking and InnerModuleEvaluation on cyclic graphs:
  - Linking creates every binding of every loaded module and every function value before any statement runs, in identity order, so linking does not depend on how units are split into modules.
  - An import names the exporter's cell itself.
  - `let`, `const` and `class` bindings stay in TDZ until their statement runs.
  - `Program.evalOrder` (`ModuleOrder.visitImports`, fuel `modules.length + 1`) is the DFS post-order, and a module already entered is skipped.
- `EvalOrder.lean` and `es_order/check.mjs` compare `evalOrder` with Node on random graphs, cycles included. `fixtures/import_cycles/{hoisted,lazy_const,facade}` are accepted, and `early_read` is refused.
- Omitted on purpose: `[[DFSAncestorIndex]]`, `[[CycleRoot]]` and the SCC-wide error record. A throw ends the run, and top-level `await` is refused, so neither is observable. **Revisit** at PLAN.md dynamic-import step 5 (loader): a later `import()` of an SCC member must see the SCC's shared evaluation error. That matches the original better than acyclic output does: a source chunk errors as one module.
- Missing for cyclic output: nothing in the model. What is missing is a request vocabulary for import order (below).

## Proof obligation (Q2)

There is no new lemma. The obligation "a read in an earlier module that targets a later binding does not run during init" is an instance of the schedule check:

- Both programs link the same cells (`IndexedAliasCapture`: imports resolve to the original cell, with no acyclicity assumption). `checkLinkedMoveNaming` (`Approaches/Operations/Hoisted.lean`) compares the linked unit schedules:
  - When the schedules are exactly equal (`checkExactMove`), every call, including a top-level call into the cycle, runs at the same point with the same cells in the same initialization state. Then `runUnits_same` gives equal runs. Whether a function body's read is lazy never enters the proof.
  - When the schedules differ (interleaved owners), each crossing goes through the existing exchange and pivot rules:
    - `QuietAhead` / `ReadyCompletion` for "completes normally ahead";
    - `ReadyInitializer.readsNow = []` for allocation-only initializers whose closures read later bindings (the deferred reads);
    - the linked pivot rule (the crossed unit cannot read the pivot's binding, observe its objects, or call code that does);
    - the unreachable-observer envelope (#22148).
  - A lazy cycle adds no new kind of crossing. It only makes the module order a free choice, where acyclic output forces it.
- **Function hoisting.** Function declarations exist at link in both programs (`initFunctions_same`). A top-level call of a hoisted function from another module of the SCC therefore behaves as in the source when the call keeps its source position.
- **Init-time calls into the cycle** (`const seen = isA(x)` while `isA` calls `isB`):
  - If the source order is kept, the call is accepted and behaves as in the source, including a TDZ throw when the source throws.
  - Running the call ahead of `isB`'s declaration is refused by the pivot capture frame: `isA` captures `isB`'s cell. This holds even when the argument never reaches `isB`. That is the "unless provably safe" boundary today. A value-sensitive proof would be new work, not planned.
- `docs/deferred_call_equivalence.md` is not needed: no deferred body runs during evaluation unless the schedule calls it, and then it runs on both sides at the same point.
- Planner-side classification (diagnostics and ordering only, untrusted). An edge `u → v` is **init-time** if some unit of `u` has a binding of `v` in `Bundle.readsSet`. That closure covers `eager ++ deps` and, transitively, the lazy names of functions those reads reach. Otherwise the edge is **lazy**. This catches `isA()` called at top level, which syntactic "inside a function body" does not. Tana's `owner_sccs.json` used the syntactic rule.

## Theorem (Q3)

`Preserves` is unchanged:

```lean
-- Approaches/Operations/Graph.lean, unchanged
theorem GraphState.preservesBaseline (state : GraphState) :
    Preserves (StableIntrinsic.Worlds state.intrinsics) state.installed state.layout.installed
```

- No new premise in Lean.
- **For the owner (assumption visibility, no statement change):** README § Existing ESM graphs already assumes "the host links and evaluates in ECMA-262 order". The model has no stack limit, so a host RangeError at link is a deviation from that premise. Cycles make the premise load-bearing, because depth ≥ |SCC| (Finding 4). Recommendation:
  - State the premise explicitly in the README: the host links and evaluates the emitted graph without resource exhaustion.
  - Add an emission-time refusal `--max-import-depth N` that computes the DFS stack depth of `evalOrder` (untrusted, a gate outside the proof). Default N = the measured browser limit minus margin.
  - Node tests run with `--stack-size` where needed.
  - Needs owner approval before implementation.

## Evaluation order (Q4)

- Requested order `π` = the chunk's `import_order` restricted to moved owners, with the chunk last. In general the output order is a linearization, not the source order: non-contiguous owners still need crossing proofs, as they do without cycles.
- **Forward edge:** an owner `u` reads an owner `v` with `π v > π u`. **Run:** a maximal interval of `π` covered by `[π u, π v]` over the forward edges. Every SCC of the read graph lies inside one run.
- Emission rules:
  1. A run member `rᵢ` (i > 1) lists its predecessor `rᵢ₋₁` first in its `importOrder`. This is a bare import if `rᵢ` reads nothing from `rᵢ₋₁`.
  2. The chunk's import list is `π` with each run replaced by its last member `r_k` (bare import), placed at the run's first position. It follows the chunk's original provider imports.
- Claim: if every non-forward edge points `π`-earlier, `evalOrder` restricted to owners is `π`. Sketch:
  - The chunk reaches owners in `π` order, so every `π`-earlier owner is done when a run is entered.
  - The run is entered at `r_k`. The chain stacks `r_k … r₁`.
  - At `r₁`, every edge into the run hits the stack. Every edge out of the run points `π`-before the run, so it is already done.
  - Post-order is `r₁ … r_k`.
- No proof is needed for soundness. Pin the claim with a Lean property test over random graphs (`EvalOrder.lean`) and with the fixtures.
- **Depth vs fidelity.** Chain depth is the width of the run. Tana in source order gives a run of about 1,745 owners. Two alternatives:
  - Chain only the SCC members and order the SCC's acyclic dependencies before it (condensation-topological `π`). Depth is about |SCC| = 734, at the cost of more crossings for dependencies that run ahead.
  - Split the SCC by spec work.
  - Pick per measurement. The lower bound is depth ≥ 1 + #owners reachable from the first SCC member that are `π`-later, for any realization.
- Lean sketch (planning, untrusted):

```lean
/-- Requested static import order per module, bare entries included; kept across replans. -/
structure GraphPart where
  -- existing fields …
  ordering : List (String × List String) := []

/-- Set `module`'s import order from an authored or derived `imports:` list (§ Output and spec side):
each dependency once, extra entries are bare imports of existing modules. Checked like a move
(`GraphState.check`). -/
structure OrderOperation where
  module : String
  importOrder : List String

inductive BatchStep where
  | move (op : MoveOperation)
  | order (op : OrderOperation)

/-- `importOrder` lists every named dependency once, in order, and may add bare entries. -/
def MoveOperation.checkImportOrder (op : MoveOperation) (target : CoreJS.Module) : Except String Unit := do
  let named := (target.imports.filter (!·.names.isEmpty)).map (·.source)
  unless op.importOrder.Nodup && named.Sublist op.importOrder && !op.importOrder.contains target.name do
    throw s!"dependency import order for `{target.name}` must list {named} in order, plus bare imports"

/-- Runs: maximal intervals of `π` covered by forward edges. -/
def runs (π : List String) (edges : List (String × String)) : List (List String)

/-- Optional, test-pinned rather than proved. -/
theorem evalOrder_runs (P : Program) (π : List String) (h : RunsEmitted P π) :
    P.evalOrder.filter (π.contains ·) = π
```

- `GraphPart.move` changes: build each module's imports as `sortBy (ordering ++ priority)`, keeping its `ordering` bare entries. Today a replan drops bare imports unless `retainRequests` is set.

## Output and spec side (Q5)

Owner decision (2026-12-05): hybrid. The chunk's `import_order` is the default. A module YAML may carry an optional `imports:` list, which overrides the derived order for that module. A tool writes the derived lists into the YAMLs so authors edit a concrete list. The checker still verifies the resulting ESM traversal, and nothing in the lists is trusted.

- `import_order`: still a total order, now meaning the requested evaluation order, and it no longer needs to be topological. Only init-time edges constrain it. Recommendation: order owners by source position, subject to init-time edges, instead of a topological sort over all reads (`import_priority.rs` treats every read as constraining). Rules 1–2 derive each module's list from it.
- **Spec format** (`spec/module_yaml.rs` `LogicalModuleYaml`, `deny_unknown_fields`; `spec/spec_wire.proto`; SPEC.md § Import priorities; `docs/spec_editing.md`):

  ```yaml
  # features/views/tilesview.yaml
  imports: # optional; this module's static imports, in order
    - module: features/views/table # same-chunk owner, by logical path
    - chunk: vendor # an original provider, by chunk ID
    - module: features/views/journalview # nothing read from it: emitted as a bare import
  ```

  - Each entry is `module: <logical path in the same chunk>` or `chunk: <chunk ID>`. The chunk ID can name an original provider, or the module's own chunk for a back edge, which § No back edges still refuses.
  - Named versus bare is not authored. An entry the module reads from becomes a named import. Any other entry becomes a bare `import "./x.mjs"`.
  - Validation, in the resolver's preflight and in `spec validate` (STYLE § Configuration consistency, so partial lists are rejected):
    - no duplicates and no self entry;
    - every target exists;
    - the list covers every dependency the census derives. A stale list fails loudly; it is never silently extended.
  - The Lean checker's own dependency check (`order` op) stays authoritative. The resolver preflight is only an earlier failure.

- **Chunk residual's list:** the chunk is not a module YAML, so rule 2 applies by default. Proposal: an optional tree-config override `chunk_imports: {<chunk>: [...]}` next to `import_order`, with the same entry grammar. **Needs owner OK**, because the decision only names module YAMLs. Without it, the chunk's list is always derived.
- **Resolver output** (`resolved.json`, docs/selector_resolution.md § Exporting resolved ownership; Rust, `resolver/resolved_placement.rs` + new `resolver/module_imports.rs`):
  - `module_imports: {<owner>: {source: "authored"|"derived", imports: [<entry>…]}}` for every owner with retained units.
  - `chunk_imports: {source, imports}` for the chunk itself.
  - The derivation lives in this one place, in Rust: rules 1–2 over `import_order`, runs from the census read graph (`UnitReferences.referenced`, plus `init` below). Lean consumes the lists and does not re-derive them.
  - `import_order` keeps its meaning: the order of the moves.
- **Materialize tool:** `debundle spec materialize-imports --chunk C [--owner P…] [--overwrite]`.
  - Writes the derived `imports:` into the module YAMLs through the existing rewriter, which keeps `comment:` and `note:`.
  - By default it fills only owners without a list. `--overwrite` re-derives authored lists, so an author can rebase after `import_order` changes.
  - Prints a per-owner diff summary in the `merge` preview style (`docs/spec_editing.md` § merging).
  - Bazel: a `debundle_materialize_imports` run target beside `debundle_resolve_placement`.
- **Rust pipeline:** `rust_pipeline/` emission refuses a spec with any `imports:` (`imports: lists need the operations CLI`), so supplied settings are never silently discarded.
- `Resolved.convert` (Lean):
  - Planning moves keep today's per-move `importOrder`: providers, earlier targets, and the chunk for a back edge. This is planning only, because later owners do not exist yet.
  - After the last move of a batch, it appends one `order` step per module in the batch, mapping entries to output paths: `module:` → `<chunk dir>/<chunk>/<owner>.mjs`, `chunk:` → the chunk's module path. Then one `order` step for the chunk.
  - A list whose target is an excluded or refused owner refuses that run. The reason names the entry, so a cascade is visible as one.
  - The `order` op checks against the final layout's dependencies, and `GraphPart.ordering` keeps the lists across later batches' replans.
  - Batches are one per run. Owners outside runs keep the current batch or `--sequential` form.
- Keep-going granularity is a run:
  - An owner of a run cannot move alone, because its forward read would be a back edge into the chunk. A refused run is reported as one refusal and its owners stay in the chunk.
  - No per-owner fallback inside a run: for Tana that is 734 refused checks.
  - Partial acceptance through the [facade](../README.md#existing-esm-graphs) conflicts with § No back edges and is not proposed.
- § No back edges is unchanged for the chunk. A read of a binding left in the chunk is still refused. Cycles are admitted only among moved modules, per the earlier owner decision.
- `--spec-gaps-out` (`resolver/spec_gaps.rs`, `selectors/ownership/resolved_ownership.rs`):
  - `UnitReferences` gains `init: BTreeSet<String>`, the names read while the unit runs. This is the resolver-side analogue of `readsSet`; use syntactic eager reads if a call closure is too costly in Rust, and say so.
  - `later` rows gain `lazy: bool`.
  - `order_cycles` lists only cycles that contain an init-time edge, renamed `eager_cycles`, each with one witness edge per step: `reader unit`, `binding`, `declaring unit`.
  - Lazy-only `later` rows are not errors.
- Refusal explanation (`Resolved.explain`, diagnostics only): when a schedule refusal names units of two owners in one run, add `cycle: {owners, edge}`. Set `edge` to the init-time edge between them when one exists ("eager cycle: `runrewrite` unit N reads `X` of `generationcommands` unit M during init"). Otherwise say "order: units interleave".

## Fixtures (Q2 and Q5)

`approaches/operations/fixtures/lazy_cycles/` + `lazy_cycles_test.mjs`. Each runs input and output in Node.

- **`two_module` (accept).**

  ```js
  const isA = (x) => x.kind === "a" || isB(x.parent); // 0 → a.mjs
  console.log("a ready"); // 1 → a.mjs
  const isB = (x) => x.kind === "b" && isA(x.child); // 2 → b.mjs
  console.log("b ready"); // 3 → b.mjs
  export const result = isA({ kind: "b", parent: { kind: "b", child: { kind: "a" } } });
  ```

  The request is a batch:
  - move `[0,1]` → `a.mjs`, `importOrder: ["entry.mjs"]`;
  - move `[2,3]` → `b.mjs`, `importOrder: ["a.mjs"]`;
  - `{"op":"order","module":"entry.mjs","importOrder":["b.mjs","a.mjs"]}`.

  Expected output: `a ready`, `b ready`, `result === true`. Control: without the `order` step it is refused with a source-order reason, because `b.mjs` evaluates first.

- **`eager` (refuse both orders).**

  ```js
  const A = { name: "a", peer: () => B.name }; // 0 → a.mjs
  const B = { name: "b", from: A.name }; // 1 → b.mjs
  const A2 = { name: "a2", from: B.name }; // 2 → a.mjs
  export const result = [A.peer(), B.from, A2.from].join();
  ```

  Order `a, b`: `A2` reads `B` in TDZ. Order `b, a`: `B` reads `A` in TDZ. Both are refused with "may throw ahead" or the source-order reason. `--spec-gaps-out` lists `eager_cycles: [a, b]`.

- **`init_call` (accept in source order, refuse reversed).**

  ```js
  const isB = (x) => x.kind === "b" && isA(x.child); // 0 → b.mjs
  const isA = (x) => x.kind === "a" || isB(x.parent); // 1 → a.mjs
  const seen = isA({ kind: "x", parent: { kind: "b", child: { kind: "a" } } }); // 2 → a.mjs
  console.log("seen", seen);
  ```

  - `π = [b, a]`: chain `a.mjs → b.mjs`, entry enters at `a.mjs`. Accepted, with the same output.
  - `π = [a, b]`: unit 2 calls `isA` → `isB` in TDZ. Refused.
  - Variant with `kind: "a"` (short-circuit, `isB` never called): still refused, by the capture frame. Pins today's conservative boundary.
  - Spec gaps: `a → b` is init-time (via `readsSet`), `b → a` is lazy.

- Resolved route: extend `resolved_placement_test.mjs` with a 2-owner lazy cycle spec. Converted moves carry the chain, the chunk `order` step comes last, and keep-going refuses the run as one row.
- Depth: `debug/module_depth/chain_depth.mjs` (Finding 4). The browser measurement is below.

## Scope, staging, size (Q6)

| PR  | Content                                                                                                                                                                                                                                        | Size (est.)                          | Depends                     |
| --- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------ | --------------------------- |
| 0   | This plan + `debug/module_depth/chain_depth.mjs`                                                                                                                                                                                               | —                                    | —                           |
| 1   | Lean ordering imports: `GraphPart.ordering`, bare entries in `importOrder`, `order` op (request JSON in `Main.lean`, `BatchStep` in `Graph.lean`), README § Import order; fixtures `two_module`, `eager`, `init_call` (request files, no spec) | Lean ~200 (3 files), JS ~200         | — (awaiting owner approval) |
| 2   | Spec format: `imports:` in `LogicalModuleYaml` + wire proto, entry grammar, coverage/duplicate validation in `spec validate`; SPEC.md + `docs/spec_editing.md`; `rust_pipeline/` refuses `imports:`                                            | Rust ~200 + tests                    | — (parallel with 1)         |
| 3   | Resolver: `UnitReferences.init`; `module_imports.rs` derivation (runs, rules 1–2); `resolved.json` `module_imports`/`chunk_imports` with `source`; spec gaps `later.lazy`, `eager_cycles`; `import_priority` ignores lazy edges                | Rust ~350 + tests                    | 2                           |
| 4   | Materialize tool `spec materialize-imports` (+ Bazel target): write derived lists into module YAMLs, `--overwrite`, diff summary                                                                                                               | Rust ~150 + tests                    | 3                           |
| 5   | `Resolved.convert` consumes `module_imports`/`chunk_imports` → `order` steps per batch, one batch per run, keep-going by run, `cycle` explanation; extend `resolved_placement_test.mjs` (authored list overrides derived; stale list refused)  | Lean ~200 (`Resolved.lean`), JS ~150 | 1, 3                        |
| 6   | Browser depth probe: Chromium (RBE browser test) runs `chain_depth.mjs` output at 1k/2k/4k. Then `--max-import-depth` if the owner approves (§ Theorem)                                                                                        | JS ~80, Lean ~40                     | — / owner decision          |
| 7   | Tana run (gaffer-private #1548): materialize lists, compare source-order `π` with condensation-topological `π`. Report accepted owners, crossings, depth, time                                                                                 | measurement                          | 4, 5                        |
| —   | Optional, needs owner OK: tree-config `chunk_imports` override                                                                                                                                                                                 | Rust ~60                             | 2                           |

- Minimal first step = PR 1 (2-module cycle by request file). It needs no spec or resolver change. PRs 2–3 can proceed in parallel. Generalizing to the 734-owner SCC is PR 5 (runs), with no per-SCC-size logic.
- Optional `evalOrder_runs` proof (~150 Lean lines): only if the property test proves flaky. Not needed for soundness.

## Performance (Q7)

- Per run: one `GraphState.check` (batch), not per-pair work. The check cost is driven by crossings (interleaving), not by SCC size.
- Runs and SCCs: a linear pass over the census read graph in the resolver (Tarjan). Each chain adds one bare import per module. `order` steps add one dependency check per module in the final layout, linear in imports.
- `evalOrder` with `List.contains` is O(n²) on modules: ~3.4M steps for 1,836 owners, negligible. `cycleEdge?` uses `idxOf` the same way.
- The existing hot spot is `GraphPart.move`, which replans the whole part per move inside a batch (O(owners × units)). That cost exists without cycles too and belongs to `lean-perf`.
- Coordinated with `lean-perf` (2026-12-05): no fast path may assume an acyclic module order (`SharedProviderBoundary` and `NestedModuleExtension` are acyclic-only). Such a fast path must fall back, not refuse, on cyclic graphs.
- The 5-minute full Tana target is unaffected in principle: keep-going is per run, so the 734-owner SCC is one check, versus 734 refused single-owner checks today.

## Open

- Owner: approve PR 1; the explicit host-depth premise and the `--max-import-depth` gate (§ Theorem); the tree-config `chunk_imports` override (§ Output and spec side).
- Which `π` for Tana: source order (depth about 1,745, fewer crossings) or condensation-topological (depth about 734, more crossings). PR 7 decides by measurement. Authored `imports:` lists can then fix individual modules without changing `π`.
- Browser depth limit (PR 6). If it is below about 1,745, source-order `π` for Tana needs SCC splitting by spec work.
- `generationcommands` ↔ `runrewrite`: the eager cycle is spec work (merge the two owners or move the init-time read), not a checker change.
