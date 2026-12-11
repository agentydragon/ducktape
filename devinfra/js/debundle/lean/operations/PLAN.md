# Next operations CLI milestones

## Status (2026-12-06)

**Where we are.**

- [Startup phases](README.md#startup-phases) place original initializer statements into ordered ESM modules. The acceptance check compares the linked unit sequence with the preceding layout and checks every original module's public cells.
- The [active Excalidraw spec](../../excalidraw/spec) records accepted owners and their source units in the [strict placement pin](../integration/excalidraw/operations_accepted_placements.json). The [Chromium regression](../integration/excalidraw/README.md#browser-deployment-replay) requires every requested placement and rename to pass and checks the emitted files. The [deferred placements](../../excalidraw/deferred_placements.md) track the remaining source recovery.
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
the CLI: about 90 cases that passed before the switch now fail. Owner
decision (2026-12-11): they stay red as the backlog until their proofs land.

| Cases | Cause                                                                                      | Resolution                                            |
| ----: | ------------------------------------------------------------------------------------------ | ----------------------------------------------------- |
|    86 | An exchange proved only `up-to-stop`, mostly a pure initializer moved ahead of a host call | Milestone 3b, then readmit                            |
|     4 | `physical module roster differs` with tagged templates; `ambiguous original module path`   | Diagnose: readback does not see the template provider |

The 86 are a wanted capability with too weak a proof. `prologue(); const x =
Math.PI` against `const x = Math.PI; prologue()` stops at the host call in
both orders with different states, so it never earns equal runs. The honest
proof treats the host call as a request with an arbitrary reply and a
continuation that cannot reach `x`.

Before the switch, 214 of the 316 accepted CLI runs in these tests exited 0
after the reference run stopped, threw or timed out.

Not yet converted: the Excalidraw integration scripts
([`browser_smoke_test.py`](../integration/excalidraw/browser_smoke_test.py),
[`operations_resolved.mjs`](../integration/excalidraw/operations_resolved.mjs),
`editor_init_runner_certificate_test.mjs`) still pass `--deployment`, and
`//devinfra/js/debundle/excalidraw:operations_split` is expected to be
refused until milestones 3b and 4. Dead after the switch and due for removal:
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
4. [ ] **Moved `import()` in Excalidraw.** `--url-keyed-module-map` admits a
       moved literal relative `import()` (`ImportPolicy.resolvedTargets`);
       `:operations_split` sets it. Still open: confirm the 66 rebased
       requests in eight units pass, and decide bare requests such as
       `@excalidraw/mermaid-to-excalidraw`, which
       [#23444](https://github.com/agentydragon/ducktape/pull/23444) showed a
       referrer-scoped loader can tell apart.
5. [ ] **Exchanges across a host call.** An exchange with an all-outcomes
       proof publishes (`agreement: "equal-runs"`). For the rest,
       [`OpenExchange.pivot_ahead`](../EsmSplit/CoreJS/OpenExchange.lean)
       states the target: a pivot that completes by replacing its region
       moves ahead of steps of any semantics that satisfy the frame law for
       that region. Next: derive its premises from the pivot check
       ([`LinkedPivotCheck.lean`](../EsmSplit/CoreJS/LinkedPivotCheck.lean):
       a region-relative result that does not depend on the state, and no
       reference into the region from a crossed unit or the handed heap),
       then publish such a layout as `agreement: "frame-exchange"`.
6. [ ] **Excalidraw.** Main chunk, then editor, then lazy modules and the
       worker. Then item 4 of the obligations above.

The [ECMAScript startup realm](../EsmSplit/CoreJS/Runtime/ECMAScript/Startup.lean)
owns standard operations and their call continuations. Array methods register
with the [Array family](../EsmSplit/CoreJS/Runtime/ECMAScript/Array/HostCalls.lean).
The [Window layer](../EsmSplit/CoreJS/Runtime/Web/Startup.lean) adds browser APIs
using the same [request driver](../EsmSplit/CoreJS/Runtime/Host/Dispatch.lean).
The driver resumes the handler that issued a request, including after getters
or callbacks reenter a different layer. The fixture declares its root, assets,
application bindings, measured inputs, and expected observations. Stable host
facts used by placement are separate from implemented host calls.

The [DOM EventTarget capability](../EsmSplit/CoreJS/Runtime/Web/EventTarget.lean) implements
synchronous listener registration, removal and options-dictionary reads. Each
page identifies the receivers it exposes and their DOM roles for the default
passive calculation. [Capability tests](../model/EventTargetTest.lean) check the
dictionary read order, duplicate and capture handling, and the option values a
page may supply.

## Deployment-level evidence

The [initializer call rule](../EsmSplit/CoreJS/InitializerCallBody.lean)
checks a live zero-parameter arrow with the same body and captured cells. The
[linked initializer checker](../EsmSplit/CoreJS/LinkedInitializer.lean) checks
the real links, the private arrow's declaration, the original initializer site,
and every other statement in schedule order. Erasing the helper's private row
from each non-fuel candidate outcome gives the full source outcome. The row
must be reserved in both linked states and empty in the source. The
[terminal composition theorem](../EsmSplit/CoreJS/TerminalInitializer.lean)
combines this check with a preceding layout on the same linked program. It
compares the complete source state with the candidate state after erasure on
success. Uncaught throws retain their raw host observations, and a preceding
up-to-stop or all-outcomes proof also retains the host view at a stop. To
publish this extraction, carry the terminal guarantee through the graph
operation and authenticate the emitted wrapper and call. An appended region
also needs a padding proof for the source evaluation.

Goal from the [contract](../SPEC.md#target), not met yet: evidence that ties a split to the deployment, not just to equal initialization runs. Evidence (supplied by the caller or derived by the CLI) should describe:

- **The input graph.** Identify the captured chunk bytes and their URLs, the public entries, and the resolution inputs that affect them, such as an import map or the bundle loader's module table. A statement ordinal is local to a particular chunk. The verifier must resolve an evidence reference against that exact input.
- **The realization of the spec.** Account for the source units in each proposed output module, any binding renames, and the ordered import and export glue. An author should be able to cite a contiguous run of unchanged statements once. The verifier still accounts for every statement and checks references that cross into or out of the run.
- **The evidence for each changed boundary.** For a moved function, identify the bindings it captures. For an exchange of initializers, supply what the checker needs to prove their reads, writes, and abrupt outcomes permit the exchange. The checker derives the actual linked schedule from the proposed modules and verifies all the evidence together. Two individually valid extractions can introduce a cycle that reads an uninitialized binding when combined.

The certificate can name the relevant source facts and the reusable rule to apply. The verifier checks the rule’s premises against the graph. This lets many extractions share one Lean proof.

For example, suppose a main chunk registers a factory that calls `makeStore()`, and a lazy settings chunk first requests it when the user opens Settings. Extracting the factory body into a named function in `settings/store.js` could leave the original loader in charge of calling and caching it. The certificate would identify the registration, the captured bindings, and the call and cache used by subsequent requests. The check must establish that initialization still happens on the first request and that later callers still share the result. Moving `makeStore()` to the top level of a statically imported module would run it during startup and needs to be rejected when that timing is observable.

## Reach production-scale application bundles

Goal: the operations CLI splits large private Vite-built web apps. Each blocker
below gets a minimal public fixture (no private source) before the fix, per
[bug reproductions](../../docs/bug_reproductions.md).

[Production app inventory](debug/production_app_inventory/README.md):
84 chunks / ~47k units. At devel `ba1432d497`, 79/84 chunks accept a trivial
move and the entry graph needs no stubs. The entry peels front to back
completely: all 9,707 executable units into 45 workers in one accepted run
(337 s, 1.2 GiB), or 48 unmerged blocks (381 s). Trajectory (420 → 9,707 units) in the report.
An earlier counterfactual peel of a 1,373-unit import-free leaf split it into
22 modules in one 2.7 s run; refusing to reorder its ~1,000 registration
calls into one shared table is correct, not a gap.

Handling ideas below are untested sketches, not decisions.

### Basic features, in priority order

- [ ] **Tagged template text with an isolated UTF-16 surrogate.** Such
      cooked or raw text refuses the whole module
      (`tagged template contains an isolated UTF-16 surrogate`).
- [ ] **`super.x` in units that lower opaquely.** The 3 worker scripts
      (see classic scripts). #21055 admitted `super` on the concrete path
      only.
- [ ] **Receiver binding state for derived constructors.** `derivedBody`
      in [`Eval.lean`](../EsmSplit/CoreJS/Eval.lean) runs a prefix, one
      superclass call (possibly chosen by a terminal if/else) and the
      continuation. Still refused: a second `super()` (a ReferenceError
      after constructing the parent again), `super()` in loops or mid-branch,
      `super.x` and `return` before the call. Sketch: `super(...)` as an
      expression with a per-call receiver binding state in `Eval`.
- [ ] **More of the intrinsic `Symbol`.** Well-known members and
      `Symbol.for`/`keyFor` are modeled
      ([CoreJS well-known symbols](../model/README.md)). Across the
      probed app's 96 chunks, `Symbol.for` appears 139 times (130 calls,
      mostly React-style `const x = Symbol.for("…")`) and `Symbol(` 152 times.
      `.description` and
      non-literal `Symbol(desc)` are not modeled.

### Larger items

- [ ] **Computed imports, path-dependent `import.meta`, and lazy module evaluation.** Location-sensitive forms
      occur in the entry, the vendor chunk, and 71/84 chunks transitively.
      Shapes:
  - 84/85 `import()` calls take a relative string literal naming a sibling
    chunk, mostly inside Vite's preload helper
    (`bt(() => import("./x.js"), __vite__mapDeps([…]))`). The one computed
    `import(t)` is a vendored SDK's `const load = (t) => import(t)`, called
    only with `"node:fs"`/`"node:crypto"` behind a `typeof globalThis.Deno`
    check.
  - Units containing `import()`: 42/9,709 in the entry (15 function
    declarations, 21 variable declarations, 6 classes; ~1% of its bytes),
    31/20,033 in the vendor chunk.
  - `import.meta`: `new URL("/static/x.js", import.meta.url)` in the entry, `new URL(path, import.meta.url)` with a
    runtime path in a wasm loader.

  What the model already has:
  - Lowering: `FromESTree.needsOpaqueContext` admits `import()` and
    `import.meta` in opaque units when `moduleLocationChecked`;
    [`ModuleLocation.lean`](../EsmSplit/CoreJS/ModuleLocation.lean) checks
    location-dependent inputs against per-deployment URL/source snapshots;
    [`DynamicImports.lean`](../EsmSplit/CoreJS/DynamicImports.lean) and
    [`LinkedDeployment.lean`](../EsmSplit/CoreJS/LinkedDeployment.lean)
    hand the opaque world the module records a dynamic target can reach. Its
    stated gap: matching URL and source does not establish matching module
    records, initialization, namespace values or promise reactions.
  - Promises: objects carry `PromiseSlot` (pending/fulfilled/rejected).
    The [synchronous setup model](../EsmSplit/CoreJS/Runtime/ECMAScript/Promise/Setup.lean)
    handles native construction, primitive fulfillment, rejection, and reaction
    registrations via `then` and `catch` in the Excalidraw page world.
    Thenable assimilation, reaction delivery, and `finally` remain open.
  - Jobs: [`Turn.lean`](../x/corejs_research/CoreJSResearch/Turn.lean) has a FIFO `Job`
    queue (promise, env, body), used only by
    [`PrimitiveAwait`](../x/corejs_research/CoreJSResearch/PrimitiveAwait.lean) and not
    wired into module evaluation. Async functions run their synchronous
    prefix and return a pending Promise (`AsyncPrefix`).

  Literal relative `import()` is a world request (`Prim.dynamicImport`)
  returning a pending Promise. Units whose only location use is such a request
  move, with rewritten specifiers. The opt-in empty browser import map handles
  literal bare requests by moving them unchanged and stopping the model at the
  call. Units reading location-dependent `import.meta` or calling computed
  `import(expr)` are pinned
  ([README](README.md#dynamic-imports-and-importmeta)). `import.meta.url` is an
  uninspectable per-module host value. Steps:

  4. [ ] **Promise reactions.** Wire the `Turn` job queue into module
         evaluation and model `then`/`catch`/`finally` reactions; Vite's
         preload helper chains them on every `import()`.
  5. [ ] **Loader.** A load job links and evaluates the target graph against
         the existing module map, reusing evaluated modules, then resolves the
         request's Promise with the namespace. Lazy chunks become part of the
         proven program; then split them too, as one program with several
         entries, and let them import moved bindings directly. Closes the
         `DynamicImports` gap above. Then model the SCC-wide evaluation
         error ([import cycles](../docs/import_cycles.md#proof)): a later
         `import()` of a cycle member must see the cycle's shared error.

  Premises that stay outside the proof: the deployment serves the same bytes
  at the same URLs (snapshot-checked, as `ModuleLocation` does), the world
  controls fetch timing and failure on both sides, and the model's fidelity
  to browser module loading.

- [ ] **A unit that fails to lower refuses every move from its module.**
      Every lowered top-level unit, concrete or opaque, stays in place when
      unmoved. Most declarations lower only concretely, so one that fails,
      e.g. on an optional call or a BigInt literal, refuses with
      `statement N: <reason>`. Sketch: fall back to an opaque declaring unit
      (`OpaqueInput.unit`), as non-declaration statements do (already done for `const`
      call/member initializers). Direct `eval`
      and top-level `await` stay refused: no lowering sees what they reach.
- [ ] **Reads that cross effects need an isolated read region.** An
      allocation-only declaration may now read bindings of earlier
      declarations while crossing effects
      ([index exchange fixture](fixtures/index_exchange/)). Each read
      region gets a whole-region frame, so the move is refused when anything
      else can reach that region: a hoisted function or closure capturing a
      read binding, a second reader already holding a table pointer, or an
      earlier unit other than the region's local declarer
      (`may let crossed code write the binding of unit N that unit M reads`).
      Observer masking (`checkMaskedMove?`) does not yet apply to read
      regions. Classes whose definition reads a binding (a subclass of a
      local class or of `Error`, or a computed key that reads a local binding)
      are not yet exercised on this path. Base classes with literal method
      keys and ambient `[Symbol.iterator]` use the
      [stable Symbol binding](README.md#host-promises) rule. A class with
      private names allocates their
      tables in a call, so it never crosses an effect. Sketch: frame only the read cells, not whole
      regions, which needs an evaluator lemma that initialized `const` cells
      are never written.
- The exact schedule checker can exchange a closure initializer with a dense
  array of primitive literals, including negative numeric literals. The proof
  holds at every fuel bound. The [literal exchange tests](literal_exchange_test.mjs)
  exercise both orders and an array that reads the crossed binding.
- The linked prefix can retain literal record fields across a direct factory
  call that stores callbacks capturing the record. The checker requires a
  reached ordinary closure, a body consisting of hoisted function
  declarations and an allocation-only return, and arguments that only
  allocate or read local bindings. It frames the factory's binding and
  closure throughout the prefix. The test covers a deferred read, an
  eager callback, and replacement of the factory binding.
- [ ] **Initializers outside the proven fragment cannot run ahead.** Classes
      whose static field initializers read a binding, classes with a field
      named `prototype`, `var` declarations of such initializers, and
      declarations that read their own binding are refused when they would
      cross a unit (`may not complete ahead of crossed units`). Sketch for static
      reads: carry `Initialized` into the class's scope frame.
- [ ] **Top-level control flow never runs ahead of a unit it follows.** A
      module-level `if`, `try` or classic `for` without a module-scoped `var`
      now lowers concretely when its context and syntax are supported, as
      `switch` does. Blocks, other loops and control statements with
      module-scoped `var` remain opaque world requests. All forms still move
      only where the checked schedule keeps their order
      ([control-flow move test](control_flow_move_test.mjs)); extend the
      concrete path where it proves a quiet unit can cross safely.
- [ ] **CoreJS lowering gaps.** Counts from `corejs --lowering-census`,
      unverified against this CLI:
  - 55 + 20: async functions and other units containing `import()`. The
    operations graph route now pins these as opaque units; the census still
    counts them.
  - 18: `unsupported global`. Mostly feature probes of possibly-absent host
    hooks (`__REACT_DEVTOOLS_GLOBAL_HOOK__`, `__MOBX_DEVTOOLS_GLOBAL_HOOK__`,
    `__THREE_DEVTOOLS__`, `__SENTRY_DEBUG__`, `MozWebSocket`,
    `regeneratorRuntime`); sketch: a host-profile class for "unknown global,
    may be absent" reads. Also bundler helper names (`getDefaultExportFromCjs`,
    `_mergeNamespaces`, `pdf$2`) resolving as globals — first check for a
    scope-analysis bug.
  - 2 array holes, 1 unsupported
    literal, 1 non-direct `super` call shape.
- [ ] **Scale.** Each move relinks and rechecks the whole graph, and
      publication reparses the changed modules. Fine at 1,373 units (22 moves,
      2.7 s). A real log has thousands of moves over ~47k units, so per-move
      cost must not be O(graph). Measure a synthetic graph of that size; then
      decide between incremental checking and
      [transition certificates](README.md#certificates-for-expensive-transitions).

  Later perf work postdates this profile; re-profile before
  acting on its shares. Profile at devel `067ba2eaac`, 2026-12-04, on `wyrm2` (32 cores, shared
  with other jobs, so wall times vary ±20%). Tana: one trivial move
  (`[{"source":"index-DI2GynTv.js","target":"zz_probe_worker.mjs","units":[0]}]`)
  on the entry graph (6.6 MB entry; the 9.7 MB vendor chunk is now an opaque
  stand-in by default, #21182). It runs `operations ENTRY.js OPS.json OUT` on a
  copy of the snapshot's chunks. Excalidraw's historical 61-owner pilot is
  retained as a timing measurement. Times come from `/usr/bin/time`, phases from `perf record` and Node
  `--cpu-prof`.

  - Tana accepted move: 29–44 s wall, 1.15 GB peak RSS. Up to 17 s of that
    was kernel time. The Lean runtime's mimalloc requests transparent huge
    pages, so on this fragmented host each fault stalled in direct
    compaction. #21948 sets `MIMALLOC_ALLOW_THP=0` in the launcher, which
    brings it to 3–7 s of system time. With THP off, the phases of a 36.5 s
    run are:
    - 14%: Node parses the entry and writes 80 MB of annotated ESTree.
    - 9%: Lean reads and decodes it.
    - 7%: waiting for Node's vendor stand-in summary.
    - 22%: linking and checking both layouts.
    - 4%: emitting and encoding the output manifest.
    - 6%: Node prints the output.
    - 23%: Node `--check-output`. Of its 10 s of CPU, reparsing and
      annotating take 3.1 s, `comparableAst` 2.2 s (1.1 s of it rescanning
      nested callables in `rewrittenSpecifiers`), `writeJson` 1.4 s and GC
      1.8 s.
    - 15%: Lean reads the readback, relowers it, compares and exits.
  - The JSON transport is no longer a bottleneck. Don't retry these
    measurements. With THP off, Lean's `Json.parse` of the 80 MB entry
    ESTree takes ~1.0 s of user time. Dropping every `false` and `null`
    field with `jq` (80→68 MB), and also shortening node type names
    (→55 MB), saves at most 0.15 s. Compression cannot help: reading the
    files takes ~14 ms (`strace -c`). The model reads every field the dumper
    writes (`test_estree_round_trip`), so there are no unread fields to
    trim. The 2026-11-30 30% `Json.parse` share was mostly fault stalls in
    the kernel.
  - Excalidraw: 61 owner moves in one `--keep-going` run, 64.5 s here, 95 s
    in #21945's run: ~1–1.3 s per check, accepted or refused. Each check
    relinks the unchanged original graph again. Linking it once saves ~5%
    (64.5 → 61.1 s). The self time goes to recomputed name lists:
    `Stmt.varNames`, `varNamesOf`, `lexDecls`, list reversal and
    `frameIndex` (`Module.scope` rebuilds a hash map per resolved import),
    ~45% together.

  The remaining cost is proportional to the graph, not the move; see "Lower
  only what a move needs".
  Checking a whole placement as one [batch](README.md#batches) saves the
  per-move checks only: 9 accepted owners of the Excalidraw pilot check in
  17.6 s as a batch against 18.9 s one at a time.

- [ ] **Setup-time initializers in full-spec owners.** Owners claiming
      setup-time calls (`__toESM`, `__commonJS`, `__publicField`,
      `new WeakMap`, host reads) hit `may throw ahead`:
      [setup-time initializers](plans/setup_time_initializers.md).
      [Fixed data properties](../EsmSplit/CoreJS/RecordInitializer.lean) compose
      literal values and zero-argument collection constructors under
      `ecmascript`. Iterable arguments, including `[]`, require
      additional evidence for the constructor's adder and iterator reads.

- [ ] **Classic-script chunks.** Worker-style chunks are IIFE scripts (one
      unit, no exports); e.g. the PDF worker's URL is built with
      `new URL("/static/…", import.meta.url)`. Decide: out of scope, or a
      separate script-input mode.
- [ ] **Worker → original-module edges for non-public bindings.** The
      graph route admits import cycles; the linked schedule check refuses a
      read a cycle would run before its initialization
      ([fixtures](fixtures/import_cycles/)). A peeled block that reads a
      binding still in the entry needs a new glue export there, and every
      original module must keep its exact public names, so the move is
      refused (`entry exports … extra`). In the probed entry every forward
      reference is such an edge
      ([measurements](debug/production_app_inventory/README.md#why-blocks-cycle)):
      1,109 to function declarations, 244 to other bindings read inside
      function bodies. The peel script pulls the forward-referenced
      functions into the earlier block; the lazy references leave 4,434 of
      9,708 source boundaries usable, and one gap of 4,313 units stops the
      peel at ~4% of the entry. Next steps:
  - The [facade pattern](README.md#existing-esm-graphs) on the entry gets
    no further ([measurements](debug/production_app_inventory/README.md#facade-pattern)):
    - The facade body cannot reach past the first units pinned for
      `import()`, because later units would run ahead of them.
    - It cannot reach past the early lazy read of a late namespace object
      either, because the entry would need a new export.
    - Back edges into units still pinned for `import.meta` or computed
      `import()` need entry exports.
    - Ordering moved blocks that read each other lazily is solved by
      declared import lists ([import order](README.md#import-order)).
  - Only if that leaves a gap: fresh-name glue exports on an original
    module, opt-in, when nothing in the graph observes its namespace
    (`import *`, literal `import()`), under a premise that nothing outside
    the graph enumerates or star-exports it. On hold.

- [ ] **Lower only what a move needs.** Every run lowers the whole static
      graph, so a refusal anywhere refuses every chunk that reaches it, and
      even a refusal costs ~31 s. Decide what the proof needs from modules
      the move does not touch.
- [ ] **Uninformative whole-plan refusals.** One import-free chunk refuses
      every move with `plan failed the placement, linkage or scope checks`,
      naming no unit; same path as the simple-const cycle item.
- [ ] **Direct `eval`.** One bundled library in a lazy chunk; refused by
      design. Decide whether its module stays whole.
- [ ] **Name the cycle on the simple-const path.** Sources made only of
      simple consts with inline exports take a separate check, which still
      reports a generic placement failure for a move that creates an import
      cycle (`export const a = 1; export const b = a;`, moving `b`).

- [ ] **Import cycles: open questions** ([import cycles](../docs/import_cycles.md)).
  - Derived import lists show only in the verdict (each move's `importOrder`, the batch `imports`). If review needs them: a verdict field `derivedImports`, or a tool writing them into YAML (deferred by the owner).
  - Excalidraw icon startup requires the original main chunk to request an editor continuation before the editor chunk. The resolved-input path accepts `chunk_imports` and chunk-qualified module targets for this order.
  - Splitting resolver `--spec-gaps-out` `later` rows into lazy/eager would add analysis to the resolver; the Lean refusal explanation covers it today.
  - Firefox and Safari module-depth limits are unmeasured ([import depth](README.md#import-depth)).
  - Tana's eager cycle `features/ai/conversation/generationcommands` ↔ `app/commands/rewrite/runrewrite` is spec work (merge the owners or move the init-time read), not a checker change.
- [ ] **Envelope check cost.** One reachability DFS per refused pivot plus a
      full `accessOk` scan (`KeptPivot.lean`). Cache the edge index per schedule
      if profiling shows it.

## Write and maintain operation logs at scale

The [stock CLI](README.md#moves-from-authored-selector-ownership) resolves authored YAML directly with `--spec-config` and `--modules-root`.

- [ ] Express finer placement intent in the authored spec if needed. Today the CLI derives one batched move per owner. Multiple moves per owner and moves between workers remain open.
- [ ] **More operation kinds.** Readable output needs more than moves:
      rename or merge modules. Binding renames:
      [what they still refuse](plans/binding_identities.md).

## Cross-chunk and deployment coverage

Unmet items carried over from the retired ordered-plan construction roadmap. Exchanges, closures, static graphs, import cycles and in-graph lazy factories are already covered above and in the [README](README.md).

- [ ] **Lazy chunk factory across requests.** Extract a factory body that a lazy chunk requests through the original loader and cache. Check startup, first request and repeated requests: first-use effects and shared result identity. `fixtures/lazy_factory` covers a factory table within one initialization run only.
- [ ] **External consumers.** Specify the client observations and runtime assumptions that connect the checked graph to deployed files ([import guarantees](../docs/import_guarantees.md)).
