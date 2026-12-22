# Proven function facts

Goal: make the checker infer, and prove in Lean, facts about functions anywhere in the input (app and vendor code, analyzed together), and use them in the pivot checks:

- the call completes normally, within a fuel bound;
- it makes no world request (no host conversation, no call into opaque code);
- it never throws;
- its read and write footprints;
- it only allocates, and its result is fresh.

A move that needs a fact the checker can't prove is refused. No new trusted promise. Facts implied by already-approved promises (`ecmascript`, the prototype seal, browser globals) may be used. The first target is React's factories (`createContext`, `forwardRef`, `memo`, `jsx`), called at module top level, which today block moving initializers that call them ("may throw ahead"). Replaces item G of [setup_time_initializers.md](setup_time_initializers.md) and absorbs B, C and F's front end. Implementation status is recorded per stage below.

Paths relative to `devinfra/js/debundle/`. Bundle: Excalidraw 0.18.1 with React 19.3.0.

## Findings

1. **React 19 factory bodies are tiny and argument-blind.** Editor chunk `chunk-PN7KOLDJ.js`, React's CommonJS body `var po=Ve(W=>{…})`:
   - `W.createContext=function(e){return e={$$typeof:mf,_currentValue:e,…,Provider:null,Consumer:null},e.Provider=e,e.Consumer={$$typeof:gf,_context:e},e}`
   - `W.forwardRef=function(e){return{$$typeof:wf,render:e}}`
   - `W.memo=function(e,t){return{$$typeof:yf,type:e,compare:t===void 0?null:t}}`
   - jsx-runtime `var f1=Ve(Jn=>{…})`: `function c1(e,t,a){var i=null;if(a!==void 0&&(i=""+a),t.key!==void 0&&(i=""+t.key),"key"in t){a={};for(var n in t)n!=="key"&&(a[n]=t[n])}else a=t;return t=a.ref,{$$typeof:J5,type:e,key:i,ref:t!==void 0?t:null,props:a}}`; `Jn.jsx=Jn.jsxs=c1`.
   - The first three read only closure `var` cells (`mf`, `gf`, `wf`, `yf`), never their arguments' contents, allocate fresh objects and make no world request. A `var` cell is readable from function entry, so they complete whatever the cells hold. `jsx` reads only its `props` argument and, on a miss, `%Object.prototype%` (sealed under the approved prototype promise).
2. **Call sites.** Top-level declarations whose initializer calls a factory through a `__toESM` namespace (acorn census; ordinals one per declarator, as the CLI counts):

   | Chunk  | Form                                                             | Sites | Ordinals         |
   | ------ | ---------------------------------------------------------------- | ----: | ---------------- |
   | main   | `X.forwardRef(…)` / `(0,X.forwardRef)(…)`                        |    35 | 113 … 1288       |
   | main   | `X.createContext(…)` / `(0,X.createContext)(…)`                  |     4 | 50, 69, 135, 671 |
   | main   | `X.default.{createContext 12, forwardRef 4, memo 8}`, `X.memo` 6 |    30 | 835 … 1623       |
   | editor | `He.default.memo(…)`                                             |    17 | 764 … 806        |
   | editor | icons `_((0,c.jsxs)(…))`                                         |  ~160 | after 332        |

   Icons also call the app wrapper `_`, which spreads a module record and calls clsx `ao` from stand-in `chunk-NBEOJN3D.js`.

