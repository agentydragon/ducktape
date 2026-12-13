@README.md

## Bazel

One `ts_library` per `.ts`/`.tsx` file in its sub-package's `BUILD.bazel`; `bbr build
//props/frontend:bundle` checks the app graph. Sub-packages: `src/lib/` (utilities, API client,
stores, links), `src/components/` (+ `stats/`), `src/pages/`; the parent holds app entry,
bundler, dev server and test infra. `//props/frontend/src/lib:schema` generates
`schema.d.ts`.

Use [individual Tabler imports](../../util/frontend/README.md#tabler-icons) in
<src/lib/icons.tsx>. The barrel exhausts esbuild's memory on RBE.
