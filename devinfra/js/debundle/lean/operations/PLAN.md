# Operations CLI plan

**Current scope:** Given one minified JavaScript bundle and a reshuffle
specified in YAML, does that reshuffle preserve observable effects? The
author chooses the split. Check that the requested implementations landed
in the intended files and that the emitted program preserves behavior
under the [stated contract](../SPEC.md). A re-export alone earns no
credit for placing an implementation.

Focus on plain libraries such as Acorn and yaml: static imports,
initialization order, closures, mutable state and public exports. Use
Node to run tests. Defer browser and Node APIs, debug hooks, dynamic
loading, `eval` and reflection, including dispatch by function name.
Minifiers can preserve selected names, so treat [known differences](#adversarial-checks-for-plain-libraries)
as examples for future work even when they seem unlikely in a bundle.

Extend this scope one behavior at a time. Start with a small bundle
and a handwritten spec. Run the CLI and check a public result through
the emitted entry against the original, or check that an unsafe split
is refused without publication. Keep the test independent of how the
checker reaches its decision.

Measure progress on [whole bundles](../integration/library_splits/COMPLEXITY_LADDER.md)
with hand-authored YAML. Record which implementations and names the
checked output actually recovers, what the proof covers, which requests
were refused and the time and memory required. Run real consumers against
the original and the output to test the model and implementation.

When a useful split fails, isolate the first missing proof on a small
authored example and a nearby unsafe change. Prove a reusable rule and
rerun the full split, including the other moves and renames.
A narrower claim or a different placement does not count as recovery.

## Algorithm and proof architecture

Use a [sound, deliberately incomplete checker](../../SPEC.md#goal-verified-debundling-of-real-bundles).
[Placement planning is out of scope](../../SPEC.md#placement-planning-is-out-of-scope).
The author supplies the partition. Distinguish a selector error from an
unsafe move and from a move the checker cannot prove. The [task DAG](#task-dag) and
[deletion checklist](#deletion-checklist) govern new work. See the
[contract](../SPEC.md) for today's guarantees and the
[engineering log](ENGINEERING_LOG.md) for measurements and failed approaches.

Choose the proof structure that makes the end-to-end claim simplest.
For example, two modules in an import cycle may need to move together.
Compare the two complete linked graphs if neither intermediate graph
would be valid. Where a sequence of local exchanges is easier, prove
each exchange in the state established by its predecessors. The existing
operation log is an interface, not a required internal representation.

1. **Index the original.** Give each executable unit a stable ID, source
   span, original position and normalized CoreJS. Index declaration IDs,
   scopes and the target of every use, including nested captures. Keep
   spellings and original tokens separately. Resolve [selectors](Operations/SelectorResolution.lean)
   against that index. Refuse ambiguity.
2. **Freeze intent.** Record unit → owner, declaration → spelling, public
   names, pinned sites and manual request order. Apply the default policy
   only to unclaimed units. Account for every request on retries. Check
   [coverage](Operations/SelectorCoverage.lean) against the original even
   for partial results. Allow noncontiguous owners.
3. **Check the fixed graph.** Honor authored import lists. Where the
   format allows omission, keep derivation simple and deterministic.
   Ask for explicit import lists when deriving them would require
   search. Never feed proof outcomes back into selector resolution.
   Replay [actual entry traversal](../EsmSplit/ModuleOrder.lean) for each
   promised entry. A topological sort misses cycle-dependent early reads. Three
   observable appends owned A, B, A cannot interleave two synchronous
   module bodies. Report the conflicting spans; if two appends instead
   commute, the same partition may work.
4. **Link and certify.** Resolve imports and re-exports to the provider's
   live cell. A copied value has its own binding. Preserve instantiation,
   write permissions, hoists, lexical initialization and closure captures.
   Match each linked occurrence once. Identical code under equivalent
   environments, state and module context can use congruence, even if its
   effects are hard to predict. Keep the same units on each side of an
   unknown call: moving a write across it can change a callback. Require
   [evidence for changed order](#checking-a-changed-order).
5. **Publish.** Stage, parse again, check physical spellings and resolve
   uses afresh. Map decoded identities back to the source. Check owners,
   public aliases, scopes, ordered requests and the installed program.
   Compose [graph](Operations/GraphRealization.lean) and
   [selector realization](Operations/SelectorRealization.lean) with the
   behavioral evidence and [startup transfer](Operations/StartupTransfer.lean)
   before publishing. Report retained and excluded claims, assumptions,
   actual proof strength and covered entries.

### Checking a changed order

Use the [suspending machine](../EsmSplit/CoreJS/Machine.lean) as the single
semantics. Build evidence recursively. Each expression consumes facts
about the input state and returns possible values, effects and post-states
by exit. Sequence normal paths, carry abrupt exits through, and at joins
retain only facts guaranteed on every incoming path. Unknown effects
invalidate affected facts. An imprecise summary can force a barrier; a
model stop cannot witness completed startup.

For example, `(Math.E + 1) / Math.PI` needs two descriptor reads and two
primitive operations. Validate the reached binding and property, including
intervening mutations. Respect evaluation order, conversion and binary64
semantics. String addition can use the same binary rule. Adding `.split("a")`
requires more: save the callee and receiver before arguments, check live
method and `Symbol.split` dispatch, coercions, abrupt exits and fresh
allocation. Keep such calls ordered until their effects are proved.
Proving a closure's captures at creation does not require proving its body
pure. Calling it requires facts about the current captured cells.

Start with total declarations. A **frame** says which facts must remain
true for a step to keep the same result. Record read cells, destination,
value provenance, required heap and host facts, and a threshold. Prove for
every admitted world, display, fuel and state satisfying the frame:

```text
execute unit in its region =
  fuel exhausted                                      below threshold
  normal with only destination written, region reset  otherwise
```

Include destination liveness when required. Two writes to distinct
destinations with no cross-reads commute if each preserves the other's
frame. With the machine's per-unit budget, below the larger threshold
either order exhausts. Otherwise the assignments commute. Apply the lemma
at the reached state after any common prefix; prefix failure propagates
unchanged. Bind the common suffix once. Do not extend the argument to
throws, suspension, allocation or divergence without accounting for their
observable effects.

For a segment of stable summaries, index occurrences by candidate position.
Scan source accesses per resolved location. Require reads and writes to
follow the last writer in candidate order. A write must also follow the
greatest reader position since that writer. Check all of a row's accesses
before updating; a write clears the readers. Unresolved aliases must
overlap conservatively or block motion. Prove the scan preserves every
conflicting pair by transitivity. Inductively move the next candidate
occurrence across independent predecessors, transporting their frames.
Use swaps in the proof without materializing one per inversion. Check
barriers and segment membership separately.

### What the top-level theorem should say

For every successful certified publication, the decoded output realizes
the retained intent **and** has the same observable behavior as the source
under the stated contract and accepted naming policy. Parameterize the
claim by permitted entries, worlds, observations and client actions.
The practical milestone covers placement, synchronous equivalence and
normal startup. The stronger [interaction theorem](#research-client-interaction-equivalence)
is a research objective. The following state relation describes that goal.

Use a relation between states rooted at public live bindings, pending
jobs, the continuations and values the client can reach. Preserve sharing
and identity via a growing correspondence between addresses. Permit
different private allocations only while neither side can observe them;
an escaping closure can make a cell observable. Exact state equality is
a sufficient special case. Require progress across internal steps so a
diverging run cannot match a terminating one by stuttering forever.

For each related pair, let either machine take an observable step. The
other must reach the same observation after finitely many internal steps,
and the successors must be related. At a request, require this for every
admissible reply. At an exit, compare the completion and retain the
relation for later client actions. A simulation needs a progress argument
for internal steps as well. An unsupported operation is a failed proof
obligation, never an exit or an empty set of behaviors.

The Lean claim concerns the decoded CoreJS programs. State separately why
the parser and lowering, the modeled ECMAScript operations, the loader,
the host premises and the files served to the client correspond to that
claim. A proof audit alone cannot establish those correspondences.

Keep the [strict startup gate](#publication-gates) while developing this
relation. Equality of two stopped runs does not establish completion.
Neither a successful replay on one input nor tests of later API calls
establish equivalence for all clients.

### Which bounds matter

Treat machine fuel as a proof device unless the caller can observe it.
For a fixed admitted world, display and finite interaction, let each
program reach its next observation at its own bound. Match the observations
in both directions. The bound can depend on the input and the replies.
There need be no uniform cutoff for all inputs or for an ongoing client.

- **Closed runs.** [Ends and fuel_mono](../EsmSplit/CoreJS/SuspendingFuel.lean)
  say that a non-fuel result persists at every larger bound. Given two such
  witnesses, their maximum suffices to compare the results. The
  [four- and seven-tick programs](../SuspendingEquivalenceTest.lean)
  agree at completion but fail equality at four. Use
  [Evidence.ends](Operations/OrderedExecution.lean) when the ordered
  schedules agree from two ticks on. A timeout supplies no witness.
- **Interaction.** Compare the next request or exit and its visible state.
  Let each side take finitely many internal steps to get there. An
  unmatched write, a different retained callback or divergence before a
  required reply is a failure even if a sampled final value agrees.
  Matching only endings can miss the entire history of a running client.
- **Exact clients.** The current [publication contract](../SPEC.md)
  promises equality at every evaluator bound for `all-outcomes`.
  Keep that promise and the separate normal startup check. An open
  dispatcher taking the remaining budget can even return it as a value.
  Prove exact transfer there or prove the caller cannot distinguish the
  budgets before using a weaker relation.

For each replacement, identify the caller and the observation it needs
first. A discrepancy at low fuel refutes an exact claim. For an ordinary
client, follow both executions far enough to find the first observable
difference or prove the next matching step. Preserve existing stronger
results as sufficient conditions.

## Current priorities

Prioritize useful splits of complete bundles under the current contract.
Validate these three claims independently:

| Claim                         | Evidence in the ordinary authored CLI                                                                                                                                                                    |
| ----------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Requested ownership and names | [Selector realization](Operations/SelectorRealization.lean) connects the retained operations to the staged tree. Check the reported exclusions and refusals too.                                         |
| Synchronous equivalence       | [ScheduleEquivalent](../EsmSplit/CoreJS/LinkedBehavior.lean) at `all-outcomes` compares evaluator results at every bound in every admitted world under a common display. Both runs can stop.             |
| Completed startup             | [MatchedStartup](Operations/GraphTrace.lean) gives a world, bound and common normal final state on the suspending machine, including the job drain. It does not quantify over subsequent client actions. |

### Task DAG

Dispatch the roots in parallel. An arrow means the destination needs
the source's result. Use the F3 exchange as the basis for F4 and F6. Keep the
[publication gates](#publication-gates) throughout. Update the graph and
checklist together as results change priorities. Split or drop tasks
when their premise changes; record why in the [log](ENGINEERING_LOG.md).
Close a task with evidence from its caller or workload and remove the
superseded path. Keep IDs stable across rescheduling.

```mermaid
flowchart LR
  A1[A1 Workload baseline] --> V
  A2[A2 CLI controls and holdouts] --> V
  A3[A3 Extend real ownership] --> V
  A4[A4 Infer private helpers] --> V
  A5[A5 Resolve public export names] --> L6[L6 Reuse vacated names]
  A5 --> V
  L1 --> L6
  L6 --> V
  F1[F1 Framed declaration theorem] --> F3[F3 Replace scalar pair dispatch]
  F2[F2 Recursive expression transfer] --> F3
  F2 --> F5[F5 Preserve all outcomes]
  F5 --> F3
  F3 --> F6[F6 Check independent writes]
  F6 --> V
  F3 --> F4[F4 Call and exit rules]
  L1[L1 Binding and spelling checks] --> L3[L3 Check fixed imports]
  L2[L2 Location order theorem] --> L3
  F3 --> L3
  L5[L5 Stream exchange positions] --> L3
  A3 --> L4[L4 Split catchall intervals]
  L1 --> L4
  L4 --> L7[L7 Mix fixed and inferred imports]
  L7 --> L9[L9 Follow original module order]
  L9 --> L3
  L9 --> L10[L10 Route private helper runs]
  A4 --> L10
  L10 --> V
  L2 --> L8[L8 Index shared scopes]
  L8 --> L3
  R1[R1 Isolate legacy producers] --> R3[R3 Retire legacy evidence]
  R7[R7 Compare reached call budgets] --> R2
  R8[R8 Reconcile registration budgets] --> R2
  R2[R2 Move universal proof clients] --> R4[R4 Delete recursive evaluator]
  T1[T1 Retire direct test runs] --> R4
  T2[T2 Replace indirect runner paths] --> R4
  T3[T3 Preserve finite request plans] --> R4
  T3 --> H1
  R5[R5 Transfer saved scopes] --> R6[R6 Transfer graph export reads]
  R9[R9 Establish accepted input domain] --> R6
  R6 --> R4
  F3 --> R3
  R3 --> R4
  H1[H1 Research: interaction cursor] --> H2[H2 Research: installed client]
  L1 --> H2
  F4 --> H2
  R7 --> H2
  L3 --> V[V Recheck full workloads]
  R4 --> V
  F4 --> V
```

### Parallel work

The graph shows milestones. The table splits the open ones into handoffs
in dependency order. A dash means work can start on the current baseline.
The other inputs gate **acceptance**: owners can reproduce failures and
agree on interfaces before the upstream proof lands. Count completion
only in the [checklist](#deletion-checklist).

| Result       | Owner      | Needs                           | Deliver to the next caller                                                                                              |
| ------------ | ---------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| Inventory    | 6          | —                               | Trace every CLI, runner and proof path to recursive evaluation. Assign each a replacement or deletion.                  |
| Budgets      | 1          | —                               | Separate exact callers from those needing matching observations at independent bounds.                                  |
| Registration | 15         | —                               | Check which production caller accepts the two-tick counterexample and which condition could exclude it.                 |
| R5           | 3          | —                               | Relate saved scopes and heap handlers through pause, return and throw.                                                  |
| R9           | 7          | —                               | Distinguish prepared rows from decoded inputs. State exactly which callers enforce each invariant.                      |
| Reactions    | 5          | —                               | Derive initial and enqueued payload safety through promise settlement.                                                  |
| Drain        | 18         | —                               | Recover the selected child's actual exit and drained state from the checked replies.                                    |
| Acquisition  | 15         | —                               | Save the reader at a real host call. Compare its calls before and after drain with matching public reads.               |
| Entry        | 11         | —                               | Check the effects of entering the function, then frame body reads across the peer write.                                |
| Controls     | 9          | —                               | Pair a tiny authored call split with a mutation or escape refusal. Identify the actual failing gate.                    |
| Ownership    | 2          | —                               | Measure specific Zod owners, catchall and consumer behavior with the existing selector language.                        |
| Portability  | 4          | —                               | Separate changed Shape APIs from selector and import failures on another release.                                       |
| Profile      | 16         | —                               | Attribute remaining Zod and YAML cost by stage, including the first refusal and peak memory.                            |
| R8           | 8          | Registration                    | Relate both orders including pre-dispatch failure at the original bound.                                                |
| Bridges      | 13         | Inventory                       | Identify the replacement for each remaining audit, including F5 and the call rule. Recheck with 11 whenever F4 changes. |
| R7           | 10         | Budgets                         | Lift the comparison through the private chain, suffix, unwinding and queued jobs.                                       |
| R6           | 14         | R5, R9                          | Transfer export reads on the proved domain. Replay the one-tick failure at each proposed boundary.                      |
| H1           | 17         | Reactions, Drain                | Carry the root invariant through every reply and use the actual queue exit without replay.                              |
| Retention    | 12         | Acquisition                     | Prove the saved address stays visible after rebinding, including a caught throw.                                        |
| F4           | 11         | Entry, Controls                 | Check a reusable call summary with all outcomes at each bound. Keep the existing audit until its callers migrate.       |
| A1           | 2          | Ownership, Portability, Profile | Consolidate workload baselines, including the unchanged controls and failure categories below.                          |
| A2           | 9          | Controls                        | Replace constructor assertions with observed CLI behavior. Reserve independent variants for V.                          |
| L3           | 16         | Profile                         | Validate declared imports and fixed ownership on cycles and impossible orders.                                          |
| R2           | 13         | Bridges, R7, R8                 | Migrate universal publication and host clients. Account for every remaining audit in `LegacyHolds`.                     |
| R4           | 6          | R2, R6                          | Remove the old evaluator and bridges. Re-run the inventory and axiom audit on the combined tree.                        |
| H2           | 12         | Retention, H1, R7, F4           | Compose the installed reader/writer proof with the reached callback, drain and next call.                               |
| V            | Integrator | A1, A2, L3, R4, F4              | Recheck the integrated revision against the baseline and fresh holdouts below.                                          |

V validates the practical milestone. H1 → H2 is a separate research
branch. Neither V nor publication waits for it. Keep one writer per shared
interface: 13 integrates the universal proofs, 17 the reply proof in
`CallbackSimulation` and 18 the queue consumer in `CallbackQueue`.
Review the statement and a failing control together before changing
callers. The integrator checks the combined revision
after each join, including refusals, proof assumptions and net code size.

If a control disproves a premise, pass both cases to the consumer.
Prove the missing condition at the caller or keep the old guarantee
and mark the replacement blocked. A startup witness cannot establish
a universal claim. While blocked, work on an independent control or
remove a verified unused dependency. Do not add a parallel rule for
each failing example.

### Deletion checklist

**A · Measure coverage.** Keep evaluation inventories separate from smoke
assertions. Rank new laws by requested implementations they unblock across
real bundles or by specialized machinery they retire.

- [ ] **A1** Replace pass counts alone with an ownership and cost baseline.
      Use complete, unchanged [library inputs](#browser-free-milestone):
      Zod for missing owners, Marked as a control, SemVer or D3 for cost,
      Lodash for [reference stops](#lodash-publication-gates). Record
      bundle, YAML, promises, limits, specifically owned units, catchall,
      whole files recovered, time and memory. Separate unrequested units
      from selector, layout, proof, runtime and readback failures.
- [ ] **A2** Remove package-specific rule assertions and tests that only
      pin a proof constructor. Use [runSpec](cli_fixture.mjs) on small,
      independent YAML + bundle fixtures. Vary nesting, orientation,
      prefixes, aliases and peers. Reserve unseen variants for V.
      Check actual owners and consumer behavior on success and no output
      on a dependent early read. Keep machine-level invariants in Lean.
- [x] **A3** [Recover Zod coercions](https://github.com/agentydragon/ducktape/pull/26058).
      The [full split and consumer](https://app.buildbuddy.io/invocation/77eef428-d101-4ca9-960d-f00ef890eb52)
      passed. Five functions and two namespace units moved out of the
      catchall, raising specific ownership from 418 to 425 of 1,070.
      [Traversal helpers](https://github.com/agentydragon/ducktape/pull/26074)
      raised it to 433 across 17 recovered upstream implementations.
- [x] **A4** [Replace selectors](https://github.com/agentydragon/ducktape/pull/26085)
      for private functions that disappear in
      other releases with ownership inferred from their readers. Resolve
      all mandatory anchors first. Never claim shared, exported or mutated
      functions. Check aliases, conflicting owners and long chains. Use
      Marked 18.4.0 as the control and 16.4.2 to measure selector misses.
- [x] **A5** [Resolve public names](https://github.com/agentydragon/ducktape/pull/26092)
      from the input ESM export table. The D3 Array spec pins 75 local
      declarations by public name. A missing export still fails even when
      a local has its name. [Using public names in both D3 specs](https://github.com/agentydragon/ducktape/pull/26112)
      reduced structural selectors from 31 to 24 in Array and from 143
      to 119 in Shape. [Owners, providers and output bytes](https://app.buildbuddy.io/invocation/cc981d65-c1a8-466e-b3cc-ac7286205792)
      stayed identical. [Another 28 public declarations](https://github.com/agentydragon/ducktape/pull/26127)
      now use exports across Array, Shape and Marked, including
      `InternMap` in both class declaration and class expression form.

**F · Compose proofs.** One rule per semantic operation, independent of
its neighbors. Use the [proof inventory](PROOF_INVENTORY.md) to find
other callers of each law.

- [x] **F1** [Frame declaration budgets](Operations/MachineExchange.lean)
      across independent writes. Preserve both exhaustion and success at
      every fuel, including writable `var` and shared reads.
- [x] **F2** [Fold primitive expressions](Operations/MachineProjection.lean)
      with one traversal for literals, reads, binary operands and selected
      conditional branches. Require an admitted host leaf for captures.
- [x] **F3** [Use the framed exchange in startup](https://github.com/agentydragon/ducktape/pull/26070).
      Removed `useConditional` and the prefixed division guard. The
      [strict CLI controls](division_pair_test.mjs) check the emitted
      owner, exports and nearby refusals. Compare real workloads in V.
      The held-out peer restriction is now F6.
- [ ] **F4** [ConstantCallPlacement](Operations/ConstantCallPlacement.lean)
      now frames a capture peer. Replace the constant callee restriction
      with a checked call summary. The ordinary linked pivot covers a primitive
      literal throw crossed by a fresh literal initializer at `upToStop`.
      The [machine audit](Operations/PrivateThrowAudit.lean) compares throw
      snapshots and queued roots; equal export addresses alone do not imply
      equal values after a throw. Test escape, mutation and reentry for
      effectful initializers.
- [x] **F5** Derive [all-outcomes evaluation](Operations/StableProjectionAudit.lean)
      from F2's successful derivation. The evaluator has its own fuel
      measure; prove exhaustion or the same value at every bound. Retire
      this bridge with R4.
- [x] **F6** [Replace the literal peer match](https://github.com/agentydragon/ducktape/pull/26075)
      in [MachineCapture.first?](Operations/MachineCapture.lean)
      with a framed independent write in both the machine and evaluator
      proofs. Changing only `const marker = 9` to `var marker = 9`
      used to block `Math.PI - 1`. Check destination access, aliases,
      reads and host conflicts. Vary both declaration kinds and operand
      order. Delete the obsolete post-marker lookup and budget copies.

**L · Check the emitted graph.**

- [x] **L1** [Check rendered edits independently](https://github.com/agentydragon/ducktape/pull/26060).
      Replacing a whole dynamic import argument lost comments and
      parentheses. Replace only the specifier and check the installed
      slices without `renderSlice`.
- [x] **L2** [Prove the location scan](../EsmSplit/LocationOrder.lean)
      equivalent to preserving every conflicting pair. Coalesce repeated
      touches in a row before scanning. [Static segments](Operations/StaticSegment.lean)
      use the theorem for ranks and barriers.
- [ ] **L3** [Reusing immutable row facts](ENGINEERING_LOG.md#2026-12-17-where-the-remaining-work-joins)
      reduced Zod split time. Profile the remaining stages.
      Check import coverage and entry traversal for the fixed placement.
      Preserve the first refusal. Check cycles from different roots and
      interleaved owners, including an impossible effect order. Prefer
      asking for an explicit import list to exploring alternative orders.
- [x] **L4** [Split catchall intervals](https://github.com/agentydragon/ducktape/pull/26090)
      on request. Check the parts independently at readback and preserve
      exact startup order. [Zod](../integration/library_splits/zod/MULTIFILE_LAYOUT.md)
      rose from 433 to 445 specifically owned units out of 1,070.
- [x] **L5** [Produce positions on demand](https://github.com/agentydragon/ducktape/pull/26095)
      from validated insertion widths. The [YAML and Zod comparison](https://app.buildbuddy.io/invocation/02527d8e-63db-4017-a52a-983577dcf519)
      forced two positions instead of 11,782 before the same first refusals.
      Explicit scripts still need full validation.
- [x] **L6** [Reuse vacated names](https://github.com/agentydragon/ducktape/pull/26102)
      with unique final spellings and checked inverse lookup. Preserve
      actual references in nested scopes when [restoring captures](https://github.com/agentydragon/ducktape/pull/26105).
      Check the [D3 Shape holdout](ENGINEERING_LOG.md#2026-12-17-reusing-a-vacated-name)
      and a recursive call whose result changes under capture.
- [x] **L7** [Remove the restriction](https://github.com/agentydragon/ducktape/pull/26111) to inferred import lists in interval
      mode. Keep authored lists fixed, sort inferred requests by first
      source ordinal, then validate actual entry traversal. Refuse a fixed
      list that prevents preserving startup order.
- [x] **L8** [Index shared scopes](https://github.com/agentydragon/ducktape/pull/26104)
      in both lexical and segment checks. Prove each lookup agrees with
      lexical resolution. Count index construction, reused lookups and
      direct walks in [both paths](ENGINEERING_LOG.md#2026-12-17-reversing-independent-declarations).
- [x] **L9** [Use original module evaluation order](https://github.com/agentydragon/ducktape/pull/26117) when inferring
      imports across sources. [Swapping chunk IDs](https://app.buildbuddy.io/invocation/246d4560-f5d9-4624-b39d-1b4021fec907)
      can put a snapshot ahead of the object it reads. Require the same
      behavior with either naming, including a cycle through a deferred
      closure. Keep authored orders fixed and check actual traversal.
- [x] **L10** Route [interleaved private helpers](ENGINEERING_LOG.md#2026-12-17-interleaved-private-helpers).
      [Checked runs](https://github.com/agentydragon/ducktape/pull/26160)
      retain the original claims and distinguish explicit pins from inferred
      helpers across five D3 builds. The [CLI control](authored_spec_test.mjs)
      keeps module comments on the canonical file and moves binding comments
      with their declarations. Stale keys and path collisions still refuse.

**R · Retire parallel evaluation.** See the
[graph checkpoint](ENGINEERING_LOG.md#2026-12-17-one-schedule-in-the-graph-checker).

- [x] **R1** Disabling [dense](https://app.buildbuddy.io/invocation/4797fe3c-296d-46a5-8ae1-7cb7e840cf1e)
      and [general](https://app.buildbuddy.io/invocation/d7e6dc4c-231f-4072-ae96-0d627cceb138)
      evidence separately identified the R3 controls below.
      [Reuse the budget equality](https://github.com/agentydragon/ducktape/pull/26055)
      and [delete the redundant append machine](https://github.com/agentydragon/ducktape/pull/26059).
- [ ] **R2** Move universal host reply, ordered publication and recursive
      registration proofs onto production machine runs with their real
      remaining units, frames and pending jobs. R6 owns graph export
      reads. Retain the claims and
      axiom audits. [Registration runners](https://github.com/agentydragon/ducktape/pull/26056)
      and [call tests](https://github.com/agentydragon/ducktape/pull/26069)
      now use the installed programs. Preserve universal reply coverage
      when retiring the remaining host exchange proof.
- [x] **R3** [Retain linked row evidence](https://github.com/agentydragon/ducktape/pull/26076)
      through dense and general placement. Both preserve export bindings,
      fuel and strength. Removed `BehaviorEvidence.legacy`. Check both
      redirected operands and preserve the first strict refusal on a
      previewable host crossing.
- [x] **T1** Remove direct recursive test executions. [Record prefixes](https://github.com/agentydragon/ducktape/pull/26107)
      and [five machine tests](https://github.com/agentydragon/ducktape/pull/26118)
      reduced the [inventory](ENGINEERING_LOG.md#2026-12-17-counting-evaluator-dependencies)
      from 21 to 9. [Record and property checks](https://github.com/agentydragon/ducktape/pull/26121)
      removed the last nine. They check machine thresholds, throws and
      changed state and audit exchange proofs over full linked schedules.
- [x] **T2** Retire indirect calls through `InteractiveSchedule` and
      source replay. [DispatchBudgetTest](https://github.com/agentydragon/ducktape/pull/26123)
      now checks reached requests at unequal budgets and guards against
      the old schedule. [Source replay](https://github.com/agentydragon/ducktape/pull/26131)
      checks the reached receiver. [Interactive paths](Operations/InteractivePath.lean)
      now check exported cells and every admitted reply on the machine.
      A [build guard](BUILD.bazel) covers the library and test runner.
- [x] **T3** Preserve the [finite plan contract](ENGINEERING_LOG.md#2026-12-17-finite-request-plans).
      The [machine checker](Operations/InteractivePath.lean) supports independent
      offsets, empty plans and abrupt completion. Its production branch
      recovers the linked run before draining jobs. Removed the unused
      recursive scheduler and its separate fuel convention.
- [ ] **R4** Delete `DirectCallSchedule`, recursive `Eval`, their rules
      and build edges. Require zero direct and transitive paths in the
      [CLI and test graph](#one-machine-and-one-schedule), and audit
      actual runner calls separately.
- [ ] **R5** Prove when changing unused bindings preserves machine
      execution across suspension. [The extra import](Operations/OrderedAliasTest.lean)
      preserves free reads but changes saved frames. Distinguish a top-level
      pause ending in a model stop from an async activation retaining
      handlers in the heap. Check both resumption paths and low bounds.
- [ ] **R6** Replace [recursive graph readback](Operations/GraphRetainedReplyReadbackRecursive.lean)
      with export-read transfer for every accepted ordered link, including
      changed scopes. Preserve the quantifiers over dispatch, fuel and
      outcomes. At one tick a leading await can throw where moving an
      inert declaration ahead exhausts fuel. Prove that the caller's strict
      startup witness excludes that case before relying on it. For named
      outer calls, the
      [operand proof](Operations/MachineOuterOperands.lean) preserves
      the reached dispatch budget whenever ordinary argument evaluation
      agrees above related continuations (including nested calls). The [export test](Operations/MachineOuterExportReadsTest.lean)
      checks both a budget-sensitive reply and an uninitialized cell
      after a throw. Extend transfer to the remaining accepted rows.
      Compare dispatch at the same input within each semantics:
      [residual budgets differ](ENGINEERING_LOG.md#2026-12-17-a-dispatcher-can-observe-its-remaining-fuel).
      Requiring optional machine evidence would narrow coverage.
- [ ] **R7** Compare [private chains](../EsmSplit/CoreJS/PrivateChain.lean)
      at their actual dispatch and resume budgets. [Call isolation](../EsmSplit/CoreJS/MachineCallIsolation.lean)
      already handles the hidden binding at a common budget. Equal
      operands can leave [different time to finish](ENGINEERING_LOG.md#2026-12-17-private-call-budgets).
      For [ordinary observations](#which-bounds-matter), compare reached
      replies at independent bounds through unwinding, the suffix and
      queued roots. Keep one-sided exhaustion as a control for exact clients.
      Retain the recursive claim until the replacement
      covers its accepted domain or the caller proves a sufficient law.
- [ ] **R8** Resolve the [two-tick counterexample](ENGINEERING_LOG.md#2026-12-17-registration-at-two-ticks)
      before deleting the universal [registration proof](Operations/RegistrationFrame.lean).
      For the existing exact claim compare both orders at the original
      bound, including failures before dispatch. Prove transfer on the
      actual acceptance domain or
      retain the existing proof. Never promote a single startup witness
      to a claim over all worlds and budgets.
- [ ] **R9** Establish which statements R6 must handle. Prove the
      needed invariant through [decoding](../EsmSplit/CoreJS/FromESTree.lean)
      and body lowering, or show transfer directly on the full domain.
      A successful sample cannot justify excluding accepted inputs.

**H · Research: interaction after publication.**

- [ ] **H1** Connect [Interaction.Layer](../EsmSplit/CoreJS/Interaction.lean)
      to the actual continuation, job phase and production execution.
      [Check admitted replies once](https://github.com/agentydragon/ducktape/pull/26072)
      and [check payloads on the reached response](https://github.com/agentydragon/ducktape/pull/26216).
      Derive the queue ending from those steps. The [registration test](https://github.com/agentydragon/ducktape/pull/26099)
      checks queued descendants and reentrant throws. [Checking appended payloads](https://github.com/agentydragon/ducktape/pull/26113)
      still needs the initial roots. Derive them from the installed prefix,
      call and suffix. Carry payload safety through enqueue and settlement;
      [pending jobs differ](ENGINEERING_LOG.md#2026-12-17-roots-across-a-reply)
      between a real throw and a supplied throw. Preserve effects across
      suspension and require progress for each admitted reply.
- [ ] **H2** Prove the [interaction law](#research-client-interaction-equivalence) for a reader
      and writer sharing a cell. Resume a job and call again. Cover
      retained aliases and reentrant normal and throwing replies. Derive
      the client's roots from actual acquisitions, including callbacks
      saved before their export was reassigned. Relate
      reachable fresh identities; reject an observable private write.
      D1 stays open until this composes for all permitted continuations.

**Integration**

- [ ] **V · Validate the combined change.** Repeat A1, A2 and the proof
      audits. Report strict recoveries and refusals, assumptions, resource
      costs, net production and proof lines, dispatch branches and deleted
      dependencies. Recheck a held-out release as its own source/spec
      pair. Keep preview results and consumer observations separate from
      certified guarantees.

### CLI corpus migration

Organize small end-to-end cases by the JavaScript feature that makes
the split interesting. Start simple and combine features gradually:

1. Literal expression statements, then constants initialized with literals.
2. `var` and `let`, then reads across declarations. Distinguish hoisting
   from reading a lexical binding before initialization.
3. Arithmetic, assignment and mutation. Check which value a read sees.
4. Independent function swaps, then calls between functions and writes
   through closures.
5. Public exports, snapshots and live bindings across calls.

Reuse the same bundle with multiple handwritten specs when only the
placement changes. For example, if `f` reassigns `g`, moving just `f`
would write to a read-only import. Moving both can preserve the write.
An ordinary call from `f` to `g` alone is no reason to require co-location.
Add a negative case when there is a semantic reason for refusal.

Choose each expected result from the JavaScript semantics and the
authored split. The [CLI tests](cli_fixture.mjs) should survive a rewrite
of the checker. For a safe split, require acceptance and compare a
public observation with the original. For an unsafe split, explain what
would change and require the relevant error category and no publication.
Avoid exact diagnostic text, unit IDs, intermediate steps and proof names.

As we revisit [older cases](ENGINEERING_LOG.md#2026-12-16-cli-corpus),
move expectations that merely record a missing feature or a bug into
the backlog. Keep the reproducer and desired result. Use that result
as the failing test when taking up the work. A fix should never fail
an end-to-end test because the old limitation disappeared.

- Keep proof invariants such as a corrupted capture or a one-tick
  suspension in small Lean tests. Exercise user-visible behavior through
  the real CLI.
- Put standalone JavaScript and authored YAML together under
  `operations/fixtures/cli/<case>/`. Share `entry.mjs` across `config.yaml`
  and alternative configs, module specs or flags. Use one runner with a
  fresh output path per invocation and explicit host assumptions.
- For publication check the certificate and any explicit placement
  requirements. For partial results check the precise retained and refused
  requests, including a partially refused rename. Include a normal
  prefix whose queued job stops. Compare abrupt completions with native
  JavaScript, including which ones a `catch` can observe.
- Share the same sources with parser, model and census tests. Keep
  the [library ladder](../integration/library_splits/COMPLEXITY_LADDER.md)
  for complete workloads.

### One machine and one schedule

1. **Done:** [startup transfer](https://github.com/agentydragon/ducktape/pull/25225)
   uses the accepted links. [Placement](Operations/Schedule.lean) checks
   the ordered scopes on the same [rows](https://github.com/agentydragon/ducktape/pull/25383)
   and [saves the machine proof](https://github.com/agentydragon/ducktape/pull/25407)
   for startup. Intermediate layouts can lack it; startup then refuses.
   The staged decode checks a different input.
2. **In progress:** [scheduling](https://github.com/agentydragon/ducktape/pull/25230)
   shares one exchange script across layout, diagnostics and startup.
   Prove each exchange at its reached prefix on
   [the machine](../EsmSplit/CoreJS/Machine.lean), including aliasing,
   suspension and abrupt completion. An offset theorem at `n + 8` does
   not prove equality for every bound. Handle small bounds explicitly or
   state a progress and observation theorem with its actual quantifiers.
3. Move layout guarantees, live export reads and trace observers off
   [Eval](../EsmSplit/CoreJS/Eval.lean). Use the machine checkpoint before
   jobs and its transfer through the drain. Cover throws with jobs pending,
   residual continuations and model stops. Keep normal completion as a
   separate obligation. [Global references](https://github.com/agentydragon/ducktape/pull/25229)
   now live in the runtime. [Site replay](https://github.com/agentydragon/ducktape/pull/25232)
   uses the same machine step as the reference trace.
4. Delete the recursive evaluator, its rules and
   build edges. Check the production import closure and the test runners
   for remaining uses. Run proof audits and the ordinary minified splits.
   A missing transfer rule must refuse the move; never promote a stop or
   a weaker placement to certified startup to recover coverage.

**Deletion progress.** Count modules in the CLI import graph that
depend directly or indirectly on each old CoreJS module. See the
[reproduction and wider test counts](ENGINEERING_LOG.md#2026-12-17-counting-evaluator-dependencies).
Rows overlap. The goal for each is zero.

| Module             | Dec 14, `2bb1c70425` | Dec 17, `70049b58d0` | Dec 17, `8bae6c4c08` | Dec 17, `02d3af2b54` | Dec 17, `e0da4f3b18` |
| ------------------ | -------------------: | -------------------: | -------------------: | -------------------: | -------------------: |
| Eval               |                  145 |                  100 |                   87 |                   82 |                   81 |
| Schedule           |                  119 |                   92 |                   77 |                   42 |                    0 |
| DirectCallSchedule |                   32 |                   26 |                    0 |                    0 |                    0 |

**After removing CoreJS.Schedule.** The [CLI guard](BUILD.bazel)
`operations_main_no_recursive_schedules_test` excludes both recursive
scheduler libraries. At the [removal checkpoint](ENGINEERING_LOG.md#2026-12-17-retiring-corejsschedule)
the CLI counts are 82 for Eval and zero for both schedulers. These are
import counts, not counts of calls to the evaluator.

At `afc11fce93`, after [moving lexical replay into the audit](https://github.com/agentydragon/ducktape/pull/26128),
the CLI counts are 79, 0 and 0 respectively. The wider scan still finds
356 dependents of Eval and 17 of DirectCallSchedule.

**Remaining dependencies.** The [build check](BUILD.bazel)
`operations_machine_schedule_no_eval_test` covers construction, exchange,
machine schedules, suspended prefixes, machine families and the
[pre-drain check](Operations/MachineBeforeJobs.lean).
[Startup transfer](Operations/StartupTransfer.lean) projects the machine
inputs from `CheckedSchedule`. The CLI still needs the layout proof.

- [Exact placement](Operations/Schedule.lean) uses the machine for
  constant calls, lexical exchanges, intrinsic captures and some RegExp
  constructions. [Dense placement](Operations/DenseDecision.lean) shares a
  reached trace between the machine and the audit for supported spreads.
  Preserve the first failed obligation and the effective host promises.
- Trace both `.active` and `.legacy` back to their producers. The
  [stable read](Operations/StableRead.lean) fallback still needs synchronous
  runs for the active rows. The dense fallback still checks both schedules.
  For the linked pivot, apply the [read crossing](Operations/LinkedPivotRead.lean)
  at the reached state. An exchange script needs a proof at the requested
  budget; keep the strict completion check before publishing.
- For terminal extraction, prove that erasing the helper row preserves
  queued jobs and every cell they retain. Use the
  [queued initializer](Operations/InitializerOutputTest.lean) as a control.
  An unchanged thrown value and handed heap do not imply that a resumed
  job sees the same bindings.
- [LinkedStep](../EsmSplit/CoreJS/LinkedStep.lean) still runs the
  recursive evaluator. Separate the checks that produce evidence from
  the proofs that interpret it. Preserve the [frame dependency
  guard](../BUILD.bazel) and both Graph and Main [guards](BUILD.bazel).
  Outside the CLI, [OpenCall](../EsmSplit/CoreJS/OpenCall.lean) still
  imports DirectCallSchedule. This interface passes the remaining
  fuel to a handler. Preserve it for arbitrary handlers. For a closed
  machine call, use the [observation required by the caller](#which-bounds-matter).

**Existing rules.** The [scope rules](https://github.com/agentydragon/ducktape/pull/25282)
cover changed bindings, blocks and loops. The
[reached-state rules](https://github.com/agentydragon/ducktape/pull/25313)
cover declarations, local calls and allocation. Startup now carries
[host evidence](https://github.com/agentydragon/ducktape/pull/25333)
into reached reads, including [RegExp construction](https://github.com/agentydragon/ducktape/pull/25337).
[Dense arrays](https://github.com/agentydragon/ducktape/pull/25342)
and [startup](https://github.com/agentydragon/ducktape/pull/25349)
now use machine schedules without a shared-fragment fallback. Check
effects at the state left by the common prefix. Distinguish capturing a binding
from eagerly reading its value and distinguish a computed key from a
getter. Keep dense spreads and native constructors separate until the
corresponding iterator and constructor obligations have machine proofs.

The machine [always suspends at await](https://github.com/agentydragon/ducktape/pull/25371).
Use the [shared segment proof](Operations/MachineSegments.lean) for
the suffix. For the displaced prefix, distinguish these cases:

- [MachineFamily.Checked](Operations/MachineSchedule.lean) covers every
  bound. For zero and one, compare emptiness and the first action on the
  full schedules. At two and above use the active rows.
  [Ordered execution](Operations/OrderedExecution.lean) can transfer
  zero and every budget from two even when the first actions differ.
  [A pause before an inert declaration](ENGINEERING_LOG.md#2026-12-17-the-first-machine-tick)
  shows why a caller asking for one tick needs a separate check.
- A [saved script](Operations/Schedule.lean) still needs a proof.
  For an exchange after suspension, factor the common prefix. Propagate
  throws, stops and exhaustion. On every normal return prove independence
  at the reached state, including any pending jobs. Success at one startup
  bound in one world cannot discharge those obligations for every bound,
  world and display.

For live exports, connect the installed cell to the machine checkpoint
[before jobs](Operations/GraphReadbackTrace.lean). A throw preserves
pending work. A normal exit still needs a separate proof through the
drain. For a callback, prove where the machine requests the reply and
how it resumes on each return or throw. Check that an equal-valued cell
at another address fails. Keep the [open call](../EsmSplit/CoreJS/OpenCall.lean)
guarantees until the machine handles every admitted reply.

[Ordered placement](Operations/OrderedPlacement.lean) now checks the
active units and captured cells without importing the evaluator. One
walk produces evidence or the first mismatch. Keep the full schedule
emptiness check: both filtered schedules may be empty. Equal values in
different cells still fail the binding check. Check for machine evidence
separately when scopes change.

For changed order, [placement](Operations/Schedule.lean) now saves
[all-bounds machine evidence](Operations/MachineSchedule.lean) when
`MachineFamily.checkPair` succeeds for an `allOutcomes` exchange. This
covers [lexical aliases and literal allocations](https://github.com/agentydragon/ducktape/pull/25486)
as well as scalar literals and closed native spreads. Check the alias at
the reached state. A literal array needs no iterator promise. A spread
still needs the live native iterator contract.

[Strict startup](Operations/StartupTransfer.lean) now asks
`CheckedSchedule.checkedFor?` for a proof at every machine budget in
the admitted worlds. Use it at the source run's actual world, display
and budget. If unavailable, prove transfer at the requested budget.
A [saved script after suspension](Operations/OrderedMachineTest.lean)
needs the reached state, including the pending activation.

[Lexical exchanges](Operations/StableRead.lean) retain the resolved writes,
their separation and the machine prefix that supplied each input.
[Replay](Operations/StableProjectionAudit.lean) derives the evaluator result
from those facts in the proof audit. A cell can be live on entry without
a preceding declaration. Keep the [self-read control](Operations/EffectBridgeTest.lean)
and check both sides of the exchange for interfering writes.

- Share the remaining prefix composition for suspended exchanges. Keep
  the constant-call budget and distinguish which side failed.
- Cover the remaining exact exchanges on the machine. Exercise the
  host crossing and abrupt completion paths. Check which proof the
  placement result retained, since a successful startup can use either.
- Replace the evaluator premise of `MoveProof.holds` and
  `GraphState.preservesBaseline` together. Migrate the direct consumers
  of evaluator equality in registration readback, startup and suspension.
  Require machine evidence at every bound for exact placement. Preserve
  the separate normal startup witness and queue drain before publication.
- Move the weaker preview pivots onto the same machine. Keep their
  limitations visible to callers.

A throw may expose different private state after a reorder: compare
the thrown value, retained roots and pending jobs before claiming an
observational equivalence. Do not promote it to an exact placement.

**Remaining callback clients.** `NestedCallback`, `ReentryPaths`,
`CallbackSimulation` and [display writers](Operations/DisplayWriter.lean)
now use machine calls. [Interleaved calls](Operations/InterleavedPrograms.lean)
also carry the result through resumption. Follow the remaining `callFn`
premises in [ExchangeCut](Operations/ExchangeCut.lean) and
[retained replies](Operations/GraphExchangeRetainedReply.lean). Replace
the old call budget and conversation suffix together: a callback may
suspend or throw before control returns to the caller. Preserve the
source display and receiver in [startup](Operations/StartupPresentation.lean)
and
[live source reads](Operations/LiveClosureSource.lean).

**Factor by language operation.** Track known limits and duplicated
derivations in the [shared proof inventory](PROOF_INVENTORY.md).
Before extending a syntax pattern, find the common machine steps and
name the side conditions for the particular use. Prove these steps once.
Keep different conclusions explicit: scope agreement, stable reads under
a peer write and confinement of effects to a region.

Start with evaluation of references, arguments and conversions. Use
those proofs for source-defined functions as well as builtin operations.
Compute the effects of a known function from its actual closure, ordered
argument effects and body. Combine per-action evidence at the reached
prefix. This should reduce the number of special cases for pairs of
initializers in [the exchange checker](Operations/MachineExchange.lean).

**Share the proof for independent constructors.** A recognized
`new RegExp("x")` initializer already uses the same
[commutation theorem](Operations/MachineReduction.lean) as other local
actions. [MachineConstruction.evaluateNew](Operations/MachineConstruction.lean)
serves direct and factory applications. [Array and RegExp](https://github.com/agentydragon/ducktape/pull/25360)
share the direct construction proof. Each supplies its own argument
checks and allocation law.

1. [Done for RegExp](https://github.com/agentydragon/ducktape/pull/25347): factor [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew)
   through [Construct](https://tc39.es/ecma262/#sec-construct). Check the
   actual callee and `newTarget`, argument evaluation in order, the step
   budget and the destination write once. Reuse that proof inside a
   factory while accounting for its parameter cells.
2. Each constructor supplies the conditions under which its existing
   runtime operation reduces to a local action. Prove that the action
   writes only its own region and stays valid when the peer region
   changes. Use the reached state for reads of bindings, prototypes
   and arguments. Feed both actions to `MachineReduction.commute`.
3. Keep the mixed pairs in both orders. Distinguish the two holes of
   `new Array(2)` from the one element of `new Array("2")`. Require a
   boxed result model before extending it to `new String("x")`. Check
   distinct identities and contents. Add small refusal
   cases for a replaced constructor, a peer-dependent argument, effectful
   coercion and an invalid array length. A familiar name alone never
   proves independence.

**Next checkpoint.** Combine the first-transition proof with the
remaining execution proof for both ordered and exchanged schedules.
Check the one-tick suspension, changed capture and
[exchange controls](ENGINEERING_LOG.md#2026-12-16-removing-exchange-replay)
alongside the complete minified workflows. The latter missed a
[nested member read](https://github.com/agentydragon/ducktape/pull/25368).

Keep one linked schedule and one script. For unchanged order, transport
evaluation through the change of scope. For a swap, prove that each
action preserves what the other reads at the reached prefix. Check the
untouched suffix too. A stale script, an uninitialized cell or a changed
receiver must not pass on the strength of matching final reports.
Record which proofs cover every world and which require an admitted
world, a particular display or a bound. The latter cannot discharge
universal placement obligations.

**Deletion test.** The [CLI dependency check](BUILD.bazel) excludes
`corejs_host_dispatch` and `corejs_eval_retained_callback`. Extend the
check to `corejs_eval` across the full CLI dependency tree. Separate
checks now protect [reference execution](Operations/Reference.lean) and
[plan construction](../EsmSplit/CoreJS/PlanPlacement.lean). Follow the
remaining [placement dependencies](ENGINEERING_LOG.md#2026-12-16-machine-placement)
through proofs, debug targets and tests. Delete the evaluator, its rules
and build targets. Run the axiom audits, refusal controls and strict
library workflows on the same revision. A passing workload alone cannot
exclude a hidden fallback.

## Browser-free milestone

Start with an ordinary ESM bundle, move related definitions into modules,
rename short bindings and load the emitted entry. Require certified startup
and a consumer comparison with the original. Keep the deployment explicit:
the [standalone profile](README.md#standalone-ecmascript-deployment) has
writable globals; a library run with stable ECMAScript promises assumes
those intrinsics stay intact. A stopped run or a placement preview does not
count as a successful split.

- [x] [Standalone ledger](examples/ledger/): move the state and the factory
      into different files. Check a captured write, a live export, a rejected
      sale and the unchanged opening snapshot through the public entry.
- [x] [Strict checks on complete minified bundles](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles):
      exercise Acorn, SemVer, D3 Shape, D3 Array, Marked, yaml and Zod. The
      [Zod layout](../integration/library_splits/zod/MULTIFILE_LAYOUT.md)
      still leaves most implementations unassigned.
- [x] [Recover minified SemVer](README.md#recover-minified-semver) from
      hand-written YAML. Compare version and range queries through the
      split entry with the original in an isolated realm.
- [x] [Standalone bindings](standalone_builtins_test.mjs): replace each
      writable global during argument evaluation. Compare the current
      call or construction, a fresh lookup and a saved reference. Check
      lexical shadowing separately.
- [x] Share [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall)
      between the [evaluator and its rules](https://github.com/agentydragon/ducktape/pull/25163).
      Direct, method and super calls save the callee and receiver before
      argument evaluation. Check abrupt arguments against the machine.
- [x] [Exchange independent literal arrays](machine_exchange_test.mjs)
      while a continuation is pending. Preserve distinct identities and
      sparse holes, resume to 42, and refuse a read of the earlier array.
- [x] [Public aliases and a captured write](selector_gate_test.mjs):
      observe the same cell before and after the write and refuse an early
      read caused by changing the import order.
- [x] [Lazy registration](https://github.com/agentydragon/ducktape/pull/25148):
      a getter sees a later replacement through the live binding. Entering
      the cycle through the wrong module fails before publication.
- [x] [Anonymous statements](https://github.com/agentydragon/ducktape/pull/25156)
      require one eligible source statement even under a wildcard. Keep
      declarations as match context and use binding claims for declarators.

The decision procedure should establish preservation when it succeeds.
Exact state equality suffices for some exchanges. Other proofs can use
reachability to hide an unobservable private write. Track those rules as
research until the production CLI can use them. Keep later API calls in
the consumer tests distinct from what the startup certificate proves.

### Adversarial checks for plain libraries

Look for a strict `all-outcomes` split that starts normally but breaks
an ordinary client. Start with one fixed module graph, renames off and
no reflection, dynamic loading or platform APIs. Run the same client
against the original and emitted entries. Minimize any difference to
the first public read, call or write that distinguishes them. Check the
model and the emitted files before attributing it to a weak theorem.

The [export tests](corpus_exports_test.mjs) apply two specs to the same
[bundle](fixtures/cli/exports_defaults/entry.mjs). Moving
[only the counter](fixtures/cli/exports_defaults/state_only.yaml)
would make `advance()` write to an import. Moving
[both together](fixtures/cli/exports_defaults/config.yaml) must work.

Vary the source under that second spec. In the first two cases, both default exports
start at zero. After one call to `advance()`, `export default current`
still reads zero while `export { current as default }` reads one. Both
splits must preserve the distinction. In [the third](fixtures/cli/exports_defaults/early.mjs),
the default expression reads a hoisted `var` before its initializer.
Moving the initializer into a dependency would change the snapshot from
`undefined` to zero. Require an ordering refusal.

Two examples **outside this milestone** changed behavior without a
diagnostic about the consequence. Keep them for future work:

- [Dispatch by name](examples/name_dispatch/). Moving `invoice`
  keeps the initial status at 200. Renaming it to `handleInvoice` makes
  `dispatch("invoice")` return 404 even during startup. The CLI reports
  the rename. A guarantee for the original spelling would need to preserve
  the observed name or rule out that rename. Proving more calls under a
  [shared spelling](../SPEC.md#acceptance) would still miss this.
- [Fresh imports](examples/fresh_imports/). A test runner imports
  `entry.mjs?test=a` and `entry.mjs?test=b` in Node. Appending in order
  A, B, A returns lengths `[1, 1, 2]` before the split and `[1, 2, 3]`
  after it. Both entries now import the same state module. Supporting
  this isolation scheme requires preserving [module instances](../docs/import_guarantees.md#deployment-realization)
  across loads or restricting the allowed entry URLs.

### Next evidence for the browser-free milestone

[Marked](../integration/library_splits/marked/README.md) now certifies
startup and renders block and inline Markdown through the public entry.
The same YAML splits 18.3.0 and 18.4.0. On 18.4.0 a separate source-map
comparison matched all 152 units to the 11 contributing TypeScript files.
On a pin change, recheck the two rule selectors that rely on neighboring
declarations.

**Zod: ten core files recovered.** The [current layout](../integration/library_splits/zod/MULTIFILE_LAYOUT.md)
adds `schemas` and `memoizer` to the [first eight files](https://github.com/agentydragon/ducktape/pull/25192).
The [strict split and consumer](https://app.buildbuddy.io/invocation/413fd1bd-c030-4681-ba4b-2e6da003a48f)
pass with only `import_order`. On the earlier layout, omitting all
explicit lists put the body before the registrations. Recheck the
[entry traversal](https://app.buildbuddy.io/invocation/5256b900-9314-476a-8742-f8bd43caeb38)
when ownership changes. A getter can defer a read; a factory that takes
a constructor as an argument needs its value at initialization.

**Next evidence.** Follow the [library standard](../integration/library_splits/COMPLEXITY_LADDER.md#library-standard).

1. Zod's catchall still holds 652 of 1,070 executable units; 418 already have
   specific owners. The [shared Zod split test](../integration/library_splits/library_split_test.mjs)
   covers the known `core`/`util` registration-order refusal. Next, recover
   real implementation ownership for `v4/core/registries`: trace its
   registration cycle through the locales and namespaces, then move only
   source-backed implementations and needed helpers into compact,
   hand-authored YAML. Preserve startup order, compare public behavior through
   the original and split entries, and give each newly exposed unsafe move its
   own minimal refusal fixture.
2. The [minified yaml parser](../integration/library_splits/yaml/README.md)
   [certifies startup and round-trips a configuration](https://app.buildbuddy.io/invocation/e553127b-2443-4479-8ae2-38efcf0be05a)
   with the ECMAScript promise alone. The split recovers all 71 implementation
   files among 73 contributors. Moving `Pair` and the collection classes alone
   [put a visitor before namespace registration](https://app.buildbuddy.io/invocation/e95aeb3f-26d5-43b4-9283-9797471a474b).
   Including the intervening stringification and merge helpers
   [preserved the order](https://app.buildbuddy.io/invocation/0370c35d-8e29-4b98-8d84-b04ffd7c4758)
   with just `import_order`. All [21 contributing schema files](https://app.buildbuddy.io/invocation/62d7a73c-cedd-4a11-9834-c7f68d4e1ca9)
   now have owners. [Document, parser and composer](https://github.com/agentydragon/ducktape/pull/25233)
   also have owners. Only the default export alias still executes in the entry.

### Reducing the cost of the next split

- **Readable names.** Use distinct aliases within each input chunk.
  To reuse a private name across output modules, first prove that all
  its occurrences stay in one owner and that [readback by owner](ENGINEERING_LOG.md#2026-12-16-private-names-across-modules)
  restores the binding without capture. Shared names also need a mapping
  between provider exports and importer locals.
- **Built-ins.** Share syntax validation and substitution between supported
  matchers. Keep construction, matching and observable method dispatch
  separate: a valid pattern may be printable even when execution must stop.
  Test against native JavaScript, including a replaced method and a saved
  reference. Report resource limits at the failing operation.
- **Scheduling.** Prove the local decision on the actual linked prefix.
  Reuse facts about initialized cells, reads, writes and fresh allocations
  across move shapes. Exercise both a safe exchange and a similar one that
  exposes an earlier read or write. Carry the result through the accepted
  schedule and the reread output.
- **One execution model.** [Direct machine exchanges](Operations/MachineExchange.lean)
  now cover a redundant variable reset across a suspending call and pairs
  of closed literal arrays. [Dense and sparse arrays](https://github.com/agentydragon/ducktape/pull/25134)
  share allocation facts. A [lexical element](https://github.com/agentydragon/ducktape/pull/25150)
  can read an initialized cell across an independent numeric initializer
  or [literal array](https://github.com/agentydragon/ducktape/pull/25162).
  Reading the crossed binding instead blocks the move. Track remaining
  uses of the fallback under [machine migration](#one-machine-and-one-schedule).
- **Live captures.** Share [call transfer](https://github.com/agentydragon/ducktape/pull/25161)
  with closure initializers. Carry the identity of every free cell through
  linking and scope changes. Redirect an uncalled reader to a different
  cell with the same initial value: startup should still finish, but the
  checker must refuse the changed capture. Compare the two readers after
  a write in a resumed job.

## Progress and next steps (2026-12-14)

**D1 is open.** On [devel at 96d72e0f45](https://github.com/agentydragon/ducktape/commit/96d72e0f45a21a330703d4db57b4951a10574e68), the CLI
checks the program decoded from staged files after template installation.
The proofs use the final accepted names.

- **Ordered batch.** [Generic readback](Operations/GraphRetainedReplyReadback.lean) transfers an arbitrary contract through an accepted batch with an ordered final layout, preserving export reads. [Recursive retained-reply specializations](Operations/GraphRetainedReplyReadbackRecursive.lean) connect that guarantee to a reached registration. The [example](Operations/GraphRetainedReplyTest.lean) keeps the batch and rename around a refusal. The [CLI](rename_binding_test.mjs) certifies a local registrar and a separate configured protocol. It refuses the batch with an unconfigured host.
- **Exchange before registration (test only).** [ExchangeCut](Operations/ExchangeCut.lean) checks equal linked starting states, an exact prefix exchange and a shared tail including captures. If the source reaches registration outside the prefix, the installed program reaches the same request in the same state, even with intervening effects. [Finite retained replies](Operations/GraphExchangeRetainedReply.lean) allow reentry. A return resumes the suffix. A host throw keeps callback writes and skips the suffix.
- **Exchange.** [Startup readback](Operations/GraphReadbackTrace.lean) uses the accepted keep-going log, an `all-outcomes` layout and a matching decode. The [machine trace](Operations/Reference.lean) exposes the checkpoint before queued reactions run. [Transfer](Operations/StartupTransfer.lean) checks that checkpoint independently of the final drained result. An ordered or exchanged schedule can transfer suspended frames directly. A missing schedule proof refuses transfer. Successful readback preserves the checkpoint state, including a throw with jobs pending, and the public export address and read. Fuel exhaustion, `unknown` and promise violations supply no such trace.
- **Exchange test.** [The staged exchange](Operations/GraphReadbackTraceTest.lean) accepts the move and rename while refusing a batch and a stale move. Both normal completion and `throw 42` leave `functionName = "renamedTag"`, `progress = 1` and one pending job. It rejects a same-valued substitute cell and a missing template registry. A separate zero-fuel control reports exhaustion. The [strict CLI](exchanged_export_read_test.mjs) publishes only the normal case. Node reads `progress = 2` after import. The throw leaves no certificate or output.
- **Placement.** [Replay](Operations/PlacementIntent.lean) follows original ordinals through moves. [Selector coverage](Operations/SelectorCoverage.lean) and [readback](Operations/SelectorReadback.lean) connect retained owners to the decoded output. They cannot detect a selector file the loader never saw.
- **Later calls.** The [two-site protocol](Operations/SecondSite.lean) covers a caught or propagated callback failure. [CallbackStartup](Operations/CallbackStartup.lean) covers finite Boolean deliveries and a guarded string throw before assignment. The [Node control](display_move_test.mjs) checks identity, snapshots and live writes. The startup certificate ends at initialization.

**Test cleanup.** Follow the [debundler testing policy](../../AGENTS.md#testing).
Run the complete workload, require a real split reachable from the emitted
entry and check a small public behavior, such as parsing a snippet with
Acorn. A different valid layout should pass. Keep recovery counts and
placement inventories in benchmarks and use traces for diagnosis.

When a package exposes a bug, write a small independent example. For an
initialization hazard, run a safe move and an unsafe move through the
actual checker and require the latter to leave no output. Do not select
an Acorn statement or edit its emitted imports to exercise that rule.

- [x] [Four library tests](../integration/library_splits/library_split_test.mjs) split complete bundles. They load through the entry, require multiple modules and compare [API results](../integration/library_splits/smoke.mjs). SemVer, Acorn and [Zod (#24593)](https://github.com/agentydragon/ducktape/commit/15283042971feb30dd425da56b945d83c588cae4) require certified startup. Only Lodash uses `--placement-only`.
- [x] [Import cycle tests](import_cycles_test.mjs) isolate the early constructor call and the effect of choosing a different cycle root. They replace the numbered Acorn and Zod excerpts.
- [x] Direct fixtures now exercise [loader reentry](closure_test.mjs), [constructor identity](constructor_identity_test.mjs), [exported values](exported_values_test.mjs), [icon initialization](../integration/excalidraw/README.md#icon-initialization-order), [class fields](../integration/library_splits/retrytask_class_test.mjs) and [queue order](../integration/library_splits/retrier_pending_test.mjs).
- [x] The [object spread fixture](fixtures/cli/emission_object_spread/entry.mjs) replaced the last caller of `object-spread-sites`. The parser no longer collects those ranges.
- [x] [Labeled loop tests](../translation/corejs_ast_lowering_test.mjs) compare switch and loop exits with Node and check the cause of a lowering refusal inside the loop. These replace the Acorn excerpt and its parser mode.
- [x] [Bounds cache writes and reentry](bounds_cache_write_test.mjs) use a small field helper and classes in place of numbered editor statements.
- [x] Class heritage tests use small class definitions independent of the package.

## Next milestone

[Strict publication](Operations/Main.lean) still requires `all-outcomes` and
normal startup through the modeled job drain in an admitted world.

**Private initializers (test only).** The [crossing analysis](Operations/RegistrationFrame.lean)
proves `SameExports` and `Preserves` for every accepted sequence. If a call
throws before a private Boolean initializer, [only one schedule writes the
flag](Operations/RegistrationFrameTest.lean). The thrown value and handed
objects cannot reach it. A write through an exported alias survives on
both sides. This does not prove `all-outcomes` or cover later job delivery.

**Registration.**
The [staged split](staged_registration_test.mjs) instead crosses an idempotent
`var flag = undefined`. Given an admitted source run ending normally or
throwing with a public write, [test-only readback](Operations/RegistrationReadback.lean)
transfers the cell and final state through an `all-outcomes` layout.

[Retained alias transfer](Operations/RetainedAlias.lean) preserves the handed
slot and public cell for a later delivery. The [staged test](Operations/RetainedAliasTest.lean)
calls `begin` before registration. Only a handled callback failure reaches
confirmation. An unanswered `begin` supplies no registration witness.
[Node](retained_alias_test.mjs) detects a dropped `false` write that the
`true` startup recording misses.

In the [two-reply fixture](Operations/PrefixOutcomes.lean), a grant reaches
registration and a denial throws first. The [reply tree](Operations/TreePrefix.lean)
checks finite sequences of direct host calls separated by one unit.
Alternatives share the reached request, state, result cell and remaining
code through the first differing reply. A throw ends that path.

The [retained callback tests](Operations/PrefixOutcomesTest.lean) check
[one delivery](Operations/ReentryPaths.lean) and [repeated deliveries](Operations/ReentryConfirm.lean)
before confirmation. Both derive the registration result from the checked
conversation and reject an earlier write that depends on a later reply.
An [unanswered report](Operations/ReentryTree.lean) witnesses only a prefix.
These finite test protocols leave D1 open for arbitrary host interactions.

**Exact swaps.** [Readback](Operations/GraphRealizationTest.lean) checks both
exchanges when a literal array crosses two independent scalars in either
direction. [Prefix projection](../EsmSplit/CoreJS/ExactProjectedSwap.lean)
also permits an array to read an initialized numeric constant, including
an imported alias, if both linked prefixes yield the same literal array.
[Strict tests](graph_exchange_test.mjs) refuse crossing either supplier.

The [constant-call rule](../EsmSplit/CoreJS/ConstantCallSwap.lean) swaps a
zero-argument numeric literal return with an independent string initializer
in either direction. It checks the linked binding and non-proxy closure
at the start or after a prefix that isolates both. [Strict tests](all_outcomes_crossing_test.mjs)
certify an unrelated write and refuse even a conditional replacement.

**Under review:** [#24681](https://github.com/agentydragon/ducktape/pull/24681) permits direct and conditional aliases when
prefix initializers confine writes to their own regions. Keep the captured
setter refusal: replacing the callee on one branch can expose an early read.

**Queued work.** The [job observer](../EsmSplit/CoreJS/JobObservation.lean)
compares queue order and the heap reachable from jobs separately from the
synchronous view. `all-outcomes` implies this stronger form of `up-to-stop`.
[A captured write](../debug/queued_reaction/QueuedReaction/Witness.lean)
distinguishes two otherwise identical synchronous views. The
[production predicates](../EsmSplit/CoreJS/ThrowEquivalent.lean) still require
an empty queue for user throws and engine-error stops. An `unknown` stop
has no such premise.

**Bounded reactions (test only).** After normal startup, the
[waiting handler](Operations/GraphReadbackDelivery.lean) calls a retained
callback. The [staged test](Operations/GraphReadbackTraceTest.lean) checks
the live cell, five promises and residual FIFO at each step.
[Bounded completion](Operations/GraphReadbackCompletion.lean) proves the
waiting job, intervening reactions and named delivery form one checked
machine prefix starting after rejection. Four dispatches reach delivery
with `progress` at 34567 for a return or 34568 for a throw. The independent
listener still needs a fifth dispatch. It returns that value and updates
`progress` to 345679 or 345689, as [Node](exchanged_export_read_test.mjs)
also observes. With the independent job removed, stopping the delivery
listener after dequeue leaves the FIFO empty at 3456 and its promise pending.

The [suspending machine](Operations/OrderedMachine.lean) also checks an
ordered split across an expression containing `await` (budget ≥ 8). Changed
scopes support primitive literals, live aliases and literal-key reads from
aliases and global bindings. [Direct calls](Operations/OrderedCall.lean)
can take zero arguments or one variable, initialize a binding, or run as a
statement, including under `if (!flag)`. The [denial fixture](d1_denial_test.mjs)
registers a writer and suspends an observer before the decision. The closed
client certifies both grant and denial. The open client checks three replies
separately and detects a changed denial even when grant and throw agree.
[After resumption](Operations/OrderedMachineTest.lean) it reads the live
export and checks the original promise on fulfillment and caught rejection.
The strict CLI now publishes these fixtures after checking the same
[post-drain state](Operations/StartupTransfer.lean) on both installed programs.
[The test](exchanged_export_read_test.mjs) also checks rejection when a
resumed job stops.

[Direct machine exchanges](Operations/MachineExchange.lean) commute
`let` and `const` primitive initializers at distinct linked cells. The
common prefix can already have queued a continuation. The
[regression](machine_exchange_test.mjs) advances one initializer over two
others while an async function waits. Replacing the literals with calls
that both write the captured variable changes the resumed result from
47 to 72. Operations refuses that move.

[Await reactions](../EsmSplit/CoreJS/AwaitReaction.lean) supply a value or
throw to the saved frames. [Delivery](Operations/AwaitDelivery.lean)
identifies the reporter that runs with the remaining fuel. The
[FIFO example](../debug/queued_reaction/QueuedReaction/Resume.lean)
leaves the second invocation runnable after settling the first. A
[catch](../EsmSplit/CoreJS/AwaitReactionTest.lean) can return or suspend
again. These results cover one dispatch at a time. The host still
chooses when to drain the queue.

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
- **Full layouts.** [Minified SemVer, D3 Shape and Acorn](../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles)
  [passed together](https://app.buildbuddy.io/invocation/6cbcd5f8-95b7-4995-98dc-f846d42051b2).
  Each test uses hand-written YAML, requires certified startup and compares
  the original and split entry as a consumer. Check source ownership separately.
- **Excalidraw v0.18.1.** Chromium loads the split editor preview, draws a
  rectangle and checks that Undo is enabled. The [publication
  verdict](https://app.buildbuddy.io/invocation/3795bae1-d8fb-45ad-9bd1-61578951295d)
  is **rejected**: the final layout proves `up-to-stop`. The passing test
  checks the refusal and absence of output. On the [planning baseline](https://app.buildbuddy.io/invocation/48a5c02c-e39f-44d4-a2b6-dd3968ae1435),
  399 moves resolve but deployment startup stops at position 478 of 3,531
  on `"top" in window`. Track the rename guard separately so an earlier
  refusal cannot hide a startup regression. See [scope and next steps](../integration/excalidraw/README.md#active-spec-and-deferred-placements).

## Research: client-interaction equivalence

Start from the installed programs and the common state after certified
startup and its job drain. Try to reuse exact equality before introducing
a more general relation between heaps. Each step is a separate research
question. Stop at the last proved claim if the next one needs substantial
new machinery.

1. **One export read.** Show that a specified public name resolves to the
   same live cell on both sides. Equal stores alone do not identify the
   export. Try redirecting the name to another cell with the same value.
2. **One call.** Invoke a corresponding exported function with the same
   receiver, arguments and modeled host. Start with a synchronous call
   without reentry. Compare the result or throw and the successor state.
3. **Repeated calls.** Use the successor state for a second call, such as
   a read after a write. Generalize to finite sequences only once each
   step reestablishes the premises for the next.
4. **Interaction.** Add queued work, retained callbacks and reentry one
   at a time. A callback during initialization needs evidence from the
   interrupted prefix. The final startup state alone cannot supply it.

Before extending a guarantee, state its assumptions, connect the proof
to installed output and test a nearby observable difference. Rerun the
affected library splits and record the cost and any loss of coverage.
Decide separately whether to offer that guarantee.

### Long-term question: arbitrary clients

[D1 in the design review](../plans/design_review.md#d-proof) asks for the
following stronger result.

For every admissible environment, match the interaction trace in both directions. At each request, match the operation, receiver, arguments and observable identities. For **every** permitted reply, relate the continuations, including exceptions, callbacks and reentry. Match normal completion and uncaught throws, including their observable values, effects and live public bindings. Cover finite prefixes of ongoing interactions without assuming termination.

A model gap or unanswered request on any reachable branch blocks this claim. Matching stops, equal fuel exhaustion and a single successful replay cannot discharge it. For example, change a return to a throw only when a host query answers false. The checker must refuse even if the recording always answers true.

Carry the result through [graph checking](Operations/Graph.lean) and the
[linked schedule](Operations/Schedule.lean) for batches and accepted subsets.
Use the final accepted spelling map on both sides, as required by
[SPEC](../SPEC.md#acceptance). Individual moves also use the graph route
([#24453](https://github.com/agentydragon/ducktape/pull/24453)).

### Reflection under a shared presentation (proposal)

Apply the [renamed spellings decision](../SPEC.md#acceptance). Keep binding
identities, callable origins and logical call sites stable across moves.
[Preserves](../EsmSplit/CoreJS/ThrowEquivalent.lean) uses one
[Display](../EsmSplit/CoreJS/ObjectModel.lean) for both runs. Prove the
same relation for **every admissible presentation shared by both runs**.
It supplies binding-derived names and error spellings, exact callable text
by proven origin, and locations and labels for logical frames. The host
policy renders the actual frame sequence, including truncation.

TODO: Revisit `registry[Editor.name] = Editor` if an input depends on the
original spelling, for example through a lookup by a fixed string. A rename
can change that key under the [shared presentation contract](../SPEC.md#acceptance).
Defer special handling until we have a concrete example from a minified bundle.

For example, rename the outer `x` to `count`:

```js
const x = 7;
function read() {
  return x + ((x) => x)(0); // x
}
if (String(read).includes("return x")) throw 1;
```

The original throws. The respelled input and emitted code should both
take the other branch. Check that only the captured reference changes
inside `read`; the shadow and comment stay intact.

Derive allowed edits from resolved bindings and input spans. Reparse the
emitted files and verify spellings, exact UTF-16 slices and frame locations
against the accepted edits and layout. Reject arbitrary replacement text
or lookup tables. Source maps alone cannot prove origin. Instantiating the
theorem with this verified output presentation would relate the emitted
JavaScript to the input under that same presentation and host policy.
Matching the original observations requires realizing the original
presentation or proving the differences cannot affect behavior.

[SharedPresentation](Operations/SharedPresentation.lean) proves a test-only
case for one ordinary function declaration in a fully decoded, ordered graph.
It derives the final text from the accepted edits and checks the identifier
and exact slice in the reread file. Both installations use the final display.
For reflection after machine startup, the saved placement must certify
the machine checkpoint at the requested fuel. A separate
[recursive comparison](Operations/RecursiveSharedPresentation.lean) allows
a helper to inspect source during startup in any world at any fuel.
Either path uses one completed or throwing source run with no pending jobs
to witness both reads on the live export. The [Node control](shared_presentation_test.mjs)
checks a shadowed parameter, a branch on source text and a thrown TypeError.
The stack label is a Node observation only.

The dispatcher handles a returned call one helper below a const initializer.
Extend this to more call sites, getters and multiple origins. Only the live intrinsic
and a receiver of proven origin justify a source lookup. Keep native,
opaque and host callables under their own contracts. Branches and key
lookups must use the actual strings. The [opt-in reporter](README.md#diagnostic-frames-after-a-split)
only translates selected frames. Extend the [stack tests](stack_presentation_test.mjs)
to check key collisions, a branch on the line number and an added or missing
frame that relabeling cannot repair.

## Checking an authored move

For `A; B; C`, suppose the YAML assigns A and C to one module and B to
another. Keep that assignment. If loading the modules changes execution
order, prove the exchange or refuse. For example, three independent
literal initializers may commute. Three writes that must remain in
source order cannot run in that order in two synchronous module bodies.
Report the conflict so the author can revise the spec.

The [batch planner](Operations/Graph.lean) infers binding and effect edges
from selected units. The CLI spelling `phases` requires exact current order.
[Import derivation](Operations/Resolved.lean) prefers that order but keeps a
checked exchange when [interleaved owners](selector_resolution_test.mjs)
cannot preserve it. The [continuation test](batch_move_test.mjs) keeps
`import.meta.url` at its original module and routes both static importers
through the final effect. A continuation still needs a reachable static
importer with a request list the planner can extend.

## Small specs

Keep one bundle, spec, expected verdict and near-miss refusal per step. Start in [fixtures](fixtures/). Exercise the emitted code with Node and record the first missing proof or model operation. Check each example against its stated guarantee and the independent output checks. Record any stronger interaction result separately. Use steps 2 and 3 to test the reply semantics early.

0. Move and rename without changing execution order. Try a capturing rename.
1. Exchange pure initializers. Try crossing a declaration needed by the initializer.
2. Cross an unknown call after an effectful prefix. Try moving a write the call can observe.
3. Branch on a host observation (`in` or `typeof`). Change only the unrecorded branch. For the [window guard](Operations/HostBranch.lean), check both replies on the returning path and withhold the second reply on each path. The [native test](host_profile_test.mjs) compares the preview. Strict output still requires an answer for the window binding.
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

**Publication risks.** The [P1 regression](rename_binding_test.mjs) now
checks both directions of a startup change under accepted names.
Under review, [#24682](https://github.com/agentydragon/ducktape/pull/24682) reserves literal relative lazy imports across
query, fragment and encoded aliases (P2). The old `part.json` divergence
(P3) disappeared with the standalone route.

**Request integrity.** [#24683](https://github.com/agentydragon/ducktape/pull/24683) proposes rejecting scanned `.yml`
files (Q1) and batch child `imports` (Q2). Still compare declared and
consumed selector files before placement and test deployment forwarding
through the real Bazel consumer (I1). Preserve original request
IDs, actual checks and final imports in replayable receipts (Q4–Q9).

**Retiring previews.** The [four initializer previews](initializer_effects_test.mjs)
each require a strict refusal. The [enum and spread witnesses](Operations/HostStopCrossing.lean)
refute `all-outcomes` even with the promised absent keys or native iteration.
The [literal witness](Operations/LiteralHostCrossing.lean) also separates
a changed declaration cell from a shared stop observation. The
[parsed move](literal_host_crossing_test.mjs) checks the same export
through an alias. These crossings stop at an unanswered hook. Separate splits record the
calls locally and certify when they preserve the order. Under review,
[#24674](https://github.com/agentydragon/ducktape/pull/24674) certifies an ordered public field with a fresh callback key.
The original callback write and moving the record ahead of installation
still require refusal.

Keep Zod’s public `parse` and `safeParse` comparisons separate from the
observations bracketing startup.

### Lodash publication gates

The [stock run](https://app.buildbuddy.io/invocation/3a19f03b-a5c9-40d8-b362-c0627b4ad951)
stops at unit 90 of `lodash.min.mjs`. The first missing observation is
the native source of `Object.prototype.hasOwnProperty`. The earlier
[669/669 measurement](../../docs/acceptance_gaps.md#lodash-startup) used
supplied observations and a finite clock. Keep `--placement-only` until
these gates pass:

1. **Proof.** Tie each live receiver’s site to its allocation and the exact
   staged text. Carry [intrinsic dispatch](Operations/LiveClosureSource.lean)
   through startup under the production semantics. Check the complete cached
   source set within explicit work bounds. Reject stale or omitted rows.
   Under review, [#24673](https://github.com/agentydragon/ducktape/pull/24673) addresses the [verified sibling regression](https://app.buildbuddy.io/invocation/4e775c21-5ce8-498c-a82b-2951c5358f4a)
   and [#24668](https://github.com/agentydragon/ducktape/pull/24668) checks bounded startup replay in the probe. Extend
   coverage to unsupported property forms and reject missing evidence.
2. **Clock.** Justify the values and call order in the unmodified realm or
   prove the result for every permitted clock trace. A forwarding proxy
   can change the count. Reject missing or unused samples.
3. **Acceptance.** Require the unchanged full split to pass the stock
   `all-outcomes` and normal startup gates without preview flags. Load the
   emitted entry and compare public API behavior. Require no output on refusal.

### Package regressions

Rerun the [unchanged workloads](#test-inputs) after each model change.
For Zod and Lodash keep the full bundles, authored YAML, entry-loaded
splits and API checks. Require normal certificates for publication. Reduce
the next unsupported operation to a small native comparison. Do the same
for static graphs (I10–I12) and the full editor (I4–I9, I13).
Moving a stop or drawing on a preview does not retire it.

**Proof search and premises.** [Individual exchanges](../EsmSplit/CoreJS/LinkedPivotCertificate.lean)
can recover `up-to-stop` before a group falls back to `endings` (E4).
Keep both strict refusals. [Closed dense spreads](Operations/Reference.lean)
can use sealed native iteration. [Observation tables](../EsmSplit/CoreJS/HostPromise.lean)
alone cannot prove those seals or `object-prototype-own-absent:*` (E6).
[Startup admission](../EsmSplit/CoreJS/HostAdmission.lean) checks each
explicit root guard and initial descriptor. [Alias regressions](certified_startup_test.mjs)
exercise temporary writes and writable neighbors. The native iterator
case still requires the separate closed-spread check.
Track remaining model and frontend gaps (W3–W7, F4–F11)
with native counterexamples. Preserve operation IDs and failed alternatives
through retries and publication (Q3–Q9). Extend the axiom audit (E5) to
each new producer and consumer.

In parallel, test selector claims through ownership export (S1–S7).
On the independent Rust path, prioritize the cyclic peer read and global
capture (R1–R2), then validation and staged emission (R3–R7), browser URL
and resource handling (R8–R12). Pair each with the affected process or
behavior controls (T1–T9). A Rust success cannot discharge a Lean obligation.

## Publication gates

**At this checkpoint.** [Certified startup](README.md#certified-startup)
requires `all-outcomes` and a normal [reference run](Operations/Reference.lean)
in an admitted world. [Main](Operations/Main.lean) checks the staged decode
and template installation in both modes. [Strict readback](Operations/GraphTrace.lean)
also carries the normal startup witness under the accepted display.
`--placement-only` can emit a preview without that witness. Neither mode
proves parser correctness.

**Scope.** Keep these checks independent of the interaction research. Treat [recordings](../docs/lessons_learned.md#keep-recorded-startup-out-of-the-publication-proof) and `--placement-only` results as diagnostics. Report observed name reads separately from the normal-startup decision.

Keep paired [CLI](certified_startup_test.mjs) and [Bazel action](materialize_publication_test.py) tests: a failed publication check leaves no output tree.

## Deployment-level evidence

Connect the checked graph to the [public client contract](../docs/import_guarantees.md). Pin served bytes, entry URLs, resolution and loader assumptions. Exercise a lazy factory at startup, first request and repeat request. Check the order of effects, result identity, caching and shared errors across [cycles](../docs/import_cycles.md).

<a id="status-2026-12-06"></a>

**Worker URLs.** Keep the worker URL check and its readers together until a move preserves which URL they observe. A promise about a particular caller’s argument would hide the change. Keep Excalidraw’s first `utils` and `Scene` loader calls in their chunk.

## Follow-up work

Choose the next item from a failing small spec. Keep [public reproductions](../../docs/bug_reproductions.md) and compare emitted behavior with a native consumer. The [earlier plan](https://github.com/agentydragon/ducktape/blob/d154195eb74c0b56e29775ebcc83999cf063a746/devinfra/js/debundle/lean/operations/PLAN.md) records measurements and proposed implementations.

- [ ] **Lowering.** Reproduce failures on lone surrogates, derived constructors, `super`, Symbol and optional globals. Distinguish unsupported syntax from unresolved bindings. Keep direct `eval` and top-level await outside the fragment until modeled.
- [ ] **Scheduling.** Extend [proven function facts](plans/proven_function_facts.md), [initializer rules](plans/setup_time_initializers.md) and [control flow](control_flow_move_test.mjs). Test each new exchange against aliasing, a [writable intrinsic](fixtures/writable_intrinsic/README.md) and an earlier throw.
- [ ] **Modules.** Model job execution, loader reuse and lazy evaluation. Pin computed imports and location-sensitive reads until resolution is justified. Diagnose cycles and private back edges without adding observable exports. Check browser import depth and classic worker scripts separately.
- [ ] **Authoring.** Test whether a spec needs multiple moves per owner, moves between generated modules or module merges. Track [binding rename limits](plans/binding_identities.md).
- [ ] **Cost.** Profile [production-sized graphs](debug/production_app_inventory/README.md), including refused moves. Measure [schedule checking](plans/schedule_check_scaling.md), reachability and [selector cost](plans/lean_pipeline_performance_2026_12_06.md) before caching more results.
