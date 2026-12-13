# Where Operations tests request a preview

The [acceptance audit](acceptance_gaps.md#what-changes-when-previews-must-publish)
measured failures after removing flags. At `ce8264ba14`, a [runtime trace](https://app.buildbuddy.io/invocation/4fd95784-a506-4aa0-8d8c-b5afe2ef99d4)
instead ran the existing assertions: **67 passing Bazel tests requested a
preview** (53 Operations, 10 Excalidraw, 3 library, 1 frontend). This counts
test labels, not flag sites, CLI processes, or failed publications. It excludes
the manual tests and consumers of a shared preview tree. The counts and
first stops below are from that trace; later changes are called out separately.

The temporary trace recorded `TEST_TARGET` and parsed CLI replies at Node's
`spawnSync` and `execFileSync` boundary when the final argv contained
`--placement-only`. The run's test logs retain `PREVIEW_ROW` records
(label, status, guarantee, reference end, reference reason or refusal).
Only RetryTask and the frontend positive also retried without that flag to
fresh output paths. Neither presence of the flag nor a normal preview proves
that a strict request would fail.

## Reading the evidence

Paths below start at [lean](../lean/). Unless specified, `x` means the
package's `:x_test` and `x_test.mjs`. The groups give a first observed
obstacle in an accepted preview, not a diagnosis of every subtest.

- **S**: reference stopped. Model the indicated read or operation, or supply
  the actual environment and move consumer-only logging after startup.
- **W**: at least one preview proved only `up-to-stop`. Restore the original
  effect order or prove the exchange at every bound. Fixing S alone cannot
  upgrade this guarantee.
- **T**: reference threw. Keep intentional errors as exact refusals with
  native witnesses; require a normal strict sibling for the valid input.

To retire a positive preview, keep the request and its checks on the emitted
files. Require default CLI acceptance, covered `all-outcomes` moves, normal
reference execution and a normal candidate certificate. Rerun the consumer
on the published entry. For diagnostic comparisons retain the preview arm
and test the precise strict outcome separately.

## Operations (53)

[BUILD](../lean/operations/BUILD.bazel) maps these stems to test programs.
[check_move.mjs](../lean/operations/check_move.mjs) now checks rejected moves
in strict mode. In `computed_keys`, `nested_member_read`, `opaque_initializer`
and `stable_member_read`, [41 negative controls](https://app.buildbuddy.io/invocation/411b9d75-b653-4af3-a0fa-4e13a3bab0af)
no longer request previews. The remaining previews require a specific
strict blocker, no certificate and no output from the strict run. Both runs
must agree on the proof strength and coverage of each move.
The [original six callers](https://app.buildbuddy.io/invocation/a5822960-b0c1-4544-9498-43614671f5da)
included `computed_initializer` and `constructor_identity`, which now use
only `stageMove` from that helper. The table records the original trace.

| First obstacle or purpose                                   | Targets                                                                                                                                                                                                                                                   |
| ----------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| S: `console`                                                | `batch_move`, `control_flow_move`, `data_tables`, `destructuring`, `graph_exchange`, `import_cycles`, `keep_going`, `lazy_cycles`, `lone_surrogate`, `opaque_function`, `private_super`, `retained_entry`, `retained_statement`, `var_binding`            |
| W and S: `console`                                          | `adjacent_exchange`, `authored_spec`, `closure`, `host_profile`, `intrinsic_collection`, `math_member`, `object_freeze`, `super_members`, `symbol_registry`; also `class_definitions` (T)                                                                 |
| S: host bindings                                            | `classes` (Error), `expression_statement` (record), `opaque_initializer` (registry), `retained_declaration` (Array)                                                                                                                                       |
| W and S: host observations                                  | `capture_group`, `initializer_effects` (globalThis), `computed_initializer`, `computed_keys`, `nested_member_read`, `stable_member_read` (report), `effect_exchange` (typeof window), `symbol_keys` (Symbol), `const_initializer` (engine error property) |
| S: opaque code; lower the retained body or model the import | `import_meta_env`, `initializer_phases`, `native_pipeline` (stand-in arm), `opaque_var_blocks`, `retained_requests`, `retained_var_loop`                                                                                                                  |
| W and S: opaque code                                        | `dynamic_import`, `dynamic_import_request`, `module_url`, `static_graph`                                                                                                                                                                                  |
| W despite normal reference                                  | `fresh_symbol`                                                                                                                                                                                                                                            |
| Intentional contrasts                                       | `certified_startup` (W vs strict refusal, including normal reference), `reference_stop` (stop cause and budget), `unresolved_dynamic_import` (console before later requests)                                                                              |
| Only refused preview calls                                  | `constructor_identity` (cycle/order), `deployment` (contradictory Worker promise)                                                                                                                                                                         |

### Strict conversions since the trace

[retained_entry](../lean/operations/retained_entry_test.mjs)
[certifies all four moves](https://app.buildbuddy.io/invocation/1125744a-f08d-41ae-bff6-2a91e1c3dea1)
in `retained_entry_import` without host promises. Node sees the original
`[1, 2, "first,second"]` through the emitted entry. Removing just the bare
request for the first provider keeps it reachable but changes the result to
`[2, 1, "second,first"]`. Other cases still use the preview helper.

[constructor_identity](../lean/operations/constructor_identity_test.mjs)
[uses strict mode throughout](https://app.buildbuddy.io/invocation/1755eb8f-7181-4ab9-a7c3-ce2ae23e596b).
The positive certifies constructor and prototype installation together.
Moving the assignment alone fails the exchange check without publication
or a certificate. Node throws TypeError when the write precedes initialization.

A [strict probe](https://app.buildbuddy.io/invocation/89a97b2e-e270-48b2-8c94-0bd123e02bb5)
retried the 15 remaining positive `checkMove` calls with no flags at
`193ba57c34`. Fourteen stopped on host reads (12 report, one Object, one
factory). Only the caught throw in [nested_member_read](../lean/operations/nested_member_read_test.mjs)
completed normally. Its [earlier refusal](https://app.buildbuddy.io/invocation/68cad8b4-86bd-480a-82cf-5b11166d778b)
required a stronger exchange proof. The [caught allocation rule](../lean/EsmSplit/CoreJS/CaughtAllocation.lean)
now proves equal outcomes at every fuel bound. The [strict run](https://app.buildbuddy.io/invocation/7baccf77-cba2-47f8-bcb5-0fce656cd9cc)
certifies the move and Node observes `labels: ["ready"]` in the original
and published entries. Rethrowing instead of returning fails the guard:
only the reordered program allocates the record before the throw.

[computed_initializer](../lean/operations/computed_initializer_test.mjs)
now uses only `stageMove` from the old helper. The [strict run](https://app.buildbuddy.io/invocation/1a9f22ee-87ba-4b8e-ae23-5af32b438c3c)
certifies the boolean and long-prefix examples and three closure exchanges.
Node compares the published entries and witnesses four refused reorderings.
Only three `report` stops and the weaker `operand` exchange retain previews,
each after its strict refusal. Model the calls and prove the coercion exchange
at every bound to retire them.

[adjacent_exchange](../lean/operations/adjacent_exchange_test.mjs)
[certifies both initialized alias exchanges](https://app.buildbuddy.io/invocation/a748dca8-7fdb-4e28-921f-1f66a18d5fe0).
The unsafe alias reads undefined before the literal; reversing the order
makes it a string. All seven refused exchanges use strict mode. The nine
class and enum previews require an explicit weak-proof refusal and a
reference stop at console, Error or Symbol. They still need exact exchange
proofs and modeled host reads.

[closure](../lean/operations/closure_test.mjs)
[certifies the reentrant loader and deferred capture](https://app.buildbuddy.io/invocation/14dfca7e-a80b-4ca3-987b-bb47ee8e2ff9).
The consumer observes both the reader and the direct export change when
only the published provider changes. Three previews still need console:
the hoisted function already has an exact proof, but the crossed reader
and alias also need stronger exchange proofs. All three test strict refusal first.

## Integration and frontend

- [library_splits](../lean/integration/library_splits/BUILD.bazel):
  `library_split_test.mjs` selects preview only for `lodash_split`
  (S: typeof global) and `zod_split` (S: Object). Keep the public behavior
  checks on the emitted entries. Reproduce each blocker on a small fixture
  before extending the model. The one-group Acorn and SemVer arms
  already use strict mode. The old default-world stops in the audit do not
  describe today's [strict ladder](../lean/integration/library_splits/operations_ladder/replay.mjs):
  SemVer and D3 Shape now use explicit host promises and check startup.
- [retrytask_class](../lean/integration/library_splits/retrytask_class_test.mjs)
  is a class example, separate from the pinned Retrier package. Strict replay
  rejects the advance across setup at W; the reference also stops at console.
  Keep the Node receiver, draw order and eager static-field counterexample.
  Certification needs an exact exchange plus a modeled startup environment.
- [frontend:import_binding_readback_test](../lean/frontend/import_binding_readback_test.mjs):
  the [strict test](https://app.buildbuddy.io/invocation/83667f71-3049-4e21-9425-78f82aaacd03)
  now certifies the valid shadowing and property update and compares both
  entries in Node. Deferred writes fail strict binding checks. Only two
  refusals still need preview to reach the same assignment diagnostic:
  the top-level update throws at position 2, and the loop stops there at
  opaque code. Node throws TypeError for both. Retire those extra calls
  when the strict gate reports the binding error alongside startup failure.

[Excalidraw integration](../lean/integration/excalidraw/BUILD.bazel) contributes ten:

- `react_order_fixture.mjs` supplies `react_context_order` (S: opaque code,
  also T) and `react_interop_order` (S: opaque code). Lower the factory
  calls and separate throwing controls from successful registration traces.
- `bounds_cache_write` (W, S: opaque code), `icon_jsx_footprint` and
  `icon_same_site_initializer` (S: opaque code), `icon_exception_order`
  (S: runtime). Cover cache writes and JSX runtime effects before promoting
  the successful order checks.
- `roughjs_heritage` (T and normal) needs the throw distinguished from
  normal heritage evaluation. `roughjs_terminal_exports` needs W resolved
  even though the reference completes.
- `operations_font_subset.mjs` supplies both a binary and
  `:operations_font_subset_test` (S: Object). Keep the two real glyph
  comparisons when the complete graph certifies.
- `editor_init_runner_certificate` exercises deployment replay with a
  normal preview and exact random-input refusals (exhausted and unused).
  Keep the separate strict cases; a preview replay is not a publication test.

## Other paths to a preview

[operations_placement_preview](../excalidraw/BUILD.bazel) sets
`placement_only = True`. [materialize.bzl](../lean/operations/materialize.bzl)
passes it through [materialize.py](../lean/operations/materialize.py).
The remaining [browser smoke test](../lean/integration/excalidraw/BUILD.bazel),
`:excalidraw_operations_split_browser_smoke`, consumes that tree and report
through `browser_smoke_test.py`. Retire this exception by feeding it the
strictly published tree and its matching report. Keep the split module
fetch and drawing interaction checks.

Three other manual `js_test` targets were identified by inspection:
`operations_resolved.mjs` selects preview with keep-going for
`:operations_resolved` and `:operations_resolved_bench`. They check the
exploratory report and measure placement. Use the deployment arm
`:operations_publication_test` to check the complete placement, retaining
the refusals until the proof and deployment both succeed.
[debug/guarantee_audit:audit](../lean/debug/guarantee_audit/README.md)
compares guarantees with native execution and model probes. Keep this
diagnostic independent of the strict startup gate.
