# Scaling the schedule check to most of a main chunk

Goal (owner, 2026-12-05): the Tana Lean spec (gaffer `tana/re/web/78d928dca7/operations/`) should eventually cover most of
Tana's main chunk, ~9.7k units, in one batch run that stays well under the 5-minute run target. Proofs are not weakened.

Paths relative to `devinfra/js/debundle/lean/`.

## What to measure now

The [schedule checker](../../ARCHITECTURE.md#which-schedule-check-to-call)
can compare whole orders and share a [checked prefix](../ALGORITHM.md#composition-of-exact-rows).
Record which proof ran. Count row evaluations separately from explicit
script positions and measure [complete entries](../../integration/library_splits/PLAIN_COST.md#repeating-the-measurement)
before attributing elapsed time to crossings.

## Historical pivot checker (2026-12-05)

- `checkSchedule` (`EsmSplit/CoreJS/LinkedPivotCertificate.lean`) matches the candidate order left to right, like
  insertion sort. Each step pulls the next requested unit (the pivot) forward past the not-yet-placed block `crossed`,
  checked against the prefix already placed. The steps' `Agrees` proofs chain by transitivity. The number of pivots is
  unbounded.
- One step is `runUnits_pivot` (`EsmSplit/CoreJS/Move.lean`): `pre ++ [pivot] ++ crossed ++ suffix ≃ pre ++ crossed ++
[pivot] ++ suffix`, given that the pivot commutes with each crossed unit under the prefix's state predicate.
- Capture groups (a local group `G` and its later initializer `b`) are the one non-pairwise case: `checkGroup?` rotates
  them as a unit.
- **Cost.** Work is proportional to the number of inverted unit pairs, plus a window rescan per step (captures and
  regions). That is quadratic in the units moved. It is not yet visible: on a 151-owner / 497-unit batch the schedule
  check was ~1.5% of a 15 s run (2026-12-05).
- **Precision limits beyond cost.**
  - Only reorders provable one adjacent swap at a time are accepted; capture groups are the exception.
  - The left-to-right decomposition fixes the state each swap is checked in, so another decomposition might accept a
    reorder this one refuses. No such case has been observed.

## Measure first

- **(a)** Re-time the real Lean spec as it grows (`lean-perf`'s `run_spec.sh`, placement from gaffer
  `//tana/re/web/78d928dca7/operations:placement`), recording the phase split.
- **(b)** A synthetic stress batch: every top-level unit of a main chunk as its own module, plus a large reorder. It
  measures cost only and says nothing about real-spec correctness. It is a `manual` + `bench` target. Don't derive it
  from the Rust-era Tana spec, which the owner does not trust.

Act once the schedule check's share grows with spec size.

## Options, cheapest first

1. **Window-capture caching.** Maintain the crossed window's captures and regions incrementally across pivots instead of
   rescanning them per step. No proof change.
2. **Block footprint summaries.** Check the pivot against the merged footprint of `crossed`, served by prefix or segment
   structures over the remaining schedule. For disjointness-style conditions this is exact. One lemma converts "disjoint
   from the union" into `runUnits_pivot`'s per-unit premise.
   - Caveat: parts of today's check are state-dependent (`KeptPivot ready pre crossed …`, `pivotFrameOk`). Where they use
     prefix context, a static summary is coarser and may refuse moves that pass today. Measure the refusal delta on
     Excalidraw and the Tana spec before switching.
3. **Block moves.** Move a module's run of units as one block (block-crosses-block) instead of unit by unit. This
   generalizes `runUnits_pivot` from a single pivot to a list. Cost drops toward modules² and composes with 2.
4. **Dependency order (trace equivalence).** Build the conflict graph (an edge for every conflicting footprint pair,
   indexed by address), then accept a candidate order that keeps every conflict edge's direction. The meta-theorem: two
   linear extensions of the same sound conflict order give equal runs.
   - This makes the check near-linear and removes the decomposition dependence.
   - Cost: a new core theorem. The state-dependence caveat from 2 applies more strongly. Capture groups and throw/stop
     relations (`Strength`, `Res.violated`) need treatment inside it.
   - This changes the proof architecture: it needs an owner-reviewed design first.
5. **Parallelism.** Within one step, the per-crossed-unit checks are independent. With 2 or 4, nearly all checks become
   independent, and Lean `Task`s apply. The proofs compose regardless of evaluation order. Parallelism divides the
   constant, not the growth, so do it after 1–4. Mind memory: wyrm2 has ~20 GB free.

## Order

Measure (a)/(b) → 1 → 2 (with its refusal-delta check) → 3. Write a design for 4 only if 1–3 are not enough. 5 comes
alongside whichever lands.
