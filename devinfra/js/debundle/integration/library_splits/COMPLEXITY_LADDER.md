# Public placement ladder

## What the libraries measure

Can a verified debundler recover useful modules and names
from minified production bundles at practical cost? The libraries are test
cases for that question. The author supplies the intended split. We need
neither an automatic placement strategy nor a decision procedure for
reordering arbitrary JavaScript.

For each full bundle, record the requested split, the implementations
recovered outside the catchall, the names restored, the certified behavior
and the time and memory required. Report the first barrier to further
recovery: a selector that failed to identify its target, an invalid move
with a counterexample, a missing proof or model operation, or a resource
limit. A refusal alone does not establish that a move changes behavior.

A successful consumer run tests practical usability and can reveal a
modeling error. The proof relating input and emitted output supplies the stated
guarantee. Report both, including checks that failed.

## Library standard

Recover the original JavaScript or TypeScript module tree as closely as the
surviving code allows. Follow the upstream directory structure and keep each
file's implementations together. A re-export alone does not recover a definition.

Each rung tests the full user workflow: start with the minified bundle and
checked-in YAML, run the public CLI, load the emitted entry and use the
library as a consumer. The harness may prepare the input and compare results.
Leave selector resolution, dependency checks and emission to debundle.

The ladder is for end-to-end tests and evaluations only. Whenever a rung
reveals a bug or missing feature, give it a separate unit test with a small,
standalone fixture independent of the package. Exercise the affected component
directly. Keep the regression assertions out of the library test.

1. **Use one minified workload per library.** Pin the complete release bundle
   or minify the complete upstream entry with a pinned build. An unminified
   companion can help diagnose a failure. Retire the duplicate test once the
   minified case works.
