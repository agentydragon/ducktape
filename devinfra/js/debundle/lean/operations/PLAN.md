# Operations CLI plan

Recover readable ES modules from a bundle and an authored spec. A successful
split needs two independent results: the requested implementations landed in
the intended files, and the emitted program preserves observable behavior
under the stated host and loader assumptions. Check both on the files we
actually write. A re-export alone earns no credit for placing an implementation.

## Progress and next steps (2026-12-13)

**First proof milestone: open.** These results cover startup and public bindings:

- [x] Given an exact check (`.allOutcomes`) and a source startup trace in an admitted world, [`Checked.startupTraceRead`](Operations/GraphTrace.lean) gives the candidate the same normal or throwing ending and preserves subsequent live entry reads.
- [x] For an ordered final layout, [`GraphState.applyKeepGoing_checkedLayout` and `applyKeepGoing_exportReads`](Operations/Graph.lean) connect the accepted operations to template installation, the linked schedule and live reads of resolved exports. The reads use the same display and direct-call dispatch. This leaves observable renames and more general interactions open.
- [x] On the standalone path, `standaloneStartup_readback` carries the normal startup result through readback when the decoded output equals the checked program.
- [x] For a checked rename chain, [`Renames.checked_export_target`](Operations/Rename.lean) shows that reading back a public export distinguishes two different resolved bindings even if their values agree. Observable function and class names remain a separate obligation.
- [x] [Placement replay](Operations/PlacementIntent.lean) checks where each statement goes using its original ordinal and the accepted moves. It starts **after** selector resolution. It can reject a wrong module even when the files agree with the generated layout.
- [x] [Direct selectors](Operations/SelectorResolution.lean) check the original declaration, ordinal, owner and alias. [Readback](Operations/SelectorReadback.lean) connects retained moves to the output checked at startup. This leaves coverage of all requests and structural candidate generation open.
- [x] [Callback registration](Operations/CallbackStartup.lean) checks one synchronous registration during startup. A later call needs its own proof.
- [x] [Retained replies](Operations/GraphRetainedReply.lean) cover one ordered graph operation at a reached direct host call. The [regression](Operations/GraphRetainedReplyTest.lean) checks that a callback write survives a subsequent uninitialized read and either host reply. Changing only the unobserved branch fails the schedule check.
- [ ] [Compose these results](#next-milestone) across a move and rename, using the emitted files and both actual name maps.

**Test cleanup.** Follow the [debundler testing policy](../../AGENTS.md#testing).
Run the complete workload, require a real split reachable from the emitted
entry and check a small public behavior, such as parsing a snippet with
Acorn. A different valid layout should pass. Keep recovery counts and
placement inventories in benchmarks and use traces for diagnosis.

When a package exposes a bug, write a small independent example. For an
initialization hazard, run a safe move and an unsafe move through the
actual checker and require the latter to leave no output. Do not select
an Acorn statement or edit its emitted imports to exercise that rule.

- [x] [Four library tests](../integration/library_splits/library_split_test.mjs) each move one group from a complete bundle. They load through the entry, require multiple modules and compare [API results](../integration/library_splits/smoke.mjs). SemVer and Acorn require certified startup. Lodash and Zod still use `--placement-only` for their positive API checks.
- [x] [Import cycle tests](import_cycles_test.mjs) isolate the early constructor call and the effect of choosing a different cycle root. They replace the numbered Acorn and Zod excerpts.
- [x] Direct fixtures now exercise [loader reentry](closure_test.mjs), [constructor identity](constructor_identity_test.mjs), [exported values](exported_values_test.mjs), [icon initialization](../integration/excalidraw/README.md#icon-initialization-order), [class fields](../integration/library_splits/retrytask_class_test.mjs) and [queue order](../integration/library_splits/retrier_pending_test.mjs).
- [x] The [object spread fixture](../integration/library_splits/zod_object_spread_test.mjs) replaced the last caller of `object-spread-sites`. The parser no longer collects those ranges.
- [x] [Labeled loop tests](../translation/corejs_ast_lowering_test.mjs) compare switch and loop exits with Node and check the cause of a lowering refusal inside the loop. These replace the Acorn excerpt and its parser mode.
- [x] [Bounds cache writes and reentry](../integration/excalidraw/bounds_cache_write_test.mjs) use a small field helper and classes in place of numbered editor statements.
- [x] [Rough.js heritage](../integration/excalidraw/roughjs_heritage_test.mjs) uses small class definitions independent of the package.

## Next milestone

**Prove one ordered move and rename on the graph the CLI writes.** Move a
callback and a mutable binding into a new module. Rename the local binding
but keep its public export name. Have the host invoke the callback during
registration. It writes the binding, then reads a lexical binding before
initialization. The host may handle the exception or throw. A normal reply
reaches a second host call; a throw skips it. Both preserve the write.

Three proofs must apply to **the same accepted operations and output**:

1. **Replies.** Compose the single-operation result over a batch and the
   accepted subset of a keep-going run. Relate every permitted reply, the
   remaining statements and live export reads. Reject a change confined to
   the branch the native run missed.
2. **Names.** Use the actual original and emitted spellings. Show why a
   private rename is safe. Reject a changed observable function name and
   a public export rebound to a different cell with the same value.
3. **Files.** Replay original ordinals through successive moves. After
   printing, decoding, restoring bindings and installing template sites,
   check the final locations against the accepted log. Substitute another
   valid split or registry and require rejection.

Integrate these on a parsed JavaScript fixture through the CLI. Require
Lean axiom audits, native execution of the emitted entry and a refusal for
each mutation at the intended check. Verify that a refused publication
leaves no output. This milestone covers an ordered fragment of
[D1](#the-first-theorem); keep the startup gate until the general result holds.

### Parallel lanes

Ten assignments support the milestone. The first three feed the ordered
move and rename; integrate them on one fixture before extending the result
to exchanges. Keep the publication gate in place throughout.

1. **Reply prefixes.** Lift retained writes to batches and keep-going.
   Check the first throw and the skipped suffix against the emitted graph.
2. **Later calls.** Prove the result for finite sequences of callback
   deliveries after registration. Vary the throw position and reject a
   changed callback or a lost write.
3. **Selector coverage.** Account for every requested owner, including
   exclusions and refusals. Detect a silently omitted move even when all
   retained moves are correct.
4. **Exchange proof.** Connect [consecutive calls](https://github.com/agentydragon/ducktape/pull/24419)
   after an effectful prefix to a live export read. Distinguish throws from
   fuel exhaustion and reject an exchange visible to a callback.
5. **Proof selection (E4, Q7).** Try stronger proofs within an explicit
   budget. Preserve operation numbers, refusals and skipped suffixes.
6. **Strict CLI tests.** Replace previews for graph exchanges, retained
   entries and `var` bindings with certified publication and native reads.
   Explain any remaining preview.
7. **Mutation tests (F7–F8).** Fail on ineffective mutations, zero
   comparisons, unexpected exceptions and I/O errors. Report unsupported
   inputs separately.
8. **Zod.** Compare the first missing operation under the chosen Error
   model with Node. Prove the primitive conversion on a small input.
9. **Lodash.** Check which receivers the model supports for
   `Function.prototype.toString`. Include an unsupported receiver.
10. **Excalidraw.** Reduce the next missing browser lookup to a small
    example and check it against the browser.

For the last three, rerun the unchanged workload after each model change.
Keep host assumptions explicit. A new stopping point measures progress;
only certified publication and working public behavior retire a preview.

## Test inputs

Snapshot on [`d920bb76b7`](https://github.com/agentydragon/ducktape/commit/d920bb76b717bdb9bb12b3355d87491e82617c07):
[8 CoreJS targets](https://app.buildbuddy.io/invocation/713546de-0278-4345-92ad-3018ca16a715),
[3 graph and move targets](https://app.buildbuddy.io/invocation/d2257fab-6350-43aa-b5a5-5a21cbf3bdce)
and [14 CLI and integration targets](https://app.buildbuddy.io/invocation/ddb80972-ebc1-4ac1-af81-795ef3aeb58a)
passed. These tests ask different questions:

- **Language.** Run a [pinned Test262 subset](../model/README.md#test262-execution)
  and compare global lookup with Node. Keep unsupported cases distinct from
  mismatches. See the [architecture review](../plans/design_review.md#architecture-and-order-of-work).
- **Small graphs.** [GraphHostReplyTest](Operations/GraphHostReplyTest.lean)
  exercises both host replies. [GraphRetainedReplyTest](Operations/GraphRetainedReplyTest.lean)
  adds reentry. [PlacementIntentTest](Operations/PlacementIntentTest.lean)
  detects a different valid split even when the schedule is unchanged.
- **Full layouts.** [SemVer, both D3 Shape layouts and Acorn](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
  [passed together](https://app.buildbuddy.io/invocation/80fa7160-9e84-4b28-b57c-87f8b55bd336).
  Each requires coverage and `all-outcomes` for every move, normal reference
  startup and a normal candidate certificate. Readback checks the imports
  independently: two bare Acorn imports can disappear without changing
  evaluation order or the sampled Node results.
- **Excalidraw v0.18.1.** The [font split](../integration/excalidraw/operations_font_subset.mjs)
  checks 19 declarations from seven sources and compares actual Wasm output
  for two glyph sets. The editor preview runs in Chromium. The [publication
  verdict](https://app.buildbuddy.io/invocation/3795bae1-d8fb-45ad-9bd1-61578951295d)
  is **rejected**: the final layout proves `up-to-stop`. The passing test
  checks the refusal and absence of output. On the [planning baseline](https://app.buildbuddy.io/invocation/48a5c02c-e39f-44d4-a2b6-dd3968ae1435),
  399 moves resolve but deployment startup stops at position 478 of 3,531
  on `"top" in window`. Track the rename guard separately so an earlier
  refusal cannot hide a startup regression. See [scope and next steps](../integration/excalidraw/README.md#active-spec-and-deferred-placements).

## The first theorem

Prove [D1 in the design review](../plans/design_review.md#d-proof) for the CoreJS programs that Operations actually checks. Start with an order-preserving move and rename. Then move an independent initializer across a host call that can return or throw. The prefix may already have called the host.

For every admissible environment, match the interaction trace in both directions. At each request, match the operation, receiver, arguments and observable identities. For **every** permitted reply, relate the continuations, including exceptions, callbacks and reentry. Match normal completion and uncaught throws, including their observable values, effects and live public bindings. Cover finite prefixes of ongoing interactions without assuming termination.

A model gap or unanswered request on any reachable branch blocks this claim. Matching stops, equal fuel exhaustion and a single successful replay cannot discharge it. For example, change a return to a throw only when a host query answers false. The checker must refuse even if the recording always answers true.

- [ ] Attach the result to [`GraphState.check` and `CheckedLayout`](Operations/Graph.lean). Compare the installed baseline with the candidate built for the accepted parts, including templates and public export cells. Use the actual linked schedules from [`checkMoveNaming`](Operations/Schedule.lean). Cover batches and the accepted subset of a keep-going run.
- [ ] Account for [`GraphState.rename`](Operations/Graph.lean): it checks a [rename](Operations/Rename.lean) and updates the spelling map while retaining binding identities. Prove which CoreJS program and display the accepted log denotes. The claim is equality under the output's display, per [SPEC § Renamed spellings](../SPEC.md#acceptance).
- [ ] Carry the same claim through the [standalone move path](Operations/Move.lean) before reporting it there. Pin both an accepted operation and a refusal in CLI tests. Audit the theorem’s axioms.

## Planning a move

For `A; B; C`, extracting B behind a static import can run it before A.
The proposed default is to preserve the linked order: arrange for A first,
keep the required interval together or explain the conflict. Reorder only
when the checker proves the exchange. Use source evidence to decide whether
A and B belong in different files.

Compare the existing `phases` planner with a single batch planner that
infers dependency edges and checks the resulting schedule. Use a module
whose middle declaration reads `import.meta.url` and two static importers.
Require both importers to see the original URL and effect order. The
[continuation](https://github.com/agentydragon/ducktape/pull/24226) and
[ownership inference](https://github.com/agentydragon/ducktape/pull/24227)
drafts exercise this case. Their interface is still under review.

## Small specs

Keep one bundle, spec, expected verdict and near-miss refusal per step. Start in [fixtures](fixtures/). Exercise the emitted code with Node and record the first missing proof or model operation. A step passes when the accepted transformations have D1 and the independent output checks pass. Use steps 2 and 3 to test the reply semantics early.

0. Move and rename without changing execution order. Try a capturing rename.
1. Exchange pure initializers. Try crossing a declaration needed by the initializer.
2. Cross an unknown call after an effectful prefix. Try moving a write the call can observe.
3. Branch on a host observation (`in` or `typeof`). Change only the unrecorded branch.
4. Exercise built-ins on modeled objects (`Object.freeze`, Map, Symbol), including a replaced method.
5. Exercise class heritage, static initialization and computed keys. Change a getter’s call order.
6. Hand a closure to the host. Reenter before a captured binding initializes.
7. Exercise `import()`, `import.meta.url` and repeated lazy loads. Change the resolved URL.
8. Use [public library splits](../integration/library_splits/COMPLEXITY_LADDER.md): Retrier, Acorn, SemVer and D3 Shape.
9. Grow the [Excalidraw spec](../../excalidraw/spec) from one chunk to the editor to the whole app, then try Tana. Use [v0.18.1](../integration/excalidraw/README.md#what-a-successful-recovery-would-look-like) paths and grouping as a readability guide. Explain differences that preserve evaluation order or reduce cost.

## Closing the acceptance gaps

Use the [audit and strict target inventory](../../docs/acceptance_gaps.md) to pick
regressions. Close each ID with a test that fails on the documented bad
case, a nearby valid control and the fixing commit. Use small fresh JS for
language and checker features. Use complete inputs for package regressions.

**First integration check.** [Deployment consistency](https://github.com/agentydragon/ducktape/pull/24262)
(P4, W1–W2) and [installed startup on readback](https://github.com/agentydragon/ducktape/pull/24267)
(E1) have landed. The following fixes are still under review. Exercise all of
them together on the CLI and Bazel paths before closing the corresponding
audit items:

- [Printed names](https://github.com/agentydragon/ducktape/pull/24273) (P1)
  and [lazy URLs, output formats and ignored imports](https://github.com/agentydragon/ducktape/pull/24265)
  (P2–P3, Q2). Together with P4, reproduce all four refusals with no output
  and test nearby valid cases with a native consumer.
- [Declared selector inputs](https://github.com/agentydragon/ducktape/pull/24279)
  (Q1, I1). With E1, check the emitted tree and the consumed inputs
  independently. Placement replay alone cannot show that the log represents
  the authored spec.

**Retiring previews.** Keep the full layouts in [the test matrix](#test-inputs).
For Zod and Lodash require the original one-group moves, full input bundle,
normal certificate, entry-loaded output and API checks. Reduce each
strict blocker to a fixture and rerun the original workload after the fix.
Then tackle the static
graphs (I10–I12), the font split and the editor (I4–I9, I13). A passing
refusal test counts as a guard, never as a successful split.

**After the next milestone.** Carry the ordered result through a checked
exchange. Recheck the meaning of weaker endings (E3) and admission of host
assumptions (E6). Track remaining model and frontend gaps (W3–W7, F4–F11)
with native counterexamples. Preserve operation IDs and failed alternatives
through retries and publication (Q3–Q9). Extend the axiom audit (E5) to
each new producer and consumer.

In parallel, test selector claims through ownership export (S1–S7).
On the independent Rust path, prioritize the cyclic peer read and global
capture (R1–R2), then validation and staged emission (R3–R7), browser URL
and resource handling (R8–R12). Pair each with the affected process or
behavior controls (T1–T9). A Rust success cannot discharge a Lean obligation.

## Publication gates

**Today.** [Certified startup](README.md#certified-startup) requires `all-outcomes` and normal modeled startup by default. `--placement-only` allows a preview with weaker evidence. See [Main](Operations/Main.lean) for deployment checks and [SPEC](../SPEC.md#acceptance) for the existing guarantees.

**Target.** Replace the startup requirement with the theorem above. Keep [recordings](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof) for diagnostics and differential tests. Keep two independent checks on emitted JavaScript:

- [ ] **Readback.** Reparse and lower the staged files. Match the program that passed the CoreJS check, including import targets and export bindings. Mutate a binding in the staged output and require refusal. The theorem takes CoreJS inputs and needs no parser correctness proof.
- [ ] **Presentation.** The contract is stated ([SPEC § Renamed spellings](../SPEC.md#acceptance)). Remaining: report in the verdict whether the original run read the `name` of a renamed binding ("name-independent" vs "up to presentation", naming the binding and read site), and test a changed inferred function name even when restoring binding identities makes readback match.

Keep paired [CLI](certified_startup_test.mjs) and [Bazel action](materialize_publication_test.py) tests: a failed publication check leaves no output tree.

## Deployment-level evidence

Connect the checked graph to the [public client contract](../docs/import_guarantees.md). Pin served bytes, entry URLs, resolution and loader assumptions. Exercise a lazy factory at startup, first request and repeat request. Check the order of effects, result identity, caching and shared errors across [cycles](../docs/import_cycles.md).

<a id="status-2026-12-06"></a>

**Worker URLs.** Keep the worker URL check and its readers together until a move preserves which URL they observe. A promise about a particular caller’s argument would hide the change. Keep Excalidraw’s first `utils` and `Scene` loader calls in their chunk.

## Follow-up work

Choose the next item from a failing small spec. Keep [public reproductions](../../docs/bug_reproductions.md) and compare emitted behavior with a native consumer. The [earlier plan](https://github.com/agentydragon/ducktape/blob/d154195eb74c0b56e29775ebcc83999cf063a746/devinfra/js/debundle/lean/operations/PLAN.md) records measurements and proposed implementations.

- [ ] **Backend convergence.** Before retiring the standalone path, rerun its fixtures through the graph path. Resolve [logical entry names](static_graph_test.mjs), [loop redeclarations](retained_var_loop_test.mjs), exact import orders and refusal precedence.
- [ ] **Lowering.** Reproduce failures on lone surrogates, derived constructors, `super`, Symbol and optional globals. Distinguish unsupported syntax from unresolved bindings. Keep direct `eval` and top-level await outside the fragment until modeled.
- [ ] **Scheduling.** Extend [proven function facts](plans/proven_function_facts.md), [initializer rules](plans/setup_time_initializers.md) and [control flow](control_flow_move_test.mjs). Test each new exchange against aliasing, a [writable intrinsic](fixtures/writable_intrinsic/README.md) and an earlier throw.
- [ ] **Modules.** Model promise jobs, loader reuse and lazy evaluation. Pin computed imports and location-sensitive reads until resolution is justified. Diagnose cycles and private back edges without adding observable exports. Check browser import depth and classic worker scripts separately.
- [ ] **Authoring.** Test whether a spec needs multiple moves per owner, moves between generated modules or module merges. Track [binding rename limits](plans/binding_identities.md).
- [ ] **Cost.** Profile [production-sized graphs](debug/production_app_inventory/README.md), including refused moves. Measure [schedule checking](plans/schedule_check_scaling.md), reachability and [selector cost](plans/lean_pipeline_performance_2026_12_06.md) before caching more results.
