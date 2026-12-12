# Lean debundler design review

IDs follow the [original review](https://github.com/agentydragon/ducktape/blob/0b14a9905b188d16e8c9c0aadca29c256cd14ba3/devinfra/js/debundle/lean/plans/design_review.md). Check off an item with its evidence. Start with **D1** on the [Operations path](../operations/PLAN.md#the-first-theorem). Use the [small specs](../operations/PLAN.md#small-specs) to choose which model changes come next.

## D. Proof

- [ ] **D1. Behavior.** Prove that accepted CoreJS moves and renames preserve interactions and endings for every admissible reply. Apply the result to the actual installed programs. Reject a test mutation that changes only the branch a recording missed. Two evaluator stops prove nothing about that branch.
      For certified startup, [`ReportSink.check`](../operations/Operations/Main.lean) requires `.runs` and a normal source run in an admitted world. [`certifiedStartup`](../operations/Operations/UnitTrace.lean) gives the candidate’s own normal unit trace at the same fuel and final state. [The `certifiedThrow` test](https://github.com/agentydragon/ducktape/pull/23903) checks object identity and writes around a throw; [the CLI still rejects throwing startup](../operations/certified_startup_test.mjs). Neither example covers every reply.
- [ ] **D2. Unknown calls.** [`OrderedLinks.openCall`](https://github.com/agentydragon/ducktape/pull/23636) matches a reached direct initializer call with identical state and continuation. It does not prove progress through the suffix. Extend to `f(2)` versus `f(1 + 1)` with equal receiver, arguments, reachable state (including globals and handed objects) and interaction history. Allow unrelated private rows to differ. Test a callback that exposes a difference.
      [GraphTraceTest](../operations/Operations/GraphTraceTest.lean) reaches a second call after saving a callback. [MoveTest](../operations/Operations/MoveTest.lean) uses `applyChecked_openCall` to follow a reply into a moved export. These are proof clients in tests; the CLI does not require an open-call witness.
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
- [ ] **B4. Object slots.** Rule out impossible slot combinations in `Obj`. Exercise object keys in Map and Set, including distinct objects with equal contents.
- [ ] **B5. Primitives.** Separate language operations, built-in calls, ambient access and replay helpers in [`Prim`](../EsmSplit/CoreJS/Syntax.lean). Start with one overlapping dispatch path (C5).
- [ ] **B6. Logging.** Represent `console.log` as an interaction. Test argument order and a throwing replacement before retiring `State.out` users.
- [ ] **B7. Jobs.** Specify where promise reactions and [Window microtasks](../EsmSplit/CoreJS/Runtime/Web/Startup.lean) share a queue. Compare interleaving and reentry with a browser.
- [x] **B8. Module order.** [`Program.evalOrder`](../EsmSplit/CoreJS/Eval.lean) documents synchronous traversal, live cells in cycles, uncaught throw and the exclusion of top-level await.
- [ ] **B9. Spec names.** Apply the [modeling rule](../README.md#modeling-an-ecmascript-algorithm) to `baseConstructorResult` and host property access. State each shortcut and its guard.
- [ ] **B10. Conformance.** Run a pinned test262 subset alongside the [Node comparisons](../model/README.md). Report unsupported cases separately from mismatches.

## C. World interface

- [ ] **C1. Protocol.** Account for [`World`](../EsmSplit/CoreJS/World.lean)'s `step`, observation fields and `talk` in one interaction semantics. Migrate a property read and a reentrant call first.
- [ ] **C2. Replies.** Specify legal replies per request and who must supply them. Show that a default `none` cannot silently certify a program.
- [ ] **C3. Assumptions.** Separate restrictions on worlds (sealed properties, absent keys, error realm) from the operations they implement. Refuse a contradicted assumption.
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
