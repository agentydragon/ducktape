# Excalidraw context placement trials

Operations accepted the authored nine-chunk layout at `78e5390a3885d64c8d0cd44289adb5876ad78525`. The unchanged numeric control reproduced all 2,564 placed units, 400 owners, import lists and renames. Both runs used `ecmascript` and `import-meta-absent-env`. The reference run stops at `typeof require`. [Authored control](https://app.buildbuddy.io/invocation/4b245e89-efeb-4268-9f3a-f309c3d48efa) · [Canonical ownership](https://app.buildbuddy.io/invocation/af80a122-f8c9-475d-b62a-a7971b11cc70)

`trials.tsv` changes only the listed main ordinals and, where requested, the import priority of a listed owner. It covers each of the 12 remaining `createContext` initializers, the transitive still-unplaced bindings it reads, its direct private consumers, a late owner priority, and alternative producer or consumer homes where available. It also tries moving the consumers while leaving the initializer in main, and moving the earlier reducer with the initializer in original source order. Label aliases identify shared proposals. The 137 trial recipes describe 134 distinct layouts including the unchanged control. [Trial inputs and results](trials.tsv) · [BuildBuddy matrix](https://app.buildbuddy.io/invocation/31670be1-a949-45b4-aa7e-22a87d8c26b5)

## What the placement checks found

All 136 non-control trials were refused. The first refusal named an earlier possible throw in 65 trials, private bindings left in main in 57, and module location in 14. All 12 singleton producers fail because their `createContext` call could throw earlier. Each producer’s private-producer closure duplicates its singleton because its main dependencies already have owners. With the initializer left in main, moving its direct private consumers requires an additional public binding. The first non-App groups also reveal other private dependencies. Moving each context with main 123 preserves their mutual order and changes the next earlier-throw witness to an already placed alias constructor at main 109, 469 or 587. [Trial results](trials.tsv)

| Main unit | Context                           | Producer trial | Retained initializer trial |
| --------- | --------------------------------- | -------------- | -------------------------- |
| 889       | `UIAppStateContext`               | 001            | 003                        |
| 915       | `DropdownMenuContentPropsContext` | 014            | 016                        |
| 1165      | `TunnelsContext`                  | 025            | 027                        |
| 1274      | `SidebarPropsContext`             | 035            | 037                        |
| 1529      | `AppContext`                      | 048            | 050                        |
| 1530      | `AppPropsContext`                 | 055            | 057                        |
| 1532      | `DeviceContext`                   | 062            | 064                        |
| 1534      | `ExcalidrawContainerContext`      | 069            | 071                        |
| 1536      | `ExcalidrawElementsContext`       | 076            | 078                        |
| 1538      | `ExcalidrawAppStateContext`       | 083            | 085                        |
| 1540      | `ExcalidrawSetAppStateContext`    | 090            | 092                        |
| 1542      | `ExcalidrawActionManagerContext`  | 097            | 099                        |

## The React receivers are already placed

Main 75 (`_t=T(R())`) belongs to `main/packages/excalidraw/components/app.mjs`. Main 800 (`Pg=T(R())`) belongs to `main/generated/interop/interactive_canvas.mjs`. `R` imports editor export `d`, the cached CommonJS thunk `mo` at editor 6. It returns `po()` from editor 5, which fills the React exports object. Editor 331 already calls `mo()` in the editor provider, and main 20 and 21 call `R()` before these two aliases in the source. The accepted editor, App and canvas owners retain the necessary provider imports. Trying to move `NewElementCanvas` 1527 requires private bindings 1469 and 1526. Moving them and their private producers reveals an earlier possible throw in `renderNewElementSceneThrottled` 1525. [Trials 135 and 136](trials.tsv) · [Authored control](https://app.buildbuddy.io/invocation/4b245e89-efeb-4268-9f3a-f309c3d48efa)

The native esbuild wrapper creates separate interop objects with fixed `default` properties pointing to the same React exports object. Its forwarding getters read live properties of that object, where `createContext` is writable. `Object.getOwnPropertyNames` in the wrapper can expose the exports object to a host replacement. A wrapper on `Array.prototype.reduce` at main 123 can then replace `createContext`. The native control throws `RangeError` with the original order and returns a valid context when the call is advanced before 123. The pinned `react_context_order_test` also accepts a moved wrapper definition whose live initializer stays after 123. [Pinned receiver and retained-initializer controls](https://github.com/agentydragon/ducktape/pull/22802) · [Bazel checks](https://app.buildbuddy.io/invocation/a9ea0e85-1480-48f2-8c0e-0e1492a61a69)

Main 835 (`ToolButton`) with 1534 and 1547 reaches the earlier-throw witness at 1534. Moving `displayName` assignment 1535 and hook 1547 while retaining 1534 instead needs to export `fw` from main. The schedule also flags a possible earlier throw at 1535. The factory returns an object whose own fields omit `displayName`, so a proof of the call's allocation would still need to account for an inherited setter at the following assignment. The next placement check must keep the live receiver lookup, factory call and setter in source order while establishing a binding path that preserves main's export table. [Trials 071 and 105](trials.tsv) · [Pinned retained-initializer control](https://github.com/agentydragon/ducktape/pull/22802)

## Text-to-diagram location

The same nine-chunk layout was checked at `bc7f4aa661010a52b4060d3decad34e049be79cc`, which adds the opt-in empty browser import map. The unchanged control passed under both modes. With default settings, main 1379 fails the location check alone, with its public wrapper and private producers, and with eight dialog and context units. With the flag, the singleton reads ten bindings left in main. The 31-unit wrapper group advances the possible throw at AppContext 1529. The eight-unit group reads eight bindings left in main and has the same exception-order witness at 1529. [Trials 118, 121 and 122](trials.tsv) · [Both deployments](https://app.buildbuddy.io/invocation/cc58c029-f4e4-4eb5-89c2-fef0d1b8fdb3)

## Reproduce

On this report's branch, run the recorded placements against the production bundle with the following BuildBuddy command. `placements` contains the changed ordinals by owner. `order_tail` lists owners to move to the end of their chunk's import priority. Every input chunk is checked against its source digest. The replay writes a compressed Operations verdict per trial and a summary `results.json` under the invocation artifacts. `--trial LABEL` limits the run to a named proposal and the control. The empty-map try takes the explicit `--browser-empty-import-map` flag on a checker that supports it.

```sh
bbr --script='set -eu
scratch="${TMPDIR:-/tmp}/agents/$(date +%Y_%m_%d)/excalidraw-context-placements"
mkdir -p "$scratch"
bazelisk build --remote_download_outputs=toplevel \
  //devinfra/js/debundle/lean:operations_core \
  //devinfra/js/debundle/excalidraw:bundle \
  //devinfra/js/debundle/excalidraw:spec_placements \
  //devinfra/js/debundle/excalidraw:operations_placement_preview.json
bin="$(bazelisk info bazel-bin)"
corpus="$bin/devinfra/js/debundle/excalidraw"
trial=devinfra/js/debundle/excalidraw/debug/context_placements
python3 "$trial/replay.py" "$bin/devinfra/js/debundle/lean/operations_core" \
  "$corpus/bundle" "$corpus/spec_placements.json" "$corpus/operations_placement_preview.json" \
  "$trial/trials.tsv" "$(mktemp -d "$scratch/run.XXXXXXXX")" "$BUILDBUDDY_ARTIFACTS_DIRECTORY" --jobs 4'
```
