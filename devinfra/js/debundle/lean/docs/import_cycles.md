# Import cycles between moved modules

Why the operations CLI may emit cyclic output, what it costs the host, and where the checker stays conservative. Mechanics: [Import order](../approaches/operations/README.md#import-order), [Import depth](../approaches/operations/README.md#import-depth), `--placements` steps in [Moves from resolved selector ownership](../approaches/operations/README.md#moves-from-resolved-selector-ownership).

## Proof

- **No new obligation.** `CoreJS/Eval.lean` § Programs is ECMA-262 InnerModuleLinking/InnerModuleEvaluation on cyclic graphs (comment there). An import names the exporter's cell itself, with no acyclicity assumption, so the linked schedule check (`checkLinkedMoveNaming`, `GraphState.check`) covers cycles: equal schedules → `runUnits_same`; differing ones → the existing exchange/pivot rules. A lazy cycle adds no new kind of crossing, only a free choice of module order. `Preserves` and its premises are unchanged.
- **Function hoisting.** Function declarations exist at link on both sides (`initFunctions_same`), so a top-level call into the cycle that keeps its source position behaves as in the source, TDZ throw included.
- **Conservative boundary.** Running an init-time call (`const seen = isA(x)`, `isA` calls `isB`) ahead of `isB`'s declaration is refused by the pivot capture frame, even when the argument never reaches `isB` ([`init_call`](../approaches/operations/fixtures/lazy_cycles/init_call/) pins it). A value-sensitive proof would be new work.
- **Eager cycles are never realizable.** If owners `u`, `v` each read the other during initialization (`Bundle.readsSet`), whichever evaluates first reads the other's binding in TDZ, a throw the source lacks. Refused in both orders ([`eager`](../approaches/operations/fixtures/lazy_cycles/eager/)); fix the spec (merge owners or move the read).
- **Omitted from the model:** `[[DFSAncestorIndex]]`, `[[CycleRoot]]`, the SCC-wide error record. Unobservable while a throw ends the run and top-level `await` is refused. Revisit with the dynamic-import loader ([PLAN](../approaches/operations/PLAN.md), step 5): a later `import()` of an SCC member must see the SCC's shared evaluation error.

## Evaluation order

ESM evaluates an imported module before its importer unless it is already on the DFS stack. Entering a cycle at `o1` while `o1` lazily reads a later `o2` evaluates `o2` first, so every `o2` unit crosses every `o1` unit. Node, `a.mjs` ↔ `b.mjs`, entry imports `a.mjs` → prints `b`, `a`; with `import "./b.mjs"` first → `a`, `b`. Hence declared import lists with bare predecessor imports: the importer enters a run at its last owner and DFS post-order equals the requested order. Lists are untrusted; a wrong one only yields a different linked schedule, which the check refuses.

## Depth

- Evaluating `s₁` first in SCC `S` needs every later member of `S` on the DFS stack: depth ≥ |S|. Any realization: depth ≥ 1 + #owners reachable from the first SCC member that come later in the requested order.
- Measured limits ([`debug/module_depth/`](../approaches/operations/debug/module_depth/)): table in [Import depth](../approaches/operations/README.md#import-depth). An acyclic chain hits the same Node limit (600 passes, 900 fails): it is link-time recursion depth (`ModuleJob.syncLink`), not cyclicity.
- Tana web (2026-12-05): 734-owner SCC spanning owner positions 19–1763 of 1,836; a source-order chain is ~1,745 deep (> Node default, < Chromium 2,500).
