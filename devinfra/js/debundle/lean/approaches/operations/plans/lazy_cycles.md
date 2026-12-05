# Lazy cycles between extracted modules

Goal: `--placements` output may contain import cycles among the moved owners, when every read that crosses the cycle "backwards" happens only after its binding is initialized. Tana web (gaffer-private draft #1548, data `/tmp/claude-agentydragon/agents/2026_12_05/tana-lean-run/out/`): 1,836 owners. After topological reordering, 1,191 `later` rows remain, all inside 13 owner SCCs (sizes 734, 8, 4, 3, 3, 2×8). One SCC is eager: `features/ai/conversation/generationcommands` ↔ `app/commands/rewrite/runrewrite`.

Paths relative to `devinfra/js/debundle/lean/`.

## Findings

1. **Semantics and proof already cover cyclic output.** The checker needs no new obligation, and `Preserves` and its premises are unchanged (§ Theorem). The gap is in emission: no request can give the module order that a cycle needs.
2. **Why Tana's cycles are refused today.** ESM evaluates an imported module before its importer unless the imported module is already on the DFS stack. When owner `o1` lazily reads `o2` (later in `import_order`), the importer of `o1` enters the SCC at `o1`. ESM then evaluates `o2` first, so every `o2` unit crosses every `o1` unit, and the schedule check refuses the crossings. This is the "back edge → import of a later block" item in [PLAN.md](../PLAN.md). Node check (`a.mjs` imports `isB`, `b.mjs` imports `isA`): with the entry importing only `a.mjs`, Node prints `b`, `a`. With `import "./b.mjs"` added first, it prints `a`, `b`.
3. **Fix: ordering imports.** Bare `import "./prev.mjs"` imports chain each run of owners in the requested order, and the importer enters the run at its last owner. DFS post-order then equals the requested order (§ Evaluation order). The chains are part of each module's declared import list (§ Declared import lists in the layout), and they are untrusted: a wrong chain only gives a different linked schedule, which the existing check refuses.
4. **DFS depth is a host limit.** Evaluating `s₁` first in an SCC `S` needs every later member of `S` on the DFS stack, so depth ≥ |S|. Node v24.22.3 overflows its default stack at about 735 nested modules: a [synthetic chain](../debug/module_depth/chain_depth.mjs) passes at 735 and fails at 740, the same RangeError at link time in `ModuleJob.syncLink`. An acyclic chain behaves the same: 600 passes, 900 fails. `--stack-size=4000` passes 2,000. In source-ordered `import_order`, Tana's 734-owner SCC spans owner positions 19–1763, so a chain that follows source order is about 1,745 deep. Chromium 159.0.8154.6 (RBE, [`test_browser_module_depth`](../debug/module_depth/test_browser_module_depth.py), `bbr` invocation `2061f69e-bc66-4522-8590-2a532c3993a2`) loads the same graph in order at 2,500 and throws the RangeError at 3,000; other browsers are not measured.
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

### Declared import lists in the layout

Owner decision (2026-12-05): a module is its contents plus its ordered imports, and both are declared in the layout the CLI receives. There is no separate ordering step. Moves and replans respect the declared list instead of re-deriving the order per move. The proof obligation is unchanged: the final linked schedule must match the source order or be a provable exchange (`GraphState.check`).

- **State.**
  - `GraphPart.declared : Std.HashMap String (List String)` holds the declared import list of each module split from that original module, keyed by output path. It persists across operations, as `modules` does.
  - A module without an entry keeps today's behavior: imports ordered by its prior imports, or by the move's `importOrder` for a new target.
  - `GraphState` needs no new field, because the parts carry the lists.
- **Where declarations come from.**
  - Request files: a move's `importOrder` is the target's declared list. It may name bare entries, and it may name targets that later moves of the same batch create. A batch gains `"imports": {"<module>": [...]}` for existing modules (the source chunk, an earlier target), which replaces their declaration.
  - `--placements`: `Resolved.convert` declares every owner's list (authored or derived) and the chunk's list (derived) in the same way.
- **Planning** (`GraphPart.move`, every replan):
  - `priority := declared[m.name]?.getD (prior imports)`.
  - A declared module's imports are its named dependencies sorted by the declared list, plus a bare import for each declared entry it does not read.
  - Entries naming modules that do not exist yet are skipped while planning: inside a batch, a forward read is still served by the chunk until its owner moves. Intermediate layouts are never checked.
  - `retainRequests` does not touch declared modules, whose lists are exact.
- **Check: a move or replan that changes a declared module.** It runs after `planAll`, before `GraphState.check`, for every module with a declaration (`checkDeclared`). A move never creates a module that already has a list, so a "move into" a declared module is always a replan: a later move relocates a binding the module reads, so its named dependencies change.
  - Missing: a named dependency is absent from the list. Refuse `<module>: imports: missing <entry> (read by units …)`; never append it.
  - Not moved: a declared entry is not an existing module of the final layout. Refuse `<module>: imports: <entry> is not moved (<standing>)`.
  - Duplicate entry or self entry: refuse.
  - The emitted imports are then exactly the declared list. `GraphState.check` decides the traversal. The adapter prefixes an order refusal with the derived suggestion (§ Conflicts).
  - `--sequential`, or a single move outside a batch, whose list names a not-yet-created module is refused as "not moved". Runs therefore need a batch, which matches run-granular keep-going.
  - Replaces `MoveOperation.checkImportOrder`'s per-move "must list exactly" check, which checked the target before later moves could change its dependencies.
- Lean sketch (planning, untrusted; no new theorem):

```lean
structure GraphPart where
  -- existing fields …
  /-- Declared static import list per module of this part (output paths), bare entries included. -/
  declared : Std.HashMap String (List String) := {}

inductive Operation where
  | move (request : MoveOperation)            -- `importOrder` = the target's declared list
  | batch (moves : List MoveOperation) (imports : List (String × List String) := [])
  | rename (op : RenameOperation)

/-- Every declared module's imports are exactly its list: named dependencies covered,
other entries bare, every entry an existing module. -/
def checkDeclared (program : Program) (declared : String → Option (List String)) :
    Except Refused Unit

/-- Runs: maximal intervals of `π` covered by forward edges (adapter, derivation only). -/
def runs (π : List String) (edges : List (String × String)) : List (List String)

/-- Optional, test-pinned rather than proved. -/
theorem evalOrder_runs (P : Program) (π : List String) (h : RunsEmitted P π) :
    P.evalOrder.filter (π.contains ·) = π
```

## Output and spec side (Q5)

Owner decision (2026-12-05): hybrid.

- The chunk's `import_order` is the default.
- A module YAML may carry an optional authored `imports:` list, which overrides that module's import order.
- The Lean emitter derives every list that is not authored, including the predecessor bare imports for lazy cycles.
- The checker verifies the resulting ESM traversal, and nothing in the lists is trusted.
- No tool writes derived lists into YAML.
- The resolver passes spec data through and does no analysis: it stays a pure "selectors → unit indices" tool.

- `import_order`: still a total order, now meaning the requested evaluation order, and it no longer needs to be topological. Only init-time edges constrain it. Recommendation: authors order owners by source position, subject to init-time edges, instead of a topological sort over all reads.

### Data path: module YAML → resolver JSON → Lean

1. **Module YAML schema** (`spec/module_yaml.rs` `LogicalModuleYaml`, `deny_unknown_fields`; `spec/spec.rs`; `spec/spec_wire.proto`; SPEC.md § Import priorities; `docs/spec_editing.md`):

   ```yaml
   # features/views/tilesview.yaml
   imports: # optional; this module's static imports, in order
     - module: features/views/table # same-chunk owner, by logical path
     - chunk: vendor # an original provider, by chunk ID
     - module: features/views/journalview # nothing read from it: emitted as a bare import
   ```

   - Each entry is `module: <logical path in the same chunk>` or `chunk: <chunk ID>`. The chunk ID can name an original provider, or the module's own chunk for a back edge, which § No back edges still refuses.
   - Named versus bare is not authored. An entry the module reads from becomes a named import, and any other entry becomes a bare `import "./x.mjs"`.
   - Spec-load validation, as structural checks only, at the same place as `import_order`'s checks; this needs no reference analysis:
     - an unknown `module:` (not a logical module of the chunk) or unknown `chunk:` ID;
     - a duplicate entry;
     - a self entry;
     - an empty list (absence is omitting the field: STYLE § Nullability).
   - **A missing import the module actually needs** is a dependency fact, so it is checked in Lean (step 3), not at spec load.

2. **Resolver passthrough** (`resolver/resolved_placement.rs`; docs/selector_resolution.md § Exporting resolved ownership):
   - The placement JSON gains `module_imports: {<owner>: [<entry>…]}` beside `import_order`. It holds only owners with an authored list and only owners that have retained units, like `import_order`.
   - Entries are copied verbatim. There is no derivation, no census use, and no `source` field: whatever is absent is derived downstream.
   - An `--ownership-subset` view drops lists of owners it filters out and keeps the entries of the rest. Lean refuses an entry that names a filtered owner (step 3).
3. **Lean `--placements` adapter** (`Approaches/Operations/Resolved.lean`, `Resolved.convert`):
   - It parses `module_imports` next to `import_order` (`parseResolvedSpec`).
   - It derives each unauthored module's list with rules 1–2 over `import_order`, against the **final** layout of the batch, where every owner of the run is placed. The runs come from the summaries' `eager`, `lazy` and `deps` names, the read graph `convert` already builds for `homes`. The chunk's list is always derived (rule 2).
   - Each move's `importOrder` is its owner's declared list, authored or derived. Entries are mapped to output paths: `module:` → `<chunk dir>/<chunk>/<owner>.mjs`, `chunk:` → that chunk's module path. The batch's `imports` declares the chunk's list.
   - Removed: today's transitional per-move list (providers, earlier targets, then the chunk for a back edge). A forward entry may now name a later target of the same batch (§ Declared import lists in the layout).
   - One batch per run. Owners outside runs keep the current batch or `--sequential` form, with lists that name only earlier modules.
4. **Conflicts.** An authored list is used exactly as written, or the run is refused. Each refusal names the module and the entry:

   | Conflict                                                                        | Refusal                                                                                                                            |
   | ------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
   | The module reads an owner or provider the list omits                            | `<owner>: imports: missing <entry> (read by units …)`                                                                              |
   | Entry names an excluded, refused or filtered owner                              | `<owner>: imports: <entry> is not moved (<standing>)`                                                                              |
   | List is valid, but the traversal differs from `π` (e.g. omits the chain import) | The schedule check's refusal, prefixed with `<owner>: authored imports evaluate <x> before <y>; derived list would be [<entries>]` |
   - The derived list in the last message is a diagnostic suggestion, never applied.
   - A different order that the checker accepts is accepted: `π` is the default, not a requirement.
   - Refusals are per run, like any other refusal of the run.

- **Rust pipeline:** `rust_pipeline/` emission refuses a spec with any `imports:` (`imports: lists need the operations CLI`), so supplied settings are never silently discarded.
- **Chunk residual's list:** the chunk is not a module YAML, so its list is always derived (rule 2). An authored override (tree-config `chunk_imports`) is an open question, not planned.
- Keep-going granularity is a run:
  - An owner of a run cannot move alone, because its forward read would be a back edge into the chunk. A refused run is reported as one refusal and its owners stay in the chunk.
  - No per-owner fallback inside a run: for Tana that is 734 refused checks.
  - Partial acceptance through the [facade](../README.md#existing-esm-graphs) conflicts with § No back edges and is not proposed.
- § No back edges is unchanged for the chunk. A read of a binding left in the chunk is still refused. Cycles are admitted only among moved modules, per the earlier owner decision.
- Lazy versus eager diagnostics live in Lean, not the resolver.
  - When a schedule refusal names units of two owners in one run, `Resolved.explain` adds `cycle: {owners, edge}`. `edge` is the init-time edge (`Bundle.readsSet`) between them when one exists: "eager cycle: `runrewrite` unit N reads `X` of `generationcommands` unit M during init". Otherwise it says "order: units interleave".
  - Whether the existing resolver `--spec-gaps-out` should also split `later` rows into lazy and eager is an open question, since it would add analysis to the resolver.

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

  The request is one batch:
  - move `[0,1]` → `a.mjs`, `importOrder: ["b.mjs"]` (a forward entry to the next move's target);
  - move `[2,3]` → `b.mjs`, `importOrder: ["a.mjs"]`;
  - `"imports": {"entry.mjs": ["b.mjs", "a.mjs"]}`.

  Expected output: `a ready`, `b ready`, `result === true`. Controls:
  - entry declared `["a.mjs"]`: refused with a source-order reason, because `b.mjs` evaluates first;
  - `a.mjs` declared `[]`: refused as `a.mjs: imports: missing b.mjs`;
  - the same moves with `--sequential`: refused as `b.mjs … is not moved`.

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

- Resolved route: extend `resolved_placement_test.mjs` with a 2-owner lazy cycle spec. Converted moves declare the chain (forward entries included), the batch declares the chunk list, and keep-going refuses the run as one row.
- Depth: `debug/module_depth/chain_depth.mjs` (Finding 4). The browser measurement is below.

## Scope, staging, size (Q6)

| PR  | Content                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | Size (est.)                                                     | Depends                     |
| --- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------- | --------------------------- |
| 0   | This plan + `debug/module_depth/chain_depth.mjs`                                                                                                                                                                                                                                                                                                                                                                                                                                                                  | —                                                               | —                           |
| 1   | Layout import lists in the graph state: `GraphPart.declared`, the move `importOrder` as the target's declared list (bare and same-batch forward entries), batch `imports` for existing modules (JSON in `Main.lean`), `checkDeclared` after `planAll`, the planner respecting lists on every replan; README § Import order; fixtures `two_module` (+ controls), `eager`, `init_call` (request files, no spec)                                                                                                     | Lean ~150–180 (`Graph.lean`, `Move.lean`, `Main.lean`), JS ~200 | — (awaiting owner approval) |
| 2   | Spec schema: `imports:` in `LogicalModuleYaml` + `spec.rs` + wire proto; structural validation (unknown module or chunk, duplicate, self, empty); SPEC.md + `docs/spec_editing.md`; `rust_pipeline/` refuses `imports:`                                                                                                                                                                                                                                                                                           | Rust ~150 + tests                                               | — (parallel with 1)         |
| 3   | Resolver passthrough: `module_imports` in the placement JSON next to `import_order`, subset filtering, docs/selector_resolution.md                                                                                                                                                                                                                                                                                                                                                                                | Rust ~60 + tests                                                | 2                           |
| 4   | Lean adapter: parse `module_imports`; derive unauthored lists over the final layout (runs, rules 1–2); declare them as move `importOrder` + batch `imports`; drop the transitional per-move list; one batch per run; keep-going by run; conflict refusals (§ Conflicts) with the derived suggestion; `cycle` explanation. Extend `resolved_placement_test.mjs`: an authored list overrides the derived one, a missing import is refused, an authored list without the chain import is refused with the suggestion | Lean ~220 (`Resolved.lean`), JS ~150                            | 1, 3                        |
| 5   | Browser depth probe: Chromium (RBE browser test) runs `chain_depth.mjs` output at 1k/2k/4k. Then `--max-import-depth` if the owner approves (§ Theorem)                                                                                                                                                                                                                                                                                                                                                           | JS ~80, Lean ~40                                                | — / owner decision          |
| 6   | Tana run (gaffer-private #1548): source-order `π` vs condensation-topological `π`, derived lists only. Report accepted owners, crossings, depth, time                                                                                                                                                                                                                                                                                                                                                             | measurement                                                     | 4                           |

- Minimal first step = PR 1 (2-module cycle by request file). It needs no spec or resolver change.
- PRs 2–3 can proceed in parallel with PR 1. They are spec data only, with no behavior until PR 4 reads them.
- Generalizing to the 734-owner SCC is PR 4 (runs), with no per-SCC-size logic.
- Optional `evalOrder_runs` proof (~150 Lean lines): only if the property test proves flaky. Not needed for soundness.

## Performance (Q7)

- **Versus the `order`-op version.**
  - Lean is smaller: no `Operation`/`BatchStep` variant, no `order` request parsing, no post-move ordering pass, and no `ordering` versus `priority` merge. The declared list replaces `priority` (~150–180 lines vs ~200 for PR 1).
  - Runtime is the same: one linked check per batch either way. Planning drops a step, because a list is applied as each module is built instead of rewriting imports afterwards.
  - New constraint: lists with forward entries need a batch (`--sequential` refuses them). That costs nothing, because runs are batch-granular already.

- Per run: one `GraphState.check` (batch), not per-pair work. The check cost is driven by crossings (interleaving), not by SCC size.
- Runs and SCCs: a linear pass (Tarjan) over the owner read graph in `Resolved.convert`. Each chain adds one bare import per module. `checkDeclared` is one pass per declared module after planning, linear in imports.
- `evalOrder` with `List.contains` is O(n²) on modules: ~3.4M steps for 1,836 owners, negligible. `cycleEdge?` uses `idxOf` the same way.
- The existing hot spot is `GraphPart.move`, which replans the whole part per move inside a batch (O(owners × units)). That cost exists without cycles too and belongs to `lean-perf`.
- Coordinated with `lean-perf` (2026-12-05): no fast path may assume an acyclic module order (`SharedProviderBoundary` and `NestedModuleExtension` are acyclic-only). Such a fast path must fall back, not refuse, on cyclic graphs.
- The 5-minute full Tana target is unaffected in principle: keep-going is per run, so the 734-owner SCC is one check, versus 734 refused single-owner checks today.

## Open

- Owner:
  - approve PR 1;
  - the explicit host-depth premise and the `--max-import-depth` gate (§ Theorem).
- Visibility of derived lists. Only the operations verdict shows them, as each converted move's `importOrder` and the batch `imports`. If review needs them, options:
  - a verdict field `derivedImports`;
  - a tool that writes them into YAML, which the owner has deferred.
- Chunk residual override (tree-config `chunk_imports`): not planned; revisit if a derived chunk list must be hand-fixed.
- Lazy and eager `later` rows in the resolver's `--spec-gaps-out`: this would add analysis to the resolver. Today the Lean refusal explanation covers it.
- Which `π` for Tana: source order (depth about 1,745, fewer crossings) or condensation-topological (depth about 734, more crossings). PR 6 decides by measurement. Authored `imports:` lists can fix individual modules without changing `π`.
- Browser depth limit: Chromium 159 holds 2,500 and not 3,000 (Finding 4), above the ~1,745 a source-order `π` needs for Tana; Node needs `--stack-size` above ~735. Firefox and Safari are unmeasured. The depth gate is undecided.
- `generationcommands` ↔ `runrewrite`: the eager cycle is spec work (merge the two owners or move the init-time read), not a checker change.
