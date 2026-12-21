# Lean debundler design review

IDs follow the [original review](https://github.com/agentydragon/ducktape/blob/0b14a9905b188d16e8c9c0aadca29c256cd14ba3/devinfra/js/debundle/lean/plans/design_review.md). Check off an item with its evidence. Follow the [plain library priorities](../operations/PLAN.md#current-priorities) and [feature ladder](../operations/FEATURE_LADDER.md). **D1** is a [research objective](../operations/PLAN.md#research-client-interaction-equivalence). Use the [small specs](../operations/PLAN.md#small-specs) to choose which model changes come next.

## Architecture and order of work

The [adopted branch](https://github.com/agentydragon/ducktape/pull/24229)
describes a destination. Its deletions and single mode are proposals relative
to `devel`. Two failures constrain the design:

- [Trusted footprints](../docs/lessons_learned.md#the-footprint-analysis-is-the-weak-input)
  let the proof succeed with incorrect inputs. A read of `obj.x` can invoke a
  getter or a Proxy. A supposedly standard method can have been replaced.
  Use summaries to flag conflicts in the requested split. Prove their premises on
  the linked program or check the transformation independently.
- [Recorded startup](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof)
  required an exact sequence of clock values, random draws, browser properties
  and sort decisions. A new API could block an unrelated move. A matching run
  left the other branches unchecked. Keep browser recordings for differential
  tests. A new API alone should never require a new field in a proof witness.

Work across these boundaries in small steps:

1. **Operations checks an authored layout (D1, E3).** The
   [publication gate](../PROOF_MAP.md) checks ownership, ordered requests,
   public cells and the program read back from the staged files. Maintain
   the [fixed layout contract](../../SPEC.md#placement-planning-is-out-of-scope).
2. **CoreJS defines JavaScript behavior (B1–B10).** The writable global
   example below now covers saved and replaced constructors. Check the
   corresponding property case under a stable-read assumption (C3).
3. **The world supplies interactions (A1–A3, C1–C5).** Start from
   [`World.respond`](../EsmSplit/CoreJS/World.lean) and
   [`worldAnswer`](../EsmSplit/CoreJS/Runtime/Host/Interaction.lean).
   Keep a declined request distinct from an absent property or a throw.
   Audit callback reentry and ownership of escaped objects.
4. **Extend proofs incrementally (D1–D4).** The [held reader](../operations/PLAN.md#after-startup-a-stateful-caller)
   follows a particular client through writes and throws. Check a second
   client before designing a general interaction theorem.

Use recordings for diagnostics. Track replay consumers, older proof
paths and the Rust comparison separately under E.

## D. Proof

- [ ] **D1. Behavior (research).** Prove that accepted CoreJS moves and renames preserve interactions and endings for every admissible reply. Apply the result to the actual installed programs. Reject a test mutation that changes only the branch a recording missed. Two evaluator stops prove nothing about that branch.
      [Strict startup](../operations/Operations/Application/Startup.lean) requires
      `all-outcomes` and normal completion in an admitted world. The
      [published proof](../operations/Operations/Application/PublishGraph.lean)
      transfers both checkpoints to the installed files. Neither that
      witness nor the held reader proves D1.
- [ ] **D2. Unknown calls.** [`OrderedLinks.openCall`](https://github.com/agentydragon/ducktape/pull/23636) matches a reached direct initializer call with identical state and continuation. It does not prove progress through the suffix. Extend to `f(2)` versus `f(1 + 1)` with equal receiver, arguments, reachable state (including globals and handed objects) and interaction history. Allow unrelated private rows to differ. Test a callback that exposes a difference.
      [GraphTraceTest](../operations/Operations/Graph/Test/TraceTest.lean) reaches a second call after saving a callback. [MoveTest](../operations/Operations/Test/MoveTest.lean) uses `GraphState.apply_orderedLinks` to follow a reply into a moved export. These are proof clients in tests; the CLI does not require an open-call witness.
- [ ] **D3. Frames.** Factor one repeated frame argument out of two consumers, e.g. iterator and constructor proofs. Measure the savings before generalizing.
- [ ] **D4. Evaluator changes.** Give bind, abrupt completion and requests stable interface lemmas. Migrate a proof that currently splits on every [`Res`](../EsmSplit/CoreJS/State.lean) constructor.

## A. Vocabulary

- [ ] **A1. Host.** Distinguish ECMAScript intrinsics from embedder values in `Val.host` diagnostics and dispatch (B1).
- [ ] **A2. Promise.** Name [`HostPromise`](../EsmSplit/CoreJS/Host/HostPromise.lean) assumptions so readers can distinguish them from JavaScript promises. Account for CLI spellings.
- [ ] **A3. Unknown.** Distinguish a model gap, a declined world request and an absent binding. Test each through the verdict, including the difference between a missing name and an unanswered lookup.
- [x] **A4. Proof vocabulary.** The [glossary and README link](https://github.com/agentydragon/ducktape/pull/23612) distinguish proof frames from continuations.
- [ ] **A5. Guarantee names.** Map [`Strength`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/ThrowEquivalent.lean) labels to their exact claims. Give D1 its own verdict only once proved.

## B. CoreJS and ECMAScript

- [ ] **B1. Intrinsics.** Give a built-in a typed identity and a realm object. Test that lookup, replacement and invocation see the same object before removing string dispatch.
- [x] **B2. Globals.** The [writable global fixture](../model/fixtures/writable_global/entry.mjs)
      replaces `Uint8Array` inside a callback. The [Node and model comparison](../model/writable_global_test.mjs)
      checks saved and fresh constructors, identity and throws. This tests a
      binding replacement. Writes to properties have separate obligations (C3).
- [ ] **B3. Errors.** Model error objects with identity, prototypes and properties. Test catching and rethrowing the same object.
      Engine errors are `Val.error kind msg` with operand-free model text; an uncaught one ends a run as a stop (`StopsWith`), so no certificate equates two throws that engines print differently. Full modeling: allocate each engine error as a heap object with `%TypeError.prototype%` (etc.) at its throw site; make `message` a host-defined string keyed by site and operand spelling, read as a world observation; then let `e.message`, `e.code`, `instanceof` and spread continue instead of stopping. About 177 throw sites, and frame proofs that assume a throw doesn't allocate, need revisiting. Then retire the stop rule and `Val.error`.
- [ ] **B4. Object slots.** Exercise object keys in Map, including distinct objects with equal contents. ([`ObjKind`](../EsmSplit/CoreJS/ObjectModel.lean) holds every exotic slot.)
- [ ] **B5. Primitives.** Separate language operations, built-in calls, ambient access and replay helpers in [`Prim`](../EsmSplit/CoreJS/Syntax.lean). Start with one overlapping dispatch path (C5).
- [ ] **B6. Logging.** Represent `console.log` as an interaction. Test argument order and a throwing replacement before retiring `State.out` users.
- [ ] **B7. Jobs.** Specify where promise reactions and [Window microtasks](../EsmSplit/CoreJS/Runtime/Web/Startup.lean) share a queue. Compare interleaving and reentry with a browser.
- [x] **B8. Module order.** [`Program.evalOrder`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/Eval.lean) documents synchronous traversal, live cells in cycles, uncaught throw and the exclusion of top-level await.
- [ ] **B9. Spec names.** Apply the [modeling rule](../README.md#modeling-an-ecmascript-algorithm) to `baseConstructorResult` and host property access. State each shortcut and its guard.
- [x] **B10. Initial conformance subset.** The [model tests](../model/README.md#test262-execution) run pinned Test262 cases for Proxy get/set, catch/throw, errors, property definition and string code points. The diagnostics test distinguishes unsupported cases from mismatches. Expand with each model change and keep the Node comparisons.

## C. World interface

- [ ] **C1. Protocol.** Account for [`World`](../EsmSplit/CoreJS/World.lean)'s `step`, observation fields and `talk` in one interaction semantics. Migrate a property read and a reentrant call first.
- [ ] **C2. Replies.** Specify legal replies per request and who must supply them. Show that a default `none` cannot silently certify a program.
- [ ] **C3. Assumptions.** Separate restrictions on worlds (sealed properties, absent keys, error realm) from the operations they implement. Refuse a contradicted assumption.
      [`writtenReads`](../EsmSplit/CoreJS/Host/HostWriteFilter.lean) tracks top-level
      mutations and copies by linked cell. [`checkMoveNaming`](../operations/Operations/Schedule.lean)
      also drops stability assumptions for a conflicting `Object.defineProperty`
      capture. Keep the [direct, aliased and opaque controls](../operations/fixtures/writable_intrinsic/README.md).
      Open question: can a method patched inside a startup call invalidate
      another promised read? Try a direct write and `Object.defineProperty`
      on the same target. Check which premises actually survive and compare
      saved and fresh reads in Node. This is a hypothesis, not a known
      accepted mismatch.
- [ ] **C4. Values.** The [boundary types](../README.md#builtins-and-web-apis)
      are documented. Consolidate conversions while preserving object identity
      and limiting access to handed handles.
- [ ] **C5. Built-ins.** Trace one built-in through CoreJS and [startup continuations](../EsmSplit/CoreJS/Runtime/ECMAScript/Startup.lean). Pick one implementation after checking callbacks, exceptions and observable property reads.
- [ ] **C6. Web APIs.** Try Web IDL descriptors for one interface. Compare getter order, receiver checks and throws before expanding coverage.

## E. Retire or retain with evidence

- [ ] **E1. Replay.** Inventory sort plans, clocks, entropy and [deployment startup](../operations/Operations/Deployment/Startup.lean). Keep differential tests separate from the publication requirements. Check what `GraphTraceTest` still exercises before renaming it.
      With deployment `checkStartup` enabled, [the CLI](../operations/Operations/Main.lean) requires a fully lowered atomic placement and checks the witness against output readback. [Deployment startup](../operations/Operations/Deployment/Startup.lean) still replays both programs, even with `--placement-only`. [`publicationTest`](../operations/Operations/Graph/Test/TraceTest.lean) rejects stand-ins and a mismatched installed program.
- [ ] **E2. Concrete worlds.** List CLI, model and integration consumers of the ECMAScript and Window worlds. Keep the implementations needed for diagnostics and comparisons.
- [ ] **E3. Old paths.** Check consumers before retiring weaker guarantees. Audit [stand-ins](../operations/README.md#untouched-modules-as-opaque-stand-ins) separately: account for opaque callbacks or require full lowering for D1.
- [x] **E4. Closed prefixes.** [#23461](https://github.com/agentydragon/ducktape/pull/23461) and [#23462](https://github.com/agentydragon/ducktape/pull/23462) closed without landing. Keep an effectful prefix in the small specs. The proof must work after host interactions.
- [ ] **E5. Reachability.** Recheck the archived inventory against binaries, tests and downstream users before moving or deleting modules. Start with effects, translation and initializer proofs. See [code structure](code_structure.md).
- [ ] **E6. Documentation.** Check historical proof and replay notes against the live CLI. Move obsolete examples out of the [Operations manual](../operations/README.md) and test the remaining commands.
