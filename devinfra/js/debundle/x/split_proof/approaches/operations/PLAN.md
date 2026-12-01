# Next operations CLI milestones

Use a checked-in JavaScript input, operation log and Node consumer for each new runtime behavior. The pinned [Retrier integration test](../../integration/library_splits/retrier/README.md) checks a real package consumer. Retrier has one upstream implementation file. For multi-file packages, use the [public placement ladder](../../integration/library_splits/COMPLEXITY_LADDER.md) to assess how closely the split recovers the upstream grouping of definitions.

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
[bug reproductions](../../../../docs/bug_reproductions.md).

[Production app inventory](debug/production_app_inventory/README.md),
2026-11-30, 84 chunks / ~47k units, at `eb16667a34` vs `cdf8302bfa`:
9/84 chunks accept a trivial move (was 8). The entry accepts after 2 stubbed
units (was ~400). With those 2 stubbed, 66/71 refused chunks accept (was 47).
First refusal now: `super.x` in opaque units (65 chunks via the vendor chunk).
A refusal costs 20–45 s; an accepted graph move 1–3 min at 2–3.4 GiB.
With #21114–#21121 and #21122, the entry's first 420 units peel front to back
in 5 blocks in one run; the next boundary is blocked by a lazy forward
reference (see "Import cycles whose cross edges are hoisted functions or lazy
reads").
An earlier counterfactual peel of a 1,373-unit import-free leaf split it into
22 modules in one 2.7 s run; refusing to reorder its ~1,000 registration
calls into one shared table is correct, not a gap.

Handling ideas below are untested sketches, not decisions.

### Basic features, in priority order

- [ ] **Tagged template text with an isolated UTF-16 surrogate.** Such
      cooked or raw text refuses the whole module
      (`tagged template contains an isolated UTF-16 surrogate`).
- [ ] **`super.x` in units that lower opaquely.** 6 units: expression
      statement wrappers, a class pinned for its `import()` (see dynamic-import
      step 2), and 3 worker scripts (see classic scripts). #21055 admitted
      `super` on the concrete path only.
- [ ] **`super` in a private method or accessor refuses its module**
      (`unsupported super in private method or accessor`). The lowering
      creates the function in a computed key or static block, without the
      home object (the prototype, or the class for a static element) that
      `makeClassMethod` gives a public method. Not yet counted in the probed
      app.
- [ ] **More of the intrinsic `Symbol`.** Well-known members are modeled
      ([CoreJS well-known symbols](../../model/README.md)). Across the
      probed app's 96 chunks, `Symbol.for` appears 139 times (130 calls,
      mostly React-style `const x = Symbol.for("…")`) and `Symbol(` 152 times.
      `Symbol.for` consts decode as opaque initializers today, so a realm
      registry (`Symbol.for`/`keyFor`) would pay off only for the move gate.
      `.description` and non-literal `Symbol(desc)` are not modeled.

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
  - Jobs: [`Turn.lean`](../../EsmSplit/CoreJS/Turn.lean) has a FIFO `Job`
    queue (promise, env, body), used only by
    [`PrimitiveAwait`](../../EsmSplit/CoreJS/PrimitiveAwait.lean) and not
    wired into module evaluation. Async functions run their synchronous
    prefix and return a pending Promise (`AsyncPrefix`).

  Today the graph route pins units that use them
  ([README](README.md#dynamic-imports-and-importmeta)). Steps:

  2. [ ] **Concrete request.** Lower `import(literal)` to a host request
         carrying the resolved URL (specifier against the importing module's
         URL) that returns a pending Promise, and `import.meta.url` to a
         per-module host value. Units containing it lower concretely instead
         of opaquely.
         Pinning is all-or-nothing today: one `import()` in a class method
         makes the whole class opaque, and the opaque route refuses `super`,
         so a 9 KB subclass in the entry refuses with
         `opaque unit requires source-module or method context`. A vendor
         subclass with `import()` in a method is now the first vendor
         refusal (`closure unit requires source-module or method context`),
         so it blocks every chunk that reaches the vendor chunk. An
         intermediate step lowers such units concretely with only the
         `import()` expression opaque.
  3. [ ] **Move units containing literal `import()`.** Rewrite the specifier
         for the new location; with resolved URLs in the model the rewrite is
         part of the proof. `import.meta.url` readers stay pinned.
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
- [ ] **Trusted base: the no-throw gate for pivots that read nothing
      foreign.** The pivot proof relates normal completions only, so it does
      not show that a moved declaration cannot throw ahead of crossed
      effects. For a declaration that reads other units' bindings, Lean
      proves it (`checkedInit_noThrow` in
      [`LinkedPivotInit.lean`](../../EsmSplit/CoreJS/LinkedPivotInit.lean)):
      its initializer is primitives, binding reads, arrays and string-keyed
      object literals, and each read binding is initialized before it runs.
      The proof is checked per move but not yet part of the transition's
      stated guarantee, which stays `NormalEquivalent`; exporting it needs a
      guarantee that composes across transitions. Inert units and lexical
      declarations of ready initializers that read nothing are proven too
      (`quietAhead_noThrow` in
      [`QuietAhead.lean`](../../EsmSplit/CoreJS/QuietAhead.lean)).
      So are functions, regular expressions, literal arithmetic and local
      unary operators in such initializers, opaque statements that only
      make lexical closures, and classes with literal members and no static
      field (the parser refuses a static `prototype` member as the early
      SyntaxError it is). Classes with static fields and `var` declarations
      (including opaque `var` closures) still rely on the syntactic
      `throwingAdvance?` gate in `Hoisted.lean`. Static field keys must be
      tracked from `evalMembers` to `evalStaticInitializers`; a `var` write
      needs its own binding initialized at that point (it is at link; the
      pivot's region frame keeps it).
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
  - 2 array holes, 2 non-static object pattern properties, 1 unsupported
    literal, 1 non-direct `super` call shape.
- [ ] **Scale.** Each move relinks and rechecks the whole graph, and
      publication reparses the full tree. Fine at 1,373 units (22 moves,
      2.7 s). A real log has thousands of moves over ~47k units, so per-move
      cost must not be O(graph). Measure a synthetic graph of that size; then
      decide between incremental checking and
      [transition certificates](README.md#certificates-for-expensive-transitions).
      One trivial move on the ~30k-unit entry graph (6.6 MB entry, 9.7 MB
      vendor), 2026-11-30, after #21124–#21127, #21136 and decoding each
      module as it is read: accepted ~54 s wall, 50 s user, 2.35 GB (was 88–128 s, 69–78 s user,
      3.3 GB); refused in the entry ~10 s, 0.9 GB (was 22–29 s, 1.75 GB).
      Accepted-run stack samples:
  - 26%: frontend children. Node parses the entry and vendor (~4 s, ~5 s),
    prints the moved modules (~2 s), and reparses them (~4 s).
  - 30%: `Json.parse` of ~180 MB of annotated ESTree. This is
    allocation-bound: a byte-level parser returning the same values was no
    faster. Options: leave out fields Lean never reads, or use a denser
    transport.
  - 18%: output decode, which relowers every module, the unchanged vendor
    included, one task per module. An unchanged module is lowered twice, by
    `decodeOperationsModule` on input and by `parseLinkedModuleWithOrdinals` on
    output. One decoder for both, or a lemma that they agree on the same
    nodes, would drop the second lowering.
  - 10%: input decode. 11%: linking and checking both layouts.

  The remaining cost is proportional to the graph, not the move; see "Lower
  only what a move needs".

- [ ] **Classic-script chunks.** Worker-style chunks are IIFE scripts (one
      unit, no exports); e.g. the PDF worker's URL is built with
      `new URL("/static/…", import.meta.url)`. Decide: out of scope, or a
      separate script-input mode.
- [ ] **Import cycles whose cross edges are hoisted functions or lazy
      reads.** The graph route refuses every import cycle (`checkGraph`), so
      a peeled block may read only earlier blocks and the original
      providers. In the probed entry every forward reference, i.e. every
      edge a front-to-back peel turns into a worker → entry import, is one
      of two kinds
      ([measurements](debug/production_app_inventory/README.md#why-blocks-cycle)):
  - 1,109 references to function declarations. ESM initializes these at
    instantiation, before any module in the cycle evaluates.
  - 244 references to other bindings, all inside function bodies, none at
    module top level. A live binding resolves when the function runs; with
    unit evaluation order preserved it reads the same cell in the same state
    as the original, TDZ included.

  Real ESM links exactly these cycles. Model feature: link and evaluate
  cyclic static graphs in ECMA-262 order (DFS instantiation, then
  evaluation), admit a cycle only when each cross edge is a function
  declaration or a read inside a function body, and prove the linked
  schedule and cells match the original. Today the peel script pulls the
  forward-referenced functions into the earlier block, and the 244 lazy
  references leave 4,434 of 9,708 source boundaries cycle-free; one spans
  4,313 units and stops the peel at ~4% of the entry. Without the feature,
  the alternative is to move that span as one block (dynamic-import step 3
  first: it holds 14 units pinned for `import()`).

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

## Write and maintain operation logs at scale

Nobody hand-writes moves for ~47k units, and a log keyed by unit ordinals
breaks on the next upstream build. The Rust debundler solved the second
problem with a forward-compatible selector language
([selectors](../../../../docs/selectors.md),
[resolution](../../../../docs/selector_resolution.md)); this approach needs
something of that kind, not necessarily that code or syntax.

- [ ] **Forward-compatible selectors in operation logs.** An operation names
      its units by structural selectors (shape, contained strings and
      properties, relations to other selected units), not by ordinals or
      minified names, so the same log applies to the next snapshot. Learn
      from which Rust anchors proved robust. Open: resolve in the operations
      CLI or in a separate front end. Either way resolution stays outside
      what soundness depends on: a wrong match yields a refused or unwanted
      move, never an unsound one. Require exactly one match per selector and
      report which selectors stop matching on a new snapshot; every operation
      is rechecked against the new input.
- [ ] **Unit identity across parsers.** If a front end resolves selectors
      with a different parser, address units by source span and have the CLI
      check that each span is exactly one of its units.
- [ ] **More operation kinds.** Readable output needs more than moves:
      rename a binding (alpha-equivalence plus public export names), rename
      or merge modules. The existing Rust spec for the probed app carries
      thousands of renames.
- [ ] **Whole placements.** A complete module assignment may check faster as
      one transition than as thousands of moves; decide after the scale
      measurement.
