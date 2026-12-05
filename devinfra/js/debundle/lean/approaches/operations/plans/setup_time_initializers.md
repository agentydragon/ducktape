# Setup-time initializers that "may throw ahead"

Goal: move common setup-time initializers that the operations CLI refuses with `unit N may throw ahead of units it follows in the source`. Owner-approved design and estimate; nothing here is implemented. Host promises below still need owner approval one by one.

Paths relative to `devinfra/js/debundle/lean/`.

## Status

Approved (2026-12-05): A, B, C, D0, E; then D, D2, H as facts implied by `standard-globals` (ECMAScript layer) and a separate browser-host bundle; and declarable prototype promises (`unmodified-{Object,Function,Array}-prototype`, bundle `unmodified-builtin-prototypes`), separate from `standard-globals`. Not approved: F, G.

- Landed: A #22294, D0 #22306.
- B deferred: it unblocks 1 owner today (below). It stays as infrastructure for G if G is approved.
- Next: prototype promises and the D facts on the flat promise list (#22300), then D, C (TS enums, `new LocalClass()`, side-effect-free bundle calls, `var` record field reads, `Object.defineProperty` alias), E.

- Front end: the operations route keeps `const x = <call | member | chain>` as a retained opaque unit (`LinkedInput.opaqueConstInitializer`). An opaque unit is never a pivot, so every item here moves only `var`/`let` forms. esbuild output uses `var`; Tana's `const WY = ut.createContext(…)` stays opaque whatever the proof can do.
- Excalidraw full spec, `standard-globals`, base `839c734d05` (bbr `c23bd1b1`): 23 owners / 209 units, 57 refused, 14 of them `may throw ahead`:

  | Blocking unit                                       | Owners                                           | Item           |
  | --------------------------------------------------- | ------------------------------------------------ | -------------- |
  | `__toESM` aliases (main 625, 96, 90, 804)           | Card, PickerHeading, HotkeyLabel, ExcalidrawLogo | F              |
  | es6-promise-pool `__commonJS` wrapper (editor 1650) | es6-promise-pool, utils (65 units)               | B              |
  | `new Set([...])` (main 864)                         | analytics, manager                               | D2             |
  | `DUMMY_TEXT` `toLocaleUpperCase` (editor 2272)      | textmeasurements, textwrapping, restore, fonts   | H              |
  | `getSpecificColorShades` call (editor 2002)         | colors                                           | C (local call) |
  | `new Random(Date.now())` (editor 3063)              | random                                           | —              |

## Front end: `const` initializers stay opaque

`LinkedInput.opaqueConstInitializer` retains `const x = <call | member | chain>` as an opaque world unit (#20917, written before calls lowered concretely). Opaque units are never pivots, so no proof here moves these. Tana writes `const`, so this caps it whatever the proofs can do. Examples: `const WY = ut.createContext(…)`, `const T = new Pge()` is fine (`new` lowers), `const gF = {apiKey: Me(…)}` is fine (an object literal).

Estimate for lowering them concretely, as `var` declarations already are: drop the rule, fall back to retaining only when concrete lowering fails (the path `var` takes); TDZ is already modeled (`Binding.value = none`, `checkInit?`). ~50–150 lines, 1 PR, mostly `opaque_initializer_test` expectations. Risk: a `const` initializer that lowers but reaches `unknown` at run time used to be world-run and becomes model-run, so a check that was vacuous for it starts constraining it; measure Excalidraw and Tana before/after.

## Findings that change C and E

- **Prototype-chain reads.** `o.k = v` (OrdinarySet, `setFrom`) and `k in o` walk the chain into `Object.prototype`/`Function.prototype`. Those live in region 0, and any world-talk unit can reach them (`__proto__` getter on a handed object) and define a setter there. So an initializer that assigns properties is order-dependent in the model, not just unproven: `__publicField`'s fresh-key branch (`key in C`, then `C[k] = v`), TS enum IIFEs, `new LocalClass()` whose constructor assigns `this.x`, `getSpecificColorShades`.
  - Needs a promise like "no code changes the intrinsic prototypes during initialization", which may belong in the `standard-globals` layer. Owner decision.
  - Without it, C covers only IIFEs that allocate and return (`charWidth`, `(e=>e)({…})`, memoizer factories), and E nothing.
- **`utils` after B.** Its own may-throw unit is `ns=ra(i1())` (editor position 309), the first call of es6-promise-pool's thunk: moving it reorders the vendor body (F, pinned). B alone unblocks only the 1-unit es6-promise-pool owner. `utils` reads `ns` only in `X1`'s constructor, so leaving `ns` unclaimed plus lazy back edges ([lazy cycles](lazy_cycles.md), in design) unblocks it with no proof work. `scene/Scene` likewise with `is=ra(t1())`.

## Revised sizes after reading the machinery

- **C** needs completion and locality through a call: `evalExpr` → `callFn` → invocation of a fresh closure, the body run, the `ret` flow. `ReadyCompletion` covers no call. The callee is a literal function expression, so locality stays unconditional (`PivotLocal`). ~800–1,200 lines, not ~400.
- **B** needs more than a pinned summary. The callee `Ve` is an import of a stand-in, whose cells the world writes, so `Ve(cb)` is local only under a state fact (the cell holds the pinned factory). `PivotLocal` is unconditional over states. Needed:
  1. a stand-in split, so the pinned declarator is a modeled unit and the rest are retained units naming only what they reference;
  2. a conditional pivot arm: a `WrapperAt` fact established by the provider unit (`wrapperVar_origin`), framed across crossed units by region protection (`WrapperAt.after_local`, `CheckedRegion`), and locality under it.

  ~1,000–1,300 lines. New lemma statements only; `Preserves` and existing statements unchanged.

## Proving F and G from the bundled code instead of promising them

Requested estimate; nothing here is approved or started.

- **G (React factories).** The production bodies are straight-line allocations: `createContext` builds the context and its `Consumer`, `forwardRef`/`memo` return `{$$typeof, …}`, `jsx` copies `config` with `for…in` and stringifies `key`. They sit in the CommonJS callbacks inside source chunks, so they lower concretely. `REACT_*_TYPE` are `Symbol.for` results computed when React initializes; moving a factory call needs only that the init completed earlier, not their values, so no `Symbol` promise.
  - Needs: B's conditional-callee arm, C's closed-call completion extended to `for…in` and string concatenation, and an exports-stability fact table (cell → closure code; object `o`'s property `k` holds `v`; no window unit writes `o`), framed like `PrefixProjection` facts. Per call site, the arguments must be literals or allocation-only.
  - Size: ~1,500–2,500 lines on top of B and C.
  - Holds in every world only if no world-run unit can reach React's exports object. A retained or stand-in unit that is handed it breaks the fact, and the check must refuse there.
- **F (cached `__toESM`).** Cannot be proven from bundle code alone. The runtime chunk captures `Object.create`, `getPrototypeOf`, `defineProperty`, `getOwnPropertyNames`, `getOwnPropertyDescriptor` and `hasOwnProperty` from the global `Object` at its own init. Without a promise on `Object` (owner's `standard-globals` ECMAScript layer, not yet in the catalog), those are world values and every `__toESM` call is world talk.
  - With that promise: model those six as callable intrinsics (~600 lines), plus the same exports-stability facts as G for the key snapshot, plus the loader cache fact from B.
  - Size: ~2,000–3,000 lines on top of B.
  - The vendor promise `settled-cjs-exports` becomes provable once every unit that can reach the exports object is modeled. Only the `Object` promise remains.

## Where it stops

- Pre-filter `throwingAdvance?` ([`Hoisted.lean`](../../../EsmSplit/Approaches/Operations/Hoisted.lean)) admits a run-ahead unit only if it is `quietAhead`, `allocs.isSome`, `pureInitializer?`, `o.k`, Number arithmetic or `PrefixProjection.nestedReads`.
- Proof: `checkLinkedSchedules` → `checkRuns` → `checkMove` ([`LinkedPivotCertificate.lean`](../../../EsmSplit/CoreJS/LinkedPivotCertificate.lean)). A pivot needs `PivotLocal` (writes only region `id + 1`: `localPivotOk`, `checkedLocal?`) plus completion (`rowQuiet`, `checkedInit_noThrow`, `pureDecl_noThrow`, `completionChecked_sound`). `Expr.allocOnly` ([`Fragment.lean`](../../../EsmSplit/CoreJS/Fragment.lean)) has no `call`, `new` or `get`.
- `Preserves` = `NormalEquivalent ∧ ThrowEquivalent` ([`ThrowEquivalent.lean`](../../../EsmSplit/CoreJS/ThrowEquivalent.lean)); `unknown` is unconstrained. A pivot ending `unknown` ahead of a crossed unit that throws loses that throw, so every pivot must complete normally in every admitted world.
- Today every class below evaluates to world talk or `unknown`:
  - `new WeakMap()` under `browser-page`: `opaqueConstructorRef` → `unknown` (`Value.lean`; `WeakMapBoundary.stableRead_newEmpty` proves a stable `WeakMap` read does not help).
  - esbuild runtime chunks (`chunk-BLPUKQJE.js`: `__commonJS`, `__toESM`; `chunk-DIC2VAWC.js`: `__publicField`) are [stand-ins](../README.md#untouched-modules-as-opaque-stand-ins): their exports are opaque functions, every call is world talk.
  - `Object.*`, `navigator`, `Symbol.for`, `toLocaleUpperCase`: `hostMember` → `unknown`, or a world step with no purity premise.

## Measurements

Scratch harness, never committed: a `js_test` moving each sampled unit (plus the top-level declarations it references, ≤ 20 units, in source order) into a fresh module of its own chunk, so it runs ahead of everything before it. One `operations --host-profile browser-page` process per probe, 93 probes (2 per census class), on devel `0a7edc4795`.

| Variant                                            | bbr                                                                                     |
| -------------------------------------------------- | --------------------------------------------------------------------------------------- |
| filter on                                          | [`5116becb`](https://app.buildbuddy.io/invocation/5116becb-0b38-4351-a0c7-0bbfff81b572) |
| filter bypassed, both verdicts traced              | [`e73b7f0d`](https://app.buildbuddy.io/invocation/e73b7f0d-5109-4db6-ac03-65e3f0ab4db5) |
| full spec, filter bypassed (`operations_resolved`) | [`7705610b`](https://app.buildbuddy.io/invocation/7705610b-22bd-4f09-8df4-46bb1f52a8c0) |

- Filter fired on 77/93 probes. The proof refused all 77, each `unit N is not a local allocating declaration`. 0 false refusals; same verdict on every probe in both variants.
- Bypass cost per filtered move: median +105 ms on `main.js` (946 → 1061 ms, 38 probes), +1 ms on `editor` (`chunk-PN7KOLDJ.js`, 39 probes). Unfiltered probes: no difference.
- Full spec on devel: the filter never fires (70 linked checks, all `flagged=none`). The 49 refusals are back edges onto unclaimed units, e.g. Card's `E8=T(N())`. The may-throw classes surface once a spec claims those units (README [§ Full-spec refusals](../../../integration/excalidraw/README.md#full-spec-refusals), bucket 3).
- Tana web: bounded runs only (below); full-spec list pending from `tana-lean-run` (gaffer-private #1548). [Production inventory](../debug/production_app_inventory/README.md) shows `may throw ahead` as the per-run blocker of the entry peel (292 s/run), so per-move savings there are untested.

## Census

Top-level units by outermost setup-time construct (acorn over the bbr bundle, `--remote_build_event_upload=all` [`c142070c`](https://app.buildbuddy.io/invocation/c142070c-9742-462d-8aa1-81bbef8b8be5)). `main.js` 1,620 units, `editor` 1,781. Owners: README bucket 3 and the [devel report](https://app.buildbuddy.io/invocation/b7cefa16-2ca8-4b04-bf3e-5198aeeefd09).

| Class                                                                                                  |               main |               editor | Owners it gates (Excalidraw)                                                                                                               | Kind                                                         | PR    |
| ------------------------------------------------------------------------------------------------------ | -----------------: | -------------------: | ------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------ | ----- |
| `__commonJS` wrapper creation `X=Ve(cb)`                                                               |                 12 |                   14 | `utils` (65 units, es6-promise-pool; readers `change`, `store`, `newelement`, `restore`, `fonts`, `blob`), `scene/Scene` (lodash.throttle) | proof-internal + pinned-helper front end                     | B     |
| closed IIFE `(()=>{let e={};return{…}})()`, identity IIFE, memo factories `function(){let e=null,…}()` | 0 (1 host-reading) |  4 (+1 host-reading) | `textMeasurements` `charWidth` (after recut), `textWrapping` behind it                                                                     | proof-internal                                               | C     |
| TS enum IIFE `X=(e=>(e.A="a",…,e))(X\|\|{})`                                                           |                  0 |                    1 | Tana `app/feature_flags/catalog`                                                                                                           | proof-internal                                               | C     |
| `Math.min`-style member identity, `Object.prototype.toString`                                          |                  4 |                  2+2 | `{min,PI}=Math` readers                                                                                                                    | proof-internal on `unreplaced-{Math,Object}`                 | D0    |
| `new WeakMap/Map/Set/WeakSet()`, no arguments                                                          |                6+2 |                  1+1 | jotai `Kp=new WeakMap` (next jotai blocker), `cl`                                                                                          | host promise `unreplaced-{WeakMap,Map,Set,WeakSet}`          | D     |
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

- Front end (`StandIn.lean`, `ESTree/StandInSummary`): summary marks exports `b` (`__commonJS`) of the probed runtime chunk; `d` (`__publicField`) and `c` (`__toESM`) join later. Probe = exact declarator text + no other write of the binding in the module (syntactic).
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

`.call (.func f) args` with `f` an arrow/function expression, `args` allocation-only (or `x || {}` on the unit's own `var x`), body a straight-line list of `let/const` allocation-only declarations, property writes on objects allocated in the call, and one `return` of an allocation-only expression. Call frame and every allocation land in region `id + 1` (`s.region`), so `PivotLocal` holds.

```lean
-- Fragment.lean
def Expr.closedCall : Expr → Bool      -- the shape above; enum: writes keys ≠ "__proto__" on a fresh object
-- ClosedCall.lean (new)
theorem closedCall_local (h : e.closedCall) : Local (id + 1) (fun _ => False) (evalExpr n env e : M w Val)
theorem closedCall_total (h : e.closedCall) : ∃ bound, ∀ w n env s, bound ≤ n → ∃ v t, evalExpr n env e s = .ok v t
```

Plug into `localPivotOk`/`completionChecked` (enum reads its own `var`: `varPivot` path). Fuel: per-unit fuel is unchanged by moves (`runUnits` gives each unit the same `n`); below `bound` the result is `.fuel` in both orders. Size: ~400 lines, 4 files. Excalidraw editor: `Dn` (`charWidth`), `O8`, enum `H8`, memoizers `DM`, `K_`; `nn` (`self`/`top`) and main `hw` (React version) read the host and stay out.

### D0. Intrinsic member identities (proof-internal on approved premises)

With `unreplaced-Math` (flat model, #22248/#22270), `Math.min` reads `.host "Math.min"` (`hostNamespaces`). Add `StableIntrinsic`-style descriptors for member identities so `pureInitializer?` covers `Hi=Math.min` and `{min:oi,PI:Y5}=Math`. ~120 lines, 2 files. Same for `Object.prototype.toString` once `unreplaced-Object` is approved (needed by F anyway).

### D. Intrinsic collections (host promise)

Promise `unreplaced-WeakMap` (and `Map`, `Set`, `WeakSet`): reading the global binding returns the unreplaced intrinsic, with no effect. No-argument `new X()` then reads only `%X%.prototype` (non-writable, non-configurable), so the promise covers construction.

- Model: `Obj.collection : Option CollectionKind := none` (default keeps existing `{ … }` literals), `collectionProto k` intrinsic objects in region 0, `Prim.newCollection k` lowered from `new X()` only under the promise (`FromESTree`). Later method calls stay world/`unknown`; that changes nothing today since construction itself is `unknown`.
- Proof: `Expr.allocOnly` arm for `.prim (.newCollection k) []`; `alloc` lemmas give `Local` and completion. `WeakMapBoundary.sameShape_sameObservation` is restated for the new slot.

```lean
theorem newCollection_ok (hw : HostPremise.Worlds ps w) (hk : premiseFor k ∈ ps) :
    ∃ a t, evalExpr (n + 2) env (.prim (.newCollection k) []) s = .ok (.obj a) t ∧ a.region = s.region
```

Size: ~550 lines, 9 files (`Syntax`, `Value`, `Eval`, `FromESTree`, `Fragment`, `HostPremise`, new `IntrinsicCollection.lean`, `WeakMapBoundary`, fixture + test). D2 (array-literal arguments) adds promises on `Array.prototype[Symbol.iterator]`, `%ArrayIteratorPrototype%.next`, `Set.prototype.add`, `Map.prototype.set` (all writable): +250 lines. Owner decision.

### E. `__publicField` static fields (proof-internal + B, value via D)

`T(Qs,"boundsCache",new WeakMap)`: pinned `__publicField` → `__defNormalProp`: `k in C ? Object.defineProperty(C,k,{…}) : C[k]=v`.

- Fresh key (checked on the probe state: no own or inherited `k` on `C`'s modeled chain `C → functionProto → objectProto`): the assignment branch, no host call, no promise.
- Writes `C`'s region, not the unit's own: not `PivotLocal`. Needs window-local writes: `Local R` for a set `R` of regions all owned by units moved in the same window (`KeptPivot` envelope `K`), and `C`'s declaring unit in the window ahead of the field statement.

```lean
-- KeptPivot.lean
def PivotLocalIn (rs : List Nat) (w n) (u : LinkedUnit) : Prop := LocalSet rs (fun _ => False) (execStmt n u.env u.stmt)
theorem keptPivot_moveIn (k : KeptPivot ready pre crossed pivot A) (hl : PivotLocalIn K w n pivot)
    (hK : ∀ r ∈ K, Admits A r) : … same conclusion as `keptPivot_move`
-- PublicField.lean (new): fresh-key branch is an ordinary define on an extensible class object.
theorem publicField_fresh (hfresh : ¬ HasProperty s C k) : … = .ok v (s.setOwnData C k v)
```

Size: ~700 lines, 5 files. Unblocks the `boundsCache` cascade only together with D (its value is `new WeakMap`); alloc-only values (`rebindAffected`) need B + E alone.

### F. `__toESM` of a cached thunk (host promises)

- B for `__toESM` and `__commonJS`; `WrapperLoader` lemmas for the cache hit (the loader's captured `b` cell is written only by the loader; after a normal first call it holds an object).
- `unreplaced-Object` (`create`, `getPrototypeOf`, `defineProperty`, `getOwnPropertyNames`, `getOwnPropertyDescriptor`, `prototype.hasOwnProperty`): the runtime chunk captures them at its own init, first in evaluation order. Model: callable intrinsic values for these, reusing `Prim.{create,getPrototypeOf,defineProperty}`; add `getOwnPropertyNames`, `getOwnPropertyDescriptor`.
- `settled-cjs-exports` (vendor): once a CommonJS body returns, `module.exports` stays a data property, and its object's own keys and `__esModule` are unchanged data properties. Covers obligations 1–2 above; holds for React and jsx-runtime by inspection, must be audited per vendor module.
- Front-end rule: the first call of each thunk stays pinned.

Size: ~1,500 lines, ~10 files. Biggest unblock, highest cost; components also need G.

### G, H. Vendor and host reads (host promises)

- G `react-pure-factories`: `createContext`, `forwardRef`, `memo`, `jsx`, `jsxs` return fresh objects, read arguments only, never throw. Through the namespace getters, so after F. World-talk summary premise, a new premise kind (today's premises are `StableRead`s); ~400 lines.
- H: `stable-navigator` (`navigator.platform`, `.userAgent`, `"clipboard" in navigator`), `stable-devicePixelRatio`, `pure-string-methods` (world `String.prototype` steps are total and stateless on string receivers; `toLocaleUpperCase` joins `worldMethodNames`), `unreplaced-Symbol` + registered-symbol model (`Symbol.for`). `HostRef.property` reads fit the existing `StableRead` premise shape. `/re/.test(s)` (`isAndroid`) also needs `RegExp.prototype.test` on literals: model or promise. ~150 lines per promise, `Symbol.for` ~300.

## Order

Biggest unblock per cost first; parallel unless a dependency is named.

1. **A. Derive the pre-filter** from the proof's dispatch predicates (see below). ~80 lines, 2 files, no behavior change. Lands first so B–H each extend one predicate.
2. **B.** Pinned runtime exports + `__commonJS` creation → `utils` (+ readers), `Scene`.
3. **C.** Closed IIFEs/enums/local constructors → `charWidth`; Tana enum, `new Pge()`. Add `var`-record projection (Tana `infra/config/env` + 5 readers) alongside.
4. **D0**, then **D** (owner approval) → jotai store, collections.
5. **E** (after B; boundsCache after D) → getElementBounds cascade (~7 owners).
6. **H** (owner approval per promise) → transformHandles, resizeTest, appState, constants, textMeasurements, textWrapping.
7. **F**, then **G** (owner approval) → React component owners.

Out of scope: first-call `__toESM` sites, `Y(...)` registrations (shared-array order), `Date.now`, DOM construction.

## Keep the pre-filter?

Recommendation: keep it, derived. It saves ~10% per refused move on `main.js` and gives a clearer refusal than `not a local allocating declaration`. It made 0 false refusals on 77 firings. It can lag (refuse what the proof accepts) or lead (admit more and pay for a proof refusal); each of #22059–#22115 had to edit it by hand.

- `Stmt.runAheadShape (intrinsics) : Stmt → Bool` in `LinkedPivotCheck.lean`: disjunction of the predicates `checkMove` dispatches on (`quietAhead`, `allocs`, `pureDecl`, projection shapes, and each new arm from B–H).
- `throwingAdvance?` calls it; `checkMove` uses the same predicate to choose its arm. Soundness stays with the proof.
- Coordinate with `lean-perf` (same files).

## Risks

- **Fuel parity.** Call-based pivots (B, C, E, F) consume more fuel than their literal forms. Each completion lemma needs an explicit `bound` and `.fuel` below it, as in `completionChecked_sound`.
- **Shared state.** `__commonJS`'s cache cell is shared by every alias: a moved first call reorders a CJS body (pinned by rule). `__toESM` has no cache; its namespace is fresh per call. `__publicField` writes another unit's region (E's window rule).
- **Vacuous guarantees.** Lowering a module whose init reaches `unknown` (the runtime chunks' `new Proxy` shim) makes every later outcome unconstrained. Summaries (B) must stay per export, never whole-module lowering.
- **Region exposure.** Pivots allocate in region `id + 1`. E and F read or write other regions (`C`, the loader cell, react's exports), so `LinkedPivotReads` protection and `KeptPivot` envelopes must cover them. Expect new `the linked state already exposes the region of unit …` refusals where crossed units hold those objects (README bucket 5).
- **Promise scope.** `settled-cjs-exports` and `react-pure-factories` describe vendor code, not the host. They need per-bundle audit, and the CLI should name the vendor modules they apply to.
