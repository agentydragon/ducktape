# Excalidraw debundle corpus

A public, Bazel-built production bundle of the [Excalidraw](https://github.com/excalidraw/excalidraw)
editor used by the Lean Operations integration and by source-level regression
checks in public CI.

## What it is

`:bundle` is an esbuild production build (`minify`, ESM, code splitting,
`NODE_ENV=production`) of `app/main.js`, which mounts `<Excalidraw/>` with
React 19 as an embedding application would. The corpus [package.json](package.json)
pins Excalidraw, React, React DOM, clsx and Rough.js independently of the
application workspaces. Bazel resolves these packages and their dependencies
through `pnpm-lock.yaml`. The workspace records the React peer used by
`tunnel-rat@0.1.2` so Bazel can resolve that published package’s React import.
The `app/vendor/` entry points each reach one package but not the editor, so
esbuild splits that package into its own shared chunk, as an application's
vendor entries would.

`gen_inputs.py` writes the JS list, a copy of the chunks and the tree config
from the built chunk roster, `spec/config_template.yaml` and
`spec/chunk_aliases.yaml`: esbuild names shared chunks by content hash, so a
chunk the spec names gets a stable ID, found through the esbuild metafile by a
module it bundles. Every other chunk is `inline_in_entry`.

## Spec

[`spec/`](spec) is the Lean spec. `:operations_split` resolves it and checks
moves against the production bundle. It requires exact CoreJS equivalence and
a complete modeled startup. The current full layout still falls short of that
gate. Build `:operations_split` explicitly while it has the `manual` tag.
`operations_publication_test` checks the gate on the complete authored spec in
CI. Remove the tag when the spec passes with a normal startup certificate.
`:operations_placement_preview` supplies the test-only layout for browser replay. `:spec_placements` and
`:selected_deployment_placements` expose Rust resolver output for the explicit
selector oracle and its placement-subset test.

The [module specs](spec/modules) use structural source selectors and mirror
original paths in the pinned
[`v0.18.1` source tree](https://github.com/excalidraw/excalidraw/tree/v0.18.1/packages).
Chunk directories identify bundle inputs. Paths inside them identify upstream
source homes.

The [Lean integration](../lean/integration/excalidraw/README.md) explains the
placement and browser checks. Its `excalidraw_operations_split_browser_smoke`
loads the emitted editor and checks startup and browser behavior.

For the 970 executable units still in editor and main, see the
[blocker report and proposed checker features](remaining_startup_blockers.md).

## Physical upstream-home accounting

`startup_source_inventory.tsv` records `editor` and `main` source ordinals and
upstream locations from [#22909](https://github.com/agentydragon/ducktape/pull/22909)
head `799d9884d6d4e65d05ac84b6c6db05082954c2f6`; its SHA-256 is
`a6b43aa298996fa913a0933822e114e178c01d6db935f60a4a81ad32ddc4a915`.
`candidate_23384_physical_plan.json` is a reduced projection of the actual
`operations_placement_preview.json` from current [#23384](https://github.com/agentydragon/ducktape/pull/23384)
head `0ccc8a541eec3ca02c639dac0d76b63740e5aced`. Its provenance pins merge
commit `a5989351acfa65f5ae9dd0c4534077c8c6cb43ae`, BuildBuddy invocation
[`fdda0d7c`](https://app.buildbuddy.io/invocation/fdda0d7c-fa3c-59a4-96a8-fcc84433b7ff)
and the source report digest. The reduced fixture SHA-256 is
`913040916a862f46b1073b25875d09f2cf5dc7ef81233b385462765c3aa1e966`. The
fixture contains startup phases and owner fragments only; it does not represent `devel` output.

Run `bbr test //devinfra/js/debundle/excalidraw:physical_home_accounting_test`.
The action verifies the pinned inventory and projection digests, checks the
inventory ordinals and editor/main bundle SHA-256 values, and joins the
candidate phases and fragments by ordinal, and writes
`candidate_23384_source_inventory.tsv` plus
`candidate_23384_home_accounting.json` under `bazel-bin`.
`physical_home_status` distinguishes `generated_phase`, `residual`,
`correctly_assigned`, `different` and `not_applicable`. A child module path under
the mapped upstream file counts as correctly assigned, so split owner fragments
are accounted per unit. `previous_home_status` gives the same classification
for the output module recorded by #22909.

For this pinned projection, 611 startup phases assign 3,141 units: 833 to
generated phase files and 2,308 to named modules; 260 units remain residual.
The 362 owner moves are represented by 455 physical fragments, with 43 owners
split across multiple modules. Home statuses by origin are:

| Origin          | #22909 snapshot                        | #23384 candidate                                           |
| --------------- | -------------------------------------- | ---------------------------------------------------------- |
| First-party     | 1,097 correctly assigned; 840 residual | 1,189 correctly assigned; 725 generated phase; 23 residual |
| Source lowering | 16 correctly assigned; 51 residual     | 24 correctly assigned; 39 generated phase; 4 residual      |
| Dependency      | 824 correctly assigned                 | 768 correctly assigned; 56 generated phase                 |

Single-run resource samples around one real Linux Operations subprocess:

| Candidate                     | BuildBuddy invocation                                                                 |  Elapsed | Child `ru_maxrss` |
| ----------------------------- | ------------------------------------------------------------------------------------- | -------: | ----------------: |
| Standalone #23384             | [cdee7f21](https://app.buildbuddy.io/invocation/cdee7f21-19c9-43d5-b4ae-20200cfe0552) | 28.032 s |       255,736 KiB |
| #23384 integrated with #23394 | [372230dc](https://app.buildbuddy.io/invocation/372230dc-ea4c-4383-8a0a-e43c8e9d8359) | 41.038 s |       258,468 KiB |

Each value is one uncached run using default RBE. The clock and `ru_maxrss`
cover only that Operations subprocess; they are not application or browser
proof and do not establish a stable performance delta.

This covers the executable editor and main startup ordinals only. Upstream homes
come from the #22909 source-map evidence; a matching path measures placement and
does not certify semantic ownership or runtime equivalence.

## Bundle shape

Measured at `@excalidraw/excalidraw` 0.18.1 (2026-11-10):

- 79 JS chunks, 4,937,119 bytes: `main` (802,981 bytes, 1,628 source units);
  the shared `editor` chunk (517,159 bytes, 1,787 source units); a
  1,825,162-byte chunk shared by the two lazy font-subsetting chunks, 96% base64
  WASM strings; the roughjs (27,188 bytes) and clsx shared chunks with their
  two entry stubs; five small shared chunks; and 67 chunks reached only by
  `import()` (54 locales, font subsetting, image, file-system and pica
  helpers).

## What it represents, and what it does not

It represents: minified, identifier-mangled, tree-shaken ESM with real
chunk-split boundaries (shared chunks, locale and lazy-feature chunks reached by
`import()`, vendor chunks split by extra entry points), vendor code bundled into
application chunks (React and most dependencies), `import.meta.url` asset and
worker URLs, and large base64-embedded WASM strings.

It does not represent: the excalidraw.com application (collaboration, Firebase,
PWA/service worker, the app shell); a Vite/Rollup chunking strategy; or code
compiled only once (the published package is itself esbuild-minified before this
build re-bundles it). `@excalidraw/mermaid-to-excalidraw` is external: the
mermaid closure would add ~105 lazy chunks and ~3.5 MB that only the
text-to-diagram dialog loads, so that dialog cannot load in this build.

## Bumping the pin

1. Change the exact `@excalidraw/excalidraw` version in the corpus [package.json](package.json).
2. Build `//devinfra/js/debundle/excalidraw:bundle` once; it fails after the
   managed lockfile update, then build again and commit `pnpm-lock.yaml`
   (<../../../docs/lockfiles.md>). Never run `pnpm install`.
3. Update any `spec/` aliases, selectors and vendor export names affected by the
   new bundle. Keep the vendor versions in `package.json` aligned with those
   Excalidraw resolves. Build `//devinfra/js/debundle/excalidraw:operations_split`
   and run `//devinfra/js/debundle/lean/integration/excalidraw:excalidraw_operations_split_browser_smoke`.

## License

Excalidraw is MIT-licensed (`@excalidraw/excalidraw` `package.json`). No bundle
bytes are committed; Bazel fetches the package from the npm registry.
