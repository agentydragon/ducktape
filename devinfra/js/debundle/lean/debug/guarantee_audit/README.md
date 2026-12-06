# Audit: is the operations CLI's guarantee vacuous?

Question (2026-12-05): do `unknown` endings make `Preserves` say nothing about realistic programs?

**Answer: yes, as stated.** `Preserves` compares only runs that end `.ok` or `.throw`. A run ending `unknown` (or never ending) in a world is excluded from both sides; the candidate need only also fail to finish. That holds for the _whole_ run, so the effects before the `unknown` point are not compared either. Realistic programs end `unknown` in every browser-faithful world: any init-time `console.log`, `Array.prototype.push`, `new Map()`, or `Symbol.for` inside a function does. On Excalidraw, **every** owner the CLI accepts (12/12 full, 38/38 selected) lies after such a point. So none of these acceptances has a non-vacuous Lean guarantee for a real browser.

**The checker does not exploit this.** Its rules are local and proven for any prefix outcome, and every fixture below behaves the same in Node before and after the split. Order-changing moves are refused with or without an `unknown` prologue. So acceptances are probably right, but the evidence is the rule design and the Node tests, not the theorem. A future rule that is unsound only on paths the model ends `unknown` would still pass the Lean kernel.

## 1. Semantics, quoted

`Res` ([`Value.lean`](../../EsmSplit/CoreJS/Value.lean)):

```lean
/-- How a computation ends. `unknown`: it reached code the model does not define. `fuel`: the bound ran out. -/
inductive Res (W : World) (α : Type) where
  | ok (a : α) (s : State W)
  | throw (v : Val) (s : State W)
  | unknown (why : String) (s : State W)
  | fuel
```

`Ends` ([`Fuel.lean`](../../EsmSplit/CoreJS/Fuel.lean)) excludes only `fuel`:

```lean
def Ends (W : World) (display : Display) (P : Program) (r : Res W Unit) : Prop :=
  ∃ n, runProgram W display n P = r ∧ r ≠ .fuel
```

`NormalEquivalent` ([`LinkedBehavior.lean`](../../EsmSplit/CoreJS/LinkedBehavior.lean)) mentions only `.ok`:

```lean
def NormalEquivalent (worlds : World → Prop) (source candidate : Program) : Prop :=
  ∀ w,
    worlds w → ∀ display (final : State w),
      Ends w display source (.ok () final) ↔ Ends w display candidate (.ok () final)
```

`ThrowEquivalent`/`Preserves` ([`ThrowEquivalent.lean`](../../EsmSplit/CoreJS/ThrowEquivalent.lean)) mention only `.throw`:

```lean
def ThrowsWith (w : World) (display : Display) (P : Program) (v : Val) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ n t, runProgram w display n P = .throw v t ∧ t.out = out ∧ t.world = world ∧ View t v = view

def ThrowEquivalent (worlds : World → Prop) (source candidate : Program) : Prop :=
  ∀ w, worlds w → ∀ display v out (world : Host w) view,
    ThrowsWith w display source v out world view ↔ ThrowsWith w display candidate v out world view

def Preserves (worlds : World → Prop) (source candidate : Program) : Prop :=
  NormalEquivalent worlds source candidate ∧ ThrowEquivalent worlds source candidate
```

Consequences, per world `w`:

| Source run in `w`                      | What `Preserves` requires of the candidate in `w`                                       |
| -------------------------------------- | --------------------------------------------------------------------------------------- |
| ends `.ok final`                       | ends `.ok final` (same output, host state, heap)                                        |
| ends `.throw v` (+ out, host, view)    | ends with the same throw                                                                |
| ends `unknown` at any bound ≥ some `n` | does not end `.ok` or `.throw`. Output, host effects and state before the stop are free |
| `fuel` at every bound (diverges)       | same as `unknown`                                                                       |

