# Production app split, November 30 – December 1, 2026

**9,707 executable entry units moved into 48 workers** on the original
private Vite build, `browser-page` profile. The historical checker accepted
this layout. Original source-module boundaries and app behavior were
outside the measurement. The harness and per-chunk data stay with the
private snapshot. See the [current contract](../../SPEC.md#acceptance).

- [Chunk trials](chunks.md) — one move per chunk, real inputs vs modified
  graphs, first refusals and syntax inventory.
- [Entry trials](entry.md) — how early reads, dynamic imports and a
  synthetic template provider constrained block boundaries.
- [Profiling tools](../../../debug/operations_perf/README.md)
  · [Original log](https://github.com/agentydragon/ducktape/blob/af457db40fcf10b962a66d37e7373cdfc8d4741c/devinfra/js/debundle/cli/debug/production_app_inventory/README.md)

## Trajectory, 2026-11-30 to 2026-12-01

Selected prefixes moved front to back in one accepted run each.
Each row used a different build or layout.

| Units | Share | Enabled by                                                                             |
| ----: | ----: | -------------------------------------------------------------------------------------- |
|   420 |    4% | forward blocks over devel with #21114–#21122 (#21151)                                  |
| 4,800 |   49% | dynamic-import step 3, units with literal `import()` move (#21184)                     |
| 5,442 |   56% | same, the whole stretch before units kept with `import.meta.url` readers (#21194)      |
| 8,785 | 90.5% | origin-relative `import.meta.url` units move (#21199; #21201)                          |
| 9,585 | 98.7% | template-object provider always first (#21207)                                         |
| 9,707 |  100% | #21207 plus merging the last four blocks (peel script); 48 unmerged blocks with #21210 |

## Whole entry peeled (2026-12-01)

Devel `3b8627f7e2` plus #21207 (template provider first) and #21208
(module and schedule diagnostics). Forward blocks, functions pulled
forward, no span limit, no stubs. The entry kept its imports and exports.

| Log                                                                                         | Result                                                                                                                                                                                                                                                                                                                          |
| ------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| whole entry, 48 blocks                                                                      | operations 1–46 pass; the first 46 blocks (9,585 units) are accepted in one run (375 s, 1.15 GiB, measured by the #21207 author on the same plan). Operation 47 refused: `cannot exchange units 9485 and 9486; unit 9506 may throw ahead`. The module order after the move is `… block 43, block 45, block 44, block 46, entry` |
| blocks 44–47 merged into one                                                                | **accepted: all 9,707 executable units in 45 workers, 337 s, 1.17 GiB**. The entry keeps its imports and export list                                                                                                                                                                                                            |
| whole entry, 48 blocks, with #21210 added (graph moves keep an importer's earlier requests) | **accepted: all 9,707 units in 48 workers, no merge, 381 s, 1.17 GiB** (377 s in the #21210 author's run)                                                                                                                                                                                                                       |

Blocks 44 and 45 had no mutual imports. Moving block 46 removed the last
entry use of block 44. Dropping that request left the entry importing
block 45 directly, reversing their evaluation order. Merging the tail avoided
the inversion. #21210 preserved earlier requests and accepted all 48 blocks.

## Timing and memory

Wall time and peak RSS for **one trivial move**. Up to six runs shared
32 cores. “Before” and “current” here are the original comparison's labels
for `cdf8302bfa` and `eb16667a34` (#21112 tip on `1810c1f664`).
The latter accepted the entry only after two stubs. A refusal still lowered
the static graph. Acceptance also relinked, published and reparsed.

| Graph                 | before: refusal                    | before: accept         | current: refusal      | current: accept                     |
| --------------------- | ---------------------------------- | ---------------------- | --------------------- | ----------------------------------- |
| entry + vendor        | median 31 s (20–50), 1.64–1.74 GiB | 116 s, 3.1 GiB         | 20–35 s, 1.7 GiB      | 87–91 s, 3.3 GiB                    |
| lazy + entry + vendor | 20–37 s, ~2.0 GiB                  | 92–134 s, 3.2–3.4 GiB  | 26–45 s, ~2.0 GiB     | 113–182 s (median 125), 3.0–3.4 GiB |
| lazy + vendor         | 13–25 s, 1.2–1.35 GiB              | 57–115 s, 1.9–2.2 GiB  | 14–33 s, 1.2–1.36 GiB | 62–99 s (median 73), 1.8–2.3 GiB    |
| import-free           | ~1 s                               | 0.65–4.4 s, 65–180 MiB | 0.2–3 s               | 0.7–3.9 s, 65–178 MiB               |

The later timing table labels its older column `1810c1f664`. Keep that
attribution distinct from the #21112 tip above. The later build included
multiple changes, including profiling work (#21124–#21141).

| Graph                 | `1810c1f664`                        | `ba1432d497`                     |
| --------------------- | ----------------------------------- | -------------------------------- |
| entry + vendor        | 87–91 s, 3.3 GiB (after 2 stubs)    | 74 s, 2.4 GiB                    |
| lazy + entry + vendor | 113–182 s (median 125), 3.0–3.4 GiB | 51–81 s (median 68), 2.0–2.1 GiB |
| lazy + vendor         | 62–99 s (median 73), 1.8–2.3 GiB    | 36–68 s (median 40), 1.2–2.0 GiB |
| import-free           | 0.7–3.9 s                           | 0.5–8.7 s                        |