2. **Write and commit the YAML.** Consult source maps and upstream code to
   understand the bundle. Write `config.yaml` and the module specs by hand.
   Do not generate specs from source maps, even as a one-time step.
   Run [Debundle](../../cli/README.md#moves-from-authored-selector-ownership)
   on the bundle with `--spec-config`, `--modules-root`, the chunk bindings and
   an explicit renaming mode. Prefer `--renames=off` to isolate the behavior
   of a split. Use `--renames=on` when the test also exercises name recovery.
   Declare the deployment assumptions. The split must work
   without source maps, upstream sources, a generated operation log or a
   package-specific program deciding placement or names.
3. **Write [portable selectors](../../docs/selectors.md).** Use the smallest
   distinctive `source_matches` pattern that selects the intended implementation.
   Anchor it on stable properties, literals or relationships to other bindings.
   Leave incidental code open with holes such as `EXPR` or `STMT_LIST`. Give
   captured bindings meaningful names. Avoid minifier spellings, ordinal lists
   and copies of long function bodies. Validate against the exact pinned input;
   review each new pin even when the selectors still match.
4. **Exercise the public entry.** For [new real bundles](../../README.md#getting-started),
   require a split accepted with `--equivalence-only`, reachable from the
   emitted entry, and matching public behavior on the original and split
   bundles. Keep existing certified startup tests as separate controls.
   Report a refusal or placement preview separately.
   Keep exact file counts and ownership assertions out of the consumer test.
5. **Measure recovery separately.** Compare against the pinned upstream tree
   and report where the implementation diverges and why. Source maps can
   supply independent evidence for this comparison. Count contributing files
   only, and distinguish bundler helpers from upstream definitions.

For example, if upstream defines a helper and two functions in one file, look
for those three definitions together in the debundled output. Record members
left in the entry, spread across output files, or mixed with code from other
upstream files. This comparison tolerates renamed bindings and generated
import/export glue. For a partial bundle, identify the upstream files that
actually contributed code and mark uncertain origins as unknown. A consumer
test checks that the split still runs; source-file recovery is a separate result.

Retrier is a behavioral smoke test. Its one upstream implementation file gives
it no inter-file boundary to recover.

See the [ordinary CLI workload cohort](WORKLOAD_COHORT.md) for the four pinned
libraries, Acorn consumer projections, and corpus checkpoints.
The [Zod v3 locale split](ZOD_V3_STATIC_GRAPH.md) records the separate
boundary for an unbundled static graph exercised through its public entry.

## Original source files by package

| Upstream release                                                                                              | Source files | Counted upstream paths                                                                             |
| ------------------------------------------------------------------------------------------------------------- | -----------: | -------------------------------------------------------------------------------------------------- |
| [Retrier 0.4.3](https://github.com/humanwhocodes/retry/tree/e4cd0fc1148c51de3df40ff8b40f975f5cabf6c9/src)     |            1 | `src/retrier.js`                                                                                   |
| [Acorn 8.19.0](https://github.com/acornjs/acorn/tree/0e0ece7cc7202624d4aca531be4b515b0114b5d0/acorn/src)      |           26 | `acorn/src/`, including the CLI and five generated Unicode tables                                  |
| [semver 7.8.6](https://github.com/npm/node-semver/tree/b37b033b585ad5e575afeccadb426ea41bc6cea4)              |           50 | `index.js`, `preload.js`, and JS under `bin/`, `classes/`, `functions/`, `internal/`, `ranges/`    |
| [D3 Shape 1.3.7](https://github.com/d3/d3-shape/tree/v1.3.7/src)                                              |           52 | `src/`                                                                                             |
| [D3 Array 3.2.5](https://github.com/d3/d3-array/tree/v3.2.5/src)                                              |           61 | `src/`, including the public index                                                                 |
| [Zod 4.6.7](https://github.com/colinhacks/zod/tree/b500a2ee95134f81d74da7911d7378dd2853d042/packages/zod/src) |          125 | `packages/zod/src/`, including v3, v4, Mini, and locales                                           |
| [lodash-es 4.18.1](https://github.com/lodash/lodash/tree/d85490ebfb8f49ddc1eab84892aa33a3ef547894)            |          644 | Root `*.js` modules in the published ES module release                                             |
| [Excalidraw v0.18.1](https://github.com/excalidraw/excalidraw/tree/v0.18.1)                                   |          396 | `excalidraw-app/` (34), `packages/excalidraw/` (342), `packages/math/` (14), `packages/utils/` (6) |

The source-file column counts JS, JSX, and TypeScript files (including TSX) in the listed release paths. It excludes declaration files, tests (including colocated `*.test.*`, `*.spec.*`, and `packages/utils/test-utils.ts`), mocks, snapshots, and benchmarks. These counts describe the upstream source tree. Tree-shaking and entry-point selection can omit some of those files from a particular bundle.

## Strict checks on complete bundles

Each test starts with a complete minified bundle. It runs Debundle with
the checked-in YAML and requires certified startup and matching consumer
results.

```sh
p=//devinfra/js/debundle/integration/library_splits
bbr test --test_output=all \
  "$p:semver_split_test" "$p:operations_d3_shape_test" "$p:acorn_split_test" \
  "$p:operations_d3_array_test" "$p:operations_marked_test" "$p:zod_split_test" \
  "$p:operations_d3_polygon_test" "$p:operations_yaml_test" "$p:operations_colord_test"
```

### Recovery by library

An owner is a module requested by the handwritten YAML. A contributor is an
upstream file that supplied code to this bundle. Count the surviving
implementations in their requested files; count runtime helpers, forwarding
exports and namespace registrations separately. Tree-shaken files are outside
the denominator.

| Complete bundle                 | Input bytes | Requested → realized                                 | Public consumer                                      |
| ------------------------------- | ----------: | ---------------------------------------------------- | ---------------------------------------------------- |
| [Acorn 8.19.0](acorn/)          |     122,054 | 446/446 implementation and data units in 25 owners   | Parse AST and syntax errors                          |
| [colord 2.9.3](colord/)         |       5,868 | 31/31 initializers in ten functional groups          | Convert colors; install a parser once                |
| [SemVer 7.8.6](semver/)         |      29,296 | 47/47 package factories in their respective owners   | Parse versions and evaluate ranges                   |
| [D3 Shape 1.3.7](d3_shape/)     |      30,630 | 151/151 implementation units in 52 owners            | Draw curves, slices and symbols; stack data          |
| [D3 Array 3.2.5](d3_array/)     |      17,259 | 108 bindings in 61 owners                            | Sort, group, bin and intersect data                  |
| [D3 Polygon 3.0.2](d3_polygon/) |       1,358 | Eight functions in six owners                        | Compute hull, area and containment                   |
| [Marked 18.4.0](marked/)        |      56,581 | 125/125 units moved; 27 retained in the public entry | Render block and inline Markdown                     |
| [yaml 2.9.1](yaml/)             |     103,834 | 249/249 implementation units in 71 owners            | Parse, stringify and round-trip                      |
| [Zod 4.6.7](zod/)               |     462,048 | 1,070/1,070 executable units in 97 owners            | Validate, localize issues and round-trip JSON Schema |

**Acorn.** The [minified output audit][minified-audit] followed esbuild and
Rollup mappings to one home for each of 446 body units: 441 in 20 handwritten
source files and five generated Unicode tables. The CLI source is absent from
the bundle. Only the final export list remains in the forwarding entry.

**colord.** The [output AST comparison][ownership-replay] matched every original
initializer to exactly one of the ten owners, ignoring only literal spelling
and source positions. Five export selectors and 26 private names select the
implementations. The eleventh module contains four imports and the export list.
The groups describe the code on this pin; their correspondence to original
upstream files is unmeasured. The [consumer](colord/colord_test.mjs) exercises
conversion and registration through both format detection and construction.

**SemVer.** The [same audit][minified-audit] found each factory body in its
own module, including the package index. The separate runtime holds nine
esbuild helper units. The public entry keeps the conversion/call, default alias
and export list. Three of the 50 upstream files do not contribute to this pin:
`bin/semver.js`, `classes/index.js` and `preload.js`. The recovered bodies
retain their CommonJS wrappers.

**D3 Shape.** The [source-map comparison](d3_shape/README.md#ownership-measurement)
matches all 151 units to 51 Shape implementation files and one Path file.
The [physical output check](https://app.buildbuddy.io/invocation/87e1279c-4cd0-408d-b0b0-488d73d80667)
found the 132 bindings in those owners and verified all 51 public aliases.
Both upstream package indexes and the output entry only forward exports.

**D3 Array.** The [upstream index comparison](d3_array/README.md#recovery-on-this-pin)
matches all 79 public aliases across 57 groups. The 61 requested paths match
60 Array implementation files and internmap; the [physical check][array-polygon]
found all 108 bindings in those owners. The four private-only groups
(`array`, `constant`, `identity`, `number`) and the homes of private helpers
are inferred from source and call sites; the published ESM has no map.
Inlined functions stay with their callers. The entry retains the public exports.

**D3 Polygon.** Five public export selectors and three private binding selectors
place the eight functions in the six non-index source groups: area, centroid,
contains, cross, hull and length. The seventh upstream file is a forwarding
index. [All eight function bodies match the input syntax trees][array-polygon] at the
requested owners, including three functions in `hull`. [The consumer](d3_polygon/polygon_test.mjs) checks hull order, area,
perimeter, centroid and containment.

**Marked.** The [physical output and source-map check][minified-audit] matches
all 151 body units to the 11 contributing TypeScript files. Ten owners hold
125 units; the entry retains 26 bodies from `src/marked.ts` plus the final
export list, which has no mapping anchor of its own. The [public consumer](marked/README.md)
compares block and inline HTML.

**yaml.** Of 73 positive-byte esbuild inputs, 71 have [implementation
owners](yaml/README.md#recovery-on-this-pin). The [independent audit][ownership-replay]
matched each of the 249 units to its sole mapped path and checked the physical
body count in each owner. Six units of bundler setup occupy the public and CST
namespace modules (four and two units). The entry keeps its default binding
and export list. Together these account for all 74 emitted modules.

**Zod.** The [source-map audit](https://app.buildbuddy.io/invocation/5d724244-11b6-4fc3-9d0c-5c68f1ad2fe5)
attributes 1,068 units to 95 distribution files, including namespace
registrations and forwards. The other two units form the bundler runtime.
The classic schemas file needs two owners: its registration runs earlier than
its implementations. The 64 [locale owners](zod/MULTIFILE_LAYOUT.md#ownership-on-this-pin)
comprise 61 translations (128 units), two deprecated forwards and the namespace
registration. The entry retains only the export list; no catchall remains.

[array-polygon]: https://app.buildbuddy.io/invocation/95b93bb1-6fd4-4a7a-a9f0-6c2badf63f04
[minified-audit]: https://app.buildbuddy.io/invocation/127d5fb6-4646-4db5-9e0b-de04323b3d32
[ownership-replay]: https://app.buildbuddy.io/invocation/5da4071d-eccf-42d7-9f05-d8afc5f3b728

**Assumptions and revisions.** The [integrated run](https://app.buildbuddy.io/invocation/792b63f7-ecf6-4b18-ad84-12fb43b68b25)
passed the nine strict targets above at `1c17a10249f6`. The library fixtures
are unchanged at `f3ef82896b73`; this includes colord and yaml since their
ownership audit on `aaf512061371`. The Node comparisons sample public behavior
in the original and emitted entries. The Acorn, SemVer, Marked and D3 physical
output audits ran on `f3ef82896b73`. No requested implementation in these
nine accepted layouts was refused. The source-attribution limits for colord
and D3 Array remain.

All nine runs assume stable ECMAScript intrinsics. SemVer also assumes native
`Object.freeze` and `typeof process === "undefined"`. Zod's [conditional
certificate](https://app.buildbuddy.io/invocation/371fa7c5-72aa-421e-a39b-f323278524f2)
adds stable ECMAScript global bindings, native `Object.freeze`, a Node error
realm, string compilation, absent `navigator` and initially absent Zod global
configuration and registry. With the ECMAScript premise alone, Zod reference
startup stopped at `Error.captureStackTrace`. Colord, D3 Polygon and Zod run
with renames off; the other six enable the CLI's rename contract.

[Lodash](lodash/README.md) still stops during startup. Its separate preview
compares public behavior but cannot count as a certified split.

The sections below include historical runs with direct JSON moves.

### Trying adjacent releases

We ran the same minifier and consumer against the preceding releases.
Each first attempt identified one unmatched selector. The following edits
recovered the older versions with certified startup:

- [Acorn 8.18.0](https://app.buildbuddy.io/invocation/a6f5644c-4bda-4859-af1e-509ec4a4c503):
  omit the ten-line `keywordOpAt` selector in `parseutil.yaml`. The older
  implementation lacks that helper. Both versions split into 25 source groups.
- [SemVer 7.8.5](https://app.buildbuddy.io/invocation/a37c8c91-7d4b-4fc6-9fb6-ffec439e0493):
  omit `internal/trim-comparator-whitespace.yaml` and its import order entry.
  The other 46 factory selectors still matched, although 41 minified
  factory names changed.
- [D3 Shape 1.3.6](https://app.buildbuddy.io/invocation/99a439f1-882f-4f4a-a454-3981770cc573):
  the first comparison in `offset/diverging` changed from `>=` to `>` in
  1.3.7. The [current selector](d3_shape/modules/main/offset/diverging.yaml)
  leaves that test open and anchors on the loops and negative branch.
  It covers [both versions](https://app.buildbuddy.io/invocation/f2086af4-a3d5-4368-beae-14dd22f71513).
- [yaml 2.9.0](https://app.buildbuddy.io/invocation/31256ae9-1c2c-4b3b-9076-468176f54787):
  the line-folding helper changed its name and regex setup. Matching
  the call from `plainValue` lets the same selectors cover both releases.

These are paired observations with esbuild 0.28.2. Each split was compared
with its own original. We did not test a different minifier or predict
whether the selectors will work on a future release.

## Debundle CLI on two full package entries

### Before top-level `var` support

At `4b6b4fce91`, both unsplit entries passed their Node API checks.
The debundle CLI rejected both while constructing the initial state,
before applying a move or writing any modules. **Upstream files recovered: 0 in each package.**

| Input                                                                                                                | First upstream file requested                                                                                                                                                                                                                                                                                                                              | First blocker                                                                                                                     |
| -------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Acorn 8.19.0, published `dist/acorn.mjs` (234,658 bytes, 444 units)                                                  | [Unicode identifier continuation table](https://github.com/acornjs/acorn/blob/0e0ece7cc7202624d4aca531be4b515b0114b5d0/acorn/src/generated/astralIdentifierCodes.js), unit 0 in [the historical move request](https://github.com/agentydragon/ducktape/blob/d3e2a6c8/devinfra/js/debundle/lean/integration/library_splits/operations_ladder/acorn.json)    | Unit 0 is `var astralIdentifierCodes = […]`. Both the declaration kind and the array initializer exceed the supported move rules. |
| semver 7.8.6, complete CommonJS `index.js` bundled as ESM by esbuild 0.28.2 (47 input files, 70,852 bytes, 50 units) | [Internal constants](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/constants.js), unit 2. [The move request](https://github.com/agentydragon/ducktape/blob/bf3c84b36d/devinfra/js/debundle/lean/integration/library_splits/operations_ladder/semver.json) puts its two bundler helpers in `runtime.mjs` first. | Unit 0 is `var __getOwnPropNames = Object.getOwnPropertyNames`. Selecting only the constants wrapper also fails at unit 0.        |

The CLI reports `unsupported source unit 0` for both entries. It [summarizes every input unit](../../checker/Checker/Move.lean) before checking a move. Picking a different first file therefore cannot bypass this refusal.

The [diagnostic runs](https://app.buildbuddy.io/invocation/c190fa7f-b6cd-403d-b05a-0a8786fa4d8e) isolate three boundaries:

- **Declaration kind.** Moving `var n = 1` fails. The same move with `let` or `const` succeeds.
- **Acorn's array.** Even `const chars = [1]` and `const chars = []` fail. Recovering the Unicode table requires preserving one initialized array and its identity across imports.
- **semver's runtime.** In a diagnostic copy of just the two helpers and the constants wrapper, changing the three top-level declarations to `const` lets the checker reach scheduling. Moving the wrapper alone would put it before its helper and is refused. Moving the helpers first, then the wrapper, emits three modules. Node saw the same constants as in the unsplit control, and two calls to the split wrapper returned the same object. This result covers only the modified three-unit input.

### Time to publish an accepted split

| Accepted input                                                                     |   Input size | Moves | Emitted files | Median wall time |    Min–max |
| ---------------------------------------------------------------------------------- | -----------: | ----: | ------------: | ---------------: | ---------: |
| [Retrier 0.4.3](retrier/README.md#operations-split), complete published ESM entry  | 13,779 bytes |     1 |             2 |           315 ms | 286–357 ms |
| semver diagnostic above, three declarations changed to `const` plus a local export |  1,490 bytes |     2 |             3 |           286 ms | 263–307 ms |

Measured on Linux x86-64 (AMD Ryzen 9 9950X3D) at `9053d98ad9`.
After one warm-up per input, each case ran 12 times, one process at a time,
alternating which case ran first. Each invocation used a fresh output path.
All 24 timed runs returned `accepted` and published the expected files.
`perf stat -e duration_time -- …/operations entry.mjs moves.json fresh-out`
measures from CLI launch through parsing, checking, and publishing JavaScript.
Bazel builds, input preparation, and separate Node consumer checks run outside
that interval. Larger successful splits will need their own measurements.

### Acorn with retained ordinary functions

With deferred ordinary functions retained, the full Acorn entry gets past
`getOptions(opts)` (unit 41). Its next refusal is unit 297, a top-level
`for` loop that initializes Unicode data. The loop head declares module
bindings `i` and `list` with `var`, and its body declares `ecmaVersion`.
The full request still publishes zero files.

A diagnostic prefix keeps units 0 through 42, ending at `pushComment`, and
adds `export { getOptions };` for a Node consumer. The original Acorn move
emits `entry.mjs` and `generated/astralIdentifierCodes.mjs`. Node observed the
same options and callback results from the original and emitted prefix.
Calling `getOptions()` twice warned only once in each layout, exercising the
write to the retained `warnedAboutEcmaVersion` binding.

| Accepted input                              |   Input size | Moves | Emitted files | Median wall time |      Min–max |
| ------------------------------------------- | -----------: | ----: | ------------: | ---------------: | -----------: |
| Acorn units 0–42 plus the diagnostic export | 29,154 bytes |     1 |             2 |           818 ms | 633–1,149 ms |

All 12 runs published the split using the timing procedure above with one
warm-up and fresh output paths. The measurement excludes the separate Node
consumer.

### With top-level `var` support

Replaying the first-file requests at `2fbeb790bd` gets past both packages’ initial
`var` declarations. Acorn first refuses unit 41, the function declaration
`getOptions(opts)`. semver first refuses unit 49, `export default require_index();`,
the final unit. Both full entries still recover zero upstream files.

To isolate what now works, take the original declarations from the start of
each pinned input, append the named export below, and use the first-file
move request. No initializer or declaration kind changes.

| Original declarations retained                              | Export added for the consumer       |  Input size | Moves | Emitted files | Median wall time |    Min–max |
| ----------------------------------------------------------- | ----------------------------------- | ----------: | ----: | ------------: | ---------------: | ---------: |
| Acorn unit 0, the generated Unicode table                   | `export { astralIdentifierCodes };` | 1,286 bytes |     1 |             2 |           303 ms | 285–317 ms |
| semver units 0–2, the bundler helpers and constants wrapper | `export { require_constants };`     | 1,510 bytes |     2 |             3 |           299 ms | 283–395 ms |

Using the same 12-run timing procedure above, all 24 splits succeeded. Node
compared the full Unicode table with the original and verified that the entry
and the extracted module shared one array. For semver, the emitted wrapper returned the same
constants as the original and returned the same object on repeated calls.

### Full semver split

With default-export expressions supported, the unchanged full semver entry
accepted [four moves](https://github.com/agentydragon/ducktape/blob/c2900a608f/devinfra/js/debundle/x/split_proof/integration/library_splits/operations_ladder/semver.json). Units 0–1 become the shared
bundler runtime. Units 2–4 recover [`internal/constants.js`](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/constants.js),
[`internal/debug.js`](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/debug.js),
and [`internal/re.js`](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/re.js).
The regex module imports the other two. Moving it first would exchange the
initialization calls at units 3 and 4, which the checker refuses.

The complete 70,852-byte input accepted both layouts at `d73adf069e`.
All 24 timed runs passed the Node checks. Measurements use the same host and
12-run procedure above.

| Moves | Upstream files recovered                                       | Emitted files | Median wall time |      Min–max |
| ----: | -------------------------------------------------------------- | ------------: | ---------------: | -----------: |
|     2 | `internal/constants.js`                                        |             3 |           888 ms |   795–998 ms |
|     4 | `internal/constants.js`, `internal/debug.js`, `internal/re.js` |             5 |           953 ms | 774–1,080 ms |

### Recovering all 47 bundled semver files

The [48-move request](https://github.com/agentydragon/ducktape/blob/bf3c84b36d/devinfra/js/debundle/lean/integration/library_splits/operations_ladder/semver.json) places each bundled upstream file
in its own module at the corresponding `.mjs` path, including `index.mjs`.
Two generated helpers go into `runtime.mjs`. The public `entry.mjs` imports the
modules in evaluation order and calls `require_index()` once for its default
export. The output keeps esbuild's CommonJS wrappers. The published package
also contains `bin/semver.js`, `classes/index.js`, and `preload.js`, which the
bundler never includes in this entry.

`classes/range.js` and `classes/comparator.js` require each other inside their
wrappers. Move both units into `classes/comparator.mjs` first, then move the
range unit from there into `classes/range.mjs`. Both intermediate moves preserve
the public entry's exports. Keeping a side-effect import when the last named
reference moves preserves the registration order.

The contexts start with standard ECMAScript intrinsics, native
`Object.freeze` and no `process` binding. The CLI receives these assumptions
explicitly. The certificate does not cover startup with the outer Node
process's environment. The package consumers run independently of the proof.

The first initializer reads `Object.getOwnPropertyNames` and saves the function.
The CommonJS helper later invokes it as `__getOwnPropNames(cb)`. The split
preserves the initial read in execution order and the later call through the
same binding with the same argument. This move requires no assumption about
which names the function returns. In a CoreJS probe that supplies an opaque
identity for `Object`, evaluation returns `unknown` at the property read,
before the call. The Node test exercises the helper with the real built-in.

At planner commit `9046f1de2c`, the full 48-move CLI run took **2,117 ms median**
(1,323–2,964 ms across 12 runs after one warm-up). Each run read the
unchanged 70,852-byte bundle and published 49 modules to a fresh directory.
All 12 outputs passed the separate Node ownership and behavior checks.

## D3 Shape 1.3.7

The [hand-written YAML](d3_shape/) groups the minified package by upstream
file. The [runner](operations_ladder/d3_shape.mjs) bundles the complete entry
with D3 Path, calls Debundle and exercises the public API. See the
[ownership comparison and replay instructions](d3_shape/README.md).

## Excalidraw v0.18.1

| Input                                                                            | Debundle CLI result                                                                                                                                                                                                                      |
| -------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Published editor entry, `dist/prod/index.js`                                     | Moving the four declarations from `editor-jotai.ts` produced no files. Static graph discovery reached the bare import from `react` and requires a relative module request.                                                               |
| [Ducktape browser demo](../excalidraw/app/main.js) bundling the published editor | Moving the renderer's `strokeEllipseWithRotation` helper (unit 1486) produced no files. The graph checker refused the 802,981-byte entry because it contains dynamic imports or `import.meta`. The first metadata use occurs in unit 23. |

Use the existing `//devinfra/js/debundle/integration/excalidraw:bundle` target for the
browser workload and compare recovered paths against v0.18.1 upstream source.
The [browser demo replay](https://github.com/agentydragon/ducktape/pull/21029)
checks the unchanged nine-module static graph. Its first metadata expression
is `import.meta.env`; the selected renderer helper contains no metadata read.

## Historical placement results

This table records historical outcomes at `5185a1aa9879e260b986de8e89a3973c943355c9`.
Each request uses a complete source file and an authored placement.
[BuildBuddy run](https://app.buildbuddy.io/invocation/bc85699f-d95b-4c57-a03b-12489cd17e20)

| Source and SHA-256                                                                                                                                                                                                      | Placement, in authored import priority                                    | Ordinary CLI observation                                                                                                                                                                                                                                               |
| ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Corpus `app.js`](https://github.com/agentydragon/ducktape/blob/5185a1aa98/devinfra/js/debundle/e2e/cases/emission/catchall_export_consumer/app.js), `a7d9a6392dcb7d12f872d2a601d78176b50eae972ef91925e7d7c4a866fe0b23` | `provider.mjs`: `#0`; entry `entry.mjs`: `#1`; order `provider.mjs`       | Compiled constructor certifies at `all-outcomes`. Published files pass disk recheck; Node sees the same namespace and the consumer prints `1`. A changed provider fails readback; a wrong owner refuses without output. The test copies this source to a `.mjs` input. |
| semver, `9a1ab71f40d915f55f3985c314a844d7686f936b1a097dd78ded2c92cf84ba44`                                                                                                                                              | `moved.mjs`: `#1`; entry `entry.mjs`: `#0`, `#2..#58`; order `moved.mjs`  | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |
| semver, same source                                                                                                                                                                                                     | `m0.mjs`: `#0..#28`; entry `m1.mjs`: `#29..#58`; order `m0.mjs`           | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |
| Acorn, `e2478dfecff35578381298798b067b66c0424057a99c4c6ddddc6f6b2fb45eee`                                                                                                                                               | `moved.mjs`: `#1`; entry `entry.mjs`: `#0`, `#2..#446`; order `moved.mjs` | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |
| Acorn, same source                                                                                                                                                                                                      | `m0.mjs`: `#0..#222`; entry `m1.mjs`: `#223..#446`; order `m0.mjs`        | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |

The library test separately checks the original bundle's public API smoke
before requesting a split. For a certified split it requires disk recheck and
the same smoke result; no library request above reached those steps. It also
tries moving Acorn's first function declaration (`#10`) and an unsafe
read-before-declaration control; both refused. These are CLI verdicts, not
diagnostic previews. `no_constructed_rule` is the first reported boundary; it
does not identify an unsupported operation, prove the placement safe, or prove
it impossible.

The first two Acorn units are `var` declarations with array initializers;
semver's are `var` declarations with member-expression initializers. Useful
next investigations are, in order: minimize a dependency-safe Acorn array
placement while testing allocation identity and order; isolate a function
declaration with its captures and later calls; then isolate a semver member
read with getter, receiver and throw controls. The full-bundle refusals alone
do not establish that any one of those constructs caused the refusal.
