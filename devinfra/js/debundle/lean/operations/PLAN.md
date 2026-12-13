# Operations CLI plan

Recover readable ES modules from a bundle and an authored spec. A successful
split needs two independent results: the requested implementations landed in
the intended files, and the emitted program preserves observable behavior
under the stated host and loader assumptions. Check both on the files we
actually write. A re-export alone earns no credit for placing an implementation.

## Progress and next steps (2026-12-12)

**First proof milestone: open.** These results cover startup and public bindings:

- [x] Given an exact check (`.runs`) and a source startup trace in an admitted world, [`Checked.startupTraceRead`](Operations/GraphTrace.lean) gives the candidate the same normal or throwing ending and preserves subsequent live entry reads.
- [x] For an ordered final layout, [`GraphState.applyKeepGoing_checkedLayout` and `applyKeepGoing_exportReads`](Operations/Graph.lean) connect the accepted operations to template installation, the linked schedule and live reads of resolved exports. The reads use the same display and direct-call dispatch. This leaves observable renames and more general interactions open.
- [x] On the standalone path, `standaloneStartup_readback` carries the normal startup result through readback when the decoded output equals the checked program.
- [x] For a checked rename chain, [`Renames.checked_export_target`](Operations/Rename.lean) shows that reading back a public export distinguishes two different resolved bindings even if their values agree. Observable function and class names remain a separate obligation.
- [ ] Next, connect an order-preserving move and rename on the installed graph to [D1](#the-first-theorem). Exercise a host call with both return and throw replies. Require refusal when only the other branch changes. Keep the publication gate until the proof covers the graph the CLI actually emits.

**Test cleanup.** Use [small JavaScript fixtures](../AGENTS.md#testing-debundle) for regressions and run real packages for integration.

- [x] [Four library tests](../integration/library_splits/library_split_test.mjs) run nonempty `--placement-only` splits of the complete Acorn, Lodash, SemVer and Zod input bundles. Node compares exports and [API results](../integration/library_splits/smoke.mjs). Each recipe moves one group. This measures behavior on those inputs; it does not certify the packages or recover their full source layouts.
- [x] [Import cycle tests](import_cycles_test.mjs) isolate the early constructor call and the effect of choosing a different cycle root. They replace the numbered Acorn and Zod excerpts.
- [x] Direct fixtures now exercise [loader reentry](closure_test.mjs), [constructor identity](constructor_identity_test.mjs), [exported values](exported_values_test.mjs), [icon initialization](../integration/excalidraw/README.md#icon-initialization-order), [class fields](../integration/library_splits/retrytask_class_test.mjs) and [queue order](../integration/library_splits/retrier_pending_test.mjs).
- [x] The [object spread fixture](../integration/library_splits/zod_object_spread_test.mjs) replaced the last caller of `object-spread-sites`. The parser no longer collects those ranges.
- [x] [Labeled loop tests](../translation/corejs_ast_lowering_test.mjs) compare switch and loop exits with Node and check the cause of a lowering refusal inside the loop. These replace the Acorn excerpt and its parser mode.
- [x] [Bounds cache writes and reentry](../integration/excalidraw/bounds_cache_write_test.mjs) use a small field helper and classes in place of numbered editor statements.
- [x] [Rough.js heritage](../integration/excalidraw/roughjs_heritage_test.mjs) uses small class definitions independent of the package.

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
  checks a move with normal and throwing host replies. It also rejects a
  change to the branch the normal run missed. Extend this to an observable
  rename and a callback that reenters before a binding initializes.
- **Packages.** Retrier supplies a baseline. The four whole-bundle checks
  above exercise a small split. The [full placement recipes](../integration/library_splits/COMPLEXITY_LADDER.md)
  check the 47 bundled SemVer implementation files and 52 D3 Shape source
  paths, plus API behavior. These use `--placement-only`. Next, exercise
  the same layouts under the publication gate and record each first refusal.
- **Excalidraw v0.18.1.** The [font split](../integration/excalidraw/operations_font_subset.mjs)
  checks 19 declarations from seven sources and compares actual Wasm output
  for two glyph sets. The editor preview runs in Chromium. The [publication
  verdict](https://app.buildbuddy.io/invocation/3795bae1-d8fb-45ad-9bd1-61578951295d)
  is **rejected**: the final layout proves `up-to-stop`. The passing test
  checks the refusal and absence of output. See [scope and next steps](../integration/excalidraw/README.md#active-spec-and-deferred-placements).

## The first theorem

Prove [D1 in the design review](../plans/design_review.md#d-proof) for the CoreJS programs that Operations actually checks. Start with an order-preserving move and rename. Then move an independent initializer across a host call that can return or throw. The prefix may already have called the host.

For every admissible environment, match the interaction trace in both directions. At each request, match the operation, receiver, arguments and observable identities. For **every** permitted reply, relate the continuations, including exceptions, callbacks and reentry. Match normal completion and uncaught throws, including their observable values, effects and live public bindings. Cover finite prefixes of ongoing interactions without assuming termination.

A model gap or unanswered request on any reachable branch blocks this claim. Matching stops, equal fuel exhaustion and a single successful replay cannot discharge it. For example, change a return to a throw only when a host query answers false. The checker must refuse even if the recording always answers true.

- [ ] Attach the result to [`GraphState.check` and `CheckedLayout`](Operations/Graph.lean). Compare the installed baseline with the candidate built for the accepted parts, including templates and public export cells. Use the actual linked schedules from [`checkMoveNaming`](Operations/Schedule.lean). Cover batches and the accepted subset of a keep-going run.
- [ ] Account for [`GraphState.rename`](Operations/Graph.lean): it checks a [rename](Operations/Rename.lean) and updates the spelling map while retaining binding identities. Prove which CoreJS program and display the accepted log denotes. Equality under a common display alone cannot justify changing an observable function name.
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

1. **Block known wrong publications first (P1–P4).** Turn the four probes
   into CLI regressions. Until the proof covers observable spelling changes,
   refuse unsafe renames. Check target format and URL reservation on all
   routes. Validate the composed deployment before deriving any witness.
   Require no output or normal certificate on refusal. Check actual Node
   imports and the exported lazy call on success. Fix ignored inputs Q1–Q2
   and conflicting world answers W1–W2 in this pass too.
2. **Make failures actionable.** Restore missing execution and check every
   observed prefix (F1–F3). Record each attempted proof, blocker and original
   operation ID through retries (Q3–Q9, E4). Require the real Bazel action
   and both positive and typed negative CLI controls (I1–I3). A panic,
   timeout, unrecognized exit or empty comparison fails the check.
3. **Advance the following tracks together**, sharing one move/rename
   example, one independent exchange and their negative controls.

   - **Equivalence (D1, E1–E3).** Connect the installed source and candidate
     to physical readback, including template sites, public cells, both
     actual displays and an independent replay of placement intent. Prove
     the ordered case first, then a schedule exchange. Change only the
     unreplayed throw branch, reenter during TDZ, swap the output registry
     and misplace a behaviorally independent unit. Require rejection for
     the relevant reason on each route.
   - **CoreJS (W3–W7, E6, F4–F6).** Separate lexical lookup, global object
     lookup and typed intrinsic operations from host requests. Start with
     Object and Math, then atan2 and the environment-dependent typeof
     probe. Test shadowing, replacement, getters, abrupt completion and
     missing evidence against native execution. Make state transitions
     explicit and meter work independently of language exceptions. A
     recording may expose a mismatch; it cannot supply the semantics.
   - **Proof engineering (E4–E5).** Factor reusable installation, frame,
     weakening and continuation lemmas. Compose one checked local exchange
     with an arbitrary related prefix and suffix. Carry the world, strength
     and layout through typed interfaces. Measure elaboration and replay
     costs on growing schedules. Audit producers as well as consumers and
     prove each shortcut sound; keep budget failure explicit.

4. **Retire positive previews incrementally.** Run the strict inventory on
   each relevant change. Land independently green conversions in ordinary
   CI, with the same requested placements, normal certificate and native
   checks. Keep preview flags only for named preview behavior or diagnostics.
   Fix the frontend and mutation oracles F7–F11 alongside these conversions.
   Don't hide a refusal by converting the success test to a negative test.
5. **Require the complete package layouts.** The [first strict runs](../../docs/acceptance_gaps.md#what-changes-when-previews-must-publish)
   stopped at Object (SemVer) and Math (D3 Shape) after 48 and 52 exact
   moves respectively. Rerun both unshortened recipes after every new
   capability. Require certified publication, full owner and import checks,
   entry-only execution and API parity for each. Extend to the other whole
   bundles and static graph cases (I10–I12). Then require the font split,
   editor and browser checks on the production tree (I4–I9, I13). Track
   current blockers separately until each positive target passes.

In parallel, test selector claims through ownership export (S1–S7).
On the independent Rust path, prioritize the cyclic peer read and global
capture (R1–R2), then validation and staged emission (R3–R7), browser URL
and resource handling (R8–R12). Pair each with the affected process or
behavior controls (T1–T9). A Rust success cannot discharge a Lean obligation.

## Publication gates

**Today.** [Certified startup](README.md#certified-startup) requires `all-outcomes` and normal modeled startup by default. `--placement-only` allows a preview with weaker evidence. See [Main](Operations/Main.lean) for deployment checks and [SPEC](../SPEC.md#acceptance) for the existing guarantees.

**Target.** Replace the startup requirement with the theorem above. Keep [recordings](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof) for diagnostics and differential tests. Keep two independent checks on emitted JavaScript:

- [ ] **Readback.** Reparse and lower the staged files. Match the program that passed the CoreJS check, including import targets and export bindings. Mutate a binding in the staged output and require refusal. The theorem takes CoreJS inputs and needs no parser correctness proof.
- [ ] **Presentation.** Check the requested spellings and the effects of renaming on observable names. Test a changed inferred function name even when restoring binding identities makes readback match. State any remaining assumptions about source text, locations and reflection.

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
