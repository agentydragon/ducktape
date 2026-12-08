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

## Startup source inventory

The [per-unit inventory](startup_source_inventory.tsv) covers editor and main in
the pinned v0.18.1 bundle. Its key is the chunk and original source ordinal.
The 3,415 rows comprise 3,401 executable units and 14 module-syntax rows. The
other seven statically reached chunks contribute 130 executable units. All 130
already have output modules. Of these, 39 come from Excalidraw’s English locale and
translation percentages (JSON), 74 from bundled libraries, 16 from runtime
helpers and one from the build environment. Together the nine chunks account
for all **3,531 original startup units**. The five-icon trial executes 3,536
units because it adds five initializer helpers. Lazy chunks execute on other
entry paths.
[Whole-unit placement pin](../lean/integration/excalidraw/operations_accepted_placements.json) ·
[Five-icon Chromium run](https://app.buildbuddy.io/invocation/5a3670a2-dcc5-46d2-9f3c-5f8b1098cebf)

| Source evidence                                        | Units | In corresponding upstream module | Still in entry |
| ------------------------------------------------------ | ----: | -------------------------------: | -------------: |
| First-party declaration or statement                   | 1,937 |                            1,097 |            840 |
| Lowering of an upstream class, field or default export |    67 |                               16 |             51 |

The 896 executable units remaining in editor and main comprise those 891 units,
four interop wrappers and the embedding application's mount call. The 242 units
with upstream TS locations assigned to generated interop modules are compiler
glue. For example, main 469 points to the React import in ColorPicker. Its
emitted binding wraps the result of the React loader. A source location at an
import or JSX use does not establish a missing application declaration.
[Upstream ColorPicker](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/components/ColorPicker/ColorPicker.tsx#L16)

`source_location` gives the original file, one-based line and zero-based column
where available. These coordinates come from tracing the pinned bundle through
the two source maps described in the [placement investigation](deferred_placements.md).
`source_name` records the mapped identifier or the upstream declaration identified
by the evidence. `first-party` includes matched upstream statements as well as
declarations. A single declaration can generate several executable units. The
`source-lowering` rows identify generated pieces that implement a specific
upstream construct.

`dependency` identifies implementations from separately distributed packages.
`asset-url` marks emitted font URL literals. `interop` covers namespace
conversions and compiler export glue. `compiler-helper` covers the locale
import dispatcher and the assignment helper. The three `uncertain` main rows
(782–784) construct a namespace exposing LaserPointer. They have no traced
upstream implementation site. `embedding-app` identifies the mounting call in
this corpus. These categories stay outside the first-party declaration count.
[Upstream release](https://github.com/excalidraw/excalidraw/tree/v0.18.1/packages)

`output_module` is where the accepted placement puts the **whole unit**.
`initializer_module` records a separately checked initializer body. Editor
682, for example, retains its declaration in the editor entry and constructs
`PlusPromoIcon` through a helper in the icons module. Blank module columns on
import/export rows indicate that the placement checker counts executable units.
The checked-in snapshot uses the production layout at `7301e6e803`. To refresh
the placement columns, build `//devinfra/js/debundle/excalidraw:source_inventory`
and copy its `current_source_inventory.tsv` output over the snapshot. This
action validates both bundle digests before joining the accepted verdict.
Changing either input requires renewing the ordinal and upstream evidence.

For per-unit refusal witnesses and candidate proof rules, see the
[historical blocker survey](remaining_startup_blockers.md).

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
