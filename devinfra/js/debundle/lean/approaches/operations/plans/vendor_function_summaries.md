# Vendor function summaries

Goal: move top-level initializers that call vendor factories (`createContext`, `forwardRef`, `memo`, `jsx`), proving what each call does from the vendor's lowered CoreJS code, not from a vendor promise. Replaces item G of [setup_time_initializers.md](setup_time_initializers.md) and absorbs B, C and F's front end. Design and estimate only; nothing here is implemented. New promises and the program-dependent promise in § Promises need owner approval first. Names follow #22300 (`CoreJS.HostPromise`, `--host-promise`, verdict `hostPromises`).

Paths relative to `devinfra/js/debundle/lean/`. Bundle: Excalidraw 0.18.1 with React 19.3.0 (`may-throw-design` bbr artifact, devel `0a7edc4795`).

## Findings

1. **React 19 factory bodies are tiny and argument-blind.** Editor chunk `chunk-PN7KOLDJ.js`, React's CommonJS body `var po=Ve(W=>{…})`:
   - `W.createContext=function(e){return e={$$typeof:mf,_currentValue:e,…,Provider:null,Consumer:null},e.Provider=e,e.Consumer={$$typeof:gf,_context:e},e}`
   - `W.forwardRef=function(e){return{$$typeof:wf,render:e}}`
   - `W.memo=function(e,t){return{$$typeof:yf,type:e,compare:t===void 0?null:t}}`
   - jsx-runtime `var f1=Ve(Jn=>{…})`: `function c1(e,t,a){var i=null;if(a!==void 0&&(i=""+a),t.key!==void 0&&(i=""+t.key),"key"in t){a={};for(var n in t)n!=="key"&&(a[n]=t[n])}else a=t;return t=a.ref,{$$typeof:J5,type:e,key:i,ref:t!==void 0?t:null,props:a}}`; `Jn.jsx=Jn.jsxs=c1`.
   - The first three read only closure `var` cells (`mf`, `gf`, `wf`, `yf`), never their arguments' contents, and allocate fresh objects. A `var` cell is readable from function entry, so they complete in every state, whatever the cells hold. React 19 production has no `ReactCurrentOwner`: `jsx` reads no React state, only its `props` argument and, on a miss, `%Object.prototype%`.
