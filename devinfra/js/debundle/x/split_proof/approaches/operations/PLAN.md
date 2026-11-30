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
plus 10 MB vendor chunk, `browser-page` host profile. No move was accepted on
any chunk that matters. Each blocker below gets a minimal public fixture (no
private source) before the fix, per
[bug reproductions](../../../../docs/bug_reproductions.md).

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

- [ ] **Movable functions with opaque bodies.** A function declaration whose
      body does not lower to concrete CoreJS stays put (`closure_test`:
      "continue to refuse moving a function with a deferred body"). 1 in the
      leaf; expect many in app code (async, generator, destructuring
      parameters). Sketch: reuse the retained-function capture check, as moved
      arrows already do.
- [ ] **Isolated UTF-16 surrogates in string literals.** 2 in the leaf (regex
      source like `"[\uD800-\uDBFF]"`), refusing the whole module. Needs
      UTF-16 code-unit strings or an escape-preserving opaque literal.
- [ ] **Classes outside the allocation-only definition.** Allocation-only
      class declarations move; with the other blockers stubbed, all 21 in
      the leaf move and the leaf peels completely. Still refused: static
      blocks, static initializers that call code, computed or private keys
      (`unsupported class at unit N`). A method that uses `super.x` refuses
      the whole module, which fails with
      `closure unit requires source-module or method context`.
      Sketch: in schedule order the exact linked-schedule check
      already covers effectful definitions, so the gate could admit them;
      `super` property access needs a concrete lowering or method context
      for opaque bodies.

### Larger items

- [ ] **Dynamic `import()` and `import.meta` anywhere in the graph refuse the
      whole graph.** Hits the entry, the vendor chunk, and 71/84 chunks
      transitively. Specifiers: 84/85 `import()` calls take a relative string
      literal naming a sibling chunk, mostly inside Vite's preload helper
      (`bt(() => import("./x.js"), __vite__mapDeps([…]))`). The one computed
      `import(t)` is a vendored SDK's `const load = (t) => import(t)`, called
      only with `"node:fs"`/`"node:crypto"` behind a `typeof globalThis.Deno`
      check, so dead in a browser. Non-literal `import.meta` uses are
      `new URL("/static/x.js", import.meta.url)` (absolute path, base
      irrelevant) and `new URL(path, import.meta.url)` with a runtime path in a
      wasm loader. Sketch: keep units with `import()`/`import.meta` in their
      original module (location-sensitive, like the existing original-location
      refusal), model `import()` as an
      async host effect outside the synchronous linked schedule, and add
      literal-specifier lazy targets to the closed world so their imports of
      split modules are checked as public live bindings. Open: does lazily
      loaded code's evaluation order relative to moved initializers need more
      than "graph evaluation completed first"? A computed specifier stays
      opaque and retained; refuse only if its target could be a split module.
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
- [ ] **CoreJS lowering gaps.** Counts from `corejs --lowering-census`. The
      surrogate case is confirmed to refuse an operations move; the others are
      unverified against this CLI:
  - 55: `cannot retain async function definition`, reason
    `syntax requires lexical or module context` — async functions containing
    `import()`; folds into the dynamic-import item.
  - 20: `unsupported linked expression ImportExpression` — same.
  - 18: `unsupported global`. Mostly feature probes of possibly-absent host
    hooks (`__REACT_DEVTOOLS_GLOBAL_HOOK__`, `__MOBX_DEVTOOLS_GLOBAL_HOOK__`,
    `__THREE_DEVTOOLS__`, `__SENTRY_DEBUG__`, `MozWebSocket`,
    `regeneratorRuntime`); sketch: a host-profile class for "unknown global,
    may be absent" reads. Also bundler helper names (`getDefaultExportFromCjs`,
    `_mergeNamespaces`, `pdf$2`) resolving as globals — first check for a
    scope-analysis bug.
  - 2: isolated UTF-16 surrogates; see the basic features list.
  - 2 array holes, 2 non-static object pattern properties, 1 unsupported
    literal, 1 non-direct `super` call shape.
- [ ] **Scale.** Each move relinks and rechecks the whole graph, and
      publication reparses the full tree. Fine at 1,373 units (22 moves,
      2.7 s). A real log has thousands of moves over ~47k units, so per-move
      cost must not be O(graph). Measure a synthetic graph of that size; then
      decide between incremental checking and
      [transition certificates](README.md#certificates-for-expensive-transitions).
- [ ] **Classic-script chunks.** Worker-style chunks are IIFE scripts (one
      unit, no exports); e.g. the PDF worker's URL is built with
      `new URL("/static/…", import.meta.url)`. Decide: out of scope, or a
      separate script-input mode.
