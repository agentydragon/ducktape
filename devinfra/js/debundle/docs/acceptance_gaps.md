# Debundle acceptance gaps

## How to read this audit

This file preserves findings at the revisions below. Use the
[work queue](../TODO.md#remaining-dispatch-order) and
[current proof gates](../operations/VERIFICATION_ROADMAP.md)
for dispatch. In particular:

- The P2 [loader change](https://github.com/agentydragon/ducktape/pull/24682)
  and Q1–Q3 [input checks](https://github.com/agentydragon/ducktape/pull/24683)
  merged. This does not prove arbitrary later loads.
- The [authored contract](../SPEC.md#placement-planning-is-out-of-scope)
  freezes the request rows. Retrying with earlier requests is obsolete.
- [Nine complete libraries](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
  check certified startup. [Lodash](../integration/library_splits/lodash/README.md)
  checks strict refusal and a separate preview.

<a id="current-status"></a>

## Snapshot at 96d72e0f45

Proof status on [devel at 96d72e0f45](https://github.com/agentydragon/ducktape/commit/96d72e0f45a21a330703d4db57b4951a10574e68). Earlier measurements and the historical inventory retain their original revisions and counts.

[Strict publication](../operations/Operations/Main.lean) requires `all-outcomes` and normal synchronous startup in an admitted world. A [placement preview](../operations/README.md#certified-startup) can emit files after a weaker proof or a failed startup. It carries no startup certificate.

- **P1 · [Fixed](https://github.com/agentydragon/ducktape/commit/b814d60550).** [Startup and readback](../operations/Operations/GraphTrace.lean) now use the accepted names on both sides. The [rename tests](../operations/rename_binding_test.mjs) compare the emitted entry with independently respelled input in both directions of the [startup flip](#startup-and-loader-recheck-at-5840740c5b). A `.name` read can still change under the [rename contract](../operations/SPEC.md#acceptance).
- **P2 · Changed lazy load.** Query, fragment and percent-encoded aliases can turn a missing import into a load. Under review, [#24682](https://github.com/agentydragon/ducktape/pull/24682) reserves the underlying file for literal relative `import()` requests without merging module cache keys. **P3** was specific to the retired standalone path.
- **Q1–Q3 · Inputs and imports.** [#24683](https://github.com/agentydragon/ducktape/pull/24683) is under review. It rejects unsupported `.yml` files found during selector scans (Q1) and rejects `imports` on batch children (Q2). A scan cannot detect files the caller never supplied. [#24368](https://github.com/agentydragon/ducktape/pull/24368) demonstrates a [physical back edge](../operations/README.md#no-back-edges) through an existing export. Preserving the public cell does not enforce the no-back-edge policy.
- **Q4–Q6 · History.** [Pinned callback replay](../operations/Operations/RegistrationConfig.lean) checks accepted IDs. General request logs still need history on startup failure, one row per actual check and replayable final imports.
- **Q7–Q9 · Retries and receipts.** [Retaining requests](../operations/Operations/Move.lean) can improve a weak result. [#24323](https://github.com/agentydragon/ducktape/pull/24323) reports a second blocker when both attempts fail. Trace the remaining pivot alternatives, align CLI and Bazel rename defaults and test failed receipt writes after publication.
- **E1–E2 · Installed output.** [Selector readback](../operations/Operations/SelectorReadback.lean) and [placement replay](../operations/Operations/PlacementIntent.lean) check accepted intent. [Startup readback](../operations/Operations/GraphReadbackTrace.lean) transfers a synchronous ending and live read under the final names. [Arbitrary client interactions (D1)](../operations/PLAN.md#research-client-interaction-equivalence) remain a research objective. The [private Boolean frame](../operations/Operations/RegistrationFrame.lean) proves only normal equivalence: a throw can expose the earlier initialization.
- **Callback fixtures (test only).** After a [checked prefix exchange](../operations/Operations/ExchangeCut.lean) with a shared tail including captures, a reached source registration in that tail determines the same installed request and state. [Finite replies and reentry](../operations/Operations/RetainedAlias.lean) preserve the handed slot and public cell for later delivery. [Prefix checks](../operations/Operations/PrefixOutcomes.lean) cover grant and denial. A [two-call reply tree](../operations/Operations/ReplyTree.lean) also checks that future choices cannot change earlier state. Neither covers arbitrary host protocols.
- **E3 · Pending jobs.** Normal endings compare the entire state. [Production predicates](../EsmSplit/CoreJS/SuspendingEquivalence.lean) require an empty queue for user throws and uncaught engine errors. An `unknown` stop has no queue condition. The CLI does not schedule jobs. [Bounded completion](../operations/Operations/GraphReadbackCompletion.lean) tracks the public promise in tests. It can settle with jobs left, or remain pending when the last listener stops after dequeue. [Ordered await readback](../operations/Operations/OrderedMachine.lean) uses a separate suspending machine.
- **E4 · Proof search.** [Array reads](../operations/graph_exchange_test.mjs) can cross an independent numeric constant after the supplier initializes, but cannot cross the supplier itself. A [plain zero-argument call returning a numeric literal](../EsmSplit/CoreJS/ConstantCallSwap.lean) and an independent string initializer can swap in either order at the start or after a prefix proved to isolate the callee’s binding and closure. [Group rotation](../EsmSplit/CoreJS/LinkedPivotCertificate.lean) tries individual exchanges before falling back to `endings` when the stop proof fails. [Deferred readers crossing a WeakSet allocation](../operations/capture_group_test.mjs) recover `up-to-stop`. [Both weaker results](../debug/guarantee_audit/startup_separation_test.mjs) still block publication.
- **E6 · Host evidence.** [Stable reads](../EsmSplit/CoreJS/HostPromise.lean) cannot establish heap seals or absent prototype keys. For a closed dense spread with only `native-array-iteration`, the [reference run](../operations/Operations/Reference.lean) can enforce both iterator seals. [Indirect writes](https://github.com/agentydragon/ducktape/pull/24452) can escape syntactic checks.

See the [next registration, swap and reaction checks](../operations/PLAN.md#next-milestone) for failure criteria.

### Merged checks

- [`Object(f)`](../EsmSplit/CoreJS/ObjectIdentity.lean) preserves the identity of a known intrinsic function or a non-proxy object with code. The [isolated Node VM](../operations/README.md#isolated-node-vm) requires compilation permission for supported closed bodies and measured `hasOwnProperty` source in the same Node 22.23.5 realm. [Tests](../integration/library_splits/native_source_test.mjs) separate tag and source observations for `Object.create`, `Map` and `Set`. The `Object` constructor source record supplies no tag evidence. Explicit `typeof` promises guard the named keys on `Object.prototype` against even temporary writes. The deployment must maintain the measured identities throughout startup. The CLI cannot authenticate the realm or supply program function source.
- **Initializers.** [Lean counterexamples](../operations/Operations/HostStopCrossingTest.lean) refute moving a string enum, a numeric enum or a dense spread ahead of a call to `hook`. At the unanswered `hook` lookup, the original `Kind` is `undefined` and the original `prefixes` is uninitialized. Each reordered program has already stored an object in that export cell. The [CLI tests](../operations/initializer_effects_test.mjs) require strict refusal before previewing each move. With a local function recording the calls in exported state, startup finishes normally but crossing the call still proves only `up-to-stop`. Splits that preserve the order certify, as does the extension table with its iterator patch in place.
- **Public fields.** The [ordered field split](../operations/initializer_effects_test.mjs) proves `all-outcomes`, but Window stops at the callback write. Strict publication fails. In fresh Node processes, the callback sees a later edit to the same record in both the original and the preview. A temporary inherited setter in a separate test captures a callback despite the property’s absence before and after evaluation. The strict CLI stops at `globalThis` or its prototype lookup, depending on the host promises.
- [Hoisting a literal](../operations/Operations/LiteralHostCrossing.lean) initializes `tag` before an unanswered `hook` lookup. The original leaves it uninitialized. [The CLI](../operations/literal_host_crossing_test.mjs) refuses the exchange even when a local write completes normally. A split that keeps the write first certifies. A reentrant hook in Node distinguishes the temporal dead zone from `"y"`.
- [Batch, retry and phase tests](../operations/batch_move_test.mjs) exercise a live counter through the emitted entry. [Reduced authored layouts](../operations/authored_spec_test.mjs) certify. The full layouts move a declaration across `record("start")` and still refuse with `up-to-stop` despite normal reference startup.

### Review candidates and diagnostics

- **Strict exchanges under review.** The [combined run](https://app.buildbuddy.io/invocation/cc3c2ff7-196e-4752-b84e-c87030e6ba5b) passed six fixture suites and four proof audits. [Built-in reads](https://github.com/agentydragon/ducktape/pull/24678) need host guarantees; [#24681](https://github.com/agentydragon/ducktape/pull/24681) allows callee aliases only with a proof that the prefix preserves the binding and closure. [#24680](https://github.com/agentydragon/ducktape/pull/24680) checks independent writes and matching computed keys in both orders. The external `report` case still requires strict refusal; Node loads a placement preview.
- [#24279](https://github.com/agentydragon/ducktape/pull/24279) checks declared selectors and a small strict Bazel consumer. Editor deployment forwarding (I1) needs its own test.
- The [Q4–Q6 candidate](https://github.com/agentydragon-agent/ducktape/commit/be72920570c878ffee6ece2d161a4e0e83cf82e9) builds on [early decision recording](https://github.com/agentydragon-agent/ducktape/commit/6a333131821913292d6a73f5c735a911dcba72b7) and [stable owner IDs](https://github.com/agentydragon-agent/ducktape/commit/3e3f514d1a5beecc1b1e001c0ab320ff89b49955). Replay the verdict alone after a refused owner and a later import change.
- [Linked counterexamples](../debug/guarantee_audit/GuaranteeAudit/Separation.lean) show that `endings` can equate an unresolved import with a loop that exhausts every bound. It misses a log before a stop and a [change to a handed object](../debug/guarantee_audit/GuaranteeAudit/HandedStop.lean). `up-to-stop` can equate an `unknown` and an engine error with the same visible effects. `all-outcomes` distinguishes their results.
- **Unchanged bundles.** [Zod #24593](https://github.com/agentydragon/ducktape/commit/15283042971feb30dd425da56b945d83c588cae4) now requires certified startup alongside SemVer and Acorn. [All four split tests and ESLint passed](https://app.buildbuddy.io/invocation/41a86f63-36c1-45d7-8b18-d01cf3b76b87). The [Zod test](../integration/library_splits/library_split_test.mjs) compares public `parse` and `safeParse` results for the original and emitted entries in Node ESM and fresh VMs. Realm observations bracket startup only and can miss temporary changes.
- **Function text (test only).** Merged [#24665](https://github.com/agentydragon/ducktape/pull/24665) checks the [live intrinsic and receiver](../operations/Operations/LiveClosureSource.lean) after startup. Under review, [#24668](https://github.com/agentydragon/ducktape/pull/24668) replays a final method call in a top-level `const` initializer and requires equal normal probe states. Neither supplies general CLI evaluation.
- **Source coverage.** The [test gate](../operations/Operations/InputSlices.lean) requires nonempty evidence, unlike the [empty-projection experiment](https://app.buildbuddy.io/invocation/cb66094d-688f-4199-b626-c68713c4bc02), but [devel at 593309e065](https://app.buildbuddy.io/invocation/4e775c21-5ce8-498c-a82b-2951c5358f4a) verified `kept` and missed a deliberate comment edit in its sibling. Both calls returned 7; `String(read)` differed. No emitter bug was observed. Under review, [#24673](https://github.com/agentydragon/ducktape/pull/24673) checks ordinary functions stored directly in static object data properties. Methods, accessors and dynamic keys remain outside the rule.

### Lodash startup

The [library test](../integration/library_splits/library_split_test.mjs) still uses `--placement-only`. The [earlier strict diagnostic](https://app.buildbuddy.io/invocation/4e8a62a3-e031-4645-9117-416479f091ac) stopped at 642. The [first staged check](https://app.buildbuddy.io/invocation/5ecc3a9e-dcc5-46c1-bfde-604260e504be) exceeded the 128-entry limit. Verifying all 217 entries separately still left both runs at 642.

In a [later experiment comparing both checkers](https://app.buildbuddy.io/invocation/5523ce80-d097-425a-9cea-eb8af0faf454), the stock CLI stopped at 642 on `Function.prototype.toString` while the [experimental checker at 754cc21ee5](https://github.com/agentydragon-agent/ducktape/blob/754cc21ee54caf3c0dccb4d1412ba1650be87871/devinfra/js/debundle/operations/Operations/MeasuredSchedule.lean) proved normal synchronous startup for **669/669** units. At the tested fuel bound, with ordered links, a cached view of 217 verified rows and supplied VM observations, the source and staged split reached the same final state and consumed both supplied `Date.now` values.

This conditional proof does not establish deployment equivalence or authorize publication. A [forwarding proxy](https://app.buildbuddy.io/invocation/459d07c3-98a1-4df5-a9f4-69dfcdd6767b) can change the clock’s identity, source and call count. See the [remaining gates](../operations/PLAN.md#lodash-publication-gates).

## Startup and loader recheck at [5840740c5b](https://github.com/agentydragon/ducktape/commit/5840740c5b)

**P1 gives a false normal-startup certificate for a legal [rename](../operations/SPEC.md#acceptance).** Rename the function `choose` to `deliver` in a module that runs `if (choose.name === "deliver") throw 41`. In Node the original started normally. The respelled input and the emitted entry both threw 41, consistent with [the rename contract](https://github.com/agentydragon/ducktape/commit/e74b45ddd8). The CLI published with `candidateCertifiedNormal: true`. Changing the literal to `"choose"` made the respelled input succeed, yet the CLI refused because the original threw. An unrelated literal passed.

[Eleven unchanged tests passed](https://app.buildbuddy.io/invocation/e753d2f4-535c-4fd6-acb5-2e5949f72095). [Temporary probes](https://app.buildbuddy.io/invocation/2c3b056d-7795-4af8-8d32-bf85706cffae) reproduced all three outcomes for a rename alone, a batch followed by a rename and an authored selector with and without deployment replay. Replay reported `candidateReplayMatched: true` for the throwing output.

The [reference run](../operations/Operations/Reference.lean), [startup transfer](../operations/Operations/GraphTrace.lean) and [deployment replay](../operations/Operations/DeploymentStartup.lean) use `[]`, so [name reads fall back to the original spellings](../EsmSplit/CoreJS/ObjectModel.lean). Derive the display from the [accepted renames used for emission](../operations/Operations/Main.lean), keyed by [declaring unit and original spelling](../EsmSplit/CoreJS/Syntax.lean). Carry that same display through both programs’ startup proofs, replay and readback. Keep `.name` reads legal and require normal completion under the accepted display.

- **P2 remains open.** For individual and batched moves, plain `./part.mjs` blocked creation. With `?v`, `#v` or `p%61rt.mjs`, Node’s deferred import changed from `ERR_MODULE_NOT_FOUND` to loading the new module.
- **P3 is historical.** After [the standalone path was removed](https://github.com/agentydragon/ducktape/pull/24453), individual and batched moves both refused `part.json` without output and accepted `part.mjs`.
- **Q1 narrowed.** [a7c07d0629](https://github.com/agentydragon/ducktape/commit/a7c07d0629) rejects a missing selector named in `import_order`. A sole `part.yml` still yielded an entry-only publication when the order was omitted.

## Earlier measurements at [6024e2fc4f](https://github.com/agentydragon/ducktape/commit/6024e2fc4f), 2026-12-13

[36 unchanged tests passed](https://app.buildbuddy.io/invocation/a16f033a-79a2-4ce8-9c77-5bc1bc7bf7f5). Separate [temporary Node probes](https://app.buildbuddy.io/invocation/98b62d54-f3de-401a-b879-9ba22e6bf3a9) logged default CLI verdicts and executed the files. These observations are outside the regression suite. Every accepted probe reported `candidateCertifiedNormal: true`.

- **P1–P3 at this revision.** The [rename regression](../operations/rename_binding_test.mjs) expects the `.name` comparison to flip. The [relative literal collisions](../operations/README.md#dynamic-imports-and-importmeta) above already occurred here. The former standalone route accepted `part.json` and import failed with `ERR_IMPORT_ATTRIBUTE_MISSING`. The graph route refused it.
- **Q1–Q2 at this revision.** The [loader](../operations/Operations/SelectorSpecTree.lean) skipped a sole `part.yml` even when listed. With `.yaml` it produced `main/part.mjs`. The [parser](../operations/Operations/Main.lean) ignored a batch child’s `imports` containing `missing.mjs`. The CLI refused the same list on a standalone move or batch without writing output.
- **P4, W1–W2.** [15fb3d99a6](https://github.com/agentydragon/ducktape/commit/15fb3d99a6) rejects [Worker and pixel-ratio conflicts](../operations/deployment_test.mjs). [Authored specs](../operations/authored_spec_test.mjs) check an unread Window conflict and document property presence after writing 7 then `undefined`. [Indirect writes to promised properties](https://github.com/agentydragon/ducktape/commit/38e2e90924) can escape the syntactic check.
- **E1.** [3065da00ba](https://github.com/agentydragon/ducktape/commit/3065da00ba) reinstalls templates on readback. [GraphTraceTest](../operations/Operations/GraphTraceTest.lean) rejects a different valid graph after an exact exchange and a stripped registry on an ordered move.
- **F7–F8.** [9c074333f7](https://github.com/agentydragon/ducktape/commit/9c074333f7) and [4c81b1b5c0](https://github.com/agentydragon/ducktape/commit/4c81b1b5c0) make [internal and I/O errors](../translation/fuzz_failure_test.mjs), [missing applicable mutations](../translation/mutate_test.mjs) and [empty comparisons](../translation/footprint_oracle_test.mjs) fail.
- **I1 remains open.** The [strict Bazel action](../integration/excalidraw/BUILD.bazel) is manual. The [driver test](../operations/materialize_publication_test.py) constructs its own arguments and [Chromium](../integration/excalidraw/checks/BUILD.bazel) consumes a shared preview without deployment. Neither checks deployment forwarding through that action.

**Preview use.** A [temporary trace](https://app.buildbuddy.io/invocation/a985992b-a695-4de0-b3fd-42b4f486ec9a) counted 425 direct `--placement-only` calls (267 accepted, 5 partial, 153 rejected) across **64 non-manual test labels** (50 Operations, 10 Excalidraw, 3 library, 1 frontend). Three saw only refusals (`deployment`, `display_move`, `import_binding_readback`). Of the **61** with successes, 12 paired every success with a strict refusal and two tested diagnostics or replay (`reference_stop`, `editor_init_runner_certificate`).

The other **47** had at least one unpaired positive preview. Among these labels, 21 saw `up-to-stop` and 44 saw a stopped reference. The groups overlap. These counts do not predict strict failure totals. Since [a85e115b22](https://github.com/agentydragon/ducktape/commit/a85e115b22), [retained requests](../operations/retained_requests_test.mjs) certify directly and [lexical switch](../operations/retained_statement_test.mjs) cases use the strict gate. That test’s only preview compares a retained throw in Node.

| Unchanged workload                                                                                                                                           | What the tests establish                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Retrier](../integration/library_splits/retrier_baseline_test.mjs)                                                                                           | Default acceptance, a split and retry behavior. No certificate assertion.                                                                                                                                                                                                                                                                                                                                                                                                        |
| [Acorn](https://github.com/agentydragon/ducktape/blob/bf3c84b36d/devinfra/js/debundle/integration/library_splits/acorn_strict_layout_test.mjs)               | One group and the full 25-move layout certified with ECMAScript promises. The layout test checks the final certificate and logs counts without asserting per-move coverage.                                                                                                                                                                                                                                                                                                      |
| [SemVer and D3 Shape](https://github.com/agentydragon/ducktape/blob/bf3c84b36d/devinfra/js/debundle/integration/library_splits/operations_ladder/replay.mjs) | Full layouts certified with [isolated host promises](../integration/library_splits/entry_graph.mjs) for SemVer and ECMAScript for both D3 recipes. Replay checks coverage per reported move. SemVer also certified one group.                                                                                                                                                                                                                                                    |
| [Lodash and Zod](../integration/library_splits/library_split_test.mjs)                                                                                       | One-group API previews only. In [default strict retries](https://app.buildbuddy.io/invocation/98b62d54-f3de-401a-b879-9ba22e6bf3a9) the CLI refused without output at `typeof global` and `Object`, respectively. With isolated promises and the Node Error realm, Zod now stops at `globalThis` (position 110) after [BigInt](https://github.com/agentydragon/ducktape/commit/4cefa4e9af) and [collection](https://github.com/agentydragon/ducktape/commit/421242323c) support. |
| [Excalidraw](../integration/excalidraw/checks/operations_resolved.mjs)                                                                                       | Chromium drew on the preview. The strict CLI test passed **on refusal** (`up-to-stop`, no output or certificate).                                                                                                                                                                                                                                                                                                                                                                |

## Historical baseline

Audit of [99233423](https://github.com/agentydragon/ducktape/tree/99233423fd474eca31c30645420976062fe02b99/devinfra/js/debundle), 2026-12-12. Track repairs in the [Operations plan](../operations/PLAN.md) and [design review](../plans/design_review.md). Paths below are relative to that snapshot. Keep IDs stable and add the regression and fixing commit when closing an item.

**Priority:** fix divergent published programs and invalid inputs accepted as evidence first. Then close holes in the test oracles, proof chain and diagnostics. Refusal of a valid layout is a coverage problem. Publishing a different program is more serious. These are findings from path review and selected executions, not a count of unsound theorems. Except for explicitly reported runs, examples below are tests to add, not claims that every suspected defect has been reproduced end to end.

## Reproduced at the normal gate

The [Node probes](https://app.buildbuddy.io/invocation/42ab02d5-9359-4f16-b15a-d6a34aaf3bc1) used fresh directories, `entry.mjs` and default Operations. Their logs report observations; the probes themselves were diagnostic. For each input move unit 0 to `worker.mjs` unless specified. Require the fixed checker either to preserve the observation or to refuse without output.

**P1 · Printed names.** Move, then rename `handler` to `processItem` in the new module:

```js
function handler() {
  return 7;
}
if (handler.name !== "handler") throw 7;
export { handler as run };
```

Original and move-only imports succeeded. The renamed import threw 7 although the CLI exited 0 with `candidateCertifiedNormal: true`. [The existing test](../operations/rename_binding_test.mjs) even expects a boolean export to flip. The error was certifying normal startup under `[]` instead of the accepted display. Keep the rename legal. Check inferred class names and same-spelled locals in different declaring units.

**P2 · A missing import becomes a real module.**

```js
const value = 6;
export function load() {
  return import("./worker.mjs#v");
}
export { value };
```

`await load()` changed from `ERR_MODULE_NOT_FOUND` to a namespace exporting `value`. Same for `?v`. Both certified normal. Plain `./worker.mjs` correctly blocked the move; `worker.mjs%20` stayed missing. This is a deployment collision, beyond the startup observation. `Operations/Graph.lean:291–329` loses failed path conversions (see `ModuleInput.lean:12–37`). Reserve the resolved resource path independently of the module cache key, which **does** include search and fragment. Cover percent encodings and reject aliases we cannot rule out.

**P3 · Unloadable output.** In single-entry mode move `const x=1; export {x};` to `worker.json`. Original import succeeded; the emitted entry got `ERR_IMPORT_ATTRIBUTE_MISSING` even though it certified normal. The [later graph-only recheck](#startup-and-loader-recheck-at-5840740c5b) supersedes this finding.

**P4 · Inconsistent evidence.** [Deployment probe](https://app.buildbuddy.io/invocation/4a08c6ea-f836-424e-acf1-38f4a8106a6e): move to `marker.mjs` with `--deployment` containing `{"version":1,"profile":"window","features":{"workerType":"function"}}`.

```js
const marker = 1;
if (typeof Worker !== "undefined") throw 1;
export { marker };
```

Exit 1, startup threw at position 1. Adding `--host-promise typeof-undefined:Worker` gave exit 0 and `candidateCertifiedNormal: true` in the deployment world, still reporting `workerType: "function"`. Validate the merged facts (including Window strings) **before** specialization, even for dead paths. Conflicts must be input errors, independent of ordering. Test matching facts and a truly absent Worker too.

## What changes when previews must publish?

The [preview inventory](preview_inventory.md) maps actual CLI invocations
to Bazel tests, including shared helpers, and tracks strict conversions.

[Strict diagnostic branch #24240](https://github.com/agentydragon/ducktape/pull/24240) removes 97 flag lines across 65 files, keeping the positive assertions. The baseline has 118 lines matching `--placement-only` across 70 Lean `*.mjs` files (including diagnostics and deliberate comparisons; these are **not** test counts). Keep preview tests for preview behavior, e.g. a stopped trace versus a strict refusal. They provide no positive publication coverage.

[Default library replay](https://app.buildbuddy.io/invocation/43d111ab-fb45-4d7b-98fe-ca88324632d3): in [replay.mjs](https://github.com/agentydragon/ducktape/blob/bf3c84b36d/devinfra/js/debundle/integration/library_splits/operations_ladder/replay.mjs), run the same CLI with `[entry, operations, out]` and log the verdict. Both complete layouts reached `certified-startup` and **failed**, exit 1, no publication. No layout reduction or feature stub.

| Target under `integration/library_splits` | All-outcomes moves | Reference schedule | First stop                        | [With ECMAScript promise](https://app.buildbuddy.io/invocation/fcbed425-96cf-40d1-83ba-f8614e67b822) |
| ----------------------------------------- | -----------------: | -----------------: | --------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `:operations_semver_test`                 |              48/48 |           50 units | 0, `entry.mjs` unit 0, `Object`   | 49, `typeof process`                                                                                 |
| `:operations_d3_shape_test`               |              52/52 |          151 units | 0, `src/index.mjs` unit 0, `Math` | 10, `%Math%.atan2`                                                                                   |

The move proofs alone didn't produce a single normal startup witness. Supply actual intrinsic semantics and an explicit deployment for the environment probe. Keep asserting the complete requested layout and running the emitted API comparisons after strict success.

[Broader run](https://app.buildbuddy.io/invocation/344907b3-a87c-47a3-8900-cbd059d6d191) with [two obscured errors exposed](https://app.buildbuddy.io/invocation/091a2c44-8fde-42aa-bd7e-87b3b9b5f32e): 46 passed, 69 failed across 115 targets. The list below groups **observed** failure messages by target (omit `_test`); a first failed assertion can hide later failures. S = stopped reference (51 targets), W = insufficient proof strength (26), T = reference threw (4). The list omits retired targets.

- S: `acorn_split`, `batch_move`, `bounds_cache_write`, `classes`, `control_flow_move`, `data_tables`, `destructuring`, `editor_init_runner_certificate`, `expression_statement`, `graph_exchange`, `icon_exception_order`, `icon_jsx_footprint`, `icon_same_site_initializer`, `import_cycles`, `import_meta_env`, `initializer_phases`, `keep_going`, `lazy_cycles`, `lodash_split`, `lone_surrogate`, `new_target`, `object_super`, `opaque_function`, `opaque_initializer`, `opaque_var_blocks`, `operations_d3_shape`, `operations_semver`, `private_super`, `react_interop_order`, `retained_declaration`, `retained_entry`, `retained_requests`, `retained_statement`, `retained_var_loop`, `semver_split`, `tagged_templates`, `unresolved_dynamic_import`, `var_binding`, `zod_split`.
- W: `adjacent_exchange`, `authored_spec`, `computed_keys`, `dynamic_import`, `effect_exchange`, `fresh_symbol`, `host_profile`, `intrinsic_collection`, `math_member`, `module_url`, `nested_member_read`, `object_freeze`, `retrytask_class`, `stable_member_read`, `symbol_registry`.
- T: `import_binding_readback`, `class_parent_replacement`.
- W + S: `capture_group`, `closure`, `computed_initializer`, `const_initializer`, `dynamic_import_request`, `initializer_effects`, `static_graph`, `super_members`, `symbol_keys`.
- S + T: `react_context_order`. W + S + T: `class_definitions`.

For each, distinguish an intentionally failing source from an unsupported operation using native execution. Keep intentional throw/refusal controls with precise causes and a successful sibling. For the positive cases, remove the preview argument and require publication; never turn this list into accepted failures.

## Proof and publication boundaries

Here and below O = [operations/Operations](../operations/Operations), C = [EsmSplit/CoreJS](../EsmSplit/CoreJS), R = C/Runtime. Line numbers refer to the pinned revision.

`O/Main:184–204` requires `.runs` and normal execution. Equivalence quantifies over admissible model worlds; `StartupCompletes` (`O/Reference:56–58`) exhibits one admitted world and display `[]`. Neither proves native fidelity, all-world normality or future job behavior. The following are missing connections or conservative refusals, distinct from P1–P4.

- **E1 · Installation.** Default graph publication (`O/Main:247–253,345–358,403–408,476–489`) compares reread code to an unindexed layout. File comparison is real (`EsmSplit/ModuleFiles:149–193`), but the proof of startup concerns the earlier installed program. Tie both to the same checked state and reinstall the same template registry on physical readback, as in `O/DeploymentStartup:78–90`. Substitute a second valid layout or registry after checking; reject both, including on an exact exchange without the ordered tag.
- **E2 · Placement.** `O/Graph:395–413,916–950` builds and checks a layout; equality to that layout does not independently prove every requested origin landed in its final owner. Replay the accepted log through successive moves between generated modules, checking ordinals, splits and names (compare `C/ConstructedOutput:62–85`). Change both the generated expectation and the tree for an independent literal while preserving schedule and cells. Require failure against unchanged intent.
- **E3 · Endings.** `lean/SPEC.md:37–40` at the audited commit requires a stop to remain a stop. `C/ThrowEquivalent:53–83,152–155` at `.endings` compares existence of normal and thrown outcomes. The absence of both cannot distinguish a stop from exhausting every bound; even `.stops` needn't preserve diagnostic text or position. This change corrects the wording; give the immediate-unknown vs perpetual-exhaustion countermodel. Keep premise violations separate.
- **E4 · Weaker success wins.** `C/LinkedPivotCertificate:868–879,1001–1037,1106–1158` can downgrade a group before trying direct/reverse proofs; `O/Graph:1114–1122,1199–1207` and `O/Move:269–275` retry retained requests only on error. Exercise or prove unreachable the `.endings` fallback, with a strict negative and a one-change exact control. Compare a weak first result with explicitly retained requests. Try a stronger proof for inferred imports without changing authored orders.
- **E5 · Axiom coverage.** `lean/BUILD.bazel:2606–2677` checks consumers of run evidence. Include `Operations.Reference` and the stock producer `ReferenceRun.of` directly, plus the installed readback bridge. A forbidden axiom solely in a fixture's witness producer must fail the audit.
- **E6 · Promise admission.** `C/HostPromise:57–88,207–221` provides predicates but no executable observation evidence for `native-array-iteration` or `object-prototype-own-absent:*`. Mark the limitation on both paths. Check actual sealing/absence and later violation before admitting these; test a mutating world and a normal preview that still fails certification.

## CoreJS and world fidelity

**W4 repair.** [8564c60b](https://github.com/agentydragon/ducktape/commit/8564c60b4b) made storage evidence mandatory. The [read proof](../EsmSplit/CoreJS/IntegerViewRead.lean) and [constructed view regression](../model/TypedArrayMetadataStateTest.lean) distinguish a stored `+0`, an in-bounds read that stops on missing or truncated storage even inside a catch, and an out-of-bounds read that returns `undefined` without consulting storage.

- **W1 · Mutable DOM.** `R/Web/DOM:94–108` and `C/World:202–209` can keep answering absent ahead of a live expando written by `R/Web/Startup:193–208`. Test absent `document._x` → write 7 → read 7 and present → write undefined and still present. Read live storage first or reject overlapping adapters.
- **W2 · Inconsistent profile.** `O/Deployment:117–142,286–295` checks selected Window features separately from numeric properties. Reject `devicePixelRatio:2` with `windowPresence.devicePixelRatio:false` in the composed profile. For P4 also cross `startup.windowStrings.mode` with `window-property-undefined:mode` (`C/HostPremises:66–76`); do not infer permanent stability from a sample.
- **W3 · Error construction.** [Native dispatch](../EsmSplit/CoreJS/Runtime/ECMAScript/Startup.lean) now stops before allocation for an alternate `newTarget`. [Node controls](../model/error_realm_differential.mjs) show why: lookup can supply an inherited message or throw. The [CLI regression](../operations/certified_startup_test.mjs) requires refusal for a derived Error. Supporting it requires evaluating prototype lookup and propagating its effects.
- **W4 · Missing backing.** `C/World:147–149` and `R/ECMAScript/TypedArrays/Operations:163–166` can manufacture zero in incomplete worlds. Demand backing evidence. On the synthetic view in `model/TypedArrayMetadataStateTest.lean` distinguish missing storage, allocated zero and an out-of-range index.
- **W5 · Known throws.** [Array callbacks](../operations/known_throws_test.mjs) now read and convert length before throwing TypeError for an invalid callback. The test checks caught effects and the identity of thrown objects. Object-valued length conversion and traversal of non-Arrays still stop.
- **W6 · Promise identity.** [Promise.resolve](../operations/promise_resolve_test.mjs) now reads a branded Promise's constructor before allocation, propagates a getter throw and reuses the input on an intrinsic match. The [exchange control](../operations/getter_order_test.mjs) reverses the W5 and W6 getter effects without changing the final Boolean. Thenable assimilation and reaction jobs remain unsupported.
- **W7 · Resource limits.** `R/ECMAScript/Function/Apply:58–70` refuses length 32769 before index 0 can throw 17. Compare caught sentinels at 32768 and 32769; meter visited work and report exhaustion separately from coercion. Review the related collection and typed-array ceilings (`Operations:168,203` and `:62–70`). `O/Main:714–716` accepts unbounded milliseconds but `O/Reference:102–113` and `O/DeploymentStartup:168–175` narrow to UInt32. Reject overflow at parse time; test 2^32 and 2^32+1.

## Request integrity and diagnostics

- **Q1 · Missing selector input.** `lean/operations/materialize.bzl:84` allows `.yml` but `O/SelectorSpecTree:41–68` reads only `.yaml`. Sources come from loaded modules and chunk imports (`O/Main:610–621`). An ignored or wrongly rooted sole selector risks an accepted no-op. Check declared vs consumed files and require the expected output file or an input error. Distinguish explicit all-excluded and import-only specs.
- **Q2 · Dropped imports.** `O/Main:33–83` reads `imports` on a standalone move or batch but skips the field on child moves. Reject misplaced fields. Nest a valid move with a missing provider at each level; require refusal and no output plus a valid batch-level control.
- **Q3 · Back edges.** `O/Graph:852–866` considers newly exposed names. Moving a deferred function can leave an owner importing an already public chunk binding. Test public and private variants against a physical owner→chunk rule independent of public-cell equivalence; settle the documented exception explicitly.
- **Q4 · Lost history.** `O/Main:238–253,393–404,777–790` can check final startup before recording keep-going decisions on request paths. Store both lists first. On a good move, duplicate target, then unknown host, require the accepted ID, refused request, startup reason and no tree/certificate in both request modes.
- **Q5 · Wrong unit of evidence.** `O/Main:504–529,541–571` expands a successful atomic keep-going result per owner. Sequential mode records per step but `integration/excalidraw/operations_resolved.mjs:104–109` zips with flattened moves. Batch refusal positions can index a later filtered list. Record immutable original IDs, one proof per actual check and its members. Test a mutually dependent pair then singleton, and first owner refused with second surviving.
- **Q6 · Unreplayable verdict.** `O/Resolved:192–198,252–263,357–365` updates earlier import lists; `O/Main:563–588` reports initial moves. Import-only steps can disappear, and `O/Reference:135–141` drops missing IDs and counts empty evidence as before-stop. Serialize the actual batch/steps with final redeclarations. Replay from JSON alone, include a stopped provider with no owners, distinguish N/A from missing evidence.
- **Q7 · Hidden alternatives.** E4 retries discard the second error. `C/LinkedPivotCertificate:732–740,805–814,1030–1035,1200–1214` loses capture, reverse and projection failures; `O/Schedule:285–287` can attribute pivot failure to exact-check IDs. Keep bounded labeled attempts, stages, implicated IDs and exhaustion. Test a second independent blocker after retention and a receiver projection exposing a different move's TDZ.
- **Q8 · Different requests.** `O/Main:813` defaults renames on with keep-going; `materialize.bzl:34,83–87` and `materialize.py:32–44` default off. Agree on auto/on/off, report the effective choice and compare a rename collision plus explicit-off control through both routes.
- **Q9 · Receipt after publication.** `O/Main:792–797,859–873` sends success after rename; `materialize.py:53–65` writes the verdict separately. A failed write can leave a tree without a current receipt outside Bazel. Stage and commit together or require a completion marker; test an unwritable report path and stale receipt. Document stdout delivery failure. A failed Bazel action already prevents downstream consumption.

## Frontend and differential tests

Paths here start at [lean](..).

- **F1 · No writes run.** `model/module_cases.mjs:221–239` imports missing `late`; `model/differential.mjs:132–139,719–723` accepts the link failure. Remove the unused import and allowance. Require exact markers for assignment, update, compound RHS before failure, logical short circuit and shadows. The missing-export case already exists separately.
- **F2 · Empty execution passes.** `model/differential.mjs:505–513,725–755` accepts an unspecified ending with external unknown and an empty matching prefix; explicit unknown can also bypass prefix checks. Require Node completion and evaluation order by default. Kill an immediate stop before the live counter runs. For explicit boundaries require cause, position and prefix (e.g. `["before"]` for JSON.stringify).
- **F3 · Bad prefix erased.** `model/differential.mjs:659–693` can replace a sliced job before comparison. Compare every observed prefix before dropping a unit. A bad print, then unsupported unit, then matching retry must fail with the original seed.
- **F4 · Invalid patterns.** `native_js/NativeJs/Parser:245–270,499–527` discards parentheses and trailing commas during conversion. Reject `([x]) = [1]`, `[...x,] = [1]` and `[...x = []] = [1]`. Preserve valid `([x] = [1])`, `(x)=1` and spread expressions.
- **F5 · Brand precedence.** `Parser:314–315,357–380` can take a private brand as a unary operand. In private scope reject `!#x in o`, allow `!(#x in o)`; constrain parsing at relational precedence.
- **F6 · Distinct cells.** `native_js/NativeJs/Resolve:454–463` shares a binder; `C/FromESTree:1335–1341` guards default reads. Pin refusal or opacity for `function f(x=1,g=()=>x){var x=2;return [g(),x]}` until separate parameter and body cells give Node's `[1,2]`.
- **F7 · Swallowed fuzzer errors.** `translation/fuzz.mjs:125–130,162–167,299–345` catches parser, internal and write errors as refused and counts features before execution. Only accept typed unsupported cases. Fail injected TypeError and EIO alongside a successful seed; count checked features and retain failing inputs.
- **F8 · Zero mutations.** `translation/mutate.mjs:78–135` spends iterations on empty choices. `translation/test.mjs:123–138` can accept zero effective changes. Report distinct mutants per kind and enforce applicable coverage. Contrast `export const x=true` with a multiple-binder input and disabled discovery.
- **F9 · Shared weak harness.** `model/test262_conformance.mjs:7–25` uses truthiness and instanceof. Check the shim against Test262: reject `assert(1)` and TypeError when Error was required. Require literal true and exact constructor or refuse unsupported assertions.
- **F10 · Misclassified exits.** The same driver (:62–75,117–119) calls numeric parser errors unsupported; `native_js/NativeJs/Main:21–31` conflates read and syntax errors. This still fails the test. Distinguish syntax, usage, I/O, broken JSON and crashes with subprocess controls.
- **F11 · Lost eager reads.** Manual `lowering/compare.mjs:30–48,118–131` subtracts ambiguous names even if definitely eager too. Assert static blocks and fields read eagerly, unlike instance fields; move a read into the lazy set and require CI failure.

## Integration and CI

L = [library_splits](../integration/library_splits), B = [excalidraw](../integration/excalidraw/checks). CI eligibility means a target escapes the manual exclusion (`.bazelrc:145` and `devinfra/ci/bazel_ci.py:308–313`), not that every change selects it.

- **I1 · Production action.** `excalidraw/BUILD.bazel:162–196` leaves strict `operations_split` manual. Chromium takes a preview without deployment. `B/operations_resolved.mjs:39–55` calls the CLI separately and `materialize_publication_test.py` hand-builds arguments. Add a regular `lean_debundle` target whose success requires nondefault deployment, consume tree and certificate, and delete deployment forwarding as a negative control.
- **I2 · Progress can reverse.** `B/operations_resolved.mjs:60–88` pins placement only on success; a much earlier reference stop or weak proof can pass. Pin structured blocker, location or minimum progress and resolved intent on refusal; prohibit output. Require strict success as soon as supported.
- **I3–I11 · Historical smoke probes.** The [complexity ladder](../integration/library_splits/COMPLEXITY_LADDER.md)
  now exercises emitted entries. The editor smoke requires a fetched split module and a successful
  drawing interaction. Renderer source matching, private API probes, startup traces and the
  hand-staged Zod graph were retired. Exercise individual linking rules on small fixtures.
- **I12 · Zero emissions.** Manual `L/source_ownership_test.mjs:136–140,200–229,333–350` can classify a signal as unresolved or a crash with a report file as refusal. Require typed reports, separate process failures, timeouts and assignment drift, and promote a real success and crash test to CI.
- **I13 · Zero lowerings.** Manual `B/lowering_census.mjs:99–140` counts caught dump failures among “Lowered” files. Reconcile shard manifests and separate attempted, parsed, refused and lowered. An all-TypeError shard must fail, never count as progress.

## Selectors and placement exchange

- **S7 · Lean controls.** `lean/operations/authored_spec_test.mjs:52–74` uses contiguous owners. Move [0,2] around a retained unit via selectors and compare the emitted behavior. `lean/selectors/Selector/ResolutionTest:84–87` checks a missing target. Also reject a nonexistent column on an existing one-export entity.
