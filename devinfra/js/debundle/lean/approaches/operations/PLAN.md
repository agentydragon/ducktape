# Next operations CLI milestones

Use a checked-in JavaScript input, operation log and Node consumer for each new runtime behavior. The pinned [Retrier integration test](../../integration/library_splits/retrier/README.md) checks a real package consumer. Retrier has one upstream implementation file. For multi-file packages, use the [public placement ladder](../../integration/library_splits/COMPLEXITY_LADDER.md) to assess how closely the split recovers the upstream grouping of definitions.

## Deployment-level evidence

Goal from the [contract](../../SPEC.md#target), not met yet: evidence that ties a split to the deployment, not just to equal initialization runs. Evidence (supplied by the caller or derived by the CLI) should describe:

- **The input graph.** Identify the captured chunk bytes and their URLs, the public entries, and the resolution inputs that affect them, such as an import map or the bundle loader's module table. A statement ordinal is local to a particular chunk. The verifier must resolve an evidence reference against that exact input.
- **The realization of the spec.** Account for the source units in each proposed output module, any binding renames, and the ordered import and export glue. An author should be able to cite a contiguous run of unchanged statements once. The verifier still accounts for every statement and checks references that cross into or out of the run.
- **The evidence for each changed boundary.** For a moved function, identify the bindings it captures. For an exchange of initializers, supply what the checker needs to prove their reads, writes, and abrupt outcomes permit the exchange. The checker derives the actual linked schedule from the proposed modules and verifies all the evidence together. Two individually valid extractions can introduce a cycle that reads an uninitialized binding when combined.

The certificate can name the relevant source facts and the reusable rule to apply. The verifier checks the rule’s premises against the graph. This lets many extractions share one Lean proof.

For example, suppose a main chunk registers a factory that calls `makeStore()`, and a lazy settings chunk first requests it when the user opens Settings. Extracting the factory body into a named function in `settings/store.js` could leave the original loader in charge of calling and caching it. The certificate would identify the registration, the captured bindings, and the call and cache used by subsequent requests. The check must establish that initialization still happens on the first request and that later callers still share the result. Moving `makeStore()` to the top level of a statically imported module would run it during startup and needs to be rejected when that timing is observable.

## Apply the same proof across an existing ESM graph

The whole-graph checker now proves each initializer exchange in its linked
prefix. The [graph fixture](fixtures/graph_exchange/) exercises both entry shapes.
[Graph constructor and checker](../../EsmSplit/Approaches/Operations/Graph.lean)

- [x] Use the composed exchange checker on the linked schedule of the entire
      graph. Keep checking captured cells, every original module's public live
      bindings, and the reread output. Exercise the same safe reorder through both
      CLI input shapes. Refuse a graph where the proposed order reverses startup
      effects across modules.

## Reach production-scale application bundles

Goal: the operations CLI splits large private Vite-built web apps. Each blocker
below gets a minimal public fixture (no private source) before the fix, per
[bug reproductions](../../../docs/bug_reproductions.md).

[Production app inventory](debug/production_app_inventory/README.md):
84 chunks / ~47k units. At devel `ba1432d497`, 79/84 chunks accept a trivial
move and the entry graph needs no stubs. The entry peels front to back
completely: all 9,707 executable units into 45 workers in one accepted run
(337 s, 1.2 GiB), or 48 unmerged blocks (381 s). This depends on #21207
(open), and on #21210 (open) or merging the last four blocks. Trajectory
(420 → 9,707 units) in the report.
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
      in [`Eval.lean`](../../EsmSplit/CoreJS/Eval.lean) runs a prefix, one
      superclass call (possibly chosen by a terminal if/else) and the
      continuation. Still refused: a second `super()` (a ReferenceError
      after constructing the parent again), `super()` in loops or mid-branch,
      `super.x` and `return` before the call. Sketch: `super(...)` as an
      expression with a per-call receiver binding state in `Eval`.
- [ ] **More of the intrinsic `Symbol`.** Well-known members and
      `Symbol.for`/`keyFor` are modeled
      ([CoreJS well-known symbols](../../model/README.md)). Across the
      probed app's 96 chunks, `Symbol.for` appears 139 times (130 calls,
      mostly React-style `const x = Symbol.for("…")`) and `Symbol(` 152 times.
      Single `const` call initializers still decode as opaque units
      (`opaqueConstInitializer`), so those registrations reach the model
      only inside functions or as `var`/`let`. `.description` and
      non-literal `Symbol(desc)` are not modeled.

### Larger items

