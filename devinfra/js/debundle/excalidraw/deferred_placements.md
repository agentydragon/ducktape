# Deferred Excalidraw placements

These 61 upstream module placements were refused on the pinned bundle. The rows record partial recoveries and remaining blockers. Recover the original selectors and ordering from the [pre-pruning spec](https://github.com/agentydragon/ducktape/tree/957926c0b9b54fa8a9868afc5f6ad31906cb8210/devinfra/js/debundle/excalidraw/spec). The [full verdict](https://app.buildbuddy.io/invocation/81997f3c-3f93-4485-842c-f4af7a53ba9e) records every dependency and the source and candidate schedules.

TODO: restore a placement with its upstream selectors and order once the checker proves the move or a corrected spec gives the declarations a valid home. For an unclaimed binding, identify its source owner and which reads must cross the module boundary. For a refused prerequisite, repair its placement first. For order-sensitive initializers, establish that moving them preserves observable startup, including exceptions. Module-relative imports must still resolve to the original assets. Run the strict operations split and its browser replay with each restoration.

## Shared causes in the original 61 proposals

The counts below group whole-module requests by the first refusal Lean reported. Dependencies can overlap. The counts describe the original proposals even when a later spec recovers some of their declarations.

| Primary refusal                                  | Owners | What a new placement needs                                                                                                                                                                                                             |
| ------------------------------------------------ | -----: | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A dependency has no named owner                  |     45 | Locate the binding's original module, then try the producer and its readers together. The translation helper `w` (main unit 828) appears in 13 owners' missing-dependency reports.                                                     |
| A dependency's own move was refused              |      4 | Recheck the producer before retrying its consumers. For example, Jotai's React utilities read `useStore` from the refused React placement.                                                                                             |
| An initializer may throw earlier after the move  |     10 | Preserve the initialization order or establish a proof for the specific initializer. This affects the color palette, random and text-measurement initialization, and JSX setup in Card, PickerHeading, HotkeyLabel and ExcalidrawLogo. |
| An earlier statement can observe the moved state |      1 | For `element/index`, identify the reader and the state it can observe before attempting to move the declaration.                                                                                                                       |
| A declaration uses a module-relative import      |      1 | The App class (main unit 1566) contains dynamic imports. Preserve the original asset resolution when changing its module.                                                                                                              |

These are checker observations. A refusal can expose a real behavior change, a missing proof, or an incomplete placement. When retrying a smaller group from the same file, record which declarations passed and the first remaining refusal. [Original verdict](https://app.buildbuddy.io/invocation/81997f3c-3f93-4485-842c-f4af7a53ba9e)

## editor

| Module YAML                                            | Recovery and blocker                                                                                                                |
| ------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `packages/excalidraw/appState.yaml`                    | `Ee` (unit 459) has no owner.                                                                                                       |
| `packages/excalidraw/change.yaml`                      | `op` (unit 1356) has no owner.                                                                                                      |
| `packages/excalidraw/clipboard.yaml`                   | Four helpers placed. `parsePotentialSpreadsheet` needs the spreadsheet parser `Og` (unit 1609).                                     |
| `packages/excalidraw/colors.yaml`                      | Three declarations placed. `COLOR_PALETTE` (367) calls `getSpecificColorShades` during startup and may throw.                       |
| `packages/excalidraw/data/blob.yaml`                   | `mg` (unit 1548) has no owner.                                                                                                      |
| `packages/excalidraw/data/encode.yaml`                 | Two byte-string decoders placed. `decode` needs the decompressor binding `Kd` (unit 303).                                           |
| `packages/excalidraw/data/json.yaml`                   | Two validators placed. `serializeAsJSON` still needs the export cleanup helper `af` (unit 1750).                                    |
| `packages/excalidraw/data/restore.yaml`                | `Wr` (unit 1335) has no owner.                                                                                                      |
| `packages/excalidraw/element/collision.yaml`           | `ll` (unit 1140) has no owner.                                                                                                      |
| `packages/excalidraw/element/cropElement.yaml`         | `getFlipAdjustedCropPosition` placed. `recomputeOrigin` needs `getResizedElementAbsoluteCoords` (1267).                             |
| `packages/excalidraw/element/heading.yaml`             | Nine placed. Two wrappers have a region-access refusal. `headingForPointFromElement` needs `getCenterForBounds` (1272).             |
| `packages/excalidraw/element/index.yaml`               | cannot exchange units 2053 and 2054; unit 3007 has access to the moved region of unit 3414; unit 3414 would move ahead of unit 3007 |
| `packages/excalidraw/element/linearElementEditor.yaml` | `Ku` (unit 1178) has no owner.                                                                                                      |
| `packages/excalidraw/element/newElement.yaml`          | The text-anchor helper is placed. `_newElementBase` still needs the default element props `Ee` (459).                               |
| `packages/excalidraw/element/resizeElements.yaml`      | `Ql` (unit 1727) has no owner.                                                                                                      |
| `packages/excalidraw/element/resizeTest.yaml`          | `isInsideTransformHandle` placed. `resizeTest` needs `canResizeFromSides` (1711).                                                   |
| `packages/excalidraw/element/sizeHelpers.yaml`         | `xt` (unit 1264) has no owner.                                                                                                      |
| `packages/excalidraw/element/textMeasurements.yaml`    | Three helpers placed. `DUMMY_TEXT` (637) evaluates `toLocaleUpperCase()` during startup.                                            |
| `packages/excalidraw/element/textWrapping.yaml`        | `getLineWidth` (unit 648) belongs to deferred `packages/excalidraw/element/textmeasurements`.                                       |
| `packages/excalidraw/element/transformHandles.yaml`    | `m8` (unit 378) has no owner.                                                                                                       |
| `packages/excalidraw/element/utils.yaml`               | `deconstructRectanguloidElement` placed. `deconstructDiamondElement` needs `getDiamondPoints` (1252).                               |
| `packages/excalidraw/fonts/ExcalidrawFontFace.yaml`    | `LOCAL_FONT_PROTOCOL` placed. The class still needs `subsetWoff2GlyphsByCodepoints` (874) and its lazy loaders.                     |
| `packages/excalidraw/fonts/Fonts.yaml`                 | The class needs the `ExcalidrawFontFace` alias (unit 883), `FONT_METADATA` (unit 861), font descriptors and text helpers.           |
| `packages/excalidraw/random.yaml`                      | cannot exchange units 2053 and 2054; unit 3097 may throw ahead of units it follows in the source                                    |
| `packages/excalidraw/renderer/renderElement.yaml`      | Five helpers placed. `generateElementCanvas` needs `IMAGE_INVERT_FILTER` (unit 1191).                                               |
| `packages/excalidraw/renderer/staticScene.yaml`        | Four helpers placed. `renderLinkIcon` needs an image created at startup (unit 1519).                                                |
| `packages/excalidraw/renderer/staticSvgScene.yaml`     | Two helpers placed. `renderElementToSvg` needs the embed placeholder helper `Ec` (unit 1492).                                       |
| `packages/excalidraw/scene/Scene.yaml`                 | `X0` (unit 1691) has no owner.                                                                                                      |
| `packages/excalidraw/scene/scroll.yaml`                | Two helpers placed. `calculateScrollCenter` needs `getVisibleElements` (1745) and `getClosestElementBounds` (1269).                 |
| `packages/excalidraw/snapping.yaml`                    | `Xl` (unit 1266) has no owner.                                                                                                      |
| `packages/excalidraw/store.yaml`                       | `d0` (unit 1466) has no owner.                                                                                                      |
| `packages/excalidraw/utils.yaml`                       | `ns` (unit 307) has no owner.                                                                                                       |
| `vendor/es6_promise_pool/es6-promise-pool.yaml`        | cannot exchange units 2053 and 2054; unit 1684 may throw ahead of units it follows in the source                                    |

## main

| Module YAML                                                         | Recovery and blocker                                                                            |
| ------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `packages/excalidraw/actions/manager.yaml`                          | `i8` (unit 595) has no owner.                                                                   |
| `packages/excalidraw/analytics.yaml`                                | cannot exchange units 2053 and 2054; unit 864 may throw ahead of units it follows in the source |
| `packages/excalidraw/components/Actions.yaml`                       | Two color checks placed. `SelectedShapeActions` needs selection predicate `pn` (1012).          |
| `packages/excalidraw/components/App.yaml`                           | unit 1566 uses import() or import.meta and must stay in its original module                     |
| `packages/excalidraw/components/Card.yaml`                          | cannot exchange units 2053 and 2054; unit 625 may throw ahead of units it follows in the source |
| `packages/excalidraw/components/ColorPicker/HotkeyLabel.yaml`       | cannot exchange units 2053 and 2054; unit 90 may throw ahead of units it follows in the source  |
| `packages/excalidraw/components/ColorPicker/PickerHeading.yaml`     | cannot exchange units 2053 and 2054; unit 96 may throw ahead of units it follows in the source  |
| `packages/excalidraw/components/CommandPalette/CommandPalette.yaml` | `ta` (unit 890) has no owner.                                                                   |
| `packages/excalidraw/components/ExcalidrawLogo.yaml`                | cannot exchange units 2053 and 2054; unit 804 may throw ahead of units it follows in the source |
| `packages/excalidraw/components/HelpDialog.yaml`                    | Two helpers placed. The JSX callers need the runtime binding `F` (unit 621).                    |
| `packages/excalidraw/components/hyperlink/Hyperlink.yaml`           | `Gn` (unit 522) has no owner.                                                                   |
| `packages/excalidraw/components/IconPicker.yaml`                    | `gm` (unit 826) has no owner.                                                                   |
| `packages/excalidraw/components/ImageExportDialog.yaml`             | `Za` (unit 604) has no owner.                                                                   |
| `packages/excalidraw/components/LayerUI.yaml`                       | Two comparison helpers placed. `LayerUI` needs the tunnel factory `fH` (unit 1168).             |
| `packages/excalidraw/components/LibraryMenuItems.yaml`              | `ya` (unit 534) has no owner.                                                                   |
| `packages/excalidraw/components/MobileMenu.yaml`                    | `Ua` (unit 1166) has no owner.                                                                  |
| `packages/excalidraw/components/PasteChartDialog.yaml`              | `Fl` (unit 618) has no owner.                                                                   |
| `packages/excalidraw/components/PublishLibrary.yaml`                | `hn` (unit 544) has no owner.                                                                   |
| `packages/excalidraw/components/SearchMenu.yaml`                    | Three text matching helpers placed. `SearchMenu` needs the runtime binding `ea` (unit 727).     |
| `packages/excalidraw/components/Stats/DragInput.yaml`               | `Qi` (unit 750) has no owner.                                                                   |
| `packages/excalidraw/data/library.yaml`                             | Four helpers placed. `Library` needs the library cloning helper `nm` (unit 1072).               |
| `packages/excalidraw/element/textWysiwyg.yaml`                      | `yG` (unit 1520) has no owner.                                                                  |
| `packages/excalidraw/renderer/interactiveScene.yaml`                | Five helpers placed. `renderFrameHighlight` needs the rotated rectangle helper `Um` (1483).     |
| `packages/excalidraw/scene/Renderer.yaml`                           | `UI` (unit 1498) has no owner.                                                                  |
| `vendor/jotai/esm/react.yaml`                                       | cannot exchange units 2053 and 2054; unit 49 may throw ahead of units it follows in the source  |
| `vendor/jotai/esm/react/utils.yaml`                                 | `useStore` (unit 51) belongs to deferred `vendor/jotai/esm/react`.                              |
| `vendor/jotai_scope/index.modern.yaml`                              | `useHydrateAtoms` (unit 64) belongs to deferred `vendor/jotai/esm/react/utils`.                 |
| `vendor/zustand/esm/index.yaml`                                     | `k6` (unit 14) has no owner.                                                                    |
