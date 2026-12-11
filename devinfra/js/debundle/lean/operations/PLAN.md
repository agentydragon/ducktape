# Next operations CLI milestones

## Status (2026-12-06)

**Where we are.**

- [Startup phases](README.md#startup-phases) place original initializer statements into ordered ESM modules. The acceptance check compares the linked unit sequence with the preceding layout and checks every original module's public cells.
- The [active Excalidraw spec](../../excalidraw/spec) publishes under the ordered-link certificate with `editor` and `main` in source order. The [Chromium regression](../integration/excalidraw/README.md#browser-replay) loads the published files. The [deferred placements](../../excalidraw/deferred_placements.md) track the remaining source recovery.
- Excalidraw and Tana both use the [Lean materialization rule](materialize.bzl). It declares the Operations CLI, source graph, spec and host promises and publishes the checked module tree and JSON verdict.
- Exact exchanges include a closed primitive literal and an alias of an
  initialized mutable binding in another region. The
  [adjacent exchange tests](adjacent_exchange_test.mjs) exercise both orders
  and the refusal to cross the declaration that produces the alias source.
- **Tana web:** the Lean Operations spec in gaffer `tana/re/web/78d928dca7/operations/` runs in ~15–26 s (151 owners / 497 units: 15 s, [scaling plan](plans/schedule_check_scaling.md)).

**Remaining / where we're going.**

- The owner's agent grows the Tana spec toward most of the main chunk (~9.7k units).
- Exercise callbacks from a world that replays stand-ins faithfully. The [guarantee audit](../debug/guarantee_audit/README.md#d-remaining-work) tracks the remaining host operations.
- Make the [success contract](../SPEC.md#what-success-must-mean) the publication default in both the CLI and the Bazel action. See [publication gates](#publication-gates).
- C/E: [setup-time initializers](plans/setup_time_initializers.md).
- [Schedule-check scaling](plans/schedule_check_scaling.md).
- The exact schedule checker can exchange a closure initializer with an alias
  of an already initialized mutable binding. It checks that the closure's region
  differs from the alias input's region. The [literal exchange tests](literal_exchange_test.mjs)
  exercise both orders and the refusal to exchange an alias with its source initializer.
- [Lean pipeline performance opportunities](plans/lean_pipeline_performance_2026_12_06.md): measured selector migration baseline and ranked experiments.
- Extend [constructor-site replay](../integration/excalidraw/README.md#empty-collection-constructors) to other writable startup reads. A browser observation at one placement cannot supply an all-states host promise.
- Implement [proven function facts](plans/proven_function_facts.md) over app and vendor code together, without adding a trusted promise.
- Rust deletion gate: not yet defined concretely. Remaining Lean/skill consumers of `rust_pipeline/` carry `CLEANUP` tombstones at their edges (`integration/library_splits`, `rust_pipeline/skills/shared/{defs.bzl,examples}`); the skill examples need porting to Operations or deleting.
- [Code structure](../plans/code_structure.md): remaining renames and moves from the 2026-12-05 review.

**Open owner decisions.**

- `WorkerPool.create` (Excalidraw editor units 871–880, unclaimed): `if (!import.meta.url || t.toString() === import.meta.url) throw …`, `t` from the lazily loaded `subset-worker.chunk.js`. A moved reader reads another module's URL, so `create(<old or new URL>)` changes behavior. **2c:** keep `workers.ts` and its readers in the chunk; no new trust. **2a:** emit a moved `import.meta.url` as `new URL("<source path from target>", import.meta.url).href`, like rewritten `import()` specifiers; needs promises `URL` (global `URL` is the intrinsic, no effects) and `module-url-plain` (source module URL has no query or fragment); output keeps a bundling artifact instead of the source's own-URL check. Rejected: a per-site promise about `create`'s argument, which the checker cannot validate.
- Reference-run budget (audit B): wall-clock `--reference-budget-ms` (today) vs a deterministic bound.
- Dev-loop proposals P1–P5 ([dev-loop speed](../../../../debug/2026_12_05_dev_loop_speed/README.md)).
- The Rust deletion gate.
- Selector language: adopt [§ 2](../../plans/selector_language.md#2-one-template-language-for-owner-review) (holes, labels, `@Name`, migration) as proposed.

**Decided, not open:** Excalidraw `utils`/`Scene` (first calls of the `ns`/`is` CommonJS require thunks) stay in the chunk, with notes that our modeling of them is imperfect.

Use a checked-in JavaScript input, operation log and Node consumer for each new runtime behavior. The pinned [Retrier integration test](../integration/library_splits/retrier/README.md) checks a real package consumer. Retrier has one upstream implementation file. For multi-file packages, use the [public placement ladder](../integration/library_splits/COMPLEXITY_LADDER.md) to assess how closely the split recovers the upstream grouping of definitions.

## Operation-log backend convergence

The standalone and graph backends now share execution, keep-going, and
operation numbering. Before removing the standalone backend, run the operation
fixtures through the graph backend without changing the requests. The
[forced-graph comparison](https://app.buildbuddy.io/invocation/fb5f098e-d8c4-42a8-a653-7f74381fdc1e)
failed 22 of 82 tests. Two changed exit status:

- [Logical entry names](static_graph_test.mjs): an import-free input can be
  named by its first operation rather than by its filename.
- [Retained loop redeclarations](retained_var_loop_test.mjs): moving the loop's
  bound ahead of a separate `var` declaration passed graph checking but failed
  the standalone planner's placement checks. Decide the desired acceptance
  contract and demonstrate it with the corresponding proof and a Node consumer.

The remaining failures were chiefly refusal diagnostics. For example, the
graph validates an exact target import list before reporting a schedule or
binding refusal, where the standalone checker examines it afterwards. Keep the
standalone `importOrder` contract and establish which refusal details callers
need before switching defaults.

## Publication gates

- [ ] **A supplied module replaces a promised method.** The [writable intrinsic reproduction](fixtures/writable_intrinsic/README.md) moves a method snapshot across a write: the linked checker now removes the contradicted property observation and refuses the snapshot before publication. The direct and snapshot cases run in ordinary CI. Track writable host bindings and descriptors through arbitrary code, including intervening calls, so the evaluator can continue after a replacement. Keep the existing Tana placement and Excalidraw startup certificate/browser gates at their present strength.

The target is a checked transformation from the captured input to the reread
output for every host interaction admitted by the CoreJS contract. The CLI
now has one gate, the ordered-link certificate, and evaluates nothing
([SPEC § What success must mean](../SPEC.md#what-success-must-mean)). The
obligations below remain for the checker behind it.

1. For an order-preserving split, retain evidence from both links for the
   post-hoist state, executable units, lexical cells, and public exports.
   Relate execution after an arbitrary call, including a callback that reads
   a live cell. A changed use of the reply must fail even when today's
   evaluator stops on the call. Bind unchanged bodies to their actual code,
   access modes, receiver and observable module context.
2. Audit each semantic stop. Model host interactions with their continuations.
   Where a CoreJS construct lacks semantics, require a proven rule for the
   intact fragment or report an unsupported construct. Keep reference-world
   limitations and fuel exhaustion in replay diagnostics. Prove each inert
   step and exchange used by the production checker under the resulting
   semantics.
3. Connect preservation and requested ownership to the independently reread
   files, including template installation. Check renames against the input as
   spelled, including observable function names. Exercise authored specs and
   operation logs through the CLI and the materializer. Collect independent
   refusals, mark dependent checks, and exit 1 before publishing any subset.
4. Build the Excalidraw tree from the authored spec without a captured clock,
   random tape, or incidental feature-probe answers. Refresh the per-unit
   upstream ownership counts from that output and serve it in Chromium.
   Track static entries, later calls, lazy modules and the worker separately.
   Compare time and peak memory on identical inputs. Verify Tana's checked
   modules, frame map and browser staging before retiring the old gate.
   Keep concrete browser replay available for integration tests.

### Red after the single-mode switch

Local `node --test` of the 68 Operations test files against a Lake build of
the CLI: 86 cases that passed before the switch now fail. Owner
decision (2026-12-11): they stay red as the backlog until their proofs land.

| Cases | Cause                                                                                      | Resolution                 |
| ----: | ------------------------------------------------------------------------------------------ | -------------------------- |
|    86 | An exchange proved only `up-to-stop`, mostly a pure initializer moved ahead of a host call | Milestone 3b, then readmit |

The 86 are a wanted capability with too weak a proof. `prologue(); const x =
Math.PI` against `const x = Math.PI; prologue()` stops at the host call in
both orders with different states, so it never earns equal runs. The honest
proof treats the host call as a request with an arbitrary reply and a
continuation that cannot reach `x`.

Before the switch, 214 of the 316 accepted CLI runs in these tests exited 0
after the reference run stopped, threw or timed out.

Dead after the switch and due for removal:
the stand-in path in `discover` (always called with `false`), the `stops` and
`endings` strengths once nothing consumes them, `ScheduleReport`, and
`Reference.lean` once `GraphTrace` stops using it.

### Milestones toward the replay-free Excalidraw certificate

Each step lands with a
fixture or theorem before the next. Excalidraw is the last step, and a refusal
there can be a correct verdict on the authored spec: patch the spec when the
named obligation is a real behavior change.

1. [ ] **Fixture census.** Run each Operations fixture that has an ordered
       link through the replay-free gate. Record every refusal with its named
       obligation and decide it. Done so far: a move with a rename
       ([arbitrary host call](arbitrary_host_call_test.mjs)).
2. [ ] **Public libraries.** Certify Retrier, then Acorn, semver and D3 Shape
       from the [placement ladder](../integration/library_splits/COMPLEXITY_LADDER.md)
       with their authored renames.
3. [ ] **No verdict rests on `unknown`.** ~185 `unknown` sites and 6
       `worldUnknown` sites in `EsmSplit/CoreJS/`, largest in `Eval.lean` (32),
       `Runtime.lean` (22), `Runtime/Object/Properties.lean` (17).
       a. Refuse syntax CoreJS cannot evaluate before checking; list all sites.
       b. Extend [open dispatch](../EsmSplit/CoreJS/DirectCallSchedule.lean)
       from `const x = f(...args)` to every call and host reference, so an
       unanswered host operation is a request with a continuation.
       c. Delete `Res.unknown`; `Execution` then has no vacuous case.
4. [ ] **Moved `import()` in Excalidraw.** `:operations_split` sets
       `browser_empty_import_map`: a native browser with no import map. It
       includes `--url-keyed-module-map` (moved literal relative `import()`,
       `ImportPolicy.resolvedTargets`) and admits a moved literal bare
       `import()`, e.g. `@excalidraw/mermaid-to-excalidraw`. Still open:
       decide whether the bare-request premise is acceptable given that
       [#23444](https://github.com/agentydragon/ducktape/pull/23444) showed a
       referrer-scoped loader can tell the two layouts apart.
5. [ ] **Exchanges across a host call.** An exchange with an all-outcomes
       proof publishes (`agreement: "equal-runs"`). For the rest,
       [`OpenExchange.pivot_ahead`](../EsmSplit/CoreJS/OpenExchange.lean)
       states the target: a pivot that completes by replacing its region
       moves ahead of steps of any semantics that keep the pivot's view and
       satisfy the frame law for that region. Next:
       a. Instantiate `V` and `completes` from `Local` for a checked pivot
       ([`MoveLocal.lean`](../EsmSplit/CoreJS/MoveLocal.lean)).
       b. Generalize `runUnits_pivot`, `runUnits_pivot_throw` and the
       certificate in
       [`LinkedPivotCertificate.lean`](../EsmSplit/CoreJS/LinkedPivotCertificate.lean)
       from `unitStep n u` to an arbitrary step for each crossed unit.
       c. Publish such a layout as `agreement: "frame-exchange"`, with the
       frame law for crossed units stated as the premise.
6. [ ] **Excalidraw.** The source-order spec publishes with
       `agreement: "ordered-links"`. Local run on a near-copy of the pinned
       bundle (Lake build, esbuild 0.19.12): 3,531 units read back, 649
       modules, 391 of 399 authored owners moved with 2,711 units, 2,673
       authored names. Open:
       a. 833 units sit in 249 generated `__startup/phase_N.mjs` files, not in
       upstream homes. Moving them home is a reordering and needs milestone 5.
       The pre-source-order spec (owner `imports`, `import_order`,
       `chunk_imports`; removed here, in git history) is refused for that
       reason.
       b. The eight `fonts/*/index` owners in `editor` lie in the interval
       retained at the original URL (units 872–1126, pinned by unit 872).
       `phaseStep` drops such an owner without a refusal. Report it in the
       verdict or refuse.
       c. Lazy modules and the worker. Then item 4 of the obligations above.
