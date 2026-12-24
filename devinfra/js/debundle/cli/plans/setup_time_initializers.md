# Setup-time initializers that "may throw ahead"

The debundle CLI can refuse a move with `unit N may throw ahead of units it follows in the source`.
The [proven function facts plan](proven_function_facts.md) now owns G (React factories), B, C and the front end of F.
Use it for implementation status. The measurements and proposal letters below record the original trials.

Paths relative to `devinfra/js/debundle/`.

## Status (parked 2026-12-05)

The owner approved the setup-time design. The exceptions and open questions are recorded below.

Pivot checks already take host promises; `ecmascript` already covers `Math.PI`, `Symbol.for` and no-argument `new WeakMap/Map/Set/WeakSet()`; the evaluator already has a `violated` outcome and a `World.sealed` write guard that no promise sets yet; `const` call/member initializers already lower concretely.

**Proposed sequence at the time**

1. (2) second layer: declarable `unmodified-{Object,Function,Array}-prototype` promises plus bundle `unmodified-builtin-prototypes` (separate from `ecmascript`), each setting `World.sealed`; syntactic refusal of visible bundle writes to a built-in prototype while declared; fixtures (no promise; visible write). Known gap: a write replacing a host-valued prototype member (`Object.prototype.toString = 1`) ends `unknown` before the guard.
2. C on (2): TS enum IIFEs, `new LocalClass()`, side-effect-free bundle calls, closed IIFEs, `var`-record field reads (Tana `infra/config/env` + 5 readers), `Object.defineProperty` alias read. Callee shape for later reuse by vendor summaries: inline `.func` or a cell holding a known closure.
3. E on (2): `__publicField` fresh-key branch (`key in C`, then `C[k] = v`); `boundsCache` chain (getElementBounds, scroll, collision, sizeHelpers, resizeElements, snapping, linearElementEditor).
4. D2 (approved): `new Set/Map([…])`, needs array-iteration and `add`/`set` facts under `ecmascript`.
5. H (approved): `String.prototype` purity (`toLocaleUpperCase`, `DUMMY_TEXT`) under `ecmascript`; `navigator`/`devicePixelRatio` in a separate browser-host bundle.

**Decisions and open questions at the time**