- [ ] **Units using dynamic `import()` or `import.meta` cannot move.** They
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
  - `import.meta`: `new URL("/static/x.js", import.meta.url)` (absolute path,
    base irrelevant) in the entry, `new URL(path, import.meta.url)` with a
    runtime path in a wasm loader.

  What the model already has:
  - Ordered-plan path: `FromESTree.needsOpaqueContext` admits `import()` and
    `import.meta` in opaque units when `moduleLocationChecked`;
    [`ModuleLocation.lean`](../../EsmSplit/CoreJS/ModuleLocation.lean) checks
    location-dependent inputs against per-deployment URL/source snapshots;
    [`DynamicImports.lean`](../../EsmSplit/CoreJS/DynamicImports.lean) and
    [`LinkedDeployment.lean`](../../EsmSplit/CoreJS/LinkedDeployment.lean)
    hand the opaque world the module records a dynamic target can reach. Its
    stated gap: matching URL and source does not establish matching module
    records, initialization, namespace values or promise reactions.
  - Promises: objects carry `PromiseSlot` (pending/fulfilled/rejected);
    `Promise.prototype.then`/`catch`/`finally` are host members only
    ("cannot run until the Promise jobs are modeled").
  - Jobs: [`Turn.lean`](../../x/corejs_research/CoreJSResearch/Turn.lean) has a FIFO `Job`
    queue (promise, env, body), used only by
    [`PrimitiveAwait`](../../x/corejs_research/CoreJSResearch/PrimitiveAwait.lean) and not
    wired into module evaluation. Async functions run their synchronous
    prefix and return a pending Promise (`AsyncPrefix`).

  Literal relative `import()` is a world request (`Prim.dynamicImport`)
  returning a pending Promise. Units whose only location use is such a request
  move, with rewritten specifiers. Units reading `import.meta` or calling computed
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
         `DynamicImports` gap above.

  Premises that stay outside the proof: the deployment serves the same bytes
  at the same URLs (snapshot-checked, as `ModuleLocation` does), the world
  controls fetch timing and failure on both sides, and the model's fidelity
  to browser module loading.

- [ ] **A unit that fails to lower refuses every move from its module.**
      Every lowered top-level unit, concrete or opaque, stays in place when
      unmoved. Most declarations lower only concretely, so one that fails,
      e.g. on an optional call or a BigInt literal, refuses with
      `statement N: <reason>`. Sketch: fall back to an opaque declaring unit
      (`OpaqueInput.unit`), as non-declaration statements do. Direct `eval`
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
      local class or of `Error`, `[Symbol.iterator]` keys) are not yet
      exercised on this path. A class with private names allocates their
      tables in a call, so it never crosses an effect. Sketch: frame only the read cells, not whole
      regions, which needs an evaluator lemma that initialized `const` cells
      are never written.
- [ ] **Initializers outside the proven fragment cannot run ahead.** Classes
      whose static field initializers read a binding, classes with a field
      named `prototype`, `var` declarations of such initializers, and
      declarations that read their own binding are refused when they would
      cross a unit (`may not complete ahead of crossed units`). Sketch for static
      reads: carry `Initialized` into the class's scope frame.
