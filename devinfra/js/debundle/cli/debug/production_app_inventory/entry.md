# Moving consecutive blocks out of the entry

[Trial overview and final layout](README.md) · [Chunk and stub definitions](chunks.md)

## First 500 executable units

On the modified entry graph, try 50-unit blocks or an eslint-scope-closed
subset. Drop refused units and adopt requested `importOrder` lists.

- `cdf8302bfa` — unit 50 would assign to an import. Blocks 2–7 needed
  cyclic static requests. Moving 492 closed units together hit two
  `may throw ahead` refusals (opaque factory calls crossing an effect),
  then a cycle. In blocks, the first 50 passed. The second needed an entry
  import absent from the static closure. That discrepancy was not investigated.
- `eb16667a34` — first 15 attempts per mode mostly discarded retained
  declarations (`unsupported unit N`). Plain and closed blocks 1 and 2
  then hit cyclic requests.

## Forward references

`66b9d12ade` plus #21122, one entry subclass stub pending #21119.
#21146 named the bindings. A block-2 function read a hoisted block-3
declaration. Skipping block 2 left block 3 needing block 2. Closure of
the full selection did not imply closure of each block. Allowing cycles
alone would still require exposing non-public entry bindings.

| Target                       |  Refs | Eager | Span (units)               |
| ---------------------------- | ----: | ----: | -------------------------- |
| hoisted function declaration | 1,109 |     — | —                          |
| other binding                |   244 |     0 | median 2, p90 7, max 4,313 |

With forward-referenced functions pulled into earlier blocks, 4,434 of
9,708 boundaries had no earlier read of a later non-function binding.
A lazy read from an early factory initializer to a namespace object
4,313 units later left a gap of 4,314 units.

| Strategy                                                                                                                                                   | Result                                                                                                                                                                                                                                           |
| ---------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| source-order blocks of 50                                                                                                                                  | block 1 moves; block 2 cycles; cascade                                                                                                                                                                                                           |
| topological blocks (readers after what they read, ties in source order)                                                                                    | no cycles; 8 blocks / 400 units in one accepted run (170 s, 2.4 GiB), then `cannot exchange units N and M`: the reorder put a `new Map()` declaration ahead of earlier effectful units (correct refusal)                                         |
| forward blocks (source order; forward-referenced function declarations pulled into the earlier block; boundary only where no forward reference is pending) | first 420 units in 5 blocks (45 functions pulled) accepted in one run, 122 s, 2.4 GiB, no `importOrder` round trips (predicted). At stack #21134 top `e1f34954ec` (#21119, #21122, #21128): same 420 units on the unstubbed entry, 93 s, 2.4 GiB |
| forward blocks across the 4,314-unit gap as one block (also at `e1f34954ec`)                                                                               | refused: units pinned for `import()` in the gap (14: lazy component loaders, async functions, 1 class) stay in the entry, and later effectful units cannot cross them (`cannot exchange units … may throw ahead`)                                |

## Facade

`08ccaa3abf` plus #21169, cycles allowed, no stubs. Keep the 41 units
pinned for `import()` and their readers and writers (666 units total).
Move the rest via `main.mjs` in blocks of 100 without pulling functions
forward.

| Facade body                                | First refusal                                                                                                                                                                                           |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| every movable unit (9,042)                 | `cannot exchange units … may throw ahead`: units after the first pinned effectful units (lazy component loaders) would run ahead of them, since the entry evaluates `main.mjs` first. One unit per run. |
| units before the first pinned unit (1,915) | `entry exports do not resolve … extra 1`: an early factory call lazily reads a namespace object 4,313 units later, so the entry would need a new export                                                 |
| units before that factory call (425)       | `main.mjs` (425 units) and block 1 (100 units) are accepted. Block 2 is refused with `cannot exchange units … may throw ahead` (see below)                                                              |

Block 1 read functions hoisted in block 2. Moving block 2 out of the
still-evaluating facade made it an import of block 1, so its effects ran
first. Pulling the functions forward avoided that edge.

## Literal dynamic imports

`3c884a85d5` (#21184), rewritten literal specifiers, no stubs. Forward
blocks of at least 100 units, no span limit. Keep `import.meta`, computed
`import()` and transitive readers and writers (153 units). Moving a
metadata read directly still failed the original-module check.

| Selection                                          | Result                                                                                                                                                                                                                                                                                                                 |
| -------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| first 4,800 units: 6 blocks, 523 functions pulled  | accepted in one run, 80 s, 1.15 GiB. The 4,313-unit lazy span moves as one block, `import()` loaders included                                                                                                                                                                                                          |
| first 5,442 units: 12 blocks, 569 functions pulled | accepted in one run, 133 s, 1.16 GiB: **56% of the entry**                                                                                                                                                                                                                                                             |
| whole entry: 54 blocks                             | operation 13 refused: `cannot exchange units N and M; the linked state already exposes the region of unit …`, then `… may throw ahead`. The block's units would run ahead of an effectful factory call that stays in the entry, because it reads an `import.meta.url` unit lazily. ~150 s and 0.9 GiB per refusing run |

## Origin-relative URLs

`cf255fc136` (#21199 on `11050f2a87`). Both metadata reads constructed
URLs from origin-relative paths. Neither needed the original module path,
so all units could enter the forward-block layout.

| Selection                                          | Result                                                                                                                                                                 |
| -------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| whole entry: 48 blocks, 889 functions pulled       | operations 1–38 pass; operation 39 refused: `cannot exchange units 9727 and 9709; unit 9709 may throw ahead of units it follows in the source`. 292 s, 0.9 GiB per run |
| first 8,785 units: 38 blocks, 802 functions pulled | accepted in one run, 311 s, 1.48 GiB: **90.5% of the entry's 9,707 executable units**                                                                                  |

### Why operation 39 failed

Block 39 had 40 constants, 60 functions and no expression statements.
Replanning just that block as nine shorter blocks of about ten units
accepted 39a–39d (8786–8825). Moving 39e (8826–8835) failed on earlier
blocks — `cannot exchange units 8809 and 8816; unit 8825 may throw ahead`.
The accepted import lists named only earlier blocks and original providers.
ECMA-262 evaluation would keep 39c before 39d. The model instead placed
8825 (39d) before 8809 (39c).

The full refusal named 9727 and 9709. Of 9,710 input units, entry IDs
ended at 9708. The vendor stand-in was 9709. `LinkedInput.installTemplates` assigned 9710–9746 to
37 tagged-template sites. Unit 9727 was the 18th site, in a block-39 unit
with 14 sites inside a function body. Moving a reader shifted the synthetic provider relative
to other imports. The model then required commuting allocations with the
vendor. Keeping the sites in the entry blocked other initializers on the
retained arrow.

The [synthetic regression](../../tests/runtime/template_provider_first_test.mjs)
uses [two functions and a vendor tag](../../fixtures/template_provider_first/).
The old check accepted moving one but refused both (`cannot exchange units 6
and 4; unit 4 may throw ahead`), even with `--lower-all`. #21207 put
the provider first. See the [remaining import-order failure](README.md#whole-entry-peeled-2026-12-01).
