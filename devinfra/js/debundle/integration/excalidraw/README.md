# Excalidraw debundle corpus

A public, Bazel-built production bundle of the [Excalidraw](https://github.com/excalidraw/excalidraw)
editor used by the Lean Debundle integration and by source-level regression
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

Use `checks:operations_equivalence_test` to extend the
[`--equivalence-only` split](../../README.md#getting-started). It checks
the 141-module editor layout and the full 392-module layout on the full bundle.

For separate deployment coverage, `:operations_split` resolves
[`spec/`](spec) and checks
moves against the production bundle. It requires exact CoreJS equivalence and
a complete modeled startup. The current full layout still falls short of that
gate. Build `:operations_split` explicitly while it has the `manual` tag.
`operations_publication_test` checks the gate on the complete authored spec in
CI. Remove the tag when the spec passes with a normal startup certificate.
`:operations_placement_preview` supplies the test-only layout for browser replay.

The [module specs](spec/modules) use structural source selectors and mirror
original paths in the pinned
[`v0.18.1` source tree](https://github.com/excalidraw/excalidraw/tree/v0.18.1/packages).
Chunk directories identify bundle inputs. Paths inside them identify upstream
source homes.

The [Lean integration](checks/README.md) explains the
placement and browser checks. Its `excalidraw_operations_split_browser_smoke`
compares the test-only preview with the original editor in Chromium.

## Startup source attribution

Use the [preview inventory](checks/preview_inventory.md#reproduce)
to find where a declaration landed. Run it on the complete `:bundle` and
`:operations_placement_preview` with `--owners` for upstream files or `--units`
for individual declarations and effects. The diagnostic verifies the pinned
source table and both original editor and main chunks by SHA-256. It joins
source locations and names by chunk and original ordinal, ignoring historical
output paths, then checks the bodies in the emitted files.

The other active chunks contribute to placement totals but lack this source
attribution. Recovery counts describe the preview only; they do not determine
publication. The [blocker survey](remaining_startup_blockers.md) describes the
earlier layout at `27c5124e6a` and subsequent trials.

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
2. Build `//devinfra/js/debundle/integration/excalidraw:bundle` once; it fails after the
   managed lockfile update, then build again and commit `pnpm-lock.yaml`
   (<../../../../docs/lockfiles.md>). Never run `pnpm install`.
3. Update any `spec/` aliases, selectors and vendor export names affected by the
   new bundle. Keep the vendor versions in `package.json` aligned with those
   Excalidraw resolves. Build `//devinfra/js/debundle/integration/excalidraw:operations_split`
   and run `//devinfra/js/debundle/integration/excalidraw/checks:excalidraw_operations_split_browser_smoke`.

## License

Excalidraw is MIT-licensed (`@excalidraw/excalidraw` `package.json`). No bundle
bytes are committed; Bazel fetches the package from the npm registry.