3. **Callee resolution path.** `Lt.forwardRef(…)`: cell `Lt` → `__toESM` namespace (fresh per alias; `__copyProps` `l` defines **non-configurable** accessors `get:()=>b[d]`; `default` is a non-writable, non-configurable data property holding the exports) → React's `module.exports` `W` (plain writable data properties) → closure → body. Only `W`'s own properties are ordinary mutable state. The namespace hops are fixed by JS semantics, and the getter's cells `b`/`d` are never reassigned in the helper text.
4. **Where React's init stops: unmeasured.** The earlier finding ("ends `unknown` at `Symbol.for`") is stale:
   - `Symbol.for` is modeled (#22335/#22342).
   - Host member reads and host calls (`Object.assign`, `Array.isArray`, `Array.prototype.reduce`) are world requests (#22338), and so is `new` of a host value (#22358).
   - React's init now makes world requests instead of stopping. No world that answers host conversations exists yet to show how far it gets.
   - Re-measure with a world that faithfully executes stand-ins and callbacks; `typeof` on host values is now delegated (#22419). See the [guarantee audit](../../debug/guarantee_audit/README.md#d-remaining-work).
5. **Excalidraw hands `W` to the world today.**
   - `He=ra(mo())` (editor 331) and every main alias `X=T(R(),1)` pass `W` to `ra`/`T`, which is `__toESM` in the stand-in runtime chunk `chunk-BLPUKQJE.js`.
   - Since #22338 a host call with an object argument is also a world conversation that hands the object over.
   - Once handed, `W` can be written by any later world talk. Proof needs `W` never handed (§ 4).
6. **Tana keeps React inside its untouched vendor chunk.** `ut.createContext(void 0)` reads `ut` from that chunk. Its Rollup-style interop calls `requireReact()` during the stand-in's init, so the world creates and holds `W`.

Crossing main 123 can change the outcome of main 1529 (`AppContext`). Main 75's
interop helper calls its captured `Object.getOwnPropertyNames` with `W`.
An admitted host wrapper can retain `W`, then the actual reduction at 123
can invoke an `Array.prototype.reduce` wrapper that replaces `W.createContext`.
The original order throws `RangeError`. The advanced call creates the context
before replacement. The literal's own writable `Provider` and `Consumer` slots
bypass inherited setters, and the intact factory copies its captured tags into
fresh objects.

The [independent factory test](../tests/runtime/factory_order_test.mjs) checks fresh linked
objects and a live method lookup. A getter replaces the method through another
alias. Moving the wrapper definition preserves the lookup. Advancing the call
across the getter changes the result and can change which exception escapes.

## Design

### 1. Footprint locality (generalizes `Local`)

The exchange theorem now allows reads from named foreign objects as well as binding cells.
`SeesObjects` compares those heap records across the two states. `LocalWithObjects` requires
each successful run to change only its own allocation region. If neither unit reads the
other's region, `localWithObjects_inRegion_commute` transports both successful runs,
including their results and final heap. Abrupt completion requires an additional argument.
[Exchange proof](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/Move.lean)

The JSX fixture isolates the prototype reads that make icon initialization order observable.
Installing a throwing inherited `key` or `ref` getter before the call changes a successful
result into a `RangeError`. The missing-property rule proves lookup on the live receiver
and its null-terminated prototype. The component still needs proofs for the linked callee,
the remaining operations in its body and the outer icon factory.
[Lookup proofs](../../EsmSplit/CoreJS/Footprint/PropertyReadFootprint.lean) ·
[JSX phase regression](../../integration/excalidraw/checks/icon_jsx_footprint_test.mjs)

### 2. Function facts

```lean
-- FunctionFacts.lean (new)
/-- What a call of `callee` needs, reads and leaves. Calls run in the caller's region. -/
structure CallFacts (W : World) (Facts : State W → Prop) (callee : Val) where
  args : State W → List Val → Prop          -- usually `True`; `jsx`: own-region plain data, primitive key
  footprint : Footprint                      -- captured cells, nodes reached through `args`
  bound : Nat
  local_ : ∀ r n this as, LocalInArgs r footprint as (callFn n callee this as : M W Val)
  total : ∀ s this as, Facts s → args s as → ∀ n, bound ≤ n →
    ∃ v t, callFn n callee this as s = .ok v t ∧ FreshIn s.region s t v
/-- Symbolic evaluation of `f`'s body in the fragment; returns the facts with their proof. -/
def inferCall? (facts : FactSet) (f : Func) (env : Env) : Option (Σ' S, PLift (CallFacts W facts.Holds (.closure f env)))
```

- Weaker facts are separate results of the same pass, for functions that fail `total` or `local_`:
  - `NoWorld` (never issues a request);
  - `NeverThrows`;
  - `Writes K` (property writes only to keys in `K`, or only to fresh targets).

  § 4 consumes `Writes`.

- Fragment, shared with C's closed-call fragment (`may-throw-design` will make it take a callee from a cell under a fact):
  - straight-line `var`/`let`/`const`, object and array literals, property writes on fresh objects;
  - reads of parameters and captured cells (`var`: always readable; `let`/`const`: initialized per `Facts`);
  - `===`/`!==`/`void 0`/`typeof`, conditionals, `in`, `for…in` over a fresh own-region object, `""+x` on primitives;
  - calls of closures that already have facts. Facts compose bottom-up over the call graph, and recursion is refused.
- Fuel: `bound` is explicit; below it both sides are `.fuel`, as in the former `completionChecked_sound`.
- **Init facts**: the same pass on a CommonJS body or helper call gives a postcondition instead: "if it returns normally, `W.createContext` is a data property holding the closure of part p, with captured cells `mf`, `gf`".

### 3. Heap facts and why they stay true

| Fact                                       | Example                                                | Proof                                                                                                                                          |
| ------------------------------------------ | ------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| cell holds value, binding never reassigned | main `Lt` ↦ ns; getter `b` ↦ `W`, `d` ↦ `"forwardRef"` | `writeOnce_stable`: no assignment to the name in its scope's code, including opaque text (an opaque piece never gets a lowered binding's name) |
| non-configurable own property              | ns `.forwardRef` accessor, ns `.default` data `W`      | `nonConfigurable_stable`: [[DefineOwnProperty]] validation, `delete` fails                                                                     |
| closure code and captured cells            | `W.forwardRef`'s closure = part p, env ∋ `wf`          | `code_stable`: only `alloc` writes internal slots                                                                                              |
| ordinary writable property                 | `W.createContext`, `W.memo`, `Jn.jsx`                  | § 4                                                                                                                                            |

The first three are evaluator-wide invariants by fuel induction, of the same shape as [`EvaluatorFrame.lean`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/EvaluatorFrame.lean). World requests go through the model's own operations (`Request/*`), so they are covered too.

The unit that establishes a fact (the first call of `require_react()`, editor 331) must be in the pivot's `pre`. This is a `cellReady`-style check over the linked schedule, so it holds across chunks: unit ids and regions are global.

### 4. No code writes these properties (whole-program)

Proven replacement for the earlier `settled-exports` promise. The target is a set `P` of `(object, key)` slots established by an init fact; the invariant: no step after the establishing unit writes, deletes or redefines a slot in `P`. Discharged per writer class:

1. **Lowered code.**
   - Every property-write site (assignment, compound assignment, `delete`, modeled `Object.defineProperty`/`assign`, `for…in` copies) in every lowered function and unit is classified, in one pass over the original link:
     - its static key ∉ keys(`P`);
     - its target is fresh in its call (from `CallFacts`/`Writes`);
     - its target can't reach `P`'s objects (allocation-site reachability).
   - One unclassified site anywhere makes `P` unprovable. That site is named in the refusal.
   - Soundness: an evaluator invariant ("every `set` performed by classified code misses `P`"), proved like the frame lemmas.
2. **The world** (stand-ins, opaque units, host conversations since #22338).
   - The world writes only through handles. Its capability set is everything reachable from what it was handed, through property edges, plus the results of calling handed functions.
   - Calling a handed lowered function runs classified code (case 1), so it can't write `P`. Its result widens the capability set by the function's `FreshIn`/result facts.
   - Required: `P`'s objects are outside the closure of every handed value, every stand-in's bindings and imports, and every opaque unit's captures. Computed once per run over `GraphState.originalLink`'s `IncomingRegions` index, refined to property edges for objects that are handed.
3. **Crossed units of a move** need no extra condition: they are among the code covered by 1 and 2.

Where any case fails, moves that read `P` are refused, naming the writer or the leak.

### 5. The pivot rule

Original proposal for the retired `checkMove`, before the `nonLocalAllocation` refusal:

```lean
-- `x = callee(args)`, `x = (0, ns.k)(args)`, `x = ns.default.k(args)`; the callee resolves through heap facts
-- to a closure with `CallFacts`; args allocation-only.
def factCall? (facts : FactSet) (pivot : LinkedUnit) : Option (PLift (FactPivot facts pivot))
structure FactPivot (facts) (pivot : LinkedUnit) : Prop where
  local_ : ∀ w n, LocalIn (pivot.id + 1) (footprint facts pivot) (execStmt n pivot.env pivot.stmt : M w Flow)
  completes : ∃ bound, ∀ w hw display n, bound ≤ n → ∀ t, PivotReadyIn facts (linkState w display ready) pivot t →
    ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u
theorem factAgree … : RunsAgree intrinsics ready (pre ++ crossed ++ [pivot] ++ suffix) (pre ++ [pivot] ++ crossed ++ suffix)
```

- Normal outcomes:
  - `runUnits_pivot` ([`LinkedPivot.lean`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/LinkedPivot.lean)) with per-unit commutation.
  - Crossed units that can't reach the footprint commute via `KeptPivot.frame`.
  - Crossed units with `LocalIn` facts commute via `localIn_units_commute`.
  - Any crossed unit that may write the footprint is excluded by § 4.
- Throws: `checkedReads_throw`'s argument with `PivotReadyIn` (heap facts hold at the pivot's new position) in place of `PivotReady`.
- `Preserves`, `NormalEquivalent`, `ThrowEquivalent` and `GraphState.preservesBaseline` keep their statements. A move past a point where every world stops `unknown` keeps the meaning the [guarantee audit](../../debug/guarantee_audit/README.md) gives it; nothing here changes that.

### 6. Untouched modules split by unit

- A stand-in module is split. Each top-level declarator whose code the fact pass shows never ends `unknown` (closed function expressions; `var x = Ve(<arrow>)` with `x` never reassigned in the module text; intrinsic reads implied by `ecmascript`) becomes a lowered unit at its source position. The rest stay opaque units under the existing delegation premise.
- Opaque pieces get only the names they reference syntactically, never a lowered binding's name. The `View` after an uncaught throw mid-module must stay equal (`may-throw-design`).
- This replaces B's byte pinning. The runtime chunk `chunk-BLPUKQJE.js` lowers `g=Object.create` … `k`, `n` (`__commonJS`), `l` (`__copyProps`) and `o` (`__toESM`). The `require` shim `m` (`new Proxy`) stays opaque.
- **Keeping `W` unhanded (Finding 5)** also needs `__toESM`'s calls `Object.create`, `getPrototypeOf`, `getOwnPropertyNames` and `getOwnPropertyDescriptor`, and `__commonJS`'s helpers, modeled on program objects under `ecmascript`. Otherwise each is a host conversation that hands `W` over.

### 7. `__commonJS` first call vs cached call

- Cache cell `b` holds an object: the call returns `b.exports` and reads only `b`. It has `LocalIn`, so it can move.
- `b` is `undefined`: the call runs the CommonJS body and writes `b`, which is another unit's region. That call stays pinned, with a refusal naming the thunk.
- `__toESM` of a cached thunk (`X=T(R(),1)`, 320 sites): facts from `o`/`l`'s code, under `ecmascript` (`Object.*`) and `unmodified-Function-prototype` (`k.call`). It reads `W`'s own keys and `__esModule`, which go into `P` (§ 4).

## Facts used from approved promises

| Fact                                                                  | Source                     | Needed for                                                        |
| --------------------------------------------------------------------- | -------------------------- | ----------------------------------------------------------------- |
| `Object.*` intrinsics, `Object.assign` and friends on program objects | internal to `ecmascript`   | `__toESM`; React init `so(nU,ti.prototype)`; keeping `W` unhanded |
| `Symbol`, `Symbol.for` (#22335/#22342)                                | internal to `ecmascript`   | React and jsx-runtime init                                        |
| `Array.isArray` identity                                              | internal to `ecmascript`   | React init, clsx                                                  |
| `%Object.prototype%`, `%Function.prototype%` sealed (`World.sealed`)  | approved prototype promise | `jsx` misses, `for…in`; `hasOwnProperty` read; `k.call`           |
| `typeof reportError` observed                                         | browser-host group         | React init                                                        |

## What refusal costs

Where § 4 can't be proven, factory moves are refused.

- **Excalidraw.** Every factory site refuses until all of the following hold:
  1. `W` stays unhanded: the runtime split (§ 6), the `Object.*` models, and React's init with no host conversation that reaches `W`.
  2. Every lowered write site reaching React's objects is classified.

  After that, a site refuses whenever an earlier world hand-off leaks `W`. Example: main 123 `Na=yO.reduce(…)` hands the world a callback capturing a React namespace. Under § 4.2's property-edge capability that is harmless only if the callback's own facts are proven; otherwise every main site after 123 refuses (all but 4 of 69). The editor's 17 `He.default.memo` sites (764–806) don't depend on main.

- **Tana.** All factory sites refuse until the vendor chunk creates `W` in lowered code and never hands it over. That needs the React section (`requireReact_production` and its Rollup interop) split out, and every vendor section that captures React's exports (react-dom and every library importing React) either lowered or shown not to receive `W`. Unmeasured; likely most of the vendor chunk.

## Scaling

- Facts are per function. React needs about 10, the whole-program write classification is one linear pass, and the world-capability closure is computed once per run.
- Cache on `GraphState.originalLink` (#22360), keyed by (module source hash, function source span, fact-set digest). There is no certificate store.
- **Gotcha:** each owner's check relinks the candidate, about 1,800 times on Tana. Key facts and slot sets on original-link addresses, and map them through the cell correspondence. Never recompute per move: the Tana vendor stand-in alone gives the heap about 129M edges, so per-record edge passes cost seconds (`lean-perf`).
- Fuel bounds are small constants per function (unmeasured).

## Generality

| Library                 | Function                      | Fragment additions                                             |
| ----------------------- | ----------------------------- | -------------------------------------------------------------- |
| clsx (Excalidraw icons) | `o`/`n`                       | `arguments`, `Array.isArray`, string `+=`, `for…in`            |
| jotai                   | `atom(read, write)`           | own-module counter write (`keyCount++`): write fact, not local |
| zustand                 | `create(fn)` → `createStore`  | calls the caller's `fn`: facts composed over the argument      |
| lodash                  | `throttle`/`debounce` factory | closure allocation only                                        |
| localforage             | `createInstance(opts)`        | touches drivers and `self`: world requests, refused            |
| app code                | e.g. Excalidraw's icon `_`    | same pass; no vendor/app distinction                           |

## Staging

Each row is one PR. Sizes are Lean + tests.

| #   | PR                                                                                                                                    |       Lines | Depends on                                | Unblocks                              |
| --- | ------------------------------------------------------------------------------------------------------------------------------------- | ----------: | ----------------------------------------- | ------------------------------------- |
| F1  | Checked in `Move.lean`: `SeesObjects`, `LocalWithObjects`, `localWithObjects_inRegion_commute`                                        |         350 | —                                         | nothing alone                         |
| F2  | `FunctionFacts.lean`: fragment, `inferCall?`, `NoWorld`/`NeverThrows`/`Writes`, soundness                                             |         900 | F1, C's fragment                          | C's IIFEs/enums through the same path |
| F3  | Split stand-ins into lowered and opaque units (§ 6)                                                                                   |         500 | F2                                        | `X=Ve(cb)` creation (26 sites)        |
| F4  | `Object.*`/`Array.isArray` on program objects under `ecmascript`, so `__toESM` and React's init don't hand objects to the world       |         600 | F3; may overlap D0/F (`may-throw-design`) | `W` unhanded in Excalidraw            |
| F5  | `writeOnce_stable`, `nonConfigurable_stable`, `code_stable`; init facts                                                               |         800 | F2                                        | nothing alone                         |
| F6  | Whole-program write classification + world-capability closure (§ 4), on `originalLink`                                                | 1,500–2,000 | F2, F5                                    | nothing alone                         |
| F7  | `factCall?` pivot arm + `.default` resolution. **First slice: editor `He.default.memo` (17) and main `X.default.createContext` (12)** |         450 | F1–F6                                     | up to 29 sites, if § 4 holds there    |
| F8  | Getter resolution (`X.forwardRef`, `(0,ns.k)`) and `jsx`                                                                              |         400 | F7, prototype seal                        | up to 39 more main sites; `jsx`       |
| F9  | Icons: facts for `_` and clsx                                                                                                         |         250 | F8                                        | editor ~160 icons                     |

- Through the first slice (F1–F7): about 5,100–5,600 lines. All rows: about 5,750–6,250.
- Order: F1, F2 and F3 in parallel with C; F4/F5 after F2; F6 last before F7. Measure the § 4 outcome on Excalidraw right after F6, before F7 promises any count.
- The editor `He.default.memo` sites are the likeliest to pass first: they follow React's init in the same chunk and precede main's hand-offs.

## Risks

- **§ 4 fails early.** A single unclassified write site, or a single hand-off of a React-reaching value, refuses every factory move that reads the affected slots. Excalidraw has 131 main units naming a React namespace outside the simple shapes; Tana's vendor chunk is opaque. This is the main risk; F6's measurement decides whether F7 is worth landing.
- **Evaluator-wide invariants** (F5, F6) need fuel induction over the whole evaluator, including `Request` dispatch. Their size class is `EvaluatorFrame.lean`'s; ±50% on F6.
- **Model gaps in `__toESM`**: `for (let d of i(b))` iterates an array that `getOwnPropertyNames` returns; F4 must give a modeled array.
- **Coordination**: B is replaced by F3; C's fragment is F2's base; the guarantee audit owns where runs stop (`unknown`) and what moves past such points mean.

## Owner decisions requested

- The approach: proven inference over the whole input, no new promise. Theorem statements unchanged.
- Use of the `ecmascript` internal facts and the browser-host `typeof reportError` listed above.
- Splitting stand-ins by unit (§ 6), which narrows what the stand-in premise covers without changing its wording.
