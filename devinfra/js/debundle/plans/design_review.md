# Lean debundler design review

Keep [review IDs](https://github.com/agentydragon/ducktape/blob/0b14a9905b188d16e8c9c0aadca29c256cd14ba3/devinfra/js/debundle/lean/plans/design_review.md)
stable. Remove resolved items. Priorities live in the [work queue](../TODO.md#remaining-dispatch-order).
[Checker plan](../cli/PLAN.md) · [Feature ladder](../cli/FEATURE_LADDER.md).

## Constraints

- Check an [authored layout](../SPEC.md#placement-planning-is-out-of-scope).
  Preserve [output readback](../ARCHITECTURE.md#follow-a-request).
  Use [footprints](../docs/lessons_learned.md#the-footprint-analysis-is-the-weak-input)
  for diagnostics unless their premises are proved or the rewrite is checked independently.
- Test each model change against Node and expand the pinned
  [Test262 subset](../model/README.md#test262-execution).
  Preserve [synchronous module order](../EsmSplit/CoreJS/Modules/ProgramLink.lean),
  live cells in cycles and uncaught throws. Top-level `await` stays out of scope.
- Keep an effectful prefix in small specs. Require the proof to survive
  host interactions. A [recording](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof)
  covers one reply sequence. Avoid adding proof inputs for unrelated APIs.
  [Design proposal](https://github.com/agentydragon/ducktape/pull/24229)
  · [Closed prefix](https://github.com/agentydragon/ducktape/pull/23461)
  · [Replay](https://github.com/agentydragon/ducktape/pull/23462).

## D. Proof

- [ ] **D1. Later calls (research).** Prove that accepted CoreJS moves and renames also preserve what [clients do after startup](../cli/PLAN.md#later-calls). Start with two concrete clients. Neither startup equality nor the reference run proves it.
- [ ] **D3. Frames.** Factor one repeated frame argument out of two consumers, e.g. iterator and constructor proofs. Measure the savings before generalizing.
- [ ] **D4. Evaluator changes.** Give bind, abrupt completion and requests stable interface lemmas. Migrate a proof that currently splits on every [`Res`](../EsmSplit/CoreJS/State.lean) constructor.

## A. Vocabulary

- [ ] **A1. Host.** Distinguish ECMAScript intrinsics from embedder values in `Val.host` diagnostics and dispatch (B1).
- [ ] **A2. Promise.** Name [`HostPromise`](../EsmSplit/CoreJS/Host/HostPromise.lean) assumptions so readers can distinguish them from JavaScript promises. Account for CLI spellings.
- [ ] **A3. Unknown.** Distinguish a model gap, a declined world request and an absent binding. Test each through the verdict, including the difference between a missing name and an unanswered lookup.

## B. CoreJS and ECMAScript

- [ ] **B1. Intrinsics.** Give a built-in a typed identity and a realm object. Test that lookup, replacement and invocation see the same object before removing string dispatch.
- [ ] **B3. Errors.** Extend [allocated error identities](../model/README.md#error-identities)
      to the remaining engine throws. Model live realm prototypes and host-defined
      messages via world observations by site and operand spelling. Test catch, mutation, rethrow,
      `instanceof`, `message`, `code` and spread. Revisit frame proofs that
      assume throws allocate nothing before retiring `Val.error` and the
      [uncaught stop](../cli/README.md#uncaught-exceptions).
- [ ] **B4. Object slots.** Test [Map keys](../EsmSplit/CoreJS/ObjectModel.lean)
      with equal contents but distinct identities. The [primitive-key control](../model/primitive_map_differential_test.mjs)
      also exercises objects as values.
- [ ] **B5. Primitives.** Separate language operations, built-in calls, ambient access and replay helpers in [`Prim`](../EsmSplit/CoreJS/Syntax.lean). Start with one overlapping dispatch path (C5).
- [ ] **B6. Logging.** Represent `console.log` as an interaction. Test argument order and a throwing replacement before retiring `State.out` users.
- [ ] **B7. Jobs.** Specify where promise reactions and [Window microtasks](../EsmSplit/CoreJS/Runtime/Web/Startup.lean) share a queue. Compare interleaving and reentry with a browser.
- [ ] **B9. Spec names.** Apply the [modeling rule](../README.md#modeling-an-ecmascript-algorithm)
      to [host property access](../EsmSplit/CoreJS/Runtime/Host/Properties.lean).
      Follow [`baseConstructorResult`](../EsmSplit/CoreJS/Runtime/ClassOps.lean)
      for the spec operation and each shortcut's guard.

## C. World interface

- [ ] **C1. Protocol.** Check [`World.respond`](../EsmSplit/CoreJS/World.lean)
      and [`worldAnswer`](../EsmSplit/CoreJS/Runtime/Host/Interaction.lean)
      across primitive calls, observations and conversations. Compare state
      updates and ownership of handed objects through a reentrant callback.
- [ ] **C2. Replies.** Extend the `readHostRef_success_has_reply` argument
      to other requests. Specify who supplies each reply and when it is
      legal. Prove a missing answer cannot silently certify a program.
- [ ] **C3. Assumptions.** Separate world restrictions (sealed properties,
      absent keys, error realm) from implementations. Test a property
      replacement against a stable read. Compare [global binding replacement](../model/writable_global_test.mjs).
      Reject contradicted premises. Specify [which promises survive unknown calls](../cli/PLAN.md#step-1-contracts-for-outside-calls).
- [ ] **C4. Values.** Consolidate [boundary conversions](../README.md#builtins-and-web-apis)
      while preserving object identity and limiting access to handed handles.
- [ ] **C5. Built-ins.** Trace one built-in through CoreJS and [startup continuations](../EsmSplit/CoreJS/Runtime/ECMAScript/Startup.lean). Pick one implementation after checking callbacks, exceptions and observable property reads.
- [ ] **C6. Web APIs.** Try Web IDL descriptors for one interface. Compare getter order, receiver checks and throws before expanding coverage.

## E. Retire or retain with evidence

- [ ] **E1. Replay.** Inventory sort plans, clocks, entropy and [deployment startup](../checker/Checker/Deployment/Startup.lean). Keep differential tests separate from the publication requirements.
      Cover [configured replay](../cli/STARTUP.md#window-deployment-configuration)
      for `--placement-only --lower-all` too. Trace [startup selection](../cli/Cli/Application/Startup.lean)
      and the check against staged output.
- [ ] **E2. Concrete worlds.** List CLI, model and integration consumers of the ECMAScript and Window worlds. Keep the implementations needed for diagnostics and comparisons.
- [ ] **E3. Old paths.** Audit [stand-ins](../cli/README.md#untouched-modules-as-opaque-stand-ins) separately: account for opaque callbacks or require full lowering for D1.
- [ ] **E5. Reachability.** Check initializer proofs and [experimental tools](code_structure.md)
      against binaries, tests and downstream users before retiring them.
- [ ] **E6. Documentation.** Check historical proof and replay notes against the live CLI. Move obsolete examples out of the [Debundle manual](../cli/README.md) and test the remaining commands.