- `unknown` endings are excluded, not equivalent to anything. The statement is vacuous for `w`, except the non-finishing condition.
- **Fuel:** `Ends` takes `∃ n`, and `fuel_mono` makes the ending unique. Quantifying over fuel does not bring back the `unknown` case.
- **Worlds:** the `∀ w` helps only if some world drives the source run to `.ok`/`.throw`. A **world-independent** `unknown` makes every world vacuous: one where the evaluator stops without asking the world, or with any answer a browser could give. Opaque units and stand-ins are _world-dependent_. `talk` lets some world model them, so they do not cause vacuity by themselves.
- Proof: [`GuaranteeAudit/Vacuity.lean`](GuaranteeAudit/Vacuity.lean) `preserves_of_noVerdict`. If neither program ever ends `.ok`/`.throw` in an allowed world, `Preserves` holds, whatever either prints. `symbolFor_unknown`: `symbolMember "for"` is `unknown` in every world and state (`rfl`). `vacuity_axioms_test` passes ([bbr](https://app.buildbuddy.io/invocation/c78b392a-9740-4a98-8e53-a86382228c71)).

The exact route (`checkExactMove`) proves more: `runProgram` equality at every fuel, including `unknown` states. But `checkLinkedMoveNaming` turns it into `Preserves` (`preserves_of_runs`), and `Transition`/`ProvenCoreJS` store only `Preserves`. The CLI verdict does not report `.allOutcomes` vs `.normalCompletion`, so the stronger fact is lost.

### World-independent `unknown` sources (non-exhaustive)

From `Value.lean`/`Eval.lean` (`grep -n 'unknown s\?!\?"'`). "Answered" means: stops whatever the world answers, as long as the answer is a host identity (any browser-faithful world).

| Construct                                                                                                                                       | Site                                                              | Condition                                                                   |
| ----------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------- | --------------------------------------------------------------------------- |
| `console.log(…)`                                                                                                                                | `hostMember` → `a property of host value console`                 | answered `console` (no world profile models `log` outside `node-recording`) |
| host function not in `worldFunction` (`Array.prototype.push`, …), or object args                                                                | `hostCall` → `host function {name} is called`                     | always                                                                      |
| `new Map()`, `new Set()`, … (host constructors)                                                                                                 | `evalNew` → `host value {name} is constructed`                    | answered binding                                                            |
| `Object.create`, `Object.getOwnPropertyNames`, … (all but `defineProperty`)                                                                     | `hostMember` → `a property of host value Object`                  | answered binding                                                            |
| `Symbol.for` in a function body                                                                                                                 | `opaqueAmbientMemberRef` → `ambient member Symbol.for is reached` | always (no world call)                                                      |
| `Symbol.for` read from the intrinsic                                                                                                            | `symbolMember` → `a property of host value intrinsic.Symbol`      | always                                                                      |
| property of a symbol/engine error, `instanceof` on unmodeled objects, `Function.prototype.toString`, array `defineProperty`, `for-in` shapes, … | `getPropWith`, `instanceOf`, …                                    | always                                                                      |

Top-level `Symbol.for(...)` lowered as an opaque unit in the fixtures (`probe` world: `unexpected opaque code`), so it is world-dependent there.

## 2. Fixtures

[`fixtures/`](fixtures/), runner [`audit.mjs`](audit.mjs) (`:audit`, manual). For each fixture: the CLI verdict (default flags, file-to-file), Node stdout of the original and split, and the CoreJS ending in three worlds. The run uses [`GuaranteeAudit/Probe.lean`](GuaranteeAudit/Probe.lean) (`:probe`, every module lowered):

- `probe` = `World.probe`
- `quiet`: opaque code returns `undefined`; host references are unanswered
- `answering`: as `quiet`, but host references answer with identities

```sh
bbr test //devinfra/js/debundle/lean/debug/guarantee_audit:audit --test_output=all
```

Run [b15d4820](https://app.buildbuddy.io/invocation/b15d4820-803e-405b-ba78-797645d4371c):

| Fixture               | Move                                                                                              | Verdict                                                           | Node, original = split | Source run ends (`answering`)                                                           | Guarantee says                            |
| --------------------- | ------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------- | ---------------------- | --------------------------------------------------------------------------------------- | ----------------------------------------- |
| `log_swap`            | `console.log("second")` ahead of `"first"`, after `Symbol.for`                                    | refused (`cannot exchange units 1 and 2; unit 2 may throw ahead`) | n/a (`first\nsecond`)  | `unknown` at #1: `a property of host value console`                                     | —                                         |
| `log_swap_control`    | same, no `Symbol.for`                                                                             | refused, same reason                                              | n/a                    | `unknown` at #1, same                                                                   | —                                         |
| `alloc_ahead`         | `const table = {…}` ahead of `Symbol.for`, `console.log`                                          | accepted                                                          | yes (`before`)         | `unknown` at #1 (`console`)                                                             | vacuous in every identity-answering world |
| `alloc_ahead_control` | same, no `Symbol.for`                                                                             | accepted                                                          | yes                    | `unknown` at #1 (`console`)                                                             | vacuous, same                             |
| `array_write`         | `const table` ahead of `registry.push(…)`, `console.log`                                          | accepted                                                          | yes (`after push`)     | `unknown` at #1 in **all three** worlds: `host function Array.prototype.push is called` | vacuous in every world                    |
| `commonjs_factory`    | `const table` ahead of `He = mo()` (esbuild `__commonJS` → React-style factory with `Symbol.for`) | accepted                                                          | yes                    | `unknown` at #3 in all three: `ambient member Symbol.for is reached`                    | vacuous in every world                    |

Order changes are refused whether or not an `unknown` precedes them. The `unknown` neither helps nor hurts acceptance here. Every accepted move here has a vacuous `Preserves`, including the `_control` ones without `Symbol.for`. `console.log` alone is enough.

`Probe.lean` reports the region at the stop as `module#ordinal` (CLI ordinals; imports count).

## 3. Prevalence on Excalidraw

`:excalidraw_probe` ([`excalidraw_probe.mjs`](excalidraw_probe.mjs)) probes the pinned graph. It also lists the `main`/`editor` top-level units (acorn, one per declarator; within ±1 of the CLI's ordinals, checked against a refusal naming `chunk-PN7KOLDJ.js` unit 365). Accepted owners come from `operations_resolved{,_selected}` with `--host-profile standard-globals` on `origin/devel` 4d978d01cf ([bbr 5a0c62d4](https://app.buildbuddy.io/invocation/5a0c62d4-63e6-42f2-ab8e-7411e810b5b4): full 12 owners/140 units accepted, selected 38/327). Units: [bbr 3ece48c3](https://app.buildbuddy.io/invocation/3ece48c3-f179-4d61-9cd8-f9f9d20facf8). Owners were mapped to units through each report's `renames[].binding`.

- **`--lower-all`:** every world that answers `Object` with an identity stops at `chunk-BLPUKQJE.js#0`, the esbuild runtime helpers (`a property of host value Object`, from `Object.create`). That chunk evaluates 4th of 9, before `editor` and `main`. **Every** move in a `--lower-all` run is vacuous.
- **Default (stand-ins, `main`+`editor` lowered):** the helpers are opaque, so the world decides. Editor unit 331 is `He=ra(mo())`. `mo`/`po` (units 6, 5) are `Ve(cb)` (`__commonJS`) with lowered callbacks; `po`'s callback calls `Symbol.for(...)` in a function body. A world that runs `__commonJS` as JavaScript calls back into `po`'s callback and stops at `ambient member Symbol.for is reached`, whatever it answers. `commonjs_factory` reproduces this. So browser-faithful runs end `unknown` at editor unit ≤ 331, and `main` runs after `editor`. My crude `quiet`/`answering` worlds return `undefined` from stand-ins and throw `not a function` at editor #5. That is an artifact of those worlds, not evidence.

| Run      | Accepted owners | after editor #331 or in `main` | units | non-vacuous for a browser-faithful world |
| -------- | --------------: | -----------------------------: | ----: | ---------------------------------------: |
| full     |              12 |                             12 |   140 |                                        0 |
| selected |              38 |       38 (37 editor, 1 `main`) |   327 |                                        0 |

Earliest accepted unit: `colors` at editor 365. `constants` is 385–471, `math/*` 482–540, `utils` 541–606.

Tana: not run. Its bundle has the same constructs, e.g. init-time `console`, `push` and React's factory, so expect the same.

## 4. History

| When       | PR     | Guarantee                                                                                                                                                                                          |
| ---------- | ------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 2026-11-22 | #18933 | Legacy route: `Guarantee` levels; `.allOutcomes` = `runProgram` equality at every fuel (incl. `unknown` state), `.normalCompletion` = `NormalEquivalent`.                                          |
| 2026-11-23 | #19576 | `NormalEquivalent` for a linked single-unit move.                                                                                                                                                  |
| 2026-11-29 | #20777 | split_proof `PLAN.md`: "equal outcomes in every modeled world at every fuel, including effects before an abrupt ending" (= `.allOutcomes`).                                                        |
| 2026-11-30 | #20865 | Operations CLI born. `Transition.preserves : NormalEquivalent (fun _ => True)` from the start, although its checker proved exact `runProgram` equality.                                            |
| 2026-11-30 | #21056 | Pivot fallback (allocation-only units ahead of effects). The checker now _proves_ only normal completion: "`checkHoistedMove` now returns that instead of exact run equality". The real weakening. |
| 2026-12-01 | #21189 | Adds `ThrowEquivalent`; types state `Preserves`.                                                                                                                                                   |
| 2026-12-01 | #21182 | Stand-ins default. Does **not** weaken the statement. It replaces world-independent `unknown`s in vendor code with world-delegated behavior (see `--lower-all` above).                             |
| 2026-12-05 | #22256 | `SPEC.md` states `Preserves`, replacing the all-outcomes sentence. From #20865 to #22256 the top-level plan claimed more than the CLI delivered.                                                   |

Even the intended `.allOutcomes` is vacuous _after_ a world-independent `unknown`: equal `.unknown why s` pins only the prefix. But it does pin the prefix: output and host effects up to the stop. `Preserves` lost that.

Documented: [`docs/import_guarantees.md`](../../docs/import_guarantees.md) still says "compare the complete run result … An unsupported or unknown operation does not become proved JavaScript behavior merely because both sides are unknown". The operations README says `unknown` is "outside the guarantee" locally (deferred bodies, `Function.prototype.toString`). Nowhere states that realistic runs end `unknown` early, which makes the published guarantee empty.

## 5. Fix directions

Not implemented.

| Option                                  | Change                                                                                                                                                                                                                                                                                                                                                                | Cost / tradeoff                                                                                                                                                                                                    |
| --------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| A. State and keep the strong fact       | Carry `.allOutcomes` (`runProgram` equality, incl. `unknown` state) where the exact route proves it. For the pivot route, prove `RunsAgree` up to the stop: crossed units already satisfy `runUnits_put` on every outcome (`Res.put` maps `unknown` states too), so the pivot theorem can likely state "same result modulo the pivot's region" for `unknown` endings. | Proof work in `ThrowPivot`/`LinkedPivot*`. Restores "effects before the stop" (the #20777 intent). Still says nothing after the stop.                                                                              |
| B. Report a meaningful prefix           | Per accepted move, run the source in a reference world (`World.probe` + host identities) and report where it stops and why. Flag moves whose units all lie after a world-independent stop.                                                                                                                                                                            | Cheap and honest. Does not change acceptance. Needs a classification of stop reasons as world-independent vs delegated (`why` strings → a typed `UnknownCause`).                                                   |
| C. Refuse past a world-independent stop | Checker refuses a move if the source reaches a world-independent `unknown` before the moved region, in the reference world.                                                                                                                                                                                                                                           | Today this refuses every Excalidraw owner and every fixture with a top-level `console.log`. Only useful after D.                                                                                                   |
| D. Model or delegate the gaps           | Turn world-independent `unknown`s into world requests: `console.log` → `World.step` with primitive args or `talk` with handles; host constructors and methods (`Map`, `Set`, `push`) → `talk`; `Symbol.for` → a host observation (`Prim`). Then `∀ w` contains browser-faithful worlds that reach the moved units.                                                    | Real fix. Widens the world-delegation premise, as stand-ins did. Each case needs Node differential coverage. Order by measured stops: `console`, `Object.*`, `Symbol.for`, `Array.prototype.*`, host constructors. |
| E. Treat `unknown` as non-equivalent    | Make `Preserves` require that the candidate ends `unknown` iff the source does, with equal prefix state (= A's statement).                                                                                                                                                                                                                                            | Same as A. Requiring `unknown` → refusal makes the CLI accept nothing realistic.                                                                                                                                   |

Recommendation: A (cheap, restores the prefix) + B now. D in the order above. C once D makes the reference run reach the editor's owners. Update the operations README "Uncaught exceptions" section, and `SPEC.md` § Acceptance, with the `unknown` caveat.

### D: remaining work

Owner decisions that constrain it: `unknown` must be demonic (anything may follow it, so a claim covers at most the run before it, never past it). Stand-in reading (i): a faithful world runs the stand-in's JavaScript and calls handed callbacks back. D: turn world-independent stops into uninterpreted world requests.

In order. Each turns a world-independent stop into a world request (`Told.host` conversation or a world observation), and needs Node differential cases.

1. Host constructors: [#22358](https://github.com/agentydragon/ducktape/pull/22358) (draft). `constructHost` falls back to the conversation (`hostNew`) below #22343's collection case.
2. `typeof` of host values (`World.hostTypeof`, pure in the identity): [#22419](https://github.com/agentydragon/ducktape/pull/22419) (draft).
3. Array `length` writes: the model refuses every one ("a property is defined on an array"), so a world that follows `push`'s spec stops at its final `Set(length)`. Model a write that keeps the length.
4. Re-run `:excalidraw_probe` in a world that calls back. Expected: React's factory (editor 5, run at 331) gets past `Object.assign` and `hasOwnProperty`, and stops next at `typeof reportError`, which the world answers. Main 123 (`yO.reduce`) becomes world talk. Then census editor 0–330 and main 0–122 for earlier world-independent stops.
5. Other world-independent host stops: `isConstructor` of a host value, writes/`in`/`delete` on host values, comparisons of host values.

## Files

- [`GuaranteeAudit/Vacuity.lean`](GuaranteeAudit/Vacuity.lean), `:vacuity_axioms_test`.
- [`GuaranteeAudit/Probe.lean`](GuaranteeAudit/Probe.lean), `:probe`: `probe [--lowered A,B] ENTRY…` prints the ending in three worlds.
- [`audit.mjs`](audit.mjs), [`fixtures/`](fixtures/), `:audit`. [`excalidraw_probe.mjs`](excalidraw_probe.mjs), `:excalidraw_probe`, which needs visibility on `//devinfra/js/debundle/excalidraw:{bundle,inputs}`.
