# Public placement ladder

The goal is to debundle a package so that its output files group the code roughly
as the upstream authors did. Use the package's release artifact, or build its
upstream entry point at the pinned revision. Use that revision's source tree
as the reference for file boundaries. Existing Ducktape fixtures can exercise
individual operations. Their hand-picked inputs and expected outputs do not
establish an upstream layout.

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
| [Zod 4.6.7](https://github.com/colinhacks/zod/tree/b500a2ee95134f81d74da7911d7378dd2853d042/packages/zod/src) |          125 | `packages/zod/src/`, including v3, v4, Mini, and locales                                           |
| [lodash-es 4.18.1](https://github.com/lodash/lodash/tree/d85490ebfb8f49ddc1eab84892aa33a3ef547894)            |          644 | Root `*.js` modules in the published ES module release                                             |
| [Excalidraw v0.18.1](https://github.com/excalidraw/excalidraw/tree/v0.18.1)                                   |          396 | `excalidraw-app/` (34), `packages/excalidraw/` (342), `packages/math/` (14), `packages/utils/` (6) |

The source-file column counts JS, JSX, and TypeScript files (including TSX) in the listed release paths. It excludes declaration files, tests (including colocated `*.test.*`, `*.spec.*`, and `packages/utils/test-utils.ts`), mocks, snapshots, and benchmarks. These counts describe the upstream source tree. Tree-shaking and entry-point selection can omit some of those files from a particular bundle.

## Strict checks on complete bundles

All three tests passed in the [joint run](https://app.buildbuddy.io/invocation/80fa7160-9e84-4b28-b57c-87f8b55bd336).
To repeat it:

```sh
p=//devinfra/js/debundle/lean/integration/library_splits
bbr test --nocache_test_results --test_output=all \
  "$p:operations_semver_test" "$p:operations_d3_shape_test" "$p:acorn_strict_layout_test"
```

Each layout must pass the [Operations checker](../../operations/README.md#certified-startup)
on its pinned bundle and moves. [SemVer and D3 Shape](operations_ladder/replay.mjs)
invoke `//devinfra/js/debundle/lean:operations` through the shared replay;
[Acorn](acorn_strict_layout_test.mjs) invokes it directly. The tests require
`accepted` in `certified-startup` mode, `all-outcomes` overall and coverage at
that level for every move, normal reference completion and
`candidateCertifiedNormal: true`. A placement preview cannot satisfy these checks.

- **SemVer 7.8.6:** 48 moves, 50 reference units, 49 modules. The
  [replay](operations_ladder/semver.mjs) checks all 47 bundled wrappers against
  the metafile, tracks Range as it moves out of Comparator and requires
  every move target in entry import order, even after the last named use moves.
- **D3 Shape 1.3.7:** 52 moves, 151 reference units, 53 modules per layout.
  The [replay](operations_ladder/d3_shape.mjs) checks both the authored recipe
  with `src/index.mjs` and a recipe derived from the source map with `entry.mjs`
  and full upstream paths. It checks both against bundle path comments and the
  metafile, including the implementation from d3-path.
- **Acorn 8.19.0:** 25 moves, 446 reference units, 26 modules. This is the
  [pinned](source_pins.json) 204,565-byte esbuild bundle, distinct from the
  published entry below. Composing the esbuild and Rollup maps assigns units
  0–445 to 25 source files. The public export list stays in `entry.mjs`.
  The test predicts the entry requests from input bindings and each prefix
  of this dependency-first move order before reading any output. The joint run
  retains the generated recipe as `test.outputs/moves.json`.

The proof compares modeled runs at every fuel bound under the selected
[host promises](../../operations/README.md#host-promises). Normal completion
comes from a reference run in one satisfying world and transfers to the candidate
in that world. All three use `ecmascript`; SemVer additionally requires
`typeof-undefined:process` and `native-object-freeze`, matching its
[isolated VM](entry_graph.mjs). This covers synchronous initialization,
including calls made during it. It does not certify arbitrary Node environments,
queued jobs or later API calls. The tests check source ownership, emitted syntax,
ordered providers, imported/local name pairs and sample API behavior separately.

### Acorn refusal before publication

The [negative control](acorn_strict_layout_test.mjs) changes only move 25.
Leave `var version` (441) in the entry and have the index import it from
there. Operations exits 1 without creating the output directory. The first
schedule also reorders earlier providers. With entry requests retained,
`refusal.retainedRequestsFailure` identifies the failed exchange of 441 and
442: the index builds `Parser.acorn` before the entry initializes `version`.

An independent Node reconstruction of that cycle loads all 26 modules.
The live entry export still reads `8.19.0`, but `Parser.acorn.version` captured
`undefined`. The [run](https://app.buildbuddy.io/invocation/28b7937c-2ca8-4e66-8ebf-b6cd8d9cce16)
retains both recipes as `moves.json` and `early-index.json`.

### Mutation controls after publication

These edits affect copies of accepted output. They test the readback and
consumers; the tests do not submit the copies to Operations for rejection.

- [SemVer](operations_ladder/semver_test.mjs): deleting the first bare entry
  import fails the import order check. The test parses the edit without running it.
- [D3 Shape](operations_ladder/d3_shape_test.mjs): in the authored layout,
  importing `y as x` from `./point.mjs` in `src/line.mjs` keeps the provider and
  local names. Node still loads the entry, but the line path changes and the
  binding check fails.
- [Acorn](acorn_strict_layout_test.mjs): deleting the bare import of
  `parseutil.js.mjs` or `regexp.js.mjs` in separate copies preserves reachability
  of all 26 modules, depth-first evaluation order and the Node probes. Only
  the exact entry request comparison catches each omission. Separately,
  replacing `nextLineBreak` in the whitespace provider with a function returning
  `-1` changes `getLineInfo("a\r\nb", 3)` from line 2, column 0 to line 1,
  column 3 through the live import.

### SemVer refusal before publication

The [recipe](operations_ladder/semver.json) explicitly lists Comparator's
remaining imports after Range moves out, including Range itself. This keeps
the same dependencies when the [test](operations_ladder/semver_test.mjs)
declares one extra import on move 48: the runtime requests constants.
Operations refuses to exchange units 1 and 2, with no output or startup
certificate. Adding just that import to a copy of the successful split makes
Node throw `TypeError: __commonJS is not a function` during initialization.
Constants calls the helper before the runtime assigns it.

### D3 Shape refusal before publication

On move 52 of the full source-map layout, the [test](operations_ladder/d3_shape_test.mjs)
adds one import from the wye module back to the module that builds `symbols`.
Operations refuses to exchange units 75 and 76, with no output or startup
certificate. A copy of the emitted graph with that import loads in Node.
The first six elements still match their public symbols and `symbolWye.draw`
is callable, but the last array element captured `undefined`.

The [joint run](https://app.buildbuddy.io/invocation/1438b23c-8638-4f40-b6cd-52e0092fc9b9)
exercises both refusals alongside the strict positive layouts.

## Operations CLI on two full package entries

### Before top-level `var` support

At `4b6b4fce91`, both unsplit entries passed their Node API checks.
The operations CLI rejected both while constructing the initial state,
before applying a move or writing any modules. **Upstream files recovered: 0 in each package.**

| Input                                                                                                                | First upstream file requested                                                                                                                                                                                                                                                                                                                           | First blocker                                                                                                                     |
| -------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Acorn 8.19.0, published `dist/acorn.mjs` (234,658 bytes, 444 units)                                                  | [Unicode identifier continuation table](https://github.com/acornjs/acorn/blob/0e0ece7cc7202624d4aca531be4b515b0114b5d0/acorn/src/generated/astralIdentifierCodes.js), unit 0 in [the historical move request](https://github.com/agentydragon/ducktape/blob/d3e2a6c8/devinfra/js/debundle/lean/integration/library_splits/operations_ladder/acorn.json) | Unit 0 is `var astralIdentifierCodes = […]`. Both the declaration kind and the array initializer exceed the supported move rules. |
| semver 7.8.6, complete CommonJS `index.js` bundled as ESM by esbuild 0.28.2 (47 input files, 70,852 bytes, 50 units) | [Internal constants](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/constants.js), unit 2. [The move request](operations_ladder/semver.json) puts its two bundler helpers in `runtime.mjs` first.                                                                                                            | Unit 0 is `var __getOwnPropNames = Object.getOwnPropertyNames`. Selecting only the constants wrapper also fails at unit 0.        |

The CLI reports `unsupported source unit 0` for both entries. It [summarizes every input unit](../../operations/Operations/Move.lean) before checking a move. Picking a different first file therefore cannot bypass this refusal.

The [diagnostic runs](https://app.buildbuddy.io/invocation/c190fa7f-b6cd-403d-b05a-0a8786fa4d8e) isolate three boundaries:

- **Declaration kind.** Moving `var n = 1` fails. The same move with `let` or `const` succeeds.
- **Acorn's array.** Even `const chars = [1]` and `const chars = []` fail. Recovering the Unicode table requires preserving one initialized array and its identity across imports.
- **semver's runtime.** In a diagnostic copy of just the two helpers and the constants wrapper, changing the three top-level declarations to `const` lets the checker reach scheduling. Moving the wrapper alone would put it before its helper and is refused. Moving the helpers first, then the wrapper, emits three modules. Node saw the same constants as in the unsplit control, and two calls to the split wrapper returned the same object. This result covers only the modified three-unit input.

The current runner covers semver and d3-shape. Pass a fresh absolute output
directory with an existing parent.

```sh
p=//devinfra/js/debundle/lean/integration/library_splits
bb run "$p:operations_ladder" -- "$PWD/operations-ladder-output"
```

The [runner](operations_ladder/run.mjs) checks the input hashes, runs the
public API probes, and prints each CLI verdict.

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
accepted [four moves](https://github.com/agentydragon/ducktape/blob/c2900a608f/devinfra/js/debundle/lean/integration/library_splits/operations_ladder/semver.json). Units 0–1 become the shared
bundler runtime. Units 2–4 recover [`internal/constants.js`](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/constants.js),
[`internal/debug.js`](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/debug.js),
and [`internal/re.js`](https://github.com/npm/node-semver/blob/b37b033b585ad5e575afeccadb426ea41bc6cea4/internal/re.js).
The regex module imports the other two. Moving it first would exchange the
initialization calls at units 3 and 4, which the checker refuses.

The [Node test](operations_ladder/semver_test.mjs) checks the package's public
keys, range matching, and coercion on either side of the component length
limit shared by constants and regex. It also checks that the emitted modules
and public API share the constants and regex objects.

The complete 70,852-byte input accepted both layouts at `d73adf069e`.
All 24 timed runs passed the Node checks. Measurements use the same host and
12-run procedure above.

| Moves | Upstream files recovered                                       | Emitted files | Median wall time |      Min–max |
| ----: | -------------------------------------------------------------- | ------------: | ---------------: | -----------: |
|     2 | `internal/constants.js`                                        |             3 |           888 ms |   795–998 ms |
|     4 | `internal/constants.js`, `internal/debug.js`, `internal/re.js` |             5 |           953 ms | 774–1,080 ms |

### Recovering all 47 bundled semver files

The [48-move request](operations_ladder/semver.json) places each bundled upstream file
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

The [Node test](operations_ladder/semver.mjs) obtains the expected upstream paths
from esbuild's input metafile. It compares the full declaration syntax of each
emitted wrapper with the bundle's wrapper for that path, as well as the helpers
and entry call. It also exercises the Range–Comparator cycle and checks that
the public API exposes the class objects from the reconstructed files.

Both SemVer recipes require certified startup. The full replay checks all
48 moves at `all-outcomes`, coverage of every move, normal reference startup
over 50 units and the candidate certificate. The test loads only the entry
in each fresh Node VM context. It compares the bytes reached by imports and
uses those same module instances for the binding identity checks.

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

The [52 moves](operations_ladder/d3_shape.json) recover **all 52 upstream
D3 Shape source paths** from a single 55,775-byte ESM bundle. esbuild 0.28.2
bundles the published `src/index.js` together with d3-path 1.0.9. There are
151 top-level statements before the public export list. The CLI puts each
one back in the file that supplied it. For example, `src/curve/linear.mjs`
gets the `Linear` constructor, its prototype assignment, and the curve
factory. `src/point.mjs` gets both coordinate accessors.

The 53 emitted modules comprise 51 D3 Shape implementation files, its public
`src/index.mjs` with all 51 export names, and `d3-path/src/path.mjs`.
The dependency's `src/index.js` only re-exports `path` and contributes no
statement to the bundle. The split retains the bundle's internal binding names
and generates imports and exports between the recovered files.

The [Node test](operations_ladder/d3_shape.mjs) checks the output paths
against upstream and compares each file's statement syntax with the original
bundle. Its consumers compare the split and unsplit public APIs on curves,
symbols, arcs, links, and stacks. A drawing context also checks the receiver,
arguments, and order of the calls made by a basis curve.

The replay requires certified startup under the ECMAScript host promise.
It checks all 52 moves at `all-outcomes`, normal reference execution of the
151 units and the candidate's normal certificate. The reference realm
supplies `Math.atan2`, `cos`, `sin` and `sqrt` by identity. Those member
reads do not become stability assumptions for the move proof.

The earlier CLI run took **1,407 ms median** (1,264–1,994 ms over 12 runs)
on the same Ryzen 9 9950X3D using the timing procedure above. Each invocation
read the bundle, checked the moves, and published all 53 modules to a fresh
directory. To reproduce the split and keep the files, run:

```sh
p=//devinfra/js/debundle/lean/integration/library_splits
bb run "$p:operations_ladder" -- "$PWD/d3-ladder-output" d3-shape
# Public entry: d3-ladder-output/d3_shape/split/src/index.mjs
```

## Excalidraw v0.18.1

| Input                                                                                  | Operations CLI result                                                                                                                                                                                                                    |
| -------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Published font-subsetting entry, `dist/prod/subset-shared.chunk.js`                    | Seven moves recovered all seven TypeScript implementation files bundled into its shared chunk. The four original graph files keep their names.                                                                                           |
| Published editor entry, `dist/prod/index.js`                                           | Moving the four declarations from `editor-jotai.ts` produced no files. Static graph discovery reached the bare import from `react` and requires a relative module request.                                                               |
| [Ducktape browser demo](../../../excalidraw/app/main.js) bundling the published editor | Moving the renderer's `strokeEllipseWithRotation` helper (unit 1486) produced no files. The graph checker refused the 802,981-byte entry because it contains dynamic imports or `import.meta`. The first metadata use occurs in unit 23. |

Use the existing `//devinfra/js/debundle/excalidraw:bundle` target for the
browser workload and compare recovered paths against v0.18.1 upstream source.
The [browser demo replay](https://github.com/agentydragon/ducktape/pull/21029)
checks the unchanged nine-module static graph. Its first metadata expression
is `import.meta.env`; the selected renderer helper contains no metadata read.

### Font subsetting

The four-file production graph is 1,827,315 bytes. Its largest chunk holds
two embedded Wasm binaries, their bindings and lazy loaders, and the shared
subsetting API. The [move list](../excalidraw/font_subset_operations.json)
places all 19 declarations under their original `subset/` paths.
Excalidraw publishes a source map for the development build. All seven embedded
TypeScript sources match the v0.18.1 source tree byte for byte. The placement
test aligns the two pinned builds by declaration order, kind, and references
to module bindings, then checks the emitted syntax against the production
declarations at each destination.

The [Node consumer](../excalidraw/operations_font_subset.mjs) runs the
real WOFF2 and HarfBuzz Wasm code on the package's 20,232-byte Assistant font.
The split and original produce identical bytes for two different glyph sets.
The subset for A and B is 980 bytes. The Node host supplies `window` and
`document.currentScript` to select the bindings' browser branch.

The font CLI run took **1.98 s median** (1.13–8.15 s over 12 fresh runs)
on a Ryzen 9 9950X3D after one warm-up. Timing covers the CLI through
publication and excludes the Node and placement checks. To run those checks
and keep the verified files, supply a fresh output path:

```sh
p=//devinfra/js/debundle/lean/integration/excalidraw
bb run "$p:operations_font_subset" -- "$PWD/excalidraw-font-output"
```

## Historical placement results

This table records historical outcomes at `5185a1aa9879e260b986de8e89a3973c943355c9`.
Each request uses a complete source file and an authored placement.
[BuildBuddy run](https://app.buildbuddy.io/invocation/bc85699f-d95b-4c57-a03b-12489cd17e20)

| Source and SHA-256                                                                                                                             | Placement, in authored import priority                                    | Ordinary CLI observation                                                                                                                                                                                                                                               |
| ---------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [Corpus `app.js`](../../../cases/emission/catchall_export_consumer/app.js), `a7d9a6392dcb7d12f872d2a601d78176b50eae972ef91925e7d7c4a866fe0b23` | `provider.mjs`: `#0`; entry `entry.mjs`: `#1`; order `provider.mjs`       | Compiled constructor certifies at `all-outcomes`. Published files pass disk recheck; Node sees the same namespace and the consumer prints `1`. A changed provider fails readback; a wrong owner refuses without output. The test copies this source to a `.mjs` input. |
| semver, `9a1ab71f40d915f55f3985c314a844d7686f936b1a097dd78ded2c92cf84ba44`                                                                     | `moved.mjs`: `#1`; entry `entry.mjs`: `#0`, `#2..#58`; order `moved.mjs`  | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |
| semver, same source                                                                                                                            | `m0.mjs`: `#0..#28`; entry `m1.mjs`: `#29..#58`; order `m0.mjs`           | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |
| Acorn, `e2478dfecff35578381298798b067b66c0424057a99c4c6ddddc6f6b2fb45eee`                                                                      | `moved.mjs`: `#1`; entry `entry.mjs`: `#0`, `#2..#446`; order `moved.mjs` | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |
| Acorn, same source                                                                                                                             | `m0.mjs`: `#0..#222`; entry `m1.mjs`: `#223..#446`; order `m0.mjs`        | `no_constructed_rule`; no output.                                                                                                                                                                                                                                      |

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
