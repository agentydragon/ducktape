# Design review of the Lean debundler (2026-12-11)

Written at the hand-off of the #23445 stack. Scope: `devinfra/js/debundle/lean/`. Each finding is a burn-down item: fix it, or record why it stays, then delete the entry. Renames and moves already planned in [code structure](code_structure.md) are not repeated.

Basis: reading the types and dispatch code named below, plus an import-reachability scan from `Operations.Main`. Entries marked _(not checked)_ are inferences.

## How it works today

| Layer                                                                              | What it is                                                                                                                                                                                                  |
| ---------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `frontend/`, `native_js/`, `EsmSplit/ESTree/`                                      | Parse to typed ESTree with scope annotations; print; read back                                                                                                                                              |
| `EsmSplit/CoreJS/FromESTree.lean`, `HostProfile.lean`                              | Lower ESTree to CoreJS `Expr`/`Stmt`. The profile decides here how a global name lowers (`Expr.host`, a `Prim`, or a world read)                                                                            |
| `Syntax.lean`, `ObjectModel.lean`, `State.lean`                                    | Core language, values (`Val`), objects (`Obj`), state: heap in regions, binding cells, `out`, world state, `Display`                                                                                        |
| `Eval.lean`                                                                        | Fuel-indexed big-step interpreter in `M W α = State W → Res W α`; `Res` = `ok`, `throw`, `unknown`, `fuel`, `violated`                                                                                      |
| `Runtime.lean`, `Runtime/ECMAScript/`, `Runtime/Object/`                           | Built-ins evaluated inside the model: `hostCall` (a chain of string comparisons), `constructHost`, `Prim` operations                                                                                        |
| `World.lean`                                                                       | The interface to everything outside the model: 15 fields. `step` (calls on primitives), `hostRef`/`hostIn`/`hostSet`/… (observations), `talk` (`Told → σ → Request × σ`, a conversation that can call back) |
| `Runtime/ECMAScript/Startup.lean`, `Runtime/Web/`                                  | Two concrete `World`s: more ECMAScript built-ins and a Window realm (DOM, `EventTarget`, microtasks, channels), written as continuation frames behind `talk`                                                |
| `Frame*`, `*Footprint`, `LinkedPivot*`, `ThrowPivot`, `Fuel`, `Request/Frame.lean` | The proof: a moved unit commutes with the units it crosses, for every `World`                                                                                                                               |
| `operations/Operations/`                                                           | The CLI: operation log, selectors, link, the publication gate                                                                                                                                               |

A theorem about a move is stated for every `World`. A concrete world is used only to run things: model tests against Node, the reference run, the browser runner.

### Where built-ins and the Web platform sit

One built-in can live in up to three places:

