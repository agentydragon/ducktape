# New-element dependencies in the pinned editor

The [named selection](ownership.json) places 283 of 1,787 units in 30 upstream owners. It includes the 278-unit selection from [#19760](https://github.com/agentydragon/ducktape/pull/19760), including 52 names from `utils.ts`, plus five bindings:

| Upstream module (v0.18.1)                                                                            | Additional selected bindings                                           | Use                                                                                                                    |
| ---------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------- |
| [colors.ts](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/colors.ts#L38) | `ELEMENTS_PALETTE_SHADE_INDEXES` (365), `getSpecificColorShades` (366) | Construct the palette used by the element defaults.                                                                    |
| [groups.ts](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/groups.ts)     | `getNewGroupIdsForDuplication` (1352)                                  | Called by `duplicateElement` to remap group IDs.                                                                       |
| [random.ts](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/random.ts#L14) | `testIdBase` (1429), `randomId` (1431)                                 | The ID factory increments the counter under `isTestEnv()`; otherwise it calls the bundle's public nanoid helper (305). |

## Current ownership

The editor spec now places `DEFAULT_ELEMENT_PROPS` and `ORIG_ID` in
[constants.yaml](../../../../../excalidraw/spec/modules/editor/packages/excalidraw/constants.yaml).
It groups `_newElementBase` and its ten callers in
[newElement.yaml](../../../../../excalidraw/spec/modules/editor/packages/excalidraw/element/newElement.yaml).
See the [source-order repairs](../../../../../excalidraw/deferred_placements.md#source-order-repairs-in-the-editor-and-main-chunk)
for how the palette initializes before the defaults.

## Reproduce the historical placement

Start with the [editor spec at `368bc9fa`](https://github.com/agentydragon/ducktape/tree/368bc9fad420ba4bcda94422073d5d28c8085fd9/devinfra/js/debundle/excalidraw/spec/modules/editor).
Use the [four original proposal files](https://github.com/agentydragon/ducktape/tree/5806c8ae5f85a536e7fa195e5f8afb663f56491d/devinfra/js/debundle/lean/integration/excalidraw/proposals/new_element/packages/excalidraw)
in a scratch checkout.

1. Copy `colors.yaml` and `random.yaml` into the editor's `packages/excalidraw/`.
2. Append the `source_matches` entries from the groups and constants fragments to their respective owners.
3. In the editor import priority insert colors before constants and random before newelement. Leave the other owners in order.

For the original replay, the editor placement target took this proposal's `ownership.json` as its `ownership_subset`. Both the selected and full `debundle_resolve_placement` targets must see the same augmented tree. [Resolver export](https://app.buildbuddy.io/invocation/93ee3ca0-03c2-40b8-983f-73500af17096). The source SHA-256 is `fa1cfc7930fe3c0e2b4d95e6cb14ebde21068014cd92db303622509d9a0d455c`. The [selected owner priority](owner_order.json) records the resolver's order. Source ordinals in this note identify observations; the placement input consists of names.

A [historical deployment replay](../../joint.md) exercised the selection in Chromium. The adapter checked the hash and compared each selected owner to the full resolution, then passed the selection and priority to Lean. [Emit, disk recheck and Chromium](https://app.buildbuddy.io/invocation/195eb64c-c6b7-40da-824b-1b3740f4ceb6) passed. In that replay Chromium also checked the five shade indices, returned the first two pinned gray swatches, and called the random factory through the same function object as the editor's public export. The [282-unit trial](https://app.buildbuddy.io/invocation/8540a187-f2c9-4a05-b09a-febfcbab8622) omitted the groups helper. Neither trial used a Rust emit schedule.

## Why the trial left the factories in the entry

The four module reads in [`_newElementBase`](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/element/newElement.ts#L77) (1432) have different timing:

- The parameter defaults read [`DEFAULT_ELEMENT_PROPS`](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/constants.ts#L381) (459) **when called**. The defaults object itself reads `COLOR_PALETTE.black`, `COLOR_PALETTE.transparent` and `ROUGHNESS.artist` **during module evaluation**. `ROUGHNESS` (457) is a selected constants record. The palette (367, colors.ts) initializes its arrays by calling `getSpecificColorShades` with `ELEMENTS_PALETTE_SHADE_INDEXES`; the callback indexes the bundled open-color table (304, public). The shades table is from open-color 1.9.1, not a private constant in newElement.ts.
- [`getUpdatedTimestamp`](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/utils.ts#L661) (576) calls `isTestEnv` (581), returning 1 in tests and calling `Date.now()` otherwise. In the bundle the environment check reads the imported environment object's `MODE`. Both utilities move by name from #19760; neither the clock nor the provider runs on behalf of the declaration move.
- [`randomInteger` and `randomId`](https://github.com/excalidraw/excalidraw/blob/v0.18.1/packages/excalidraw/random.ts) are public. The former reads `random` (1428), initialized with `new Random(Date.now())` using the imported roughjs constructor. The latter reads `isTestEnv`, the counter and nanoid. The seed and ID calls are deferred until a factory needs them.

The ten direct callers in newElement.ts are `newElement`, `newEmbeddableElement`, `newIframeElement`, `newFrameElement`, `newMagicFrameElement`, `newTextElement`, `newFreeDrawElement`, `newLinearElement`, `newArrowElement` and `newImageElement`. The frame factories also use the public element-update helper; the text factory uses public font/measurement helpers and the selected `getTextElementPositionOffsets`. Every caller captures the same private base.

| Candidate change                                                                                                                                      | First observed Lean refusal                                                                                                                                                                                                                                                    |
| ----------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| [Move the ten callers without the base](https://app.buildbuddy.io/invocation/80e59528-b22b-4f84-a564-d931f084da81)                                    | Exposes the private base as an extra entry export at cell `@1433.0`.                                                                                                                                                                                                           |
| [Move the callers, base, and defaults](https://app.buildbuddy.io/invocation/49f9ef5f-3d2b-4076-b532-5be97f17532e)                                     | 459 is not a local allocating declaration. Reading a property of another live object needs more than a proof of fresh allocation.                                                                                                                                              |
| [Also move the full colors and random groups](https://app.buildbuddy.io/invocation/f6252b73-b21a-4323-8844-44a150acb44f)                              | 367, the palette initializer with calls. Knowing that `ROUGHNESS.artist` is an own data property cannot discharge this dependency.                                                                                                                                             |
| [Add the RNG and integer helper to the passing color/random pairs](https://app.buildbuddy.io/invocation/180efdbe-37ef-48e7-87a6-7ac3485bead7)         | 1428, the clock-seeded construction.                                                                                                                                                                                                                                           |
| [Add `adjustXYWithRotation`](https://app.buildbuddy.io/invocation/fd98467f-3e1a-420d-8e86-c37aa2a9cb2f)                                               | 1440 already has access to the moved region of 1441. [Moving both and `refreshTextDimensions`](https://app.buildbuddy.io/invocation/770fd194-4fa5-4616-8e66-2340ac011185) exposes the private bounds helper `getResizedElementAbsoluteCoords` (1267) as an extra entry export. |
| [Add both duplication entry points, `__test__defineOrigId`, and `ORIG_ID`](https://app.buildbuddy.io/invocation/99fa50c2-b23d-4c72-bd3d-bd5591554033) | 472, the constants initializer calling `Symbol.for("__test__originalId__")`. The group-ID mapper certifies independently.                                                                                                                                                      |

These refusals apply to the recorded placements. The proposal names and ordinals describe that replay.