- [ ] **Top-level control flow never runs ahead of a unit it follows.** An
      `if`, block, `try` or loop lowers as one world request, which may
      throw, so it moves only where its order is kept
      ([control-flow move test](control_flow_move_test.mjs)). Sketch: lower
      it concretely first, as `switch` does, so that one proven quiet can
      cross.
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

  Profile at devel `067ba2eaac`, 2026-12-04, on `wyrm2` (32 cores, shared
  with other jobs, so wall times vary ±20%). Tana: one trivial move
  (`[{"source":"index-DI2GynTv.js","target":"zz_probe_worker.mjs","units":[0]}]`)
  on the entry graph (6.6 MB entry; the 9.7 MB vendor chunk is now an opaque
  stand-in by default, #21182). It runs `operations ENTRY.js OPS.json OUT` on a
  copy of the snapshot's chunks. Excalidraw: `operations --keep-going
--placements spec_placements.json --chunk main=main.js --chunk
editor=chunk-PN7KOLDJ.js bundle/main.js OUT`, which is the pilot's single
  run. Times come from `/usr/bin/time`, phases from `perf record` and Node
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

- [ ] **Smoke-subset parity with the ordered-plan route.** The 46-owner
      Excalidraw smoke subset (`operations_resolved_selected`) was once
      accepted whole by `lowersplit` ([deployment replay](../../integration/excalidraw/joint.md)).
      Without a host profile, the operations route accepts 29 owners (120
      units), as a batch or one at a time; the batch is refused at the same
      roots, so the gap is not an artifact of sequential checking. These
      counts predate `--host-profile` (#21986):
  - `constants`: with `--host-profile standard-globals` and #22059, the linked
    pivot check refuses it at a region exposure of unit 2097
    ([stable member reads](plans/stable_member_reads.md)).
  - Full-spec owners claiming setup-time calls (`__toESM`, `__commonJS`,
    `__publicField`, `new WeakMap`, host reads) hit `may throw ahead`:
    [setup-time initializers](plans/setup_time_initializers.md).
  - `utils` and the math owners: unit 2211 has access to the moved region
    of unit 2216. Recording pivots as `pivotHints` does for ordered plans
    did not change it.
  - The replay's guarantee was normal completion under the `browser-page`,
    native metadata, `Math.PI` and empty import-map premises; this route
    proves `Preserves` (normal completion and uncaught exceptions) under
    `unreplaced-Math` (only the global binding `Math`) alone with `--host-profile standard-globals`, otherwise with no
    host premise.
  - Next: rerun `operations_resolved_selected` with the host profile
    (`--test_arg=--host-profile --test_arg=standard-globals`), then recheck what
    remains of the moved-region refusals.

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
    - Peeling `main.mjs` in source order turns a back edge into an import of
      a later block, and ESM then evaluates that block first. Pull the
      hoisted targets forward (forward blocks), or route back edges through
      the facade, which needs re-exports.
    - Back edges into the pinned units still need entry exports until
      dynamic-import step 3.
  - Only if that leaves a gap: fresh-name glue exports on an original
    module, opt-in, when nothing in the graph observes its namespace
    (`import *`, literal `import()`), under a premise that nothing outside
    the graph enumerates or star-exports it. On hold.

- [ ] **Template-object provider ordering.** `LinkedInput.installTemplates`
      links a synthetic provider (one `const` per live tagged-template site)
      into every module that reads a site. When a move takes all of a
      module's sites out, the provider evaluates in a different position
      relative to that module's other imports, and the move is refused
      (`cannot exchange units … may throw ahead`, against an imported
      module's unit). Repro: `entry.mjs` imports `tag` from `vendor.js` and
      declares ``function early() { return tag`a${1}b`; }`` and a second such
      function; moving both refuses, moving one is accepted. This stops the
      probed entry's peel at 90.5%
      ([measurements](debug/production_app_inventory/README.md#peel-with-origin-relative-importmetaurl-21199)).
      JavaScript allocates template objects lazily at the site. Fix: #21207
      (provider always first, this repro as its fixture; open). With it the
      peel reaches 98.7%.
- [ ] **Moves prune the source module's imports of earlier workers.** When a
      move takes away the last unit that reads an earlier worker, the planner
      drops the source module's import of that worker. The worker then runs
      when a later module imports it, after workers the source still imports
      directly, and the move is refused (`cannot exchange units …`). On the
      probed entry, moving block 46 reorders blocks 44 and 45; merging the
      last four blocks avoids it and the whole entry peels. Fix: #21210 (open)
      keeps an importer's earlier requests; with it all 48 blocks are
      accepted unmerged.
- [ ] **Name the modules in exchange refusals.** The refusal
      `cannot exchange units A and B` reported only linked unit ids,
      including synthetic ones (template
      objects take ids above the input). Fix: #21208 (open) adds each unit's
      module and schedule positions and the module evaluation order.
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

- [ ] **Inert window units in the pivot envelope.** From the landed
      unreachable-observer check ([`KeptPivot.lean`](../../EsmSplit/CoreJS/KeptPivot.lean)) (#22148):
      inert window units (function declarations) still put their region in the
      envelope's `K`, so their hoisted functions must not reach the pivot's
      region even if no window unit calls them. Frame inert units with their own
      `G` if Excalidraw needs it.
- [ ] **Envelope check cost.** One reachability DFS per refused pivot plus a
      full `accessOk` scan (`KeptPivot.lean`). Cache the edge index per schedule
      if profiling shows it.

## Write and maintain operation logs at scale

Nobody hand-writes moves for ~47k units, and a log keyed by unit ordinals
breaks on the next upstream build. The Rust debundler solved the second
problem with a forward-compatible selector language
([selectors](../../../docs/selectors.md),
[resolution](../../../docs/selector_resolution.md)); this approach needs
something of that kind, not necessarily that code or syntax.

- [ ] **Forward-compatible selectors in operation logs.** Resolution stays in
      the Rust resolver as a separate front end; `operations --placements`
      converts its ownership export into one batched move per owner
      ([README](README.md#moves-from-resolved-selector-ownership)). It checks
      the source digest and unit census, and renames moved `members`
      ([README](README.md#renaming-moved-members)).
      Remaining:
  - A strict mode that requires exactly one match per selector and reports
    which selectors stop matching on a new snapshot. The resolver solves all
    selectors jointly today.
  - Cut the resolver's dependency on `:analysis`, so resolution does not pay
    for the Rust dependency analysis.
  - Owner-level moves only: no finer intent (several moves per owner, moves
    between workers) reaches the log from a spec.
- [ ] **Unit identity across parsers.** The resolver (SWC) and the CLI (Acorn)
      agree on unit counts and on the bindings named in `members`; anonymous
      units are matched by ordinal only. Sketch: export each unit's source span
      and have the CLI check that each span is exactly one of its units.
- [ ] **More operation kinds.** Readable output needs more than moves:
      rename or merge modules. Binding renames of functions and classes
      wait on [the presentation in CoreJS](plans/binding_identities.md).

## Cross-chunk and deployment coverage

Unmet items carried over from the retired ordered-plan construction roadmap. Exchanges, closures, static graphs, import cycles and in-graph lazy factories are already covered above and in the [README](README.md).

- [ ] **Lazy chunk factory across requests.** Extract a factory body that a lazy chunk requests through the original loader and cache. Check startup, first request and repeated requests: first-use effects and shared result identity. `fixtures/lazy_factory` covers a factory table within one initialization run only.
- [ ] **External consumers.** Specify the client observations and runtime assumptions that connect the checked graph to deployed files ([import guarantees](../../docs/import_guarantees.md)).
