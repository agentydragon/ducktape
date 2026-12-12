# Operations CLI plan

## The first theorem

Prove [D1 in the design review](../plans/design_review.md#d-proof) for the CoreJS programs that Operations actually checks. Start with an order-preserving move and rename. Then move an independent initializer across a host call that can return or throw. The prefix may already have called the host.

For every admissible environment, match the interaction trace in both directions. At each request, match the operation, receiver, arguments and observable identities. For **every** permitted reply, relate the continuations, including exceptions, callbacks and reentry. Match normal completion and uncaught throws, including their observable values, effects and live public bindings. Cover finite prefixes of ongoing interactions without assuming termination.

A model gap or unanswered request on any reachable branch blocks this claim. Matching stops, equal fuel exhaustion and a single successful replay cannot discharge it. For example, change a return to a throw only when a host query answers false. The checker must refuse even if the recording always answers true.

- [ ] Attach the result to [`GraphState.check` and `CheckedLayout`](Operations/Graph.lean). Compare the installed baseline with the candidate built for the accepted parts, including templates and public export cells. Use the actual linked schedules from [`checkMoveNaming`](Operations/Schedule.lean). Cover batches and the accepted subset of a keep-going run.
- [ ] Account for [`GraphState.rename`](Operations/Graph.lean): it checks a [rename](Operations/Rename.lean) and updates the spelling map while retaining binding identities. Prove which CoreJS program and display the accepted log denotes. Equality under a common display alone cannot justify changing an observable function name.
- [ ] Carry the same claim through the [standalone move path](Operations/Move.lean) before reporting it there. Pin both an accepted operation and a refusal in CLI tests. Audit the theorem’s axioms.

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

## Publication gates

**Today.** [`MoveProof.holds`](Operations/Schedule.lean) gets equal runs from `OrderedLinks.equalRuns` or carries the strength proved by the behavioral check. With `.runs`, [`certifiedStartup`](Operations/Main.lean) transfers a normal source run at the same fuel. Neither proof supplies the source run required by [certified startup](README.md#certified-startup).

For a [deployment with `startup`](README.md#window-deployment-configuration), [`certified_normal_of_trace`](Operations/GraphTrace.lean) transfers a normal source ending even at a weaker strength. It gives no common fuel bound in that case. [`GraphState.checkDeploymentStartup`](Operations/DeploymentStartup.lean) still runs the candidate to check input consumption and compare synchronous observations, even for a placement preview.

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
- [ ] **Authoring.** Test whether a spec needs multiple moves per owner, moves between workers or module merges. Track [binding rename limits](plans/binding_identities.md).
- [ ] **Cost.** Profile [production-sized graphs](debug/production_app_inventory/README.md), including refused moves. Measure [schedule checking](plans/schedule_check_scaling.md), reachability and [selector cost](plans/lean_pipeline_performance_2026_12_06.md) before caching more results.
