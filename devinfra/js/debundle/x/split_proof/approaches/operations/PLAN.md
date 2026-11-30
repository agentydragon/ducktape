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

Goal: the operations CLI splits large private Vite-built web apps. Probe
2026-11-30 on one such app: 84 chunks, 46,725 top-level units, 7 MB entry chunk
plus 10 MB vendor chunk, `browser-page` host profile. Each blocker below gets a
minimal public fixture (no private source) before the fix, per
[bug reproductions](../../../../docs/bug_reproductions.md).

Inventory 2026-11-30 (all 84 chunks; stubbed results are counterfactual):

- Real input: 8/84 chunks accept a trivial move, all import-free. Every run
  lowers the whole static graph, not just the source chunk, so one vendor
  unit refuses all 62 chunks that reach the vendor chunk.
- With 15 lowering units and the tagged templates stubbed, 47 of the 71
  refused chunks accept. The entry accepts after ~4% of its units (402) are
  stubbed.
- A front-to-back peel of the entry then stops after its first block (see
  "Import cycles while peeling").
- Cost on the entry graph: a refusal takes a median 31 s at ~1.7 GiB, an
  accepted trivial move 116 s at ~3.1 GiB; a lazy chunk with the entry
  92–134 s at ~3.3 GiB; import-free chunks 1–4 s.

Evidence: trial moves on the app's chunks, plus a counterfactual peel of its
only import-free ES module leaf (a 1,373-unit vendored math typesetting
library): replace each refused unit with an inert placeholder and retry. With
those stubs the leaf peels front-to-back into 22 modules in one 2.7 s run
(explicit `importOrder` per move, learned from the refusal message).
Refusing to reorder its ~1,000 registration calls into one shared table is
correct, not a gap. For contrast, the separate `corejs --lowering-census` (not
this CLI's gates) refuses 101 units (0.2%) across all chunks.

Handling ideas below are untested sketches, not decisions.

### Basic features, in priority order

- [ ] **`new.target` in constructors.** Two `Error` subclasses in the vendor
      chunk (and one in a shared lazy dependency) read `new.target`, which
      closure lowering refuses
      (`closure unit requires source-module or method context`). Three units,
      but the first refusal for 62 chunks.
- [ ] **Ordinary declarations that are neither movable nor retained.** The
      dominant blocker: `summarizeUnit` refuses every move from a module
      containing one
      (`expected a supported declaration or retained statement`). ~1,060 units in 19 chunks, 386 in the entry. By
      initializer: `new C()` 398, objects/arrays that are not allocation-only
      186, `function` expressions 109, async arrows 91, destructuring 52,
      `let` with a non-primitive initializer ~61, template literals with
      expressions 24, sync arrows whose body lowers opaquely ~28. This is the
      whole-module refusal item below in practice: retain such a declaration
      as an opaque unit with its captures (as opaque `const` initializers
      already are), and widen what moves.
- [ ] **Tagged templates refuse the whole module.** Graph inputs refuse in
      `LinkedInput.decodeOperationsModule`, standalone inputs in
      [`Move.lean`](../../EsmSplit/Approaches/Operations/Move.lean)
      (`checked construction does not install template objects`), so 13
      such units block every move from the entry. Needs the per-site template object (frozen strings array with a
      frozen `raw` array, identity stable per call site) in the construction,
      or such units retained as opaque units.
- [ ] **`super.x` in units that lower opaquely.** 6 units: expression
      statement wrappers, a class pinned for its `import()` (see dynamic-import
      step 2), and 3 worker scripts (see classic scripts). #21055 admitted
      `super` on the concrete path only.
- [ ] **Object literals with `__proto__:` or accessors.** A `const` whose
      initializer is an object literal with a `__proto__:` entry (even
      `{ __proto__: null }`) or a getter/setter is refused as a unit
      (`expected a supported declaration or retained statement`), though
      CoreJS represents both.
- [ ] **Classes outside the allocation-only definition.** Allocation-only
      class declarations move; with the other blockers stubbed, all 21 in
      the leaf move and the leaf peels completely. Still refused: static
      blocks, static initializers that call code, computed or private keys
      (`unsupported class at unit N`). Classes with computed keys, including
      well-known symbols and static computed fields, now decode and stay in
      their module. Sketch: in schedule order the exact linked-schedule check
      already covers effectful definitions, so the gate could admit them.
      Allocation-only symbol keys (`[Symbol.iterator]`) read the `Symbol`
      binding, so admitting them needs that read to commute with the units the
      class crosses.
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
         `opaque unit requires source-module or method context`. An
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

- [ ] **One unsupported unit anywhere in the source module refuses every move
      from it.** `summarizeUnit` in
      [`Move.lean`](../../EsmSplit/Approaches/Operations/Move.lean) classifies
      all units, not just moved ones. Seen on an import-free chunk where moving
      unit 0 failed on unrelated unit 1004. Front-to-back peeling eventually
      moves every unit, so this matters less than it first looked. Sketch: an unsupported unmoved unit
      becomes a retained opaque unit with a conservative footprint (all cells,
      effects) that orders but doesn't block.
- [ ] **Allocation-only declarations that read other bindings cannot cross
      effects.** A declaration whose initializer reads no binding now runs
      ahead of effectful units
      ([effect exchange fixture](fixtures/effect_exchange/)). One that reads
      another statement's binding, such as an index object
      `{ categories: e, emojis: i }` over moved tables, is still refused
      (`unit N may throw ahead of units it follows in the source`). A read
      may throw in its TDZ, which would suppress the crossed effects: also
      prove the read cell initialized, e.g. its declarer is in the prefix.
      Sketch: generalize the pivot's read set `R` to foreign cells.
      `evaluatorFrames` requires `R` inside the pivot's region (`notRead`),
      because a crossed unit may allocate fresh cells anywhere outside it.
      Either prove that fresh cells never land in `R`, or protect each read
      cell's whole region with a second `evaluatorFrames` instance per region.
      The latter also needs every earlier unit isolated from that region,
      except its declarer, which needs a locality lemma.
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
      2.7 s); one trial move on the ~30k-unit entry graph already takes
      20–42 s and ~1.8 GB. A real log has thousands of moves over ~47k units, so per-move
      cost must not be O(graph). Measure a synthetic graph of that size; then
      decide between incremental checking and
      [transition certificates](README.md#certificates-for-expensive-transitions).
- [ ] **Classic-script chunks.** Worker-style chunks are IIFE scripts (one
      unit, no exports); e.g. the PDF worker's URL is built with
      `new URL("/static/…", import.meta.url)`. Decide: out of scope, or a
      separate script-input mode.
- [ ] **Import cycles while peeling.** In the counterfactual entry peel,
      every block after the first is refused as a cyclic static module
      request back into the entry. On a dependency-closed selection, block 2
      still needed an import from the entry although no static reference
      into it was found: investigate before assuming it is real.
- [ ] **Lower only what a move needs.** Every run lowers the whole static
      graph, so a refusal anywhere refuses every chunk that reaches it, and
      even a refusal costs ~31 s. Decide what the proof needs from modules
      the move does not touch.
- [ ] **Uninformative whole-plan refusals.** One import-free chunk refuses
      every move with `plan failed the placement, linkage or scope checks`,
      naming no unit; same path as the simple-const cycle item.
- [ ] **Direct `eval`.** One bundled library in a lazy chunk; refused by
      design. Decide whether its module stays whole.
- [ ] **First real peel of the entry chunk.** Once a trivial move on the
      entry graph is accepted, peel the entry front to back as was done on the
      leaf, stubbing each refusal, and let the result set the next feature
      batch.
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
