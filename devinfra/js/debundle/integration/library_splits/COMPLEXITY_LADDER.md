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

## Original source files by package

| Upstream release                                                                                              | Source files | Counted upstream paths                                                                          |
| ------------------------------------------------------------------------------------------------------------- | -----------: | ----------------------------------------------------------------------------------------------- |
| [Retrier 0.4.3](https://github.com/humanwhocodes/retry/tree/e4cd0fc1148c51de3df40ff8b40f975f5cabf6c9/src)     |            1 | `src/retrier.js`                                                                                |
| [Acorn 8.19.0](https://github.com/acornjs/acorn/tree/0e0ece7cc7202624d4aca531be4b515b0114b5d0/acorn/src)      |           26 | `acorn/src/`, including the CLI and five generated Unicode tables                               |
| [semver 7.8.6](https://github.com/npm/node-semver/tree/b37b033b585ad5e575afeccadb426ea41bc6cea4)              |           50 | `index.js`, `preload.js`, and JS under `bin/`, `classes/`, `functions/`, `internal/`, `ranges/` |
| [D3 Shape 1.3.7](https://github.com/d3/d3-shape/tree/v1.3.7/src)                                              |           52 | `src/`                                                                                          |
| [D3 Array 3.2.5](https://github.com/d3/d3-array/tree/v3.2.5/src)                                              |           61 | `src/`, including the public index                                                              |
| [Zod 4.6.7](https://github.com/colinhacks/zod/tree/b500a2ee95134f81d74da7911d7378dd2853d042/packages/zod/src) |          125 | `packages/zod/src/`, including v3, v4, Mini, and locales                                        |
| [lodash-es 4.18.1](https://github.com/lodash/lodash/tree/d85490ebfb8f49ddc1eab84892aa33a3ef547894)            |          644 | Root `*.js` modules in the published ES module release                                          |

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
