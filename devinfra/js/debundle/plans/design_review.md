# Lean debundler design review

Keep [review IDs](https://github.com/agentydragon/ducktape/blob/0b14a9905b188d16e8c9c0aadca29c256cd14ba3/devinfra/js/debundle/lean/plans/design_review.md)
stable. Remove resolved items. Priorities live in the [work queue](../TODO.md#remaining-dispatch-order).
[Checker plan](checker_steps.md) · [Feature ladder](../cli/FEATURE_LADDER.md).

## Constraints

- Check an [authored layout](../SPEC.md#placement-planning-is-out-of-scope).
  Preserve [output readback](../docs/architecture.md#follow-a-request).
  Never decide on an [unproved effect table](../docs/lessons_learned.md#do-not-trust-an-unproved-effect-table).
- Test each model change against Node and expand the pinned
  [Test262 subset](../model/README.md#test262-execution).
  Preserve [synchronous module order](../corejs/Modules/ProgramLink.lean),
  live cells in cycles and uncaught throws. Top-level `await` stays out of scope.
- Keep an effectful prefix in small specs. Require the proof to survive
  host interactions. A [recording](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof)
  covers one reply sequence. Avoid adding proof inputs for unrelated APIs.
  [Design proposal](https://github.com/agentydragon/ducktape/pull/24229)
  · [Closed prefix](https://github.com/agentydragon/ducktape/pull/23461)
  · [Replay](https://github.com/agentydragon/ducktape/pull/23462).

## D. Proof

- [ ] **D1. Later calls (research).** Prove that accepted CoreJS moves and renames also preserve what [clients do after startup](checker_steps.md#later-calls). Start with the saved closure and live alias clients. Neither startup equality nor the reference run proves it.
- [ ] **D3. Frames.** Factor one repeated frame argument out of two consumers, e.g. iterator and constructor proofs. Measure the savings before generalizing.
- [ ] **D4. Evaluator changes.** Give bind, abrupt completion and requests stable interface lemmas. Migrate a proof that currently splits on every [`Res`](../corejs/State/Basic.lean) constructor.

## A. Vocabulary

- [ ] **A1. Host.** Distinguish ECMAScript intrinsics from embedder values in `Val.host` diagnostics and dispatch (B1).
- [ ] **A2. Promise.** Name [`HostPromise`](../corejs/HostContract/Promise.lean) assumptions so readers can distinguish them from JavaScript promises. Account for CLI spellings.
- [ ] **A3. Unknown.** Distinguish a model gap, a declined world request and an absent binding. Test each through the verdict, including the difference between a missing name and an unanswered lookup.

## B. CoreJS and ECMAScript

- [ ] **B1. Intrinsics.** Give a built-in a typed identity and a realm object. Test that lookup, replacement and invocation see the same object before removing string dispatch.
      `Val.host` holds a plain string for three kinds of value: an intrinsic (`%Object.create%`), an embedder object, and
      the checker's own [symbol](../checker/Footprint/Symbol.lean) for an unknown value, whose name starts with a NUL
      character. Code tells them apart by comparing or splitting the string:
      [`intrinsicType?`](../corejs/Runtime/Coercion.lean), [`dispatchHost`](../corejs/Runtime/Dispatch.lean) and
      `symbolOf?`. A mistyped name compiles and falls through to a world call. Start by giving `Val.host` a type with
      those three cases and [`IntrinsicIdentity`](../corejs/Value/IntrinsicName.lean) for the first.
- [ ] **B3. Errors.** Extend [allocated error identities](../model/README.md#error-identities)
      to the remaining engine throws. Model live realm prototypes and host-defined
      messages via world observations by site and operand spelling. Test catch, mutation, rethrow,
      `instanceof`, `message`, `code` and spread. Revisit frame proofs that
      assume throws allocate nothing before retiring `Val.error` and the
      [uncaught stop](../cli/README.md#uncaught-exceptions).
- [ ] **B4. Object slots.** Test [Map keys](../corejs/Value/ObjectModel.lean)
      with equal contents but distinct identities. The [primitive-key control](../model/primitive_map_differential_test.mjs)
      also exercises objects as values.
- [ ] **B5. Primitives.** Separate language operations, built-in calls, ambient access and replay helpers in [`Prim`](../corejs/Syntax/Basic.lean). Start with one overlapping dispatch path (C5).
- [ ] **B6. Logging.** Represent `console.log` as an interaction. Test argument order and a throwing replacement before retiring `State.out` users.
- [ ] **B7. Jobs.** Compare [nested jobs and reentry](../cli/tests/publication/deployment_test.mjs)
      with a browser. The [machine](../corejs/Machine/Basic.lean) already drains promise reactions and
      Window microtasks from one queue. The existing ordering and throw controls use Node.
- [ ] **B9. Spec names.** Apply the [modeling rule](../docs/modeling.md#modeling-an-ecmascript-algorithm)
      to [host property access](../corejs/Runtime/HostCall/Properties.lean).
      Follow [`baseConstructorResult`](../corejs/Runtime/ClassOps.lean)
      for the spec operation and each shortcut's guard.

## C. World interface

- [ ] **C1. Protocol.** Check [`World.respond`](../corejs/State/World.lean)
      and [`worldAnswer`](../corejs/Runtime/HostCall/Interaction.lean)
      across primitive calls, observations and conversations. Compare state
      updates and ownership of handed objects through a reentrant callback.
- [ ] **C2. Replies.** Extend the [observed read proof](../corejs/Runtime/HostCall/Properties.lean)
      to `writeHostProperty`. Specify who supplies each reply and when it is
      legal. Prove a missing answer cannot silently certify a program.
- [ ] **C3. Assumptions.** Separate [starting realm facts](checker_steps.md#patches-to-built-ins)
      from invariants such as a non-writable, non-configurable data property. Test an initially patched realm
      separately from a legal [replacement during execution](../model/writable_global_test.mjs).
      Specify [which facts the checker can still use after an unknown call](checker_steps.md#step-1-contracts-for-outside-calls).
- [ ] **C4. Values.** Consolidate [boundary conversions](../docs/modeling.md#builtins-and-web-apis)
      while preserving object identity and limiting access to handed handles.
- [ ] **C5. Built-ins.** Trace one built-in through CoreJS and [startup continuations](../corejs/Runtime/ECMAScript/Startup/Basic.lean). Pick one implementation after checking callbacks, exceptions and observable property reads.
- [ ] **C6. Web APIs.** Try Web IDL descriptors for one interface. Compare getter order, receiver checks and throws before expanding coverage.

## E. Retire or retain with evidence

- [ ] **E1. Replay.** Inventory sort plans, clocks, entropy and [deployment startup](../checker/Startup/DeploymentStartup.lean). Keep differential tests separate from the publication requirements.
      [Window previews](../cli/tests/selectors/authored_spec_test.mjs) already reject unused
      `Date.now` inputs with `--placement-only --lower-all`. Trace a consumed input through
      [startup selection](../cli/Application/Startup.lean) and staged output. Check that the preview
      reports replay coverage without a startup certificate.
- [ ] **E2. Concrete worlds.** List CLI, model and integration consumers of the ECMAScript and Window worlds. Keep the implementations needed for diagnostics and comparisons.
- [ ] **E3. Old paths.** Audit [stand-ins](../cli/README.md#untouched-modules-as-opaque-stand-ins) separately: account for opaque callbacks or require full lowering for D1.
- [ ] **E5. Reachability.** Check initializer proofs and experimental tools
      against binaries, tests and downstream users before retiring them.