- F (cached `__toESM`, Card/PickerHeading/HotkeyLabel/ExcalidrawLogo and every React component owner) and G (React factories): not approved. Proving them from bundle code instead of promising: G ~1,500–2,500 lines on top of B and C (needs a fact table on React's exports object); F needs a stable `Object` binding and property facts plus the same function facts, ~2,000–3,000 lines on top of B.
- B (pinned esbuild runtime exports): deferred; unblocks 1 owner (es6-promise-pool). Kept as infrastructure for G; `vendor-proofs-design`'s "lowered stand-in exports" would subsume it.
- `utils` / `scene/Scene`: decided, stays in the chunk for now. Their blocker is a first call of a vendor require thunk (`ns=ra(i1())`, `is=ra(t1())`), which reorders the vendor body if moved; the modeling of that is imperfect.
- Not planned: `new Random(Date.now())`, `Y(...)` registrations (shared-array order), DOM construction.

## Diagnosing the refusal

When the exact check fails and initializer swaps are allowed,
[`throwingAdvance?`](../../checker/Checker/Schedule.lean) looks for a possible pivot.
The advancing unit can qualify itself, or the checker can consider moving
each crossed unit in the reverse direction. [`runsAhead`](../../EsmSplit/CoreJS/RunAhead.lean)
defines which units qualify. Passing this filter still leaves the proof obligations below.

- Original proof (retired): `checkLinkedSchedules` → `checkRuns` → `checkMove`. A pivot needs `PivotLocal` (writes only region `id + 1`: `localPivotOk`, `checkedLocal?`) plus completion (`rowQuiet`, `checkedInit_noThrow`, `pureDecl_noThrow`, `completionChecked_sound`). `Expr.allocOnly` ([`Fragment.lean`](../../EsmSplit/CoreJS/Fragment.lean)) has no `call`, `new` or `get`.
- `Preserves` = `NormalEquivalent ∧ ThrowEquivalent` ([`ThrowEquivalent.lean`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/ThrowEquivalent.lean)); `unknown` is unconstrained. A pivot ending `unknown` ahead of a crossed unit that throws loses that throw, so every pivot must complete normally in every admitted world.
- Setup-time host and runtime calls in the original trials:
  - `new X()` of other host values under `open-world-references`: world talk (`Told.host` with `construct`).
  - The `__commonJS` and `__toESM` exports in `chunk-BLPUKQJE.js` still come from an opaque stand-in. The `__publicField` export in `chunk-DIC2VAWC.js` now links to the actual wrapper and writer (E).
  - `Object.*`, `navigator`, `toLocaleUpperCase`: `hostMember` reads the member from the world, and the call is world talk (`Told.host`) or a world step, with no purity premise. `Symbol.for(<string literal>)` is pure under `unreplaced-Symbol`.

## Measurements

These results describe the parked experiments on the then-current bundles and checker.

Scratch harness, never committed: a `js_test` moving each sampled unit (plus the top-level declarations it references, ≤ 20 units, in source order) into a fresh module of its own chunk, so it runs ahead of everything before it. One `debundle --host-profile browser-page` process per probe, 93 probes (2 per census class), on devel `0a7edc4795`.

| Variant                                            | bbr                                                                                     |
| -------------------------------------------------- | --------------------------------------------------------------------------------------- |
| filter on                                          | [`5116becb`](https://app.buildbuddy.io/invocation/5116becb-0b38-4351-a0c7-0bbfff81b572) |
| filter bypassed, both verdicts traced              | [`e73b7f0d`](https://app.buildbuddy.io/invocation/e73b7f0d-5109-4db6-ac03-65e3f0ab4db5) |
| full spec, filter bypassed (`operations_resolved`) | [`7705610b`](https://app.buildbuddy.io/invocation/7705610b-22bd-4f09-8df4-46bb1f52a8c0) |

- Filter fired on 77/93 probes. The proof refused all 77, each `unit N is not a local allocating declaration`. 0 false refusals; same verdict on every probe in both variants.
- Bypass cost per filtered move: median +105 ms on `main.js` (946 → 1061 ms, 38 probes), +1 ms on `editor` (`chunk-PN7KOLDJ.js`, 39 probes). Unfiltered probes: no difference.
- Full spec at the time: the filter never fires (70 linked checks, all `flagged=none`). The 49 refusals are back edges onto unclaimed units, e.g. Card's `E8=T(N())`. The may-throw classes surface once a spec claims those units (README [historical refusal buckets](../../integration/excalidraw/checks/README.md#refusal-buckets-before-pruning)).
- Tana web: bounded runs only (below); full-spec list pending from `tana-lean-run` (gaffer-private #1548). [Production inventory](../debug/production_app_inventory/README.md) shows `may throw ahead` as the per-run blocker of the entry peel (292 s/run), so per-move savings there are untested.

## Census

Top-level units by outermost setup-time construct (acorn over the bbr bundle, `--remote_build_event_upload=all` [`c142070c`](https://app.buildbuddy.io/invocation/c142070c-9742-462d-8aa1-81bbef8b8be5)). `main.js` 1,620 units, `editor` 1,781. Owners: README bucket 3 and the [devel report](https://app.buildbuddy.io/invocation/b7cefa16-2ca8-4b04-bf3e-5198aeeefd09).

| Class                                                                                                  |               main |               editor | Owners it gates (Excalidraw)                                                                                                               | Kind                                                         | PR    |
| ------------------------------------------------------------------------------------------------------ | -----------------: | -------------------: | ------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------ | ----- |
| `__commonJS` wrapper creation `X=Ve(cb)`                                                               |                 12 |                   14 | `utils` (65 units, es6-promise-pool; readers `change`, `store`, `newelement`, `restore`, `fonts`, `blob`), `scene/Scene` (lodash.throttle) | proof-internal + pinned-helper front end                     | B     |
| closed IIFE `(()=>{let e={};return{…}})()`, identity IIFE, memo factories `function(){let e=null,…}()` | 0 (1 host-reading) |  4 (+1 host-reading) | `textMeasurements` `charWidth` (after recut), `textWrapping` behind it                                                                     | proof-internal                                               | C     |
| TS enum IIFE `X=(e=>(e.A="a",…,e))(X\|\|{})`                                                           |                  0 |                    1 | Tana `app/feature_flags/catalog`                                                                                                           | proof-internal                                               | C     |
| `Math.min`-style member identity, `Object.prototype.toString`                                          |                  4 |                  2+2 | `{min,PI}=Math` readers                                                                                                                    | binding and property evidence                                | D0    |
| `new Set/Map/WeakMap(array literal)`                                                                   |                  3 |                5+1+1 | analytics `ALLOWED_CATEGORIES_TO_TRACK`                                                                                                    | host promise + iteration promise                             | D2    |
| `__publicField(C,"k",v)` static fields                                                                 |                  2 | 10 (2 `new WeakMap`) | `ElementBounds.boundsCache` → getElementBounds, scroll, collision, sizeHelpers, resizeElements, snapping, linearElementEditor              | proof-internal (window writes) + B; D for the value          | E     |
| `X=T(R())` `__toESM` of a cached require thunk                                                         |                320 |                    5 | every React component owner; only blocker of Card, PickerHeading, HotkeyLabel, ExcalidrawLogo                                              | host promise `settled-cjs-exports` + B + `unreplaced-Object` | F     |
| `X=T(R())` that runs the CJS body (first call of the thunk)                                            |                  5 |                    3 | vendor providers only                                                                                                                      | effect ordering: keep in place                               | —     |
| React factories `createContext`/`forwardRef`/`memo`/`jsx` (icons `_(…)`)                               |                ~45 |       17 + 160 icons | contexts/hooks (`useApp`, `useDevice` recut), icon owners                                                                                  | host promise (vendor summary) `react-pure-factories`         | G     |
| `Y({...})` action registration (`r0=r0.concat(e)`)                                                     |                 90 |                    0 | `actions/*`                                                                                                                                | effect ordering (shared array); out of scope                 | —     |
| `navigator.*` / `devicePixelRatio` / `Symbol.for` / `toLocaleUpperCase`                                |       2 (`window`) |       10 / 1 / 1 / 1 | transformHandles, resizeTest (`isAndroid`); appState; constants (`ORIG_ID`); textMeasurements, textWrapping (`DUMMY_TEXT`)                 | host promises                                                | H     |
| typed arrays, `new Array(n)` (pako)                                                                    |                  0 |                   16 | none measured                                                                                                                              | host promise + model                                         | later |
| `new Random(Date.now())`, `document.createElement`                                                     |                  0 |                  1+4 | random                                                                                                                                     | not movable: world-step order / host objects                 | —     |

### Tana web (bounded runs)

`tana-lean-run`, entry `static/index-DI2GynTv`, `browser-page`. `src_k30`: first 30 owners in source order. `topo_k5`: first 5 in dependency order. Full spec still running. Direct `refused` readers only, so the cascade is larger.

| Owner (unit)                                                | Initializer                                               | Class → PR                                                                                       | Direct readers blocked |
| ----------------------------------------------------------- | --------------------------------------------------------- | ------------------------------------------------------------------------------------------------ | ---------------------: |
| `infra/config/env` (23)                                     | `let TA={REACT_APP_ENV:mr.REACT_APP_ENV,…}`, `var mr={…}` | nested member reads of a `var` record: extend `PrefixProjection` to `var` facts (proof-internal) |                      5 |
| `infra/logging/bufferedtanalogger` (32)                     | `const T=new Pge()`                                       | `new LocalClass()`: closed constructor body, as C (proof-internal)                               |                      1 |
| `features/workspace/invite_state` (33)                      | `Mge=Object.defineProperty`                               | identity read, D0 on `unreplaced-Object`                                                         |                      1 |
| `infra/firebase/clientconfig` (56)                          | `{apiKey:Me("REACT_APP_…"),…}`                            | local call, C if `Me`'s body is closed                                                           |                      0 |
| `infra/storage/feature_flag_storage` (84)                   | `LS&&LS.createInstance({…})`                              | vendor call (localforage): vendor promise, G-style                                               |                      1 |
| `app/bootstrap/firebasedebugglobals` (133)                  | `window.fbdb=…`                                           | host write, effect order: out of scope                                                           |                      0 |
| `app/state/appstatecontext` (134), `app/async_scope` (5865) | `ut.createContext(void 0)`                                | G                                                                                                |                      0 |
| `app/modalrouteidschema` (9285)                             | `R3t=Et(Wde)`                                             | unclassified vendor call                                                                         |                      0 |
| `app/feature_flags/catalog` (79)                            | TS enum IIFE `$=(n=>(…))($\|\|{})`                        | C                                                                                                |      (back edge first) |

For Tana the cheapest first steps are therefore C (enum, local class, closed local call), D0 (`Object.defineProperty` alias) and `var` record projection, not F. They unblock `infra/config/env` and its 5 readers.

Not pre-filter lag: for every class the proof refuses identically (above). Each needs a proof-internal extension, a front-end pinning step, or a host promise.

## `__toESM(require_x())`: throw or effect order

- esbuild `__commonJS` (`chunk-BLPUKQJE.js`, `n=(a,b)=>()=>(b||a((b={exports:{}}).exports,b),b.exports)`): only the first call runs the CJS body; later calls return the cached `b.exports`. `__toESM` has no cache: each call builds a fresh namespace (`Object.create(getPrototypeOf(mod))` plus `default` plus live getters over `getOwnPropertyNames(mod)`).
- Evaluation order `UEBKDWZV, YG77PN4R, 7GWWG4HU, BLPUKQJE, DIC2VAWC, NBEOJN3D, X4ON7R5K, PN7KOLDJ (editor), main`. `editor` calls react (`mo`) and jsx-runtime (`u1`) once each; `main`'s 306 aliases of them (`N` 167, `R` 139) are cache hits. Of `main`'s 15 aliases of local thunks, 5 are first calls (`sn`, `b6`, `k6`, `Q6`, `Q9`).
- Cache hit: no CJS effect moves. Remaining obligations:
  1. completes normally: `mod.__esModule` and `getOwnPropertyNames(mod)` don't throw;
  2. read order: the namespace snapshots `mod`'s own keys and `__esModule`, so crossed units must not change them. `mod` was handed to the world (it is the `exports` argument of the CJS body), so any crossed unit that talks to the world may change it. In Excalidraw the crossed units do (jsx/icon calls, registrations).
- First call: a real effect-ordering question; the CJS body (React) runs earlier. Rule: a thunk's first call site in evaluation order stays pinned (front-end check, refusal names the thunk). No proof planned.

## Designs

### B. Pinned esbuild runtime exports (proof-internal, front end)

Stand-in exports whose source is a byte-identical pinned esbuild helper link to the modeled closure, not an opaque function. The helper text is fixed; `WrapperLoader.factory`/`WrapperMove.wrapperFactory` already model `__commonJS`.

- Front end (`StandIn.lean`, `ESTree/StandInSummary`): summary marks exports `b` (`__commonJS`) of the probed runtime chunk. E supplies `d` (`__publicField`) through selective lowering. The `c` export (`__toESM`) remains open. The proposed factory pin requires the exact declarator text and no other write of the binding in the module.
- Never lower the runtime chunks whole: their init runs `new Proxy(…)` (the `require` shim), which is `unknown`, so every later guarantee would be vacuous.
- `X=Ve(cb)` then is a call of a modeled arrow returning an arrow: allocation-only in region `id + 1`.

```lean
-- WrapperMove.lean: the factory call is a local allocating initializer.
theorem wrapperCall_local {cell factory : Addr} (at : WrapperAt s env f cell factory closed name params returned)
    (hf : factory.region ≠ id + 1) (hc : cell.region ≠ id + 1) (args : List Expr) (ha : allocOnlyAll args) :
    PivotLocal w n (id, .decl kind x (.call (.var f) args), env)
theorem wrapperCall_completes … : ∃ bound, ∀ n ≥ bound, ∃ v t, evalExpr n env (.call (.var f) args) s = .ok v t
-- LinkedPivotCheck.lean: `checkedLocal?` gains a `wrapperCall?` arm; the factory cell is a read binding
-- (`LinkedPivotReads`, protected like any read of another region).
```

Size: ~450 lines, 5 files (`StandIn.lean`, `StandInSummary`, `WrapperMove.lean`, `LinkedPivotCheck.lean`, fixture + test). No new trust beyond stand-in lowering; the pinning is syntactic.

### C. Closed IIFEs and TS enums (proof-internal)

Check the inline callee, argument and writes at both positions in the linked schedule. A generated string enum such as `var Kind = (e => (e.flag = "on", e))(Kind || {})` needs all of the following:

- `Kind` is falsy on entry, so the argument allocates in the pivot's region. A truthy value reuses an existing receiver.
- Every assignment targets that fresh object with a primitive key. On the first write of each key, ordinary assignment consults the prototype chain. An inherited setter can call the host and an inherited read-only property can throw. An existing writable own data slot, a null prototype, or an established absence of an interfering inherited property discharges this lookup. An empty ordinary object needs the prototype fact in both schedules. Sealing modeled writes alone does not establish the initial host realm's properties or preserve the premise across host calls.
- The callee returns the receiver and completes normally above a checked fuel bound. Its call frame and allocations stay in the pivot's region.

The checker proves the primitive string assignment `({ __proto__: null }).key = "value"` in a declaration. The literal allocates in the pivot region and explicitly removes its prototype before the first write. The checker also accepts a one-field string enum IIFE `(e => (e.key = "value", e))({ __proto__: null })`. The returned object is the one stored in the arrow's freshly allocated parameter cell. For `Kind || { __proto__: null }`, the checker also verifies the linked `var` cell was initially undefined and the prefixes leading to both pivot positions keep its value. A padded argument preserves the original call at every fuel. A plain `Kind || {}` still requires descriptor evidence for every first-written key on the ordinary prototype chain.

The [initializer effects test](../tests/scheduling/initializer_effects_test.mjs) observes reordered output with an inherited setter installed by the host or the bundle, an inherited read-only property, and a truthy enum binding whose own setter runs. These cases satisfy `ecmascript`. The same test exercises a computed class key, a heritage call, array iteration, inherited enumerable keys and a replaced `Map.prototype.set`.

Plug into `localPivotOk`/`completionChecked` (enum reads its own `var`: `varPivot` path). Fuel: per-unit fuel is unchanged by moves (`runUnits` gives each unit the same `n`); below `bound` the result is `.fuel` in both orders. Size: ~400 lines, 4 files. Excalidraw editor: `Dn` (`charWidth`), `O8`, enum `H8`, memoizers `DM`, `K_`; `nn` (`self`/`top`) and main `hw` (React version) read the host and stay out.

### Array spread of dense tables

The [native array iteration promise](../README.md#native-array-iteration)
and [array spread fixtures](../fixtures/array_spread/) cover guarded
advancement of dense string arrays in checked linked prefixes. The frame
preserves sealed iterator descriptors across opaque prefixes. A producer can
establish its dense-array fact after that prefix. To keep an earlier
producer's fact across arbitrary work, prove that work preserves its binding
and array. To cover larger combinations of spreads,
represent the proof-only array with its original per-element fuel budget.

### D2. Intrinsic collections with an array-literal argument (host promises)

No-argument `new X()` runs ahead under `ecmascript` (`unreplaced-{WeakMap,Map,Set,WeakSet}`, [`IntrinsicInitializer.lean`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/IntrinsicInitializer.lean)). `new X([…])` iterates its argument: promises on `Array.prototype[Symbol.iterator]`, `%ArrayIteratorPrototype%.next`, `Set.prototype.add`, `Map.prototype.set` (all writable), and a model of the entries. ~250 lines. Owner decision.

### E. `__publicField` static fields

Editor unit 1248 calls the pinned esbuild helper with the class from 1247, the string `"boundsCache"` and a new `WeakMap`. The inner helper tests `key in receiver`. When the test returns false in the live state, strict assignment installs a writable, enumerable, configurable own data property on the ordinary extensible receiver. [GuardedPropertyWrite.lean](../../EsmSplit/CoreJS/GuardedPropertyWrite.lean) proves normal completion and the exact heap update for that conditional branch, including a write to a receiver from an earlier unit.

The operations graph links the real export to its wrapper, the wrapper to the conditional writer, and the writer to the live binding holding the observed `Object.defineProperty`. The unrelated require shim remains a separate world action at its original position.

Remaining obligations for the linked move:

- Prove the branch taken in each reachable prefix, or prove both branches for the admitted worlds. An inherited `boundsCache` selects the captured `Object.defineProperty`. Even the native function reads inherited `get` and `set` on the ordinary descriptor object. A getter can throw under `ecmascript`. The [field helper regression](../tests/runtime/bounds_cache_write_test.mjs) observes this throw and a successful installation of the actual `WeakMap`.
- Protect the class cell, its reachable receiver and the new value while the class, field write and alias move past the crossed units. A reader of the receiver can observe its own keys before the write. The current `PivotLocal` proof protects a single allocation region. This initialization writes the class owner's region and allocates the value in the field statement's region.
- The [field alias regression](../tests/bindings/field_alias_test.mjs) uses [shared reads](../../checker/Checker/Machine/LexicalRead.lean) to check a single state reached by the machine. The call must protect the alias region and the outer binding even on a throw. It may read the outer binding directly in any operand. Its closures and the reached heap must keep both out of reach. A method can update a property through the class's inner name. Reassigning the outer binding directly or through an earlier closure changes which class the advanced alias holds in Node.
- The linked checker now carries that condition from instantiation through the prefix. It certifies a named base class with literal method keys when the methods' free bindings stay inside the closed heap. The class owner allocates the inner self cell after instantiation, so its address differs from the occupied outer cell. The checker then keeps the stored class value and its reachable methods available to the field call while protecting the outer binding. The same window proof covers normal completion, uncaught throws and stops. [Class construction](../../EsmSplit/CoreJS/ClassBindingAccess.lean) · [Prefix and call checks](../../checker/Checker/RotationObservation.lean)
- With the cache write retained, the full owner trial reaches a later dependency. Editor unit 1130 (`getSelectionBoxShape`) already captures `Q`, the binding of `getElementAbsoluteCoords` (1250), when the candidate tries to advance 1250. [Strict trial](https://app.buildbuddy.io/invocation/63877e5b-ff85-4d5f-91e0-af5662208359)

### F. `__toESM` of a cached thunk (host promises)

- B for `__toESM` and `__commonJS`; `WrapperLoader` lemmas for the cache hit (the loader's captured `b` cell is written only by the loader; after a normal first call it holds an object).
- `unreplaced-Object` (`create`, `getPrototypeOf`, `defineProperty`, `getOwnPropertyNames`, `getOwnPropertyDescriptor`, `prototype.hasOwnProperty`): the runtime chunk captures them at its own init, first in evaluation order. Model: callable intrinsic values for these, reusing `Prim.{create,getPrototypeOf,defineProperty}`; add `getOwnPropertyNames`, `getOwnPropertyDescriptor`.
- `settled-cjs-exports` (vendor): once a CommonJS body returns, `module.exports` stays a data property, and its object's own keys and `__esModule` are unchanged data properties. Covers obligations 1–2 above; holds for React and jsx-runtime by inspection, must be audited per vendor module.
- Front-end rule: the first call of each thunk stays pinned.

Size: ~1,500 lines, ~10 files. Biggest unblock, highest cost; components also need G.

### G, H. Vendor and host reads (host promises)

- G `react-pure-factories`: `createContext`, `forwardRef`, `memo`, `jsx`, `jsxs` return fresh objects, read arguments only, never throw. Through the namespace getters, so after F. World-talk summary premise, a new premise kind (today's premises are `StableRead`s); ~400 lines.
- H: `stable-navigator` (`navigator.platform`, `.userAgent`, `"clipboard" in navigator`), `stable-devicePixelRatio`, `pure-string-methods` (world `String.prototype` steps are total and stateless on string receivers; `toLocaleUpperCase` joins `worldMethodNames`), `unreplaced-Symbol` + registered-symbol model (`Symbol.for`). `HostRef.property` reads fit the existing `StableRead` premise shape. `/re/.test(s)` (`isAndroid`) also needs `RegExp.prototype.test` on literals: model or promise. ~150 lines per promise, `Symbol.for` ~300.

## Risks

- **Fuel parity.** Call-based pivots (B, C, E, F) consume more fuel than their literal forms. Each completion lemma needs an explicit `bound` and `.fuel` below it, as in `completionChecked_sound`.
- **Shared state.** `__commonJS`'s cache cell is shared by every alias: a moved first call reorders a CJS body (pinned by rule). `__toESM` has no cache; its namespace is fresh per call. `__publicField` writes another unit's region (E's window rule).
- **Vacuous guarantees.** Lowering a module whose init reaches `unknown` (the runtime chunks' `new Proxy` shim) makes every later outcome unconstrained. Summaries (B) must stay per export, never whole-module lowering.
- **Region exposure.** Pivots allocate in region `id + 1`. E and F read or write other regions (`C`, the loader cell, react's exports), so `LinkedPivotReads` protection and `KeptPivot` envelopes must cover them. Expect new `the linked state already exposes the region of unit …` refusals where crossed units hold those objects (README bucket 5).
- **Promise scope.** `settled-cjs-exports` and `react-pure-factories` describe vendor code, not the host. They need per-bundle audit, and the CLI should name the vendor modules they apply to.
