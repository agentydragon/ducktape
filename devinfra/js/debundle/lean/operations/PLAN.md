# Next operations CLI milestones

## Hand-off (2026-12-11)

Read this first; the 2026-12-06 status below predates the single-mode switch and is partly stale (Excalidraw no longer publishes).

**Goal.** Excalidraw debundled by an authored spec, with every reordering proved to have the same outcome in every world, and no accepted verdict resting on a run the model could not finish. Owner decisions are in [SPEC](../SPEC.md) and under [Model stops](#model-stops).

**Stack** (GitHub stack #23473, all draft, bottom first):

| PR     | Content                                                          | CI as last observed                                             |
| ------ | ---------------------------------------------------------------- | --------------------------------------------------------------- |
| #23445 | Starting point                                                   | —                                                               |
| #23450 | Renames in the replay-free mode                                  | —                                                               |
| #23452 | One CLI mode; a verdict that needed a reference run is refused   | Red by decision: the backlog below                              |
| #23453 | Equal-runs exchanges                                             | Backlog only                                                    |
| #23456 | `OpenExchange.lean`                                              | Off the agreed path; close or delete                            |
| #23457 | Excalidraw integration on the single mode; spec refused          | Lint green; Bazel runs disconnected, 15 backlog failures seen   |
| #23460 | `retainedOwners` in startup plans                                | Backlog only (before rebase)                                    |
| #23463 | Outcome contract in SPEC, model-stop inventory                   | Docs only                                                       |
| #23466 | A `World` field with no answer is a `world` stop                 | Exactly the 29 backlog targets fail                             |
| #23468 | Safety net: an intrinsic that gives up goes to the world         | Lint green; Bazel **not observed** (BuildBuddy disconnected ×2) |
| #23469 | This hand-off and the [design review](../plans/design_review.md) | Docs only                                                       |
| #23471 | Replay design deleted                                            | Lake builds; Bazel not observed                                 |
| #23472 | `x/corejs_research` deleted                                      | Lake builds; Bazel not observed                                 |

"Backlog": 27 Operations tests plus `bounds_cache_write_test` and `roughjs_heritage_test` under `integration/excalidraw`. They ask for reorderings that are proved only up to a stop. They stay red until milestone 5 lands; do not skip or weaken them.

**Unverified.** #23468 under Bazel. Locally Lake builds the `operations` closure and `PrimitiveMapTest` passes; the Node differential tests were not run against the net.

**Next steps.**

1. Get a Bazel result for #23468.
2. Build the [spec ladder](#spec-ladder) and use it, not Excalidraw, to order the work.
3. Continue [Model stops](#model-stops).
4. Burn down the [design review](../plans/design_review.md); its first deletion (the replay design) is independent of 2 and 3.

### Spec ladder

Owner direction 2026-12-11: progress is measured on a sequence of small specs of growing complexity, not only on Excalidraw. Each rung is a checked-in bundle, spec and expected verdict under `operations/fixtures/` (or `integration/library_splits/` for rungs 8–9), with a near-miss that must be refused. A rung is done when it publishes with every reordering proved and no model stop possible. Proposed rungs. The red tests are matched to rungs by name from the backlog list; confirm each when building the rung.

| Rung | Spec exercises                                                                  | State                                                                     |
| ---- | ------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| 0    | Moves and renames that keep statement order                                     | Green (`ordered-links`)                                                   |
| 1    | Reordering pure initializers                                                    | Green (`equal-runs`)                                                      |
| 2    | Reordering across a call the model knows nothing about (`console.log`)          | Red: `effect_exchange_test` and peers                                     |
| 3    | Branches on host observations (`"x" in window`, `typeof`)                       | Red: `host_profile_test`                                                  |
| 4    | Built-ins on modeled objects in initializers (`Object.freeze`, `Map`, `Symbol`) | Red: `object_freeze_test`, `intrinsic_collection_test`, `symbol_*`        |
| 5    | Classes, heritage, static members, computed keys                                | Red: `class_definitions_test`, `super_members_test`, `computed_keys_test` |
| 6    | Callbacks handed to the host                                                    | Red: `opaque_initializer_test`, `closure_test`                            |
| 7    | `import()`, `import.meta`, lazy modules                                         | Red: `dynamic_import*_test`, `module_url_test`                            |
| 8    | Public libraries: Retrier, Acorn, semver, D3 Shape                              | Not run in the single mode                                                |
| 9    | Excalidraw slices (one chunk, then `editor`, then all), then Tana               | Refused                                                                   |

- [ ] Turn the table into fixtures with one test target per rung, and record per rung which model stops it reaches.
- [ ] Rungs 2 and 3 first: they need only the world request for an unknown call and the case split on a world answer.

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
- Implement [proven function facts](plans/proven_function_facts.md) over app and vendor code together, without adding a trusted promise.
- Rust deletion gate: not yet defined concretely. Remaining Lean/skill consumers of `rust_pipeline/` carry `CLEANUP` tombstones at their edges (`integration/library_splits`, `rust_pipeline/skills/shared/{defs.bzl,examples}`); the skill examples need porting to Operations or deleting.
- [Code structure](../plans/code_structure.md): remaining renames and moves from the 2026-12-05 review.

**Open owner decisions.**

- `WorkerPool.create` (Excalidraw editor units 871–880, unclaimed): `if (!import.meta.url || t.toString() === import.meta.url) throw …`, `t` from the lazily loaded `subset-worker.chunk.js`. A moved reader reads another module's URL, so `create(<old or new URL>)` changes behavior. **2c:** keep `workers.ts` and its readers in the chunk; no new trust. **2a:** emit a moved `import.meta.url` as `new URL("<source path from target>", import.meta.url).href`, like rewritten `import()` specifiers; needs promises `URL` (global `URL` is the intrinsic, no effects) and `module-url-plain` (source module URL has no query or fragment); output keeps a bundling artifact instead of the source's own-URL check. Rejected: a per-site promise about `create`'s argument, which the checker cannot validate.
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

Removed after the switch: the reference run, the deployment startup replay and the Excalidraw startup runner ([lesson](../docs/lessons_learned.md#replaying-one-recorded-run-is-not-a-proof)). Still due for removal: the stand-in path in `discover` (always called with `false`), `ScheduleReport` if nothing reads its output, and the `stops` and `endings` strengths once nothing consumes them.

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
5. [ ] **Reorderings: same outcome in every world, no model stop.** Owner
       decision 2026-12-11; contract in [SPEC](../SPEC.md). The pivot check
       already proves the outcome part for every world, across host calls
       (`Strength.stops`). What is missing is that the evaluator can still
       stop for a `model` reason. See [Model stops](#model-stops).
6. [ ] **Excalidraw.** `:operations_split` is refused and `manual`: the
       spec asks for reorderings. Owner decision 2026-12-11: no generated
       `__startup/phase_N.mjs` modules. A source-order variant of the spec
       (as in #23384: no owner `imports`, `import_order` or `chunk_imports`)
       published with `agreement: "ordered-links"` on the pinned bundle
       (CI on `472f5e15`), but put 833 units into 249 generated phase files.
       Open:
       a. Reorderings need milestone 5. The old reference run stopped at
       unit 431 of 3,531 on `host value window is inspected`; the old pivot
       check refused 71,476 of 164,512 exchanges. Both lists order the work.
       b. Lazy modules and the worker. Then item 4 of the obligations above.

### Model stops

`Res.unknown` carries an `UnknownReason`. A `world` stop is one world
declining to answer; every statement about all worlds already covers it. A
`model` stop is CoreJS giving up. The goal is that no `model` stop exists, so
`Strength.stops` for a reordering says: same ending in every world, with the
same final state, thrown value or visible effects. Then the publication gate
accepts it. Until then a reordering is refused.

Inventory on 2026-12-11 (`unknown "…"` and `.error (.unknown …)` in
non-test `EsmSplit/CoreJS`): 224 sites.

| Kind                                                                                        | Sites | Treatment                                                             |
| ------------------------------------------------------------------------------------------- | ----- | --------------------------------------------------------------------- |
| Operation on a host-owned value, call of an unlisted host function, ambient binding reached | 83    | A world request: the host owns the value, so the world answers        |
| Internal invariant (`model: …`)                                                             | 16    | Prove unreachable, or give its own result kind                        |
| `Array.prototype.sort`                                                                      | 18    | Implement                                                             |
| Iteration and spread                                                                        | 13    | Implement                                                             |
| Classes, `super`, private elements                                                          | 11    | Implement, or refuse the syntax when the program is loaded            |
| Typed arrays, Proxy, Promise thenables, symbols                                             | 20    | Implement, or a world request that hands over every reachable operand |
| Other                                                                                       | 63    | Classify                                                              |

Order: the sites Excalidraw's startup reaches first, starting with
`host value … is inspected` (about 20 sites share that message). A world
request is sound only when the world is handed everything the operation can
touch; argue that at each site.

- [x] Stops where a `World` field gave no answer are `world` stops, not
      `model` stops: `hostObject` and `hostTypeof` classification
      (`unclassifiedHost`, `Abort.declined`), `hostIn`, `hostSet`,
      `hostSetHandle`. Twelve sites. Rule for the rest: a site is a `world`
      stop only if the stop is exactly a `World` field returning no answer.
- [x] Safety net for table intrinsics: where the modeled answer of an
      intrinsic in `hostCallRemaining` gives up, `hostInvoke` undoes the call
      and the world has the conversation it has for an unanswered host call
      (`modeled?`, `ReachFrame.modeled?`). The intrinsics at the head of
      `hostCall` (`hostCallExact`) stay exact: initializer lemmas pin their
      results.
- [ ] Owner preference 2026-12-11: model built-ins precisely where that is
      cheap, and leave the rest on the net. `Array.prototype.sort` stays on
      the net: ECMA-262 leaves the comparison sequence to the implementation,
      so the order of comparator calls is the host's. Candidates: iteration
      and spread.
- [ ] Recount after the net (2026-12-11, by file, not by reachability): 219
      sites. 75 sit in `Runtime/ECMAScript` and are behind the net when
      reached through a call. Outside it: `Eval.lean` 35,
      `Runtime/Object` 33 (shared by syntax and intrinsics), `Runtime.lean`
      25, `Runtime/Host` 15, `State.lean` 12, others 24.
- [ ] Not on the net: `new` of a host value (`constructHost`), `Prim`
      operations, property access, the `hostCallExact` intrinsics, and
      symbols crossing to the world (`toW`).
- [ ] Split the 63 unclassified sites.
- [ ] A world request for an operation on a host-owned value, and its frame
      lemma for the pivot check.
- [ ] Convert the `host value … is inspected` sites.
- [ ] Rerun Excalidraw's startup model to find the next site.
- [ ] When no `model` site is left: delete `UnknownReason.model`, let the
      gate accept `Strength.stops`, and name the agreement in the verdict.
