# Ordered initializer phases for Excalidraw

The nine-chunk control at `c171e86e20ebb17a9fb0db58b60cba6e099e44f2` accepted 2,568 authored units across 400 owners. Thirty-four bounded prefix and consumer trials all refused. A distinct experiment used explicit static import lists to enter a cycle through its final phase, then visit earlier phases before returning to that phase. The [Operations fixture](../../../lean/operations/initializer_phases_test.mjs) checks this pattern with a context that closes over a binding in the final phase. Entering the same cycle through the context instead makes the checker refuse. [Authored control](https://app.buildbuddy.io/invocation/a2f9be60-d313-4bcb-b14e-4bbb8719c4e4) · [Bounded trials](https://app.buildbuddy.io/invocation/1b3f66b0-d624-4894-90fc-60bf42d95a50) · [Fixture](https://app.buildbuddy.io/invocation/eb5aab9f-8b37-47ed-904b-4f52b7aa4446)

## Editor icon phases

The 179 remaining icons occupy editor 682–860. The earlier ShapeCache phase holds 675 and 676. Unit 675 installs fields that can read private cells in the continuation, including 1206 and 1243. Taking only the relevant forward producers advances 1206 ahead of editor 861 and fails the exception-order check. Moving every intervening unit through 1261 instead hits the location check at WorkerPool 872. Its `import.meta.url` belongs to the original editor URL. [Explicit phase trials](https://app.buildbuddy.io/invocation/678c4ec5-bbdd-46f5-9bbc-44f01d059640)

The accepted layout has `main.js` enter the editor continuation immediately before its original editor request. The continuation requests the original editor, which visits the pre-worker, icon and ShapeCache phases before running its retained body. Those phases keep forward edges to the pending continuation. Existing editor workers execute in their authored order before the new initializer phases. The original editor retains the 17 residual units in 872–1126. Keeping only 872 would introduce a public `q7` export to support its private consumer at 880. Closing the original-path interval over its private readers reaches 1126. [Exact plans and verdicts](https://app.buildbuddy.io/invocation/678c4ec5-bbdd-46f5-9bbc-44f01d059640)

| Owner                                          | Units | Role                                   |
| ---------------------------------------------- | ----: | -------------------------------------- |
| `generated/startup/shape_cache`                |     2 | Earlier ShapeCache initialization      |
| `packages/excalidraw/components/icons/startup` |   179 | Reconstructed icon declarations        |
| `generated/startup/pre_worker`                 |     8 | Other initialization before WorkerPool |
| `generated/startup/continuation`               |   287 | Later editor initialization            |

The strict default checker accepts all 476 moves. The 297 collateral units establish the schedule for the 179 reconstructed icons. The relative literal request at editor 1751 moves to the continuation and is rebased to `../../../image-GAAHSSAO-YDUOJAAS.js`. Chromium compared both trees from `main.js`, including startup trace, drawing, undo, export names and served bytes. [Strict replay](https://app.buildbuddy.io/invocation/678c4ec5-bbdd-46f5-9bbc-44f01d059640) · [Raw icon Chromium run](https://app.buildbuddy.io/invocation/9e0a3a50-14f9-4289-831e-d3f53bd56767)

## Main context phases and the pinned interval

A ten-phase partition of the residual main prefix through 1551 preserves the authored order of its source units. It groups each of the 12 context producers at its original position, with 391 collateral units and a real 67-unit suffix in the entry. The default checker refuses the bare dynamic import in main 1379. With `--browser-empty-import-map`, all 403 moves pass. The corpus page has no import map, and its raw phased tree also passes the deterministic Chromium comparison. The App class and its separate bare request at 1566 remain in `main.js` in this experiment. [Both strict modes](https://app.buildbuddy.io/invocation/678c4ec5-bbdd-46f5-9bbc-44f01d059640) · [Empty-map Chromium run](https://app.buildbuddy.io/invocation/ba0a50d4-b669-4605-8817-0161c63e126e)

Under the default deployment, retaining 1379 alone or with its private readers at 1378, 1446 and 1449 allows the assignment to `StatsRow.displayName` at 1436 to throw earlier. Retaining the whole suffix from 1378 keeps the projected order but would add nine public exports, including the private hooks `tr`, `Bt` and `jg`. The original editor can execute as an intermediate dependency. Main is itself the entry, so it executes its retained body after its static dependencies. A continuation imported by main cannot run between two units of that retained body. [Strict split-around-pin trials](https://app.buildbuddy.io/invocation/678c4ec5-bbdd-46f5-9bbc-44f01d059640)

## Replay the corpus trials

Download `continuation-recipes.tar.gz` from the [BuildBuddy artifacts](https://app.buildbuddy.io/invocation/678c4ec5-bbdd-46f5-9bbc-44f01d059640). It contains the exact baseline batch, each additional phase batch and a replay script that checks their exit codes and first refusals. Build `//devinfra/js/debundle/lean:operations_core` and `//devinfra/js/debundle/excalidraw:bundle` from the pinned commit, then extract the archive into a task scratch directory. Pass the executable, bundle directory, extracted `continuation_recipes.json`, a fresh working directory and an artifact directory to `replay-continuations.py`. Its only browser import-map opt-in belongs to the named empty-map context run.