2. **Call sites** (acorn census, script `census.mjs` in this task's scratch, not committed):

   | Chunk  | Units | Namespace aliases `X=T(R(),1)` | Direct factory sites                                                                             |                                  Other units naming a namespace |
   | ------ | ----: | -----------------------------: | ------------------------------------------------------------------------------------------------ | --------------------------------------------------------------: |
   | main   | 1,628 |                            306 | 45: `X.forwardRef` 20, `X.default.{createContext 12, forwardRef 4, memo 8}`, `X.createContext` 1 | 131 (e.g. `(0,ua.createContext)(…)`, `yO.reduce(…forwardRef…)`) |
   | editor | 1,787 |                  2 (`He`, `c`) | `He.default.memo` 17                                                                             |                                   ~160 icons `_((0,c.jsxs)(…))` |

   Icons also call the app wrapper `_` (spreads a module record, calls clsx `ao` from stand-in `chunk-NBEOJN3D.js`).

3. **Callee resolution path.** `Lt.forwardRef(…)`: cell `Lt` (a unit of the same original module) → `__toESM` namespace (fresh per alias; `__copyProps` `l` defines **non-configurable** accessors `get:()=>b[d]`; `default` is a non-writable, non-configurable data property holding the exports) → React's `module.exports` `W` (plain writable data properties, assigned in the CJS body) → closure → body. Only `W`'s own properties are ordinary mutable state; the namespace hops are fixed by JS semantics, and the getter's cells `b` (exports) and `d` (per-iteration key) are never reassigned in the helper text.
4. **React's init ends `unknown` whenever the model runs it** (probe [`b8ea87bb`](https://app.buildbuddy.io/invocation/b8ea87bb-512d-40dd-955f-38930b1094c5), `corejs --ast`): `Symbol.for` ("ambient member Symbol.for is reached", also inside a callback a lowered helper calls), `Object.assign` and `Array.isArray` ("a property of host value …"), `Array.prototype.reduce` ("host function … is called"). `NormalEquivalent`/`ThrowEquivalent` relate only `ok`/`throw` endings, and the README puts `unknown` outside the guarantee, so a guarantee says nothing about runs past such a point. The checker does not exploit it: in the same probe a correct move after the point is accepted and a wrong one (a log reordered) is refused, because acceptance comes from local lemmas. In Excalidraw React's body is reached only through stand-in `Ve`/`ra` (`__commonJS`/`__toESM`). Whether that is empty depends on whether a world that reproduces JS without calling back into React's body (simulating its effects with opaque functions) satisfies the stand-in premise. Lowered units that reach `unknown` whatever the world answers (e.g. main `Na=yO.reduce(…)`) are empty past their position under any reading. Reported to the owner separately. React's init also needs `Object.prototype.hasOwnProperty` and `typeof reportError`. React-dom is also lowered in `main` (`V_=kn(ma=>{…})`, `Z9=kn(…)`), and its init writes React's internals `be.S`, which is a different object from `W`. **Consequence:** summaries from code need React's init modeled through to normal completion.
5. **Tana** (bounded runs, `setup_time_initializers.md` § Tana web): `ut.createContext(void 0)`, with `ut` read from a separate vendor chunk, which is an untouched stand-in. The Rollup-style interop runs `requireReact()` inside the stand-in's init, so the world runs React's init and holds `W`. From-code summaries still work for the bodies, but preserving `W`'s properties across world talk needs the promise in § Promises.

## Design: one mechanism

**Lowered code + proven summaries + settled facts.** A checker symbolically evaluates a CoreJS function or unit body in a fixed fragment and returns a summary with a soundness proof. Summaries cover vendor factories (G), esbuild helpers (B: `__commonJS`, F: `__toESM`), closed IIFEs (C) and `__publicField` (E, with a write footprint). No helper is pinned by its text: the summary is proven from whatever code is there.

### 1. Footprint locality (generalizes `Local`)

`Local r R` ([`Move.lean`](../../../EsmSplit/CoreJS/Move.lean)) lets a pivot read only its region and the cells `R`. A summarized call also reads objects of other regions, such as `W` and the namespace.

```lean
-- FootprintLocal.lean (new)
abbrev Footprint := HeapNode → Prop
structure SeesIn (r : Nat) (F : Footprint) (s t : State W) : Prop where
  sees : Sees r (fun a => F (.cell a)) s t
  objs : ∀ a, F (.obj a) → s.objAt a = t.objAt a
def LocalIn (r : Nat) (F : Footprint) (m : M W α) : Prop :=
  ∀ s t a s', SeesIn r F s t → m s = .ok a s' → ∃ H C, s' = s.put r H C ∧ m t = .ok a (t.put r H C)
theorem LocalIn.of_local (h : Local r R m) : LocalIn r (fun n => ∃ a, n = .cell a ∧ R a) m
theorem LocalIn.bind … -- as Local.bind
-- generalizes `local_units_commute` (Move.lean): disjoint regions, neither footprint meets the other's region
theorem localIn_units_commute (hij : i ≠ j) (h1 : LocalIn (i+1) F1 (execStmt n e1 st1))
    (h2 : LocalIn (j+1) F2 (execStmt n e2 st2)) (hF1 : ∀ x, F1 x → x.addr.region ≠ j+1)
    (hF2 : ∀ x, F2 x → x.addr.region ≠ i+1) : Commute (runUnit n e1 i st1) (runUnit n e2 j st2)
```

### 2. Call summaries

```lean
-- Summary.lean (new)
/-- What a call of `callee` needs, reads and leaves. Region-agnostic: calls run in the caller's region. -/
structure CallSummary (W : World) (Facts : State W → Prop) (callee : Val) where
  args : State W → List Val → Prop          -- e.g. `True`; for `jsx`: own-region plain data, primitive key
  footprint : Footprint                      -- closure cells, `W`'s slots, namespace nodes
  bound : Nat
  local_ : ∀ r n this as, LocalInArgs r footprint as (callFn n callee this as : M W Val)
  total : ∀ s this as, Facts s → args s as → ∀ n, bound ≤ n →
    ∃ v t, callFn n callee this as s = .ok v t ∧ FreshIn s.region s t v
/-- The checker: symbolic evaluation of `f`'s body in the summary fragment. -/
def summarize? (facts : FactSet) (f : Func) (env : Env) : Option (Σ' S, PLift (CallSummary W facts.Holds (.closure f env)))
theorem summarize?_sound … -- by construction (returns the proof), as `pureInitializer?`
```

- `LocalInArgs`: the footprint plus every node reachable from `as` through own data properties (for `jsx` props); the args themselves are allocated by the pivot, so they live in its region.
- Fragment, shared with C's `Expr.closedCall` ([setup_time_initializers.md](setup_time_initializers.md) § C), extended by: reads of closure `var`/`let`/`const` cells (`var`: always readable; `let`/`const`: initialized per `Facts`), `===`/`!==`/`void 0`/`typeof`, conditional expressions, `in`, and `for…in` over a fresh own-region object. `jsx` also needs `""+x` on primitives and the miss path to `%Object.prototype%` under § Promises. Calls inside a body must go to closures that already have a summary (composition by `CallSummary` lookup in `Facts`).
- Fuel: `bound` is explicit; below it the result is `.fuel` on both sides, as in `completionChecked_sound` ([`ThrowPivot.lean`](../../../EsmSplit/CoreJS/ThrowPivot.lean)).
- **Init summaries**: the same checker run on a CJS body (`W=>{…}`) or a helper call, giving a postcondition instead of `FreshIn`: "if it returns normally, `W.createContext` is a data property holding closure (part p, env with cells `mf`,`gf`)". Each one establishes settled facts.

### 3. Settled facts and their horizon

`Facts` is a finite set of heap facts about nodes outside the pivot's region:

| Fact kind                                  | Example                                                | Why it stays true                                      | Proof                                          |
| ------------------------------------------ | ------------------------------------------------------ | ------------------------------------------------------ | ---------------------------------------------- |
| cell holds value, binding never reassigned | main `Lt` ↦ ns; getter `b` ↦ `W`, `d` ↦ `"forwardRef"` | no assignment to the name anywhere in its scope's code | `writeOnce_stable` (global, syntactic premise) |
| non-configurable own property              | ns `.forwardRef` accessor, ns `.default` data `W`      | [[DefineOwnProperty]] validation, no `delete`          | `nonConfigurable_stable` (global)              |
| closure code and captured cells            | `W.forwardRef`'s closure = part p, env ∋ `wf`          | internal slots: only `alloc` writes them               | `code_stable` (global, small)                  |
| ordinary writable property                 | `W.createContext`, `W.memo`, `Jn.jsx`                  | nothing in the horizon writes it                       | horizon (below) or promise                     |

- `writeOnce_stable`, `nonConfigurable_stable`, `code_stable`: evaluator-wide invariants by fuel induction, the same shape as [`EvaluatorFrame.lean`](../../../EsmSplit/CoreJS/EvaluatorFrame.lean). World requests also go through the model's operations (`Request/*`), so the world is covered too. Opaque code's `writeVar` names a binding by position in the code's names, so a write-once check also scans opaque units' and stand-ins' text, which is sound under the existing stand-in premise.
- **Horizon** of a writable fact `(a, k)` established by unit `u₀`: the first unit after `u₀` in the linked schedule that is not
  1. _reach-isolated_: its capture nodes and the world's `handed` set lie in an envelope `A` that excludes every node reaching `a` (complement of the backward closure of `a`'s region over the linked state, closed by construction; existing `Access`/`ReachFrame` machinery, the #22148 envelope generalized from one region to a node set); or
  2. _summarized-local_: `LocalIn (u.id+1) F_u` with `a ∉ F_u`-writes, i.e. it writes only its own region (allocation-only declarations, summarized calls, `X.displayName=…` on a fresh own-window object per E's window rule); or
  3. covered by the promise in § Promises, if declared.
     Computed **once per linked state** and cached; every call site before the horizon gets the fact.
- Region granularity is too coarse here: react-dom's `be.S=…` writes React's region, but not `W`. Writable facts are tracked per `(object, key)`.
- **Which chunk must be settled first**: the unit that establishes each fact, i.e. the first call of `require_react()` (`He=ra(mo())` in editor), must be in the pivot's `pre`. The check is `cellReady`-style ([`LinkedPivotInit.lean`](../../../EsmSplit/CoreJS/LinkedPivotInit.lean)) over the linked schedule, so it holds across chunks and worker modules alike: unit ids and regions are global in the linked program.

### 4. The pivot rule

New arm in `checkMove` ([`LinkedPivotCertificate.lean`](../../../EsmSplit/CoreJS/LinkedPivotCertificate.lean)), before the `nonLocalAllocation` refusal:

```lean
-- LinkedPivotCheck.lean: `x = callee(args)`, `x = (0, ns.k)(args)`, `x = ns.default.k(args)`;
-- callee resolves through settled facts to a summarized closure; args allocation-only.
def summarizedCall? (facts : FactSet) (pivot : LinkedUnit) : Option (PLift (SummarizedPivot facts pivot))
structure SummarizedPivot (facts) (pivot : LinkedUnit) : Prop where
  local_ : ∀ w n, LocalIn (pivot.id + 1) (footprint facts pivot) (execStmt n pivot.env pivot.stmt : M w Flow)
  completes : ∃ bound, ∀ w hw display n, bound ≤ n → ∀ t, PivotReadyIn facts (linkState w display ready) pivot t →
    ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u
-- crossed units: each reach-isolated from `footprint` (KeptPivot envelope) or summarized-local (`localIn_units_commute`)
theorem summarizedAgree … : RunsAgree intrinsics ready (pre ++ crossed ++ [pivot] ++ suffix) (pre ++ [pivot] ++ crossed ++ suffix)
```

- Normal outcomes: `runUnits_pivot` ([`LinkedPivot.lean`](../../../EsmSplit/CoreJS/LinkedPivot.lean)) with per-unit commutation, from `KeptPivot.frame` for isolated units and `localIn_units_commute` for summarized ones.
- Throws: `checkedReads_throw`'s argument with `PivotReadyIn` (facts hold at the pivot's new position, i.e. horizon ≥ its old position) in place of `PivotReady`.
- **QuietAhead** is not involved: the pivot completes by `completes`, as for `readsAgree`. The derived pre-filter (`runAheadShape`, plan item A) gains a `summarizedCall` disjunct.
- `Preserves`, `NormalEquivalent`, `ThrowEquivalent` and `GraphState.preservesBaseline` are unchanged.

### 5. Cross-chunk: vendor modules lowered per unit

- Today an untouched module is one opaque stand-in. Instead, **lower vendor modules unit by unit under a no-`unknown` guard**: a unit is lowered only if the summary checker proves its run never ends `unknown` under the promises in force. Otherwise it stays one opaque unit under the existing delegation premise. Splitting a stand-in (per `may-throw-design`): modeled declarators become units of their own at their source positions; the opaque pieces get only the names they syntactically reference, never a lowered binding's name (or `writeVar` could overwrite it), and `View` after an uncaught throw mid-module must stay equal.
- The runtime chunk `chunk-BLPUKQJE.js` then lowers `g=Object.create`, …, `k=Object.prototype.hasOwnProperty`, `n` (`__commonJS`), `l` (`__copyProps`) and `o` (`__toESM`, exported as `c`), while the `require` shim `m` (`new Proxy`) stays opaque. That replaces B's byte pinning and its "never lower the runtime chunks whole" rule. A unit that would make the run `unknown` is never lowered, so lowering never introduces vacuity.
- The same guard flags Finding 4: `He=ra(mo())` fails the guard until React's init is modeled. The CLI should report "vendor init reaches `unknown`: <first construct>" as a diagnostic.
- Tana: the vendor chunk's React section (`requireReact_production` and friends) lowers like this. Its call from the stand-in init still goes through world talk, so `W` is handed, and preservation needs the promise.

### 6. `__commonJS` first call vs cached call

Two summaries of the same thunk, chosen by a fact about its cache cell `b`:

- `b` holds an object (`settled`): returns `b.exports` and reads only `b`. Summarized-local, so it can move.
- `b` is `undefined`: runs the CJS body (the init summary), which writes the cache cell, another unit's region. Not local, so the first call stays pinned. This is the existing rule in `setup_time_initializers.md` § `__toESM`, now a refusal from the checker ("first call of `require_x` would move").

`__toESM` of a cached thunk (F's `X=T(R(),1)`, 320 sites): summarized from `o`/`l`'s code given `standard-globals`' `Object` facts (for `getOwnPropertyNames`, `create`, `getPrototypeOf`, `defineProperty`, `getOwnPropertyDescriptor`, `hasOwnProperty`) and `unmodified-Function-prototype` (`k.call`). Its read footprint is `W`'s own keys and `__esModule`. These are writable facts, so they need the same horizon or promise as `W.createContext`. F's `settled-cjs-exports` becomes the § Promises `settled-exports` promise, only for keys and only where the horizon fails.

## Promises

Prefer proof; each line below names the case where proof is impossible.

| Promise                                                   | Status                                                               | Needed for                                                                                           | Why proof can't replace it                                                                                                                                                                                                             |
| --------------------------------------------------------- | -------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Object` intrinsics (+ `Object.assign` on CoreJS objects) | internal facts of `standard-globals`                                 | React init `so(nU,ti.prototype)`; `__toESM`                                                          | host global                                                                                                                                                                                                                            |
| `Symbol` + registered-symbol model (`Symbol.for`)         | internal facts of `standard-globals`                                 | React init, jsx-runtime init                                                                         | host global                                                                                                                                                                                                                            |
| `Array.isArray` identity read                             | internal fact of `standard-globals`, not a separate promise          | React init                                                                                           | host global                                                                                                                                                                                                                            |
| `unmodified-{Object,Function}-prototype`                  | approved, built by `may-throw-design`                                | `jsx` misses on props (`key`, `ref`), `for…in`; React's `hasOwnProperty` read; `__toESM`'s `k.call`  | `%Object.prototype%` is reachable from all code. Formalized as `World.sealed` (a write to a sealed object evaluates to `unknown`, for lowered code and world requests alike); a sealed object can't change, so reads need nothing more |
| `typeof reportError` observed without effect              | browser-host group (may-throw-design's `browserGlobals`)             | React init                                                                                           | host global                                                                                                                                                                                                                            |
| **`settled-exports:<module>`** (vendor)                   | **new program-dependent promise, owner approval (statement change)** | writable facts on `module.exports` (`W.createContext`, …; `__toESM`'s key snapshot) past the horizon | world talk that was handed `W` (Tana always) or unsummarized lowered code reaching `W`                                                                                                                                                 |

- `settled-exports:react`: "After React's CommonJS body returns, no code writes, deletes or redefines an own property of its `module.exports`." It is narrower than G's `react-pure-factories`: what the factories do is proven, and only "nobody overwrites React's exports" is assumed. It is also narrower than F's `settled-cjs-exports`, because the horizon handles any case that can be proven.
- **Form** (fits #22300's catalog shape, per `import-meta-checker`): constructor `HostPromise.settledExports (module : String) (source : Program) (nodes : List SettledNode)` with `Satisfied w := ∀ display n, NeverWrites (runProgram w display n source) nodes`. `Preserves (HostPromise.Worlds ps) source output` keeps its form; the world set gets smaller. The candidate side follows inside the move lemma: `pre` and `crossed` are source units.
  - `catalog`/`ofId` map bare ids to closed values, so Main parses `settled-exports:<module>` and instantiates it after the graph is decoded; `GraphState.init` checks that its `source` is the baseline it proves against.
  - Drop `deriving DecidableEq` on `HostPromise` (a `Program` field) or compare ids in tests.
  - Its text states that it constrains the program, not only the host, over the same world quantifier. **Owner sign-off as a statement change.**
- The CLI lists, per accepted move, the promise ids it used; each `hostPromises` entry gains `usedBy` move indices, filled by Main from the check results.

## Scaling

- Summaries are per function, not per site: React needs `createContext`, `forwardRef`, `memo`, `jsx` (= `jsxs`), plus the init summaries of `po`/`f1` and the helper summaries `n`, `c`, `l`. That is about 10 checks per bundle. The checker's cost is linear in body size; React's whole CJS body is 7,969 bytes, and the init summary walks it once.
- Cache: no certificate store exists (README § Certificates is a plan). Summaries and horizons hang on `GraphState.originalLink` (#22360), the per-run original link, keyed by (module source hash, function source span, fact-set digest). A hit re-runs the summary's soundness check against the actual code, which is cheap, because no proof terms are stored.
- Horizon: one backward closure per settled object per run, over `originalLink`'s `IncomingRegions` index (the region-level incoming-edge map, checked complete; `lean-perf`), with an object-level refinement for `W`. Never per window or per move: on full Tana the vendor stand-in alone gives the heap about 129M edges (7,090 functions × 18k-cell lists), so a per-record edge pass (`accessOk`, `Obj.nodes`) costs seconds. **Gotcha:** each owner's check relinks the candidate, so anything keyed on the candidate state is recomputed about 1,800 times on Tana. Key facts and horizons on original-link addresses, and map them to the candidate through the existing cell correspondence.
- Fuel: `bound` per summary is a small constant (unmeasured guesses: createContext ≈ 12, `jsx` ≈ 40 + 6·|props|). Unit fuel `n` is unchanged by moves.

## Generality

The same checker, with no React-specific code:

| Library                                      | Function                      | Fragment additions                                                              | Promise beyond the table                          |
| -------------------------------------------- | ----------------------------- | ------------------------------------------------------------------------------- | ------------------------------------------------- |
| clsx (`chunk-NBEOJN3D.js`, Excalidraw icons) | `o`/`n`                       | `arguments`, `Array.isArray`, string `+=`, `for…in`                             | `standard-globals`, `unmodified-Object-prototype` |
| jotai                                        | `atom(read, write)`           | counter cell write (`keyCount++`): own-module cell, write footprint             | none; not local, so E's window rule applies       |
| zustand                                      | `create(fn)` → `createStore`  | calls the user's `fn` with `set`/`get`: compositional summary over the argument | none if `fn` is summarized                        |
| lodash                                       | `throttle`/`debounce` factory | closure allocation only at call time                                            | none                                              |
| localforage                                  | `createInstance(opts)`        | `new LocalForage(opts)` touches drivers and `self`                              | host promises; likely stays out                   |

## Staging

Each row is one PR. Sizes are Lean + tests. "Unblocks" counts Excalidraw sites (the census above).

| #   | PR                                                                                                                                                                                                           |     Lines | Files | Depends on                                 | Unblocks                                                  |
| --- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------: | ----: | ------------------------------------------ | --------------------------------------------------------- |
| S0  | First-`unknown` diagnostic. A faithful replay with stand-ins needs a Node world that speaks the Request protocol (`corejs --ast` refuses the real bundle: `ImportExpression`/`MetaProperty`, bbr `f2d6873d`) | 1000–1500 |     4 | —                                          | nothing; locates where guarantees stop covering real runs |
| S1  | `FootprintLocal.lean`: `SeesIn`, `LocalIn`, `localIn_units_commute`                                                                                                                                          |       350 |     2 | —                                          | nothing alone                                             |
| S2  | `Summary.lean`: fragment, `summarize?`, soundness; reuse C's `closedCall`                                                                                                                                    |       900 |     4 | S1, C                                      | C's IIFEs/enums through the same path                     |
| S3  | Per-unit vendor lowering with the no-`unknown` guard (replaces B's pinning)                                                                                                                                  |       500 |     5 | S2                                         | B's `X=Ve(cb)` (26 sites)                                 |
| S4  | React init modeled: `Symbol.for` registry, `Object.assign`, identity reads, `typeof reportError` (promises: owner, one by one)                                                                               |       750 |     7 | D0, H (`Symbol`), S3                       | React init reaches normal completion (Finding 4)          |
| S5  | Settled facts: `writeOnce_stable`, `nonConfigurable_stable`, `code_stable`, init summaries, horizon                                                                                                          |      1100 |     6 | S2                                         | nothing alone                                             |
| S6  | `summarizedCall?` pivot arm + `.default` resolution; **first slice: `X.default.createContext` (main 12) and `He.default.memo` (editor 17)**                                                                  |       450 |     4 | S1, S2, S4, S5, F's `__toESM` model        | 29 sites, if the horizon reaches them; else S7            |
| S7  | `settled-exports` program-dependent promise (owner)                                                                                                                                                          |       300 |     4 | S5                                         | horizon failures; all of Tana                             |
| S8  | Getter resolution (`X.forwardRef`, `(0,ns.k)`) and `jsx` (`unmodified-Object-prototype`)                                                                                                                     |       400 |     3 | S6, `may-throw-design`'s prototype promise | main 21 more, `jsx` sites                                 |
| S9  | Icons: summaries of `_` and clsx                                                                                                                                                                             |       250 |     2 | S8                                         | editor ~160 icons                                         |

- **Smallest first slice**: S6 on `.default.createContext`/`.default.memo`. `.default` is a non-writable, non-configurable data property, so the resolution needs no getter summary. Total with prerequisites S1–S6 is about 4,050 lines, plus F's `__toESM` modeling (F's own estimate, about 1,100 lines without its promise). G alone on top of those (S6–S9) is about 1,400 lines.
- A cheaper first slice that is still from code: drop S4 and S6's horizon, and take every writable fact from `settled-exports` (S7 before S6). The bodies stay proven. But React's init still ends `unknown` when the model runs it (Finding 4). Not recommended.
- PR order: S0, S1 and S2 in parallel. S3 and S5 after S2. S4 in parallel with S5 (promises go to the owner first). Then S6, then S7/S8/S9.

## Risks

- **Horizon too short.** `main` has 131 non-fragment units naming a React namespace (e.g. `Na=yO.reduce(…forwardRef…)` calls `Array.prototype.reduce`, which ends `unknown`; react-dom's init). Any of them ahead of a site ends the proof-only horizon there. Measure after S5 before S6 promises a count. If it is short, S7 is what unblocks the sites, not S6.
- **Global invariants are evaluator-wide proofs.** `nonConfigurable_stable` and `writeOnce_stable` need fuel induction over the whole mutually recursive evaluator, including `Request` dispatch, the same size class as `EvaluatorFrame.lean`. They are in S5's 1,100 lines with about ±40% uncertainty.
- **Model gaps in `__toESM`.** `for (let d of i(b))` over an array returned by `getOwnPropertyNames` needs array iteration modeled for host-created arrays (`IteratorFrame.lean`).
- **Promise creep.** S4 adds internal facts under `standard-globals` and one `browserGlobals` fact; owner approves each. `settled-exports` is the only vendor-specific promise.
- **Coordination.** B, C and E change shape under this plan (B → S3, C's fragment → S2's base). Agree with `may-throw-design` before either side lands code. `lazy-cycles-design`: summarized calls are not new crossings; no interaction expected beyond the shared schedule check.

## Statement and assumption changes (owner first)

- Theorems: none. `Preserves`, `RunsAgree`, `GraphState.preservesBaseline` keep their statements. New lemmas only.
- Promises: `Object`, `Symbol`/`Symbol.for` and `Array.isArray` facts are internal to the single `standard-globals` promise (owner rule: standard ECMAScript facts are one promise); `typeof reportError` joins the browser-host group; `unmodified-Object-prototype` (approved).
- New program-dependent promise `HostPromise.settledExports` (`settled-exports:<module>`): owner sign-off as a statement change. It is the only promise that mentions the source program.
- Stand-in premise: unchanged in wording. Per-unit vendor lowering (S3) shrinks what it covers.
