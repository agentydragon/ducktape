# Lean debundler design review

IDs follow the [original review](https://github.com/agentydragon/ducktape/blob/0b14a9905b188d16e8c9c0aadca29c256cd14ba3/devinfra/js/debundle/lean/plans/design_review.md). Check off an item with its evidence. Start with **D1** on the [Operations path](../operations/PLAN.md#the-first-theorem). Use the [small specs](../operations/PLAN.md#small-specs) to choose which model changes come next.

## Architecture and order of work

The [adopted branch](https://github.com/agentydragon/ducktape/pull/24229)
describes a destination. Its deletions and single mode are proposals relative
to `devel`. Two failures constrain the design:

- [Trusted footprints](../docs/lessons_learned.md#the-footprint-analysis-is-the-weak-input)
  let the proof succeed with incorrect inputs. A read of `obj.x` can invoke a
  getter or a Proxy. A supposedly standard method can have been replaced.
  Use summaries to **find** a layout. For acceptance, prove their premises on
  the linked program or check the transformation independently.
- [Recorded startup](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof)
  required an exact sequence of clock values, random draws, browser properties
  and sort decisions. A new API could block an unrelated move. A matching run
  left the other branches unchecked. Keep browser recordings for differential
  tests. A new API alone should never require a new field in a proof witness.

Work across these boundaries in small steps:

1. **Operations proposes a layout (D1, E3).** Keep ownership, naming, import
   planning and emission here. Prefer the original linked order. Give the
   checker the actual installed programs, including template setup, live
   bindings and the display used by each program. Check the staged bytes
   against the result before publishing. See the [Operations plan](../operations/PLAN.md).
2. **CoreJS defines JavaScript behavior (B1–B10).** Model the operations
   independently of any split or package. Start with a writable global and
   one intrinsic: save its value, replace it in a callback, then use the
   saved and fresh values. Check identity, lookup and throws against Node
   and applicable Test262 cases. This tests the boundary between ECMAScript
   objects and embedder services before changing every built-in.
3. **The world supplies interactions (A1–A3, C1–C5).** Give a property read
   and a callback-capable call a common request/reply specification. Relate
   [`step`, observations and `talk`](../EsmSplit/CoreJS/World.lean) to it.
   State which objects have escaped, how callbacks can reenter, and which
   replies each assumption permits. Prove that a missing answer blocks the
   claim; an absent property and a JavaScript throw have their own behavior.
4. **The proof relates continuations (D1–D4).** First handle equal linked
   schedules with an arbitrary host interaction in the prefix. Then let
   unrelated private state differ across an exchange. Expose lemmas for
   requests, sequencing and abrupt exits so changing an evaluator result
   does not require editing every move proof. Reuse the same theorem for a
   small input and the editor.

Retire the recorded startup requirement when that proof covers publication.
Do not expand the tape to reach the next package. Track replay consumers,
older proof paths and the Rust comparison separately under E.

## D. Proof

- [ ] **D1. Behavior.** Prove that accepted CoreJS moves and renames preserve interactions and endings for every admissible reply. Apply the result to the actual installed programs. Reject a test mutation that changes only the branch a recording missed. Two evaluator stops prove nothing about that branch.
      For certified startup, [`ReportSink.check`](../operations/Operations/Main.lean) requires `.allOutcomes` and a normal source run in an admitted world. [`certifiedStartup`](../operations/Operations/UnitTrace.lean) gives the candidate’s own normal unit trace at the same fuel and final state. [The `certifiedThrow` test](https://github.com/agentydragon/ducktape/pull/23903) checks object identity and writes around a throw; [the CLI still rejects throwing startup](../operations/certified_startup_test.mjs). Neither example covers every reply.
- [ ] **D2. Unknown calls.** [`OrderedLinks.openCall`](https://github.com/agentydragon/ducktape/pull/23636) matches a reached direct initializer call with identical state and continuation. It does not prove progress through the suffix. Extend to `f(2)` versus `f(1 + 1)` with equal receiver, arguments, reachable state (including globals and handed objects) and interaction history. Allow unrelated private rows to differ. Test a callback that exposes a difference.
      [GraphTraceTest](../operations/Operations/GraphTraceTest.lean) reaches a second call after saving a callback. [MoveTest](../operations/Operations/MoveTest.lean) uses `GraphState.apply_orderedLinks` to follow a reply into a moved export. These are proof clients in tests; the CLI does not require an open-call witness.
- [ ] **D3. Frames.** Factor one repeated frame argument out of two consumers, e.g. iterator and constructor proofs. Measure the savings before generalizing.
- [ ] **D4. Evaluator changes.** Give bind, abrupt completion and requests stable interface lemmas. Migrate a proof that currently splits on every [`Res`](../EsmSplit/CoreJS/State.lean) constructor.

## A. Vocabulary

- [ ] **A1. Host.** Distinguish ECMAScript intrinsics from embedder values in `Val.host` diagnostics and dispatch (B1).
- [ ] **A2. Promise.** Name [`HostPromise`](../EsmSplit/CoreJS/HostPromise.lean) assumptions so readers can distinguish them from JavaScript promises. Account for CLI spellings.
- [ ] **A3. Unknown.** Distinguish a model gap, a declined world request and an absent binding. Test each through the verdict, including the difference between a missing name and an unanswered lookup.
- [x] **A4. Proof vocabulary.** The [glossary and README link](https://github.com/agentydragon/ducktape/pull/23612) distinguish proof frames from continuations.
- [ ] **A5. Guarantee names.** Map [`Strength`](../EsmSplit/CoreJS/ThrowEquivalent.lean) labels to their exact claims. Give D1 its own verdict only once proved.

## B. CoreJS and ECMAScript

- [ ] **B1. Intrinsics.** Give a built-in a typed identity and a realm object. Test that lookup, replacement and invocation see the same object before removing string dispatch.
- [ ] **B2. Globals.** Resolve a writable global at execution time. Compare a saved binding and a fresh read across a replacement, including one inside a call.
- [ ] **B3. Errors.** Model error objects with identity, prototypes and properties. Test catching and rethrowing the same object.
      Engine errors are `Val.error kind msg` with operand-free model text; an uncaught one ends a run as a stop (`StopsWith`), so no certificate equates two throws that engines print differently. Full modeling: allocate each engine error as a heap object with `%TypeError.prototype%` (etc.) at its throw site; make `message` a host-defined string keyed by site and operand spelling, read as a world observation; then let `e.message`, `e.code`, `instanceof` and spread continue instead of stopping. About 177 throw sites, and frame proofs that assume a throw doesn't allocate, need revisiting. Then retire the stop rule and `Val.error`.
- [ ] **B4. Object slots.** Fold `Obj.promise` into `Obj.kind` ([`ObjKind`](../EsmSplit/CoreJS/ObjectModel.lean)), after the Promise record change. Exercise object keys in Map and Set, including distinct objects with equal contents.
- [ ] **B5. Primitives.** Separate language operations, built-in calls, ambient access and replay helpers in [`Prim`](../EsmSplit/CoreJS/Syntax.lean). Start with one overlapping dispatch path (C5).
- [ ] **B6. Logging.** Represent `console.log` as an interaction. Test argument order and a throwing replacement before retiring `State.out` users.
- [ ] **B7. Jobs.** Specify where promise reactions and [Window microtasks](../EsmSplit/CoreJS/Runtime/Web/Startup.lean) share a queue. Compare interleaving and reentry with a browser.
- [x] **B8. Module order.** [`Program.evalOrder`](../EsmSplit/CoreJS/Eval.lean) documents synchronous traversal, live cells in cycles, uncaught throw and the exclusion of top-level await.
- [ ] **B9. Spec names.** Apply the [modeling rule](../README.md#modeling-an-ecmascript-algorithm) to `baseConstructorResult` and host property access. State each shortcut and its guard.
- [x] **B10. Initial conformance subset.** The [model tests](../model/README.md#test262-execution) run pinned Test262 cases for Proxy get/set, catch/throw, errors, property definition and string code points. The diagnostics test distinguishes unsupported cases from mismatches. Expand with each model change and keep the Node comparisons.

## C. World interface

- [ ] **C1. Protocol.** Account for [`World`](../EsmSplit/CoreJS/World.lean)'s `step`, observation fields and `talk` in one interaction semantics. Migrate a property read and a reentrant call first.
- [ ] **C2. Replies.** Specify legal replies per request and who must supply them. Show that a default `none` cannot silently certify a program.
- [ ] **C3. Assumptions.** Separate restrictions on worlds (sealed properties, absent keys, error realm) from the operations they implement. Refuse a contradicted assumption.
      **Gap (2026-12-13 review, no counterexample yet):** program writes are checked against stable-read premises only by syntax. [`writtenReads`](../EsmSplit/CoreJS/LinkedPivotCertificate.lean) sees a top-level `expr`/`decl` of the form `X.k = …`, `X.k op= …` or `delete X.k`, where `X` is a `globalRef` or a direct alias. A patch from a function called at startup, `Object.assign`/`defineProperty` on an intrinsic, or a longer alias chain is missed. If such a write lands in the heap while the world keeps answering the promised value, the run pairs states no real execution has. Proposal: have each property or binding premise seal its target dynamically, as `W.sealedBy` and `absentRootKeys` do, so a contradicting write yields `violated`. Keep `writtenReads` as a planner hint. First, build the counterexample: a premise whose owner is a region-0 heap object, patched inside a function called at top level.
      [`ReferenceRun.of`](../operations/Operations/Reference.lean) calls `HostPromise.admitObservations` after normal completion. [The CLI test](../operations/certified_startup_test.mjs) rejects an exact layout when the world fails to establish `native-array-iteration`. A missing premise is distinct from a contradicted one.
- [ ] **C4. Values.** Document which of `Val`, `Primitive`, `WVal`, `HostValue` and `HostResult` cross each boundary. Consolidate conversions while preserving object identity and limiting access to handed handles.
- [ ] **C5. Built-ins.** Trace one built-in through CoreJS and [startup continuations](../EsmSplit/CoreJS/Runtime/ECMAScript/Startup.lean). Pick one implementation after checking callbacks, exceptions and observable property reads.
- [ ] **C6. Web APIs.** Try Web IDL descriptors for one interface. Compare getter order, receiver checks and throws before expanding coverage.

## E. Retire or retain with evidence

- [ ] **E1. Replay.** Inventory sort plans, clocks, entropy and [deployment startup](../operations/Operations/DeploymentStartup.lean). Move recordings to differential tests as D1 replaces the publication requirement. Check what `GraphTraceTest` still exercises before renaming it.
      With deployment `checkStartup` enabled, [the CLI](../operations/Operations/Main.lean) requires a fully lowered atomic placement and checks the witness against output readback. [Deployment startup](../operations/Operations/DeploymentStartup.lean) still replays both programs, even with `--placement-only`. [`publicationTest`](../operations/Operations/GraphTraceTest.lean) rejects stand-ins and a mismatched installed program.
- [ ] **E2. Concrete worlds.** List CLI, model and integration consumers of the ECMAScript and Window worlds. Keep the implementations needed for diagnostics and comparisons.
- [ ] **E3. Old paths.** Check consumers before retiring weaker guarantees. Audit [stand-ins](../operations/README.md#untouched-modules-as-opaque-stand-ins) separately: account for opaque callbacks or require full lowering for D1.
- [x] **E4. Closed prefixes.** [#23461](https://github.com/agentydragon/ducktape/pull/23461) and [#23462](https://github.com/agentydragon/ducktape/pull/23462) closed without landing. Keep an effectful prefix in the small specs. The proof must work after host interactions.
- [ ] **E5. Reachability.** Recheck the archived inventory against binaries, tests and downstream users before moving or deleting modules. Start with effects, translation and initializer proofs. See [code structure](code_structure.md).
- [ ] **E6. Documentation.** Check historical proof and replay notes against the live CLI. Move obsolete examples out of the [Operations manual](../operations/README.md) and test the remaining commands.
- [ ] **E7. Rust.** Retire `rust_pipeline` only after porting or retiring downstream uses, including the [library comparison](../integration/library_splits/BUILD.bazel) and skill examples. Verify reverse dependencies and replacement fixtures.
