# Excalidraw v0.18.1 math entry

```sh
bbr test //devinfra/js/debundle/x/split_proof/integration/excalidraw/math_operations:math_operations_test --test_output=all
```

The test bundles the full upstream `packages/math/index.ts` with esbuild 0.28.2 into one unminified ESM file. It replays [18 moves](operations.json) through the ordinary operations CLI. The 19 emitted modules include the public index, all 11 math implementation files, five dependency files, and two modules for generated code. The type-only `types.ts` contributes no JavaScript. The upstream index does not export `ellipse.ts`.

The range implementation imports Excalidraw's `toBrandedType`. Its dependency chain contributes editor utilities, colors, constants, PromisePool, and open-color. The generated PromisePool interop call executes before the editor colors and constants, while the statements from editor utilities execute after them. A separate interop module keeps that order. Combining the interop call with the editor utilities was rejected by the checker.

The test pins the 30,346-byte input digest and compares all 123 top-level statements with the emitted files using esbuild's source comments as the ownership reference. Node checks all 63 public export names, representative behavior from every math implementation file, and one browser location read during initialization. The test logs elapsed milliseconds for staging and bundling, and for the CLI invocation through publication.
