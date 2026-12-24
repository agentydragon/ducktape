# Debundle engineering log

Keep the [plan](PLAN.md) current and record dated evidence here. For a
proof, name the production caller and the property the caller consumes.
For a regression, record the smallest failing case, the control and the
remaining limitation. Link the library evaluation separately.

## 2026-12-18: Retry selection

**Test-only progress.** [CommonEntry](../checker/Checker/Common/Entry.lean) and
[InstalledExact](../checker/Checker/Installed/Exact.lean) provide a test validator
and an adapter for installed programs. The [six staged layouts](../checker/Checker/Test/PreferredStageTest.lean)
now [pass with the selection proof](https://app.buildbuddy.io/invocation/8d45c8b1-5b07-4a8d-9eb8-3697d697f4f7).
Each resumes the plain legacy check once. The callback reuses the
inspected links. Its receipt identifies the selected installation and
display. Both sides exhaust fuel at 0 and 1 and start normally at 128.
Two stale trees and three unsafe schedules leave no output. The two
`01423` probes only inspect: the selector accepts the constant layout
and refuses the capture exchange at units 3 and 4.

**Private comparisons.** These runs used an earlier common checker.
On the legacy path, [seven libraries](https://app.buildbuddy.io/invocation/188e7ef6-91d3-40f6-a5fd-8316ed235b57)
took the plain batch. [YAML and Zod](https://app.buildbuddy.io/invocation/47c2cd3f-d172-45e4-ade3-32ceeefc5d42)
suppressed the equal-order retry after refusal and succeeded on the
source-order proposal. Both attempts of raw operation 3 failed. The
legacy diagnostics named `[0,1]` then `[2,3]`; the common checker
reported `conflicting schedule` for both.

The [offer tree](https://app.buildbuddy.io/invocation/496eb34f-5e52-4541-94d9-bd100ac643e0)
lets each validator decide when to retry within a batch. In the
[ten synthetic cases](https://app.buildbuddy.io/invocation/c7626a5f-516f-4eb1-b466-709bcc9d7cef),
both accepted all ten at `allOutcomes`. They agreed on one plain winner
and two retained winners. In the other seven the legacy check stopped
at plain and the common checker retried and chose retained.
In the [Object.defineProperty control](https://app.buildbuddy.io/invocation/89ae69b5-cc61-478a-aa88-65649e5cc28a)
the stopped states differ outside the [promised worlds](ALGORITHM.md#inspecting-a-fixed-batch).

Record every reached attempt, including losers, as refusal, `endings`,
`upToStop` or `allOutcomes`. With `new WeakMap([])` and `{id: 7}`,
both chose retained at `allOutcomes`. The [legacy check](https://github.com/agentydragon/ducktape/blob/7d7e5659d22c1f9d12e7a9f4e481ff00ba4d4620/devinfra/js/debundle/lean/operations/Operations/RetainedSelectionTest.lean)
accepted plain at `upToStop`; the common checker refused it with
`conflicting schedule`. Preserve or account for that weaker acceptance
for non-strict callers. It cannot authorize strict publication.
These comparisons establish neither state equality nor a speedup.

To reproduce the private runs, apply each runner artifact to its fork pin:

- [`library-reached.patch`](https://app.buildbuddy.io/invocation/ab5e3bf9-c063-4a42-afb4-996472381b08)
  on [`5b8fde53`](https://github.com/agentydragon-agent/ducktape/commit/5b8fde537c498078a3545e52f09d23a35a47ebed)
  gives tree `6ece09b63b436ce4c691a0392802c254d80ec1b3`.
- [`offer-tree-common.patch`](https://app.buildbuddy.io/invocation/0961f235-5403-413d-b7f9-a69732388866)
  on [`98fe780a`](https://github.com/agentydragon-agent/ducktape/commit/98fe780a8f17a38eb0eb5f9c8a4d75cfe765be0f)
  gives tree `d59965aad4d58e8105b980231414904a59702066`.
  The standalone test uses ordered placement instead of the common checker.

## 2026-12-18: six selected layouts pass the common checker after readback

In a private test overlay, [three focused tests passed](https://app.buildbuddy.io/invocation/b4dfddcc-a086-428e-b0de-935d56cb3a7b):
`common_stage_test` and the common-entry and installed-startup axiom audits.
Reproduce the unmerged run from [driver `afe8a6b6`](https://github.com/agentydragon-agent/ducktape/commit/afe8a6b6e3585d70e9ead05dc8c608a7adb3b622)
(parent `7a0b1485`) with the [runner's patch and command](https://app.buildbuddy.io/invocation/643bd89e-d621-4452-977c-084643665ef7).

For each promotion, the legacy selector still chose the request. The driver
required an all-outcomes plain attempt with the same installed program and
startup display. It emitted the modules to a work directory and used
[`PreparedReadback.check`](../checker/Checker/PreparedReadback.lean) to compare the
reread files with the planned layout. `InstalledStartup.check` reinstalled
the templates on that readback and passed the newly linked source/candidate
pair to the same [`CommonValidator.check` at `2898f50e`](https://github.com/agentydragon-agent/ducktape/commit/2898f50e9439758b7eaac87ad41a1dc63b2d9f28).
The callback required both an exact layout and a machine checkpoint.
It transferred the source's normal startup through job drain at fuel 128
before promoting the test directory.

| Selected layouts (original unit IDs in target order)              | Node observations on the promoted modules                                                                         |
| ----------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| Arithmetic snapshot `120`, cross `2013456`, independent `0134526` | All exported `area=42, before=10`; snapshot ended at `balance=10`, the others at `balance=15, after=15`.          |
| Constant, read-only capture and writing call, each `01243`        | Final `(calls, snapshot, answer)` was `(0,0,42)`, `(3,3,3)` and `(1,0,42)` respectively; all exported `marker=1`. |

Arithmetic used the standalone ECMAScript profile with no promises; the
calls used open-world references with the ECMAScript promise. Redirecting the
`before` export to `balance` or the `twice` import to `calls` preserved unit
placements but failed physical readback. Moving the arithmetic snapshot too
early, advancing its write, or calling the writer before the snapshot failed
the common check with `conflicting schedule`; the selector named the units
it could not exchange. None of the five controls left a destination.

For `01423`, the common checker certified the constant and read-only call
pairs. The legacy selector selected the constant layout; the [strict CLI](https://app.buildbuddy.io/invocation/e82a1819-54c9-4429-ade5-9d78543b6e4a)
reported normal reference startup but only an `up-to-stop` guarantee.
For the read-only capture the selector itself refused the exchange
of units 3 and 4. Neither pair was staged or run in
Node at that order. The [strict publication test](https://github.com/agentydragon-agent/ducktape/commit/c7af2a462805385e674df8e0ac17756eee4d0bbe)
left no output for any of the three `01423` requests. The six promotions
above exercise a test callback; the CLI still uses the legacy checks.

A [separate comparison](https://github.com/agentydragon-agent/ducktape/commit/0737659441373133eca46f4e82b02414887a755f)
used the same checker in a different overlay. The [pilot](https://app.buildbuddy.io/invocation/21b49487-e79c-4335-b22d-96afee7636e0)
and [remaining tests](https://app.buildbuddy.io/invocation/4f501256-2e65-4817-967a-66cb34684bfc)
matched direct verdicts and accepted strengths on 11 library attempts and
two attempts on the final raw operation. The test reconstructed the first
crossing from a mirror of the effect summary. The checker returned only
the refusal reason. These 13 comparisons do not establish matching
diagnostics, retry selection or publication.

## 2026-12-18: Three scalar controls lost and recovered

The [linked cases](https://github.com/agentydragon-agent/ducktape/commit/72c5095f83712cccc12b7e92f3a41d06da87d7c7)
pass each pair once to the [full and mixed scalar checks](https://github.com/agentydragon-agent/ducktape/commit/b517ed68100485c6886bb40f718391db1fa8c52c)
and the common checker at `2898f50e` in a private overlay. The
[`common_loss_matrix_test` log](https://app.buildbuddy.io/invocation/aa9155a4-a860-4cf5-a4dc-0e0bc9a48cf9)
shows three lost acceptances, each with a fixed trailing throw:

- Both scalar checks accepted swapping two numeric literals after a fixed
  `queueMicrotask` call. The common checker reported `missing source arithmetic budget`.
- Both accepted swapping two boolean literals. The common checker reported
  `conflicting schedule`.
- Only the mixed scalar check accepted moving `const b = 3;` ahead of
  `const a = 2; var idle;`. The other two reported `conflicting schedule`.

The [successor on `2898f50e`](https://github.com/agentydragon-agent/ducktape/commit/077fa8be0f231d84de21f9935b957c7b27144126)
passed [seven focused checks](https://app.buildbuddy.io/invocation/517d62b2-48b9-4e38-a3ad-6f8d73e27823).
`common_prefix_test` recovered all three and still refused moving a read
before initialization. `literal_start_test` rejected moving an inert row
ahead of a pause: at one tick the original stops and the candidate runs
out of fuel. This tests [dispatch before the scan](ALGORITHM.md#choosing-one-scan)
separately from the staging and library overlays. These controls require
exact results even on throws; they supply no normal startup witness.

The [four-way comparison](https://github.com/agentydragon-agent/ducktape/commit/1123e6a1e56f060144519480fe7184d1eda9f1c2)
used the same seven linked pairs for all four checks
([runner](https://app.buildbuddy.io/invocation/03247cb2-a67c-4d60-a29f-b163e6595663),
[`four_release_matrix_test`](https://app.buildbuddy.io/invocation/0b3214d4-df55-490f-9415-f5e659be5602)).
Full scalar, mixed scalar, `2898f50e` and `077fa8be` gave 3, 4, 1 and 4
exact certificates respectively. Mixed scalar and the successor agreed
on every verdict, including refusals for the early read, first tick and
changed tail. Their early-read reasons differed: `active order conflict`
versus `conflicting schedule`.

## 2026-12-18: Nine library splits and two losing proposals

[Nine library tests and one refusal control passed](https://app.buildbuddy.io/invocation/7b095563-b0c2-4520-9c54-00e98740087b)
in an offline comparison. The run used a private test overlay. The suite
on `devel` does not yet check these diagnostic differences.
To reproduce, start from the [unmerged driver](https://github.com/agentydragon-agent/ducktape/commit/1e4a88f99407e468f830c79b26e2442315b5649c)
on base `7a0b1485`. Apply the [private test runner's](https://app.buildbuddy.io/invocation/51119723-3386-4b8f-94fe-2fa003861607)
`command-0/library-overlay.patch` with `git apply --index`. Verify that
`git write-tree` prints `1239b8a4b9245367b8a16cbeb57a26a86899ae43`
before running the ten targets in the runner log.

Both validators accepted the ordinary proposal for Acorn 8.19.0,
colord 2.9.3, semver 7.8.6, D3 Shape 1.3.7, D3 Array 3.2.5,
D3 Polygon 3.0.2 and Marked 18.4.0.
For YAML and Zod, both validators refused the ordinary batch. Retaining
requests gave the same module order, so the selector skipped that retry.
Both validators accepted the first source-order attempt. The CLI
reported that batch, normal startup and the applied renames (232 for YAML,
none for Zod). Only the offline comparison reported the losing diagnostics:

| Bundle                | Production check on the losing batch                                                                                          | Scalar check on the same batch                          |
| --------------------- | ----------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------- |
| YAML 2.9.1, 256 rows  | Cannot exchange IDs 3/4: 4 may throw ahead of 0. The reason also names the `Object.defineProperty` capture crossing unit 249. | ID 4 moves from 4 to 0, ahead of ID 0 (0 to 249).       |
| Zod 4.6.7, 1,070 rows | Cannot exchange IDs 7/8: 9 may throw ahead of 3.                                                                              | ID 4 moves from 4 to 1,066, ahead of ID 2 (2 to 1,068). |

Positions are zero-based. The scalar result is `conflicting schedule`;
the scan identifies the first rejected row and an earlier barrier sufficient
to block it. Neither refusal demonstrates a runtime throw.

All nine used `--host-promise ecmascript`. All used `--renames=on` except
colord, D3 Polygon and Zod (`--renames=off`). Two results depend
on additional [realm assumptions](PLAN.md#next-evidence-for-the-browser-free-milestone):
semver and Zod required `native-object-freeze`, semver also required
`typeof-undefined:process` and Zod required `ecmascript-global`.
Zod's reference run also used `--reference-error-realm node`,
`--reference-string-compilation`, `--reference-absent-global navigator`
and `--reference-fresh-global` for both `__zod_globalConfig` and `__zod_globalRegistry`.

The [earlier comparison](https://app.buildbuddy.io/invocation/ccaddc1d-fbd8-468a-961c-34849f69b316)
still passed after dropping YAML's losing phase or changing Zod's retention
flag and reasons. The revised driver caught all eleven mutations per trace,
including changed occurrence IDs. It checks the ordered attempts, suppression
reason, winner and each validator's cause against fixed expectations.

In the [raw operation-log control](https://github.com/agentydragon-agent/ducktape/blob/1e4a88f99407e468f830c79b26e2442315b5649c/devinfra/js/debundle/lean/operations/retained_requests_test.mjs), retention
changes module order at operation 3. Both attempts fail: the CLI exits 1 with
no output tree and reports IDs 0/1 in `refusal.scheduleFailure` and 2/3 in
the nested `retainedRequestsFailure.scheduleFailure`. The offline trace checks
both attempts in order and has no winner, move checks or candidate startup
for that last batch. This control exercises a raw log after two successful
operations. The scalar barriers reverse positions 0/1 and 2/3 respectively.

[Migration](PLAN.md#stage-m) remains blocked. All nine authored splits
succeeded, so none tested a failed source-order fallback. Agreement on
the winner and normal startup does not establish identical diagnostics,
rename decisions or emitted bytes.

## 2026-12-17: strict splits and the isolated writer

At [1c17a10249f6](https://github.com/agentydragon/ducktape/commit/1c17a10249f6e181c2e8edc3d383f5a83254d4a7),
75 of 75 distinct test targets passed without cached test results:
[26 including all nine complete bundles](https://app.buildbuddy.io/invocation/792b63f7-ecf6-4b18-ad84-12fb43b68b25)
and [49 more](https://app.buildbuddy.io/invocation/0f733234-8ac2-4d2f-97ce-e8417528de43).
The [library tests](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
checked startup and consumer behavior under the [recorded assumptions](PLAN.md#next-evidence-for-the-browser-free-milestone).
They did not repeat the source ownership audits.

A separate review found that 8 of 9 safe layouts published and all 5 unsafe
layouts were refused. The [failed positive](https://app.buildbuddy.io/invocation/b479da27-1703-412b-8706-6f1e66293205)
is outside the 75: moving only `write` away from `const initial = 1`
should preserve both the `TypeError` on assignment and the value 1.
With a mutable binding the assignment succeeds, so the same split must
still fail. Keep the [exit criteria](PLAN.md#exit-criteria) open.

## 2026-12-17: where the remaining work joins

[Reusing conversions](https://github.com/agentydragon/ducktape/pull/26193)
cut conversion counts from 62 to 1 on D3 Array, 11 to 1 on Marked and
222 to 76 on YAML. The [baseline](https://app.buildbuddy.io/invocation/978de932-7be9-4abc-ba41-510a68fe4ce2)
and [repeat](https://app.buildbuddy.io/invocation/d0864b9b-9ccf-40d9-993a-a1c57bc20f23)
kept the same outputs and validation order. [Row reuse](https://github.com/agentydragon/ducktape/pull/26202)
on top of that cut the [Zod median](https://app.buildbuddy.io/invocation/4b6943d4-5063-4417-89d8-f320009701d1)
from 3566.5 to 1999.5 ms in six interleaved uninstrumented runs per
version after warmup. Stdout and emitted trees matched. A stale owner
still failed at operation 1, move 2 without writing files. Profile the
remaining stages before investing in more selection work.

Three controls constrain the [handoffs](PLAN.md#parallel-work):

- **F4:** In a [nullary call](https://app.buildbuddy.io/invocation/ae91ef5a-8e0d-42ff-8bc4-6f44a9ab82e4),
  replacing `true ? 1 : undefined` with `true ? 1 : arguments` preserves
  the projected value and empty read set. Entry allocates an extra
  arguments object. A summary promising unchanged state must account for
  function entry even when the body ignores that object.
- **R6:** [Prepared rows](https://app.buildbuddy.io/invocation/f955a14b-a627-4560-a5ff-1597dc830b4f)
  can enter the ordered graph without passing through the decoder. At one
  tick a leading await of a missing name throws and permits reading an
  exported `var` as undefined. Moving padding ahead exhausts fuel and
  loses that read. This defeats unrestricted transfer for keep-going
  graphs. Check which strict callers actually have a startup witness.
- **H2:** A [host receiving a reader](https://app.buildbuddy.io/invocation/3564cb5f-2e74-4700-ba39-1cd93da479a6)
  calls it immediately, saves it and returns or throws into a catch.
  After reassignment the current reader gives 1 before drain and 2
  afterwards in both variants. Calling the saved reader distinguishes
  2 from 1. The proof needs the identity acquired at the request even
  when the current export is callable. These traces do not establish
  equivalence for other hosts.

## 2026-12-17: roots across a reply

In a [machine request](https://app.buildbuddy.io/invocation/974ca574-364a-4e87-8b30-24444d390c75)
with an old job O, the prefix enqueues P, dispatch enqueues D and the
suffix enqueues S before throwing. The pending queue depends on how the
call ended:

| Path                                  | Pending jobs |
| ------------------------------------- | ------------ |
| Dispatch returns, suffix throws       | O, P, D, S   |
| Dispatch throws after enqueueing      | O, P, D      |
| Protocol supplies a throw at the call | O, P         |

Checking only the additions misses O. Checking only the state at dispatch
misses D. Carry the incoming jobs and errors through each reached reply
and check both appended slices, even on a throw.

A [saved reader](https://app.buildbuddy.io/invocation/9794a11d-8eda-42ca-9ac3-f0da49cb894c)
can outlive its export. In two independently linked programs, save
`read` before the module assigns `read = 0`. One closure reads `live`,
the other reads `twin`. Both return 1 until a queued job sets `live = 2`.
The saved calls then return 2 and 1. Comparing current exports with a
frame that excludes the former reader accepts the pair. Adding the
saved address to the roots or requiring exact state rejects it.

This fixture models a client acquiring the reader during initialization.
It does not show a certified move that changes behavior. An installed
client proof must establish where the client acquired each reference it
can still call and keep that reference visible across reassignments.

## 2026-12-17: batch retries

[Batch planning](https://github.com/agentydragon/ducktape/pull/26150)
shares static selections between plain and retained-request attempts
within a single batch. On a [paired Zod comparison](https://app.buildbuddy.io/invocation/56a8d4c0-0ecd-4761-a1f0-a53d8fdb5a3d),
six timed runs per binary after warmup on the same runner gave medians
of 4.78 and 4.21 seconds. Stdout and emitted trees matched. A conflicting
move still failed at operation 1, move 2 without writing files.

[Before](https://app.buildbuddy.io/invocation/6e64daee-8f68-4c41-a40f-b45b3fddeeed)
and [after](https://app.buildbuddy.io/invocation/bb366835-d537-46c8-a066-3ea472efc27b)
probes matched 121 normalized verdicts and 55 output trees. The
registration-first control halved static unit checks from 14 to 7;
both runs still visited import settlement eight times. Reusing a unit
ID across batches would miss ownership changes after the first move.

[Reversing 512 independent writes](https://app.buildbuddy.io/invocation/e3329d89-25b1-4210-9df0-02a4e17c82ac)
creates 130,816 inversions but uses no exchange script. The planner
compares two lexical prefixes. [Zod](https://app.buildbuddy.io/invocation/ba45300d-e760-4bb2-94b2-7a4f1d833999)
instead spends time checking selections: 76 calls visit 3,212 rows for
1,070 units. Of the 25 selections in the serial proposal only one sees
the same graph and owners as in the final batch. Reuse immutable row
facts separately from ownership and target checks.

## 2026-12-17: finite request plans

The [interactive path experiment](https://app.buildbuddy.io/invocation/9f9e0cbd-11df-47ec-b597-f0be3a0f5c07)
reproduces the six existing protocol checks with machine requests at
the linked sites. A read followed by a call does not cover the plans
accepted by [the old scheduler](https://github.com/agentydragon/ducktape/blob/0c4c4725cf89fa675e310ae2ac655f4d40a6a3cc/devinfra/js/debundle/lean/EsmSplit/CoreJS/InteractiveSchedule.lean).
At budget 100, compare each program with itself:

- An empty program with two empty plans certifies. Searching for an
  initial read rejects it.
- For `const read = options.seed; throw "gap"; const end = decide(1);`
  with plan `[0, 1]`, the production reply reaches the user throw before
  the call. The machine also throws. Treating a failed search for the
  second request as a model stop rejects the pair.

Even an empty plan must run the remaining statements. For one literal
declaration, the former recursive proof
succeeded at two ticks. [The machine](../checker/Checker/Test/RecordPrefixTest.lean)
exhausts at three and finishes at four. The [empty plan comparison](https://app.buildbuddy.io/invocation/e6e102ce-a904-4f26-b250-86deb6403041)
confirms the split at three ticks on a linked declaration.

[Plan traversal](../EsmSplit/CoreJS/Observation/InteractivePath.lean) takes relative
row offsets and a proof of where execution ended or how to resume the
reached request. Following production replies recovers the original run.
The [installed path proof](../checker/Checker/Interactive/Path.lean) uses the machine before
draining jobs. It checks the same export names and addresses on both sides.

[Machine segments](../checker/Checker/RequestSegment.lean) expose direct calls and
literal text-key reads in constant initializers and expression statements.
Operand evaluation stays inside the segment. With one tick left we can
observe dispatch; a returned or thrown value still needs time to unwind.
The [tests and proof audits](https://app.buildbuddy.io/invocation/dd2af048-f110-4a82-b666-535b8fbf0fdb)
cover short budgets, independent offsets, user throws between requests
and refusal on a reported reply even when production succeeds.

After [migrating the path checker](https://github.com/agentydragon/ducktape/pull/26175),
no Lean module imported `InteractiveSchedule`. Only its own audits built
it. Retire those recursive fuel claims with the implementation. Audit
`traverse_runs` and `productionBranch` directly and the linked machine
theorems through `CheckedPaths`. The generic traversal has no dependency
on either evaluator. [Eight checks](https://app.buildbuddy.io/invocation/87023f4f-3670-476a-9267-fb88905f73de)
passed after deletion.

## 2026-12-17: interleaved private helpers

In D3 Array 3.2.4 bundled with Rolldown and minified with esbuild, the
quantile module claims units 76–78 and the helper at 5. A module body
can run only once. Splitting catchall units 55 and 57 around 56 fixes
that local order but [still fails](https://app.buildbuddy.io/invocation/47728fd4-e5e8-4541-90fd-9e201e02808d)
to reproduce the original order of all the units. The ordinary fallback
reports the failed exchange at 56/57.

[Disabling helper inference for quantile](https://app.buildbuddy.io/invocation/55edb6b9-89e2-459c-b512-9e559652632a)
certified both rebuilt releases with all 79 public exports, but moved
unit 5 to a residual file and reduced named claims from 113 to 112.
[Giving it a separate owner](https://app.buildbuddy.io/invocation/32d23417-5ea0-4da5-84f7-aa7de90f3b1b)
certified 3.2.4 with 113 bindings in 65 modules. The receipt records
that owner separately from quantile.

[The source maps](https://app.buildbuddy.io/invocation/911599b6-5bdd-4fb0-b73e-fb1c50dcdeb2)
identify unit 5 as `numbers` from `src/number.js`. Claiming it with
unit 4 kept all 113 bindings and certified three rebuilt bundles.
The published bundle and its remangled variant inline the generator.
Making the extra declaration mandatory rejects both.

[The failed interval plan](https://app.buildbuddy.io/invocation/da28af84-2b08-4a6a-b4b3-b4d695c721b1)
returns to quantile after bisect (units 5, 6, 76). [Helper routing](https://github.com/agentydragon/ducktape/pull/26160)
keeps the reader's logical claim but emits the helper in a separate file.
The [five-input CLI comparison](https://app.buildbuddy.io/invocation/e68269d3-f74a-477e-8753-39edb7876442)
used the same selectors with private helpers and interval splitting:

| D3 Array input                | Named units | Residual units | Quantile runs |
| ----------------------------- | ----------: | -------------- | ------------- |
| Published and remangled 3.2.5 |     108/108 | None           | 70–72         |
| Fresh 3.2.5                   |     113/114 | 55             | 5 and 75–77   |
| Rolldown 3.2.4 and 3.2.5      |     113/115 | 55, 57         | 5 and 76–78   |

All 79 public aliases kept their providers. The [small CLI control](tests/selectors/authored_spec_test.mjs)
puts an exported constant between a helper and its only reader. The
reader returns 41 after splitting. [Explicit pins and file collisions](https://app.buildbuddy.io/invocation/358e3918-e324-4712-965e-10d0a2795a78)
still block the split and leave no output.

The verdict reports physical owners. [Two different specs](https://app.buildbuddy.io/invocation/b37305ac-63e4-42f8-b6a4-f25bf51a21b9)
can produce identical files and verdicts: one infers a helper and the
other names its sibling explicitly. The startup certificate alone cannot
identify the original spec. Looking up a helper annotation after partitioning
the pins also lost the binding from the named module. Resolve annotations on
the logical module, then let the printer place each binding comment by its
original ordinal. The [CLI test](tests/selectors/authored_spec_test.mjs) checks both emitted
files and verifies that a stale annotation leaves no output.

## 2026-12-17: private call budgets

[The numeric private chain](https://app.buildbuddy.io/invocation/c8f0da2f-49a2-4d61-92be-fe271eebdf48)
passes both prefix and chain checks with the unchanged layout. Compare
`id(2)` with `id(1+1)` under the private binding change. At 17 ticks the
machine reaches the same arguments with 7 and 3 ticks left. The first
call returns and the suffix throws 2. The second call exhausts its budget.
Both programs exhaust at 0–16, disagree at 17–20 and throw with matching
replayed states at 21. The probe ran through 32. Fuel monotonicity
extends completed results to higher bounds.

The recursive contract cannot simply be restated at the same machine
budget. Replaying a hidden write at a fixed call budget does not prove
agreement between calls at different budgets. Compare both prefixes,
including a request reached on only one side, then the dispatched
results and the continuations with their own remaining ticks.

## 2026-12-17: Marked release control

With the checked-in spec, ECMAScript host promise, renames enabled and
the default 20-second reference budget, Marked 18.4.0 certified normal
startup and all outcomes. [Ownership](https://app.buildbuddy.io/invocation/a0012d27-a3d4-4664-bb49-a447b48afb2b)
was 125 of 152 units across ten specific owners, 27 in the entry and
none in a catchall. The consumer passed. Version 16.4.2 published
nothing: the first required class pattern expects a checkbox method
absent in that release. The 70 misses count selectors, not units.

[Three CLI runs per release](https://app.buildbuddy.io/invocation/f87d2296-9b24-4141-b7ad-d777f0b7a88f)
on the same runner gave median wall times of 305 and 126 ms and median
peak RSS of 81,028 and 72,988 KiB respectively, excluding build and
consumer. The second timing ends at selector refusal.

## 2026-12-17: reversing independent declarations

In a [512-row linked reversal](https://app.buildbuddy.io/invocation/17f78fe3-742e-4198-9d40-a3cb719cc52d),
three classifications per write walked 395,520 binding entries. Building
one scope index and resolving each row once took 512 lookups. Both
versions made 2,304 sort comparisons and checked all 512 target rows.

The [batch CLI](https://app.buildbuddy.io/invocation/65acf7c8-4002-4f54-84fd-60299d058ff2)
took the lexical route before reaching that scan. Move each declaration
into a separate module and reverse the imports. At 128 declarations,
8,256 source binding visits became 128 inserts and 128 lookups. All
128 singleton target lookups stayed direct. With 128 pairs of constants
and aliases, each target scope had two bindings. Building indexes there
cost 256 inserts and 384 lookups instead of 512 list visits. L8 keeps
those small scopes on direct lookup. These are operation counts.
All ten cases checked the actual order on both sides, certified startup
and compared every export.

[After L8](https://app.buildbuddy.io/invocation/e064a22a-f045-4af6-812e-9449d5dec419)
all ten still passed. For 128 pairs the checker built one 256-binding
source index, reused it 255 times and made 256 destination and 128 alias
lookups. It built no indexes for the two-binding target modules.

[Profiling layout before the machine check](https://app.buildbuddy.io/invocation/4697d059-7433-430a-ba83-0dad7346ba31)
found 1,048,512 priority name visits for 128 reversed groups versus
16,383 in order. The provisional insertion sort scans the priority
list on each comparison. Inferred dependencies still read this order.
Compare indexing the first occurrence of each name against deferring
the sort for fully declared batches only. Check the first missing
provider, same-provider specifiers, bare requests and emitted bytes.

## 2026-12-17: reusing a vacated name

[Rebuilding D3 Shape](https://app.buildbuddy.io/invocation/7817845b-1c19-4183-9638-21f0d7bc0252)
with esbuild 0.28.2 and identifier minification off changed all 132 input
spellings. The same spec selected the same 151 units, 52 owners and 132
alias targets. Operation 57 refused `path_default → path` even after
`path → createPath`. [Disabling renames](https://app.buildbuddy.io/invocation/7f21d3af-ddde-458d-8e3b-1aa21e3c4610)
allowed strict publication and the full consumer passed.

[Small CLI control](https://app.buildbuddy.io/invocation/791c417c-3984-4d4a-ad8e-d77c95ef73fd):
rename `x → y`, then `z → x` in a module with `const x = 2; const z = 7;`
and `export function pick(second) { return second ? z : x; }`.
The first edit succeeds. The second still fails because `x` occurs in the
original binding table. L6 must preserve the two results 2 and 7. Refuse
if the first edit is omitted, if a parameter named `x` would capture the
use of `z`, or if a later edit tries to restore the first binding to `x`.

After [allowing vacated names](https://github.com/agentydragon/ducktape/pull/26102),
six other requests still collided with nested function names. An outer
function declaration binds its name outside its own body. A call inside
the body, however, might refer to that outer binding. Check the resolved
references when writing and restoring capture lists: restoring by spelling
alone also rewrote a nested function's reference to itself.
[Both builds](https://app.buildbuddy.io/invocation/2f7b4b38-98bf-47c1-96dc-66fb8a397537)
then certified with all 75 rename edits. The proof for recording module
uses relies on correct resolution and traversal of the syntax tree.

## 2026-12-17: a dispatcher can observe its remaining fuel

[Ten CLI cases](https://app.buildbuddy.io/invocation/ca1ecdae-3614-49c1-8754-1e52087b5345)
had machine support for all 29 accepted changed scopes. R6 needs transfer
for every accepted ordered link. In particular, the private partial
`linkedStatement` and `linkedBlockBody` functions do not supply a theorem
about their output, and body lowering can also produce opaque statements.
[Opaque statements](../checker/Checker/Machine/Scope/Statements.lean) already have
scope transfer via `ScopedStmt.opaqueStmt`. R9 must cover the concrete
outputs, including successful retries, or remove the need for that premise.

[An accepted graph batch](https://app.buildbuddy.io/invocation/42ef4066-911f-44d0-8dc1-b9c7be522002)
moves `function f() { return 42; }` to another module, leaving
`export const x = f();` in the entry. Let the dispatcher return its fuel
as a string. At input 12 both recursive schedules export `"10"` and
both machine schedules export `"6"`. The machine charges separately for
the call, lookup and argument transitions before dispatch. The existing
universal contract admits this dispatcher. R6 must compare the original
and installed schedules within each semantics. Equal residual budgets
across the two interpreters would be a false premise.

## 2026-12-17: registration at two ticks

[RegistrationFrame.checkAt?](https://github.com/agentydragon/ducktape/blob/37aadddd65/devinfra/js/debundle/lean/operations/Operations/RegistrationFrame.lean) accepts a
private `const flag = true` crossing an opaque world operation with no
operands or exports. At fuel 2 in the probe world, the machine exhausts
its budget with the declaration first and reports an unknown operation
with it second. The [executable comparison](https://app.buildbuddy.io/invocation/cae7b040-6fe0-46d7-8d78-130e205a89c7)
rules out directly substituting the machine in the old all-budget theorem.

R7 covers calls once reached. R8 must also account for executions that
stop earlier. [Strict startup](../checker/Checker/Startup/Transfer.lean) checks
one admitted world and bound. A universal pre-drain equality can transfer
every checkpoint, but requiring that optional proof would exclude some
currently certified scripts.

## 2026-12-17: ownership depends on readers and initialization order

The same layout on [two Marked releases](https://app.buildbuddy.io/invocation/6c93c1ed-2637-4d1e-979c-fe221758d06d)
recovers all 125 units on 18.4.0 but misses 76 selectors on 16.4.2.
The older release inlines helpers such as `pushValues`. A4 keeps the
public anchors mandatory and infers private helpers from the owners of
their readers. Check the ownership of each unit on the control release;
count unresolved selectors separately on the older release.

After [recovering Zod's traversal functions](https://github.com/agentydragon/ducktape/pull/26074),
the classic parse selectors find twelve more units. Their calls need
an error constructor from the catchall. Later schema initializers in
that same catchall need the factories. [A single catchall fails placement](https://app.buildbuddy.io/invocation/9b87ea97-8931-4fd4-926d-fd30d7849737).
Changing import order cannot reproduce A, B, A with a single execution
of A. L4 splits the remaining code at named owners and checks that every
original ordinal occurs in exactly the expected file.

## 2026-12-17: independent writes and callback frames

[Composing primitive reads](https://github.com/agentydragon/ducktape/pull/26070)
raised strict acceptance on a small held-out matrix from
[7/10](https://app.buildbuddy.io/invocation/c27ae0a2-c6a6-4e61-b78f-af8ce9aefa10)
to [9/10](https://app.buildbuddy.io/invocation/c80adbe2-06de-4859-b2ae-15b6be153c19).
Each success had the requested initializer in its owner and matched source
exports. Both runs refused four unsafe moves without writing output.
These probes compare branches, not library coverage.

[Minimizing the miss](https://app.buildbuddy.io/invocation/3149fa0e-3a40-48ef-ad3f-55f8be558e46)
left `export const marker = 9; export var half = Math.PI - 1;`.
Changing just `const` to `var` blocks extraction. A bare `Math.PI`
still moves. F6 targets the peer check in `MachineCapture.captureFirst?`:
use the destination's write preconditions, not the initializer's spelling.

[Moving the call tests](https://github.com/agentydragon/ducktape/pull/26069)
removed recursive execution from three runners. Retiring the universal
proofs also requires R7. `MachinePrivate.Matched.production` consumes a
dispatch frame; the step induction needs entry and resume. The frame can
preserve an allocated result cell, but a later job can retain other roots.
Check those at the job boundary before claiming a whole-program result.

## 2026-12-17: integer-indexed Set and Define

[`IntegerView.setElement`](../EsmSplit/CoreJS/Runtime/Object/Access.lean)
shares numeric conversion, bounds checking and backing-store writes for
integer-indexed Set. Preserve the spec order: `ToNumber` runs before
`IsValidIntegerIndex`. With `new Uint8Array(1)`, an out-of-bounds numeric
Set succeeds without changing the element, while an out-of-bounds Symbol
Set throws before the no-op. The machine control and Node comparison are in
[`TypedArrayIndexedWriteTest`](../model/TypedArrayIndexedWriteTest.lean).

The Node control also confirms that an object value's `valueOf` runs on an
out-of-bounds Set. The model stops at object-to-primitive conversion, and
typed-array Define remains an unsupported `defineOwnWith` path: Node accepts
an in-bounds value descriptor and rejects an out-of-bounds one. These are
language-support gaps; keep the internal Set and Define paths distinct until
that behavior is modeled.

## 2026-12-17: a borrowed method and its home object

[MakeSuperPropertyReference](https://tc39.es/ecma262/#sec-makesuperpropertyreference)
reads the home object's prototype after the key expression runs. The
[evaluator](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/Eval.lean) and the
[machine](../EsmSplit/CoreJS/Machine/Machine.lean) now build assignment targets
with [makeSuperRef](../EsmSplit/CoreJS/Runtime/EvalOps.lean). The
[scope proof](../EsmSplit/CoreJS/ScopeKernel.lean) shows that the
result needs no more name lookups. The [machine target proof](../checker/Checker/Machine/Scope/Reference.lean)
uses [advanceBindOk](../checker/Checker/Machine/Advance.lean) to apply this fact
to the reference actually returned in the state left by the key.

[Scoped.computedKey](../checker/Checker/Machine/Scope/Basic.lean) relates the two
continuations at every budget. A throw skips the waiting frame.
Super reads, calls and targets use this rule, as do ordinary method
calls and the active branch of a chain lookup. A nullish guard can
still skip the key entirely.

In the [machine controls](../checker/Checker/Machine/Scope/Test/MethodTest.lean),
changing the home prototype during the key selects the new getter
and setter. The borrower supplies 7 and receives 22. Its own x stays 99. A later argument can replace the prototype without changing a
callee already read. The [Node comparisons](../model/cases.mjs)
exercise both orders. The [split fixture](tests/bindings/object_super_test.mjs)
borrows the same method before and after replacing the prototype,
both with the base moved alone and with the method's home moved too.

A right-hand side that changes the saved base still stops before either
setter. The specification and V8 disagree on that write. Reinstalling
the same parent succeeds. Key conversion remains in the property
operations, and a key that suspends still needs separate evidence.

## 2026-12-17: unwinding a machine step

[MachineScope.advance_bind](../checker/Checker/Machine/Advance.lean) factors
the first effect out of a guarded step. A value resumes the step.
A throw reaches the remaining stack with the state left by the effect.
Both paths use the same remaining budget. A refusal, exhausted fuel or
a broken seal bypasses both paths.

[Method lookup](../checker/Checker/Machine/Scope/Method.lean), chain operations,
references, declarations and object creation use this rule to compare
two stacks. [Catch entry](../checker/Checker/Machine/Scope/Statements.lean) uses
`advance_saved` to compare the computations selected by two different
environments. [Region locality](../checker/Checker/Machine/Region.lean) still
needs proof that the stack cannot recover from a throw. A successful
run could otherwise come from the handler.

The evaluator's [fuel](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/EvalFuel.lean) and
[reachability](../EsmSplit/CoreJS/StatementFrame.lean) proofs use
`execStmt_tryCatch` and `execStmt_tryFinally`. Both see the same
`attempt` interface. Only a normal finalizer restores the saved result.

In the [machine regression](../checker/Checker/Machine/Scope/Test/StatementsTest.lean),
a getter writes 1 and throws 4. Catch appends the reason and finally
appends 5, giving 145. Returning a method instead gives 1235, including
the argument and call. A refusal leaves 1. A sealed prototype write
reports the broken seal. The machine also checks a return from finally
at nine and ten ticks. Return statements remain outside the top-level
scope check.

## 2026-12-17: writable globals on the machine

[Machine.Evaluates](../EsmSplit/CoreJS/Machine/MachineExpression.lean) counts
the transitions from an expression to its value above any saved frames.
It carries the resulting store. [Projection](../checker/Checker/Machine/Projection.lean)
requires that store to equal the input. A [fresh literal](../EsmSplit/CoreJS/FreshObject.lean)
instead leaves an allocation that the following property read must see.

[Construction](../checker/Checker/Machine/Construction.lean) and
[writable globals](../EsmSplit/CoreJS/WritableGlobal.lean) share
`Evaluates.beforeArguments`. Once the callee is known, the machine saves
it in the call or construction frame. Reading a saved cell costs one
tick and reading the live global costs seven. When the two values agree,
the same argument computation follows at equal remaining fuel.
[IntrinsicMove.globalStep](../checker/Checker/IntrinsicMove.lean) uses the live
read at the reached store, including replacements.

The [split test](../model/writable_global_test.mjs) replaces Array in
the first argument and throws a marker. Both call and construction skip
the second argument, retain the marker and use the replacement on the
next invocation. The [machine test](../checker/Checker/Test/FreshObjectTest.lean)
writes Object twice in one assignment. A successful RHS publishes the
new allocation at 27 ticks and exhausts at 26. A throw leaves the inner
write visible. Preparing the Object prototype link remains specific to
a fresh linker snapshot. Bare Object still requires an ambient observation
in the CLI.

## 2026-12-17: resuming an await

[AwaitReaction.stepJob_iff](../EsmSplit/CoreJS/AwaitReaction.lean) relates
one capability-free job to the activation stored in its handler. Check
the handler's rejection flag against the reaction kind. The machine
dispatches on the saved flag. The kind alone cannot identify the next
control. [AwaitDelivery.checkAt](../checker/Checker/AwaitDelivery.lean) now
records both the handler call and the reporter running on the exact
saved frames, with one fewer tick and the old head removed.

The [two-reader proof](../debug/queued_reaction/QueuedReaction/Resume.lean)
uses the body's completion to identify what resolves the outer promise.
In the [machine test](../EsmSplit/CoreJS/Test/AwaitReactionTest.lean), a
throwing `then` getter rejects the await wrapper before the caller writes 9. A saved catch sees that write, adds the reason 41 and returns 50.
Awaiting the reason again leaves the outer promise pending and appends
another job behind the existing tail. Returning the object after a
different await reads its getter during resolution. Throwing that same
object preserves its identity without reading the getter.

## 2026-12-17: a guard that can skip a host request

[WindowGuard](../EsmSplit/CoreJS/WindowGuard.lean) separates resolving
`window` from asking whether the key is present. Both operations can
change the host state. The machine takes seven transitions to reach the
Boolean above the saved frames. An unanswered membership request keeps
the state from the binding lookup.

[HostBranch](../checker/Checker/Host/Branch.lean) links the source and the split
that moves the guard. When `"x" in window` holds, the guard throws at
13 ticks and leaves the export uninitialized in region 1. It needs no
answer for `y`. Otherwise the empty block finishes at 12 ticks. Each unit
gets the same budget, so the ten-tick declaration can publish either
Boolean and return to region 0. An unanswered `y` leaves the machine in
region 2, with the second lookup recorded and the export uninitialized.

[MoveTest](../checker/Checker/Test/MoveTest.lean) checks the cutoffs and the refusal
to move the declaration ahead of the guard. In that order the probe
for `y` runs even when the guard throws. The [Node test](tests/runtime/host_profile_test.mjs)
logs binding lookups and membership checks on the source and placement
preview. The strict CLI still refuses an unsupported window binding and
writes no output.

## 2026-12-17: cells retained at a stop

[JobObservation.savedByAwait](../EsmSplit/CoreJS/Observation/JobObservation.lean)
checks every queued reaction for a direct reference from a saved frame.
A hit proves retention without executing a job. A miss leaves indirect
paths open. In the [saved callee test](../checker/Checker/Test/PendingCalleeTest.lean),
the frame names the function and only that function reaches the cell.

[TraceObservation](../checker/Checker/TraceObservation.lean) uses this evidence
at either checkpoint. The binding includes its initialization state
and mutability. After a module writes 9, an unanswered hook leaves both
jobs pending. Moving the hook into the first job leaves just the reader.
[Both traces](../checker/Checker/Test/TraceObservationTest.lean) retain the write.
Without the hook, the reader logs 9 and the queue empties.

In the [host crossing](../checker/Checker/Host/Test/StopCrossingTest.lean), moving
`live = 1` across the hook changes the saved binding. Output, host state,
synchronous roots and FIFO still agree. The [mismatch proof](../checker/Checker/Host/StopCrossing.lean)
rules out a shared stop at any budgets and refutes `upToStop` in one
admitted world. The spread control has no queued work and its private
allocation leaves the stop snapshot unchanged.

The [exit tests](../EsmSplitTest/SuspendingExitTest.lean) also put a reader behind
another job. A throwing `then` getter queues a rejection whose catch reads
the changed binding. Removing the reader from the queue leaves the
handler in the heap but removes the direct capture. These checks give
no permission to publish a stopped run.

## 2026-12-17: a literal moved across an unanswered hook

In [LiteralHostCrossing](../checker/Checker/LiteralHostCrossing.lean), resolving
`hook` in `hook("x")` stops the machine on the fifth tick. Advancing
`const tag = "y"` initializes the cell before that stop. The source
still has an uninitialized cell. No higher budget makes the schedules
equal. Both stop observations agree in this world because no object
escaped and no job retained the cell.

[HostStopCrossing](../checker/Checker/Host/StopCrossing.lean) checks the particular
missing binding and the live cell at the same public name in both links.
The spread, enum and resumed-write cases still require an object. The
literal case checks the exact string. The [CLI test](tests/scheduling/literal_host_crossing_test.mjs)
replays the requested move with both a direct export and an alias. Strict
startup refuses each. Node sees the same return and throw behavior in
the alias preview when the hook only logs its argument. Passing a reader
to the hook can expose the temporal dead zone instead.

## 2026-12-17: the first await reaction

[AwaitReaction.stepJob_complete_iff](../EsmSplit/CoreJS/AwaitReaction.lean)
and [AwaitDelivery.checkAt](../checker/Checker/AwaitDelivery.lean) use
[`stepJob_noCapability_iff`](../EsmSplit/CoreJS/Machine/MachineJob.lean).
For a reaction with a handler and no result capability, the machine
removes exactly the head before calling the handler. Its return state
ends the step. The delivery check already requires the exact singleton
queue, so the proof identifies the dispatched job without a second
comparison.

In [AwaitDeliveryTest](../checker/Checker/Test/AwaitDeliveryTest.lean), `await 0;`
discards its result. Substituting 1 still reports the same live value,
but the checker rejects the different job. With an extra job behind the
observer, one step preserves the tail and the singleton check refuses.
A host drain still needs its own budget and completion proof.

## 2026-12-17: one schedule in the graph checker

[Linked placement](https://github.com/agentydragon/ducktape/pull/25764)
checks the value of the callee after copies and assignments. In
`const saved = alias()`, an overwrite can make the call throw. Even
two throws can expose different states. Keep the
[overwrite regression](../checker/Checker/Test/MoveTest.lean) when changing the
shared [schedule laws](../EsmSplit/CoreJS/ScheduleLaws.lean).

Between `0c4884cb57` and `d771ae6eaf`, CLI modules depending on
`DirectCallSchedule` fell from 25 to zero. The
[build guard](BUILD.bazel) also excludes the authored move and split
proofs and the evaluator comparison modules from Graph and Main.
Across all Lean modules in this subtree, 47 still depend on
`DirectCallSchedule`. Direct imports of `Eval` grew from seven to nine.
[Layout construction](../checker/Checker/Schedule.lean) still requires
`Strength.Holds`, even though the corollaries moved out of the CLI.

The [reset regression](../checker/Checker/Registration/Test/FrameTest.lean) now
exercises the machine. If a callback writes the flag and returns,
a queued reader can tell whether the reset ran before or after the
call. Check the live cell again on normal return. A throw skips the
following reset and preserves the callback's write.

## 2026-12-17: from layout to startup

At `8e4c6091e2`, [strict startup](../checker/Checker/Startup/Transfer.lean)
can use one proof for every budget. The [ordered case](../checker/Checker/Machine/BeforeJobs.lean)
needs machine evidence and agreement on the first action. Even an
unchanged layout must resolve the entry exports. A conditional proof
applies only in admitted worlds. A saved script still needs a separate
check. [Projection tests](../checker/Checker/Machine/Test/ProjectionTest.lean)
exercise the distinction in [CI](https://app.buildbuddy.io/invocation/172dab7e-ba71-53ce-8d06-59230a6bb941).

The [layout constructor](../checker/Checker/Schedule.lean) still requires
`Strength.Holds` for a behavioral move. Moving the theorem that reads
that field into an audit cannot remove the dependency. Prove each
decision on the machine and preserve the old guarantee during migration.
Trace the remaining uses through [staging](../checker/Checker/Machine/Startup.lean),
[suspension](../checker/Checker/SuspendExchange.lean) and
[registration](../checker/Checker/Registration/Readback.lean). In particular,
[the registration test](../checker/Checker/Registration/Test/FrameTest.lean) skips
the reset case on the machine. Check the same live write on normal
return and throw at the requested budget.

Work from `devel`. The [executable change](https://github.com/agentydragon/ducktape/pull/24799)
and [realm, reply and error changes](https://github.com/agentydragon/ducktape/pull/24809)
landed separately from the old integration branch. Treat old commits
as examples to compare against current behavior. Record a specific
missing case in the [inventory](PROOF_INVENTORY.md) before porting code.

## 2026-12-17: resolving a live source site

[LiveClosureSource.read](../checker/Checker/LiveClosureSource.lean) checks the
display, then asks [CallableOrigin.lookup](../checker/Checker/Callable/Origin.lean)
for the receiver's site. The lookup checks the intrinsic first. Replacing
it before a call on a missing receiver stops at the changed method.
[CallableReceiver.lookup_iff](../checker/Checker/Callable/Receiver.lean) proves
that, given the intrinsic, replay and invocation agree on the key and
the call leaves the state unchanged.

A site alone cannot authorize text. The [source controls](../checker/Checker/Source/Test/EvidenceTest.lean)
resolve an edited closure on both installed programs, then require
dispatch to refuse it. Its unchanged sibling still returns the original
slice. A proxy or an arrow carrying the same site also fails.

The heap lookup needs neither Eval nor Schedule. Graph placement still
uses the schedule. [RecursiveSource](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/RecursiveSource.lean)
owns the comparison with stock recursive evaluation, including the
proof that substituting the stock dispatcher recovers every outcome.

## 2026-12-17: binding the result of a method call

For `const result = x.toString()`, the [machine proof](../checker/Checker/Machine/Source/Method.lean)
starts with 11 + n statement steps. A getter can use 5 + n steps. Evaluating
the empty argument list and entering the call leave 3 + n for the method.
Stock dispatch reproduces the entire statement result. With source dispatch,
a successful intrinsic read binds the text in the state left by lookup.
The suffix starts in the root region at the original statement budget.

The [test](../checker/Checker/Machine/Source/Test/MethodTest.lean) installs one seven-step
closure as a getter and as a data override. The getter can first finish at
13 statement steps and the override at 15. It also checks the effects of
a returning getter and compares the full state of a throwing getter.

## 2026-12-17: replacing a private row during a source read

[SourceIsolation](../checker/Checker/Source/Isolation.lean) checks the stored
graph, handed objects and evaluated operands before replacing a region.
At positive fuel the intrinsic reads only the method, receiver and
display. The [machine test](../checker/Checker/Source/Test/IsolationTest.lean) replaces
both objects and bindings on each installation. A stale display or
edited closure still stops with the same reason.

An initialized mutable cell admits an earlier write if the read succeeded.
A visible capture pointing into the private row rules out the swap.
[Recursive replay](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/SourceEvidenceReplay.lean) supplies its
own call frame to the same proof. The machine proof covers only the
intrinsic after operand evaluation.

[MachineSourceCalls](../checker/Checker/Machine/Source/Calls.lean) follows direct
calls from a const initializer through single-return helpers. Once a
method lookup and all arguments finish, the saved receiver determines
which source to read. With stock dispatch, the linked units and job
drain give the same result as `Machine.runProgram` at every budget.

The [re-entry test](../checker/Checker/Source/Test/EvidenceReplayTest.lean) runs both
installations with the final display. It calls the helper again after
startup, compares the complete states for both write orders, and swaps
out both private rows. These observations cover the concrete helper.
The proof for arbitrary recursive calls remains separate.

## 2026-12-17: dispatch budgets for checked jobs

[CallbackQueue.drain](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Callback/Queue.lean) and
[ReactionTrace.steps_transfer](../checker/Checker/Graph/Readback/JobPrefix.lean)
use [the same prefix law](../EsmSplit/CoreJS/Job/JobPrefix.lean). Each
successful dispatch costs one unit. A short budget exhausts. The
remaining budget runs from the exact state after the prefix, with the
original per-call fuel.

In [JobPrefixTest](../EsmSplit/CoreJS/Job/Test/JobPrefixTest.lean), two initial
jobs leave a listener pending. Even a recorded callback error waits for
the third dispatch before reporting. An escaping resolver throw in
[MachineJobTest](../EsmSplit/CoreJS/Machine/Test/MachineJobTest.lean) stops the drain
at dispatch two and preserves both enqueues with extra budget. In
[graph readback](../checker/Checker/Graph/Readback/Test/TraceTest.lean), one dispatch
runs the waiting handler and the next reaches a blocked append. The
successful first step alone cannot certify a completed checkpoint.

## 2026-12-17: sharing a live export across machine starts

[SharedPresentation.inspectMachine](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/SharedPresentation.lean)
checks the saved ordered placement at the requested fuel. It transfers
the source checkpoint to the reinstalled program, then reads the live
export from the source's final state. A normal run drains jobs first.
A user throw must leave no pending jobs. The [regression](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Test/PresentationTest.lean)
replaces a sibling with the renamed reader in a queued job or just
before throwing. It also checks rejection of a pending job, an engine
diagnostic and exhaustion.

When a helper reads the verified source during startup,
[inspectPresented](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/SharedPresentation.lean) checks the
ordered scopes and first actions before transferring the call and job
drain. The [test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Test/SharedPresentationTest.lean) reflects the
renamed function after a normal return and after its name becomes the
message of a thrown TypeError. The [recursive proof](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/RecursiveSharedPresentation.lean)
retains its own audit.

## 2026-12-17: reflecting a live export after startup

[SharedPresentation.Client.reflection](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/SharedPresentation.lean)
uses [Evidence.reflect](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/PresentedCall.lean) to read a live
cell, get the name and call the intrinsic on that same function. Its
ordinary calls use the machine. [StartupPresentation](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/StartupPresentation.lean)
retains the recursive startup comparison. At positive fuel both dispatchers
agree on the intrinsic, including a refusal. Zero fuel and ordinary callees
go to the supplied dispatcher with their original budget.

[MachinePresentedCall](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/PresentedCall.lean) enters an
ordinary helper that returns `fn.toString()`. A call with 13 steps gives
five to property lookup and three to method dispatch. Only that dispatch
can use the checked presentation. Disabling it reproduces the whole
machine run at every budget, including the job drain. The
[startup test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Startup/Test/PresentationTest.lean) compares the two
machine states and reads the exports from each installation. It checks
the branch on the renamed text and a later own override. The separate
[CLI fixture](fixtures/cli/admission_function_source) checks that the
intrinsic stops publication and an override keeps its receiver after the move.

[SourcePresentation](../checker/Checker/Source/Presentation.lean) also compares
the entire staged probe state. A successful final presentation therefore
agrees with the independently checked live read at that site. The
[control](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Source/Test/PresentationTest.lean) changes only a sibling.
The live read still returns the verified text and replay refuses the
different state. Replacing the intrinsic or the receiver's code instead
stops both reads before the state comparison.

## 2026-12-17: carrying a reader across declarations

[MachineSourceRead](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/Read.lean) checks the binding,
closure, captured argument, intrinsic and display at initialization. A
successful machine prefix preserves those facts when each declaration
writes only in its own unprotected region. The caller must still resolve
the same binding at the read. The recursive startup checks share these
obligations and keep their separate rules for intervening calls.

The [test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/Test/ReadTest.lean) reads an alias and
allocates an array containing both references. Writing a property through
the alias leaves the captured value and source text unchanged, but fails
the preservation check. Shadowing the reader with the alias also fails.

[MachineSourceCallFrame](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/CallFrame.lean) enters an
ordinary helper with the supplied arguments and checks its single returned
expression in that scope. For any budget, a successful call preserves the
reader's rows and display. The same test returns the reader and the
arguments object in a fresh array. A helper that writes through its
argument returns normally but fails the check, including through a proxy.

[MachineSourcePrefix](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/Prefix.lean) combines
declarations with direct calls to these helpers. Each check uses the
state left by the preceding unit. The [test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/Test/PrefixTest.lean)
passes a newly bound alias and a numeric literal to the same helper.
Both calls finish at 17 statement steps. Redirecting the result cell
into a protected row fails even if the helper preserves the reader.

## 2026-12-17: calling the factory that allocated a reader

[SourceAllocation](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Source/Allocation.lean) follows the
machine call from the linked factory through parameter binding and
allocation of the returned closure. The reader call and the source
read use that same address, in sequence.
[SourceStartupOrigin](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/SourceStartupOrigin.lean) uses this
pair at the reached initializer. The recursive factory and reader
comparisons have a [separate audit](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/RecursiveAllocation.lean).

[MachineSourceFactory](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/Factory.lean) connects that
allocation to the declaration `const reader = make(7)`. At 17 statement
steps the actual call has seven left. The factory must resolve to the
selected hoist. After storing the reader, the machine runs the original
suffix in the root region. This equation also covers a failing suffix.

The [test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Test/AllocationTest.lean) runs both installations.
Two calls to one factory return identical text but capture different
values. Another factory returns different text with the same value.
The test repeats all three calls in one region after startup. Changing
only the captured cell keeps the source check valid and fails the combined
check. Substituting the other factory's verified key changes the direct
source lookup and fails the allocation check.
The proof covers a single-parameter factory that
returns a zero-argument reader of that parameter.

[MachineSourceStartup](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/Startup.lean) follows
the saved reader through intervening declarations and helper calls
to a later `reader.toString()`. The prefix check returns the reached state
and the preservation proof in one pass. At 17 statement steps, lookup
gets 11 and the verified call gets nine. The [test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Source/Test/StartupTest.lean)
copies the resulting text and can throw that copy. Passing an alias
through an identity function keeps the reader. Writing through that alias
directly or inside a helper fails the check even when the reader still
returns the same source.

## 2026-12-17: the first machine tick

[OrderedAliasTest.tinyBounds](../checker/Checker/Ordered/Test/AliasTest.lean) moves
`var x` across `await x`. The active rows agree. At zero ticks both
programs exhaust their budget. At one tick, starting with `await x`
produces a model stop. Starting with `var x` exhausts the budget. From two
ticks on the machine results agree again. Moving the declaration within
the tail leaves the pause first on both sides and transfers every bound.
This is a placement test. A model stop still fails strict startup.

Use [ordered machine evidence](../checker/Checker/Ordered/Execution.lean) at the
requested budget. At one tick check `sameStart` on the full schedules.
If a scope change lacks machine evidence, structural agreement alone
cannot transfer startup. [Admitted source execution](../checker/Checker/Machine/StartupEvidence.lean)
now has its own [dependency check](BUILD.bazel); the
[staged proof](../checker/Checker/Machine/Startup.lean) still needs exact layout,
readback and a transferred checkpoint before the job drain.

At `b02acee4be`, [GraphOpenCall](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/GraphOpenCall.lean) covers
arbitrary dispatch for prefixes and terminal exports. Graph and Main
pass `operations_graph_no_open_call_test` but
[`ExportRead` in Graph](../checker/Checker/Graph.lean) still uses DirectCallSchedule.
Even without that observer, [ordered link equality](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/HoistedFunctionLink.lean)
specializes arbitrary dispatch to `callFn`. Removing one import would
leave the second path intact. The [scan below](#2026-12-17-counting-evaluator-dependencies)
at this commit counts 98 CLI dependents of Eval, 90 of Schedule and 25
of DirectCallSchedule (285, 269 and 168 across all sources).

## 2026-12-17: passing an object to the host

[CallbackHandle.send](../EsmSplit/CoreJS/Callback/CallbackHandle.lean) computes
the slot and state that `toW` returns. A repeated address uses its first
slot. A new address goes at the end. Earlier slots still resolve, even
when two of them name the same object. Conversion only changes the
handle table. A caller that needs a retained closure supplies the heap
lookup separately.

[ExternalCall.machine_one](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/EsmSplit/CoreJS/ExternalCall.lean) starts
the conversation after converting one argument with an undefined
receiver. The [linked call](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/DirectCall.lean) still establishes the
route and remaining budget. The [regression](../EsmSplitTest/CallbackHandleTest.lean)
seeds the table with a duplicate, echoes the original object, throws a
new one and returns the original through the older alias. The
[open-call proof](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/HostDispatch.lean) uses the same
conversion evidence and retains its recursive continuation theorem.

## 2026-12-17: callback delivery at a reached request

[CallbackDelivery](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Callback/Delivery.lean) follows the slot
handed to the host at a [reply cursor](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Reply/Tree.lean).
The first delivery checks the captured cell and retained object again
after the callback reports. The rest of the conversation determines
whether each link initializes its result or propagates a throw.
The checker compares both continuations at the actual host successor,
before and after draining jobs. It certifies only the supplied reply.

The [test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Callback/Test/DeliveryTest.lean) moves and renames a
writer. After a return or a caught exception, the next request must
carry the new value. A rethrow preserves the write and skips that
request. The [recursive interpreter](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/RecursiveCallbackDelivery.lean)
retains a separate audit of the same delivery checks.

## 2026-12-17: looking up a function's source method

[SourceMethod](../checker/Checker/Source/Method.lean) checks an ordinary
`toString` descriptor for any dispatcher.
[SourceCallFrame](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/SourceCallFrame.lean) requires that proof.
[SourceStartupOrigin](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/SourceStartupOrigin.lean) can also
run a getter or proxy lookup and check the complete resulting state.

The [machine test](../checker/Checker/Source/Test/MethodTest.lean) exercises an
inherited getter that reads `this`, one that writes, and one that
writes before throwing. The final call uses the receiver and the
post-lookup heap. A forwarding proxy resolves the intrinsic, but
the source check still refuses the proxy. A data override runs with
the original receiver. These checks cover a zero-argument method call.

## 2026-12-17: implicit conversion of a live function

[MachineCoercion](../checker/Checker/Machine/Coercion.lean) checks the three
property reads for `fn + ""` after both operands have run. Plain
descriptors give the same result for any dispatcher that agrees on the
final intrinsic call. A getter leaves conversion to the caller.
On that path, a successful intrinsic read authenticates the original
receiver in the state the last getter produced.

The [machine test](../checker/Checker/Machine/Test/CoercionTest.lean) runs both the
original and reinstalled graph. A getter redirects the export to a
sibling with the same return value. The addition still reads the first
function's text and retains the write. A throw or a changed intrinsic
also preserves the getter's effects.
[ImplicitSource](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/ImplicitSource.lean) checks agreement with
recursive evaluation separately.

[MachineArgumentSource](../checker/Checker/Machine/ArgumentSource.lean) selects a
binary conversion by the frames below it. The [root expression](tests/runtime/implicit_source_test.mjs)
has no enclosing frames. In a call, each earlier argument leaves one
frame, even if a spread supplied several values. The machine uses the
verified reader for that conversion step and resumes with the saved
callee and remaining budget. The [argument test](tests/bindings/argument_source_test.mjs)
changes the callee binding and receiver before conversion, then checks
the effects of a return or a throw at each stage on both installations.

[MachineReturnArgument](../checker/Checker/Machine/ReturnArgument.lean) follows
a direct call in a single return statement. It selects a conversion at
the root of the return or in the second argument of the returned call.
The [test](tests/bindings/return_argument_test.mjs) reads the same closure twice through
nested returns and checks which effects survive a throw before or after
conversion. Moving the conversion to the first argument leaves the
intrinsic unanswered. The wrapper needs eleven ticks to return the text
and exhausts at ten.

## 2026-12-17: converting a fresh function argument

For `const result = wrap(function () { ... })` with `return fn + ""`,
[MachineFreshSource](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/FreshSource.lean) checks the
linked prefix, argument allocation and wrapper entry. At 21 statement
ticks, 11 remain for dispatch and three for conversion. More fuel
increases both budgets by the same amount.

The [test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Machine/Test/FreshSourceTest.lean) reads a binding
changed by the prefix through the new closure. The stock machine stops
at the host intrinsic. With authenticated source, the declaration
receives the original spelling and the next unit copies it.
[FreshSource](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/FreshSource.lean) checks the recursive expression
separately, using its own prefix and budget.

## 2026-12-17: local closure dispatch

[Machine.call_local](../EsmSplit/CoreJS/Machine/MachineCall.lean) spends one
tick to enter the closure at the actual callee address. It passes the
receiver, arguments and stored environment to the suspending machine.
[Constant initializers](../checker/Checker/Machine/Initializer.lean),
[writers](https://github.com/agentydragon/ducktape/blob/8a9f9d1366/devinfra/js/debundle/checker/Checker/Machine/Writer.lean) and
[RegExp factories](../checker/Checker/Machine/Construction.lean) use that
equation before proving the effects of their own bodies. The same
step covers [installed readers](../checker/Checker/Installed/Reader.lean) and
[retained callbacks](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/EsmSplit/CoreJS/RetainedCallback.lean).

[MachineCallTest](../EsmSplit/CoreJS/Machine/Test/MachineCallTest.lean) saves
`g = f`, replaces `f` and updates a shared cell. The saved function
uses the new cell value, its argument and the call receiver. The
replacement returns zero at seven ticks and exhausts at six. An arrow
keeps its lexical receiver. A proxy carrying the same ordinary code
forwards to the arrow, a class call throws and a deferred body refuses.

## 2026-12-17: separating placement decisions from evaluation

At `8bae6c4c08`, [exact placement](../checker/Checker/JointDecision.lean)
records the original lexical writes or intrinsic capture, the shared
suffix and the link boundary. The [audit](../checker/Checker/LegacyHolds.lean)
derives the evaluator result from that evidence. Keep the two fuel
checks separate: the [capture test](../checker/Checker/Machine/Test/ProjectionTest.lean)
needs four ticks in the evaluator and ten in the machine. Equality at
one machine budget cannot justify equality at the same evaluator budget.

The [suspended alias](../checker/Checker/Machine/Test/ExchangeTest.lean) needs a
different check. A layout can have an exact evaluator proof but only a
script for machine startup. Check the linked prefix and carry the
reached state, including the pending activation, into the suffix.
Equal exhaustion at eight ticks does not justify treating different
prefix scopes as identical.

The [region](../EsmSplit/CoreJS/Footprint/RegionFrame.lean) and
[request](../EsmSplit/CoreJS/Request/Frame.lean) proofs now stand
apart from recursive execution. Seven CLI modules lost both old
dependencies. [Request.EvalFrame](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/Request/EvalFrame.lean)
still needs them, giving a net reduction of six. In particular the
conversation example must import the recursive proof directly.

## 2026-12-17: a pending initializer retains its local cell

In [the installed initializer test](../checker/Checker/Initializer/Test/OutputTest.lean),
a factory binds `live = 42` and an async function reads it after `await 0`.
Throwing `"early"` after the call leaves one fulfillment job and no objects
handed to the host. Follow the handler's saved frames to the cell. Check
its identity and contents in the original program, after extraction and
after erasing the helper row. Without the throw both programs drain the
queue and fulfill the exported promise with 42.

The [terminal observation proof](../EsmSplit/CoreJS/AbruptRegion.lean)
only protects roots visible at that exit. For the machine, include the
queue and its reachable heap before erasing a row. Even identical resumed
values can hide different saved references, as the
[argument test](../EsmSplit/CoreJS/Machine/Test/MachineArgumentReadTest.lean) shows.

## 2026-12-17: retiring CoreJS.Schedule

The last five importers on `d026571459` needed laws about linked rows,
not a second implementation of scheduling. [LinkedStep](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/LinkedStep.lean)
owns the single step and its fuel condition. [LinkedImage](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/LinkedImage.lean)
uses the shared append law and [state images](../EsmSplit/CoreJS/StateImage.lean)
to prove preservation and reordering. The image argument only compares
successful endpoints. [ThrowEquivalent](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/ThrowEquivalent.lean)
still proves the separate throw and stop cases. [RegistrationFrame](https://github.com/agentydragon/ducktape/blob/37aadddd65/devinfra/js/debundle/lean/operations/Operations/RegistrationFrame.lean)
uses preservation to show that a successful prefix resets the region.

Run the [import scan](#2026-12-17-counting-evaluator-dependencies) with
`d026571459` and the removal revision. Schedule went from 252 dependents
to zero across the Lean tree (41 to zero in the CLI). Eval went from
345 to 344 (83 to 82 in the CLI). DirectCallSchedule still had 27
dependents outside the CLI and none inside. The CLI dependency guard
checks both scheduler labels. The [placement checker](../checker/Checker/Schedule.lean)
remains in use, including its evaluator-backed fallbacks.

[DispatchBudgetTest](../checker/Checker/Test/DispatchBudgetTest.lean) illustrates
why replacing the remaining open calls requires more than matching
operands. At 17 ticks, `id(2)` and `id(first + 1)` reach the same second
request and state, but leave seven and three ticks for the call. Only
one finishes. At 64 ticks both finish, yet a handler that reports its
budget can still distinguish them.

## 2026-12-17: counting evaluator dependencies

Compare `2bb1c70425` with `02d3af2b54`. A new direct import can expose a
remaining dependency while the [CLI count](PLAN.md#one-machine-and-one-schedule)
falls. Count test and audit clients too before deleting a scheduler.

| CoreJS module      | Direct importers | All dependents | CLI dependents |
| ------------------ | ---------------: | -------------: | -------------: |
| Eval               |          72 → 10 |      377 → 277 |       145 → 82 |
| Schedule           |            6 → 9 |      289 → 220 |       119 → 42 |
| DirectCallSchedule |            4 → 2 |       148 → 32 |         32 → 0 |

The same scan from `ed924864b5` to `e0da4f3b18` includes new test
and proof modules since the previous comparison:

| CoreJS module      | Direct importers | All dependents | CLI dependents |
| ------------------ | ---------------: | -------------: | -------------: |
| Eval               |          14 → 13 |      360 → 357 |        82 → 81 |
| Schedule           |            0 → 0 |          0 → 0 |          0 → 0 |
| DirectCallSchedule |            1 → 1 |        19 → 17 |          0 → 0 |

From `8a241cde87` to [the replay change](https://github.com/agentydragon/ducktape/pull/26137)
the CLI count for `Eval` fell from 79 to 76. The whole graph still
had 13 direct importers and 356 dependents. After [sharing the abrupt
outcome proof](https://github.com/agentydragon/ducktape/pull/26152)
the CLI count fell to 75 at `e2126bb7d0`. Neither scheduler was
reachable from the CLI.

`OpenCall` is the last direct importer of `DirectCallSchedule`.
Count executions separately. At `d1f0a6faef`, searching only for bare
`runUnits` in `operations/Operations/*Test.lean` found 17 calls. The
four `runUnit` calls in [InitializerCallBodyTest](../EsmSplitTest/InitializerCallBodyTest.lean)
bring that to 21. [Removing two prefix runs](https://github.com/agentydragon/ducktape/pull/26107)
left 19 at `e0da4f3b18`: initializers (4), machine exchange (2),
property reads (4), reached fields (2), record rotation (3), record
scalars (2) and RegExp factory and reader (one each). Count executable
uses in both directories, excluding proof statements such as the fuel
equalities in [RecordPrefixTest](../checker/Checker/Test/RecordPrefixTest.lean).

This count misses indirect calls through certification and source replay.
At `ed924864b5` the [binary inventory](https://app.buildbuddy.io/invocation/5c2d8537-9eb0-47ea-8e4e-6e1cc79678ce)
found a Bazel dependency on `corejs_eval` in both `startup_presentation_runner`
and `operations_core`, but only the machine runner among the sampled
symbols. The positive control `source_evidence_replay_runner` contained
`evalExpr`, `execStmt`, `callFn` and `startup?`. Review the indirect
clients too, including `InteractivePathTest` and `DispatchBudgetTest`.

Run from `devinfra/js/debundle` to reproduce both tables. These four revisions
used the old `lean/` tree and module names.
The scan follows single-line source imports using the module roots in
[their lakefile](https://github.com/agentydragon/ducktape/blob/02d3af2b54/devinfra/js/debundle/lean/lakefile.toml).
It counts each importer once per target
and excludes the target itself. The CLI column intersects that set with
the imports reachable from `Operations.Main`, including Main. Generated
modules and implicit dependencies are outside this scan. Use Bazel
dependency checks and compile the affected callers before retiring a path.

```bash
python3 - 2bb1c70425 02d3af2b54 ed924864b5 e0da4f3b18 <<'PY'
from collections import defaultdict
from subprocess import check_output
from sys import argv

def walk(edges, root):
    seen, todo = set(), [root]
    while todo:
        node = todo.pop()
        if node not in seen:
            seen.add(node)
            todo.extend(edges[node])
    return seen

for rev in argv[1:]:
    imports, users = defaultdict(set), defaultdict(set)
    pattern = r"^((public|private|meta) )*import "
    cmd = ["git", "grep", "-E", pattern, rev, "--", "lean/*.lean"]
    for line in check_output(cmd, text=True).splitlines():
        _, path, statement = line.split(":", 2)
        for prefix in ("lean/", "operations/", "native_js/", "x/es_order/", "x/translation_validation/"):
            path = path.removeprefix(prefix)
        name = path.removesuffix(".lean").replace("/", ".")
        dep = statement.split("import ")[1].split()[0]
        imports[name].add(dep)
        users[dep].add(name)
    cli = walk(imports, "Operations.Main")
    for name in ("Eval", "Schedule", "DirectCallSchedule"):
        target = "EsmSplit.CoreJS." + name
        affected = walk(users, target) - {target}
        print(rev, name, len(users[target]), len(affected), len(affected & cli))
PY
```

## 2026-12-16: machine exchange without Eval

At `ac3d0ce201`, the last dependency from
[MachineExchange](../checker/Checker/Machine/Exchange.lean) to the evaluator
was in RegExp construction. [MachineConstruction](../checker/Checker/Machine/Construction.lean)
now shares the [factory entry and allocation](../EsmSplit/CoreJS/RegExpFactoryRuntime.lean)
and [fresh parameter cell](../EsmSplit/CoreJS/FreshCell.lean) with the
recursive proof. The construction test, both proof audits and
[`operations_machine_schedule_no_eval_test`](https://github.com/agentydragon/ducktape/blob/ac3d0ce201/devinfra/js/debundle/lean/operations/BUILD.bazel)
[passed](https://app.buildbuddy.io/invocation/cc3e31e1-e08c-44e8-a6fe-d6f9b8b46f3d).
That test guards construction, exchange and scheduling. An import walk
also found no path to Eval from [MachineFamily](../checker/Checker/Machine/Family.lean)
or [SuspendedPrefix](https://github.com/agentydragon/ducktape/blob/ac3d0ce201/devinfra/js/debundle/lean/operations/Operations/SuspendedPrefix.lean).
[StartupTransfer](../checker/Checker/Startup/Transfer.lean) still reaches Eval
through GraphTrace → Graph → Schedule.

Removing a transitive import can break a distant test even when the
CLI builds. [StagedAwaitTest](../checker/Checker/Test/StagedAwaitTest.lean) used
`OrderedMachine.observed` through startup transfer. It now imports
the defining module directly. Check both the guard and its downstream
clients when shrinking a proof module's imports.

## 2026-12-16: machine budgets and live reads

At `84b710577f`, [ordered execution](../checker/Checker/Ordered/Execution.lean)
and [machine schedules](../checker/Checker/Machine/Schedule.lean) share
`runUnits_from_two`. Even when the active lists are empty, zero ticks
distinguish an empty schedule from an inert declaration. Only a budget
of one needs `sameStart`. The [retained callback](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/RetainedWitness.lean)
runs at `n + 15`, so that condition is vacuous. The ordered and
exchange tests passed even though this caller still supplied the old
argument. When changing a shared premise, check downstream proof targets
too. The [fix](https://github.com/agentydragon/ducktape/pull/25560)
passed the retained witness test, axiom audit and dependency check.

The [terminal export test](../checker/Checker/Graph/Test/TraceTest.lean) runs the
machine on both the output and a wrong destination. The separate
[graph proof](../checker/Checker/Graph.lean) still uses
[DirectCallSchedule](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/DirectCallSchedule.lean) for
`applyAll_terminalExport` and `ExportRead`. It quantifies over dispatchers
and can observe a write made before a throw. Running a concrete callback
does not replace that claim. The CLI already uses the
[machine for startup](../checker/Checker/Deployment/Startup.lean); this second
schedule is a proof dependency.

## 2026-12-16: sharing placement evidence

At `c00ce59319`, [ordered placement](../checker/Checker/Ordered/Placement.lean)
has its own [dependency check](BUILD.bazel). The check covers that
target only. [Schedule](../checker/Checker/Schedule.lean) still uses
`saved.links.equalRuns` in `MoveProof.holds`. When exchanges are
enabled, a capture mismatch can also take the path from a failed
`checkExactMove` to `checkLinkedSchedules`. Follow both paths when
replacing the evaluator. Matching unit IDs alone cannot justify a
change of scope.

[Prepared exchanges](../checker/Checker/Machine/Schedule.lean) share the
comparison of the linked heaps and the ordered suffix check between
placement and [startup](../checker/Checker/Startup/Transfer.lean). An exchange
after suspension can still need a runtime check. The
[alias test](../checker/Checker/Ordered/Test/MachineTest.lean) checks that four
active rows precede the saved suffix and that the static prefix
refuses. A bare pair has no saved evidence and must prepare its own
schedule. Keep the first two fuel bounds separate from startup at
`n + 8`.

[Prepared schedules](../checker/Checker/Machine/Schedule.lean) and
[direct calls](../checker/Checker/Machine/Sites.lean) use the same
[segment proofs](../checker/Checker/Machine/Segments.lean) without importing
the recursive evaluator. `Schedule.activeBefore` and
`MachineDirectCall.compareCuts` both use the checked suffix for any
incoming state. The [interleaved call test](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Test/InterleavedProgramsTest.lean)
rejects a changed suffix even when a throw skips it. At `84b710577f` the
[exchange checker](../checker/Checker/Machine/Exchange.lean) still imports
the evaluator through `LinkedPivotCheck`.

[One prefix walk](../checker/Checker/Machine/Prefix.lean) can also record the
addresses written so far. Check each read before adding its destination.
In the [self-read test](https://github.com/agentydragon/ducktape/blob/8a9f9d1366/devinfra/js/debundle/checker/Checker/Test/EffectBridgeTest.lean), a live
`seed` on entry lets the ordinary budget check read `seed`. The
lexical check rejects `let seed = seed` as evidence of a prior write.
Neither test replaces the check for a write crossed by the exchange.

[Throw readback](../checker/Checker/Graph/Readback/Trace.lean) now uses
[`checkpointRun_retained`](../checker/Checker/TraceObservation.lean) to relate
the actual exit, queue and contents of a retained cell or object across
budgets. [Two suspended calls](../checker/Checker/Test/PendingCalleeTest.lean) can
share a method and queue but save different receivers. Changing only
the saved receiver restores the visible frame match. These observations
constrain placement proofs; the [CLI](Cli/Main.lean) still
requires all outcomes and normal startup. The retained writer in
[HostExchangeWriter](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Host/ExchangeWriter.lean) remains a
test client.

## 2026-12-16: machine placement

At `351942ab35`, [reference execution](https://github.com/agentydragon/ducktape/pull/25481)
and plan construction both have build checks excluding the recursive
evaluator. [Main](Cli/Main.lean) still reaches it through Graph
and [Schedule](../checker/Checker/Schedule.lean). Start with these imports:

- LinkedPivotCheck → EvalFrame → Eval
- ExactProjectedSwap → CaughtAllocation → EvalFuel
- HoistedFunctionLink → LinkedBehavior → Scope

The [staged startup test client](../checker/Checker/Machine/Startup.lean) now
passes the accepted schedule and host admission to the same
[`transferUnits`](../checker/Checker/Startup/Transfer.lean) as production. It no
longer runs a separate exchange check or counts the exchanges again.
[After a suspension](../checker/Checker/Ordered/Test/MachineTest.lean), the static
prefix check at `n = 248` refuses the async call. Using the saved script
at the reached state succeeds at the corresponding startup budget
`n + 8 = 256`. Inspect the saved proof: this case needs `.script`.

[Initializer placement](../checker/Checker/Test/MoveTest.lean) now checks for
`.machine` at all bounds for initialized lexical aliases, empty objects
and literal arrays. Empty allocations exhaust at five ticks and finish
at six. A two-element array takes fourteen, not thirteen. The checker
rejects a missing destination cell. Literal allocation does not invoke
the iterator; a spread still needs the native iterator check.

Two regressions constrain what can replace evaluator equality:

- [The retained writer](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Host/Test/ExchangeTest.lean) sees a flag
  before initialization on one side and after initialization on the
  other. A common call state correctly fails. From one primitive reply,
  [`AtRequest.thrown`](https://github.com/agentydragon/ducktape/blob/2eec07329621d64215f00bb2a3b530847822c945/devinfra/js/debundle/checker/Checker/Host/ExchangeWriter.lean) derives a
  machine throw at each separately reached call. The retained writer
  updates both names of one exported cell; an equal-valued twin fails.
  For a primitive return, `WriterWindow.joined` checks both remaining
  schedules and proves the same pre-drain state. A suspended observer
  reads the result after both writes on return and stays queued on throw.
  [Isolation](../checker/Checker/Host/Isolation.lean) checks the exports, queued
  roots, heap and call operands at the machine cut. The separate open
  exchange still uses the recursive evaluator to realize replies.
  Neither result establishes equivalence for arbitrary clients.
- In [`read(await 0)`](../checker/Checker/Test/PendingCalleeTest.lean), the saved
  function can still read a private cell after its binding is replaced.
  Moving a write leaves the same queued jobs at the module throw. A
  separate diagnostic drain observes 1 versus 2 with late replacement,
  and 9 on both sides with early replacement. The throwing run itself
  does not drain the queue.

## 2026-12-16: placement and callback handoff

[Exact exchanges](https://github.com/agentydragon/ducktape/pull/25460)
now carry a machine proof when the prefix check succeeds for scalar
initializers or a closed spread with native iteration. The first two
budgets matter: filtering out inactive statements can hide the difference
between an empty schedule and an exhausted one. The ordered case also
checks captured cells. The [placement controls](../checker/Checker/Test/MoveTest.lean)
reject a different cell with the same value.

[Startup transfer](../checker/Checker/Startup/Transfer.lean) can use the saved proof
before jobs. The published baseline still uses the recursive evaluator.
Follow `exchangePlan` in [Schedule](../checker/Checker/Schedule.lean) to distinguish
a saved proof from a script. A passing startup test alone cannot tell
which path ran.

[Display writers](https://github.com/agentydragon/ducktape/pull/25461)
now share machine dispatch. The dependency guard covers the CLI, display,
selector and shared presentation targets. It excludes the evaluator's
retained callback adapter; startup presentation still uses `callFn`.

[Nine checks](https://app.buildbuddy.io/invocation/007eca60-6507-4a6c-9f65-53c6d7127223)
passed together at `775c7356a6`, including initializer effects, registration
readback, display moves and the installed reader.

[Structural splitting](https://github.com/agentydragon/ducktape/pull/25464)
now imports just syntax and the plan. A build check excludes Eval and
EvalFuel from plan placement and output construction. The older import
path below still matters for the split proofs.

## 2026-12-16: machine checkpoint

At `5a24bd8ef5`, [scheduling](https://github.com/agentydragon/ducktape/pull/25424)
covers the two smallest bounds explicitly. A saved ordered proof can still
have a cutoff. The [startup transfer](../checker/Checker/Startup/Transfer.lean)
uses it at `n + 8`; this does not justify assigning an all-bounds guarantee
to every layout. [Schedule reports](https://github.com/agentydragon/ducktape/pull/25434)
need only the linker and structural facts. Placement still imports Eval.

[Deployment startup](https://github.com/agentydragon/ducktape/pull/25431)
now retains the machine result before the job drain. `checkStartupAt`
uses the same admitted world and fuel, and `MachineCheckpoint.transfer`
extends the result through the queue. The proof still uses exact equality
at this checkpoint. It does not cover arbitrary later client calls.

To check the remaining work, follow imports from [Main](Cli/Main.lean):

- Graph → Schedule → LinkedPivotCheck → EvalFrame. Keep the strict spread
  control while replacing the pivot. A proof about startup alone cannot
  discharge the current placement equality.
- Reference → PrefixProjection → RecordOrigin → EvalLiteralValue, and
  PrefixProjection → ClassParents → Scope. A read that leaves the state
  unchanged can still exhaust the machine budget. Prove the cost in
  machine steps rather than translating a recursive depth.
- ConstructedOutput → PlanPlacement → Split → EvalFuel. Split combines
  structural linking and proofs about running the old evaluator. Follow
  both consumers before removing either set of lemmas.

[Function entry](https://github.com/agentydragon/ducktape/pull/25430) now
shares simple parameter allocation between RegExpFactory and MachineWriter.
[Calls and construction](https://github.com/agentydragon/ducktape/pull/25433)
save the callee before evaluating arguments. Replacing Array in the argument
can preserve the length while changing the kind of object; the test checks
both. [Cycle controls](https://github.com/agentydragon/ducktape/pull/25438)
also check a positive and a negative order with only the mediator exported.

The [clock port](https://github.com/agentydragon/ducktape/pull/24754) is
separate from this checkpoint. [Both audits and the controls](https://app.buildbuddy.io/invocation/c9228d6e-c351-45b6-b810-911d7a3efaef)
pass on the machine, including the second sample, exhaustion and a missing
binding.

## 2026-12-16: CLI corpus

The old Rust runner had 188 expectations in 168 directories. We grouped
the behaviors by the obligation they exercise. The counts below describe
the inputs to the migration, not a count of passing Lean tests.

- Admission and callbacks (12 directories): parse, host assumptions,
  deferred imports and callback timing. Realizability (25): module cycles,
  temporal dead zones, catchalls and suspension. Initialization, collections
  and purity (21): eager effects, iteration, accessors and proxy traps.
- Emission (110): share sources across syntax, binding, member, scope,
  loader and emission tests. Reuse existing controls for comment parsing,
  repeated selectors, module URLs and exchange checks. Drop inferred
  display spellings, layout-only snapshots and cases that ask for no split.
  Replacing a worker's string argument with a URL object changes observable
  behavior; that old expectation is unsafe.

[The runner](cli_fixture.mjs) drives the production CLI from hand-authored
files. The loader, parser, model and census tests reuse inputs. Removed the
old corpus and its manifest. [Eight targets passed before interruption](https://app.buildbuddy.io/invocation/218b0920-0b9e-485e-a3d3-03247540697c);
[the other eleven passed here](https://app.buildbuddy.io/invocation/46ca806a-9016-4ce0-89c6-c3e1b5c3e141).

A rejection can hide the wrong failure. Use the ordered layout first to
show that the [proxy initializer](tests/corpus/corpus_proxy_test.mjs) runs. Grouping
the first and third owners then changes computed key order. Grouping fresh
independent targets still needs a proof of disjoint allocation. Likewise,
[try initialization](tests/corpus/corpus_bindings_test.mjs) stops on opaque code even
with one owner. Keep the refusal and exercise live shared reads and writes
with a direct declaration. In [emission](tests/corpus/corpus_emission_test.mjs), moving
a reader while leaving its private provider inline would add a public
export. Moving the provider to a separate module preserves the public alias.
Consumer calls check these examples independently of the startup guarantee.

## 2026-12-16: integration checkpoint

**Landed on `devel` at `058a974d6e`.** Layout saves ordered machine
evidence for startup and staged readback. The CLI excludes the legacy
host dispatcher. Placement still depends on the recursive evaluator.
[One machine and one schedule](PLAN.md#one-machine-and-one-schedule)
lists the remaining obligations and deletion checks.

**Historical integration audit pending.** From merge base `f509021260` to
the [old integration tip](https://github.com/agentydragon-agent/ducktape/commit/759e40eab40165de4ac2f751fb45d57524aff5d0)
there are 45 commits touching 420 files. `devel` advanced 236 commits
from that base. Some work landed separately, so commit counts cannot
measure outstanding functionality. Review the range by capability,
starting with small budgets, exchanged placement and the weaker pivot
proofs. For each group record the replacement on `devel` and its production
caller and control, a reason to discard it, or a missing obligation in the
[inventory](PROOF_INVENTORY.md). Port only the missing pieces.

**CLI fixtures in progress, based on `0c1ca04673`.** The old expectations
include 143 acceptances and 45 refusals. Some share a source. Preserve
those contrasts in the [migration](PLAN.md#cli-corpus-migration).
[Selector and alias controls](https://app.buildbuddy.io/invocation/211d057b-ee10-4416-947f-2ef419730f3a)
passed. The same run caught a realizability failure. After making the
cycle's imports explicit, [realizability and admission](https://app.buildbuddy.io/invocation/d1640b92-59e8-4a45-804b-557dae1ce766)
passed. The [initialization run](https://app.buildbuddy.io/invocation/33b945f1-4340-424f-9ca7-4ebf144f1750)
showed why a test must check the intended refusal: the original order
stopped at `Proxy`, while the changed order failed the exchange check.
Retest that distinction. Bindings, syntax, remaining emission cases
and the combined run with existing consumers are still pending.

**Clock proof.** On rebasing [#24754](https://github.com/agentydragon/ducktape/pull/24754),
the [replay audit passed](https://app.buildbuddy.io/invocation/93e6421b-df88-48bb-81a5-5ecd8bc11550)
but `WindowClock.Eval` failed to compile: `rfl` no longer reduces the
old evaluator call to the exhaustion result. Check that result at the
machine boundary before rerunning both audits and the controls.

## 2026-12-16: retain the ordered machine decision

[Layout](../checker/Checker/Schedule.lean) already has the two active schedules.
Use them to check changed scopes once. [Startup](../checker/Checker/Startup/Transfer.lean)
consumes that result at the actual world and display, including the
deployment path after installation and syntax equality. A saved refusal
cannot fall through to an exchange. Independent decoding of emitted files
remains necessary: the first proof concerns the intended program.

The [alias test](../checker/Checker/Ordered/Test/AliasTest.lean) uses the saved proof
across different scopes. Redirecting a retained closure to a cell with
the same initial value still fails. The small-budget case demonstrates
why this machine proof cannot replace the all-bounds guarantee yet:
at one tick an inert row can hide a top-level pause. Compare the first
transition on the original schedules before filtering.

## 2026-12-16: every machine activation can pause

The [shared bridge](https://github.com/agentydragon/ducktape/pull/25355)
is gone. The [ordered startup test](https://github.com/agentydragon/ducktape/pull/25354)
checks the frames saved at the first await. The machine now always
resumes through promise handlers and drains queued work after normal
module evaluation. An abrupt exit can leave jobs pending.

The scope proof needs to know what can finish an activation. Inspect
the control and stack directly: only a return or throw on an empty stack
can finish. Running a second machine to recover that fact had pulled
an unused semantics into composition and fuel proofs. Removing this
switch leaves a separate obligation: migrate the layout proof off Eval.

[Seven authored library workflows](https://app.buildbuddy.io/invocation/c2f95eb6-7455-420e-8a5c-6f006a935466)
passed on the first migration commit `d6aaffe584`. They did not catch a
[refusal on a nested read](https://app.buildbuddy.io/invocation/684a9eb3-9906-47c2-9369-2bdd347d1ea8):
moving `catalog.ui.button.size` across an independent literal needed a
recursive path proof that the checker used only for one property.
[Route nested reads to that proof](https://github.com/agentydragon/ducktape/pull/25368).
Keep the controls for a replaced root, an intermediate getter and an
inherited property in the small linked tests.

## 2026-12-16: startup uses machine schedules exclusively

[Startup transfer](https://github.com/agentydragon/ducktape/pull/25349)
requires ordered or exchanged evidence before the job drain. Neither
readback nor deployment can recover a missing rule by running both
schedules through a shared fragment. `checkMachineTransfer` applies
`MachineCheckpoint.transfer` to the pre-drain equality. A strict
publication still needs a normal reference run and an all-outcomes
layout proof. The latter still depends on the recursive evaluator.

[38 focused checks](https://app.buildbuddy.io/invocation/6ae13a42-31aa-4fb5-90fe-17120fdf9ff1)
passed. [Six library workflows](https://app.buildbuddy.io/invocation/ca228c7c-8440-4a5a-81ba-533e36664518)
and [Zod](https://app.buildbuddy.io/invocation/775af047-7f16-48aa-877e-bc7b137a66ce)
passed on the pushed commit `0525e32781`. These runs check existing
specs. They do not measure how much of a bundle remains in a catchall.

## 2026-12-16: carry the startup contract into reached reads

The [six minified splits](https://app.buildbuddy.io/invocation/c8d413cf-c2aa-4d79-86e4-af7dbc532786)
passed with the shared fallback disabled on the reached-state change.
[Smaller examples](https://app.buildbuddy.io/invocation/1af9636e-c2ca-4106-8e1b-f3d96d6d90ae)
still needed it. Startup discarded the host evidence before calling
`MachineExchange.checkSchedule?`. A read of `Object.defineProperty`
could therefore fail to cross an independent declaration, even under
the ECMAScript contract.

`beforeTransfer` now passes the admitted world through to the scheduled
exchange. [The focused test](https://app.buildbuddy.io/invocation/329733fc-08c1-4e91-909e-a00f66c71a1c)
fails if startup takes the fallback. It also checks that the read cannot
cross without evidence or with insufficient fuel. Keep the library
workflows as end-to-end checks: they cannot identify which proof a
particular initializer needs.

## 2026-12-16 — binary expressions on the suspending machine

For [E2](PROOF_INVENTORY.md#expressions-and-references), `MachineProjection.directBinary?`
certifies a successful operation independent of the call implementation.
`Reads.binary` evaluates the operands left to right and adds three transitions
to their costs. `MachineExchange.Scalar.check?` still requires literal arithmetic.
`MachineWriter.stable?` excludes reads of the binding being written.
`MachineProjection.project` requires agreement on both operands' cells and the heap.

[The machine test](../checker/Checker/Machine/Test/ProjectionTest.lean) checks the fuel
boundary for `2 * spacing` with `spacing = 3`. In the [Node control](tests/scheduling/initializer_effects_test.mjs),
`valueOf` returns 3 and increments a counter. Moving the multiplication
changes the saved counter even though both products are 6. CoreJS still
stops on object multiplication.

## 2026-12-16: removing exchange replay

The [baseline](https://app.buildbuddy.io/invocation/8df9f0ac-760a-4793-b9ef-502916874b60)
passed 142 targets: 130 JavaScript test targets, six minified splits
and six Lean tests and proof audits. [Refusing exchange replay](https://app.buildbuddy.io/invocation/ceebe07b-31e2-480e-ba71-15a995ff8984)
on the same tree left 14 failing cases in eight targets. All six splits
still passed. Keep a control that actually changes the order.

The [development build without the bridge to shared execution](https://app.buildbuddy.io/invocation/ad6b5d4d-a4a7-411d-bf98-867658d79332)
passed 52 of 54 focused targets. Two failures illustrate different risks:

- Moving a literal ahead of a call that appends to a log needs a proof
  about the call's binding and parameter allocation. [The focused fix](https://app.buildbuddy.io/invocation/477ca754-3494-4d39-b995-7e97a5abac0e)
  lets a Window preview check its deployment while strict startup still
  rejects the weaker placement.
- A direct machine constructor proof imported the evaluator's swap
  checker through a factory lemma. Only the dependency test caught it.
  Put shared runtime facts below both callers and audit the import closure.

The [bridge deletion](https://app.buildbuddy.io/invocation/7751218d-a646-4740-9996-fdbbcccc8416)
passed 28 uncached checks on a separate branch. This removes the old
simulation proofs. Placement still depends on the recursive evaluator.

## 2026-12-16: six ordered splits

[The integration run](https://app.buildbuddy.io/invocation/01e12012-4f01-4fe7-a234-540307730bba)
passed all 58 targets, including minified Acorn, SemVer, D3 Shape,
D3 Array, Marked and YAML with their existing specs. On this development
branch, an ordered layout without a machine scope proof fails startup.
An exchange can still use the shared fragment. All six final layouts
preserved executable order.

The [CLI report](https://app.buildbuddy.io/invocation/4c3a70bf-3f8c-472e-ab71-21a0702d05d6)
retains two different facts for a certified ordered layout:

- For every world and display, the pre-drain checkpoints agree at each
  bound of at least two. This includes pending jobs and saved frames.
- The original and candidate both finish normally after the drain in
  the admitted startup world. Equal stops alone cannot prove this.

The [loop controls](https://app.buildbuddy.io/invocation/bb9dccb4-0c53-4dd9-91ea-b9032481361b)
exercise the same continuation argument for expressions and statements.
The proof follows an iteration at smaller remaining bounds. A capture
test distinguishes per-iteration lexical cells from a shared var cell.

The [earlier exchange probe](https://app.buildbuddy.io/invocation/3d9f8fbd-efd2-44a6-b160-d415ab94eac6)
tested adjacent positions at their requested prefixes, including positions
after an earlier miss. Of 90 missed crossings, 38 involved local allocation
and 15 independent scalar computations. These count occurrences, not unique
programs. A successful swap can still leave an unsupported suffix.
Re-run the CLI with both fallbacks disabled before deleting the bridge.

## 2026-12-16: ordered and exchanged controls

A [development build with replay disabled](https://app.buildbuddy.io/invocation/4de80e67-8e1a-47e9-8525-f4727a19baa3)
transferred 782 of 797 active units across changed scopes. SemVer, D3
Shape, D3 Array and Marked passed. The remaining misses were Acorn's
loop and YAML's catch and 13 object methods. A [separate method proof](https://app.buildbuddy.io/invocation/0a137324-2a0a-45b0-ad3c-876f8392a075)
left only the catch in YAML. These runs measure coverage of the machine
rule. The layout still carries a recursive evaluator guarantee.

The six workflows all keep active order. The smaller CLI cases exercise
more of the checker:

- [Disabling both replays](https://app.buildbuddy.io/invocation/8ac44550-f0b6-475a-adca-a72dd8eeae17)
  passed 73 of 120 CLI targets.
- [Disabling only ordered replay](https://app.buildbuddy.io/invocation/619ac634-4bb4-4880-ba13-32415365caf5)
  passed 87 CLI targets and four splits. Statement conditionals appeared
  in 22 of the 33 CLI failures. Multiple gaps can occur in one target.
- [Restoring replay](https://app.buildbuddy.io/invocation/b1c9ded1-6c55-4787-830f-c448ea05b3a0)
  recovered all 35 failures from the second run.

For a loop, relate continuations at smaller bounds: each return to the
test consumes a machine transition. Requiring agreement at every bound
before entering the body would assume the loop theorem we need to prove.
For exchanges, check the order of reads and writes separately from the
scope proof. Keep the library selectors unchanged in both experiments.

## 2026-12-16: ordered transfer without replay

[SemVer](https://app.buildbuddy.io/invocation/604f83d8-23f7-4ba8-ac1b-9b39b72c06aa)
passed with the shared fallback replaced by a refusal in a scratch build
with the call and assignment rules. This tests the final layout on one
pin. It does not remove the recursive placement guarantee.

In a [second scratch run](https://app.buildbuddy.io/invocation/238e8a4e-96f0-44b5-a851-cba1ddaf178b)
with method calls and branching, D3 Shape passed. Disabling replay
exposed three remaining units in D3 Array (one class and two derived
classes), 13 in Acorn (including `new RegExp`), 54 in yaml and 78 in
Marked. These counts identify enclosing statements, not necessarily
the unsupported subexpressions. Zod, outside the six-package baseline,
had 90. The scratch run failed where the diagnostic replaced replay.

Two small controls explain what the machine proof needs:

- [Staged await](../checker/Checker/Test/StagedAwaitTest.lean): both `40` and `39 + 1`
  transfer across the scope change. The live cell starts undefined. The
  queued continuation writes 42 and fulfills the promise with 42. Equality
  of startup values before the drain would miss a wrong continuation.
- [One tick](../checker/Checker/Ordered/Test/AliasTest.lean): putting an inert declaration
  before an unsupported pause delays the stop. [Ordered evidence](https://github.com/agentydragon/ducktape/pull/25246)
  preserves the exact non-fuel result in every world and display. The
  first tick can still differ. Matching stops never supplies the normal
  completion required by the CLI.

## 2026-12-16: scope transfer across the library splits

All six [instrumented splits](https://app.buildbuddy.io/invocation/ff276bd4-2ce0-4c1a-8a41-341efb782ad5)
passed strict startup with ordered active units. All six used the shared
fragment. The counters scanned every active unit in each final accepted
layout on `fcbac0af34` plus the proposed machine prefix transfer. This
baseline uses the 44-file YAML spec. All 797 environments differed.
The last column counts units outside the direct scope proof.

| Input    | Active | Unsupported |
| -------- | -----: | ----------: |
| Acorn    |    401 |         338 |
| SemVer   |     58 |          49 |
| D3 Array |     14 |          10 |
| D3 Shape |     63 |          49 |
| Marked   |    121 |         103 |
| yaml     |    140 |         100 |

Try SemVer first: 48 direct calls and one nested property read. Across
these splits 352 of the 649 gaps are property assignments. Count by
outer syntax only to prioritize work. A proof for the outer expression
can still require proofs for its children. A getter can have effects in
both layouts. Agreeing on the receiver, key and continuation can justify
running it under either scope, but says nothing about moving it across
another effect.

## 2026-12-16: which checks should share work?

The [ordinary selector path](../checker/Checker/Selector/Readback.lean) first tries
the derived import lists. For a batch with inferred imports it can retry
in source order. Both proposals go through the same decision. Explicit
lists remain authoritative. Preserve that separation between proposing
a layout and proving the one we accept.

On an ordered graph, [checkExactMove](../checker/Checker/Schedule.lean) has
already checked the links and captures. Instrumenting the CLI at
`96ef7aa950` with the 44-file YAML selectors counted seven links: the
original, two candidate proposals and four startup links. Startup linked
the pair once for execution and again to rediscover its schedule. The
ordered witness lives in Prop and cannot supply executable heap data.
Keep both actual probe links with the decision, then specialize them to
the final world and display. Retaining the last candidate costs memory.
These are call counts, not timings.

After [retaining the links](https://github.com/agentydragon/ducktape/pull/25225),
the same YAML workload took three links: one original and two proposals.
The ordered and exchanged two-declaration controls each took two links.
None ran the layout checker again at startup. The instrumented and
uninstrumented binaries agreed byte for byte on reports and emitted files.
For an exchange, keep the proposed adjacent indices through projection,
diagnostics and machine replay. Each replay still proves its steps and
checks the final target. An empty script, an invalid index and a swap
followed by its inverse all fail to prove a required single swap.

The YAML layout also needed the shared-fragment fallback. A structural
capture proof alone does not justify execution under changed scopes
across a suspension. The fallback runs both schedules on the restricted
machine. Its proof uses the old evaluator; the CLI does not run the old
interpreter a second time. Port the missing machine rules before deleting
the bridge. See [one machine and one schedule](PLAN.md#one-machine-and-one-schedule).

In contrast, [physical readback](Cli/Main.lean) has a different
input. The staged imports, binding spellings and bodies may disagree
with the plan. Keep the check on those files even when the layout proof
is reused. Check that a captured reference still resolves to the intended
cell after a rename, including when the wrong cell has the same value.

## 2026-12-16: distinguish iterator receivers from results

With `Object.prototype[Symbol.iterator] = [].values`, spreading `1`
succeeds and produces an empty array. [Array.prototype.values](https://tc39.es/ecma262/#sec-array.prototype.values)
applies `ToObject` to its receiver. The evaluator used to require an
object as it does for the iterator result. This invented a catchable
TypeError and [certified a normal exit](https://app.buildbuddy.io/invocation/c3bd16eb-cb56-4b50-ab7d-0354d43acb29)
when the real program threw after a successful spread.
[Saved calls and implicit iteration](https://github.com/agentydragon/ducktape/pull/25206)
now share the receiver check. Unmodeled boxing stops certification.

Before skipping a method call, check its live identity. Array iteration,
string snapshots and `super(...arguments)` share
[`checkOwnDataMethod`](../EsmSplit/CoreJS/Runtime/Object/Properties.lean).
The [frame proof](../EsmSplit/CoreJS/Request/Property.lean) applies to
any reachable prototype, property key and expected method. The
[forwarding control](https://app.buildbuddy.io/invocation/54652328-6a04-4017-bc87-b7cf10497297)
passes 42 to the base constructor. When a replacement `next` throws,
the shortcut must stop before forwarding the arguments.

## 2026-12-16: consuming an iterable without callbacks

The [yaml trial](https://app.buildbuddy.io/invocation/f6c8c8bd-658c-45ea-a250-188ae91c2af4)
stopped at a string passed to the [Set constructor](https://tc39.es/ecma262/#sec-set-iterable).
The [reduced case](https://app.buildbuddy.io/invocation/1a431e1b-326c-4e46-aa84-c67c1eeb0f1e)
was `new Set("aab")`. The array path already accepted a dense array
of the same elements.

After checking the adder, [readStringIterator](../EsmSplit/CoreJS/Runtime/ECMAScript/String/Iterator.lean)
checks the live iterator method and the cached `next` method. It can
then take a snapshot by code point: native Set insertion of strings
runs no callbacks between steps. [Differential tests](https://app.buildbuddy.io/invocation/edd28452-dcbe-44ee-a61c-f5698bab5851)
cover lone surrogates, astral characters and method replacement. Recheck
the exit path before applying this shortcut elsewhere. For example,
Map rejects a string entry and must perform
[IteratorClose](https://tc39.es/ecma262/#sec-iteratorclose), which can
call user code.

## 2026-12-16: private names across modules

The [Zod selectors](../integration/library_splits/zod/MULTIFILE_LAYOUT.md)
keep the public `parse.validateAsync` spelling and name the private
schema helper `validateStandardAsync`. Both files originally used
`validateAsync`. Separate [Module Environment Records](https://tc39.es/ecma262/#sec-module-environment-records)
allow this. Importing both into one scope requires distinct local names.

In a [small reproduction](https://app.buildbuddy.io/invocation/93db6c4a-dcb6-4449-a4b1-fbec38f5e3d2),
two private functions in separate outputs still failed the duplicate
name check. Distinct aliases or disabling renames preserved the result.
The printer and reader share one table per input chunk.
[`Renames.Separated.restore_display`](../checker/Checker/Rename.lean) uses
injectivity to recover the original binding from a printed identifier.
Dropping the duplicate check would lose that inverse.

For private names, index the inverse by the final owner and check all
uses there, including nested scopes. Keep the existing capture and
opaque-code checks. For cross-module references, check both ends of
each generated import, preserve public keys and account for observable
function names. Test a nested parameter that would capture a renamed
reference even though the module's own declarations are distinct.

## 2026-12-15: follow the imports from the entry

- **Read the whole refusal.** Matching `var local;` on the minified
  Zod entry [found five bindings](https://app.buildbuddy.io/invocation/89c3ce67-221a-4d9d-af5c-b39522895c7d).
  The test used to print only the first rejection reason. The
  [shared runner](../integration/library_splits/operations_ladder/replay.mjs)
  prints the CLI's `selectorFailure` rows. Check the other selectors
  before retrying. Anchor a temporary on the initializer that uses it.
- **Which imports matter?** On the 34-function Zod layout, removing
  only `chunk_imports` [preserved startup and the consumer](https://app.buildbuddy.io/invocation/83ec4030-c5b1-4ea6-bf18-35a2a2cd6727).
  [Keeping only import_order](https://app.buildbuddy.io/invocation/9af0321b-177a-4754-94b3-deb0bdd17d9d)
  put the body before the registrations. [Inferring external's imports](https://app.buildbuddy.io/invocation/5cffcbab-0db9-49e8-83ba-258f5ea31cbd)
  put its registration before the root's. Recheck both orders as
  initializers move out of the body.
- **Zod.** A selector based on the last getter matched two namespaces.
  Use the root's `z: () => external` relationship to bind both receivers.
  Selecting the calls by receiver then recovers the two registrations.
  The [emitted graph](https://app.buildbuddy.io/invocation/a3623ce9-f473-4617-9d51-3aaa8f62da46)
  enters through `body`, then visits `v4/classic/external`, whose side-effect
  import lets `index` finish first. The getters read their targets later.
  [Certified startup and the consumer](https://app.buildbuddy.io/invocation/ed851ce0-32bb-4677-ac33-58c7cbe95ac2)
  passed on the complete minified entry. The catchall gives no evidence
  of where the remaining implementations belong.
- **Two order constraints.** Grouping the early registrations in one
  module put the error setup [before registration](https://app.buildbuddy.io/invocation/2f0c8adb-aa17-41c9-822a-ac3134b8dddf).
  Changing the imports put it [after later initializers](https://app.buildbuddy.io/invocation/34fe8f96-c0b8-4ec9-9188-97a8a4a1129c).
  Visit the error module from the body and have it request its
  prerequisites. Check the order in which modules finish. Keep
  `defineLazyInternal` with the mutable cells it writes: an imported
  binding is read-only even when the exporter can assign it.
- **Lodash.** The [reduced call](https://app.buildbuddy.io/invocation/0718bb2d-8a1f-4513-8a5a-71735ddf826f)
  is `Function.prototype.toString.call(Object.prototype.hasOwnProperty)`.
  The receiver is a built-in. [Function.prototype.toString](https://tc39.es/ecma262/#sec-function.prototype.tostring)
  leaves the native text implementation-defined. Evidence tying a user
  closure to its source range cannot supply this observation. Keep
  native text tied to the selected deployment and receiver identity.

## 2026-12-15: which proof does the CLI use?

- [ReportSink.check](Cli/Main.lean) passes the normal reference
  certificate and the final layout's `all-outcomes` proof into
  [checkStartup](../checker/Checker/Startup/Transfer.lean). The transfer compares
  machine results before the job drain, then carries that equality
  through the queued work. The schedule alone does not imply completion.
- For reordered units, `transferUnits` first tries a prefix proof via
  [SuspendExchange.checkPrefix](../checker/Checker/SuspendExchange.lean).
  Failing that, `reachedFrom` calls
  [MachineExchange.checkSchedule?](https://github.com/agentydragon/ducktape/blob/8a9f9d1366/devinfra/js/debundle/checker/Checker/Machine/Exchange.lean).
  It checks each conditional exchange in the state reached by the
  current prefix and composes the results. The CLI infers the effects;
  [explicit summary rows](https://github.com/agentydragon/ducktape/blob/8a9f9d1366/devinfra/js/debundle/checker/Checker/Test/EffectBridgeTest.lean) exercise a
  separate test interface. If both schedule routes fail, `beforeTransfer`
  requires both runs to stay in the shared synchronous fragment.
- **Test the claim the proof needs.** In the
  [array test](tests/scheduling/machine_exchange_test.mjs), a suspended reader resumes to
  42 after an independent exchange. Changing `[seed]` to `[a]` reads the
  crossed binding and blocks the exchange. For a
  [retained reader](https://app.buildbuddy.io/invocation/8f831ff8-673f-40bc-8d02-c821f3f835e0),
  redirecting the capture can leave the result at 42. Check the linked
  cell and call the reader after a write.
- **Check compatible assumptions at composition.** A
  [negative presence claim](https://github.com/agentydragon/ducktape/pull/25166)
  could coexist with a callable method in the initial world. The shared
  check rejects a recorded value other than `undefined` for an absent
  property. Neither an unanswered read nor `undefined` proves absence.

## 2026-12-15: find the shared operation

- A [Math replacement](https://github.com/agentydragon/ducktape/pull/25153)
  exercises the point at which a call captures its callee. The same
  [CLI controls](https://app.buildbuddy.io/invocation/9a9a261c-a363-4657-b8df-459304d430ea)
  apply to direct calls, methods and constructors. The evaluator's
  [writable global laws](../EsmSplit/CoreJS/WritableGlobal.lean) need a
  data descriptor and a saved cell. Only initial realm facts need the
  built-in catalog. These are evaluator lemmas; the CLI runs the machine.
- Reentry can separate a decision from its application. In a
  [Reflect.set comparison](https://app.buildbuddy.io/invocation/0fc0b4b3-98a5-4de5-9516-39380ca9bb2d),
  a getter for the Proxy's `defineProperty` trap deleted an existing
  property. [OrdinarySetWithOwnDescriptor](https://tc39.es/ecma262/#sec-ordinarysetwithowndescriptor)
  had already chosen a value-only descriptor. Repeating that decision
  after the deletion made the recreated property writable. A second
  write succeeded in CoreJS and failed in Node. Preserve the descriptor
  across the getter, then validate it against the current target.

## 2026-12-15: check the origin of the claim

- **Placement can be wrong even when the consumer succeeds.** In a
  [strict CLI probe](https://app.buildbuddy.io/invocation/5c606e0c-2e28-4de4-9d21-b686c17ef09f),
  `const a=5; const b=9,c=()=>a; export const result=b+c(5);` returned
  14 on both sides. An anonymous statement selector matched the reference
  to `a` in the packed declaration. It silently selected `b`, the first
  unit, even though a different owner claimed `c`. Coverage and readback
  preserved that wrong selection. Check the final matched source node
  before projecting its ordinal. Even a wildcard can match a declaration.
  Use binding selectors for declarators. Preserve a whole control statement
  with a nested `var` as a possible [anonymous statement](../docs/selectors.md#anonymous-side-effect-statements).
- **Carry routing through resolution.** [Catchall routing](https://github.com/agentydragon/ducktape/pull/25142)
  checks the residual units. A [test caller](https://app.buildbuddy.io/invocation/4726bcb9-167d-479f-b529-e043ef0e44f5)
  could omit an optional policy argument and thereby skip the check.
  [Bind the policy to the selector receipt](https://github.com/agentydragon/ducktape/pull/25151)
  and require the production checker to consume that value.
- **Audit clients as well as producers.** [Preview reporting](https://github.com/agentydragon/ducktape/pull/25141)
  exposed an [editor fixture](../integration/excalidraw/checks/editor_init_runner_certificate_test.mjs)
  requesting placement only while asserting a certificate. The same
  fixture [passed in strict mode](https://app.buildbuddy.io/invocation/d8869c23-5f02-416a-a7b1-967299c15892)
  with the event registration and random input observations intact.
  Omitting the promise about `require` now fails at the reference read.
  [Removed the unused log route](https://github.com/agentydragon/ducktape/pull/25144).

## 2026-12-15: publication and proof boundaries

Audit baseline: [080e1c3341](https://github.com/agentydragon/ducktape/commit/080e1c33415d3b626b194b216ef97f11385e9787).

- **Production.** In [Main](Cli/Main.lean), both the operation log
  and the authored route check the final graph. `ReportSink.check` requires
  a normal [source run](../checker/Checker/Reference.lean), the final layout's
  [all-outcomes proof](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/ThrowEquivalent.lean) and
  [startup transfer](../checker/Checker/Startup/Transfer.lean). Matching unknown
  outcomes alone cannot supply the first premise. File publication checks
  the staged decode. With `--keep-going`, inspect the retained operations:
  exit 2 covers a subset. [Gate tests](https://app.buildbuddy.io/invocation/34153410-3274-469c-a15f-356a82485a7c).
- **Reporting gap.** A [deployment replay](https://app.buildbuddy.io/invocation/6abd403b-64eb-4d15-8077-4e2fccba63d4)
  with `--placement-only` could report `candidateCertifiedNormal` for an
  `up-to-stop` layout that strict publication rejected. One concrete
  replay can finish normally even when the stronger claim fails. Reserve
  the certificate field for strict publication. Make preview and certified
  results distinct types so a reporter cannot confuse them.
- **Reachability.** [MachineStartup](../checker/Checker/Machine/Startup.lean) and
  [OrderedPublication](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/operations/Operations/OrderedPublication.lean) have test clients.
  Do not count a theorem there as a CLI feature without tracing its use
  through the publication decision. Remove the unused private `checkLog`
  and `applyOperations` path in Main after checking its callers.
- **Composition.** [Array exchange](https://github.com/agentydragon/ducktape/pull/25121)
  checks one successful order at the reached prefix and derives the other
  from region isolation. The continuation resumes to 42. Reading the first
  array while initializing the second blocks the move. Share allocation
  proofs across dense and sparse arrays. Keep the synchronous fallback for
  cases the machine cannot yet transfer. Different fuel accounts need a
  bridge, not an assumption that two counters agree.

## 2026-12-15: authoring and recovery

- The [Zod trial](https://app.buildbuddy.io/invocation/2ea0f2d2-d250-45cf-beb3-0b0a98eaa75d)
  resolved 13 additional declarations. The [three utility helpers](https://github.com/agentydragon/ducktape/pull/25136)
  passed separately. The executable order remained a distinct obstacle.
  In a [small example](https://app.buildbuddy.io/invocation/5f8b8826-ce0a-48b9-ab38-19a169e54c06)
  a lazy getter can refer to a later binding. Requesting the private body
  first preserves registration order; requesting the registration module
  first exposes an early read. Test order by changing only the request list.
- [Catchall control](https://app.buildbuddy.io/invocation/5d1546b1-62f4-45c0-bbcd-9202cb664f4b):
  Lean parsed the policy but routed unclaimed code to the entry. Matching
  the set of owner names is too weak: for `const a=1,b=2,c=3`, pinning
  only `a` to A should produce A,R,R. An incorrect A,A,R has the same
  owner set. Prove membership by split ordinal before exclusions and retries.

## 2026-12-15: JavaScript model audit

These are coverage gaps found in small comparisons with native JavaScript,
not evidence of wrong normal results. [Model checks](https://app.buildbuddy.io/invocation/84d999bb-46bc-47f2-bcb8-f9b1b715baf6).
Use the ECMA-262 abstract operation as the unit of reuse. Each new rule
needs a native comparison, a nearby adverse case and a production caller.

- [RegExpExec](https://tc39.es/ecma262/#sec-regexpexec): for `/a+/g`
  starting at index 1 in `"aaa"`, `exec` advances to 3 while the Boolean
  matcher for `test` stops. Share dispatch and the intrinsic transition
  for supported patterns. Preserve replaced methods and observable writes.
- [PromiseResolve](https://tc39.es/ecma262/#sec-promise-resolve):
  assigning `p.constructor = Promise` can leave `Promise.resolve(p)`
  supported but stop `await p`. Share the observable constructor lookup
  and identity test. Keep internal await reactions distinct from invoking
  a user-visible `then` property. Test getters, throws and FIFO order.
- [ArraySetLength](https://tc39.es/ecma262/#sec-arraysetlength):
  shrinking past a non-configurable index can delete a higher element
  before failing. Preserve those partial effects across assignment,
  property definition and reflection. Reject unsupported cases until
  the common operation accounts for them.
