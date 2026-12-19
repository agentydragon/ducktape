# Restarting the operations machine migration

Start on current upstream `devel`. This is a December 19, 2026 snapshot at
[ecd1c74a82](https://github.com/agentydragon/ducktape/commit/ecd1c74a821469e96e2efb64c1a693a1766e1877).
Use the [plan](../PLAN.md#current-priorities) for priorities and
[acceptance contract](../../SPEC.md#acceptance) for what must survive.
The [public fork](https://github.com/agentydragon-agent/ducktape) holds
the following work outside that snapshot. Keep these refs until their
proofs and controls have landed or have documented replacements.

[#26703](https://github.com/agentydragon/ducktape/pull/26703) landed the three exchange proofs
in [56e33095a6](https://github.com/agentydragon/ducktape/commit/56e33095a649e9719b42dc740e348db63b68bb21).
[Startup transfer](../Operations/StartupTransfer.lean) now requires the
machine family for strict behavioral publication too. The first four
ranges below are historical. Only the additional trace test is separate.

## Recover the changes

| Purpose                            | Branch on `agent-fork`            | Exclusive base | Inclusive tip                                                                                                |
| ---------------------------------- | --------------------------------- | -------------- | ------------------------------------------------------------------------------------------------------------ |
| E: array regions and seeded reads  | `agent/jsplain-9fd3b9-13-lane495` | `7d7e5659d2`   | [6eb5164404](https://github.com/agentydragon-agent/ducktape/commit/6eb5164404bc2182a9831104c1ae84633f61ac8b) |
| E: private registration reset      | `agent/jsplain-9fd3b9-17-lane518` | `c94a3dc4ee`   | [e57518288d](https://github.com/agentydragon-agent/ducktape/commit/e57518288d6755b80a76594aa7fa604fcb61925b) |
| E: calls across independent writes | `agent/jsplain-9fd3b9-15-lane526` | `7d7e5659d2`   | [5edb8bcee6](https://github.com/agentydragon-agent/ducktape/commit/5edb8bcee6f2ae7100231c57de1f72f4a71330b0) |
| M: strict behavioral publication   | `agent/jsplain-9fd3b9-7-lane471`  | `7d7e5659d2`   | [15cd317b01](https://github.com/agentydragon-agent/ducktape/commit/15cd317b012b723b0162b3787189b9af8d3d9139) |
| S: additional trace test only      | `agent/jsplain-9fd3b9-18-lane507` | `2b6ecb2892`   | [ac9d885f1f](https://github.com/agentydragon-agent/ducktape/commit/ac9d885f1f8483744f7e4ec0ec14a26a140c0a7c) |

For example, from the repository root with `agent-fork` pointing at the
fork above, fetch the branch and compare the full SHA to the tip link.
Inspect the range against its own base, then port the missing changes onto
current code. Squash merges mean ancestry alone cannot tell you what landed.

```sh
git fetch --no-tags agent-fork refs/heads/agent/jsplain-9fd3b9-13-lane495
git rev-parse FETCH_HEAD
git log --oneline 7d7e5659d2..6eb5164404
git diff 7d7e5659d2..6eb5164404 -- devinfra/js/debundle/lean
```

## How the proofs fit together

Use the single `MachineExchange.checkStepsFor?` traversal in
[Schedule](../Operations/Schedule.lean). Extend the linked step selected
for the actual pair at the successful prefix. Keep
[`linkedStep?`](../Operations/MachineLiveBindings.lean) for literals,
aliases and writable destinations. Choose the orientation by row shape
before checking. A refused crossing ends the check.

1. **Regions.** `MachineRegionExchange` checks independent array
   literals for distinct IDs and that both regions (`id + 1`) are in
   the linked heap. Use `afterPrefix` even if the prefix suspended. For
   an element read `[x]`, orient the reader on the right, require the
   last prefix write to initialize the very same allocated cell, then
   use `afterSeed`. Use symmetry for the reverse order. Keep cases 15,
   16, 18 and 20 and the refusals 17, 19 and 21 in `machine_exchange_test`.
2. **Registration.** Use `MachinePrivateReset.pair?` for both orders of
   a private reset and a call. Retain the empty-prefix, short-budget
   check (case 13). Adapt the pair proof to the current linked start;
   omit the branch's extra `check?` traversal. The range starts **after**
   `c94a3dc4ee` and includes `6301dad0cb` and the `17-reset` tip
   `71a33ff1fe`. Earlier registration work landed in #26631 and #26637.
3. **Calls.** Use `KeptCrossing.step?` and its frame proofs for a
   constant call and live alias across independent writes after suspension
   (case 10). Protect the closure binding and every read in the summary.
   Reject a rebound or non-callable callee and a conflicting writer.
   The `15-lane496` tip `b3628ee643` is already in this range. Reuse
   today's shared stepping laws.
4. **Publication.** `CheckedSchedule.prepareStartup` shares the saved
   proof between startup and publication. Carry the checked family to
   the reinstalled files,
   including behavioral layouts. Require the same display, every
   admitted world and every original budget (including 0 and 1),
   before jobs and through FIFO drain, with all modules' public cells.
   Keep `strictSource`'s separate normal startup witness and `.allOutcomes`
   requirement. A bare `.script` is insufficient. Preserve preview at
   its actual strength and refuse strict publication without output
   when evidence is missing.

The trace test can land independently. It checks that budgets 0 and 1
identify the first original row, a later `ReferenceError` identifies the
second, and a reversed schedule cannot explain the trace.

## Verify the integration

An [earlier combined run](https://app.buildbuddy.io/invocation/6b948fc9-9f68-4107-a2a6-c68fcd5b1683)
passed 24 exchange cases, 26 realizability cases and the startup transfer
axiom audit. That experimental worktree was never pushed. The new port
passed [exchange and corpus tests](https://app.buildbuddy.io/invocation/3dc4be76-0e2a-4319-848a-fcf157ddad81)
and [staged registration and proof checks](https://app.buildbuddy.io/invocation/8f6fef9b-ccc4-4be2-9475-d3264748dfdc).
Rerun these controls when tightening publication:

```sh
p=//devinfra/js/debundle/lean/operations
bbr test "$p":machine_exchange_test "$p":corpus_realizability_test \
  "$p":operations_machine_exchange_axioms_test "$p":operations_startup_transfer_axioms_test
bbr test "$p":machine_literal_script_test "$p":certified_startup_test \
  "$p":machine_literal_budget_test "$p":machine_literal_budget_axioms_test \
  "$p":preview_receipt_axioms_test "$p":operations_graph_trace_test
```

## Avoid duplicate work and proof loss

- **Do not apply** `agent/jsplain-9fd3b9-11-lane509`
  ([2a239cf8b9](https://github.com/agentydragon-agent/ducktape/commit/2a239cf8b9c991e036a4f9ee601b81f8b9f82fc2)).
  Removing [`MoveProof.holds`](../Operations/LegacyHolds.lean) at that
  point loses claims for behavioral and preview layouts without a checked
  machine family. Preserve `.endings` and `.upToStop` where promised.
  The specific throw and stop proofs (#26679) and physical preview receipt
  (#26680) cover only part of this work.
- **Already upstream:** literal writes (#26671), declared phase imports
  (#26672), constructor argument frames (#26676), receiver preparation
  (#26677), shared pivot recognition (#26678), record frames (#26681),
  property rotations (#26682) and removal of serial planning (#26688).
  Check the landed code before reviving an older branch.
- **Separate open work at this snapshot:** [browser import maps](https://github.com/agentydragon/ducktape/pull/24225),
  [Window getters](https://github.com/agentydragon/ducktape/pull/24473),
  [parse cache](https://github.com/agentydragon/ducktape/pull/24690),
  [Date.now](https://github.com/agentydragon/ducktape/pull/24754),
  [Node console inspection](https://github.com/agentydragon/ducktape/pull/24972)
  and the [team retrospective](https://github.com/agentydragon/ducktape/pull/25781).
  These are independent of the proof integration above.