1. A `Prim` chosen during lowering from the syntactic shape under a profile (`Object.defineProperty(…)` → `Prim.defineProperty`).
2. A row of `hostCall`/`hostCallRemaining`, reached when the callee value is `Val.host "<name>"`.
3. A handler of the concrete startup world, reached through `talk` when 2 has no row or (since #23468) gives up.

`Array.prototype.sort` is in all three (`Prim.replayArraySort`, `Runtime/ECMAScript/Array/Sort.lean`, `ECMAScriptStartup.SortPlan`). The DOM and other Web APIs exist only in 3. So nothing proved "for every world" says anything about the DOM model; that model is one witness.

## Mapping to standard terms

This is **not symbolic execution**. There are no symbolic values and no path conditions. It is a definitional interpreter that is concrete in the program and parametric in an abstract environment, with relational proofs on top.

| Ours                                           | Standard term                                                                                                                  |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `World`, quantified over                       | Environment or oracle model; external functions as uninterpreted (demonic) choices. CompCert's external calls play this role   |
| `talk`, `Told`, `Request`                      | A coroutine protocol with the environment; interaction trees or game semantics give the same thing with a library of lemmas    |
| `Res.unknown (.model …)`                       | Stuck, "going wrong", unsupported fragment                                                                                     |
| `Res.unknown (.world …)`                       | A partial oracle. In a total-oracle design this case does not exist                                                            |
| `Res.fuel`, `M.le`                             | Step-indexing; fuel monotonicity                                                                                               |
| `Res.violated`, `HostPromise`, `sealed`        | `assume`: environment assumptions, rely conditions                                                                             |
| `Frames`, `ReachFrame`, `Local`, footprints    | Frame rule of separation logic; read/write effect sets                                                                         |
| Pivot check (a unit moved across framed units) | Commuting independent actions: Mazurkiewicz traces, the independence relation of partial-order reduction                       |
| `Strength.runs`                                | Equal results at every step index. Stronger than any usual notion and false for reorderings                                    |
| `Strength.stops`                               | Roughly "equivalent unless the source goes wrong", plus equal state at the stop                                                |
| Publication gate, readback                     | Translation validation                                                                                                         |
| `Display`, `Property.named`                    | Equivalence up to renaming, done by parametrising the semantics. The usual route is a relation between the two states          |
| Heap regions (`Array (Array Obj)`, `region`)   | A proof device for allocation independence. The usual route is equivalence up to a heap bijection (CompCert memory injections) |

The owner's `if ("x" in window)` argument is the symbolic-execution move: fork on an unknown boolean. In this design it is a case split on `W.hostIn …` inside a proof for every `W`. That works already, as long as the evaluator does not stop first.

The statement the owner asks for has a standard shape: **the two programs produce the same trace of environment interactions and the same ending, for every environment**. CompCert states compiler correctness this way (behaviours = event traces plus termination, divergence, or going wrong). Its usual escape hatch, "unless the source goes wrong", is the hatch the owner rejected for the CLI. So the stuck case has to be removed or refused before checking. Milestone 5 of the [operations plan](../operations/PLAN.md) does that.

Related mechanised JavaScript work to compare against before inventing more: JSCert/JSRef (Coq, ES5), KJS (K framework, test262-validated), JaVerT (separation-logic symbolic execution for JS), λJS/S5 (desugaring to a small core), ESMeta (semantics extracted from ECMA-262; see `experiments/esmeta.md`).

## Findings

### A. Vocabulary

- [ ] **"host" means two things.** In ECMA-262 the host is the embedder (browser, Node). Here `Val.host name` also covers ECMAScript intrinsics (`%Array%`, `Set.prototype.add`), which the specification defines completely and calls intrinsics or built-in function objects. "Host-owned value" and "host function … is called" messages inherit the confusion. Split into `intrinsic` (spec-defined, modelable) and `host` (embedder-defined).
- [ ] **"promise" collides with JavaScript `Promise`.** `HostPromise`, `HostPromises`, `HostPromiseTest` sit next to `PromiseSlot` and `Promise/Setup.lean`. Rename to `Assumption` or `Premise` (`Premises.lean` already uses that word).
- [ ] **`unknown`** names three different things: a model gap, a world that declines, an unanswered reference. After milestone 5 only the world case remains; rename it then (`declined`).
- [ ] **Private proof vocabulary** with no glossary: pivot, kept, linked, indexed, ready, terminal, exact, projected, sparse, stand-in, probe, frame (also used for continuation frames in `Startup.lean`). Add a glossary mapping each to the table above, or rename.
- [ ] **`Strength` names** (`runs`, `stops`, `endings`) and user-facing `all-outcomes`, `up-to-stop`: the names promise more than the definitions. Replace with one named theorem (see C).

### B. The model against a normal engine and ECMA-262

A conventional engine or mechanisation has: a realm with an intrinsics table; every built-in as an ordinary function object in the heap with a native behaviour; objects as internal slots plus internal methods (`[[Get]]`, `[[Set]]`, `[[DefineOwnProperty]]`, …) that exotic objects override; a global environment record over a global object; a job queue. Departures:

- [ ] **Intrinsics are strings, not objects.** `Val.host "<name>"` with dispatch by string equality and prefix parsing (`"get TypedArray.prototype."`). Three lists must agree by hand: `hostCall`, `hostCallExact`, `hostAnswers`. Property access on a built-in needs its own path (`Runtime/Host/Properties.lean`) and is the source of "host value … is inspected" stops. Move to an inductive `Intrinsic` and heap objects created at realm setup; a call is then one `[[Call]]`.
- [ ] **Global names resolve during lowering**, by profile and syntactic shape, not by lookup in a global environment at run time. That is why `HostPromise.unreplacedBinding` and the `Prim.opaqueAmbientRef`/`globalRef`/`opaqueAmbientMemberRef` variants exist. A run-time lookup would turn "the binding is not replaced" into a fact about states that a proof can use or a program can break observably.
- [ ] **Errors are a value constructor** (`Val.error kind msg`), not objects with `[[ErrorData]]`. Guards such as `matches .host _ | .error ..` follow from it.
- [ ] **`Obj` is a flat record of optional slots** (`array`, `integerView`, `regexp`, `promise`, `setData`, `mapData`, `mapValueCursor`, `proxy`, `forInRevision`, `forInSnapshot`). Invalid combinations are representable. Use one `kind` sum. `setData : List Primitive` and primitive-only `Map` keys are silent restrictions that produce stops.
- [ ] **`Prim` is a grab bag**: operators (`instanceOf`, `valueTypeof`), ambient references, built-ins (`defineProperty`, `create`), instrumentation (`log`), replay artefacts (`replayArraySort`, `sortNumericTuples`, `sortDistinctStringRecords`).
- [ ] **`State.out` hard-wires `console.log`** into the state. `console` is a Web API; it should be a world interaction like any other, and then appears in the trace.
- [ ] **No job queue in the model.** Microtasks live in the Window world's state (`Runtime/Web/Startup.lean`), although promise jobs are ECMA-262 (`HostEnqueuePromiseJob`). `Microtask.lean` and `AsyncPrefixFrame.lean` exist; how they relate was _(not checked)_.
- [ ] **Module evaluation** precomputes the order instead of using cyclic module records. Documented in the README and acceptable; keep the justification next to the code.
- [ ] **Abstract-operation names.** The README rule (name the ECMA-262 operation, link the section) is followed unevenly. `toBoolean`, `strictEq` match; `writeHostProperty`, `observeHostIn`, `baseConstructorResult` do not map to a spec operation.
- [ ] **Conformance evidence** is differential tests against Node on hand-written cases (`model/`). A test262 subset, filtered to the supported fragment, is the standard yardstick and would find fidelity bugs the proofs cannot.

### C. The world interface

- [ ] **Three generations in one record.** `step` (primitives only), the observation fields (`hostRef`, `hostTypeof`, `hostObject`, `hostIn`, `hostInObject`, `hostSet`, `hostSetHandle`, `hostGetValue`, `globalTypeof`, `integerElement`), and `talk`. `talk` subsumes the others. Each field needs its own frame lemma and its own "no answer" case. Collapse to one request/response protocol.
- [ ] **Defaults mean "declines".** `fun _ => none` on most fields makes a world that silently answers nothing. With a total protocol there is no declining world, and `UnknownReason.world` disappears.
- [ ] **Assumptions mixed with behaviour.** `sealed`, `absentRootKeys`, `errorRealm` restrict which worlds are considered; they are not things a world does. Move them to an assumptions structure next to `HostPromise`.
- [ ] **Five value types at the boundary**: `Val`, `WVal`, `Primitive`, `HostValue`, `HostResult`. `WVal` (handles for handed objects) is the principled one.
- [ ] **Built-ins behind `talk` are hand-written continuation machines** (`Frame`, `Pending` types per built-in). The same built-in inside the model is a plain function. Decide per built-in where it lives (finding B, first item) and delete the other copy.
- [ ] **Web APIs are keyed by ad hoc names**, not derived from Web IDL. An IDL-shaped description (interface, attribute getter/setter, operation) would give uniform dispatch and the right `[[Get]]` behaviour for platform objects. Low priority while only start-up code matters.

### D. The proof

- [ ] **State the theorem once, as trace equivalence.** Today: `runs`, `stops`, `endings`, `Preserves`, `StopEquivalent`, `Agrees`, `RunsAgree`, `StopsAgree`, and two gate agreements (`ordered-links`, `equal-runs`). Target: one definition of behaviour (interaction trace plus ending) and one equivalence. The pivot check already proves the hard part for every world.
- [ ] **Same call, same effect.** Owner request 2026-12-11: `f(2)` and `f(1 + 1)` have the same effect whatever `f` does, and a checker should be able to use that without looking inside `f`. In a definitional interpreter the core fact is immediate: a call is a function of the state, callee, receiver and arguments, and a world reply is a function of the world state and the request, so equal inputs give equal outcomes even for host functions and reflection. What needs work is the useful form: the two call sites are reached in states that differ only in parts the call cannot touch. That is the frame argument again, stated for a call of an unknown callee. As a primitive for the debundling theorem it needs two assumptions made explicit: the two states agree on everything reachable from the callee, the arguments, the globals and what the host already holds; and the host's replies depend only on its own state and the requests it has seen. Reflection does not break this, because it only reaches what is reachable. What does break it is presentation: the callee can observe how its caller or its arguments are written, through `Function.prototype.toString` on a function it was handed, a stack trace, `import.meta.url`, or a function's `name`. The `Display` layer already handles binding names this way; source text and positions need the same treatment, or stay named obligations. `DirectCallSchedule.lean` has the direct-call case; the deleted `OpaqueCaller` research module was an earlier attempt ([lessons](../docs/lessons_learned.md#research-proofs-that-nothing-ships-rot-into-a-tax)).
- [ ] **About 47 files** of `*Frame`, `*Footprint`, `*Pivot*`, `Indexed*`, `Ready*`, `Projected*`. Several are per-syntax-form copies of one frame argument (`SetConstructorFrame`, `IteratorFrame`, `FactoryFrame`, `ReadArgumentFrame`). A frame lemma per evaluator primitive, composed by a tactic, would shrink this. _(Extent of duplication not measured.)_
- [ ] **Proof cost of model changes.** Adding `Abort.declined` touched about 15 files, three under `x/corejs_research`. Proofs case on evaluator internals. A small set of interface lemmas per monad operation would localise such changes.

### E. Delete, or compress into a lesson

Reachability from `Operations.Main` is evidence, not proof, of deadness: tests and other binaries import some of these. Check consumers (Ducktape and `gaffer-private`) before deleting.

- [ ] **Rest of the replay design.** The certificate, tape and Excalidraw runner are deleted ([lesson](../docs/lessons_learned.md#replaying-one-recorded-run-is-not-a-proof)). Still present inside CoreJS: `Prim.replayArraySort`, `sortNumericTuples`, `sortDistinctStringRecords` with their frame lemmas in `Request/Property.lean`, `ECMAScriptStartup.SortPlan` and `Services.{entropy,clock,sortPlan}`. Remove them when `Array.prototype.sort` goes to the world. `Operations/GraphTraceTest.lean` now holds only readback probes and needs a new name.
- [ ] **Concrete worlds have no product consumer.** After the deletion, `Runtime/ECMAScript/Startup.lean` and `Runtime/Web/` are reached only by tests (`model/`, `GraphTraceTest`). Decide whether they stay as test worlds or go.
- [ ] **`Strength.runs` and `endings`**, the stand-in path in `discover`, once the gate uses one theorem.
- [ ] **`EsmSplit/CoreJS/OpenExchange.lean`** (#23456): unreached, off the agreed path. Close the PR or delete the file.
- [ ] **Closed-prefix and replay foundation** (#23461, #23462, closed): not in the tree. Lesson recorded in [SPEC](../SPEC.md): no proof may require the code before a reordering to avoid the host.
- [ ] **Not reached from the CLI** (28 modules, 6.7k lines): `EsmSplit/Effects*` (2.8k) with `effects/`; `Translate*`, `Correct`, `mutants/`, `translation/` (17k lines with tests); `Intrinsics`, `IntrinsicMembers`; `LinkedInitializer`, `InitializerChain`, `InitializerCallBody`, `TerminalInitializer`, `ExactLiteralMoveFixture`, `ImportExecution`, `LinkedInputCensus`; `Runtime/Web/Window/Storage`. [Code structure § 4](code_structure.md) moves some to `x/`; deleting is cheaper where no plan item needs them.
- [ ] **Documents**: `PROOF_DESIGN.md` and `linked_replay_blocker_census_2026_11_25.md` (already flagged), `operations/README.md` at 1,772 lines (describes modes that no longer exist; _not audited line by line_), the stale "Status (2026-12-06)" block of the operations plan.
- [ ] **`rust_pipeline/`** (outside `lean/`, about 350k lines): the deletion gate is still undefined in the operations plan.

## Suggested order

1. Finish deleting the replay design (E, first item).
2. Finish milestone 5 (no model stop) on the ladder of small specs in the operations plan.
3. One trace-equivalence statement (D, first item); rename `Strength` away.
4. Intrinsics as heap objects (B, first item), which removes most "host value … is inspected" stops by construction.
5. Collapse the world interface to one protocol (C).
